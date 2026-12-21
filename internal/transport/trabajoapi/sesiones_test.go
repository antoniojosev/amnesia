package trabajoapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/adapters/memstore"
	"github.com/antoniojosev/amnesia/internal/agente"
	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/hub"
	"github.com/antoniojosev/amnesia/internal/pty"
	"github.com/antoniojosev/amnesia/internal/workspace"
)

type entornoAPI struct {
	tr   *app.Trabajo
	mux  *http.ServeMux
	raiz string
}

func nuevoEntornoAPI(t *testing.T, conMemoria bool) *entornoAPI {
	t.Helper()
	bin := t.TempDir()
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > \"$AMNESIA_WORKTREE/.args.tmp\" && mv \"$AMNESIA_WORKTREE/.args.tmp\" \"$AMNESIA_WORKTREE/.args\"\nexit 0\n"
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	raiz, _ := filepath.EvalSymlinks(t.TempDir())
	if err := os.MkdirAll(filepath.Join(raiz, "catalogo", ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	h, err := hub.Abrir(context.Background(), hub.NewMemStore())
	if err != nil {
		t.Fatal(err)
	}
	tr := &app.Trabajo{
		Svc: app.NuevoServicio(h), Sesiones: agente.NuevoRegistro(), Binario: "true", URLDaemon: "http://127.0.0.1:1", DirRun: t.TempDir(),
	}
	if conMemoria {
		tr.Memoria = &memstore.Almacenes{Dir: t.TempDir()}
		t.Cleanup(func() { _ = tr.Memoria.Cerrar() })
	}
	tr.Terminales = pty.NuevoGestor(tr.AlCerrarTerminal)
	t.Cleanup(func() {
		tr.Terminales.TerminarTodas(time.Second)
		time.Sleep(100 * time.Millisecond) // el aviso de salida es asíncrono
	})
	tr.UsarWorkspaces([]workspace.Workspace{{
		Nombre: "personal", Host: "h", Raiz: raiz, Repos: workspace.Repos{Gestionados: []string{"catalogo"}},
		Identidad: workspace.Identidad{ClaudeConfigDir: t.TempDir()},
	}})
	mux := http.NewServeMux()
	Registrar(mux, tr, "olga")
	return &entornoAPI{tr: tr, mux: mux, raiz: raiz}
}

func (e *entornoAPI) pedir(metodo, ruta, cuerpo string) *httptest.ResponseRecorder {
	var r *http.Request
	if cuerpo == "" {
		r = httptest.NewRequest(metodo, ruta, nil)
	} else {
		r = httptest.NewRequest(metodo, ruta, strings.NewReader(cuerpo))
	}
	rec := httptest.NewRecorder()
	e.mux.ServeHTTP(rec, r)
	return rec
}

func TestSesionesHTTPNuevaYLista(t *testing.T) {
	e := nuevoEntornoAPI(t, true)
	rec := e.pedir("POST", "/api/sesiones", `{"workspace":"personal","repo":"catalogo"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST = %d %s", rec.Code, rec.Body)
	}
	var res app.ResultadoSesion
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(e.raiz, "catalogo")
	if res.Sesion.ID == "" || res.Sesion.Tarjeta != "" || res.Sesion.Repo != "catalogo" || res.Sesion.Dir != dir || res.Modelo != "opusplan" {
		t.Fatalf("resultado: %+v", res)
	}
	limite := time.Now().Add(10 * time.Second)
	for {
		if b, err := os.ReadFile(filepath.Join(dir, ".args")); err == nil {
			if !strings.Contains(string(b), "--session-id\n"+res.Sesion.ID) || !strings.Contains(string(b), "--model\nopusplan") {
				t.Fatalf("args de claude: %s", b)
			}
			break
		}
		if time.Now().After(limite) {
			t.Fatal("claude no arrancó")
		}
		time.Sleep(20 * time.Millisecond)
	}

	rec = e.pedir("GET", "/api/sesiones?workspace=personal&repo=catalogo", "")
	var ls []app.SesionVista
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &ls) != nil || len(ls) != 1 || ls[0].ID != res.Sesion.ID {
		t.Fatalf("GET = %d %s", rec.Code, rec.Body)
	}
	// El JSON es plano y conserva los nombres que ya leían los clientes (estado, motivo, terminal).
	var crudo []map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &crudo)
	if crudo[0]["terminal"] != res.Terminal || crudo[0]["estado"] == nil || crudo[0]["workspace"] != "personal" {
		t.Errorf("json plano: %v", crudo[0])
	}
	if rec = e.pedir("GET", "/api/sesiones?workspace=otro", ""); rec.Code != 200 || strings.TrimSpace(rec.Body.String()) != "[]" {
		t.Errorf("filtro sin resultados debe ser []: %d %s", rec.Code, rec.Body)
	}
}

func TestSesionesHTTPErrores(t *testing.T) {
	e := nuevoEntornoAPI(t, true)
	casos := []struct {
		metodo, ruta, cuerpo string
		quiero               int
	}{
		{"POST", "/api/sesiones", ``, 400},
		{"POST", "/api/sesiones", `{`, 400},
		{"POST", "/api/sesiones", `{"workspace":"nada"}`, 404},
		{"POST", "/api/sesiones", `{"workspace":"personal","repo":"otro"}`, 400},
		{"POST", "/api/sesiones", `{"workspace":"personal","repo":"catalogo","dir":".."}`, 400},
		{"POST", "/api/sesiones", `{"workspace":"personal","repo":"catalogo","dir":"no-existe"}`, 400},
		{"POST", "/api/sesiones", `{"workspace":"personal","modelo":"--x"}`, 400},
		{"POST", "/api/sesiones", `{"workspace":"personal","tarjeta":"LS-9"}`, 400}, // el workspace no declara tablero
		{"POST", "/api/sesiones", `{"workspace":"personal","hilo":"nada"}`, 400},
		{"POST", "/api/sesiones/no-existe/retomar", ``, 404},
		{"POST", "/api/sesiones/no-existe/retomar", `{`, 400},
	}
	for _, c := range casos {
		if rec := e.pedir(c.metodo, c.ruta, c.cuerpo); rec.Code != c.quiero {
			t.Errorf("%s %s %s = %d, quiero %d (%s)", c.metodo, c.ruta, c.cuerpo, rec.Code, c.quiero, rec.Body)
		}
	}
	// Una sesión con conversación no guardada no se retoma.
	mem, _ := e.tr.Memoria.De("personal")
	_ = mem.GuardarSesion(context.Background(), domain.Sesion{ID: "s-sin-transcript", Workspace: "personal",
		Herramienta: domain.HerramientaClaude, Origen: domain.OrigenAmnesia, Inicio: time.Now()})
	if rec := e.pedir("POST", "/api/sesiones/s-sin-transcript/retomar", ``); rec.Code != http.StatusConflict {
		t.Errorf("retomar sin transcript = %d %s", rec.Code, rec.Body)
	}

	// Un daemon sin memoria responde 503 en lugar de fallar a medias.
	sin := nuevoEntornoAPI(t, false)
	if rec := sin.pedir("POST", "/api/sesiones", `{"workspace":"personal"}`); rec.Code != http.StatusServiceUnavailable {
		t.Errorf("sin memoria = %d %s", rec.Code, rec.Body)
	}
	if rec := sin.pedir("GET", "/api/sesiones", ``); rec.Code != 200 {
		t.Errorf("listar sin memoria = %d", rec.Code)
	}
}
