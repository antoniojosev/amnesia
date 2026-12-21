package memstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/antoniojosev/amnesia/internal/domain"
)

const colsSesion = `id, workspace, host, repo, dir, rama, herramienta, origen, hilo, tablero, tarjeta, terminal,
	config_dir, transcript, inicio, fin, resultado, cierre, resumen`

func escanearSesion(r interface{ Scan(...any) error }) (domain.Sesion, error) {
	var s domain.Sesion
	var inicio, fin int64
	var cierre string
	err := r.Scan(&s.ID, &s.Workspace, &s.Host, &s.Repo, &s.Dir, &s.Rama, &s.Herramienta, &s.Origen, &s.Hilo,
		&s.Tablero, &s.Tarjeta, &s.Terminal, &s.ConfigDir, &s.Transcript, &inicio, &fin, &s.Resultado, &cierre, &s.Resumen)
	s.Inicio, s.Fin, s.Cierre = tiempo(inicio), tiempo(fin), domain.EstadoCierre(cierre)
	return s, err
}

func argsSesion(s domain.Sesion) []any {
	return []any{s.ID, s.Workspace, s.Host, s.Repo, s.Dir, s.Rama, s.Herramienta, s.Origen, s.Hilo, s.Tablero, s.Tarjeta,
		s.Terminal, s.ConfigDir, s.Transcript, ms(s.Inicio), ms(s.Fin), s.Resultado, string(s.Cierre), s.Resumen}
}

const insertarSesion = `INSERT INTO sesiones (` + colsSesion + `) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`

// GuardarSesion da de alta la sesión o reemplaza la que tenga el mismo id.
func (s *Store) GuardarSesion(ctx context.Context, se domain.Sesion) error {
	if err := se.Validar(); err != nil {
		return err
	}
	_, err := s.esc.ExecContext(ctx, insertarSesion+` ON CONFLICT(id) DO UPDATE SET
		workspace=excluded.workspace, host=excluded.host, repo=excluded.repo, dir=excluded.dir, rama=excluded.rama,
		herramienta=excluded.herramienta, origen=excluded.origen, hilo=excluded.hilo, tablero=excluded.tablero,
		tarjeta=excluded.tarjeta, terminal=excluded.terminal, config_dir=excluded.config_dir,
		transcript=excluded.transcript, inicio=excluded.inicio, fin=excluded.fin, resultado=excluded.resultado,
		cierre=excluded.cierre, resumen=excluded.resumen`, argsSesion(se)...)
	if err != nil {
		return fmt.Errorf("guardar sesión %s: %w", se.ID, err)
	}
	// Una sesión viva en un hilo es actividad: lo devuelve a la vista si estaba archivado.
	return tocarHilo(ctx, s.esc, se.Hilo, se.Fin.IsZero())
}

// FijarTranscript anota dónde quedó la copia del transcript de la sesión. Es un
// UPDATE de ese solo campo: no pisa lo que otra escritura (el fin de la sesión,
// el cierre) haya cambiado entre tanto.
func (s *Store) FijarTranscript(ctx context.Context, id, ruta string) error {
	r, err := s.esc.ExecContext(ctx, `UPDATE sesiones SET transcript = ? WHERE id = ?`, ruta, id)
	if err != nil {
		return fmt.Errorf("fijar el transcript de %s: %w", id, err)
	}
	if n, _ := r.RowsAffected(); n == 0 {
		return fmt.Errorf("%w: sesión %s", ErrNoEncontrado, id)
	}
	return nil
}

// FijarCierre anota cómo va el cierre narrativo de la sesión y, si hay, su
// resumen. Es un UPDATE de esos dos campos: no pisa el fin de la sesión ni
// otros cambios concurrentes. Un resumen vacío deja el que ya había.
func (s *Store) FijarCierre(ctx context.Context, id string, estado domain.EstadoCierre, resumen string) error {
	switch estado {
	case domain.CierreNinguno, domain.CierrePendiente, domain.CierreHecho, domain.CierreFallido:
	default:
		return fmt.Errorf("%w: estado de cierre %q desconocido", domain.ErrMemoriaInvalida, estado)
	}
	r, err := s.esc.ExecContext(ctx, `UPDATE sesiones SET cierre = ?, resumen = CASE WHEN ? <> '' THEN ? ELSE resumen END WHERE id = ?`,
		string(estado), resumen, resumen, id)
	if err != nil {
		return fmt.Errorf("fijar el cierre de %s: %w", id, err)
	}
	if n, _ := r.RowsAffected(); n == 0 {
		return fmt.Errorf("%w: sesión %s", ErrNoEncontrado, id)
	}
	if resumen != "" { // el hilo muestra el resumen de su sesión más reciente con resumen
		var hilo string
		if err := s.esc.QueryRowContext(ctx, `SELECT hilo FROM sesiones WHERE id = ?`, id).Scan(&hilo); err != nil {
			return fmt.Errorf("leer el hilo de %s: %w", id, err)
		}
		if err := tocarHilo(ctx, s.esc, hilo, false); err != nil {
			return err
		}
	}
	return nil
}

