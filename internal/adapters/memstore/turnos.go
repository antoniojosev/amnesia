package memstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/antoniojosev/amnesia/internal/domain"
)

// GuardarTurno da de alta el turno o reemplaza el de la misma (sesión, n). Se
// usa dos veces por turno: al registrar el mensaje de la persona (sin
// respuesta) y al completarlo con la respuesta del agente.
func (s *Store) GuardarTurno(ctx context.Context, t domain.Turno) error {
	if err := t.Validar(); err != nil {
		return err
	}
	_, err := s.esc.ExecContext(ctx, `INSERT INTO turnos (sesion, n, ts, prompt, respuesta, archivos) VALUES (?,?,?,?,?,?)
		ON CONFLICT(sesion, n) DO UPDATE SET ts=excluded.ts, prompt=excluded.prompt,
		respuesta=excluded.respuesta, archivos=excluded.archivos`,
		t.Sesion, t.N, ms(t.TS), t.Prompt, t.Respuesta, listaJSON(t.Archivos))
	if err != nil {
		return fmt.Errorf("guardar turno %s#%d: %w", t.Sesion, t.N, err)
	}
	return nil
}

// Turnos devuelve los turnos de una sesión, en orden.
func (s *Store) Turnos(ctx context.Context, sesion string) ([]domain.Turno, error) {
	filas, err := s.lec.QueryContext(ctx,
		`SELECT sesion, n, ts, prompt, respuesta, archivos FROM turnos WHERE sesion = ? ORDER BY n`, sesion)
	if err != nil {
		return nil, err
	}
	defer filas.Close()
	out := []domain.Turno{}
	for filas.Next() {
		var t domain.Turno
		var ts int64
		var archivos string
		if err := filas.Scan(&t.Sesion, &t.N, &ts, &t.Prompt, &t.Respuesta, &archivos); err != nil {
			return nil, err
		}
		t.TS, t.Archivos = tiempo(ts), jsonLista(archivos)
		out = append(out, t)
	}
	return out, filas.Err()
}

// UltimoTurno devuelve el turno de mayor n de la sesión; ok es false si la
// sesión aún no tiene turnos.
func (s *Store) UltimoTurno(ctx context.Context, sesion string) (t domain.Turno, ok bool, err error) {
	var ts int64
	var archivos string
	err = s.lec.QueryRowContext(ctx,
		`SELECT sesion, n, ts, prompt, respuesta, archivos FROM turnos WHERE sesion = ? ORDER BY n DESC LIMIT 1`, sesion).
		Scan(&t.Sesion, &t.N, &ts, &t.Prompt, &t.Respuesta, &archivos)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.Turno{}, false, nil
	}
	if err != nil {
		return domain.Turno{}, false, err
	}
	t.TS, t.Archivos = tiempo(ts), jsonLista(archivos)
	return t, true, nil
}

// ResultadoTurno es un turno hallado por texto.
type ResultadoTurno struct {
	Turno domain.Turno
	Rank  float64 // bm25: más negativo = más relevante
}

// BuscarTurnos busca texto en lo que dijeron la persona y el agente, solo en
// las sesiones del workspace. Los más relevantes primero; q vacío no devuelve nada.
func (s *Store) BuscarTurnos(ctx context.Context, workspace, q string, limiteN int) ([]ResultadoTurno, error) {
	fts := consultaFTS(q, false)
	if fts == "" {
		return []ResultadoTurno{}, nil
	}
	filas, err := s.lec.QueryContext(ctx, `SELECT t.sesion, t.n, t.ts, t.prompt, t.respuesta, t.archivos, bm25(turnos_fts)
		FROM turnos_fts JOIN turnos t ON t.rid = turnos_fts.rowid
		JOIN sesiones s ON s.id = t.sesion
		WHERE turnos_fts MATCH ? AND s.workspace = ?
		ORDER BY bm25(turnos_fts), t.ts DESC LIMIT ?`, fts, workspace, limite(limiteN, 20))
	if err != nil {
		return nil, fmt.Errorf("buscar turnos: %w", err)
	}
	defer filas.Close()
	out := []ResultadoTurno{}
	for filas.Next() {
		var r ResultadoTurno
		var ts int64
		var archivos string
		if err := filas.Scan(&r.Turno.Sesion, &r.Turno.N, &ts, &r.Turno.Prompt, &r.Turno.Respuesta, &archivos, &r.Rank); err != nil {
			return nil, err
		}
		r.Turno.TS, r.Turno.Archivos = tiempo(ts), jsonLista(archivos)
		out = append(out, r)
	}
	return out, filas.Err()
}
