package puente

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/agente"
)

func TestInstalarEscribeLosPluginsDeClaudeYOpenCode(t *testing.T) {
	p := Puente{Dir: t.TempDir(), Binario: "/opt/am nesia/bin/amnesia"}
	if err := p.Instalar(); err != nil {
		t.Fatal(err)
	}
	var manifiesto map[string]string
	leerJSON(t, filepath.Join(p.DirClaude(), ".claude-plugin", "plugin.json"), &manifiesto)
	if manifiesto["name"] != "amnesia" {
		t.Fatalf("plugin.json: %v", manifiesto)
	}
	var mcp struct {
		McpServers map[string]struct {
			Type    string            `json:"type"`
			URL     string            `json:"url"`
			Headers map[string]string `json:"headers"`
		} `json:"mcpServers"`
	}
	leerJSON(t, filepath.Join(p.DirClaude(), ".mcp.json"), &mcp)
	s := mcp.McpServers["amnesia"]
	if s.Type != "http" || s.URL != "${AMNESIA_URL}/mcp-admin" || s.Headers["X-Amnesia-Sesion"] != "${AMNESIA_TERMINAL}" {
		t.Fatalf(".mcp.json: %+v", mcp)
	}
	var hooks struct {
		Hooks map[string][]struct {
			Hooks []struct {
				Type    string `json:"type"`
				Command string `json:"command"`
			} `json:"hooks"`
		} `json:"hooks"`
	}
	leerJSON(t, filepath.Join(p.DirClaude(), "hooks", "hooks.json"), &hooks)
	ss := hooks.Hooks["SessionStart"]
	if len(ss) != 1 || len(ss[0].Hooks) != 1 || ss[0].Hooks[0].Type != "command" || ss[0].Hooks[0].Command != `'/opt/am nesia/bin/amnesia' hook terminal` {
		t.Fatalf("hooks.json: %+v", hooks)
	}
	// Con cada mensaje, los avisos del canal.
	ups := hooks.Hooks["UserPromptSubmit"]
	if len(ups) != 1 || len(ups[0].Hooks) != 1 || ups[0].Hooks[0].Type != "command" || ups[0].Hooks[0].Command != `'/opt/am nesia/bin/amnesia' hook notices` {
		t.Fatalf("hooks.json, UserPromptSubmit: %+v", hooks)
	}
	// Los permisos de Claude los decide la persona desde la interfaz; el plazo del hook
	// cubre lo máximo que espera.
	pr := hooks.Hooks["PermissionRequest"]
	if len(pr) != 1 || len(pr[0].Hooks) != 1 || pr[0].Hooks[0].Type != "command" || pr[0].Hooks[0].Command != `'/opt/am nesia/bin/amnesia' hook permission` {
		t.Fatalf("hooks.json, PermissionRequest: %+v", hooks)
	}
	var crudo struct {
		Hooks map[string][]struct {
			Hooks []struct {
				Timeout int `json:"timeout"`
			} `json:"hooks"`
		} `json:"hooks"`
	}
	leerJSON(t, filepath.Join(p.DirClaude(), "hooks", "hooks.json"), &crudo)
	if got := crudo.Hooks["PermissionRequest"][0].Hooks[0].Timeout; got != agente.PlazoHookPermiso {
		t.Fatalf("plazo del hook de permisos: %d, quiero %d", got, agente.PlazoHookPermiso)
	}
	js, err := os.ReadFile(p.PluginOpenCode())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(js), "export const Amnesia = async") || !strings.Contains(string(js), "/hooks/terminal/contexto") ||
		!strings.Contains(string(js), "/hooks/terminal/avisos") {
		t.Fatalf("plugin de OpenCode:\n%s", js)
	}
}

