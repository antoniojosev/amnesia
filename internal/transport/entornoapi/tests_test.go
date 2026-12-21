package entornoapi

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/entorno/manifiesto"
	"github.com/antoniojosev/amnesia/internal/entorno/pruebas"
)

// POST …/entorno/tests corre el comando del manifiesto y responde el resultado
// con su resumen; la tarjeta recibe la línea en su bitácora, con las dos formas
// de ruta.
func TestTestsPorLaAPI(t *testing.T) {
	m := montarMundo(t)
	m.ents.PasoTests = 10 * time.Millisecond
	m.manifiesto(manifiesto.Manifiesto{
		Nivel: manifiesto.NivelObservar,
		Tests: `sh -c 'echo "Tests:       1 failed, 42 passed, 43 total"; exit 1'`,
	})

	for _, ruta := range []string{rutaEntorno + "/tests", rutaTablero + "/tests"} {
		c, _, cuerpo := m.post(ruta, "")
		if c != http.StatusOK {
			t.Fatalf("%s: %d %s", ruta, c, cuerpo)
		}
		var res app.ResultadoTests
		if err := json.Unmarshal([]byte(cuerpo), &res); err != nil {
			t.Fatal(err)
		}
		if res.Linea != "tests: 42 ok, 1 falló" || res.Estado != pruebas.EstadoFallo || res.Ok != 42 || res.Fallo != 1 || res.Repo != "api" || res.Log != "tests" {
			t.Errorf("%s: %+v", ruta, res)
		}
	}
	tj, err := m.hub.Tarjeta("per", "PER-001")
	if err != nil {
		t.Fatal(err)
	}
	if len(tj.Bitacora) != 2 || !strings.HasPrefix(tj.Bitacora[0].Texto, "tests: 42 ok, 1 falló") {
		t.Errorf("bitácora de la tarjeta: %+v", tj.Bitacora)
	}
	// El cuerpo solo elige el repo: un campo de más (un comando) se rechaza.
	if c, _, _ := m.post(rutaEntorno+"/tests", `{"comando":"rm -rf /"}`); c != http.StatusBadRequest {
		t.Errorf("un cuerpo con campos de más es un 400: %d", c)
	}
	if c, _, cuerpo := m.post(rutaEntorno+"/tests", `{"repo":"web"}`); c != http.StatusConflict || !strings.Contains(cuerpo, "web") {
		t.Errorf("un repo sin worktree es un 409: %d %s", c, cuerpo)
	}
}

func TestTestsPorLaAPIErrores(t *testing.T) {
	m := montarMundo(t)
	m.ents.PasoTests = 10 * time.Millisecond

	// Sin tests: en el manifiesto.
	m.manifiesto(manifiesto.Manifiesto{Nivel: manifiesto.NivelObservar})
	if c, _, cuerpo := m.post(rutaEntorno+"/tests", ""); c != http.StatusConflict || !strings.Contains(cuerpo, "no declara tests") {
		t.Errorf("sin tests: %d %s", c, cuerpo)
	}
	// Un programa que no existe: 422, el manifiesto está mal.
	m.manifiesto(manifiesto.Manifiesto{Nivel: manifiesto.NivelObservar, Tests: "un-programa-que-no-existe-amnesia"})
	if c, _, cuerpo := m.post(rutaEntorno+"/tests", ""); c != http.StatusUnprocessableEntity {
		t.Errorf("no arranca: %d %s", c, cuerpo)
	}
	// Una tarjeta que no existe.
	if c, _, _ := m.post("/api/tarjetas/per/PER-999/entorno/tests", ""); c != http.StatusNotFound {
		t.Errorf("tarjeta inexistente: %d", c)
	}
	// Una segunda petición mientras corre la primera: 409. El script avisa con un
	// archivo en el worktree cuando ya está corriendo.
	m.manifiesto(manifiesto.Manifiesto{Nivel: manifiesto.NivelObservar, Tests: `sh -c 'touch corriendo; sleep 1; echo "Tests: 1 passed, 1 total"'`})
	hecho := make(chan int, 1)
	go func() { c, _, _ := m.post(rutaEntorno+"/tests", ""); hecho <- c }()
	fin := time.Now().Add(10 * time.Second)
	for {
		if _, err := os.Stat(filepath.Join(m.wt, "corriendo")); err == nil {
			break
		}
		if time.Now().After(fin) {
			t.Fatal("la primera corrida no arrancó")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if c, _, cuerpo := m.post(rutaEntorno+"/tests", ""); c != http.StatusConflict || !strings.Contains(cuerpo, "ya está corriendo") {
		t.Errorf("una segunda corrida a la vez debe ser un 409: %d %s", c, cuerpo)
	}
	if c := <-hecho; c != http.StatusOK {
		t.Errorf("la primera termina bien: %d", c)
	}
}
