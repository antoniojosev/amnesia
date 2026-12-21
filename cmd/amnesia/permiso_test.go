package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/agente"
	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/transport/permisosapi"
)

// daemonDePermisos monta las rutas reales de permisos con una sesión s1 viva.
func daemonDePermisos(t *testing.T, espera time.Duration) (*httptest.Server, *app.Permisos) {
	t.Helper()
	tr := &app.Trabajo{Sesiones: agente.NuevoRegistro()}
	tr.UsarWorkspaces(nil)
	tr.Sesiones.Registrar(agente.Sesion{ID: "s1", Workspace: "acme", Terminal: "term-s1"})
	p := app.NuevoPermisos(tr, espera, nil)
	mux := http.NewServeMux()
	permisosapi.Registrar(mux, p)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv, p
}

const entradaClaude = `{"session_id":"claude-1","cwd":"/work/acme","hook_event_name":"PermissionRequest","tool_name":"Write","tool_input":{"file_path":"notas.txt","content":"hola"}}`

// decidir espera a que haya un permiso pendiente y lo decide como lo haría la interfaz.
func decidir(t *testing.T, p *app.Permisos, decision string) {
	t.Helper()
	limite := time.Now().Add(5 * time.Second)
	for time.Now().Before(limite) {
		if ps := p.Estado(app.FiltroPermisos{}).Pendientes; len(ps) > 0 {
			if _, err := p.Decidir(ps[0].ID, decision); err != nil {
				t.Error(err)
			}
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Error("no llegó ningún permiso al daemon")
}

// El hook de una sesión que lanzó amnesia imprime lo que Claude entiende: allow
// cuando la persona aprobó, deny (con motivo) cuando rechazó.
func TestHookPermisoImprimeLaDecisionDeLaPersonaParaClaude(t *testing.T) {
	srv, p := daemonDePermisos(t, 30*time.Second)
	defer p.ConectarUI()()
	for decision, quiero := range map[string]string{
		app.DecisionAprobar:  `{"hookSpecificOutput":{"hookEventName":"PermissionRequest","decision":{"behavior":"allow"}}}`,
		app.DecisionSiempre:  `{"hookSpecificOutput":{"hookEventName":"PermissionRequest","decision":{"behavior":"allow"}}}`,
		app.DecisionRechazar: `{"hookSpecificOutput":{"hookEventName":"PermissionRequest","decision":{"behavior":"deny","message":"La persona rechazó este permiso desde la interfaz de amnesia."}}}`,
	} {
		p.Baja("s1")
		go decidir(t, p, decision)
		var out bytes.Buffer
		permisoDeAgente(context.Background(), strings.NewReader(entradaClaude), &out, func(string) string { return "" }, srv.URL, "s1")
		if got := strings.TrimSpace(out.String()); got != quiero {
			t.Errorf("%s:\n got %s\nwant %s", decision, got, quiero)
		}
	}
}

// En el plugin del puente (sin --sesion) el agente se identifica por su terminal y
// la sesión de Claude que informa en su entrada.
func TestHookPermisoDelPuenteUsaLaTerminalYLaSesionDeClaude(t *testing.T) {
	var pedido app.PeticionPermiso
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&pedido)
		_, _ = w.Write([]byte(`{"decision":"allow"}`))
	}))
	defer srv.Close()
	env := func(k string) string { return map[string]string{"AMNESIA_URL": srv.URL, "AMNESIA_TERMINAL": "sh-2"}[k] }
	var out bytes.Buffer
	permisoDeAgente(context.Background(), strings.NewReader(entradaClaude), &out, env, "", "")
	if pedido.Terminal != "sh-2" || pedido.Sesion != "" || pedido.SesionAgente != "claude-1" || pedido.Cwd != "/work/acme" ||
		pedido.Agente != "claude" || pedido.Herramienta != "Write" || !strings.Contains(string(pedido.Entrada), `"file_path":"notas.txt"`) {
		t.Fatalf("pedido al daemon: %+v", pedido)
	}
	if !strings.Contains(out.String(), `"behavior":"allow"`) {
		t.Fatalf("salida: %s", out.String())
	}
}

// Sin decisión (sin interfaz, plazo vencido, daemon caído, fuera de amnesia…) el hook
// no decide nada: imprime «{}» y Claude pregunta en la terminal. Jamás allow.
func TestHookPermisoSinDecisionNoDecideNada(t *testing.T) {
	llamado := false
	espia := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { llamado = true }))
	defer espia.Close()
	casos := map[string]struct {
		entrada, url, sesion string
		env                  map[string]string
	}{
		"sin url":                     {entradaClaude, "", "", map[string]string{"AMNESIA_TERMINAL": "sh-2"}},
		"puente sin terminal":         {entradaClaude, espia.URL, "", nil},
		"puente en sesión de amnesia": {entradaClaude, espia.URL, "", map[string]string{"AMNESIA_TERMINAL": "sh-2", "AMNESIA_MANAGED": "1"}},
		"entrada que no es json":      {`no es json`, espia.URL, "s1", nil},
		"entrada sin herramienta":     {`{"session_id":"x"}`, espia.URL, "s1", nil},
		"daemon caído":                {entradaClaude, "http://127.0.0.1:1", "s1", nil},
	}
	for nombre, c := range casos {
		var out bytes.Buffer
		permisoDeAgente(context.Background(), strings.NewReader(c.entrada), &out, func(k string) string { return c.env[k] }, c.url, c.sesion)
		if strings.TrimSpace(out.String()) != "{}" {
			t.Errorf("%s: %q", nombre, out.String())
		}
	}
	if llamado {
		t.Fatal("esos casos no debían llamar al daemon")
	}

	// Con el daemon real: sin pestaña de la interfaz, o vencida la espera, o con una
	// respuesta rara, tampoco hay decisión.
	srv, p := daemonDePermisos(t, 150*time.Millisecond)
	var out bytes.Buffer
	permisoDeAgente(context.Background(), strings.NewReader(entradaClaude), &out, func(string) string { return "" }, srv.URL, "s1")
	if strings.TrimSpace(out.String()) != "{}" {
		t.Fatalf("sin interfaz: %q", out.String())
	}
	defer p.ConectarUI()()
	inicio := time.Now()
	out.Reset()
	permisoDeAgente(context.Background(), strings.NewReader(entradaClaude), &out, func(string) string { return "" }, srv.URL, "s1")
	if strings.TrimSpace(out.String()) != "{}" || time.Since(inicio) < 150*time.Millisecond {
		t.Fatalf("vencida la espera: %q tras %v", out.String(), time.Since(inicio))
	}
	for _, cuerpo := range []string{`{"decision":"quizás"}`, `{`, ``, `[]`} {
		raro := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(cuerpo)) }))
		out.Reset()
		permisoDeAgente(context.Background(), strings.NewReader(entradaClaude), &out, func(string) string { return "" }, raro.URL, "s1")
		raro.Close()
		if strings.TrimSpace(out.String()) != "{}" {
			t.Errorf("respuesta %q del daemon: %q", cuerpo, out.String())
		}
	}
}

// El comando está registrado donde lo buscan los hooks (`amnesia hook permission`), con
// las banderas que escribe el settings de «Trabajar».
func TestHookPermisoEstaRegistrado(t *testing.T) {
	c, _, err := raiz().Find([]string{"hook", "permission"})
	if err != nil || c.Name() != "permission" {
		t.Fatalf("amnesia hook permission no existe: %v", err)
	}
	for _, bandera := range []string{"url", "session"} {
		if c.Flags().Lookup(bandera) == nil {
			t.Errorf("falta --%s", bandera)
		}
	}
}