// Volver a instalar lo mismo no reescribe: un agente abierto no ve un archivo a
// medio escribir ni se recarga (OpenCode recarga un plugin cuando cambia).
func TestInstalarNoReescribeLoQueNoCambio(t *testing.T) {
	p := Puente{Dir: t.TempDir(), Binario: "/bin/amnesia"}
	if err := p.Instalar(); err != nil {
		t.Fatal(err)
	}
	viejo := time.Now().Add(-time.Hour)
	if err := os.Chtimes(p.PluginOpenCode(), viejo, viejo); err != nil {
		t.Fatal(err)
	}
	if err := p.Instalar(); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(p.PluginOpenCode())
	if err != nil {
		t.Fatal(err)
	}
	if !st.ModTime().Equal(viejo) {
		t.Fatalf("se reescribió el plugin sin cambios: %v", st.ModTime())
	}
}

func TestInstalarSinCarpetaOBinarioFalla(t *testing.T) {
	if err := (Puente{Binario: "/bin/amnesia"}).Instalar(); err == nil {
		t.Fatal("sin carpeta debería fallar")
	}
	if err := (Puente{Dir: t.TempDir()}).Instalar(); err == nil {
		t.Fatal("sin binario debería fallar")
	}
}

func TestEntornoDeUnaTerminal(t *testing.T) {
	p := Puente{Dir: "/home/x/.amnesia/agentes", Binario: "/bin/amnesia"}
	env := p.Entorno("http://127.0.0.1:9811")
	if env[EnvPluginsClaude] != "/home/x/.amnesia/agentes/claude" {
		t.Fatalf("%s = %q", EnvPluginsClaude, env[EnvPluginsClaude])
	}
	var cfg struct {
		Plugin []string `json:"plugin"`
		MCP    map[string]struct {
			Type    string            `json:"type"`
			URL     string            `json:"url"`
			Headers map[string]string `json:"headers"`
			OAuth   bool              `json:"oauth"`
		} `json:"mcp"`
	}
	if err := json.Unmarshal([]byte(env[EnvOpenCode]), &cfg); err != nil {
		t.Fatalf("%s no es JSON: %v\n%s", EnvOpenCode, err, env[EnvOpenCode])
	}
	m := cfg.MCP["amnesia"]
	if len(cfg.Plugin) != 1 || cfg.Plugin[0] != "file:///home/x/.amnesia/agentes/opencode/amnesia.js" ||
		m.Type != "remote" || m.URL != "http://127.0.0.1:9811/mcp-admin" || m.Headers["X-Amnesia-Sesion"] != "{env:AMNESIA_TERMINAL}" || m.OAuth {
		t.Fatalf("%s: %+v", EnvOpenCode, cfg)
	}
}

func leerJSON(t *testing.T, ruta string, v any) {
	t.Helper()
	b, err := os.ReadFile(ruta)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, v); err != nil {
		t.Fatalf("%s: %v\n%s", ruta, err, b)
	}
}

