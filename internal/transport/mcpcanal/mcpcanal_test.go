package mcpcanal

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/agente"
)

// claudeFalso hace de Claude Code: el otro extremo del stdio del servidor.
type claudeFalso struct {
	t       *testing.T
	entrada *io.PipeWriter // lo que Claude le escribe al servidor
	salida  chan map[string]any
	hecho   chan error
	cancel  context.CancelFunc
}

func arrancar(t *testing.T, s *Servidor) *claudeFalso {
	t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	c := &claudeFalso{t: t, entrada: inW, salida: make(chan map[string]any, 64), hecho: make(chan error, 1), cancel: cancel}
	go func() {
		c.hecho <- s.Servir(ctx, inR, outW)
		outW.Close()
	}()
	go func() {
		sc := bufio.NewScanner(outR)
		sc.Buffer(make([]byte, 0, 1<<16), 1<<22)
		for sc.Scan() {
			var m map[string]any
			if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
				t.Errorf("por stdout solo sale JSON-RPC, salió %q", sc.Text())
				continue
			}
			c.salida <- m
		}
		close(c.salida)
	}()
	t.Cleanup(func() {
		inW.Close()
		cancel()
		select {
		case <-c.hecho:
		case <-time.After(5 * time.Second):
			t.Error("el servidor no terminó al cerrarse stdin")
		}
	})
	return c
}

func (c *claudeFalso) enviar(v any) {
	c.t.Helper()
	b, _ := json.Marshal(v)
	if _, err := c.entrada.Write(append(b, '\n')); err != nil {
		c.t.Fatal(err)
	}
}

func (c *claudeFalso) siguiente(plazo time.Duration) (map[string]any, bool) {
	c.t.Helper()
	select {
	case m, ok := <-c.salida:
		return m, ok
	case <-time.After(plazo):
		return nil, false
	}
}

// iniciar hace el saludo de MCP y devuelve la respuesta de initialize.
func (c *claudeFalso) iniciar(version string) map[string]any {
	c.t.Helper()
	c.enviar(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": map[string]any{
		"protocolVersion": version, "capabilities": map[string]any{}, "clientInfo": map[string]any{"name": "claude-code", "version": "2.1.0"},
	}})
	r, ok := c.siguiente(5 * time.Second)
	if !ok {
		c.t.Fatal("initialize sin respuesta")
	}
	c.enviar(map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"})
	return r
}

// daemonFalso sirve el flujo de avisos: cada texto que se le da sale como evento.
type daemonFalso struct {
	srv        *httptest.Server
	conexiones atomic.Int32
	textos     chan string
	cortar     chan struct{} // cierra la conexión en curso
	rutas      chan string
}

func nuevoDaemonFalso(t *testing.T) *daemonFalso {
	t.Helper()
	d := &daemonFalso{textos: make(chan string, 16), cortar: make(chan struct{}, 1), rutas: make(chan string, 16)}
	d.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		d.conexiones.Add(1)
		d.rutas <- r.URL.EscapedPath() + "|" + r.Header.Get("Accept")
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		fl := w.(http.Flusher)
		io.WriteString(w, ": conectado\n\n")
		fl.Flush()
		for {
			select {
			case <-r.Context().Done():
				return
			case <-d.cortar:
				return
			case txt := <-d.textos:
				b, _ := json.Marshal(map[string]string{"texto": txt})
				fmt.Fprintf(w, "event: aviso\ndata: %s\n\n", b)
				fl.Flush()
			}
		}
	}))
	t.Cleanup(d.srv.Close)
	return d
}

func TestInicializaComoCanalDeClaude(t *testing.T) {
	d := nuevoDaemonFalso(t)
	c := arrancar(t, &Servidor{URL: d.srv.URL, Sesion: "s1"})
	r := c.iniciar("2025-06-18")
	res := r["result"].(map[string]any)
	if res["protocolVersion"] != "2025-06-18" {
		t.Fatalf("se negocia la versión que pide el cliente: %v", res["protocolVersion"])
	}
	caps := res["capabilities"].(map[string]any)
	exp, _ := caps["experimental"].(map[string]any)
	if _, ok := exp["claude/channel"]; !ok {
		t.Fatalf("sin claude/channel Claude no escucha el canal: %v", caps)
	}
	if _, ok := exp["claude/channel/permission"]; ok {
		t.Fatalf("no se pide el relevo de permisos: %v", exp)
	}
	if _, ok := caps["tools"]; ok {
		t.Fatalf("el canal es de un solo sentido, sin herramientas: %v", caps)
	}
	if info := res["serverInfo"].(map[string]any); info["name"] != NombreServidor {
		t.Fatalf("serverInfo: %v", info)
	}
	if ins, _ := res["instructions"].(string); !strings.Contains(ins, `source="amnesia-canal"`) {
		t.Fatalf("instrucciones para Claude: %q", ins)
	}
}

