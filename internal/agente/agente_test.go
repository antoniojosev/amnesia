package agente

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

type contextosFalsos struct {
	vigente    int
	sugerencia string   // lo que devuelve Sugerencia
	prompts    []string // mensajes por los que se preguntó
	inicios    int
}

func (c *contextosFalsos) Inicio(s Sesion) (string, int, error) {
	c.inicios++
	if s.Tarjeta == "" && s.Workspace == "" {
		return "", 0, nil
	}
	if s.Tarjeta == "" {
		return "PAQUETE " + s.Workspace, 0, nil
	}
	return "TARJETA " + s.Tarjeta, c.vigente, nil
}
func (c *contextosFalsos) Sugerencia(s Sesion, prompt string) string {
	c.prompts = append(c.prompts, prompt)
	return c.sugerencia
}
func (c *contextosFalsos) AvisoSpec(tablero, tarjeta string, vista int) (string, int) {
	if c.vigente > vista {
		return "la spec cambió", c.vigente
	}
	return "", c.vigente
}

func montar(t *testing.T) (*Registro, *contextosFalsos, *httptest.Server, *[]Sesion) {
	t.Helper()
	reg := NuevoRegistro()
	ctx := &contextosFalsos{vigente: 1}
	var paradas []Sesion
	rc := &Receptor{Registro: reg, Contextos: ctx, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), AlParar: func(s Sesion) { paradas = append(paradas, s) }}
	mux := http.NewServeMux()
	rc.Registrar(mux)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return reg, ctx, srv, &paradas
}

func hook(t *testing.T, srv *httptest.Server, sesion, evento string, cuerpo map[string]any) SalidaHook {
	t.Helper()
	b, _ := json.Marshal(cuerpo)
	req, _ := http.NewRequest("POST", srv.URL+"/hooks/"+evento, strings.NewReader(string(b)))
	req.Header.Set(CabeceraSesion, sesion)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var out SalidaHook
	_ = json.NewDecoder(res.Body).Decode(&out)
	return out
}

func TestCicloDeEstados(t *testing.T) {
	reg, ctx, srv, paradas := montar(t)
	id := NuevoID()
	if len(id) != 36 || id[14] != '4' {
		t.Fatalf("uuid v4: %s", id)
	}
	cambios, cancelar := reg.Suscribir()
	defer cancelar()
	reg.Registrar(Sesion{ID: id, Agente: "claude", Tablero: "per", Tarjeta: "PER-001"})

	res, err := http.Get(srv.URL + "/hooks/session-start?sesion=" + id)
	if err != nil {
		t.Fatal(err)
	}
	var ini SalidaHook
	_ = json.NewDecoder(res.Body).Decode(&ini)
	if ini.HookSpecificOutput == nil || ini.HookSpecificOutput.AdditionalContext != "TARJETA PER-001" || ini.HookSpecificOutput.HookEventName != "SessionStart" {
		t.Fatalf("session-start: %+v", ini.HookSpecificOutput)
	}

	if out := hook(t, srv, id, "UserPromptSubmit", map[string]any{"prompt": "hola"}); out.HookSpecificOutput != nil {
		t.Fatal("sin cambio de spec no hay aviso")
	}
	hook(t, srv, id, "PreToolUse", map[string]any{"tool_name": "Edit"})
	hook(t, srv, id, "Notification", map[string]any{"notification_type": "permission_prompt", "message": "Claude needs your permission to use Bash"})
	s, _ := reg.Obtener(id)
	if s.Estado != TeNecesita || !strings.Contains(s.Motivo, "permission") || !s.Tocado {
		t.Fatalf("te necesita: %+v", s)
	}
	ctx.vigente = 2
	out := hook(t, srv, id, "UserPromptSubmit", map[string]any{})
	if out.HookSpecificOutput == nil || out.HookSpecificOutput.AdditionalContext != "la spec cambió" {
		t.Fatalf("aviso de spec: %+v", out.HookSpecificOutput)
	}
	if out := hook(t, srv, id, "UserPromptSubmit", map[string]any{}); out.HookSpecificOutput != nil {
		t.Fatal("el aviso se da una sola vez")
	}
	hook(t, srv, id, "Stop", map[string]any{"last_assistant_message": "Listo: filtro por estado."})
	s, _ = reg.Obtener(id)
	if s.Estado != Idle || s.UltimoMsg != "Listo: filtro por estado." || s.Motivo != "" {
		t.Fatalf("idle: %+v", s)
	}
	hook(t, srv, id, "SessionEnd", map[string]any{"reason": "other"})
	if s, _ = reg.Obtener(id); s.Estado != Terminada || len(*paradas) != 2 {
		t.Fatalf("terminada: %+v paradas %d", s, len(*paradas))
	}

	var vistos []Estado
	for len(cambios) > 0 {
		vistos = append(vistos, (<-cambios).Sesion.Estado)
	}
	quiere := []Estado{Preparando, Idle, Trabajando, TeNecesita, Trabajando, Idle, Terminada}
	if len(vistos) != len(quiere) {
		t.Fatalf("cambios %v, quiere %v", vistos, quiere)
	}
	for i := range quiere {
		if vistos[i] != quiere[i] {
			t.Fatalf("cambios %v, quiere %v", vistos, quiere)
		}
	}
	// Una sesión que amnesia no lanzó no se toca.
	if out := hook(t, srv, "otra", "UserPromptSubmit", map[string]any{"session_id": "otra"}); out.HookSpecificOutput != nil {
		t.Fatal("sesión ajena")
	}
}