// El plugin de OpenCode ejecutado de verdad (con node, si está): pega el contexto
// de la terminal y los avisos pendientes al último mensaje de sistema, sin sumar
// mensajes de sistema; y fuera de una terminal de amnesia, o en una sesión que
// lanzó amnesia, no pide nada.
func TestPluginDeOpenCodeAgregaLosAvisosAlUltimoMensajeDeSistema(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("sin node no se puede ejecutar el plugin de OpenCode")
	}
	p := Puente{Dir: t.TempDir(), Binario: "/bin/amnesia"}
	if err := p.Instalar(); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var pedidos []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var cuerpo struct{ Terminal, Cwd, Agente string }
		_ = json.NewDecoder(r.Body).Decode(&cuerpo)
		mu.Lock()
		pedidos = append(pedidos, r.URL.Path+"|"+cuerpo.Terminal+"|"+cuerpo.Agente)
		mu.Unlock()
		texto := "CONTEXTO"
		if r.URL.Path == "/hooks/terminal/avisos" {
			texto = "AVISOS"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"hookSpecificOutput": map[string]string{"additionalContext": texto}})
	}))
	defer srv.Close()

	copia := filepath.Join(t.TempDir(), "amnesia.mjs") // node exige .mjs para importar un módulo ES suelto
	js, _ := os.ReadFile(p.PluginOpenCode())
	if err := os.WriteFile(copia, js, 0o600); err != nil {
		t.Fatal(err)
	}
	script := `const { Amnesia } = await import(process.argv[1])
const h = await Amnesia({ directory: "/work/dir" })
const f = h["experimental.chat.system.transform"]
const a = { system: ["base", "ultimo"] }
await f({ sessionID: "s1" }, a)
const b = { system: ["base", "ultimo"] }
await f({ sessionID: "s1" }, b)
const c = { system: [] }
await f({ sessionID: "s2" }, c)
console.log(JSON.stringify([a.system, b.system, c.system]))`
	correr := func(env ...string) string {
		cmd := exec.Command(node, "--input-type=module", "-e", script, "file://"+copia)
		cmd.Env = append([]string{"PATH=" + os.Getenv("PATH")}, env...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("node: %v\n%s", err, out)
		}
		return strings.TrimSpace(string(out))
	}

	got := correr("AMNESIA_URL="+srv.URL, "AMNESIA_TERMINAL=t1")
	// El contexto se pide una vez por sesión; los avisos, cada vez.
	want := `[["base","ultimo\n\nCONTEXTO\n\nAVISOS"],["base","ultimo\n\nCONTEXTO\n\nAVISOS"],["CONTEXTO\n\nAVISOS"]]`
	if got != want {
		t.Fatalf("salida del plugin:\n got %s\nwant %s", got, want)
	}
	mu.Lock()
	n := len(pedidos)
	primero := pedidos[0]
	mu.Unlock()
	if n != 5 || !strings.Contains(primero, "/hooks/terminal/") || !strings.HasSuffix(primero, "|t1|opencode") {
		t.Fatalf("pedidos al daemon (contexto por sesión y avisos por llamada): %v", pedidos)
	}

	// Sin la terminal de amnesia no pide avisos (no sabría de quién); en una sesión
	// que lanzó amnesia, que trae los suyos por su propio hook, no pide nada.
	mu.Lock()
	pedidos = nil
	mu.Unlock()
	correr("AMNESIA_URL=" + srv.URL)
	mu.Lock()
	for _, p := range pedidos {
		if strings.Contains(p, "/avisos") {
			t.Fatalf("sin AMNESIA_TERMINAL no debía pedir avisos: %v", pedidos)
		}
	}
	pedidos = nil
	mu.Unlock()
	correr("AMNESIA_URL="+srv.URL, "AMNESIA_TERMINAL=t1", "AMNESIA_MANAGED=1")
	mu.Lock()
	defer mu.Unlock()
	if len(pedidos) != 0 {
		t.Fatalf("en una sesión de amnesia no debía pedir nada: %v", pedidos)
	}
}

