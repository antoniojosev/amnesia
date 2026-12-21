package main

import (
	"context"

	"github.com/antoniojosev/amnesia/internal/adapters/gh"
	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/config"
	"github.com/antoniojosev/amnesia/internal/entorno/ejecutar"
	"github.com/antoniojosev/amnesia/internal/integraciones"
)

// servicioIntegraciones monta GET /api/integraciones: la configuración del
// daemon (config.yaml) más la de cada workspace cargado. Los workspaces se
// consultan en cada petición, así que uno creado desde la interfaz cuenta sin
// reiniciar.
func servicioIntegraciones(cfg config.Config, tr *app.Trabajo) *integraciones.Servicio {
	return &integraciones.Servicio{
		Daemon: cfg.Integraciones,
		Workspace: func(nombre string) (integraciones.Config, bool) {
			for _, ws := range tr.Workspaces() {
				if ws.Nombre == nombre {
					return ws.Integraciones, true
				}
			}
			return integraciones.Config{}, false
		},
		Detector: &integraciones.Detector{Systemd: sondeoSystemd},
		SesionGitHub: func(ctx context.Context, dir string) (gh.Sesion, error) {
			return gh.Cliente{}.Sesion(ctx, dir)
		},
		GhConfigDir: func(nombre string) string {
			for _, ws := range tr.Workspaces() {
				if ws.Nombre == nombre {
					return ws.Identidad.GhConfigDir
				}
			}
			return ""
		},
	}
}

// sondeoSystemd usa el sondeo fino de ejecutar (scope, memoria y CPU delegados
// al usuario) en vez del básico del detector.
func sondeoSystemd(ctx context.Context) integraciones.Estado {
	c := ejecutar.Detectar(ctx)
	return integraciones.Estado{
		Disponible: c.Scope,
		Motivo:     c.Motivo,
		Detalle:    map[string]bool{"scope": c.Scope, "memoria": c.Memoria, "cpu": c.CPU},
	}
}
