package distribucion

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func leerJSON(t *testing.T, ruta string) map[string]any {
	t.Helper()
	b, err := os.ReadFile(ruta)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("%s: %v", ruta, err)
	}
	return m
}

func TestAsegurarEscribeAgentesYServidores(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "claude-ws")
	res, err := Asegurar(dir, "http://127.0.0.1:9810/")
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Escritos) != 2 || !res.MCP || len(res.Omitidos) != 0 {
		t.Fatalf("resultado: %+v", res)
	}

	probador, err := os.ReadFile(filepath.Join(dir, "agents", "probador.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, quiere := range []string{"name: probador", "model: sonnet", "effort: medium", marca} {
		if !strings.Contains(string(probador), quiere) {
			t.Errorf("probador.md sin %q", quiere)
		}
	}
	mecanico, _ := os.ReadFile(filepath.Join(dir, "agents", "mecanico.md"))
	for _, quiere := range []string{"name: mecanico", "model: haiku", marca} {
		if !strings.Contains(string(mecanico), quiere) {
			t.Errorf("mecanico.md sin %q", quiere)
		}
	}

	cfg := leerJSON(t, filepath.Join(dir, ".claude.json"))
	mcp := cfg["mcpServers"].(map[string]any)
	env := mcp[ServidorEntorno].(map[string]any)
	if env["type"] != "http" || env["url"] != "http://127.0.0.1:9810/mcp-env" {
		t.Fatalf("amnesia-env: %v", env)
	}
	if h := env["headers"].(map[string]any); h["X-Amnesia-Sesion"] != "${AMNESIA_SESSION:-}" {
		t.Fatalf("cabecera de sesión: %v", h)
	}
	if mcp[ServidorTarjeta].(map[string]any)["url"] != "http://127.0.0.1:9810/mcp" {
		t.Fatalf("amnesia: %v", mcp[ServidorTarjeta])
	}
	if st, _ := os.Stat(filepath.Join(dir, ".claude.json")); st.Mode().Perm() != 0o600 {
		t.Fatalf("permisos de .claude.json: %v", st.Mode().Perm())
	}
}

func TestAsegurarEsIdempotenteYActualizaLaURL(t *testing.T) {
	dir := t.TempDir()
	if _, err := Asegurar(dir, "http://127.0.0.1:9810"); err != nil {
		t.Fatal(err)
	}
	antes, _ := os.Stat(filepath.Join(dir, ".claude.json"))
	res, err := Asegurar(dir, "http://127.0.0.1:9810")
	if err != nil || len(res.Escritos) != 0 || res.MCP {
		t.Fatalf("segunda vez no debe escribir: %+v %v", res, err)
	}
	despues, _ := os.Stat(filepath.Join(dir, ".claude.json"))
	if !despues.ModTime().Equal(antes.ModTime()) {
		t.Fatal("la segunda llamada reescribió .claude.json")
	}

	// Si el daemon cambia de puerto, los servidores se actualizan.
	res, err = Asegurar(dir, "http://127.0.0.1:9999")
	if err != nil || !res.MCP {
		t.Fatalf("cambio de puerto: %+v %v", res, err)
	}
	url := leerJSON(t, filepath.Join(dir, ".claude.json"))["mcpServers"].(map[string]any)[ServidorEntorno].(map[string]any)["url"]
	if url != "http://127.0.0.1:9999/mcp-env" {
		t.Fatalf("url: %v", url)
	}
}

