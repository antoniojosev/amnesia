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
	"github.com/antoniojosev/amnesia/internal/transport/trabajoapi"
)

// daemonRelevo responde las rutas del relevo: un hilo «checkout-3fa9» y una
// tarjeta ACME-142 en el tablero «acme».
type daemonRelevo struct {
	rutas   []string
	cuerpo  map[string]any
	persona string
}

func montarDaemonRelevo(t *testing.T) (*daemonRelevo, string) {
	t.Helper()
	d := &daemonRelevo{}
	hoja := "# Relevo: hilo «Checkout»\n## Objetivo\n- seguir\n"
	responder := func(w http.ResponseWriter, codigo int, v any) {
		w.WriteHeader(codigo)
		_ = json.NewEncoder(w).Encode(v)
	}
	registro := func(r *http.Request) {
		d.rutas = append(d.rutas, r.Method+" "+r.URL.RequestURI())
		d.cuerpo, d.persona = nil, r.Header.Get("X-Amnesia-Autor")
		_ = json.NewDecoder(r.Body).Decode(&d.cuerpo)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/hilos/{id}/relevo", func(w http.ResponseWriter, r *http.Request) {
		registro(r)
		if r.PathValue("id") != "checkout-3fa9" {
			responder(w, 404, map[string]string{"error": "no existe el hilo"})
			return
		}
		responder(w, 200, app.Relevo{Sujeto: "hilo", Referencia: "checkout-3fa9", Hoja: hoja, RutaAnexo: "/home/u/.amnesia/relevos/checkout-3fa9.md"})
	})
	mux.HandleFunc("GET /api/workspaces", func(w http.ResponseWriter, r *http.Request) {
		registro(r)
		responder(w, 200, []trabajoapi.WorkspaceDTO{{Nombre: "sin-tablero"}, {Nombre: "personal", Tablero: "acme"}, {Nombre: "otro", Tablero: "otro-t"}})
	})
	mux.HandleFunc("POST /api/tableros/{t}/tarjetas/{id}/relevo", func(w http.ResponseWriter, r *http.Request) {
		registro(r)
		if r.PathValue("t") != "acme" || r.PathValue("id") != "ACME-142" {
			responder(w, 404, map[string]string{"error": "no existe la tarjeta"})
			return
		}
		responder(w, 200, app.Relevo{Sujeto: "tarjeta", Referencia: "ACME-142", Hoja: "# Relevo: tarjeta ACME-142\n", Avisos: []string{"sin carpeta de relevos"}})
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

func TestRelevoDeUnHiloImprimeLaHojaYElAnexo(t *testing.T) {
	d, home := montarDaemonRelevo(t)
	out, err := correr(t, home, "handoff", "checkout-3fa9", "--workspace", "personal")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if len(d.rutas) != 1 || d.rutas[0] != "POST /api/hilos/checkout-3fa9/relevo?workspace=personal" {
		t.Errorf("rutas: %v", d.rutas)
	}
	for _, quiero := range []string{"# Relevo: hilo «Checkout»", "## Objetivo", "Anexo: /home/u/.amnesia/relevos/checkout-3fa9.md"} {
		if !strings.Contains(out, quiero) {
			t.Errorf("la salida no dice %q:\n%s", quiero, out)
		}
	}
}

// Si no hay un hilo con ese id, se busca una tarjeta en los tableros de los workspaces.
func TestRelevoDeUnaTarjetaLaBuscaEnLosTableros(t *testing.T) {
	d, home := montarDaemonRelevo(t)
	out, err := correr(t, home, "handoff", "ACME-142", "--repo", "api")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	quiero := []string{"POST /api/hilos/ACME-142/relevo", "GET /api/workspaces", "POST /api/tableros/acme/tarjetas/ACME-142/relevo"}
	if len(d.rutas) != 3 || d.rutas[0] != quiero[0] || d.rutas[1] != quiero[1] || d.rutas[2] != quiero[2] {
		t.Errorf("rutas: %v", d.rutas)
	}
	if d.cuerpo["repo"] != "api" {
		t.Errorf("--repo viaja en el cuerpo: %v", d.cuerpo)
	}
	if !strings.Contains(out, "# Relevo: tarjeta ACME-142") || !strings.Contains(out, "Aviso: sin carpeta de relevos") || strings.Contains(out, "Anexo:") {
		t.Errorf("salida:\n%s", out)
	}
	// --tablero va directo a la tarjeta, sin buscar hilo.
	d.rutas = nil
	if _, err := correr(t, home, "handoff", "ACME-142", "--board", "acme"); err != nil {
		t.Fatal(err)
	}
	if len(d.rutas) != 1 || !strings.HasPrefix(d.rutas[0], "POST /api/tableros/acme/tarjetas/ACME-142/relevo") {
		t.Errorf("rutas con --tablero: %v", d.rutas)
	}
}

func TestRelevoDeAlgoQueNoExisteDiceQueNoHay(t *testing.T) {
	_, home := montarDaemonRelevo(t)
	out, err := correr(t, home, "handoff", "nada-1")
	if err == nil || !strings.Contains(err.Error(), "no hay un hilo ni una tarjeta «nada-1»") {
		t.Errorf("error: %v\n%s", err, out)
	}
	if _, err := correr(t, home, "handoff"); err == nil {
		t.Error("falta el argumento")
	}
}