// Una versión que no se sabe negociar (p. ej. la 2026-07-28, que Claude no
// registra como canal) se contesta con la última conocida.
func TestVersionDesconocidaSeNegociaALaUltimaConocida(t *testing.T) {
	d := nuevoDaemonFalso(t)
	c := arrancar(t, &Servidor{URL: d.srv.URL, Sesion: "s1"})
	res := c.iniciar("2026-07-28")["result"].(map[string]any)
	if v := res["protocolVersion"]; v != "2025-11-25" {
		t.Fatalf("versión: %v", v)
	}
}

func TestPingYMetodosQueNoConoce(t *testing.T) {
	d := nuevoDaemonFalso(t)
	c := arrancar(t, &Servidor{URL: d.srv.URL, Sesion: "s1"})
	c.iniciar("2025-06-18")
	c.enviar(map[string]any{"jsonrpc": "2.0", "id": 7, "method": "ping"})
	if r, _ := c.siguiente(5 * time.Second); r["id"] != float64(7) || r["result"] == nil {
		t.Fatalf("ping: %v", r)
	}
	c.enviar(map[string]any{"jsonrpc": "2.0", "id": 8, "method": "tools/list"})
	if r, _ := c.siguiente(5 * time.Second); r["id"] != float64(8) || len(r["result"].(map[string]any)["tools"].([]any)) != 0 {
		t.Fatalf("tools/list: %v", r)
	}
	c.enviar(map[string]any{"jsonrpc": "2.0", "id": 9, "method": "resources/list"})
	if r, _ := c.siguiente(5 * time.Second); r["error"] == nil {
		t.Fatalf("un método desconocido con id es un error: %v", r)
	}
	// Una notificación desconocida no se contesta.
	c.enviar(map[string]any{"jsonrpc": "2.0", "method": "notifications/otra"})
	c.enviar(map[string]any{"jsonrpc": "2.0", "id": 10, "method": "ping"})
	if r, _ := c.siguiente(5 * time.Second); r["id"] != float64(10) {
		t.Fatalf("la notificación desconocida no tiene respuesta: %v", r)
	}
}

// Cada aviso alta del daemon sale como la notificación de canal de Claude Code,
// con el texto en content y la prioridad en meta (clave válida como atributo).
func TestUnAvisoDelDaemonSaleComoNotificacionDeCanal(t *testing.T) {
	d := nuevoDaemonFalso(t)
	c := arrancar(t, &Servidor{URL: d.srv.URL, Sesion: "s 1/x"})
	c.iniciar("2025-06-18")
	texto := "Aviso urgente de amnesia:\n- [alta] El entorno de ACME-142 cayó: no responde."
	d.textos <- texto
	n, ok := c.siguiente(2 * time.Second)
	if !ok {
		t.Fatal("no llegó la notificación")
	}
	if n["method"] != "notifications/claude/channel" || n["id"] != nil {
		t.Fatalf("es una notificación de canal (sin id): %v", n)
	}
	p := n["params"].(map[string]any)
	if p["content"] != texto {
		t.Fatalf("content: %q", p["content"])
	}
	meta := p["meta"].(map[string]any)
	if meta["prioridad"] != "alta" {
		t.Fatalf("meta: %v", meta)
	}
	for k := range meta {
		for _, r := range k {
			if !(r == '_' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9') {
				t.Fatalf("la clave %q no es un identificador: Claude la descartaría", k)
			}
		}
	}
	// La sesión va escapada en la ruta.
	if ruta := <-d.rutas; ruta != "/api/sesiones/s%201%2Fx/avisos/altas|text/event-stream" {
		t.Fatalf("ruta: %q", ruta)
	}
}