func TestAsegurarConservaLoQueClaudeGuardaEnClaudeJSON(t *testing.T) {
	dir := t.TempDir()
	previo := `{"numStartups": 12, "oauthAccount": {"emailAddress": "x@y.z"}, "projects": {"/a": {"allowedTools": []}}, "grande": 12345678901234567890,
  "mcpServers": {"otro": {"type": "stdio", "command": "otro-mcp"}, "amnesia-env": {"type": "http", "url": "http://viejo/mcp-env"}}}`
	if err := os.WriteFile(filepath.Join(dir, ".claude.json"), []byte(previo), 0o640); err != nil {
		t.Fatal(err)
	}
	if _, err := Asegurar(dir, "http://127.0.0.1:9810"); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(dir, ".claude.json"))
	if !strings.Contains(string(b), "12345678901234567890") {
		t.Fatalf("un número grande perdió precisión: %s", b)
	}
	cfg := leerJSON(t, filepath.Join(dir, ".claude.json"))
	if cfg["numStartups"].(float64) != 12 || cfg["oauthAccount"].(map[string]any)["emailAddress"] != "x@y.z" {
		t.Fatalf("se perdió estado de Claude: %v", cfg)
	}
	mcp := cfg["mcpServers"].(map[string]any)
	if mcp["otro"].(map[string]any)["command"] != "otro-mcp" {
		t.Fatalf("se pisó un servidor ajeno: %v", mcp)
	}
	if mcp[ServidorEntorno].(map[string]any)["url"] != "http://127.0.0.1:9810/mcp-env" {
		t.Fatalf("amnesia-env no se actualizó: %v", mcp)
	}
	if st, _ := os.Stat(filepath.Join(dir, ".claude.json")); st.Mode().Perm() != 0o640 {
		t.Fatalf("no conservó el modo del archivo: %v", st.Mode().Perm())
	}
}

func TestAsegurarNoTocaUnClaudeJSONQueNoEsUnObjeto(t *testing.T) {
	dir := t.TempDir()
	ruta := filepath.Join(dir, ".claude.json")
	for _, contenido := range []string{`{no es json`, `[1,2]`, `{"mcpServers": [1]}`} {
		if err := os.WriteFile(ruta, []byte(contenido), 0o600); err != nil {
			t.Fatal(err)
		}
		res, err := Asegurar(dir, "http://127.0.0.1:9810")
		if err == nil || res.MCP {
			t.Fatalf("%q: debía fallar sin escribir: %+v %v", contenido, res, err)
		}
		if b, _ := os.ReadFile(ruta); string(b) != contenido {
			t.Fatalf("%q: se modificó el archivo: %s", contenido, b)
		}
		// El error de una parte no impide la otra.
		if _, e := os.Stat(filepath.Join(dir, "agents", "probador.md")); e != nil {
			t.Fatalf("los agentes debían escribirse igual: %v", e)
		}
	}
}

