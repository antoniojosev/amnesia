package canalapi_test

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/agente"
	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/pty"
	"github.com/antoniojosev/amnesia/internal/transport/mcpcanal"
)

// canalFalso es Claude Code por el lado del servidor de canal: habla MCP por
// stdio con un mcpcanal.Servidor real, apuntado al daemon de prueba por HTTP.
type canalFalso struct {
	t        *testing.T
	entrada  *io.PipeWriter
	llegadas chan map[string]any
}

// conectarCanal arranca el servidor de canal de la sesión contra el daemon de
// prueba y hace el saludo de MCP. Se apaga solo al terminar el test.
func conectarCanal(t *testing.T, m *mundoE2E, srv *httptest.Server, sesion string) *canalFalso {
	t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	hecho := make(chan struct{})
	go func() {
		defer close(hecho)
		_ = (&mcpcanal.Servidor{URL: srv.URL, Sesion: sesion}).Servir(ctx, inR, outW)
		outW.Close()
	}()
	c := &canalFalso{t: t, entrada: inW, llegadas: make(chan map[string]any, 32)}
	go func() {
		sc := bufio.NewScanner(outR)
		sc.Buffer(make([]byte, 0, 1<<16), 1<<22)
		for sc.Scan() {
			var msg map[string]any
			if json.Unmarshal(sc.Bytes(), &msg) == nil {
				c.llegadas <- msg
			}
		}
	}()
	t.Cleanup(func() {
		inW.Close()
		cancel()
		<-hecho
	})
	c.enviar(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": map[string]any{"protocolVersion": "2025-06-18"}})
	if r := c.esperar(5 * time.Second); r == nil || r["id"] != float64(1) {
		t.Fatalf("initialize: %v", r)
	}
	c.enviar(map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"})
	return c
}

func (c *canalFalso) enviar(v any) {
	b, _ := json.Marshal(v)
	if _, err := c.entrada.Write(append(b, '\n')); err != nil {
		c.t.Fatal(err)
	}
}

func (c *canalFalso) esperar(plazo time.Duration) map[string]any {
	select {
	case m := <-c.llegadas:
		return m
	case <-time.After(plazo):
		return nil
	}
}

// aviso espera la siguiente notificación de canal y devuelve su texto.
func (c *canalFalso) aviso(plazo time.Duration) (string, bool) {
	c.t.Helper()
	m := c.esperar(plazo)
	if m == nil {
		return "", false
	}
	if m["method"] != "notifications/claude/channel" {
		c.t.Fatalf("lo único que llega es la notificación de canal: %v", m)
	}
	return m["params"].(map[string]any)["content"].(string), true
}

func servidor(t *testing.T, m *mundoE2E) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(m.mux)
	t.Cleanup(srv.Close) // se registra antes que los clientes: se cierra después de ellos
	return srv
}

// Con el canal conectado, el aviso alta llega a Claude en menos de un segundo,
// sin que la persona escriba; lo normal espera al siguiente mensaje y lo alta no
// se repite con él.
func TestE2EElAvisoAltaLlegaPorElCanalEnMenosDeUnSegundo(t *testing.T) {
	m := nuevoE2E(t)
	s1 := m.sesion("personal", "LS-001")
	srv := servidor(t, m)
	canal := conectarCanal(t, m, srv, s1)

	m.spec("ls", "LS-001", "algo distinto") // normal: no se empuja
	m.esperar(s1, 1)
	if txt, ok := canal.aviso(150 * time.Millisecond); ok {
		t.Fatalf("lo normal espera al siguiente mensaje: %q", txt)
	}

	inicio := time.Now()
	m.ok("POST", "/api/tableros/ls/tarjetas/LS-001/mover", `{"a":"revision"}`) // alta
	txt, ok := canal.aviso(5 * time.Second)
	if !ok {
		t.Fatal("el aviso alta no llegó por el canal")
	}
	if d := time.Since(inicio); d > time.Second {
		t.Fatalf("el aviso alta tardó %v en llegar (máximo 1 s)", d)
	}
	if !strings.Contains(txt, "[alta]") || !strings.Contains(txt, "«Revisión»") || strings.Contains(txt, "La spec") {
		t.Fatalf("texto empujado (solo lo alta):\n%s", txt)
	}

	// El siguiente mensaje trae lo normal que esperaba, y lo alta no se repite.
	prompt := m.prompt(s1)
	if !strings.Contains(prompt, "La spec de LS-001 cambió") {
		t.Fatalf("lo normal llega con el mensaje:\n%s", prompt)
	}
	if strings.Contains(prompt, "[alta]") || strings.Contains(prompt, "Revisión") {
		t.Fatalf("lo que ya llegó por el canal no se repite con el mensaje:\n%s", prompt)
	}
}

// Con channels apagado (sin servidor de canal) el mismo aviso alta llega con el
// siguiente mensaje, que es el camino de siempre.
func TestE2ESinCanalElMismoAvisoAltaLlegaConElSiguienteMensaje(t *testing.T) {
	m := nuevoE2E(t)
	s1 := m.sesion("personal", "LS-001")
	m.ok("POST", "/api/tableros/ls/tarjetas/LS-001/mover", `{"a":"revision"}`)
	m.esperar(s1, 1)
	prompt := m.prompt(s1)
	if !strings.Contains(prompt, "[alta]") || !strings.Contains(prompt, "«Revisión»") {
		t.Fatalf("el aviso alta llega con el siguiente mensaje:\n%s", prompt)
	}
	if txt := m.prompt(s1); txt != "" {
		t.Fatalf("una sola vez: %q", txt)
	}
}

// Un aviso alta que esperaba antes de conectarse el canal se empuja al conectar.
func TestE2EUnAvisoAltaPendienteSeEmpujaAlConectarElCanal(t *testing.T) {
	m := nuevoE2E(t)
	s1 := m.sesion("personal", "LS-001")
	m.ok("POST", "/api/tableros/ls/tarjetas/LS-001/mover", `{"a":"revision"}`)
	m.esperar(s1, 1)
	canal := conectarCanal(t, m, servidor(t, m), s1)
	txt, ok := canal.aviso(time.Second)
	if !ok || !strings.Contains(txt, "«Revisión»") {
		t.Fatalf("al conectar se empuja lo que esperaba: %q %v", txt, ok)
	}
	if prompt := m.prompt(s1); strings.Contains(prompt, "Revisión") {
		t.Fatalf("ya no se repite con el mensaje: %s", prompt)
	}
}

// Si el canal se cae (Claude terminó, el flujo se cortó), el aviso alta no se
// pierde: llega con el siguiente mensaje.
func TestE2ESiElCanalSeCaeElAvisoAltaLlegaConElSiguienteMensaje(t *testing.T) {
	m := nuevoE2E(t)
	s1 := m.sesion("personal", "LS-001")
	srv := servidor(t, m)

	ctx, cancel := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, "GET", srv.URL+"/api/sesiones/"+s1+"/avisos/altas", nil)
	res, err := http.DefaultClient.Do(req)
	if err != nil || res.StatusCode != 200 || !strings.HasPrefix(res.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("flujo: %v %v", res, err)
	}
	br := bufio.NewReader(res.Body)
	if l, _ := br.ReadString('\n'); !strings.HasPrefix(l, ":") {
		t.Fatalf("el flujo arranca con un comentario: %q", l)
	}
	cancel() // el lector desaparece
	res.Body.Close()
	time.Sleep(100 * time.Millisecond)

	m.ok("POST", "/api/tableros/ls/tarjetas/LS-001/mover", `{"a":"revision"}`)
	m.esperar(s1, 1)
	if prompt := m.prompt(s1); !strings.Contains(prompt, "[alta]") || !strings.Contains(prompt, "«Revisión»") {
		t.Fatalf("sin canal, el aviso llega con el mensaje:\n%s", prompt)
	}
}