// OpenCode dispara el hook de sistema también en llamadas auxiliares (título,
// compactación, generación de agentes) que el agente no ve. El plugin pide los
// avisos sin consumirlos y solo los confirma cuando chat.params dice que la
// llamada fue de un agente de verdad; y sin sesión (generación de agentes) no pide
// nada.
func TestPluginDeOpenCodeConfirmaLosAvisosSoloTrasLaLlamadaDeUnAgente(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("sin node no se puede ejecutar el plugin de OpenCode")
	}
	p := Puente{Dir: t.TempDir(), Binario: "/bin/amnesia"}
	if err := p.Instalar(); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var pedidos []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		pedidos = append(pedidos, r.URL.Path+"|"+string(b))
		mu.Unlock()
		switch r.URL.Path {
		case "/hooks/terminal/avisos":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"hookSpecificOutput": map[string]string{"additionalContext": "AVISO"},
				"amnesia":            map[string]any{"ids": []string{"a1"}, "resumidos": []string{"r1"}},
			})
		default:
			_, _ = io.WriteString(w, "{}")
		}
	}))
	defer srv.Close()

	copia := filepath.Join(t.TempDir(), "amnesia.mjs")
	js, _ := os.ReadFile(p.PluginOpenCode())
	if err := os.WriteFile(copia, js, 0o600); err != nil {
		t.Fatal(err)
	}
	correr := func(script string, env ...string) string {
		t.Helper()
		cmd := exec.Command(node, "--input-type=module", "-e", `const { Amnesia } = await import(process.argv[1])
const h = await Amnesia({ directory: "/work/dir" })
const sistema = h["experimental.chat.system.transform"]
const params = h["chat.params"]
`+script, "file://"+copia)
		cmd.Env = append([]string{"PATH=" + os.Getenv("PATH"), "AMNESIA_URL=" + srv.URL, "AMNESIA_TERMINAL=t1"}, env...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("node: %v\n%s", err, out)
		}
		return strings.TrimSpace(string(out))
	}
	confirmaciones := func() []string {
		mu.Lock()
		defer mu.Unlock()
		var out []string
		for _, p := range pedidos {
			if strings.HasPrefix(p, "/api/sesiones/t1/avisos/entregados|") {
				out = append(out, strings.TrimPrefix(p, "/api/sesiones/t1/avisos/entregados|"))
			}
		}
		return out
	}

	// Se piden sin consumirlos («ver») y la llamada auxiliar (title) no los confirma;
	// la del agente sí, una sola vez y con los ids que el daemon dio.
	got := correr(`const o1 = { system: ["base"] }
await sistema({ sessionID: "s1" }, o1)
await params({ sessionID: "s1", agent: "title" })
const o2 = { system: ["base"] }
await sistema({ sessionID: "s1" }, o2)
await params({ sessionID: "s1", agent: "build" })
await params({ sessionID: "s1", agent: "build" })
console.log(JSON.stringify([o1.system, o2.system]))`)
	if got != `[["base\n\nAVISO"],["base\n\nAVISO"]]` {
		t.Fatalf("salida: %s", got)
	}
	if c := confirmaciones(); len(c) != 1 || c[0] != `{"ids":["a1"],"resumidos":["r1"]}` {
		t.Fatalf("una confirmación, solo tras la llamada del agente: %v", c)
	}
	mu.Lock()
	for _, p := range pedidos {
		if strings.HasPrefix(p, "/hooks/terminal/avisos|") && !strings.Contains(p, `"ver":true`) {
			t.Fatalf("los avisos se piden sin consumirlos: %s", p)
		}
	}
	pedidos = nil
	mu.Unlock()

	// Las llamadas internas (summary, compaction) tampoco confirman, y sin sesión no
	// se pide nada ni se toca el mensaje de sistema.
	got = correr(`const o = { system: ["base"] }
await sistema({ sessionID: "s1" }, o)
await params({ sessionID: "s1", agent: "summary" })
await params({ sessionID: "s1", agent: "compaction" })
const sin = { system: ["gen"] }
await sistema({ model: {} }, sin)
console.log(JSON.stringify([o.system, sin.system]))`)
	if got != `[["base\n\nAVISO"],["gen"]]` {
		t.Fatalf("salida: %s", got)
	}
	if c := confirmaciones(); len(c) != 0 {
		t.Fatalf("las llamadas internas no confirman: %v", c)
	}
	mu.Lock()
	n := 0
	for _, p := range pedidos {
		if strings.HasPrefix(p, "/hooks/terminal/avisos|") {
			n++
		}
	}
	mu.Unlock()
	if n != 1 {
		t.Fatalf("sin sesión no se piden avisos: %d pedidos", n)
	}
}

func TestConInstruccionesSumaLaHojaSinPisarLoDelPuente(t *testing.T) {
	base := `{"plugin":["file:///x/amnesia.js"],"mcp":{"amnesia":{"type":"remote"}},"instructions":["a.md"]}`
	cfg, err := ConInstrucciones(base, "/home/u/relevos/h.hoja.md")
	if err != nil {
		t.Fatal(err)
	}
	var m struct {
		Plugin       []string       `json:"plugin"`
		MCP          map[string]any `json:"mcp"`
		Instructions []string       `json:"instructions"`
	}
	if err := json.Unmarshal([]byte(cfg), &m); err != nil {
		t.Fatal(err)
	}
	if len(m.Plugin) != 1 || m.MCP["amnesia"] == nil || len(m.Instructions) != 2 || m.Instructions[0] != "a.md" || m.Instructions[1] != "/home/u/relevos/h.hoja.md" {
		t.Errorf("config: %s", cfg)
	}
	// Sin configuración previa, una nueva solo con las instrucciones.
	cfg, err = ConInstrucciones("", "h.md")
	if err != nil || cfg != `{"instructions":["h.md"]}` {
		t.Errorf("sin base: %q %v", cfg, err)
	}
	if _, err := ConInstrucciones("no es json", "h.md"); err == nil {
		t.Error("una configuración que no es JSON es un error")
	}
}

