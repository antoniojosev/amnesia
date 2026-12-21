package main

import (
	"path/filepath"

	"github.com/antoniojosev/amnesia/internal/adapters/kip"
	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/config"
	"github.com/antoniojosev/amnesia/internal/integraciones"
)

// montarSecretos arma los secretos de los entornos (E3.2): el .env del workspace
// por defecto, el comando de integraciones.secretos.cargar si lo hay, el preset
// de kip para compartir e importar y los proveedores por comando que el
// workspace configure. Todo es opcional: sin configuración el entorno recibe el
// .env del workspace (si existe) y compartir e importar responden que no hay
// proveedor, con cómo activarlo.
//
// Los enlaces compartidos se recuerdan, sin su clave, en <home>/secretos.
func montarSecretos(tr *app.Trabajo, integ *integraciones.Servicio, rutas config.RutasAmnesia) *app.SecretosEntorno {
	ad := kip.Nuevo(kip.Config{})
	return &app.SecretosEntorno{
		Trabajo: tr,
		Config:  integ.Config,
		Kip:     func(ruta string) app.SecretosPreset { return ad.Secretos(ruta) },
		Dir:     filepath.Join(rutas.Home, "secretos"),
	}
}
