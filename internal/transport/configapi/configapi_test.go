package configapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/config"
	"github.com/antoniojosev/amnesia/internal/hub"
	"github.com/antoniojosev/amnesia/internal/workspace"
)

type montaje struct {
	mux  *http.ServeMux
	home string
	tr   *app.Trabajo
	ws   *app.Workspaces
}

func montar(t *testing.T) montaje {
	t.Helper()
	ctx := context.Background()
	h, _ := hub.Abrir(ctx, hub.NewMemStore())
	tr := &app.Trabajo{Svc: app.NuevoServicio(h)}
	tr.UsarWorkspaces(nil)
	home := t.TempDir()
	raiz := filepath.Join(home, "p")
	os.MkdirAll(filepath.Join(raiz, "api", ".git"), 0o755)
	ws := &app.Workspaces{Trabajo: tr, Dir: filepath.Join(home, "workspaces"), Home: home, Host: "h", Persona: "ana"}
	if _, err := ws.Crear(ctx, workspace.Nuevo{Nombre: "acme", Prefijo: "AC", Raiz: raiz, Repos: []string{"api"}}); err != nil {
		t.Fatal(err)
	}
	enUso, _ := config.Parsear(nil)
	mux := http.NewServeMux()
	Registrar(mux, &app.Ajustes{Home: home, EnUso: enUso, Workspaces: ws})
	return montaje{mux: mux, home: home, tr: tr, ws: ws}
}

func pedir(m montaje, metodo, ruta, cuerpo string, cab ...string) (int, map[string]any) {
	r := httptest.NewRequest(metodo, ruta, strings.NewReader(cuerpo))
	r.RemoteAddr = "127.0.0.1:5000"
	for i := 0; i+1 < len(cab); i += 2 {
		if cab[i] == "remoto" {
			r.RemoteAddr = cab[i+1]
			continue
		}
		r.Header.Set(cab[i], cab[i+1])
	}
	w := httptest.NewRecorder()
	m.mux.ServeHTTP(w, r)
	var out map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out
}

func TestHostEscribeYQuedaPendienteDeReiniciar(t *testing.T) {
	m := montar(t)
	cod, v := pedir(m, "GET", "/api/config", "")
	if cod != 200 || len(v["valores"].(map[string]any)) != 0 || v["en_uso"].(map[string]any)["log.level"] != "info" {
		t.Fatalf("GET: %d %v", cod, v)
	}
	cod, v = pedir(m, "PATCH", "/api/config", `{"cambios":{"log.level":"debug","permissions.wait_s":30}}`)
	if cod != 200 {
		t.Fatalf("PATCH: %d %v", cod, v)
	}
	if v["valores"].(map[string]any)["log.level"] != "debug" {
		t.Fatalf("valores: %v", v)
	}
	pend := v["pendientes"].([]any)
	if len(pend) != 2 {
		t.Fatalf("pendientes: %v", pend)
	}
	b, _ := os.ReadFile(filepath.Join(m.home, "config.yaml"))
	if !strings.Contains(string(b), "level: debug") || !strings.Contains(string(b), "wait_s: 30") {
		t.Fatalf("config.yaml:\n%s", b)
	}
}

func TestHostRechazos(t *testing.T) {
	m := montar(t)
	casos := []struct {
		cuerpo string
		cab    []string
		cod    int
	}{
		{`{"cambios":{"host":"otro"}}`, nil, 400},
		{`{"cambios":{"escuchar":"0.0.0.0:9810"}}`, nil, 400},                                    // no pasa la validación del daemon
		{`{"cambios":{"allow_network":true}}`, []string{"remoto", "192.168.1.5:4000"}, 403},      // red: solo desde este equipo
		{`{"cambios":{"allow_network":true}}`, []string{"X-Forwarded-For", "10.0.0.2"}, 403},     // vía proxy de otro daemon
		{`{"cambios":{"log.level":"debug"}}`, []string{"X-Amnesia-Autor", "agente:claude"}, 403}, // un agente no
		{`{"otro":1}`, nil, 400},
	}
	for i, c := range casos {
		if cod, v := pedir(m, "PATCH", "/api/config", c.cuerpo, c.cab...); cod != c.cod {
			t.Errorf("caso %d: %d %v", i, cod, v)
		}
	}
	if _, err := os.Stat(filepath.Join(m.home, "config.yaml")); err == nil {
		t.Fatal("ningún rechazo debía escribir config.yaml")
	}
}

func TestWorkspaceSeAplicaAlMomento(t *testing.T) {
	m := montar(t)
	cod, v := pedir(m, "GET", "/api/workspaces/acme/config", "")
	if cod != 200 || v["valores"].(map[string]any)["worktrees.branch"] == nil {
		t.Fatalf("GET: %d %v", cod, v)
	}
	cod, v = pedir(m, "PATCH", "/api/workspaces/acme/config", `{"cambios":{"worktrees.branch":"{tipo}/{id}","cleanup.destroy_days":-1,"model":"sonnet"}}`)
	if cod != 200 {
		t.Fatalf("PATCH: %d %v", cod, v)
	}
	ws, ok := m.tr.WorkspacePorNombre("acme")
	if !ok || ws.Worktrees.Rama != "{tipo}/{id}" || ws.Limpieza.DestruirDias != -1 || ws.Modelo != "sonnet" {
		t.Fatalf("no se recargó en caliente: %+v", ws)
	}
	// Una plantilla con una pieza que no existe no pasa y no cambia nada.
	if cod, _ := pedir(m, "PATCH", "/api/workspaces/acme/config", `{"cambios":{"worktrees.branch":"{nada}"}}`); cod != 400 {
		t.Fatalf("plantilla mala: %d", cod)
	}
	if ws, _ := m.tr.WorkspacePorNombre("acme"); ws.Worktrees.Rama != "{tipo}/{id}" {
		t.Fatalf("cambió: %q", ws.Worktrees.Rama)
	}
	if cod, _ := pedir(m, "PATCH", "/api/workspaces/nada/config", `{"cambios":{"model":"sonnet"}}`); cod != 404 {
		t.Fatalf("workspace inexistente: %d", cod)
	}
	if cod, _ := pedir(m, "PATCH", "/api/workspaces/acme/config", `{"cambios":{"worktrees.path":"/tmp/{slug}"}}`, "remoto", "10.1.1.1:1"); cod != 403 {
		t.Fatalf("ruta de worktrees desde la red: %d", cod)
	}
}
