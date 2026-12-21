package main

import (
	"log/slog"

	adaptadorpm "github.com/antoniojosev/amnesia/internal/adapters/pm"
	"github.com/antoniojosev/amnesia/internal/entorno/contratos"
	"github.com/antoniojosev/amnesia/internal/entorno/descubrir"
	"github.com/antoniojosev/amnesia/internal/entorno/pmcliente"
	"github.com/antoniojosev/amnesia/internal/entorno/procesos"
	"github.com/antoniojosev/amnesia/internal/integraciones"
)

// configProcesos arma el criterio de procesos del daemon: integraciones.procesos
// de cada workspace sobre el del daemon, y el estado vigente de pm (sondeo
// barato y cacheado). Con pm apagado, o con procesos: propio, todo va por la
// implementación propia.
func configProcesos(integ *integraciones.Servicio) procesos.Config {
	return procesos.Config{
		Modo: func(workspace string) string {
			cfg, err := integ.Config(workspace)
			if err != nil { // workspace desconocido: lo del daemon
				cfg, _ = integ.Config("")
			}
			return cfg.ProcesosPedido()
		},
		EstadoPM: integ.EstadoPM,
		Log:      slog.Default(),
	}
}

// descubrirEntorno es el Descubrir de las tarjetas: el propio, y con pm vivo el
// propio enriquecido con la atribución de pm (dueño y unidad de cada proceso).
// pm es opcional: si PM_DAEMON_URL no es una URL válida se queda solo con lo
// propio, y la API de integraciones explica por qué.
//
// El adaptador de pm usa PS del cliente (pm v0.2.1).
func descubrirEntorno(integ *integraciones.Servicio) contratos.Descubrir {
	propio := &descubrir.Propio{}
	url, err := integ.Detector.URLPM()
	if err != nil {
		return propio
	}
	return &procesos.Descubrir{
		Config: configProcesos(integ),
		Propio: propio,
		PM:     &adaptadorpm.Descubrir{Cliente: pmcliente.Nuevo(url), Propio: propio},
	}
}

// puertosEntorno es el Puertos de los entornos: el propio (que alimenta el proxy
// del daemon) y, con pm vivo, el propio con el espejo de arriendos y rutas de
// pm. propios debe ser la misma instancia que usa el proxy: pm solo decora, no
// reemplaza. Sin una URL válida de pm se queda con lo propio.
func puertosEntorno(integ *integraciones.Servicio, propios contratos.Puertos) contratos.Puertos {
	url, err := integ.Detector.URLPM()
	if err != nil {
		return propios
	}
	return &procesos.Puertos{
		Config: configProcesos(integ),
		Propio: propios,
		PM:     &adaptadorpm.Puertos{Cliente: pmcliente.Nuevo(url), Propio: propios},
	}
}

// ejecutarEntorno es el Ejecutar de los entornos: el propio y, con pm vivo, pm
// para lanzar (run, stop y logs) con las unidades «pm:<nombre>». dirLogs es donde
// pm escribe los logs que la Spec no fija. Sin una URL válida de pm se queda con
// lo propio.
func ejecutarEntorno(integ *integraciones.Servicio, propio contratos.Ejecutar, dirLogs string) contratos.Ejecutar {
	url, err := integ.Detector.URLPM()
	if err != nil {
		return propio
	}
	return &procesos.Ejecutar{
		Config: configProcesos(integ),
		Propio: propio,
		PM:     &adaptadorpm.Ejecutor{Cliente: pmcliente.Nuevo(url), DirLogs: dirLogs},
	}
}