// FijarFin anota cuándo terminó la sesión y cómo (fin cero y resultado vacío =
// sigue viva). Es un UPDATE de esos dos campos: no pisa el cierre, el hilo ni la
// tarjeta, que otros procesos escriben por su lado.
func (s *Store) FijarFin(ctx context.Context, id string, fin time.Time, resultado string) error {
	r, err := s.esc.ExecContext(ctx, `UPDATE sesiones SET fin = ?, resultado = ? WHERE id = ?`, ms(fin), resultado, id)
	if err != nil {
		return fmt.Errorf("fijar el fin de %s: %w", id, err)
	}
	if n, _ := r.RowsAffected(); n == 0 {
		return fmt.Errorf("%w: sesión %s", ErrNoEncontrado, id)
	}
	if fin.IsZero() { // la sesión volvió a estar viva (se retomó): su hilo vuelve a la vista (y a abierto, si estaba terminado)
		if _, err := s.esc.ExecContext(ctx, `UPDATE hilos SET archivado = 0, estado = CASE WHEN estado = ? THEN ? ELSE estado END
			WHERE (archivado <> 0 OR estado = ?) AND id = (SELECT hilo FROM sesiones WHERE id = ?)`,
			domain.HiloTerminado, domain.HiloAbierto, domain.HiloTerminado, id); err != nil {
			return fmt.Errorf("reactivar el hilo de %s: %w", id, err)
		}
	}
	return nil
}

// SembrarSesiones incorpora sesiones que ya existen en otra parte (las que hoy
// viven dentro de las tarjetas del hub) sin pisar lo que la memoria sabe: una
// sesión que ya está solo recibe el fin y el resultado si aún no los tenía. Es
// idempotente. Una sesión heredada inválida (un evento viejo con datos que hoy
// no pasan la validación) se salta y se devuelve en Omitidas: no impide sembrar
// las demás, ni este arranque ni los siguientes.
func (s *Store) SembrarSesiones(ctx context.Context, ses []domain.Sesion) (domain.Siembra, error) {
	var res domain.Siembra
	validas := make([]domain.Sesion, 0, len(ses))
	for _, se := range ses {
		if err := se.Validar(); err != nil {
			res.Omitidas = append(res.Omitidas, domain.SesionOmitida{ID: se.ID, Err: err})
			continue
		}
		validas = append(validas, se)
	}
	ses = validas
	tx, err := s.esc.BeginTx(ctx, nil)
	if err != nil {
		return domain.Siembra{}, err
	}
	defer func() { _ = tx.Rollback() }()
	for _, se := range ses {
		var existe int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM sesiones WHERE id = ?`, se.ID).Scan(&existe); err != nil {
			return domain.Siembra{}, err
		}
		if existe == 0 {
			if _, err := tx.ExecContext(ctx, insertarSesion, argsSesion(se)...); err != nil {
				return domain.Siembra{}, fmt.Errorf("sembrar sesión %s: %w", se.ID, err)
			}
			res.Nuevas++
			continue
		}
		if !se.Fin.IsZero() {
			if _, err := tx.ExecContext(ctx, `UPDATE sesiones SET fin = ?, resultado = ? WHERE id = ? AND fin = 0`,
				ms(se.Fin), se.Resultado, se.ID); err != nil {
				return domain.Siembra{}, err
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return domain.Siembra{}, err
	}
	return res, nil
}

// Sesion devuelve una sesión por id, o ErrNoEncontrado.
func (s *Store) Sesion(ctx context.Context, id string) (domain.Sesion, error) {
	se, err := escanearSesion(s.lec.QueryRowContext(ctx, `SELECT `+colsSesion+` FROM sesiones WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return domain.Sesion{}, fmt.Errorf("%w: sesión %s", ErrNoEncontrado, id)
	}
	return se, err
}

// SesionesPorIDs devuelve las sesiones pedidas en el mismo orden que ids. Los
// ids que no existen se omiten (una tarjeta puede citar una sesión que esta
// memoria aún no tiene).
func (s *Store) SesionesPorIDs(ctx context.Context, ids []string) ([]domain.Sesion, error) {
	out := make([]domain.Sesion, 0, len(ids))
	for _, id := range ids {
		se, err := s.Sesion(ctx, id)
		if errors.Is(err, ErrNoEncontrado) {
			continue
		}
		if err != nil {
			return nil, err
		}
		out = append(out, se)
	}
	return out, nil
}

// FiltroSesiones acota ListarSesiones; los campos vacíos no filtran.
type FiltroSesiones struct {
	Workspace string
	Repo      string
	Hilo      string
	Tablero   string
	Tarjeta   string
	Origen    string
	SoloVivas bool
	Limite    int // 0 = 100
}

// ListarSesiones devuelve las sesiones que cumplen el filtro, la más reciente primero.
func (s *Store) ListarSesiones(ctx context.Context, f FiltroSesiones) ([]domain.Sesion, error) {
	var donde []string
	var args []any
	filtro := func(col, v string) {
		if v != "" {
			donde = append(donde, col+" = ?")
			args = append(args, v)
		}
	}
	filtro("workspace", f.Workspace)
	filtro("repo", f.Repo)
	filtro("hilo", f.Hilo)
	filtro("tablero", f.Tablero)
	filtro("tarjeta", f.Tarjeta)
	filtro("origen", f.Origen)
	if f.SoloVivas {
		donde = append(donde, "fin = 0")
	}
	q := `SELECT ` + colsSesion + ` FROM sesiones`
	if len(donde) > 0 {
		q += ` WHERE ` + strings.Join(donde, " AND ")
	}
	q += ` ORDER BY inicio DESC, id LIMIT ?`
	args = append(args, limite(f.Limite, 100))
	filas, err := s.lec.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer filas.Close()
	out := []domain.Sesion{}
	for filas.Next() {
		se, err := escanearSesion(filas)
		if err != nil {
			return nil, err
		}
		out = append(out, se)
	}
	return out, filas.Err()
}

// limite devuelve n, def si n ≤ 0, y nunca más de 1000.
func limite(n, def int) int {
	switch {
	case n <= 0:
		return def
	case n > 1000:
		return 1000
	}
	return n
}
