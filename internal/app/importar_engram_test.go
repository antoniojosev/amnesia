package app

import (
	"errors"
	"strings"
	"testing"

	"github.com/antoniojosev/amnesia/internal/adapters/engram"
	"github.com/antoniojosev/amnesia/internal/memoria"
)

// El repo de «proyecto=ws:repo» debe estar declarado en el workspace: un error de
// tipeo no se guarda en todas las observaciones y sesiones importadas.
func TestImportarEngramExigeQueElRepoDelMapaEsteDeclarado(t *testing.T) {
	e := entornoHilos(t) // personal declara catalogo (gestionado) y api (contexto)
	exp := engram.Exportacion{Observaciones: []engram.Observacion{
		{ID: 1, SyncID: "o1", Tipo: "decision", Titulo: "Algo", Contenido: "texto", Creada: "2026-07-22 22:30:14"},
	}}
	proy := "x"
	exp.Observaciones[0].Proyecto = &proy

	for nombre, mapa := range map[string]string{"con un error de tipeo": "x=personal:igstroe", "de otro workspace": "x=personal:core"} {
		m, _ := memoria.ParsearMapaEngram([]string{mapa})
		_, err := e.tr.ImportarEngram(e.ctx, exp, m, false)
		if !errors.Is(err, ErrPeticionMemoria) || !strings.Contains(err.Error(), "personal") {
			t.Fatalf("%s: esperaba ErrPeticionMemoria con el workspace, vino %v", nombre, err)
		}
		if e.tr.Memoria.Existe("personal") {
			t.Fatalf("%s: no se escribe nada si el mapa tiene un repo que no existe", nombre)
		}
	}
	// También en la simulación (el informe no puede prometer un import que luego falla).
	m, _ := memoria.ParsearMapaEngram([]string{"x=personal:igstroe"})
	if _, err := e.tr.ImportarEngram(e.ctx, exp, m, true); !errors.Is(err, ErrPeticionMemoria) {
		t.Fatalf("simulación: %v", err)
	}

	// Gestionado, de contexto o sin repo: bien.
	for _, ok := range []string{"x=personal:catalogo", "x=personal:api", "x=personal"} {
		m, _ := memoria.ParsearMapaEngram([]string{ok})
		inf, err := e.tr.ImportarEngram(e.ctx, exp, m, false)
		if err != nil || inf.Observaciones.Total != 1 {
			t.Fatalf("%s: %+v %v", ok, inf, err)
		}
	}
}
