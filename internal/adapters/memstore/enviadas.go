package memstore

import (
	"context"
	"fmt"
	"strings"
)

// Lo que ya recibió cada sesión (tabla enviadas): el paquete de arranque y las
// sugerencias por mensaje anotan aquí las observaciones que mandaron, para no
// repetirlas en la misma sesión.

// MarcarEnviadas anota que la sesión ya recibió estas observaciones. Es
// idempotente: repetir un id no hace nada.
func (s *Store) MarcarEnviadas(ctx context.Context, sesion string, ids []string) error {
	if strings.TrimSpace(sesion) == "" || len(ids) == 0 {
		return nil
	}
	tx, err := s.esc.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, id := range ids {
		if id == "" {
			continue
		}
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO enviadas (sesion, observacion) VALUES (?, ?)`, sesion, id); err != nil {
			return fmt.Errorf("anotar la observación %s como enviada a %s: %w", id, sesion, err)
		}
	}
	return tx.Commit()
}

// DesmarcarEnviadas deshace MarcarEnviadas: para cuando se anotó una entrega que
// al final no se hizo (se pasó el plazo).
func (s *Store) DesmarcarEnviadas(ctx context.Context, sesion string, ids []string) error {
	if strings.TrimSpace(sesion) == "" || len(ids) == 0 {
		return nil
	}
	tx, err := s.esc.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, id := range ids {
		if _, err := tx.ExecContext(ctx, `DELETE FROM enviadas WHERE sesion = ? AND observacion = ?`, sesion, id); err != nil {
			return fmt.Errorf("deshacer la anotación de %s para %s: %w", id, sesion, err)
		}
	}
	return tx.Commit()
}

// Enviadas devuelve los ids de las observaciones que la sesión ya recibió.
func (s *Store) Enviadas(ctx context.Context, sesion string) (map[string]bool, error) {
	filas, err := s.lec.QueryContext(ctx, `SELECT observacion FROM enviadas WHERE sesion = ?`, sesion)
	if err != nil {
		return nil, fmt.Errorf("leer lo enviado a %s: %w", sesion, err)
	}
	defer filas.Close()
	out := map[string]bool{}
	for filas.Next() {
		var id string
		if err := filas.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, filas.Err()
}
