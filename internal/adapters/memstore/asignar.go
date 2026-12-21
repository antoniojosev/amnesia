package memstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/antoniojosev/amnesia/internal/domain"
)

// AsignarHilo pone la sesión en el hilo (vacío = la saca de cualquiera) y, en la
// misma transacción, lleva al hilo las observaciones que la sesión escribió: así
// lo que dejó el cierre antes de que la persona confirmara el hilo cuenta para
// él. Es un UPDATE de esos campos: no pisa el fin ni el cierre de la sesión.
// Devuelve la sesión ya asignada y cuántas observaciones cambiaron de hilo.
// ahora queda como actividad del hilo que la recibe (ver HilosInactivos).
func (s *Store) AsignarHilo(ctx context.Context, sesion, hilo string, ahora time.Time) (domain.Sesion, int, error) {
	tx, err := s.esc.BeginTx(ctx, nil)
	if err != nil {
		return domain.Sesion{}, 0, err
	}
	defer func() { _ = tx.Rollback() }()
	var anterior string
	if err := tx.QueryRowContext(ctx, `SELECT hilo FROM sesiones WHERE id = ?`, sesion).Scan(&anterior); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return domain.Sesion{}, 0, err
	}
	r, err := tx.ExecContext(ctx, `UPDATE sesiones SET hilo = ? WHERE id = ?`, hilo, sesion)
	if err != nil {
		return domain.Sesion{}, 0, fmt.Errorf("asignar el hilo de %s: %w", sesion, err)
	}
	if n, _ := r.RowsAffected(); n == 0 {
		return domain.Sesion{}, 0, fmt.Errorf("%w: sesión %s", ErrNoEncontrado, sesion)
	}
	r, err = tx.ExecContext(ctx, `UPDATE observaciones SET hilo = ? WHERE sesion = ? AND hilo <> ?`, hilo, sesion, hilo)
	if err != nil {
		return domain.Sesion{}, 0, fmt.Errorf("llevar las observaciones de %s al hilo: %w", sesion, err)
	}
	cambiadas, _ := r.RowsAffected()
	se, err := escanearSesion(tx.QueryRowContext(ctx, `SELECT `+colsSesion+` FROM sesiones WHERE id = ?`, sesion))
	if err != nil {
		return domain.Sesion{}, 0, err
	}
	// Asignar es actividad: el hilo que recibe la sesión vuelve a la vista si estaba
	// archivado, y los dos al día en la herramienta de su sesión más reciente.
	if anterior != hilo {
		if err := tocarHilo(ctx, tx, anterior, false); err != nil {
			return domain.Sesion{}, 0, err
		}
	}
	if err := tocarHilo(ctx, tx, hilo, true); err != nil {
		return domain.Sesion{}, 0, err
	}
	// Y queda anotado: si no, el barrido volvería a archivar el hilo de una sesión
	// terminada hace tiempo.
	if hilo != "" {
		if _, err := tx.ExecContext(ctx, `UPDATE hilos SET tocado = ? WHERE id = ?`, ms(ahora), hilo); err != nil {
			return domain.Sesion{}, 0, fmt.Errorf("anotar la actividad del hilo %s: %w", hilo, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return domain.Sesion{}, 0, err
	}
	return se, int(cambiadas), nil
}

// OrigenTarjeta dice qué se pasa a una tarjeta: todo lo de un hilo, o una
// sesión. Exactamente uno de los dos.
type OrigenTarjeta struct {
	Hilo   string
	Sesion string
}

// Traspaso es lo que cambió de dueño al asignar a una tarjeta.
type Traspaso struct {
	Sesiones      []domain.Sesion      // con su tablero y tarjeta ya puestos
	Observaciones []domain.Observacion // con su tarjeta ya puesta
}

// AsignarTarjeta cuelga de la tarjeta, retroactivamente, las sesiones y las
// observaciones del origen que aún no tienen tarjeta (lo que ya cuelga de otra
// no se toca). En una transacción. Las observaciones son las del hilo (o de la
// sesión) y las que escribieron las sesiones traspasadas.
func (s *Store) AsignarTarjeta(ctx context.Context, o OrigenTarjeta, tablero, tarjeta string) (Traspaso, error) {
	if (o.Hilo == "") == (o.Sesion == "") {
		return Traspaso{}, fmt.Errorf("%w: indica un hilo o una sesión, no los dos ni ninguno", domain.ErrMemoriaInvalida)
	}
	if tablero == "" || tarjeta == "" {
		return Traspaso{}, fmt.Errorf("%w: faltan el tablero y la tarjeta", domain.ErrMemoriaInvalida)
	}
	tx, err := s.esc.BeginTx(ctx, nil)
	if err != nil {
		return Traspaso{}, err
	}
	defer func() { _ = tx.Rollback() }()

	// Sesiones del origen que aún no cuelgan de una tarjeta.
	q, arg := `SELECT id FROM sesiones WHERE hilo = ? AND tarjeta = ''`, o.Hilo
	if o.Sesion != "" {
		q, arg = `SELECT id FROM sesiones WHERE id = ? AND tarjeta = ''`, o.Sesion
	}
	ids, err := columnaTexto(ctx, tx, q, arg)
	if err != nil {
		return Traspaso{}, err
	}
	for _, id := range ids {
		if _, err := tx.ExecContext(ctx, `UPDATE sesiones SET tablero = ?, tarjeta = ? WHERE id = ?`, tablero, tarjeta, id); err != nil {
			return Traspaso{}, fmt.Errorf("colgar la sesión %s de la tarjeta: %w", id, err)
		}
	}

	// Observaciones: las del origen y las de las sesiones traspasadas.
	donde, args := `hilo = ?`, []any{o.Hilo}
	if o.Sesion != "" {
		donde, args = `sesion = ?`, []any{o.Sesion}
	}
	if len(ids) > 0 && o.Hilo != "" {
		donde = `(` + donde + ` OR sesion IN (` + marcas(len(ids)) + `))`
		for _, id := range ids {
			args = append(args, id)
		}
	}
	obsIDs, err := columnaTexto(ctx, tx, `SELECT id FROM observaciones WHERE tarjeta = '' AND `+donde+` ORDER BY ts, rid`, args...)
	if err != nil {
		return Traspaso{}, err
	}
	for _, id := range obsIDs {
		if _, err := tx.ExecContext(ctx, `UPDATE observaciones SET tarjeta = ? WHERE id = ?`, tarjeta, id); err != nil {
			return Traspaso{}, fmt.Errorf("colgar la observación %s de la tarjeta: %w", id, err)
		}
	}

	var t Traspaso
	for _, id := range ids {
		se, err := escanearSesion(tx.QueryRowContext(ctx, `SELECT `+colsSesion+` FROM sesiones WHERE id = ?`, id))
		if err != nil {
			return Traspaso{}, err
		}
		t.Sesiones = append(t.Sesiones, se)
	}
	for _, id := range obsIDs {
		ob, err := escanearObs(tx.QueryRowContext(ctx, `SELECT `+colsObs+` FROM observaciones o WHERE o.id = ?`, id))
		if err != nil {
			return Traspaso{}, err
		}
		t.Observaciones = append(t.Observaciones, ob)
	}
	if err := tx.Commit(); err != nil {
		return Traspaso{}, err
	}
	return t, nil
}

func columnaTexto(ctx context.Context, tx *sql.Tx, q string, args ...any) ([]string, error) {
	filas, err := tx.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer filas.Close()
	var out []string
	for filas.Next() {
		var v string
		if err := filas.Scan(&v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, filas.Err()
}