func TestSettingsYComando(t *testing.T) {
	b, err := SettingsSesion("http://127.0.0.1:9810", "abc", "/home/x/bin/amnesia", "")
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		Hooks map[string][]struct {
			Hooks []map[string]any `json:"hooks"`
		} `json:"hooks"`
	}
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatal(err)
	}
	ss := v.Hooks["SessionStart"][0].Hooks[0]
	if ss["type"] != "command" || !strings.Contains(ss["command"].(string), "hook session-start --url 'http://127.0.0.1:9810' --session abc") {
		t.Fatalf("SessionStart debe ser command: %v", ss)
	}
	if !strings.Contains(string(b), `"mcp__amnesia"`) {
		t.Fatal("las herramientas de tarjeta deben ir permitidas")
	}
	if !strings.Contains(string(b), `"mcp__amnesia-env"`) {
		t.Fatal("las herramientas del entorno de la tarjeta deben ir permitidas")
	}
	stop := v.Hooks["Stop"][0].Hooks[0]
	if stop["type"] != "http" || stop["url"] != "http://127.0.0.1:9810/hooks/Stop" {
		t.Fatalf("Stop http: %v", stop)
	}
	// Todo lo que la memoria necesita de la conversación debe ir registrado.
	for _, ev := range []string{"UserPromptSubmit", "PreToolUse", "Stop", "SessionEnd", "PostCompact"} {
		h := v.Hooks[ev][0].Hooks[0]
		if h["type"] != "http" || h["url"] != "http://127.0.0.1:9810/hooks/"+ev {
			t.Errorf("%s debe estar registrado como hook http: %v", ev, h)
		}
	}
	if c := ComandoClaude("abc", "/s.json", "/m.json", "", true, "", false); strings.Join(c, " ") != "claude --settings /s.json --mcp-config /m.json --resume abc" {
		t.Fatalf("retomar: %v", c)
	}
	if c := ComandoClaude("abc", "/s.json", "", "opus", false, "", false); strings.Join(c, " ") != "claude --settings /s.json --session-id abc --model opus" {
		t.Fatalf("nueva: %v", c)
	}
}

func TestComandoClaudeConContexto(t *testing.T) {
	c := ComandoClaude("abc", "/s.json", "", "", false, "/home/x/ctx", false)
	i := slices.Index(c, "--add-dir")
	if i < 0 || c[i+1] != "/home/x/ctx" {
		t.Fatalf("falta --add-dir con la carpeta: %v", c)
	}
	// --add-dir es variádico: lo que sigue a la carpeta tiene que ser otra opción.
	if !strings.HasPrefix(c[i+2], "--") {
		t.Fatalf("--add-dir no va seguido de una opción: %v", c)
	}
	j := slices.Index(c, "--append-system-prompt")
	if j < 0 || !strings.Contains(c[j+1], "/home/x/ctx") {
		t.Fatalf("falta la línea de la carpeta de contexto: %v", c)
	}
	if env := EnvContexto("/home/x/ctx"); env[VariableContexto] != "/home/x/ctx" || env["CLAUDE_CODE_ADDITIONAL_DIRECTORIES_CLAUDE_MD"] != "1" {
		t.Fatalf("entorno: %v", env)
	}
	if EnvContexto("") != nil {
		t.Fatal("sin carpeta no hay entorno de contexto")
	}

	b, err := SettingsSesion("http://127.0.0.1:9810", "abc", "/bin/amnesia", "/home/x/.claude/projects/-home-x-ctx/memory")
	if err != nil {
		t.Fatal(err)
	}
	var v map[string]any
	if err := json.Unmarshal(b, &v); err != nil || v["autoMemoryDirectory"] != "/home/x/.claude/projects/-home-x-ctx/memory" {
		t.Fatalf("autoMemoryDirectory: %v %s", err, b)
	}
	b, _ = SettingsSesion("http://127.0.0.1:9810", "abc", "/bin/amnesia", "")
	if strings.Contains(string(b), "autoMemoryDirectory") {
		t.Fatal("sin memoria compartida no se fija autoMemoryDirectory")
	}
}

