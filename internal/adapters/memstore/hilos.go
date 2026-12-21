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

const colsHilo = `id, workspace, nombre, repos, estado, creado, cerrado, carpeta, resumen, ultimo_agente, archivado, numero`

// selectHilo lee un hilo con su última actividad (Hilo.Actualizado): el máximo de
// su alta, su cierre, la última vez que se tocó (asignar una sesión, cambiarle el
// estado), el inicio o fin de sus sesiones y la fecha de sus observaciones.
const selectHilo = `SELECT h.id, h.workspace, h.nombre, h.repos, h.estado, h.creado, h.cerrado, h.carpeta, h.resumen,
	h.ultimo_agente, h.archivado, h.numero,
	MAX(h.creado, h.cerrado, h.tocado,
		COALESCE((SELECT MAX(MAX(s.inicio, s.fin)) FROM sesiones s WHERE s.hilo = h.id), 0),
		COALESCE((SELECT MAX(o.ts) FROM observaciones o WHERE o.hilo = h.id), 0))
	FROM hilos h`

// GuardarHilo da de alta el hilo o reemplaza el que tenga el mismo id. Reemplaza
// todos sus campos salvo el número: al darlo de alta sin número (0) recibe el
// siguiente del workspace, y luego no cambia nunca. Para cambiar uno solo (el
// resumen, el archivado, el estado) sin pisar lo que otro proceso escribió entre
// tanto están FijarResumenHilo, ArchivarHilo, RenombrarHilo y FijarEstadoHilo.
func (s *Store) GuardarHilo(ctx context.Context, h domain.Hilo) error {
	h.Estado = domain.NormalizarEstadoHilo(h.Estado)
	if err := h.Validar(); err != nil {
		return err
	}
	// El número sale en la misma sentencia que el alta: dos altas simultáneas no
	// pueden llevarse el mismo (SQLite serializa las escrituras).
	_, err := s.esc.ExecContext(ctx, `INSERT INTO hilos (`+colsHilo+`)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,
			CASE WHEN ? > 0 THEN ? ELSE (SELECT COALESCE(MAX(numero), 0) + 1 FROM hilos WHERE workspace = ?) END)
		ON CONFLICT(id) DO UPDATE SET workspace=excluded.workspace, nombre=excluded.nombre, repos=excluded.repos,
		estado=excluded.estado, creado=excluded.creado, cerrado=excluded.cerrado, carpeta=excluded.carpeta,
		resumen=excluded.resumen, ultimo_agente=excluded.ultimo_agente, archivado=excluded.archivado`,
		h.ID, h.Workspace, h.Nombre, listaJSON(h.Repos), h.Estado, ms(h.Creado), ms(h.Cerrado),
		h.Carpeta, h.Resumen, h.UltimoAgente, ms(h.Archivado), h.Numero, h.Numero, h.Workspace)
	if err != nil {
		return fmt.Errorf("guardar hilo %s: %w", h.ID, err)
	}
	return nil
}

func escanearHilo(r interface{ Scan(...any) error }) (domain.Hilo, error) {
	var h domain.Hilo
	var repos string
	var creado, cerrado, archivado, actualizado int64
	err := r.Scan(&h.ID, &h.Workspace, &h.Nombre, &repos, &h.Estado, &creado, &cerrado,
		&h.Carpeta, &h.Resumen, &h.UltimoAgente, &archivado, &h.Numero, &actualizado)
	h.Repos, h.Creado, h.Cerrado, h.Archivado = jsonLista(repos), tiempo(creado), tiempo(cerrado), tiempo(archivado)
	h.Actualizado = tiempo(actualizado)
	h.Estado = domain.NormalizarEstadoHilo(h.Estado)
	return h, err
}

