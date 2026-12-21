package memstore

import (
	"context"
	"fmt"
	"time"

	"github.com/antoniojosev/amnesia/internal/domain"
)

// Registro de los bloques de contexto (tabla bloques_contexto): qué bloques le
// ofreció amnesia a cada sesión y cuáles usó. Aquí solo se guardan y se cuentan;
// qué bloque corresponde a cada entrega o uso lo decide internal/canal.

// GuardarBloqueContexto anota una entrega (UsadoPor vacío) o un uso de un bloque.
func (s *Store) GuardarBloqueContexto(ctx context.Context, r domain.RegistroBloque) error {
	if err := r.Validar(); err != nil {
		return err
	}
	_, err := s.esc.ExecContext(ctx, `INSERT INTO bloques_contexto (id, sesion, bloque, tokens, fecha, usado_por)
		VALUES (?,?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET sesion=excluded.sesion, bloque=excluded.bloque,
		tokens=excluded.tokens, fecha=excluded.fecha, usado_por=excluded.usado_por`,
		r.ID, r.Sesion, string(r.Bloque), r.Tokens, ms(r.Fecha), string(r.UsadoPor))
	if err != nil {
		return fmt.Errorf("guardar el registro de contexto %s: %w", r.ID, err)
	}
	return nil
}

// BloquesContextoDe devuelve las filas del registro de la sesión, de la más
// antigua a la más nueva.
func (s *Store) BloquesContextoDe(ctx context.Context, sesion string) ([]domain.RegistroBloque, error) {
	filas, err := s.lec.QueryContext(ctx, `SELECT id, sesion, bloque, tokens, fecha, usado_por FROM bloques_contexto
		WHERE sesion = ? ORDER BY fecha, rowid`, sesion)
	if err != nil {
		return nil, fmt.Errorf("leer el registro de contexto de %s: %w", sesion, err)
	}
	defer filas.Close()
	var out []domain.RegistroBloque
	for filas.Next() {
		var r domain.RegistroBloque
		var bloque, uso string
		var fecha int64
		if err := filas.Scan(&r.ID, &r.Sesion, &bloque, &r.Tokens, &fecha, &uso); err != nil {
			return nil, err
		}
		r.Bloque, r.UsadoPor, r.Fecha = domain.BloqueContexto(bloque), domain.UsoBloque(uso), tiempo(fecha)
		out = append(out, r)
	}
	return out, filas.Err()
}

// ResumenBloquesContexto cuenta, por bloque, lo entregado y lo usado desde ese
// instante. Devuelve siempre una fila por cada bloque conocido, en su orden, con
// ceros si no hubo nada. Un uso cuenta como «de una sesión a la que se le ofreció»
// si esa sesión tenía una entrega del mismo bloque en el período y no posterior
// al uso.
func (s *Store) ResumenBloquesContexto(ctx context.Context, desde time.Time) ([]domain.ResumenBloque, error) {
	porBloque := map[domain.BloqueContexto]*domain.ResumenBloque{}
	var out []domain.ResumenBloque
	for _, b := range domain.BloquesContexto() {
		out = append(out, domain.ResumenBloque{Bloque: b})
	}
	for i := range out {
		porBloque[out[i].Bloque] = &out[i]
	}
	d := ms(desde)

	filas, err := s.lec.QueryContext(ctx, `SELECT bloque,
			COALESCE(SUM(usado_por = ''), 0),
			COUNT(DISTINCT CASE WHEN usado_por = '' THEN sesion END),
			COALESCE(SUM(CASE WHEN usado_por = '' THEN tokens ELSE 0 END), 0),
			COALESCE(SUM(usado_por = 'herramienta'), 0),
			COALESCE(SUM(usado_por = 'archivo'), 0),
			COALESCE(SUM(usado_por = 'aviso'), 0)
		FROM bloques_contexto WHERE fecha >= ? GROUP BY bloque`, d)
	if err != nil {
		return nil, fmt.Errorf("resumir el registro de contexto: %w", err)
	}
	for filas.Next() {
		var b string
		var r domain.ResumenBloque
		if err := filas.Scan(&b, &r.Entregas, &r.Sesiones, &r.Tokens, &r.UsosHerramienta, &r.UsosArchivo, &r.UsosAviso); err != nil {
			_ = filas.Close()
			return nil, err
		}
		if x, ok := porBloque[domain.BloqueContexto(b)]; ok {
			r.Bloque = x.Bloque
			r.UsosTotal = r.UsosHerramienta + r.UsosArchivo + r.UsosAviso
			*x = r
		}
	}
	if err := filas.Err(); err != nil {
		_ = filas.Close()
		return nil, err
	}
	_ = filas.Close()

	const ofrecido = `EXISTS (SELECT 1 FROM bloques_contexto e WHERE e.sesion = u.sesion AND e.bloque = u.bloque
		AND e.usado_por = '' AND e.fecha >= ? AND e.fecha <= u.fecha)`
	filas, err = s.lec.QueryContext(ctx, `SELECT u.bloque, COUNT(DISTINCT u.sesion) FROM bloques_contexto u
		WHERE u.usado_por <> '' AND u.fecha >= ? AND `+ofrecido+` GROUP BY u.bloque`, d, d)
	if err != nil {
		return nil, fmt.Errorf("resumir los usos del registro de contexto: %w", err)
	}
	for filas.Next() {
		var b string
		var n int
		if err := filas.Scan(&b, &n); err != nil {
			_ = filas.Close()
			return nil, err
		}
		if x, ok := porBloque[domain.BloqueContexto(b)]; ok {
			x.SesionesQueLoUsaron = n
		}
	}
	if err := filas.Err(); err != nil {
		_ = filas.Close()
		return nil, err
	}
	_ = filas.Close()

	filas, err = s.lec.QueryContext(ctx, `SELECT u.bloque, COUNT(*) FROM bloques_contexto u
		WHERE u.usado_por <> '' AND u.fecha >= ? AND NOT `+ofrecido+` GROUP BY u.bloque`, d, d)
	if err != nil {
		return nil, fmt.Errorf("resumir los usos sin entrega: %w", err)
	}
	defer filas.Close()
	for filas.Next() {
		var b string
		var n int
		if err := filas.Scan(&b, &n); err != nil {
			return nil, err
		}
		if x, ok := porBloque[domain.BloqueContexto(b)]; ok {
			x.UsosSinEntrega = n
		}
	}
	return out, filas.Err()
}

// PurgarBloquesContexto borra las filas del registro anteriores a antes.
// Devuelve cuántas borró.
func (s *Store) PurgarBloquesContexto(ctx context.Context, antes time.Time) (int, error) {
	r, err := s.esc.ExecContext(ctx, `DELETE FROM bloques_contexto WHERE fecha < ?`, ms(antes))
	if err != nil {
		return 0, fmt.Errorf("purgar el registro de contexto: %w", err)
	}
	n, _ := r.RowsAffected()
	return int(n), nil
}