// permisosOpenCode corre el plugin de OpenCode con un cliente y un daemon falsos y
// le manda los eventos del script. El daemon responde `respuesta` a /hooks/permiso
// (nil = se queda esperando hasta que se cancele la petición). Devuelve lo que el
// plugin imprimió, los pedidos que le hizo al daemon y si alguno se canceló.
type pedidoPermiso struct {
	Terminal     string `json:"terminal"`
	SesionAgente string `json:"sesion_agente"`
	Cwd          string `json:"cwd"`
	Agente       string `json:"agente"`
	Herramienta  string `json:"herramienta"`
	Detalle      string `json:"detalle"`
}

func permisosOpenCode(t *testing.T, respuesta map[string]any, script string, env ...string) (salida string, pedidos []pedidoPermiso, cancelado bool) {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("sin node no se puede ejecutar el plugin de OpenCode")
	}
	p := Puente{Dir: t.TempDir(), Binario: "/bin/amnesia"}
	if err := p.Instalar(); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	vio := make(chan struct{}, 8)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/hooks/permiso" {
			_, _ = io.WriteString(w, "{}")
			return
		}
		var c pedidoPermiso
		_ = json.NewDecoder(r.Body).Decode(&c)
		mu.Lock()
		pedidos = append(pedidos, c)
		mu.Unlock()
		vio <- struct{}{}
		if respuesta == nil {
			select {
			case <-r.Context().Done():
				mu.Lock()
				cancelado = true
				mu.Unlock()
			case <-time.After(10 * time.Second):
			}
			return
		}
		_ = json.NewEncoder(w).Encode(respuesta)
	}))
	defer srv.Close()
	copia := filepath.Join(t.TempDir(), "amnesia.mjs")
	js, _ := os.ReadFile(p.PluginOpenCode())
	if err := os.WriteFile(copia, js, 0o600); err != nil {
		t.Fatal(err)
	}
	prefijo := `const { Amnesia } = await import(process.argv[1])
const respuestas = []
const pausa = (ms) => new Promise((ok) => setTimeout(ok, ms))
const cliente = { permission: { reply: async (a) => { respuestas.push(a) } } }
const h = await Amnesia({ directory: "/work/acme", client: cliente })
const asked = (id, extra = {}) => ({ event: { type: "permission.asked", properties: { id, sessionID: "ses_1", permission: "bash", patterns: ["rm -rf build"], metadata: {}, ...extra } } })
`
	cmd := exec.Command(node, "--input-type=module", "-e", prefijo+script, "file://"+copia)
	cmd.Env = append([]string{"PATH=" + os.Getenv("PATH"), "AMNESIA_URL=" + srv.URL, "AMNESIA_TERMINAL=t1"}, env...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
	mu.Lock()
	defer mu.Unlock()
	return strings.TrimSpace(string(out)), append([]pedidoPermiso(nil), pedidos...), cancelado
}

