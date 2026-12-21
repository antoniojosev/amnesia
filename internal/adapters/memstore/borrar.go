package memstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// ErrHiloCambio dice que el hilo ya no tiene las sesiones con las que se pidió
// borrarlo (alguien le asignó o le quitó una entretanto): no se borró nada.
var ErrHiloCambio = errors.New("memoria: las sesiones del hilo cambiaron; no se borró nada")

// Borrado cuenta lo que quitó (o quitaría) BorrarHiloConSesiones.
type Borrado struct {
	Sesiones       int `json:"sesiones"`
	Turnos         int `json:"turnos"`
	Observaciones  int `json:"observaciones"`
	Desligadas     int `json:"desligadas"` // observaciones compartidas que se conservan sin la sesión o el hilo
	Recuperaciones int `json:"recuperaciones"`
	Enviadas       int `json:"enviadas"`
	Avisos         int `json:"avisos"`
	Bloques        int `json:"bloques"`
	Meta           int `json:"meta"`
	// Transcripts son las rutas anotadas en las sesiones borradas (columna
	// transcript), para que quien llama decida qué archivos quitar.
	Transcripts []string `json:"transcripts,omitempty"`
}

// BorrarHiloConSesiones borra en una transacción el hilo y sus sesiones, que
// deben ser exactamente sesiones (si no, ErrHiloCambio y no se toca nada), con
// todo lo que cuelga de ellos:
//
//   - turnos de las sesiones (y su índice FTS, por los triggers);
//   - observaciones que vienen solo de ellas: de una de esas sesiones o del hilo
//     sin sesión, sin tarjeta, sin otro hilo y sin una cadena de reemplazos que
//     salga del conjunto. Las demás que las nombran se conservan desligadas
//     (sesion u hilo vacíos);
//   - recuperaciones y enviadas de esas sesiones o de esas observaciones;
//   - avisos y bloques de contexto de esas sesiones;
//   - en meta, las marcas por entidad («prefijo:<id>») del hilo, las sesiones y
//     las observaciones borradas, y las que apuntan a ellas por valor;
//   - las filas de las sesiones y la del hilo.
//
// Con seco hace lo mismo y deshace la transacción: devuelve lo que borraría.
func (s *Store) BorrarHiloConSesiones(ctx context.Context, hilo string, sesiones []string, seco bool) (Borrado, error) {
	var b Borrado
	if hilo == "" || len(sesiones) == 0 {
		return b, fmt.Errorf("memoria: borrar un hilo pide el hilo y sus sesiones")
	}
	tx, err := s.esc.BeginTx(ctx, nil)
	if err != nil {
		return b, err
	}
	defer func() { _ = tx.Rollback() }()

	// Las sesiones del hilo, leídas dentro de la transacción: si cambiaron desde
	// que se eligió el hilo, no se borra.
	actuales, err := columna(ctx, tx, `SELECT id FROM sesiones WHERE hilo = ?`, hilo)
	if err != nil {
		return b, err
	}
	pedidas := slices.Clone(sesiones)
	slices.Sort(pedidas)
	slices.Sort(actuales)
	if !slices.Equal(slices.Compact(pedidas), actuales) {
		return b, fmt.Errorf("%w (hilo %s)", ErrHiloCambio, hilo)
	}
	enS, argsS := lista(actuales)
	esSesion := map[string]bool{}
	for _, id := range actuales {
		esSesion[id] = true
	}

	b.Transcripts, err = columna(ctx, tx, `SELECT transcript FROM sesiones WHERE transcript <> '' AND id IN `+enS, argsS...)
	if err != nil {
		return b, err
	}

	borrar, err := observacionesPropias(ctx, tx, hilo, esSesion, enS, argsS)
	if err != nil {
		return b, err
	}
	enO, argsO := lista(borrar)

	contar := func(q string, args ...any) (int, error) {
		r, err := tx.ExecContext(ctx, q, args...)
		if err != nil {
			return 0, err
		}
		n, err := r.RowsAffected()
		return int(n), err
	}
	ambos := append(slices.Clone(argsS), argsO...)
	pasos := []struct {
		n    *int
		q    string
		args []any
	}{
		{&b.Turnos, `DELETE FROM turnos WHERE sesion IN ` + enS, argsS},
		{&b.Observaciones, `DELETE FROM observaciones WHERE id IN ` + enO, argsO},
		{&b.Desligadas, `UPDATE observaciones SET sesion = CASE WHEN sesion IN ` + enS + ` THEN '' ELSE sesion END,
			hilo = CASE WHEN hilo = ? THEN '' ELSE hilo END
			WHERE sesion IN ` + enS + ` OR hilo = ?`, append(append(append(slices.Clone(argsS), hilo), argsS...), hilo)},
		{&b.Recuperaciones, `DELETE FROM recuperaciones WHERE sesion IN ` + enS + ` OR observacion IN ` + enO, ambos},
		{&b.Enviadas, `DELETE FROM enviadas WHERE sesion IN ` + enS + ` OR observacion IN ` + enO, ambos},
		{&b.Avisos, `DELETE FROM avisos WHERE sesion IN ` + enS, argsS},
		{&b.Bloques, `DELETE FROM bloques_contexto WHERE sesion IN ` + enS, argsS},
	}
	for _, p := range pasos {
		if *p.n, err = contar(p.q, p.args...); err != nil {
			return b, fmt.Errorf("borrar lo del hilo %s: %w", hilo, err)
		}
	}
	// Una reemplazada que apunta a una observación borrada (no debería quedar
	// ninguna: las cadenas de reemplazo se borran enteras o no se borran).
	if len(borrar) > 0 {
		if _, err := tx.ExecContext(ctx, `UPDATE observaciones SET reemplaza = '' WHERE reemplaza IN `+enO, argsO...); err != nil {
			return b, err
		}
	}

	// meta: marcas por entidad (clave «prefijo:<id>») y las que apuntan por valor.
	ids := append(append([]string{hilo}, actuales...), borrar...)
	for _, id := range ids {
		sufijo := ":" + id
		n, err := contar(`DELETE FROM meta WHERE clave <> 'version_esquema' AND length(clave) > ? AND substr(clave, -?) = ?`,
			len(sufijo), len(sufijo), sufijo)
		if err != nil {
			return b, err
		}
		b.Meta += n
	}
	enI, argsI := lista(ids)
	n, err := contar(`DELETE FROM meta WHERE clave <> 'version_esquema' AND instr(clave, ':') > 0 AND valor IN `+enI, argsI...)
	if err != nil {
		return b, err
	}
	b.Meta += n

	if b.Sesiones, err = contar(`DELETE FROM sesiones WHERE id IN `+enS, argsS...); err != nil {
		return b, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM hilos WHERE id = ?`, hilo); err != nil {
		return b, err
	}
	if seco {
		return b, nil // el defer deshace
	}
	return b, tx.Commit()
}

// observacionesPropias elige las observaciones que vienen solo del hilo y sus
// sesiones: de una de esas sesiones (o del hilo sin sesión), sin tarjeta y sin
// otro hilo. Las que forman cadena de reemplazo con una que queda se conservan.
func observacionesPropias(ctx context.Context, tx *sql.Tx, hilo string, esSesion map[string]bool, enS string, argsS []any) ([]string, error) {
	filas, err := tx.QueryContext(ctx, `SELECT id, sesion, hilo, tarjeta FROM observaciones WHERE hilo = ? OR sesion IN `+enS,
		append([]any{hilo}, argsS...)...)
	if err != nil {
		return nil, err
	}
	elegidas := map[string]bool{}
	for filas.Next() {
		var id, ses, h, tarjeta string
		if err := filas.Scan(&id, &ses, &h, &tarjeta); err != nil {
			_ = filas.Close()
			return nil, err
		}
		deSesion := esSesion[ses] || (ses == "" && h == hilo)
		if deSesion && tarjeta == "" && (h == "" || h == hilo) {
			elegidas[id] = true
		}
	}
	if err := filas.Close(); err != nil {
		return nil, err
	}
	if len(elegidas) == 0 {
		return nil, nil
	}
	// Reemplazos: una elegida que reemplaza a una que queda, o a la que reemplaza
	// una que queda, se conserva; se repite hasta que no cambie nada.
	pares := [][2]string{}
	filas, err = tx.QueryContext(ctx, `SELECT id, reemplaza FROM observaciones WHERE reemplaza <> ''`)
	if err != nil {
		return nil, err
	}
	for filas.Next() {
		var p [2]string
		if err := filas.Scan(&p[0], &p[1]); err != nil {
			_ = filas.Close()
			return nil, err
		}
		pares = append(pares, p)
	}
	if err := filas.Close(); err != nil {
		return nil, err
	}
	for cambio := true; cambio; {
		cambio = false
		for _, p := range pares {
			if elegidas[p[0]] != elegidas[p[1]] {
				delete(elegidas, p[0])
				delete(elegidas, p[1])
				cambio = true
			}
		}
	}
	out := make([]string, 0, len(elegidas))
	for id := range elegidas {
		out = append(out, id)
	}
	slices.Sort(out)
	return out, nil
}

// columna devuelve la primera columna (texto) de una consulta.
func columna(ctx context.Context, tx *sql.Tx, q string, args ...any) ([]string, error) {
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

// lista arma «(?, ?, …)» con sus argumentos; vacía, «(NULL)» (no coincide con nada).
func lista(ids []string) (string, []any) {
	if len(ids) == 0 {
		return "(NULL)", nil
	}
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	return "(" + strings.TrimSuffix(strings.Repeat("?, ", len(ids)), ", ") + ")", args
}
