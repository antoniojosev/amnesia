package integraciones

import (
	"context"
	"time"

	"github.com/antoniojosev/amnesia/internal/adapters/gh"
)

// TTLGitHub es cuánto vale lo que se sabe de la sesión de gh. Es más largo que
// el de la detección: gh comprueba cada token contra GitHub (red), y una sesión
// cambia poco. «Probar de nuevo» lo salta.
const TTLGitHub = time.Minute

// LoQueDaGitHub es lo que amnesia hace con gh: lo que se pierde sin él.
var LoQueDaGitHub = []string{
	"la pestaña PR de tarjetas e hilos: estado, checks y sus logs, revisiones y comentarios",
	"crear, actualizar, aprobar y fusionar el PR sin salir de amnesia",
	"el número y el estado del PR en el tablero y en la Mesa",
}

// GitHub es el estado de la integración con GitHub para un workspace (o el
// daemon): la CLI gh, la configuración con que corre y sus cuentas. Nunca
// lleva tokens.
type GitHub struct {
	gh.Sesion
	// ConfigDir es el GH_CONFIG_DIR del workspace; vacío = la configuración de
	// gh de quien corre el daemon.
	ConfigDir string `json:"config_dir,omitempty"`
	// Error dice por qué no se pudo preguntar a gh (sin red, salida rara…).
	Error string `json:"error,omitempty"`
	// Pierde es lo que no funciona mientras no haya gh con sesión.
	Pierde []string `json:"pierde"`
	// Consultado es cuándo se preguntó a gh.
	Consultado time.Time `json:"consultado"`
}

// Resumen es la fila de GitHub en la lista de integraciones.
func (g GitHub) Resumen() Estado {
	e := Estado{Version: g.Version}
	switch {
	case !g.Instalado:
		e.Motivo = "gh (la CLI de GitHub) no está instalado en este host"
	case g.ConSesion():
		e.Disponible = true
	case g.Error != "":
		e.Motivo = "no se pudo preguntar a gh: " + g.Error
	case len(g.Cuentas) > 0:
		e.Motivo = "gh tiene una cuenta, pero su token no sirve: hay que volver a iniciar sesión"
	default:
		e.Motivo = "gh no tiene sesión: falta «gh auth login»"
	}
	return e
}

type cacheGitHub struct {
	g     GitHub
	desde time.Time
}

// GitHub devuelve el estado de GitHub para un workspace (vacío = el daemon).
// Sin SesionGitHub configurado, nil. Cada configuración de gh tiene su caché:
// dos workspaces con el mismo GH_CONFIG_DIR comparten la respuesta.
func (s *Servicio) GitHub(ctx context.Context, workspace string, refrescar bool) *GitHub {
	if s.SesionGitHub == nil {
		return nil
	}
	dir := ""
	if workspace != "" && s.GhConfigDir != nil {
		dir = s.GhConfigDir(workspace)
	}
	s.muGH.Lock()
	defer s.muGH.Unlock()
	if c, ok := s.gh[dir]; ok {
		vigencia := TTLGitHub
		if refrescar {
			vigencia = s.MinEntreSondeos
			if vigencia <= 0 {
				vigencia = MinEntreSondeosPorDefecto
			}
		}
		if time.Since(c.desde) < vigencia {
			g := c.g
			return &g
		}
	}
	ses, err := s.SesionGitHub(context.WithoutCancel(ctx), dir)
	g := GitHub{Sesion: ses, ConfigDir: dir, Pierde: LoQueDaGitHub, Consultado: time.Now()}
	if g.Cuentas == nil {
		g.Cuentas = []gh.Cuenta{}
	}
	if err != nil {
		g.Error = err.Error()
	}
	if s.gh == nil {
		s.gh = map[string]cacheGitHub{}
	}
	s.gh[dir] = cacheGitHub{g: g, desde: g.Consultado}
	return &g
}