// El plugin de OpenCode le pasa «permission.asked» al daemon y responde por el
// cliente de OpenCode con lo que decidió la persona: once (allow) o reject (deny).
func TestPluginDeOpenCodeResponderPermisosConLaDecisionDeLaInterfaz(t *testing.T) {
	script := `await h.event(asked("per_1", { metadata: { command: "make deploy" } }))
await pausa(300)
console.log(JSON.stringify(respuestas))`
	out, pedidos, _ := permisosOpenCode(t, map[string]any{"decision": "allow"}, script)
	if out != `[{"requestID":"per_1","reply":"once","directory":"/work/acme"}]` {
		t.Fatalf("allow se responde una vez: %s", out)
	}
	if len(pedidos) != 1 {
		t.Fatalf("un pedido al daemon: %+v", pedidos)
	}
	got := pedidos[0]
	if got.Terminal != "t1" || got.SesionAgente != "ses_1" || got.Cwd != "/work/acme" || got.Agente != "opencode" || got.Herramienta != "bash" || got.Detalle != "make deploy" {
		t.Fatalf("pedido al daemon: %+v", got)
	}

	out, _, _ = permisosOpenCode(t, map[string]any{"decision": "deny", "mensaje": "no"}, script)
	if out != `[{"requestID":"per_1","reply":"reject","directory":"/work/acme"}]` {
		t.Fatalf("deny se responde reject: %s", out)
	}
}

// Sin decisión (la interfaz no está abierta, venció la espera) el plugin no
// responde nada: OpenCode sigue con su propia pregunta. Lo mismo si el daemon
// contesta algo raro, y dentro de una sesión que lanzó amnesia (no pregunta).
func TestPluginDeOpenCodeSinDecisionNoResponde(t *testing.T) {
	script := `await h.event(asked("per_1"))
await pausa(300)
console.log(JSON.stringify(respuestas))`
	for _, r := range []map[string]any{{"decision": ""}, {}, {"decision": "quizá"}, {"decision": "ALLOW"}} {
		if out, _, _ := permisosOpenCode(t, r, script); out != "[]" {
			t.Fatalf("respuesta %v: el plugin no debía responder: %s", r, out)
		}
	}
	out, pedidos, _ := permisosOpenCode(t, map[string]any{"decision": "allow"}, script, "AMNESIA_MANAGED=1")
	if out != "[]" || len(pedidos) != 0 {
		t.Fatalf("en una sesión de amnesia no pregunta: %s %+v", out, pedidos)
	}
}

// Si la persona contesta antes en OpenCode («permission.replied»), el pedido al
// daemon se cancela y el plugin no responde después. Un cliente sin
// permission.reply usa la API anterior.
func TestPluginDeOpenCodeCancelaSiLaPersonaContestoEnOpenCode(t *testing.T) {
	script := `await h.event(asked("per_1"))
await pausa(300)
await h.event({ event: { type: "permission.replied", properties: { requestID: "per_1", sessionID: "ses_1", reply: "once" } } })
await pausa(300)
console.log(JSON.stringify(respuestas))`
	out, pedidos, cancelado := permisosOpenCode(t, nil, script)
	if out != "[]" || len(pedidos) != 1 || !cancelado {
		t.Fatalf("debía cancelar el pedido: salida %s, pedidos %d, cancelado %v", out, len(pedidos), cancelado)
	}

	antiguo := `const viejo = []
const h2 = await Amnesia({ directory: "/work/acme", client: { postSessionIdPermissionsPermissionId: async (a) => { viejo.push(a) } } })
await h2.event(asked("per_2"))
await pausa(300)
console.log(JSON.stringify(viejo))`
	out, _, _ = permisosOpenCode(t, map[string]any{"decision": "allow"}, antiguo)
	if out != `[{"path":{"id":"ses_1","permissionID":"per_2"},"body":{"response":"once"}}]` {
		t.Fatalf("API anterior: %s", out)
	}
}

// El plugin manda el detalle entero: el daemon compara los destructivos sobre todo
// el texto (y recorta él lo que muestra). Cortarlo aquí dejaría un `rm -rf` tras
// el relleno fuera de la comprobación.
func TestPluginDeOpenCodeMandaElDetalleEntero(t *testing.T) {
	script := `const largo = "echo " + "x".repeat(70000) + " && rm -rf /tmp/datos"
await h.event(asked("per_1", { metadata: { command: largo } }))
await pausa(300)
console.log("ok")`
	_, pedidos, _ := permisosOpenCode(t, map[string]any{"decision": ""}, script)
	if len(pedidos) != 1 || !strings.HasSuffix(pedidos[0].Detalle, "&& rm -rf /tmp/datos") || len(pedidos[0].Detalle) < 70000 {
		t.Fatalf("el detalle debía llegar entero: %d pedidos, %d bytes", len(pedidos), func() int {
			if len(pedidos) == 0 {
				return 0
			}
			return len(pedidos[0].Detalle)
		}())
	}
}

