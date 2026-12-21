package canalapi_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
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
	"github.com/antoniojosev/amnesia/internal/canal"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/hub"
	"github.com/antoniojosev/amnesia/internal/memoria"
	"github.com/antoniojosev/amnesia/internal/pty"
	"github.com/antoniojosev/amnesia/internal/transport/canalapi"
	"github.com/antoniojosev/amnesia/internal/transport/httpapi"
	"github.com/antoniojosev/amnesia/internal/transport/memoriaapi"
	"github.com/antoniojosev/amnesia/internal/transport/terminalesapi"
	"github.com/antoniojosev/amnesia/internal/transport/trabajoapi"
	"github.com/antoniojosev/amnesia/internal/workspace"
)

// claudeLargo es un «claude» falso que anota cómo lo lanzaron y se queda
// esperando (como una sesión viva) hasta que el test cierra las terminales.
const claudeLargo = `#!/bin/sh
printf '%s\n' "$@" > "$AMNESIA_WORKTREE/.args.$AMNESIA_SESSION"
exec sleep 60
`

// mundoE2E es un daemon en miniatura: hub, dos workspaces con tablero, las rutas
// reales (tableros, sesiones, hooks, canal) y claude falso en las terminales.
type mundoE2E struct {
	t        *testing.T
	mux      *http.ServeMux
	svc      *app.Servicio
	tr       *app.Trabajo
	canal    *canal.Canal
	avisos   *app.Avisos
	hub      *hub.Hub
	raiz1    string // workspace «personal», tablero ls
	raiz2    string // workspace «otro», tablero ot
	registro *agente.Registro
}