// Cada canal recibe solo lo de su sesión: nada de otra tarjeta ni de otro workspace.
func TestE2EElCanalSoloRecibeLoDeSuSesion(t *testing.T) {
	m := nuevoE2E(t)
	s1 := m.sesion("personal", "LS-001")
	s2 := m.sesion("personal", "LS-002")
	s3 := m.sesion("otro", "OT-001")
	srv := servidor(t, m)
	c1 := conectarCanal(t, m, srv, s1)
	c2 := conectarCanal(t, m, srv, s2)
	c3 := conectarCanal(t, m, srv, s3)

	m.ok("POST", "/api/tableros/ls/tarjetas/LS-001/mover", `{"a":"revision"}`)
	if txt, ok := c1.aviso(5 * time.Second); !ok || !strings.Contains(txt, "LS-001") {
		t.Fatalf("s1 recibe lo suyo: %q %v", txt, ok)
	}
	for nombre, c := range map[string]*canalFalso{"s2": c2, "s3": c3} {
		if txt, ok := c.aviso(200 * time.Millisecond); ok {
			t.Fatalf("%s no debe recibir lo de LS-001: %q", nombre, txt)
		}
	}
}

// La entrega inmediata es solo para sesiones que lanzó este daemon: una terminal
// o un id inventado no abre flujo.
func TestE2EElFlujoDeAltasSoloExisteParaSesionesDelDaemon(t *testing.T) {
	m := nuevoE2E(t)
	for _, id := range []string{"nadie", "t-mano"} {
		c, cuerpo := m.pedir("GET", "/api/sesiones/"+id+"/avisos/altas", "")
		if c != http.StatusNotFound || !strings.HasPrefix(string(cuerpo), `{"error":`) {
			t.Fatalf("%s = %d %s", id, c, cuerpo)
		}
	}
}

