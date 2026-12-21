package main

import (
	"context"
	"testing"

	"github.com/antoniojosev/amnesia/internal/entorno/contratos"

	"github.com/antoniojosev/amnesia/internal/entorno/contratos/fakes"
	"github.com/antoniojosev/amnesia/internal/entorno/descubrir"
	"github.com/antoniojosev/amnesia/internal/entorno/procesos"
	puertosentorno "github.com/antoniojosev/amnesia/internal/entorno/puertos"
	"github.com/antoniojosev/amnesia/internal/integraciones"
)

func TestDescubrirEntornoSinUrlValidaDePmUsaLoPropio(t *testing.T) {
	integ := &integraciones.Servicio{Detector: &integraciones.Detector{Getenv: func(string) string { return "no es una url" }}}
	if _, ok := descubrirEntorno(integ).(*descubrir.Propio); !ok {
		t.Fatal("con PM_DAEMON_URL inválida debe quedarse solo con lo propio")
	}
	integ = &integraciones.Servicio{Detector: &integraciones.Detector{Getenv: func(string) string { return "" }}}
	if _, ok := descubrirEntorno(integ).(*procesos.Descubrir); !ok {
		t.Fatal("con la URL por defecto debe poder usar pm cuando responda")
	}
}

func TestConfigProcesosCombinaDaemonYWorkspace(t *testing.T) {
	integ := &integraciones.Servicio{
		Daemon: integraciones.Config{Procesos: integraciones.ProcesosPropio},
		Workspace: func(n string) (integraciones.Config, bool) {
			if n == "nimbo" {
				return integraciones.Config{Procesos: integraciones.ProcesosPM}, true
			}
			return integraciones.Config{}, n == "vacio"
		},
		Detector: &integraciones.Detector{},
	}
	c := configProcesos(integ)
	for ws, want := range map[string]string{"": "propio", "nimbo": "pm", "vacio": "propio", "desconocido": "propio"} {
		if got := c.Modo(ws); got != want {
			t.Errorf("modo de %q = %q, se esperaba %q", ws, got, want)
		}
	}
	// Sin pm vivo, ni «pm» lo usa: el estado sale del sondeo de pm cacheado.
	integ.Detector = &integraciones.Detector{Getenv: func(string) string { return "http://127.0.0.1:1" }}
	if c.UsaPM(context.Background(), "nimbo") {
		t.Fatal("sin pm en ese puerto no se usa pm, ni pidiéndolo")
	}
}

func TestPuertosYEjecutarEntornoDecoranLoPropio(t *testing.T) {
	invalida := &integraciones.Servicio{Detector: &integraciones.Detector{Getenv: func(string) string { return "no es una url" }}}
	propios := puertosentorno.Nuevo(puertosentorno.Config{})
	if puertosEntorno(invalida, propios) != contratos.Puertos(propios) {
		t.Fatal("con PM_DAEMON_URL inválida Puertos es lo propio, sin selector")
	}
	propioEj := &fakes.Ejecutar{}
	if ejecutarEntorno(invalida, propioEj, t.TempDir()) != contratos.Ejecutar(propioEj) {
		t.Fatal("con PM_DAEMON_URL inválida Ejecutar es lo propio, sin selector")
	}
	porDefecto := &integraciones.Servicio{Detector: &integraciones.Detector{Getenv: func(string) string { return "" }}}
	sel, ok := puertosEntorno(porDefecto, propios).(*procesos.Puertos)
	if !ok || sel.Propio != contratos.Puertos(propios) {
		t.Fatalf("Puertos debe decorar la misma instancia propia: %T", sel)
	}
	if _, ok := ejecutarEntorno(porDefecto, propioEj, t.TempDir()).(*procesos.Ejecutar); !ok {
		t.Fatal("Ejecutar debe poder usar pm cuando responda")
	}
}