// Con la entrega inmediata el comando carga el servidor de canal. La bandera es
// variádica: lo que le sigue a «server:<nombre>» tiene que ser otra opción, o se
// tragaría el --session-id.
func TestComandoClaudeConCanales(t *testing.T) {
	for _, retomar := range []bool{false, true} {
		c := ComandoClaude("abc", "/s.json", "/m.json", "", retomar, "/home/x/ctx", true)
		i := slices.Index(c, FlagCanales)
		if i < 0 || c[i+1] != "server:"+NombreCanal {
			t.Fatalf("falta la bandera de canales con el servidor de amnesia (retomar=%v): %v", retomar, c)
		}
		if !strings.HasPrefix(c[i+2], "--") {
			t.Fatalf("la bandera de canales no va seguida de una opción: %v", c)
		}
	}
	if c := ComandoClaude("abc", "/s.json", "", "", false, "", false); slices.Contains(c, FlagCanales) {
		t.Fatalf("sin canal.channels no se carga ningún canal: %v", c)
	}
}

func TestConfigCanalLanzaElBinarioPorStdio(t *testing.T) {
	cfg := ConfigCanal("/opt/amnesia/amnesia", "http://127.0.0.1:9810/", "abc")
	if cfg["type"] != "stdio" || cfg["command"] != "/opt/amnesia/amnesia" {
		t.Fatalf("config: %v", cfg)
	}
	if got := strings.Join(cfg["args"].([]string), " "); got != "hook channel --url http://127.0.0.1:9810 --session abc" {
		t.Fatalf("args: %q", got)
	}
}

func TestNecesitaSegunNotificacion(t *testing.T) {
	reg, _, srv, _ := montar(t)
	id := NuevoID()
	reg.Registrar(Sesion{ID: id, Tablero: "per", Tarjeta: "PER-001"})
	casos := []struct {
		evento string
		cuerpo map[string]any
		quiere string
	}{
		{"Notification", map[string]any{"notification_type": "permission_prompt", "message": "x"}, NecesitaPermiso},
		{"Notification", map[string]any{"notification_type": "elicitation_dialog", "message": "x"}, NecesitaPregunta},
		{"Notification", map[string]any{"notification_type": "agent_needs_input"}, NecesitaPregunta},
		{"Notification", map[string]any{"notification_type": "algo_nuevo"}, NecesitaPregunta},
		{"PermissionRequest", map[string]any{"tool_name": "Bash"}, NecesitaPermiso},
	}
	for _, c := range casos {
		hook(t, srv, id, c.evento, c.cuerpo)
		if s, _ := reg.Obtener(id); s.Estado != TeNecesita || s.Necesita != c.quiere {
			t.Fatalf("%s %v: %+v, quiere %q", c.evento, c.cuerpo, s, c.quiere)
		}
	}
	// idle_prompt no es "te necesita" y al salir del estado se limpia.
	hook(t, srv, id, "Notification", map[string]any{"notification_type": "idle_prompt"})
	if s, _ := reg.Obtener(id); s.Estado != Idle || s.Necesita != "" || s.Motivo != "" {
		t.Fatalf("idle: %+v", s)
	}
	hook(t, srv, id, "PermissionRequest", map[string]any{"tool_name": "Bash"})
	hook(t, srv, id, "PreToolUse", map[string]any{"tool_name": "Read"})
	if s, _ := reg.Obtener(id); s.Estado != Trabajando || s.Necesita != "" {
		t.Fatalf("trabajando: %+v", s)
	}
}