// Con canal.channels activo la sesión se lanza con el servidor de canal en su
// --mcp-config y la bandera de canales; sin él, con nada de eso.
func TestE2ELaSesionSeLanzaConCanalSoloSiChannelsEstaActivo(t *testing.T) {
	lanzar := func(canales bool) (args []string, mcp map[string]any) {
		m := nuevoE2E(t)
		m.tr.Canales = canales
		m.tr.Binario = "/opt/amnesia/amnesia"
		m.tr.ConfigMCP = func(string, string) map[string]any { return map[string]any{"mcpServers": map[string]any{}} }
		id := m.sesion("personal", "LS-001")
		limite := time.Now().Add(10 * time.Second)
		for args == nil {
			// El claude falso anota sus argumentos en el worktree de la sesión.
			_ = filepath.WalkDir(m.raiz1, func(ruta string, d os.DirEntry, _ error) error {
				if d != nil && d.Name() == ".args."+id {
					b, _ := os.ReadFile(ruta)
					args = strings.Split(strings.TrimSpace(string(b)), "\n")
					return filepath.SkipAll
				}
				return nil
			})
			if args == nil {
				if time.Now().After(limite) {
					t.Fatal("el claude falso no anotó sus argumentos")
				}
				time.Sleep(20 * time.Millisecond)
			}
		}
		i := slices.Index(args, "--mcp-config")
		if i < 0 {
			t.Fatalf("se lanza con --mcp-config: %v", args)
		}
		b, err := os.ReadFile(args[i+1])
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(b, &mcp); err != nil {
			t.Fatal(err)
		}
		return args, mcp
	}

	args, mcp := lanzar(true)
	i := slices.Index(args, agente.FlagCanales)
	if i < 0 || args[i+1] != "server:"+agente.NombreCanal || !strings.HasPrefix(args[i+2], "--") {
		t.Fatalf("falta la bandera de canales: %v", args)
	}
	srv := mcp["mcpServers"].(map[string]any)
	cn, ok := srv[agente.NombreCanal].(map[string]any)
	if !ok || cn["type"] != "stdio" || cn["command"] != "/opt/amnesia/amnesia" {
		t.Fatalf("el servidor de canal va por stdio con el binario de amnesia: %v", srv)
	}
	if a := cn["args"].([]any); a[0] != "hook" || a[1] != "channel" {
		t.Fatalf("args del canal: %v", a)
	}

	args, mcp = lanzar(false)
	if slices.Contains(args, agente.FlagCanales) {
		t.Fatalf("sin channels no hay bandera: %v", args)
	}
	if _, hay := mcp["mcpServers"].(map[string]any)[agente.NombreCanal]; hay {
		t.Fatalf("sin channels no se registra el servidor de canal: %v", mcp)
	}
}