// Antes de que una herramienta de escritura corra, el plugin de OpenCode avisa al
// daemon del archivo que va a tocar (un edit, un write o cada archivo de un
// parche); las demás herramientas no avisan, y sin terminal de amnesia calla.
func TestPluginDeOpenCodeAvisaDeLosArchivosQueVaATocar(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("sin node no se puede ejecutar el plugin de OpenCode")
	}
	p := Puente{Dir: t.TempDir(), Binario: "/bin/amnesia"}
	if err := p.Instalar(); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var rutas []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/hooks/terminal/archivo" {
			var c struct {
				Terminal string `json:"terminal"`
				Cwd      string `json:"cwd"`
				Agente   string `json:"agente"`
				Ruta     string `json:"ruta"`
			}
			_ = json.NewDecoder(r.Body).Decode(&c)
			mu.Lock()
			rutas = append(rutas, c.Terminal+"|"+c.Cwd+"|"+c.Agente+"|"+c.Ruta)
			mu.Unlock()
		}
		_, _ = io.WriteString(w, `{"anotado":true}`)
	}))
	defer srv.Close()
	copia := filepath.Join(t.TempDir(), "amnesia.mjs")
	js, _ := os.ReadFile(p.PluginOpenCode())
	if err := os.WriteFile(copia, js, 0o600); err != nil {
		t.Fatal(err)
	}
	script := `const { Amnesia } = await import(process.argv[1])
const h = await Amnesia({ directory: "/work/acme", client: {} })
const pausa = (ms) => new Promise((ok) => setTimeout(ok, ms))
const antes = h["tool.execute.before"]
await antes({ tool: "edit", sessionID: "s", callID: "1" }, { args: { filePath: "/work/acme/web/a.go", oldString: "x", newString: "y" } })
await antes({ tool: "write", sessionID: "s", callID: "2" }, { args: { filePath: "/work/acme/b.go", content: "x" } })
await antes({ tool: "bash", sessionID: "s", callID: "3" }, { args: { command: "rm -rf build" } })
await antes({ tool: "read", sessionID: "s", callID: "4" }, { args: { filePath: "/work/acme/leer.go" } })
await antes({ tool: "apply_patch", sessionID: "s", callID: "5" }, { args: { patchText: "*** Begin Patch\n*** Update File: c/uno.go\n@@\n-a\n+b\n*** Add File: c/dos.go\n+x\n*** End Patch" } })
await antes({ tool: "edit", sessionID: "s", callID: "6" }, { args: {} })
await pausa(300)`
	cmd := exec.Command(node, "--input-type=module", "-e", script, "file://"+copia)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "AMNESIA_URL=" + srv.URL, "AMNESIA_TERMINAL=t1"}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
	mu.Lock()
	got := append([]string(nil), rutas...)
	mu.Unlock()
	sort.Strings(got)
	want := []string{
		"t1|/work/acme|opencode|/work/acme/b.go",
		"t1|/work/acme|opencode|/work/acme/web/a.go",
		"t1|/work/acme|opencode|c/dos.go",
		"t1|/work/acme|opencode|c/uno.go",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("avisos de archivos:\n%s\nquiero:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}

	// Fuera de una terminal de amnesia (sin AMNESIA_TERMINAL) no avisa de nada.
	mu.Lock()
	rutas = nil
	mu.Unlock()
	cmd = exec.Command(node, "--input-type=module", "-e", script, "file://"+copia)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "AMNESIA_URL=" + srv.URL}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(rutas) != 0 {
		t.Fatalf("sin terminal de amnesia no avisa: %v", rutas)
	}
}