// Una sesión sin tarjeta (nueva sesión de un workspace) recibe el paquete de
// memoria al abrirse, pero no tiene aviso de spec: los hooks no consultan la
// spec y el estado avanza igual.
func TestSesionSinTarjeta(t *testing.T) {
	reg, ctx, srv, paradas := montar(t)
	ctx.vigente = 7 // si se consultara, habría aviso
	id := NuevoID()
	reg.Registrar(Sesion{ID: id, Agente: "claude", Workspace: "personal", Repo: "catalogo", Terminal: "ses-x"})

	res, err := http.Get(srv.URL + "/hooks/session-start?sesion=" + id)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var ini SalidaHook
	_ = json.NewDecoder(res.Body).Decode(&ini)
	if ini.HookSpecificOutput == nil || ini.HookSpecificOutput.AdditionalContext != "PAQUETE personal" {
		t.Fatalf("sin tarjeta recibe el paquete de memoria: %+v", ini.HookSpecificOutput)
	}
	if s, _ := reg.Obtener(id); s.Estado != Idle || s.SpecVista != 0 {
		t.Fatalf("tras SessionStart espera el primer prompt: %+v", s)
	}
	if out := hook(t, srv, id, "UserPromptSubmit", map[string]any{"prompt": "hola"}); out.HookSpecificOutput != nil {
		t.Fatalf("sin tarjeta no hay aviso de spec: %+v", out.HookSpecificOutput)
	}
	if s, _ := reg.Obtener(id); s.Estado != Trabajando || s.Workspace != "personal" || s.Repo != "catalogo" {
		t.Fatalf("estado y ubicación: %+v", s)
	}
	hook(t, srv, id, "Stop", map[string]any{"last_assistant_message": "listo"})
	if len(*paradas) != 1 || (*paradas)[0].Tarjeta != "" {
		t.Fatalf("Stop avisa con la sesión sin tarjeta: %+v", *paradas)
	}
}

// Una sesión sin workspace (ni tarjeta) no tiene memoria: nada que inyectar ni que sugerir.
func TestSesionSinWorkspaceNoRecibeMemoria(t *testing.T) {
	reg, ctx, srv, _ := montar(t)
	ctx.sugerencia = "no debería llegar"
	id := NuevoID()
	reg.Registrar(Sesion{ID: id, Agente: "claude"})
	res, err := http.Get(srv.URL + "/hooks/session-start?sesion=" + id)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var ini SalidaHook
	_ = json.NewDecoder(res.Body).Decode(&ini)
	if ini.HookSpecificOutput != nil {
		t.Fatalf("sin workspace ni tarjeta no hay contexto: %+v", ini.HookSpecificOutput)
	}
	if out := hook(t, srv, id, "UserPromptSubmit", map[string]any{"prompt": "cuál era la decisión del webhook"}); out.HookSpecificOutput != nil || len(ctx.prompts) != 0 {
		t.Fatalf("no se consulta la memoria sin workspace: %+v prompts=%v", out.HookSpecificOutput, ctx.prompts)
	}
}

// La sugerencia de memoria viaja en el contexto del mensaje, sola o junto al aviso de spec.
func TestSugerenciaEnElMensaje(t *testing.T) {
	reg, ctx, srv, _ := montar(t)
	id := NuevoID()
	reg.Registrar(Sesion{ID: id, Agente: "claude", Workspace: "personal", Repo: "api"})

	if out := hook(t, srv, id, "UserPromptSubmit", map[string]any{"prompt": "hola"}); out.HookSpecificOutput != nil {
		t.Fatalf("sin coincidencia no se agrega nada: %+v", out.HookSpecificOutput)
	}
	ctx.sugerencia = "decision · Usar cola para el webhook — reintenta solo"
	out := hook(t, srv, id, "UserPromptSubmit", map[string]any{"prompt": "qué pasó con el webhook"})
	if out.HookSpecificOutput == nil || out.HookSpecificOutput.HookEventName != "UserPromptSubmit" || out.HookSpecificOutput.AdditionalContext != ctx.sugerencia {
		t.Fatalf("sugerencia: %+v", out.HookSpecificOutput)
	}
	if len(ctx.prompts) != 2 || ctx.prompts[1] != "qué pasó con el webhook" {
		t.Fatalf("la memoria recibe el mensaje: %v", ctx.prompts)
	}

	// Con tarjeta y spec nueva: primero el aviso, luego las líneas de memoria.
	conTarjeta := NuevoID()
	reg.Registrar(Sesion{ID: conTarjeta, Agente: "claude", Workspace: "personal", Tablero: "per", Tarjeta: "PER-001"})
	ctx.vigente = 2
	out = hook(t, srv, conTarjeta, "UserPromptSubmit", map[string]any{"prompt": "sigue con el webhook"})
	quiere := "la spec cambió\n\n" + ctx.sugerencia
	if out.HookSpecificOutput == nil || out.HookSpecificOutput.AdditionalContext != quiere {
		t.Fatalf("aviso y sugerencia: %+v", out.HookSpecificOutput)
	}
	if s, _ := reg.Obtener(conTarjeta); s.SpecVista != 2 {
		t.Fatalf("el aviso anota la versión vista: %+v", s)
	}
}

