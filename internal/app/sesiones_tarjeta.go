package app

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"github.com/antoniojosev/amnesia/internal/domain"
)

// AlmacenSesiones es lo que se necesita de la memoria para sembrar sesiones.
type AlmacenSesiones interface {
	SembrarSesiones(ctx context.Context, ses []domain.Sesion) (domain.Siembra, error)
}

// SembrarSesionesDeTablero lleva a la memoria del workspace las sesiones que
// las tarjetas del tablero tienen en su proyección (sesion.iniciada y
// sesion.terminada), para que cada id de Tarjeta.SesionIDs resuelva a una
// entidad Sesion. Es la migración de las tarjetas existentes: los eventos del
// hub no cambian y las tarjetas siguen mostrando sus sesiones. Es idempotente
// (se puede correr al arrancar cada vez) y devuelve cuántas sesiones eran
// nuevas para la memoria. Una sesión heredada inválida se salta una a una y se
// registra en Warn con su cuenta; no impide sembrar las demás.
func (s *Servicio) SembrarSesionesDeTablero(ctx context.Context, tablero, workspace string, alm AlmacenSesiones) (int, error) {
	if strings.TrimSpace(workspace) == "" {
		return 0, fmt.Errorf("sembrar sesiones de %s: falta el workspace", tablero)
	}
	ts, err := s.hub.Tarjetas(tablero)
	if err != nil {
		return 0, err
	}
	var ses []domain.Sesion
	for _, t := range ts {
		for _, se := range domain.SesionesDeTarjeta(workspace, t) {
			if se.ID == "" || se.Inicio.IsZero() { // evento incompleto: no hay qué sembrar
				continue
			}
			ses = append(ses, se)
		}
	}
	res, err := alm.SembrarSesiones(ctx, ses)
	if err != nil {
		return 0, err
	}
	if len(res.Omitidas) > 0 {
		detalle := make([]string, len(res.Omitidas))
		for i, o := range res.Omitidas {
			detalle[i] = fmt.Sprintf("%q: %v", o.ID, o.Err)
		}
		slog.Default().Warn("sesiones heredadas inválidas omitidas al sembrar la memoria",
			"workspace", workspace, "tablero", tablero, "omitidas", len(res.Omitidas), "detalle", detalle)
	}
	return res.Nuevas, nil
}