func nuevoE2E(t *testing.T) *mundoE2E {
	t.Helper()
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte(claudeLargo), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	ctx := context.Background()
	h, err := hub.Abrir(ctx, hub.NewMemStore())
	if err != nil {
		t.Fatal(err)
	}
	svc := app.NuevoServicio(h)
	ana := domain.Autor{Tipo: domain.AutorPersona, ID: "ana"}
	nuevaRaiz := func() string {
		raiz, _ := filepath.EvalSymlinks(t.TempDir())
		if err := os.MkdirAll(filepath.Join(raiz, "app", ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
		return raiz
	}
	m := &mundoE2E{t: t, svc: svc, raiz1: nuevaRaiz(), raiz2: nuevaRaiz(), registro: agente.NuevoRegistro()}
	for _, tab := range []struct{ id, prefijo string }{{"ls", "LS"}, {"ot", "OT"}} {
		if _, err := svc.NuevoTablero(ctx, tab.id, tab.prefijo, tab.id, []string{"ana"}, ana); err != nil {
			t.Fatal(err)
		}
	}
	for _, tj := range []struct{ tab, titulo string }{{"ls", "Pagos"}, {"ls", "Login"}, {"ot", "Mapa"}} {
		if _, err := svc.CrearTarjeta(ctx, tj.tab, ana, app.NuevaTarjeta{Titulo: tj.titulo, Estado: "en-curso", Responsable: "ana",
			Spec: "Qué\nalgo\n\nHecho cuando\n- [ ] listo"}); err != nil {
			t.Fatal(err)
		}
	}

	tr := &app.Trabajo{
		Svc: svc, Sesiones: m.registro, Binario: "true", URLDaemon: "http://127.0.0.1:1", DirRun: t.TempDir(),
		Memoria: &memstore.Almacenes{Dir: t.TempDir()}, Host: "h", Persona: "ana",
	}
	tr.Terminales = pty.NuevoGestor(tr.AlCerrarTerminal)
	tr.UsarWorkspaces([]workspace.Workspace{
		{Nombre: "personal", Host: "h", Raiz: m.raiz1, Repos: workspace.Repos{Gestionados: []string{"app"}},
			Identidad: workspace.Identidad{ClaudeConfigDir: t.TempDir()}, Tablero: workspace.Tablero{ID: "ls", Prefijo: "LS"}},
		{Nombre: "otro", Host: "h", Raiz: m.raiz2, Repos: workspace.Repos{Gestionados: []string{"app"}},
			Identidad: workspace.Identidad{ClaudeConfigDir: t.TempDir()}, Tablero: workspace.Tablero{ID: "ot", Prefijo: "OT"}},
	})
	// Se cierra en el orden inverso al de registro: primero las terminales (su aviso
	// de salida usa la memoria y el canal), luego el canal y al final la memoria.
	t.Cleanup(func() { _ = tr.Memoria.Cerrar() })
	avisos, err := app.NuevoCanal(tr, h, canal.Presupuesto{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(avisos.Canal.Cerrar)
	t.Cleanup(func() {
		tr.Terminales.TerminarTodas(time.Second)
		time.Sleep(150 * time.Millisecond) // el aviso de salida es asíncrono
	})
	m.tr, m.canal, m.avisos, m.hub = tr, avisos.Canal, avisos, h

	rc := &agente.Receptor{
		Registro: m.registro, Contextos: app.Contextos{Svc: svc, Trabajo: tr}, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Conversacion: tr, Avisos: avisos, Uso: tr,
	}
	m.mux = http.NewServeMux()
	httpapi.Registrar(m.mux, httpapi.Dependencias{Servicio: svc, Hub: h, Persona: "ana", Host: "h",
		Tableros: func() []string { return []string{"ls", "ot"} }})
	trabajoapi.Registrar(m.mux, tr, "ana")
	memoriaapi.Registrar(m.mux, tr, "ana")
	terminalesapi.Registrar(m.mux, tr)
	rc.Registrar(m.mux)
	canalapi.Registrar(m.mux, avisos.Canal, avisos)
	return m
}

func (m *mundoE2E) pedir(metodo, ruta, cuerpo string) (int, []byte) {
	m.t.Helper()
	var r *http.Request
	if cuerpo == "" {
		r = httptest.NewRequest(metodo, ruta, nil)
	} else {
		r = httptest.NewRequest(metodo, ruta, strings.NewReader(cuerpo))
	}
	r.Header.Set(httpapi.CabeceraAutor, "persona:ana")
	rec := httptest.NewRecorder()
	m.mux.ServeHTTP(rec, r)
	return rec.Code, rec.Body.Bytes()
}

func (m *mundoE2E) ok(metodo, ruta, cuerpo string) []byte {
	m.t.Helper()
	c, b := m.pedir(metodo, ruta, cuerpo)
	if c >= 300 {
		m.t.Fatalf("%s %s = %d %s", metodo, ruta, c, b)
	}
	return b
}

// sesion lanza claude (el falso) en la tarjeta y empieza la sesión como lo hace
// el hook SessionStart.
func (m *mundoE2E) sesion(workspace, tarjeta string) string {
	m.t.Helper()
	b := m.ok("POST", "/api/sesiones", fmt.Sprintf(`{"workspace":%q,"repo":"app","tarjeta":%q}`, workspace, tarjeta))
	var res app.ResultadoSesion
	if err := json.Unmarshal(b, &res); err != nil {
		m.t.Fatal(err)
	}
	m.ok("GET", "/hooks/session-start?sesion="+res.Sesion.ID, "")
	return res.Sesion.ID
}

// prompt es un UserPromptSubmit de la sesión; devuelve el additionalContext.
func (m *mundoE2E) prompt(sesion string) string {
	m.t.Helper()
	cuerpo, _ := json.Marshal(map[string]any{"session_id": sesion, "hook_event_name": "UserPromptSubmit", "prompt": "sigue"})
	r := httptest.NewRequest("POST", "/hooks/UserPromptSubmit", strings.NewReader(string(cuerpo)))
	r.Header.Set(agente.CabeceraSesion, sesion)
	rec := httptest.NewRecorder()
	m.mux.ServeHTTP(rec, r)
	var out agente.SalidaHook
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &out) != nil {
		m.t.Fatalf("UserPromptSubmit = %d %s", rec.Code, rec.Body)
	}
	if out.HookSpecificOutput == nil {
		return ""
	}
	if out.HookSpecificOutput.HookEventName != "UserPromptSubmit" {
		m.t.Fatalf("evento de salida: %+v", out.HookSpecificOutput)
	}
	return out.HookSpecificOutput.AdditionalContext
}

// pendientes consulta lo que se le entregaría ahora a la sesión.
func (m *mundoE2E) pendientes(sesion string) canalapi.RespuestaPendientes {
	m.t.Helper()
	var r canalapi.RespuestaPendientes
	if err := json.Unmarshal(m.ok("GET", "/api/sesiones/"+sesion+"/avisos?pendientes=1", ""), &r); err != nil {
		m.t.Fatal(err)
	}
	return r
}

// esperar consulta hasta que haya n avisos pendientes (los eventos llegan por una
// goroutine del canal).
func (m *mundoE2E) esperar(sesion string, n int) canalapi.RespuestaPendientes {
	m.t.Helper()
	limite := time.Now().Add(8 * time.Second)
	for {
		r := m.pendientes(sesion)
		if len(r.Avisos)+len(r.Resumidos) == n {
			return r
		}
		if time.Now().After(limite) {
			m.t.Fatalf("la sesión %s tiene %d avisos pendientes, quería %d: %+v", sesion, len(r.Avisos)+len(r.Resumidos), n, r)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (m *mundoE2E) historial(sesion string) []domain.AvisoCanal {
	m.t.Helper()
	var r struct {
		Avisos []domain.AvisoCanal `json:"avisos"`
	}
	if err := json.Unmarshal(m.ok("GET", "/api/sesiones/"+sesion+"/avisos?desde=24h", ""), &r); err != nil {
		m.t.Fatal(err)
	}
	return r.Avisos
}

func (m *mundoE2E) spec(tablero, tarjeta, que string) {
	m.t.Helper()
	cuerpo, _ := json.Marshal(map[string]string{"texto": "Qué\n" + que + "\n\nHecho cuando\n- [ ] listo"})
	m.ok("POST", fmt.Sprintf("/api/tableros/%s/tarjetas/%s/spec", tablero, tarjeta), string(cuerpo))
}

// Cambiar la spec por la API: el siguiente UserPromptSubmit trae el aviso una sola
// vez; y cada sesión solo recibe lo de su tarjeta y su workspace.
func TestE2ECambiarLaSpecPorLaAPIYElSiguienteMensajeTraeElAvisoUnaVez(t *testing.T) {
	m := nuevoE2E(t)
	s1 := m.sesion("personal", "LS-001")
	s2 := m.sesion("personal", "LS-002")
	s3 := m.sesion("otro", "OT-001")

	if txt := m.prompt(s1); strings.Contains(txt, "Avisos de amnesia") || strings.Contains(txt, "cambió") {
		t.Fatalf("sin cambios no hay aviso: %q", txt)
	}

	m.spec("ls", "LS-001", "algo distinto")
	r := m.esperar(s1, 1)
	if a := r.Avisos[0]; a.Tipo != domain.AvisoTipoSpec || a.Ref != "LS-001" || a.Prioridad != domain.PrioridadNormal {
		t.Fatalf("el canal avisa de la spec: %+v", a)
	}
	if !strings.Contains(r.Texto, "La spec de LS-001 cambió") {
		t.Fatalf("texto del canal: %q", r.Texto)
	}
	// Consultar no gasta el aviso.
	if r2 := m.pendientes(s1); len(r2.Avisos) != 1 {
		t.Fatalf("consultar no entrega: %+v", r2)
	}

	txt := m.prompt(s1)
	if n := strings.Count(txt, "La spec de LS-001 cambió"); n != 1 || !strings.Contains(txt, "v1 a v2") {
		t.Fatalf("el aviso de la spec llega una vez con el mensaje (%d veces):\n%s", n, txt)
	}
	if txt := m.prompt(s1); txt != "" {
		t.Fatalf("la segunda vez ya no hay nada: %q", txt)
	}
	if r := m.pendientes(s1); len(r.Avisos)+len(r.Resumidos) != 0 {
		t.Fatalf("nada pendiente: %+v", r)
	}
	if h := m.historial(s1); len(h) != 1 || h[0].Entregado.IsZero() {
		t.Fatalf("el historial lo muestra entregado: %+v", h)
	}

	// Otra tarjeta del mismo tablero y otro workspace: cada una con lo suyo.
	m.ok("POST", "/api/tableros/ls/tarjetas/LS-002/nota", `{"texto":"mira el límite de pagos"}`)
	m.spec("ot", "OT-001", "otro mapa")
	r = m.esperar(s2, 1)
	if a := r.Avisos[0]; a.Tipo != domain.AvisoTipoComentario || a.Ref != "LS-002" || a.Prioridad != domain.PrioridadNormal {
		t.Fatalf("s2 recibe el comentario de su tarjeta: %+v", a)
	}
	r = m.esperar(s3, 1)
	if a := r.Avisos[0]; a.Tipo != domain.AvisoTipoSpec || a.Ref != "OT-001" {
		t.Fatalf("s3 recibe la spec de su tarjeta: %+v", a)
	}
	// Los eventos de LS-001 anteriores ya pasaron por s2 y s3: no les llegó nada de ahí.
	for _, id := range []string{s2, s3} {
		for _, a := range m.historial(id) {
			if a.Ref == "LS-001" {
				t.Fatalf("la sesión %s no debe recibir avisos de otra tarjeta: %+v", id, a)
			}
		}
	}
	for _, a := range m.historial(s1) {
		if a.Ref != "LS-001" {
			t.Fatalf("s1 no debe recibir avisos de otra tarjeta ni de otro workspace: %+v", a)
		}
	}
	if txt := m.prompt(s2); !strings.Contains(txt, "Comentario en LS-002") || strings.Contains(txt, "OT-001") {
		t.Fatalf("mensaje de s2:\n%s", txt)
	}
	if txt := m.prompt(s3); !strings.Contains(txt, "La spec de OT-001 cambió") || strings.Contains(txt, "LS-00") {
		t.Fatalf("mensaje de s3:\n%s", txt)
	}
}

// Un cambio que no es de spec llega por el canal con su prioridad, una sola vez.
func TestE2EUnaTarjetaQuePasaARevisionLlegaComoAvisoAlto(t *testing.T) {
	m := nuevoE2E(t)
	s1 := m.sesion("personal", "LS-001")
	m.ok("POST", "/api/tableros/ls/tarjetas/LS-001/mover", `{"a":"revision"}`)
	r := m.esperar(s1, 1)
	if r.Avisos[0].Prioridad != domain.PrioridadAlta {
		t.Fatalf("revisión es alta: %+v", r.Avisos[0])
	}
	txt := m.prompt(s1)
	if !strings.Contains(txt, "Avisos de amnesia") || !strings.Contains(txt, "[alta]") || !strings.Contains(txt, "«Revisión»") {
		t.Fatalf("mensaje:\n%s", txt)
	}
	if txt := m.prompt(s1); txt != "" {
		t.Fatalf("una sola vez: %q", txt)
	}
}

// El sensor: lo que pasa en otra terminal del workspace llega a sus sesiones, y
// no a las de otro workspace.
func TestE2ELoQuePasaEnOtraTerminalDelWorkspaceLlegaAsuSesiones(t *testing.T) {
	m := nuevoE2E(t)
	s1 := m.sesion("personal", "LS-001")
	s3 := m.sesion("otro", "OT-001")
	script := `sleep 0.3
printf '\033]7501;state=blocked:kind=permission:msg=%s\033\\' "$(printf 'rm -rf build' | base64)"
sleep 30`
	if _, err := m.tr.Terminales.Crear(pty.Opciones{
		ID: "sh-1", Dir: filepath.Join(m.raiz1, "app"), Cmd: []string{"bash", "--norc", "--noprofile", "-c", script},
		Env: []string{"PATH=" + os.Getenv("PATH"), "TERM=xterm-256color"},
	}); err != nil {
		t.Fatal(err)
	}
	r := m.esperar(s1, 1)
	if a := r.Avisos[0]; a.Tipo != domain.AvisoTipoTerminal || a.Prioridad != domain.PrioridadInfo || !strings.Contains(a.Resumen, "bloqueado esperando: rm -rf build") {
		t.Fatalf("%+v", a)
	}
	if txt := m.prompt(s1); !strings.Contains(txt, "terminal sh-1 está bloqueado") {
		t.Fatalf("mensaje:\n%s", txt)
	}
	// La de otro workspace no se entera: se le avisa de un cambio propio y solo ese llega.
	m.spec("ot", "OT-001", "x")
	r = m.esperar(s3, 1)
	if r.Avisos[0].Tipo != domain.AvisoTipoSpec {
		t.Fatalf("s3 solo recibe lo suyo: %+v", r.Avisos)
	}
}

// Un agente abierto a mano en una terminal de amnesia: su hook pide los avisos
// de la tarjeta de su carpeta; una sola vez; y nada fuera de un workspace.
func TestE2EElHookDelPuenteTraeLosAvisosDeLaTarjetaDeSuCarpeta(t *testing.T) {
	m := nuevoE2E(t)
	wt := filepath.Join(m.raiz1, "app", ".worktrees", "ls-001")
	if err := os.MkdirAll(filepath.Join(wt, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := m.svc.Campo(context.Background(), "ls", "LS-001", domain.Autor{Tipo: domain.AutorSistema, ID: "amnesia"}, "repos",
		[]domain.RepoTrabajo{{Repo: "app", Rama: "feature/x", Worktree: "h:" + wt}}); err != nil {
		t.Fatal(err)
	}
	// Un agente abierto a mano corre en una terminal viva del daemon.
	terminal := func(id, dir string) {
		t.Helper()
		if _, err := m.tr.Terminales.Crear(pty.Opciones{ID: id, Dir: dir, Cmd: []string{"sleep", "60"}, Env: []string{"PATH=" + os.Getenv("PATH")}}); err != nil {
			t.Fatal(err)
		}
	}
	terminal("t-mano", wt)
	terminal("t-otro", filepath.Join(m.raiz2, "app"))
	hook := func(terminal, cwd string) string {
		t.Helper()
		cuerpo, _ := json.Marshal(app.PeticionAvisosTerminal{Terminal: terminal, Cwd: cwd, Agente: "claude"})
		b := m.ok("POST", "/hooks/terminal/avisos", string(cuerpo))
		var out agente.SalidaHook
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatalf("%s: %v", b, err)
		}
		if out.HookSpecificOutput == nil {
			return ""
		}
		if out.HookSpecificOutput.HookEventName != "UserPromptSubmit" {
			t.Fatalf("evento: %+v", out.HookSpecificOutput)
		}
		return out.HookSpecificOutput.AdditionalContext
	}

	// Al arrancar el agente (SessionStart del puente) ya queda siguiendo su carpeta.
	m.tr.ContextoTerminal(app.PeticionContextoTerminal{Terminal: "t-mano", Cwd: filepath.Join(wt, "src"), Agente: "claude"})
	al, ok := m.canal.Alcance("t-mano")
	if !ok || al.Tarjeta != "LS-001" || al.Tablero != "ls" || al.Workspace != "personal" || al.Terminal != "t-mano" {
		t.Fatalf("alcance del agente a mano: %+v %v", al, ok)
	}
	if txt := hook("t-mano", filepath.Join(wt, "src")); txt != "" {
		t.Fatalf("al empezar no hay nada: %q", txt)
	}
	m.spec("ls", "LS-001", "cambio para el agente a mano")
	m.esperar("t-mano", 1)

	// La API: lo pendiente, y darlo por entregado.
	r := m.pendientes("t-mano")
	if len(r.Avisos) != 1 || r.Avisos[0].Sesion != "t-mano" {
		t.Fatalf("%+v", r)
	}
	if c, _ := m.pedir("POST", "/api/sesiones/t-mano/avisos/entregados", `{`); c != 400 {
		t.Fatalf("cuerpo inválido = %d", c)
	}
	var marcados struct{ Marcados int }
	_ = json.Unmarshal(m.ok("POST", "/api/sesiones/t-mano/avisos/entregados", fmt.Sprintf(`{"ids":[%q]}`, r.Avisos[0].ID)), &marcados)
	if marcados.Marcados != 1 {
		t.Fatalf("marcados: %+v", marcados)
	}
	if r := m.pendientes("t-mano"); len(r.Avisos) != 0 {
		t.Fatalf("ya entregado: %+v", r)
	}

	// Y por el hook, una sola vez.
	m.spec("ls", "LS-001", "otro cambio para el agente a mano")
	m.esperar("t-mano", 1)
	txt := hook("t-mano", wt)
	if !strings.Contains(txt, "Avisos de amnesia") || !strings.Contains(txt, "La spec de LS-001 cambió") || !strings.Contains(txt, "ahora v3") {
		t.Fatalf("hook:\n%s", txt)
	}
	if txt := hook("t-mano", wt); txt != "" {
		t.Fatalf("una sola vez: %q", txt)
	}

	// El registro de uso anota también lo que recibe un agente abierto a mano (con su
	// terminal como sesión): un aviso del entorno es una entrega del bloque entorno; el de
	// spec no es un bloque.
	if b := m.uso("personal")[domain.BloqueEntorno]; b.Entregas != 0 {
		t.Fatalf("todavía no se le entregó el entorno: %+v", b)
	}
	ev, err := domain.NuevoEvento("ls", domain.EvEntornoCambiado, "LS-001", domain.Autor{Tipo: domain.AutorSistema, ID: "amnesia"},
		domain.PayloadEntorno{Entorno: domain.Entorno{Slug: "ls-001", Estado: domain.EntornoCaido}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.hub.Publicar(context.Background(), ev); err != nil {
		t.Fatal(err)
	}
	m.esperar("t-mano", 1)
	if txt := hook("t-mano", wt); !strings.Contains(txt, "cayó") {
		t.Fatalf("hook:\n%s", txt)
	}
	if b := m.uso("personal")[domain.BloqueEntorno]; b.Entregas != 1 || b.Sesiones != 1 || b.Tokens <= 0 {
		t.Fatalf("la entrega al agente abierto a mano consta: %+v", b)
	}

	// Fuera de cualquier workspace no hay canal; y en otro workspace, otra sesión.
	terminal("t-fuera", t.TempDir())
	if txt := hook("t-fuera", t.TempDir()); txt != "" {
		t.Fatalf("fuera de un workspace: %q", txt)
	}
	if txt := hook("t-inventada", wt); txt != "" {
		t.Fatalf("una terminal que el daemon no tiene no crea seguimientos: %q", txt)
	}
	if _, ok := m.canal.Alcance("t-inventada"); ok {
		t.Fatal("no debe quedar un seguimiento de una terminal inventada")
	}
	if txt := hook("", wt); txt != "" {
		t.Fatalf("sin terminal: %q", txt)
	}
	hook("t-otro", filepath.Join(m.raiz2, "app"))
	m.spec("ls", "LS-001", "tercer cambio")
	m.esperar("t-mano", 1)
	if r := m.pendientes("t-otro"); len(r.Avisos) != 0 {
		t.Fatalf("la terminal del otro workspace no recibe lo de LS-001: %+v", r)
	}
}

func TestE2ERutasDelCanalErrores(t *testing.T) {
	m := nuevoE2E(t)
	for _, c := range []struct {
		metodo, ruta, cuerpo string
		quiero               int
	}{
		{"GET", "/api/sesiones/no-existe/avisos?pendientes=1", "", 404},
		{"GET", "/api/sesiones/no-existe/avisos", "", 404},
		{"POST", "/api/sesiones/no-existe/avisos/entregados", `{"ids":["x"]}`, 404},
		{"GET", "/api/sesiones/x/avisos?desde=mañana", "", 400},
		{"POST", "/hooks/terminal/avisos", `{`, 400},
	} {
		if cod, b := m.pedir(c.metodo, c.ruta, c.cuerpo); cod != c.quiero {
			t.Errorf("%s %s = %d, quiero %d (%s)", c.metodo, c.ruta, cod, c.quiero, b)
		}
	}
}

func TestParsearDesde(t *testing.T) {
	ahora := time.Date(2026, 10, 20, 12, 0, 0, 0, time.UTC)
	for entrada, quiero := range map[string]time.Time{
		"":                     ahora.Add(-24 * time.Hour),
		"30m":                  ahora.Add(-30 * time.Minute),
		"2h":                   ahora.Add(-2 * time.Hour),
		"2026-10-20T10:00:00Z": time.Date(2026, 10, 20, 10, 0, 0, 0, time.UTC),
	} {
		got, err := canalapi.ParsearDesde(entrada, ahora, 24*time.Hour)
		if err != nil || !got.Equal(quiero) {
			t.Errorf("%q = %v %v, quiero %v", entrada, got, err, quiero)
		}
	}
	for _, mal := range []string{"ayer", "-5m", "12"} {
		if _, err := canalapi.ParsearDesde(mal, ahora, time.Hour); err == nil {
			t.Errorf("%q debe rechazarse", mal)
		}
	}
}

// Dos sesiones sueltas en un mismo hilo: lo que una anota en el hilo le llega a
// la otra como aviso; a la que lo anota y a las de otro hilo, no.
func TestE2ELoQueUnaSesionAnotaEnElHiloLeLlegaALasOtras(t *testing.T) {
	m := nuevoE2E(t)
	var hilo domain.Hilo
	if err := json.Unmarshal(m.ok("POST", "/api/workspaces/personal/hilos", `{"nombre":"checkout","repos":["app"]}`), &hilo); err != nil {
		t.Fatal(err)
	}
	var otro domain.Hilo
	if err := json.Unmarshal(m.ok("POST", "/api/workspaces/personal/hilos", `{"nombre":"reportes","repos":["app"]}`), &otro); err != nil {
		t.Fatal(err)
	}
	lanzar := func(h string) string {
		var res app.ResultadoSesion
		if err := json.Unmarshal(m.ok("POST", "/api/sesiones", fmt.Sprintf(`{"workspace":"personal","repo":"app","hilo":%q}`, h)), &res); err != nil {
			t.Fatal(err)
		}
		m.ok("GET", "/hooks/session-start?sesion="+res.Sesion.ID, "")
		return res.Sesion.ID
	}
	a, b, c := lanzar(hilo.ID), lanzar(hilo.ID), lanzar(otro.ID)

	_, err := m.tr.ServicioMemoria().Observar(context.Background(), memoriaPeticion("personal", a, hilo.ID))
	if err != nil {
		t.Fatal(err)
	}
	r := m.esperar(b, 1)
	if x := r.Avisos[0]; x.Tipo != domain.AvisoTipoDecision || x.Ref != hilo.ID || !strings.Contains(x.Resumen, "usar cola") {
		t.Fatalf("la otra sesión del hilo recibe la decisión: %+v", x)
	}
	for _, id := range []string{a, c} {
		if r := m.pendientes(id); len(r.Avisos) != 0 {
			t.Fatalf("la autora y la de otro hilo no reciben nada: %+v", r)
		}
	}
	if txt := m.prompt(b); !strings.Contains(txt, "Decisión en el hilo") {
		t.Fatalf("mensaje:\n%s", txt)
	}
}

func memoriaPeticion(workspace, sesion, hilo string) memoria.Peticion {
	return memoria.Peticion{Observacion: domain.Observacion{
		Workspace: workspace, Autor: domain.AutorObsAgente(sesion), Sesion: sesion, Tipo: domain.ObsDecision,
		Titulo: "usar cola", Texto: "por los picos", Hilo: hilo,
	}}
}

// herramienta es el PreToolUse de la sesión: el agente va a llamar a esa herramienta.
func (m *mundoE2E) herramienta(sesion, nombre string, entrada map[string]any) {
	m.t.Helper()
	cuerpo, _ := json.Marshal(map[string]any{"session_id": sesion, "hook_event_name": "PreToolUse", "tool_name": nombre, "tool_input": entrada})
	r := httptest.NewRequest("POST", "/hooks/PreToolUse", strings.NewReader(string(cuerpo)))
	r.Header.Set(agente.CabeceraSesion, sesion)
	rec := httptest.NewRecorder()
	m.mux.ServeHTTP(rec, r)
	if rec.Code != 200 {
		m.t.Fatalf("PreToolUse %s = %d %s", nombre, rec.Code, rec.Body)
	}
}

// uso pide el resumen del registro de uso del contexto de un workspace.
func (m *mundoE2E) uso(workspace string) map[domain.BloqueContexto]domain.ResumenBloque {
	m.t.Helper()
	var u canal.ResumenUso
	if err := json.Unmarshal(m.ok("GET", "/api/workspaces/"+workspace+"/memoria/contexto-uso?desde=1h", ""), &u); err != nil {
		m.t.Fatal(err)
	}
	if u.Workspace != workspace || len(u.Bloques) != 4 {
		m.t.Fatalf("resumen: %+v", u)
	}
	out := map[domain.BloqueContexto]domain.ResumenBloque{}
	for _, b := range u.Bloques {
		out[b.Bloque] = b
	}
	return out
}

// El registro cuenta lo que se le entrega a cada sesión (el paquete de inicio,
// los avisos del entorno y de otras terminales) y lo que usa después (las
// herramientas del detalle, el anexo de un relevo, el detalle de un aviso), sin
// mezclar workspaces ni contar herramientas ajenas.
func TestE2EElRegistroCuentaEntregasYUsosDeContexto(t *testing.T) {
	m := nuevoE2E(t)
	// personal tiene memoria; otro, ninguna.
	if _, err := m.tr.ServicioMemoria().Observar(context.Background(), memoria.Peticion{Observacion: domain.Observacion{
		Workspace: "personal", Autor: domain.AutorObsCierre, Tipo: domain.ObsConvencion, Titulo: "Tests con tablas", Texto: "Los tests usan tablas."}}); err != nil {
		t.Fatal(err)
	}
	s1 := m.sesion("personal", "LS-001")
	s3 := m.sesion("otro", "OT-001")

	// Al arrancar solo se entregó la memoria (el paquete de inicio); nada se usó.
	u := m.uso("personal")
	if b := u[domain.BloqueMemoria]; b.Entregas != 1 || b.Tokens <= 0 || b.UsosTotal != 0 {
		t.Fatalf("memoria al arrancar: %+v", b)
	}
	if b := u[domain.BloqueEntorno]; b.Entregas != 0 || b.UsosTotal != 0 {
		t.Fatalf("el entorno no se entregó: %+v", b)
	}

	// El entorno cae y otra terminal del workspace se bloquea: llegan como avisos con el mensaje.
	sistema := domain.Autor{Tipo: domain.AutorSistema, ID: "amnesia"}
	ev, err := domain.NuevoEvento("ls", domain.EvEntornoCambiado, "LS-001", sistema,
		domain.PayloadEntorno{Entorno: domain.Entorno{Slug: "ls-001", Estado: domain.EntornoCaido, Motivo: "la base no arranca"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.hub.Publicar(context.Background(), ev); err != nil {
		t.Fatal(err)
	}
	script := `sleep 0.3
printf '\033]7501;state=blocked:kind=permission:msg=%s\033\\' "$(printf 'rm -rf build' | base64)"
sleep 30`
	if _, err := m.tr.Terminales.Crear(pty.Opciones{
		ID: "sh-1", Dir: filepath.Join(m.raiz1, "app"), Cmd: []string{"bash", "--norc", "--noprofile", "-c", script},
		Env: []string{"PATH=" + os.Getenv("PATH"), "TERM=xterm-256color"},
	}); err != nil {
		t.Fatal(err)
	}
	m.esperar(s1, 2)
	// Consultar no es entregar: todavía no consta.
	if b := m.uso("personal")[domain.BloqueEntorno]; b.Entregas != 0 {
		t.Fatalf("lo pendiente no cuenta como entregado: %+v", b)
	}
	if txt := m.prompt(s1); !strings.Contains(txt, "cayó") || !strings.Contains(txt, "terminal sh-1") {
		t.Fatalf("mensaje:\n%s", txt)
	}
	if txt := m.prompt(s1); txt != "" { // una sola vez: no se cuenta dos veces
		t.Fatalf("segunda vez: %q", txt)
	}
	u = m.uso("personal")
	if b := u[domain.BloqueEntorno]; b.Entregas != 1 || b.Sesiones != 1 || b.Tokens <= 0 || b.UsosTotal != 0 {
		t.Fatalf("entorno entregado y sin usar: %+v", b)
	}
	if b := u[domain.BloqueTerminales]; b.Entregas != 1 || b.Tokens <= 0 {
		t.Fatalf("terminales entregado: %+v", b)
	}

	// Usos: la herramienta del entorno (dos veces), la de otro servidor que se llama igual (no
	// cuenta), el anexo de un relevo (no se le ofreció) y el detalle de los avisos.
	m.herramienta(s1, "mcp__amnesia-env__env_status", nil)
	m.herramienta(s1, "mcp__amnesia-env__env_logs", map[string]any{"lineas": 20})
	m.herramienta(s1, "mcp__otro__env_status", nil)
	m.herramienta(s1, "mcp__amnesia__mem_note", map[string]any{"titulo": "x"}) // escribir no es usar
	m.herramienta(s1, "Read", map[string]any{"file_path": filepath.Join(m.raiz1, "docs", "guia.md")})
	m.herramienta(s1, "Read", map[string]any{"file_path": filepath.Join(m.raiz1, "relevos", "abc.md")})
	if _, err := m.avisos.Cambios(context.Background(), agenteDe(t, m, s1), time.Now().Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	u = m.uso("personal")
	e := u[domain.BloqueEntorno]
	if e.UsosHerramienta != 2 || e.UsosAviso != 1 || e.UsosTotal != 3 || e.SesionesQueLoUsaron != 1 || e.UsosSinEntrega != 0 {
		t.Fatalf("entorno usado: %+v", e)
	}
	if tm := u[domain.BloqueTerminales]; tm.UsosAviso != 1 || tm.SesionesQueLoUsaron != 1 {
		t.Fatalf("pedir el detalle del aviso de la terminal: %+v", tm)
	}
	if r := u[domain.BloqueRelevo]; r.Entregas != 0 || r.UsosArchivo != 1 || r.UsosSinEntrega != 1 {
		t.Fatalf("relevo abierto sin que se ofreciera: %+v", r)
	}
	if mem := u[domain.BloqueMemoria]; mem.UsosTotal != 0 {
		t.Fatalf("mem_note escribe, no usa la memoria: %+v", mem)
	}

	// Otro workspace: su propio registro. Sin memoria, su paquete de inicio no entrega
	// memoria (la línea de commits no cuenta).
	uo := m.uso("otro")
	if b := uo[domain.BloqueMemoria]; b.Entregas != 0 {
		t.Fatalf("otro workspace, memoria: %+v", b)
	}
	if b := uo[domain.BloqueEntorno]; b.Entregas != 0 || b.UsosTotal != 0 {
		t.Fatalf("lo del otro workspace no se mezcla: %+v", b)
	}
	m.herramienta(s3, "mcp__amnesia__mem_search", map[string]any{"q": "pagos"})
	// Sin entrega previa: un uso que no se le ofreció.
	if b := m.uso("otro")[domain.BloqueMemoria]; b.UsosHerramienta != 1 || b.UsosSinEntrega != 1 {
		t.Fatalf("memoria usada en otro: %+v", b)
	}
	if b := m.uso("personal")[domain.BloqueMemoria]; b.UsosHerramienta != 0 {
		t.Fatalf("el uso de s3 no es de personal: %+v", b)
	}

	// Errores de la ruta.
	for _, c := range []struct {
		ruta   string
		quiero int
	}{
		{"/api/workspaces/no-existe/memoria/contexto-uso", 404},
		{"/api/workspaces/personal/memoria/contexto-uso?desde=ayer", 400},
	} {
		if cod, b := m.pedir("GET", c.ruta, ""); cod != c.quiero {
			t.Errorf("%s = %d, quiero %d (%s)", c.ruta, cod, c.quiero, b)
		}
	}
}

func agenteDe(t *testing.T, m *mundoE2E, id string) agente.Sesion {
	t.Helper()
	s, ok := m.registro.Obtener(id)
	if !ok {
		t.Fatalf("la sesión %s no existe", id)
	}
	return s
}