// PostCompact no admite hookSpecificOutput en Claude Code (su salida solo se
// muestra en pantalla): el receptor responde {} y no toca el estado. El
// reenvío del paquete lo hace SessionStart con source «compact», que llama al
// mismo GET /hooks/session-start y recibe el paquete recalculado.
func TestPostCompactNoMandaContextoYSessionStartLoReenvia(t *testing.T) {
	reg, ctx, srv, _ := montar(t)
	id := NuevoID()
	reg.Registrar(Sesion{ID: id, Agente: "claude", Workspace: "personal", Tablero: "per", Tarjeta: "PER-001"})
	hook(t, srv, id, "UserPromptSubmit", map[string]any{"prompt": "hola"})
	antes := ctx.inicios
	ctx.vigente = 3
	req, _ := http.NewRequest("POST", srv.URL+"/hooks/PostCompact", strings.NewReader(`{"trigger":"auto","compact_summary":"resumen"}`))
	req.Header.Set(CabeceraSesion, id)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	crudo, _ := io.ReadAll(res.Body)
	if strings.TrimSpace(string(crudo)) != "{}" {
		t.Fatalf("PostCompact responde {} (Claude Code mostraría cualquier otra salida en pantalla): %s", crudo)
	}
	if ctx.inicios != antes {
		t.Fatalf("PostCompact no recalcula el paquete: %d → %d", antes, ctx.inicios)
	}
	if s, _ := reg.Obtener(id); s.Estado != Trabajando {
		t.Fatalf("PostCompact no cambia el estado: %+v", s)
	}

	// Justo después, SessionStart(compact) vuelve a pedir el paquete y lo recibe recalculado.
	res2, err := http.Get(srv.URL + "/hooks/session-start?sesion=" + id)
	if err != nil {
		t.Fatal(err)
	}
	defer res2.Body.Close()
	var ini SalidaHook
	_ = json.NewDecoder(res2.Body).Decode(&ini)
	if ini.HookSpecificOutput == nil || ini.HookSpecificOutput.HookEventName != "SessionStart" || ini.HookSpecificOutput.AdditionalContext != "TARJETA PER-001" {
		t.Fatalf("SessionStart tras compactar reenvía el paquete: %+v", ini.HookSpecificOutput)
	}
	if ctx.inicios != antes+1 {
		t.Fatalf("el paquete se recalcula en SessionStart: %d → %d", antes, ctx.inicios)
	}
	if s, _ := reg.Obtener(id); s.SpecVista != 3 {
		t.Fatalf("la spec vista se anota al reenviar: %+v", s)
	}
}

// conversacionFalsa anota lo que el receptor le pasa.
type conversacionFalsa struct{ eventos []string }

func (c *conversacionFalsa) AlPrompt(s Sesion, prompt string) {
	c.eventos = append(c.eventos, "prompt:"+s.ID+":"+prompt)
}
func (c *conversacionFalsa) AlTocarArchivo(s Sesion, ruta string) {
	c.eventos = append(c.eventos, "archivo:"+ruta)
}
func (c *conversacionFalsa) AlResponder(s Sesion, respuesta, transcript string) {
	c.eventos = append(c.eventos, "responder:"+s.Workspace+":"+respuesta+":"+transcript)
}
func (c *conversacionFalsa) AlTerminar(s Sesion, transcript string) {
	c.eventos = append(c.eventos, "terminar:"+string(s.Estado)+":"+transcript)
}

