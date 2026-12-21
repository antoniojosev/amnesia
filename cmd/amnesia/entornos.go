package main

import (
	"path/filepath"
	"time"

	"github.com/antoniojosev/amnesia/internal/adapters/docker"
	"github.com/antoniojosev/amnesia/internal/adapters/git"
	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/config"
	"github.com/antoniojosev/amnesia/internal/entorno/contratos"
	"github.com/antoniojosev/amnesia/internal/entorno/ejecutar"
	"github.com/antoniojosev/amnesia/internal/entorno/manifiesto"
	"github.com/antoniojosev/amnesia/internal/entorno/nivel"
	puertosentorno "github.com/antoniojosev/amnesia/internal/entorno/puertos"
	"github.com/antoniojosev/amnesia/internal/integraciones"
	"github.com/antoniojosev/amnesia/internal/workspace"
)

// montarEntornos arma el ciclo de vida de los entornos de las tarjetas: el
// ejecutor propio de procesos (con pm delante si está vivo y el workspace lo
// pide), los tres niveles de arranque y el motor de Docker Compose. Docker es
// opcional: sin él un entorno compose queda «no_disponible» con su motivo.
//
// Lo que amnesia genera por entorno (logs, override de compose) va a
// <home>/entornos/<workspace>/<slug>; el registro de las unidades del ejecutor,
// que permite readoptarlas tras un reinicio, a <home>/ejecutar.
func montarEntornos(tr *app.Trabajo, integ *integraciones.Servicio, manifiestos *manifiesto.Servicio, rutas config.RutasAmnesia) (*app.Entornos, error) {
	dirEntornos := filepath.Join(rutas.Home, "entornos")
	propio, err := ejecutar.Nuevo(ejecutar.Config{
		Dir:     filepath.Join(rutas.Home, "ejecutar"),
		Entorno: entornoDeSpec(tr),
	})
	if err != nil {
		return nil, err
	}
	ej := ejecutarEntorno(integ, propio, filepath.Join(dirEntornos, ".pm-logs"))
	dk := &docker.CLI{}
	receta := nivel.NuevaReceta(tr.Descubrir)
	receta.Entorno = entornoDeReceta(tr)
	return &app.Entornos{
		Trabajo: tr, Manifiestos: manifiestos,
		Proceso: nivel.NuevoProceso(ej), Compose: nivel.NuevoCompose(dk), Receta: receta,
		Ejecutar: ej, Docker: dk, Dir: dirEntornos,
		// Git crea el worktree de la base con la que se compara una tarjeta; con
		// margen: el primer checkout de un repo grande tarda.
		Git: git.Cliente{Timeout: 5 * time.Minute},
	}, nil
}

// entornoDeSpec arma el entorno de un proceso lanzado para una tarjeta: el
// mínimo del workspace del dueño con la identidad de ese workspace (claude, gh,
// variables propias) más lo que pide el Spec. Nunca hereda el entorno del daemon.
func entornoDeSpec(tr *app.Trabajo) func(contratos.Spec) []string {
	return func(s contratos.Spec) []string {
		if ws, ok := tr.WorkspacePorNombre(puertosentorno.WorkspaceDe(s.Dueño)); ok {
			return workspace.EntornoProceso(ws, s.Env)
		}
		return workspace.EntornoMinimo(s.Env)
	}
}

// entornoDeReceta es lo mismo para los verbos de una receta, que reciben
// AMNESIA_WORKSPACE en el extra.
func entornoDeReceta(tr *app.Trabajo) func(map[string]string) []string {
	return func(extra map[string]string) []string {
		if ws, ok := tr.WorkspacePorNombre(extra["AMNESIA_WORKSPACE"]); ok {
			return workspace.EntornoProceso(ws, extra)
		}
		return workspace.EntornoMinimo(extra)
	}
}