// Hilo devuelve un hilo por id, o ErrNoEncontrado.
func (s *Store) Hilo(ctx context.Context, id string) (domain.Hilo, error) {
	h, err := escanearHilo(s.lec.QueryRowContext(ctx, selectHilo+` WHERE h.id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return domain.Hilo{}, fmt.Errorf("%w: hilo %s", ErrNoEncontrado, id)
	}
	return h, err
}

// HiloPorNumero devuelve el hilo del workspace con ese número, o ErrNoEncontrado.
func (s *Store) HiloPorNumero(ctx context.Context, workspace string, numero int) (domain.Hilo, error) {
	h, err := escanearHilo(s.lec.QueryRowContext(ctx, selectHilo+` WHERE h.workspace = ? AND h.numero = ?`, workspace, numero))
	if errors.Is(err, sql.ErrNoRows) {
		return domain.Hilo{}, fmt.Errorf("%w: hilo número %d", ErrNoEncontrado, numero)
	}
	return h, err
}

// Estado «archivado» de ListarHilos: abierto, pero guardado por falta de
// actividad (domain.Hilo.Archivado).
const HiloArchivado = "archivado"

// ListarHilos devuelve los hilos del workspace, el más reciente primero. Con
// estado vacío devuelve todos; con domain.HiloAbierto, los abiertos a la vista
// (no archivados); con HiloArchivado, los abiertos archivados; con
// domain.HiloTerminado o domain.HiloConfirmado (o el viejo «cerrado»), los de ese estado.
func (s *Store) ListarHilos(ctx context.Context, workspace, estado string) ([]domain.Hilo, error) {
	q := selectHilo + ` WHERE h.workspace = ?`
	args := []any{workspace}
	switch estado = domain.NormalizarEstadoHilo(estado); estado {
	case "":
	case domain.HiloAbierto:
		q += ` AND h.estado = ? AND h.archivado = 0`
		args = append(args, domain.HiloAbierto)
	case HiloArchivado:
		q += ` AND h.estado = ? AND h.archivado <> 0`
		args = append(args, domain.HiloAbierto)
	default:
		q += ` AND h.estado = ?`
		args = append(args, estado)
	}
	q += ` ORDER BY h.creado DESC, h.id`
	filas, err := s.lec.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer filas.Close()
	out := []domain.Hilo{}
	for filas.Next() {
		h, err := escanearHilo(filas)
		if err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, filas.Err()
}

// FijarEstadoHilo cambia el estado del hilo (abierto, terminado o confirmado) y
// lo anota como actividad. Confirmar pone la fecha de cierre y lo saca del
// archivo; abrir o terminar quitan la fecha de cierre (y terminar, el archivado).
// Es un UPDATE de esos campos. Devuelve el hilo como quedó.
func (s *Store) FijarEstadoHilo(ctx context.Context, id, estado string, ahora time.Time) (domain.Hilo, error) {
	estado = domain.NormalizarEstadoHilo(estado)
	var q string
	var args []any
	switch estado {
	case domain.HiloAbierto:
		q, args = `UPDATE hilos SET estado = ?, cerrado = 0, archivado = 0, tocado = ? WHERE id = ?`, []any{estado, ms(ahora), id}
	case domain.HiloTerminado:
		q, args = `UPDATE hilos SET estado = ?, cerrado = 0, archivado = 0, tocado = ? WHERE id = ?`, []any{estado, ms(ahora), id}
	case domain.HiloConfirmado:
		q, args = `UPDATE hilos SET estado = ?, cerrado = CASE WHEN estado = ? AND cerrado <> 0 THEN cerrado ELSE ? END, archivado = 0, tocado = ? WHERE id = ?`,
			[]any{estado, estado, ms(ahora), ms(ahora), id}
	default:
		return domain.Hilo{}, fmt.Errorf("%w: estado de hilo %q desconocido", domain.ErrMemoriaInvalida, estado)
	}
	r, err := s.esc.ExecContext(ctx, q, args...)
	if err != nil {
		return domain.Hilo{}, fmt.Errorf("cambiar el estado del hilo %s: %w", id, err)
	}
	if n, _ := r.RowsAffected(); n == 0 {
		return domain.Hilo{}, fmt.Errorf("%w: hilo %s", ErrNoEncontrado, id)
	}
	return s.Hilo(ctx, id)
}

// FijarCarpetaHilo cambia la carpeta donde se trabaja el hilo (p. ej. su
// worktree propio) y lo anota como actividad. Es un UPDATE de ese campo.
func (s *Store) FijarCarpetaHilo(ctx context.Context, id, carpeta string, ahora time.Time) error {
	r, err := s.esc.ExecContext(ctx, `UPDATE hilos SET carpeta = ?, tocado = ? WHERE id = ?`, carpeta, ms(ahora), id)
	if err != nil {
		return fmt.Errorf("cambiar la carpeta del hilo %s: %w", id, err)
	}
	if n, _ := r.RowsAffected(); n == 0 {
		return fmt.Errorf("%w: hilo %s", ErrNoEncontrado, id)
	}
	return nil
}

// ArchivarHilo archiva un hilo abierto a la vista (archivar el ya archivado o un
// cerrado no hace nada). Es un UPDATE de ese campo. Devuelve si cambió.
func (s *Store) ArchivarHilo(ctx context.Context, id string, ahora time.Time) (bool, error) {
	r, err := s.esc.ExecContext(ctx, `UPDATE hilos SET archivado = ? WHERE id = ? AND estado = ? AND archivado = 0`,
		ms(ahora), id, domain.HiloAbierto)
	if err != nil {
		return false, fmt.Errorf("archivar el hilo %s: %w", id, err)
	}
	n, _ := r.RowsAffected()
	return n > 0, nil
}

// RenombrarHilo cambia el nombre de un hilo. Es un UPDATE de ese campo.
func (s *Store) RenombrarHilo(ctx context.Context, id, nombre string) error {
	if strings.TrimSpace(nombre) == "" {
		return fmt.Errorf("%w: el hilo %s necesita nombre", domain.ErrMemoriaInvalida, id)
	}
	r, err := s.esc.ExecContext(ctx, `UPDATE hilos SET nombre = ? WHERE id = ?`, strings.TrimSpace(nombre), id)
	if err != nil {
		return fmt.Errorf("renombrar el hilo %s: %w", id, err)
	}
	if n, _ := r.RowsAffected(); n == 0 {
		return fmt.Errorf("%w: hilo %s", ErrNoEncontrado, id)
	}
	return nil
}

// HilosInactivos devuelve los ids de los hilos abiertos a la vista del workspace
// sin actividad desde antes de corte: creados antes del corte, sin ninguna
// sesión viva ni iniciada o terminada desde entonces, sin sesiones asignadas
// desde entonces (tocado) y sin observaciones nuevas.
func (s *Store) HilosInactivos(ctx context.Context, workspace string, corte time.Time) ([]string, error) {
	c := ms(corte)
	filas, err := s.lec.QueryContext(ctx, `SELECT h.id FROM hilos h
		WHERE h.workspace = ? AND h.estado = ? AND h.archivado = 0 AND h.creado < ? AND h.tocado < ?
		AND NOT EXISTS (SELECT 1 FROM sesiones s WHERE s.hilo = h.id AND (s.fin = 0 OR s.fin >= ? OR s.inicio >= ?))
		AND NOT EXISTS (SELECT 1 FROM observaciones o WHERE o.hilo = h.id AND o.ts >= ?)
		ORDER BY h.creado, h.id`, workspace, domain.HiloAbierto, c, c, c, c, c)
	if err != nil {
		return nil, err
	}
	defer filas.Close()
	var out []string
	for filas.Next() {
		var id string
		if err := filas.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, filas.Err()
}

// HiloVacio dice si nadie cuelga ya del hilo: ninguna sesión ni observación.
func (s *Store) HiloVacio(ctx context.Context, id string) (bool, error) {
	var n int
	err := s.lec.QueryRowContext(ctx, `SELECT
		(SELECT count(*) FROM sesiones WHERE hilo = ?) + (SELECT count(*) FROM observaciones WHERE hilo = ?)`, id, id).Scan(&n)
	return n == 0, err
}

// BorrarHiloVacio borra el hilo solo si nadie cuelga de él (ver HiloVacio): es
// para el cascarón que se creó solo y se quedó sin su única sesión. Devuelve si lo
// borró.
func (s *Store) BorrarHiloVacio(ctx context.Context, id string) (bool, error) {
	r, err := s.esc.ExecContext(ctx, `DELETE FROM hilos WHERE id = ?
		AND NOT EXISTS (SELECT 1 FROM sesiones WHERE hilo = ?) AND NOT EXISTS (SELECT 1 FROM observaciones WHERE hilo = ?)`, id, id, id)
	if err != nil {
		return false, fmt.Errorf("borrar el hilo %s: %w", id, err)
	}
	n, _ := r.RowsAffected()
	return n > 0, nil
}

// tocarHilo deja al día lo que un hilo deduce de sus sesiones: la herramienta de
// la más reciente y el resumen de la más reciente que tenga uno (por inicio, no
// por el orden en que se escribieron: el cierre de una sesión vieja no pisa el
// de una posterior). Si ninguna tiene resumen, queda vacío.
// Con reactivar, además lo devuelve a la vista (hubo actividad).
func tocarHilo(ctx context.Context, e ejecutor, hilo string, reactivar bool) error {
	if hilo == "" {
		return nil
	}
	if _, err := e.ExecContext(ctx, `UPDATE hilos SET ultimo_agente = COALESCE(
		(SELECT herramienta FROM sesiones WHERE hilo = ? ORDER BY inicio DESC, id DESC LIMIT 1), '') WHERE id = ?`, hilo, hilo); err != nil {
		return fmt.Errorf("actualizar el hilo %s: %w", hilo, err)
	}
	if _, err := e.ExecContext(ctx, `UPDATE hilos SET resumen = COALESCE(
		(SELECT resumen FROM sesiones WHERE hilo = ? AND resumen <> '' ORDER BY inicio DESC, id DESC LIMIT 1), '') WHERE id = ?`, hilo, hilo); err != nil {
		return fmt.Errorf("actualizar el resumen del hilo %s: %w", hilo, err)
	}
	if reactivar {
		if _, err := e.ExecContext(ctx, `UPDATE hilos SET archivado = 0 WHERE id = ? AND archivado <> 0`, hilo); err != nil {
			return fmt.Errorf("reactivar el hilo %s: %w", hilo, err)
		}
	}
	return nil
}

// Tema es una clave de tema del workspace con su descripción.
type Tema struct {
	Clave       string
	Descripcion string
}

// GuardarTema da de alta un tema del workspace (la clave se normaliza) o le
// actualiza la descripción. Los temas son la lista de la que el cierre elige.
func (s *Store) GuardarTema(ctx context.Context, workspace, clave, descripcion string) error {
	clave = domain.NormalizarTema(clave)
	if strings.TrimSpace(workspace) == "" || clave == "" {
		return fmt.Errorf("%w: el tema necesita workspace y clave", domain.ErrMemoriaInvalida)
	}
	_, err := s.esc.ExecContext(ctx, `INSERT INTO temas (workspace, clave, descripcion) VALUES (?,?,?)
		ON CONFLICT(workspace, clave) DO UPDATE SET descripcion=excluded.descripcion`, workspace, clave, descripcion)
	return err
}

// AsegurarTema da de alta el tema si no existe, sin tocar la descripción de uno
// que ya está (a diferencia de GuardarTema). Lo usa quien escribe una
// observación con tema nuevo.
func (s *Store) AsegurarTema(ctx context.Context, workspace, clave string) error {
	clave = domain.NormalizarTema(clave)
	if strings.TrimSpace(workspace) == "" || clave == "" {
		return fmt.Errorf("%w: el tema necesita workspace y clave", domain.ErrMemoriaInvalida)
	}
	_, err := s.esc.ExecContext(ctx, `INSERT OR IGNORE INTO temas (workspace, clave, descripcion) VALUES (?,?,'')`, workspace, clave)
	return err
}

// Temas devuelve los temas del workspace ordenados por clave.
func (s *Store) Temas(ctx context.Context, workspace string) ([]Tema, error) {
	filas, err := s.lec.QueryContext(ctx, `SELECT clave, descripcion FROM temas WHERE workspace = ? ORDER BY clave`, workspace)
	if err != nil {
		return nil, err
	}
	defer filas.Close()
	out := []Tema{}
	for filas.Next() {
		var t Tema
		if err := filas.Scan(&t.Clave, &t.Descripcion); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, filas.Err()
}

// Meta devuelve un valor de la tabla meta (versión de esquema, marcas de los
// hilos creados solos…). ok es false si la clave no existe.
func (s *Store) Meta(ctx context.Context, clave string) (valor string, ok bool, err error) {
	err = s.lec.QueryRowContext(ctx, `SELECT valor FROM meta WHERE clave = ?`, clave).Scan(&valor)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	return valor, err == nil, err
}

// PonerMeta guarda un valor en meta. «version_esquema» es del almacén y no se toca.
func (s *Store) PonerMeta(ctx context.Context, clave, valor string) error {
	if clave == "" || clave == "version_esquema" {
		return fmt.Errorf("%w: la clave de meta %q no es válida", domain.ErrMemoriaInvalida, clave)
	}
	_, err := s.esc.ExecContext(ctx, `INSERT INTO meta (clave, valor) VALUES (?, ?)
		ON CONFLICT(clave) DO UPDATE SET valor=excluded.valor`, clave, valor)
	return err
}

// BorrarMeta quita una clave de meta. Borrar una que no existe no es error.
// «version_esquema» es del almacén y no se toca.
func (s *Store) BorrarMeta(ctx context.Context, clave string) error {
	if clave == "" || clave == "version_esquema" {
		return fmt.Errorf("%w: la clave de meta %q no es válida", domain.ErrMemoriaInvalida, clave)
	}
	_, err := s.esc.ExecContext(ctx, `DELETE FROM meta WHERE clave = ?`, clave)
	return err
}

// ActualizarMeta lee el valor de una clave de meta, lo transforma con cambiar y
// lo guarda, todo en una transacción de escritura: dos llamadas simultáneas se
// serializan y ninguna pisa el cambio de la otra. cambiar recibe el valor actual
// (vacío si la clave no existe) y devuelve el nuevo y el valor que se guarda; si
// da error no se escribe nada. Devuelve lo que quedó guardado.
func (s *Store) ActualizarMeta(ctx context.Context, clave string, cambiar func(actual string) (string, error)) (string, error) {
	if clave == "" || clave == "version_esquema" {
		return "", fmt.Errorf("%w: la clave de meta %q no es válida", domain.ErrMemoriaInvalida, clave)
	}
	tx, err := s.esc.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback() }()
	// Toma el bloqueo de escritura antes de leer, para que otro proceso con el
	// mismo archivo no deje esta lectura desfasada (SQLITE_BUSY_SNAPSHOT al
	// escribir). No toca ninguna fila.
	if _, err := tx.ExecContext(ctx, `DELETE FROM meta WHERE clave = ''`); err != nil {
		return "", err
	}
	var actual string
	if err := tx.QueryRowContext(ctx, `SELECT valor FROM meta WHERE clave = ?`, clave).Scan(&actual); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	nuevo, err := cambiar(actual)
	if err != nil {
		return "", err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO meta (clave, valor) VALUES (?, ?)
		ON CONFLICT(clave) DO UPDATE SET valor=excluded.valor`, clave, nuevo); err != nil {
		return "", err
	}
	return nuevo, tx.Commit()
}