func TestConversacionPorHooks(t *testing.T) {
	reg := NuevoRegistro()
	conv := &conversacionFalsa{}
	rc := &Receptor{Registro: reg, Contextos: &contextosFalsos{}, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Conversacion: conv}
	mux := http.NewServeMux()
	rc.Registrar(mux)
	srv := httptest.NewServer(mux)
	defer srv.Close()
	id := NuevoID()
	reg.Registrar(Sesion{ID: id, Agente: "claude", Workspace: "personal"})

	hook(t, srv, id, "UserPromptSubmit", map[string]any{"prompt": "arregla el login"})
	hook(t, srv, id, "PreToolUse", map[string]any{"tool_name": "Edit", "tool_input": map[string]any{"file_path": "/w/a.go", "old_string": "x"}})
	hook(t, srv, id, "PreToolUse", map[string]any{"tool_name": "NotebookEdit", "tool_input": map[string]any{"notebook_path": "/w/n.ipynb"}})
	hook(t, srv, id, "PreToolUse", map[string]any{"tool_name": "Read", "tool_input": map[string]any{"file_path": "/w/leido.go"}})
	hook(t, srv, id, "PreToolUse", map[string]any{"tool_name": "Bash", "tool_input": "no es un objeto"})
	hook(t, srv, id, "PreToolUse", map[string]any{"tool_name": "Write"}) // sin tool_input
	hook(t, srv, id, "Stop", map[string]any{"last_assistant_message": "listo", "transcript_path": "/c/projects/x/" + id + ".jsonl"})
	hook(t, srv, id, "PostCompact", map[string]any{"trigger": "auto", "compact_summary": "resumen"})
	hook(t, srv, id, "SessionEnd", map[string]any{"reason": "other", "transcript_path": "/c/t.jsonl"})

	quiere := []string{
		"prompt:" + id + ":arregla el login",
		"archivo:/w/a.go",
		"archivo:/w/n.ipynb",
		"responder:personal:listo:/c/projects/x/" + id + ".jsonl",
		"terminar:terminada:/c/t.jsonl",
	}
	if strings.Join(conv.eventos, "\n") != strings.Join(quiere, "\n") {
		t.Fatalf("eventos:\n%s\nquiere:\n%s", strings.Join(conv.eventos, "\n"), strings.Join(quiere, "\n"))
	}
	// PostCompact no cambia el estado del agente (venía de Stop → idle, luego SessionEnd).
	if s, _ := reg.Obtener(id); s.Estado != Terminada {
		t.Fatalf("estado: %s", s.Estado)
	}
	// Una sesión que amnesia no lanzó no llega a la conversación.
	n := len(conv.eventos)
	hook(t, srv, "ajena", "UserPromptSubmit", map[string]any{"prompt": "x", "session_id": "ajena"})
	if len(conv.eventos) != n {
		t.Fatal("sesión ajena")
	}
}

func TestPostCompactNoCambiaElEstado(t *testing.T) {
	reg, _, srv, _ := montar(t)
	id := NuevoID()
	reg.Registrar(Sesion{ID: id, Agente: "claude"})
	hook(t, srv, id, "UserPromptSubmit", map[string]any{"prompt": "hola"})
	hook(t, srv, id, "PostCompact", map[string]any{"trigger": "manual"})
	if s, _ := reg.Obtener(id); s.Estado != Trabajando {
		t.Fatalf("estado: %s", s.Estado)
	}
}

// El gancho post-commit del modo visible le pide al daemon que lea ya los
// commits de un worktree. Una ruta vacía o desmedida no llega al daemon, y sin
// receptor del aviso la ruta responde igual (el commit no depende de ello).
func TestPostCommitAvisaDelWorktree(t *testing.T) {
	reg := NuevoRegistro()
	var avisos []string
	rc := &Receptor{Registro: reg, Contextos: &contextosFalsos{}, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		AlCommit: func(wt string) { avisos = append(avisos, wt) }}
	mux := http.NewServeMux()
	rc.Registrar(mux)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	llamar := func(consulta string) string {
		t.Helper()
		res, err := http.Post(srv.URL+"/hooks/post-commit"+consulta, "application/json", nil)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		if res.StatusCode != 200 {
			t.Fatalf("estado %d", res.StatusCode)
		}
		return strings.TrimSpace(string(b))
	}
	if got := llamar("?worktree=%2Fwt%2Fa+b"); got != "{}" || len(avisos) != 1 || avisos[0] != "/wt/a b" {
		t.Fatalf("aviso: %q %v", got, avisos)
	}
	llamar("")
	llamar("?worktree=" + strings.Repeat("x", 5000))
	if len(avisos) != 1 {
		t.Fatalf("lo vacío y lo desmedido no avisan: %v", avisos)
	}
	// No se confunde con un evento de sesión: no cambia ningún estado.
	rc.AlCommit = nil
	if got := llamar("?worktree=%2Fx"); got != "{}" {
		t.Fatalf("sin receptor: %q", got)
	}
}

type avisosFalsos struct {
	altas  []string
	bajas  []string
	vistas []int // SpecVista con que se pidió cada entrega
	texto  string
}