// No se pide el flujo hasta que el cliente confirma la inicialización: antes no
// hay a quién escribirle y el aviso se perdería.
func TestNoSigueAlDaemonHastaQueClaudeConfirmaLaInicializacion(t *testing.T) {
	d := nuevoDaemonFalso(t)
	c := arrancar(t, &Servidor{URL: d.srv.URL, Sesion: "s1"})
	c.enviar(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": map[string]any{"protocolVersion": "2025-06-18"}})
	if _, ok := c.siguiente(2 * time.Second); !ok {
		t.Fatal("initialize sin respuesta")
	}
	time.Sleep(100 * time.Millisecond)
	if n := d.conexiones.Load(); n != 0 {
		t.Fatalf("conectó antes de notifications/initialized (%d)", n)
	}
	c.enviar(map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"})
	d.textos <- "algo"
	if _, ok := c.siguiente(2 * time.Second); !ok {
		t.Fatal("tras confirmar la inicialización sí empuja")
	}
	// Una segunda confirmación no abre otro flujo.
	c.enviar(map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"})
	time.Sleep(100 * time.Millisecond)
	if n := d.conexiones.Load(); n != 1 {
		t.Fatalf("una sola conexión: %d", n)
	}
}

// Si el flujo se corta, reconecta y sigue entregando.
func TestReconectaSiSeCortaElFlujo(t *testing.T) {
	d := nuevoDaemonFalso(t)
	c := arrancar(t, &Servidor{URL: d.srv.URL, Sesion: "s1", Espera: func(int) time.Duration { return time.Millisecond }})
	c.iniciar("2025-06-18")
	d.textos <- "uno"
	if _, ok := c.siguiente(2 * time.Second); !ok {
		t.Fatal("no llegó el primero")
	}
	d.cortar <- struct{}{}
	limite := time.Now().Add(3 * time.Second)
	for d.conexiones.Load() < 2 && time.Now().Before(limite) {
		time.Sleep(5 * time.Millisecond)
	}
	if d.conexiones.Load() < 2 {
		t.Fatal("no reconectó")
	}
	d.textos <- "dos"
	n, ok := c.siguiente(2 * time.Second)
	if !ok || n["params"].(map[string]any)["content"] != "dos" {
		t.Fatalf("tras reconectar sigue entregando: %v %v", n, ok)
	}
}

// Un daemon caído no tumba el servidor: reintenta en silencio y, cuando vuelve,
// entrega.
func TestDaemonCaidoReintenta(t *testing.T) {
	var fallar atomic.Bool
	fallar.Store(true)
	textos := make(chan string, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if fallar.Load() {
			http.Error(w, `{"error":"no"}`, http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		w.(http.Flusher).Flush()
		select {
		case t := <-textos:
			b, _ := json.Marshal(map[string]string{"texto": t})
			fmt.Fprintf(w, "event: aviso\ndata: %s\n\n", b)
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(srv.Close) // se registra antes que el cliente: se cierra después de él
	c := arrancar(t, &Servidor{URL: srv.URL, Sesion: "s1", Espera: func(int) time.Duration { return 2 * time.Millisecond }})
	c.iniciar("2025-06-18")
	time.Sleep(50 * time.Millisecond)
	fallar.Store(false)
	textos <- "ya estoy"
	n, ok := c.siguiente(3 * time.Second)
	if !ok || n["params"].(map[string]any)["content"] != "ya estoy" {
		t.Fatalf("%v %v", n, ok)
	}
}

// Los comentarios (latido), eventos de otro tipo y datos vacíos no producen nada.
func TestSoloLosEventosAvisoConTextoSeReenvian(t *testing.T) {
	var cuerpo = ": latido\n\nevent: otro\ndata: {\"texto\":\"no\"}\n\nevent: aviso\ndata: {\"texto\":\"  \"}\n\nevent: aviso\ndata: no es json\n\nevent: aviso\ndata: {\"texto\":\"sí\"}\n\n"
	var una sync.Once
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		hecho := false
		una.Do(func() { hecho = true })
		if hecho {
			io.WriteString(w, cuerpo)
		}
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	t.Cleanup(srv.Close) // se registra antes que el cliente: se cierra después de él
	c := arrancar(t, &Servidor{URL: srv.URL, Sesion: "s1"})
	c.iniciar("2025-06-18")
	n, ok := c.siguiente(2 * time.Second)
	if !ok || n["params"].(map[string]any)["content"] != "sí" {
		t.Fatalf("lo único que se reenvía es el aviso con texto: %v", n)
	}
	if extra, ok := c.siguiente(100 * time.Millisecond); ok {
		t.Fatalf("no debía salir nada más: %v", extra)
	}
}

func TestServirExigeURLYSesion(t *testing.T) {
	for _, s := range []*Servidor{{Sesion: "s"}, {URL: "http://127.0.0.1:1"}} {
		if err := s.Servir(context.Background(), strings.NewReader(""), io.Discard); err == nil {
			t.Fatalf("sin URL o sin sesión es un error: %+v", s)
		}
	}
}

// JSON roto: se contesta el error de protocolo y se sigue atendiendo.
func TestJSONRotoNoMataAlServidor(t *testing.T) {
	d := nuevoDaemonFalso(t)
	c := arrancar(t, &Servidor{URL: d.srv.URL, Sesion: "s1"})
	if _, err := c.entrada.Write([]byte("esto no es json\n")); err != nil {
		t.Fatal(err)
	}
	if r, _ := c.siguiente(2 * time.Second); r["error"] == nil {
		t.Fatalf("error de protocolo: %v", r)
	}
	c.enviar(map[string]any{"jsonrpc": "2.0", "id": 3, "method": "ping"})
	if r, _ := c.siguiente(2 * time.Second); r["id"] != float64(3) {
		t.Fatalf("sigue atendiendo: %v", r)
	}
}

// El nombre que anuncia el servidor es el que amnesia registra en --mcp-config y en
// la bandera de canales: si divergen, Claude no lo reconoce como canal.
func TestNombreServidorEsElDelCanal(t *testing.T) {
	if NombreServidor != agente.NombreCanal {
		t.Fatalf("mcpcanal %q, agente %q", NombreServidor, agente.NombreCanal)
	}
}
