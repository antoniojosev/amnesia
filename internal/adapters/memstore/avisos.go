package memstore

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/antoniojosev/amnesia/internal/domain"
)

// Avisos del canal (tabla avisos): lo que le pasó a lo que una sesión sigue y
// aún no sabe. Aquí solo se guardan y se leen; qué avisar, cómo agrupar y
// cuánto entregar lo decide internal/canal.

const colsAviso = `id, sesion, tipo, clave, prioridad, resumen, ref, fecha, entregado, resumido, descartado, cuenta, datos`

func escanearAviso(r interface{ Scan(...any) error }) (domain.AvisoCanal, error) {
	var a domain.AvisoCanal
	var fecha, entregado int64
	var resumido, descartado int
	var prioridad string
	err := r.Scan(&a.ID, &a.Sesion, &a.Tipo, &a.Clave, &prioridad, &a.Resumen, &a.Ref, &fecha, &entregado,
		&resumido, &descartado, &a.Cuenta, &a.Datos)
	a.Prioridad = domain.PrioridadAviso(prioridad)
	a.Fecha, a.Entregado = tiempo(fecha), tiempo(entregado)
	a.Resumido, a.Descartado = resumido != 0, descartado != 0
	return a, err
}

func entero(b bool) int {
	if b {
		return 1
	}
	return 0
}