func (a *avisosFalsos) Alta(s Sesion) { a.altas = append(a.altas, s.ID) }
func (a *avisosFalsos) Entregar(s Sesion) string {
	a.vistas = append(a.vistas, s.SpecVista)
	t := a.texto
	a.texto = "" // se entrega una sola vez
	return t
}
func (a *avisosFalsos) Baja(sesion string) { a.bajas = append(a.bajas, sesion) }

// El canal entra al abrir la sesión (alta), con cada mensaje (entrega, después del
// aviso de spec y con la versión que éste dejó vista) y sale al terminar (baja).
func TestAvisosDelCanalEnElCicloDeLaSesion(t *testing.T) {
	reg := NuevoRegistro()
	ctx := &contextosFalsos{vigente: 1}
	avisos := &avisosFalsos{}
	rc := &Receptor{Registro: reg, Contextos: ctx, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Avisos: avisos}
	mux := http.NewServeMux()
	rc.Registrar(mux)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	id := NuevoID()
	reg.Registrar(Sesion{ID: id, Agente: "claude", Workspace: "personal", Tablero: "per", Tarjeta: "PER-001"})
	res, err := http.Get(srv.URL + "/hooks/session-start?sesion=" + id)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if len(avisos.altas) != 1 || avisos.altas[0] != id {
		t.Fatalf("SessionStart da de alta a la sesión: %v", avisos.altas)
	}

	// Sin nada pendiente no se agrega nada.
	if out := hook(t, srv, id, "UserPromptSubmit", map[string]any{"prompt": "hola"}); out.HookSpecificOutput != nil {
		t.Fatalf("%+v", out.HookSpecificOutput)
	}
	// Con spec nueva y avisos: primero la spec, luego los avisos; y los avisos ven la spec ya vista.
	ctx.vigente = 2
	avisos.texto = "Avisos de amnesia: algo"
	out := hook(t, srv, id, "UserPromptSubmit", map[string]any{"prompt": "sigue"})
	if out.HookSpecificOutput == nil || out.HookSpecificOutput.AdditionalContext != "la spec cambió\n\nAvisos de amnesia: algo" {
		t.Fatalf("spec y avisos: %+v", out.HookSpecificOutput)
	}
	if n := len(avisos.vistas); n != 2 || avisos.vistas[1] != 2 {
		t.Fatalf("el canal se entera de la versión de spec que el mensaje ya trajo: %v", avisos.vistas)
	}
	if out := hook(t, srv, id, "UserPromptSubmit", map[string]any{"prompt": "otra vez"}); out.HookSpecificOutput != nil {
		t.Fatalf("una sola vez: %+v", out.HookSpecificOutput)
	}

	hook(t, srv, id, "Stop", map[string]any{"last_assistant_message": "listo"})
	if len(avisos.bajas) != 0 {
		t.Fatalf("Stop no da de baja: %v", avisos.bajas)
	}
	hook(t, srv, id, "SessionEnd", map[string]any{"reason": "other"})
	if len(avisos.bajas) != 1 || avisos.bajas[0] != id {
		t.Fatalf("SessionEnd da de baja: %v", avisos.bajas)
	}
}

type usoFalso struct{ llamadas []string }

func (u *usoFalso) AlUsarHerramienta(s Sesion, herramienta string, entrada json.RawMessage) {
	u.llamadas = append(u.llamadas, s.ID+":"+herramienta+":"+string(entrada))
}

// Cada PreToolUse de una sesión de amnesia llega al registro de uso con el nombre
// de la herramienta y su entrada; las sesiones ajenas y los demás eventos, no.
func TestUsoDeContextoPorPreToolUse(t *testing.T) {
	reg := NuevoRegistro()
	uso := &usoFalso{}
	rc := &Receptor{Registro: reg, Contextos: &contextosFalsos{}, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Uso: uso}
	mux := http.NewServeMux()
	rc.Registrar(mux)
	srv := httptest.NewServer(mux)
	defer srv.Close()
	id := NuevoID()
	reg.Registrar(Sesion{ID: id, Agente: "claude", Workspace: "personal"})

	hook(t, srv, id, "PreToolUse", map[string]any{"tool_name": "mcp__amnesia-env__env_status", "tool_input": map[string]any{}})
	hook(t, srv, id, "PreToolUse", map[string]any{"tool_name": "Read", "tool_input": map[string]any{"file_path": "/w/relevos/a.md"}})
	hook(t, srv, id, "PreToolUse", map[string]any{"tool_input": map[string]any{}}) // sin herramienta
	hook(t, srv, id, "PostToolUse", map[string]any{"tool_name": "Read", "tool_input": map[string]any{"file_path": "/w/b.md"}})
	hook(t, srv, id, "UserPromptSubmit", map[string]any{"prompt": "hola"})
	hook(t, srv, "ajena", "PreToolUse", map[string]any{"tool_name": "Read", "session_id": "ajena"})

	quiere := []string{
		id + ":mcp__amnesia-env__env_status:{}",
		id + `:Read:{"file_path":"/w/relevos/a.md"}`,
	}
	if strings.Join(uso.llamadas, "\n") != strings.Join(quiere, "\n") {
		t.Fatalf("llamadas:\n%s\nquiere:\n%s", strings.Join(uso.llamadas, "\n"), strings.Join(quiere, "\n"))
	}
}