func TestAsegurarNoPisaUnAgenteAjenoPeroSiUnoPropio(t *testing.T) {
	dir := t.TempDir()
	agentes := filepath.Join(dir, "agents")
	if err := os.MkdirAll(agentes, 0o755); err != nil {
		t.Fatal(err)
	}
	ajeno := "---\nname: probador\n---\nel mío\n"
	if err := os.WriteFile(filepath.Join(agentes, "probador.md"), []byte(ajeno), 0o644); err != nil {
		t.Fatal(err)
	}
	// Uno escrito por una versión anterior de amnesia se actualiza.
	viejo := "---\nname: mecanico\nmodel: haiku\n---\n<!-- " + marca + " -->\nversión vieja\n"
	if err := os.WriteFile(filepath.Join(agentes, "mecanico.md"), []byte(viejo), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := Asegurar(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(agentes, "probador.md")); string(b) != ajeno {
		t.Fatalf("se pisó un agente ajeno: %s", b)
	}
	if len(res.Omitidos) != 1 || !strings.Contains(res.Omitidos[0], "probador.md") {
		t.Fatalf("debía decir que omitió el ajeno: %+v", res.Omitidos)
	}
	if b, _ := os.ReadFile(filepath.Join(agentes, "mecanico.md")); strings.Contains(string(b), "versión vieja") {
		t.Fatalf("no se actualizó el propio: %s", b)
	}
	if len(res.Escritos) != 1 || res.Escritos[0] != "mecanico" || res.MCP {
		t.Fatalf("resultado: %+v", res)
	}
	if _, e := os.Stat(filepath.Join(dir, ".claude.json")); e == nil {
		t.Fatal("sin URL del daemon no se escribe .claude.json")
	}
}

func TestAsegurarSinDirectorioPropioNoEscribeNada(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	res, err := Asegurar("", "http://127.0.0.1:9810")
	if err != nil || len(res.Escritos) != 0 || res.MCP || len(res.Omitidos) != 1 {
		t.Fatalf("%+v %v", res, err)
	}
	if ents, _ := os.ReadDir(home); len(ents) != 0 {
		t.Fatalf("se escribió en el HOME del usuario: %v", ents)
	}
	if _, err := Asegurar("relativo/claude", "http://127.0.0.1:9810"); err == nil {
		t.Fatal("una ruta relativa debe rechazarse")
	}
}

// Claude Code reescribe .claude.json mientras hay sesiones abiertas. Si lo hace
// entre que amnesia lo lee y lo renombra, la escritura de amnesia pisaría lo que
// Claude acaba de guardar: se detecta y se relee.
func TestAsegurarMCPNoPisaUnaEscrituraConcurrenteDeClaude(t *testing.T) {
	dir := t.TempDir()
	ruta := filepath.Join(dir, ".claude.json")
	if err := os.WriteFile(ruta, []byte(`{"numStartups": 1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	llamadas := 0
	servidores := map[string]any{"amnesia": map[string]any{"type": "http", "url": "http://127.0.0.1:1/mcp"}}
	cambio, err := asegurarMCPCon(dir, servidores, func() {
		llamadas++
		if llamadas == 1 { // Claude guarda lo suyo justo después de la lectura
			if err := os.WriteFile(ruta, []byte(`{"numStartups": 2, "projects": {"/x": {}}}`), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	})
	if err != nil || !cambio {
		t.Fatalf("asegurarMCP: %v %v", cambio, err)
	}
	m := leerJSON(t, ruta)
	if m["numStartups"] != float64(2) || m["projects"] == nil {
		t.Errorf("se perdió lo que Claude guardó entre la lectura y la escritura: %v", m)
	}
	if srv, _ := m["mcpServers"].(map[string]any); srv["amnesia"] == nil {
		t.Errorf("faltan los servidores de amnesia: %v", m)
	}
	if llamadas != 2 {
		t.Errorf("debía releer una vez: %d lecturas", llamadas)
	}
}

// Si el archivo no deja de cambiar, se desiste sin pisar nada ni dejar basura; el
// siguiente lanzamiento lo reintenta.
func TestAsegurarMCPDesisteSiElArchivoNoDejaDeCambiar(t *testing.T) {
	dir := t.TempDir()
	ruta := filepath.Join(dir, ".claude.json")
	if err := os.WriteFile(ruta, []byte(`{"n": 0}`), 0o600); err != nil {
		t.Fatal(err)
	}
	n := 0
	_, err := asegurarMCPCon(dir, map[string]any{"amnesia": map[string]any{"url": "x"}}, func() {
		n++
		b, _ := json.Marshal(map[string]int{"n": n})
		if err := os.WriteFile(ruta, b, 0o600); err != nil {
			t.Fatal(err)
		}
	})
	if err == nil || !strings.Contains(err.Error(), "cambia") {
		t.Fatalf("debía desistir con un error: %v", err)
	}
	if m := leerJSON(t, ruta); m["n"] != float64(n) || m["mcpServers"] != nil {
		t.Errorf("no debía pisar lo último que guardó Claude: %v", m)
	}
	if ents, _ := os.ReadDir(dir); len(ents) != 1 {
		t.Errorf("quedaron temporales: %v", ents)
	}
}

// «No modificas código» del probador es un requisito duro: se acota con una lista
// de herramientas permitidas (las de amnesia-env y de lectura), no con una de
// prohibidas, que dejaba a Bash modificar el repo.
func TestElProbadorSoloTieneHerramientasDeLecturaYDelEntorno(t *testing.T) {
	b, err := agentesFS.ReadFile("agentes/probador.md")
	if err != nil {
		t.Fatal(err)
	}
	cabecera := strings.SplitN(string(b), "\n---", 2)[0]
	var tools string
	for _, l := range strings.Split(cabecera, "\n") {
		if strings.HasPrefix(l, "disallowedTools:") {
			t.Errorf("una lista de prohibidas deja pasar a Bash: %q", l)
		}
		if v, ok := strings.CutPrefix(l, "tools:"); ok {
			tools = v
		}
	}
	if tools == "" {
		t.Fatal("el probador debe declarar `tools:`")
	}
	permitidas := map[string]bool{}
	for _, h := range strings.Split(tools, ",") {
		permitidas[strings.TrimSpace(h)] = true
	}
	for _, quiero := range []string{"mcp__" + ServidorEntorno, "Read", "Grep", "Glob"} {
		if !permitidas[quiero] {
			t.Errorf("falta %q en tools: %q", quiero, tools)
		}
	}
	for _, nunca := range []string{"Bash", "Edit", "Write", "NotebookEdit"} {
		if permitidas[nunca] {
			t.Errorf("el probador no debe tener %s", nunca)
		}
	}
}