// GuardarAvisoCanal da de alta el aviso o reemplaza el que tenga el mismo id.
func (s *Store) GuardarAvisoCanal(ctx context.Context, a domain.AvisoCanal) error {
	if a.Cuenta < 1 {
		a.Cuenta = 1
	}
	if err := a.Validar(); err != nil {
		return err
	}
	_, err := s.esc.ExecContext(ctx, `INSERT INTO avisos (`+colsAviso+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET sesion=excluded.sesion, tipo=excluded.tipo, clave=excluded.clave,
		prioridad=excluded.prioridad, resumen=excluded.resumen, ref=excluded.ref, fecha=excluded.fecha,
		entregado=excluded.entregado, resumido=excluded.resumido, descartado=excluded.descartado,
		cuenta=excluded.cuenta, datos=excluded.datos`,
		a.ID, a.Sesion, a.Tipo, a.Clave, string(a.Prioridad), a.Resumen, a.Ref, ms(a.Fecha), ms(a.Entregado),
		entero(a.Resumido), entero(a.Descartado), a.Cuenta, a.Datos)
	if err != nil {
		return fmt.Errorf("guardar el aviso %s: %w", a.ID, err)
	}
	return nil
}

func (s *Store) avisos(ctx context.Context, donde string, args ...any) ([]domain.AvisoCanal, error) {
	filas, err := s.lec.QueryContext(ctx, `SELECT `+colsAviso+` FROM avisos WHERE `+donde, args...)
	if err != nil {
		return nil, fmt.Errorf("leer avisos: %w", err)
	}
	defer filas.Close()
	var out []domain.AvisoCanal
	for filas.Next() {
		a, err := escanearAviso(filas)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, filas.Err()
}

// AvisosPendientes devuelve los avisos de la sesión que no se han entregado ni
// descartado, del más antiguo al más nuevo.
func (s *Store) AvisosPendientes(ctx context.Context, sesion string) ([]domain.AvisoCanal, error) {
	return s.avisos(ctx, `sesion = ? AND entregado = 0 AND descartado = 0 ORDER BY fecha, rowid`, sesion)
}

// AvisoPendientePorClave devuelve el aviso pendiente de la sesión con esa clave
// (ok=false si no hay).
func (s *Store) AvisoPendientePorClave(ctx context.Context, sesion, clave string) (domain.AvisoCanal, bool, error) {
	as, err := s.avisos(ctx, `sesion = ? AND clave = ? AND entregado = 0 AND descartado = 0 ORDER BY fecha DESC, rowid DESC LIMIT 1`, sesion, clave)
	if err != nil || len(as) == 0 {
		return domain.AvisoCanal{}, false, err
	}
	return as[0], true, nil
}

// UltimoAvisoEntregadoPorClave devuelve el último aviso entregado de la sesión
// con esa clave, entero o resumido (ok=false si no hay): uno resumido también le
// dijo a la sesión que pasó.
func (s *Store) UltimoAvisoEntregadoPorClave(ctx context.Context, sesion, clave string) (domain.AvisoCanal, bool, error) {
	as, err := s.avisos(ctx, `sesion = ? AND clave = ? AND entregado > 0 ORDER BY entregado DESC, rowid DESC LIMIT 1`, sesion, clave)
	if err != nil || len(as) == 0 {
		return domain.AvisoCanal{}, false, err
	}
	return as[0], true, nil
}

// AvisosDesde devuelve los avisos de la sesión creados desde ese instante
// (inclusive), menos los descartados, del más antiguo al más nuevo. Con limite,
// los limite más nuevos; 0 = todos.
func (s *Store) AvisosDesde(ctx context.Context, sesion string, desde time.Time, limite int) ([]domain.AvisoCanal, error) {
	q := `sesion = ? AND fecha >= ? AND descartado = 0 ORDER BY fecha, rowid`
	args := []any{sesion, ms(desde)}
	if limite <= 0 {
		return s.avisos(ctx, q, args...)
	}
	as, err := s.avisos(ctx, `sesion = ? AND fecha >= ? AND descartado = 0 ORDER BY fecha DESC, rowid DESC LIMIT ?`, append(args, limite)...)
	slices.Reverse(as)
	return as, err
}

// ContarAvisosEntregados cuenta los avisos que se le entregaron enteros a la
// sesión desde ese instante (los de la línea de resumen no cuentan, ni la salida
// que una persona mandó a propósito, que va fuera del presupuesto): es lo que
// gasta la cuota de la hora.
func (s *Store) ContarAvisosEntregados(ctx context.Context, sesion string, desde time.Time) (int, error) {
	var n int
	err := s.lec.QueryRowContext(ctx, `SELECT COUNT(*) FROM avisos WHERE sesion = ? AND entregado >= ? AND entregado > 0 AND resumido = 0 AND tipo <> ?`,
		sesion, ms(desde), domain.AvisoTipoMandado).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("contar los avisos entregados a %s: %w", sesion, err)
	}
	return n, nil
}

// MarcarAvisosEntregados anota que la sesión recibió estos avisos (resumidos: en
// la línea de resumen, sin su texto). Solo toca avisos de esa sesión y que sigan
// pendientes: marcar dos veces lo mismo, o el aviso de otra sesión, no hace nada.
// Devuelve cuántos cambió.
func (s *Store) MarcarAvisosEntregados(ctx context.Context, sesion string, ids []string, cuando time.Time, resumidos bool) (int, error) {
	return s.actualizarAvisos(ctx, sesion, ids, `entregado = ?, resumido = ?`, ms(cuando), entero(resumidos))
}

// DescartarAvisos marca como descartados los avisos pendientes de la sesión.
func (s *Store) DescartarAvisos(ctx context.Context, sesion string, ids []string) (int, error) {
	return s.actualizarAvisos(ctx, sesion, ids, `descartado = 1`)
}

func (s *Store) actualizarAvisos(ctx context.Context, sesion string, ids []string, set string, args ...any) (int, error) {
	if strings.TrimSpace(sesion) == "" || len(ids) == 0 {
		return 0, nil
	}
	tx, err := s.esc.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	total := 0
	for _, id := range ids {
		r, err := tx.ExecContext(ctx, `UPDATE avisos SET `+set+` WHERE id = ? AND sesion = ? AND entregado = 0 AND descartado = 0`,
			append(append([]any{}, args...), id, sesion)...)
		if err != nil {
			return 0, fmt.Errorf("actualizar el aviso %s: %w", id, err)
		}
		n, _ := r.RowsAffected()
		total += int(n)
	}
	return total, tx.Commit()
}

// PurgarAvisos borra los avisos con fecha anterior a antes, estén entregados,
// descartados o aún pendientes: un pendiente tan viejo ya caducó y, si su sesión
// murió sin dar de baja (daemon matado, caída), nadie volverá a pedirlo.
// Devuelve cuántos borró.
func (s *Store) PurgarAvisos(ctx context.Context, antes time.Time) (int, error) {
	r, err := s.esc.ExecContext(ctx, `DELETE FROM avisos WHERE fecha < ?`, ms(antes))
	if err != nil {
		return 0, fmt.Errorf("purgar avisos: %w", err)
	}
	n, _ := r.RowsAffected()
	return int(n), nil
}
