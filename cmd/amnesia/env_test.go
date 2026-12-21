package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/entorno/pruebas"
)

// daemonEntorno responde las rutas del entorno de una tarjeta con el estado que
// se le diga y guarda lo que recibe.
type daemonEntorno struct {
	estado domain.Entorno
	rutas  []string
	cuerpo map[string]any
}

func montarDaemonEntorno(t *testing.T, en domain.Entorno) (*daemonEntorno, string) {
	t.Helper()
	d := &daemonEntorno{estado: en}
	mux := http.NewServeMux()
	responder := func(w http.ResponseWriter, r *http.Request) {
		d.rutas = append(d.rutas, r.Method+" "+r.URL.Path)
		d.cuerpo = nil
		if r.Method == http.MethodPost {
			_ = json.NewDecoder(r.Body).Decode(&d.cuerpo)
		}
		_ = json.NewEncoder(w).Encode(d.estado)
	}
	mux.HandleFunc("/api/tableros/{t}/tarjetas/{id}/entorno", responder)
	mux.HandleFunc("/api/tableros/{t}/tarjetas/{id}/entorno/{verbo}", func(w http.ResponseWriter, r *http.Request) {
		if r.PathValue("verbo") == "accion" && d.estado.Estado == domain.EntornoApagado {
			w.WriteHeader(http.StatusConflict)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "el entorno no está en marcha: arráncalo primero con up"})
			return
		}
		responder(w, r)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	home := t.TempDir()
	cfg := "host: h\nlisten: " + strings.TrimPrefix(srv.URL, "http://") + "\n"
	if err := os.WriteFile(filepath.Join(home, "config.yaml"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	return d, home
}

func entornoListo() domain.Entorno {
	return domain.Entorno{
		Tipo: "receta", Slug: "per-001", URL: "http://per-001.localhost:9810", Estado: domain.EntornoListo,
		App:        &domain.App{Puerto: 4301, URL: "http://localhost:4301"},
		Manifiesto: &domain.Manifiesto{Origen: "propio", Nivel: 3},
		Lanzados:   []domain.Lanzado{{Nombre: "per-001", Tipo: "receta", Log: "/x/receta.log"}},
		Acciones:   []string{"Recargar datos", "Sembrar"},
		Observados: []domain.Miembro{{Tipo: "proceso", PID: 7, Nombre: "node", Puertos: []int{4301}, Origen: "etiqueta"}},
	}
}

func TestEnvUp(t *testing.T) {
	d, home := montarDaemonEntorno(t, entornoListo())
	out, err := correr(t, home, "env", "up", "per", "PER-001", "--repo", "api")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got := d.rutas[0]; got != "POST /api/tableros/per/tarjetas/PER-001/entorno/up" {
		t.Errorf("ruta: %s", got)
	}
	if d.cuerpo["repo"] != "api" || d.cuerpo["esperar"] != true {
		t.Errorf("por defecto espera a que esté listo: %v", d.cuerpo)
	}
	for _, quiero := range []string{"per-001: listo", "http://per-001.localhost:9810", "http://localhost:4301", "nivel 3 (propio)", "lanzado:   per-001 (receta)", "observados: 1", "node", "Recargar datos, Sembrar"} {
		if !strings.Contains(out, quiero) {
			t.Errorf("la salida no dice %q:\n%s", quiero, out)
		}
	}

	if _, err := correr(t, home, "env", "up", "per", "PER-001", "--no-wait"); err != nil {
		t.Fatal(err)
	}
	if _, hay := d.cuerpo["esperar"]; hay {
		t.Errorf("con --no-esperar no se pide esperar: %v", d.cuerpo)
	}
	if _, err := correr(t, home, "env", "up", "per"); err == nil {
		t.Error("faltan argumentos")
	}
}

// up sale con error si el entorno no quedó en pie, para que un script lo vea.
func TestEnvUpFalla(t *testing.T) {
	for estado, motivo := range map[string]string{domain.EntornoCaido: "falta la base", domain.EntornoNoDisponible: "Docker no responde"} {
		_, home := montarDaemonEntorno(t, domain.Entorno{Slug: "per-001", Estado: estado, Motivo: motivo})
		out, err := correr(t, home, "env", "up", "per", "PER-001")
		if err == nil || !strings.Contains(err.Error(), motivo) || !strings.Contains(err.Error(), estado) {
			t.Errorf("%s: el error debe decir el estado y el motivo: %v", estado, err)
		}
		if !strings.Contains(out, "per-001: "+estado+" ("+motivo+")") {
			t.Errorf("%s: la salida: %s", estado, out)
		}
	}
}

func TestEnvDownDestroyYStatus(t *testing.T) {
	d, home := montarDaemonEntorno(t, domain.Entorno{Slug: "per-001", Estado: domain.EntornoApagado})
	for verbo, ruta := range map[string]string{
		"down":    "POST /api/tableros/per/tarjetas/PER-001/entorno/down",
		"destroy": "POST /api/tableros/per/tarjetas/PER-001/entorno/destroy",
		"status":  "GET /api/tableros/per/tarjetas/PER-001/entorno",
	} {
		out, err := correr(t, home, "env", verbo, "per", "PER-001")
		if err != nil || !strings.Contains(out, "per-001: apagado") {
			t.Fatalf("%s: %v\n%s", verbo, err, out)
		}
		if got := d.rutas[len(d.rutas)-1]; got != ruta {
			t.Errorf("%s: ruta %s, quiero %s", verbo, got, ruta)
		}
	}

	d.estado = entornoListo()
	out, err := correr(t, home, "env", "status", "per", "PER-001", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var en domain.Entorno
	if err := json.Unmarshal([]byte(out), &en); err != nil || en.Estado != domain.EntornoListo || len(en.Acciones) != 2 {
		t.Fatalf("--json: %v\n%s", err, out)
	}
	// El alias en español.
	if out, err := correr(t, home, "entorno", "status", "per", "PER-001"); err != nil || !strings.Contains(out, "per-001: listo") {
		t.Fatalf("alias: %v\n%s", err, out)
	}
}

func TestEnvAccion(t *testing.T) {
	d, home := montarDaemonEntorno(t, entornoListo())
	// Sin nombre lista las del entorno.
	out, err := correr(t, home, "env", "accion", "per", "PER-001")
	if err != nil || !strings.Contains(out, "Recargar datos") || !strings.Contains(out, "Sembrar") {
		t.Fatalf("lista: %v\n%s", err, out)
	}
	if got := d.rutas[len(d.rutas)-1]; got != "GET /api/tableros/per/tarjetas/PER-001/entorno" {
		t.Errorf("listar no ejecuta nada: %s", got)
	}
	// Con nombre lo pide por su nombre (que puede llevar espacios).
	out, err = correr(t, home, "env", "accion", "per", "PER-001", "Recargar datos")
	if err != nil || !strings.Contains(out, `Acción "Recargar datos" hecha`) {
		t.Fatalf("acción: %v\n%s", err, out)
	}
	if got := d.rutas[len(d.rutas)-1]; got != "POST /api/tableros/per/tarjetas/PER-001/entorno/accion" || d.cuerpo["nombre"] != "Recargar datos" {
		t.Errorf("acción: %s %v", got, d.cuerpo)
	}
	// El error del daemon llega tal cual.
	d.estado = domain.Entorno{Estado: domain.EntornoApagado}
	if _, err := correr(t, home, "env", "accion", "per", "PER-001", "Sembrar"); err == nil || !strings.Contains(err.Error(), "no está en marcha") {
		t.Errorf("el error del daemon: %v", err)
	}
	// Un entorno sin acciones lo dice.
	out, err = correr(t, home, "env", "accion", "per", "PER-001")
	if err != nil || !strings.Contains(out, "no tiene acciones") {
		t.Errorf("sin acciones: %v\n%s", err, out)
	}
}

// env tests pide POST …/entorno/tests, imprime el resumen y los fallos y sale
// con error si los tests no pasaron, para que un script lo vea.
func TestEnvTests(t *testing.T) {
	var ruta string
	var cuerpo map[string]any
	res := app.ResultadoTests{Tarjeta: "PER-001", Repo: "api", Linea: "tests: 42 ok, 1 falló", Log: "tests"}
	res.Resultado = pruebas.Resultado{
		Estado: pruebas.EstadoFallo,
		Conteo: pruebas.Conteo{Contado: true, Ok: 42, Fallo: 1, Fallidos: []string{"TestB"}},
		Avisos: []string{"sin límite de CPU"},
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/tableros/{t}/tarjetas/{id}/entorno/tests", func(w http.ResponseWriter, r *http.Request) {
		ruta = r.Method + " " + r.URL.Path
		cuerpo = nil
		_ = json.NewDecoder(r.Body).Decode(&cuerpo)
		_ = json.NewEncoder(w).Encode(res)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	home := t.TempDir()
	cfg := "host: h\nlisten: " + strings.TrimPrefix(srv.URL, "http://") + "\n"
	if err := os.WriteFile(filepath.Join(home, "config.yaml"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}

	out, err := correr(t, home, "env", "tests", "per", "PER-001", "--repo", "api")
	if err == nil || !strings.Contains(err.Error(), "no pasaron") {
		t.Fatalf("con un fallo sale con error: %v", err)
	}
	if ruta != "POST /api/tableros/per/tarjetas/PER-001/entorno/tests" || cuerpo["repo"] != "api" {
		t.Errorf("petición: %s %v", ruta, cuerpo)
	}
	for _, quiero := range []string{"tests: 42 ok, 1 falló", "fallaron: TestB", "sin límite de CPU"} {
		if !strings.Contains(out, quiero) {
			t.Errorf("la salida no dice %q:\n%s", quiero, out)
		}
	}

	res.Estado, res.Fallo, res.Fallidos = pruebas.EstadoPaso, 0, nil
	res.Linea = "tests: 43 ok, 0 falló"
	out, err = correr(t, home, "env", "tests", "per", "PER-001")
	if err != nil || !strings.Contains(out, "tests: 43 ok, 0 falló") {
		t.Fatalf("si pasan sale bien: %v\n%s", err, out)
	}
}