// Una sesión que termina libera su flujo: EmpujarAltas vuelve cuando su contexto
// se cancela y no deja la suscripción.
func TestE2EEmpujarAltasTerminaConSuContexto(t *testing.T) {
	m := nuevoE2E(t)
	s1 := m.sesion("personal", "LS-001")
	av := m.tr.Avisos
	ctx, cancel := context.WithCancel(context.Background())
	hecho := make(chan error, 1)
	go func() { hecho <- av.EmpujarAltas(ctx, s1, func(string) error { return nil }) }()
	time.Sleep(50 * time.Millisecond)
	cancel()
	select {
	case err := <-hecho:
		if err == nil {
			t.Fatal("debe devolver el error del contexto")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("EmpujarAltas no vuelve al cancelar el contexto")
	}
}

// El plugin de OpenCode pide los avisos con «ver»: no se dan por entregados, la
// respuesta trae sus ids y solo la confirmación los consume.
func TestE2EVerLosAvisosDeUnaTerminalNoLosConsumeHastaConfirmar(t *testing.T) {
	m := nuevoE2E(t)
	wt := filepath.Join(m.raiz1, "app", ".worktrees", "ls-001")
	if err := os.MkdirAll(wt, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := m.svc.Campo(context.Background(), "ls", "LS-001", domain.Autor{Tipo: domain.AutorSistema, ID: "amnesia"}, "repos",
		[]domain.RepoTrabajo{{Repo: "app", Rama: "feature/x", Worktree: "h:" + wt}}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.tr.Terminales.Crear(pty.Opciones{ID: "t-oc", Dir: wt, Cmd: []string{"sleep", "60"}, Env: []string{"PATH=" + os.Getenv("PATH")}}); err != nil {
		t.Fatal(err)
	}
	hook := func(ver bool) agente.SalidaHook {
		t.Helper()
		cuerpo, _ := json.Marshal(app.PeticionAvisosTerminal{Terminal: "t-oc", Cwd: wt, Agente: "opencode", Ver: ver})
		var out agente.SalidaHook
		if err := json.Unmarshal(m.ok("POST", "/hooks/terminal/avisos", string(cuerpo)), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	hook(true) // empieza a seguir la carpeta
	m.ok("POST", "/api/tableros/ls/tarjetas/LS-001/mover", `{"a":"revision"}`)
	m.esperar("t-oc", 1)

	for i := 0; i < 2; i++ { // verlo no lo gasta, por mucho que se repita
		out := hook(true)
		if out.HookSpecificOutput == nil || !strings.Contains(out.HookSpecificOutput.AdditionalContext, "[alta]") {
			t.Fatalf("vuelta %d: %+v", i, out)
		}
		if out.Amnesia == nil || len(out.Amnesia.IDs) != 1 {
			t.Fatalf("la respuesta trae los ids: %+v", out.Amnesia)
		}
	}
	ids := hook(true).Amnesia.IDs
	if ids = append([]string(nil), ids...); len(ids) != 1 {
		t.Fatal(ids)
	}
	cuerpo, _ := json.Marshal(map[string]any{"ids": ids})
	m.ok("POST", "/api/sesiones/t-oc/avisos/entregados", string(cuerpo))
	if out := hook(true); out.HookSpecificOutput != nil || out.Amnesia != nil {
		t.Fatalf("confirmado, ya no hay nada: %+v", out)
	}
	// Sin «ver» sigue siendo como antes: entrega y consume (lo que usa Claude).
	m.ok("POST", "/api/tableros/ls/tarjetas/LS-001/mover", `{"a":"en-curso"}`)
	m.esperar("t-oc", 1)
	if out := hook(false); out.HookSpecificOutput == nil || out.Amnesia != nil {
		t.Fatalf("sin ver se entrega y no lleva marcas: %+v", out)
	}
	if out := hook(false); out.HookSpecificOutput != nil {
		t.Fatalf("una sola vez: %+v", out)
	}
}
