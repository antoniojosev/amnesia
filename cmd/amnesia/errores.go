package main

import (
	"path/filepath"

	"github.com/antoniojosev/amnesia/internal/adapters/trapline"
	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/config"
	"github.com/antoniojosev/amnesia/internal/entorno/contratos"
	"github.com/antoniojosev/amnesia/internal/integraciones"
)

// montarErrores arma la herramienta de errores de los entornos (E3.1): el
// adaptador de trapline (su subproceso corre por el mismo ejecutor que los
// entornos, con su base en <home>/trapline) y los proveedores por comando que
// el workspace configure. Es opcional: sin integraciones.errores en la
// configuración no hace nada, y con trapline configurado pero sin instalar, la
// API lo dice y explica cómo instalarlo.
//
// El enlace de cada entorno con su proyecto se guarda en <home>/errores.
func montarErrores(tr *app.Trabajo, integ *integraciones.Servicio, ej contratos.Ejecutar, rutas config.RutasAmnesia) *app.ErroresEntorno {
	ad := trapline.Nuevo(trapline.Config{
		Dir:      filepath.Join(rutas.Home, "trapline"),
		Ejecutar: ej,
	})
	return &app.ErroresEntorno{
		Trabajo:  tr,
		Config:   integ.Config,
		Trapline: func(ruta string) app.ErroresPreset { return ad.Errores(ruta) },
		Dir:      filepath.Join(rutas.Home, "errores"),
	}
}