type permisosFalsos struct{ bajas []string }

func (p *permisosFalsos) Baja(sesion string) { p.bajas = append(p.bajas, sesion) }

// El permiso lo decide la persona desde la interfaz: en las sesiones que lanza amnesia el
// hook PermissionRequest es un comando que espera (no un hook http), con un plazo que cubre
// lo máximo que puede esperar; el resto de los hooks siguen siendo http.
func TestSettingsLlevaElHookDePermisosComoComando(t *testing.T) {
	b, err := SettingsSesion("http://127.0.0.1:9810", "abc", "/home/x/bin/amnesia", "")
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		Hooks map[string][]struct {
			Hooks []map[string]any `json:"hooks"`
		} `json:"hooks"`
	}
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatal(err)
	}
	pr := v.Hooks["PermissionRequest"]
	if len(pr) != 1 || len(pr[0].Hooks) != 1 {
		t.Fatalf("un solo hook de permisos: %+v", pr)
	}
	h := pr[0].Hooks[0]
	if h["type"] != "command" || h["command"] != "'/home/x/bin/amnesia' hook permission --url 'http://127.0.0.1:9810' --session abc" {
		t.Fatalf("PermissionRequest debe ser un comando con la sesión: %v", h)
	}
	if h["timeout"] != float64(PlazoHookPermiso) {
		t.Fatalf("plazo del hook: %v", h["timeout"])
	}
	// Claude Code deja correr el hook más de lo que puede esperar la decisión (config.MaxEsperaPermiso: 600).
	if PlazoHookPermiso < 600+30 {
		t.Fatalf("el plazo del hook no cubre la espera máxima: %d", PlazoHookPermiso)
	}
}

func TestSalidaPermisoSoloDecideAllowODeny(t *testing.T) {
	cod := func(s SalidaHook) string { b, _ := json.Marshal(s); return string(b) }
	if got := cod(SalidaPermiso("allow", "ignorado")); got != `{"hookSpecificOutput":{"hookEventName":"PermissionRequest","decision":{"behavior":"allow"}}}` {
		t.Fatalf("allow: %s", got)
	}
	if got := cod(SalidaPermiso("deny", "no se puede")); got != `{"hookSpecificOutput":{"hookEventName":"PermissionRequest","decision":{"behavior":"deny","message":"no se puede"}}}` {
		t.Fatalf("deny: %s", got)
	}
	for _, otra := range []string{"", "ask", "ALLOW", "aprobar", "true"} {
		if got := cod(SalidaPermiso(otra, "x")); got != `{}` {
			t.Fatalf("%q no decide nada: %s", otra, got)
		}
	}
}

// Al terminar la sesión (SessionEnd) el receptor le dice a los permisos que olvide
// las reglas «siempre» de esa sesión, y solo entonces.
func TestSessionEndOlvidaLasReglasDeLaSesion(t *testing.T) {
	reg := NuevoRegistro()
	pf := &permisosFalsos{}
	rc := &Receptor{Registro: reg, Contextos: &contextosFalsos{}, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Permisos: pf}
	mux := http.NewServeMux()
	rc.Registrar(mux)
	srv := httptest.NewServer(mux)
	defer srv.Close()
	reg.Registrar(Sesion{ID: "s1", Agente: "claude"})
	hook(t, srv, "s1", "Stop", map[string]any{})
	hook(t, srv, "s1", "PreToolUse", map[string]any{"tool_name": "Write"})
	if len(pf.bajas) != 0 {
		t.Fatalf("solo SessionEnd da de baja: %v", pf.bajas)
	}
	hook(t, srv, "s1", "SessionEnd", map[string]any{})
	hook(t, srv, "ajena", "SessionEnd", map[string]any{}) // una sesión que amnesia no lanzó
	if len(pf.bajas) != 1 || pf.bajas[0] != "s1" {
		t.Fatalf("bajas: %v", pf.bajas)
	}
}
