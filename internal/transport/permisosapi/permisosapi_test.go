package permisosapi_test

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/antoniojosev/amnesia/internal/agente"
	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/transport/permisosapi"
	"github.com/antoniojosev/amnesia/internal/workspace"
)

// daemon es el mux real de los permisos con el receptor de hooks de las sesiones,
// servido por HTTP de verdad (el hook espera mucho: no se puede simular con un recorder).
type daemon struct {
	t   *testing.T
	srv *httptest.Server
	tr  *app.Trabajo
	p   *app.Permisos
}

func nuevoDaemon(t *testing.T, espera time.Duration, readTimeout time.Duration) *daemon {
	t.Helper()
	tr := &app.Trabajo{Sesiones: agente.NuevoRegistro()}
	tr.UsarWorkspaces([]workspace.Workspace{{Nombre: "acme", Raiz: "/a"}})
	p := app.NuevoPermisos(tr, espera, nil)
	rc := &agente.Receptor{Registro: tr.Sesiones, Contextos: app.Contextos{}, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Permisos: p}
	mux := http.NewServeMux()
	permisosapi.Registrar(mux, p)
	rc.Registrar(mux)
	srv := httptest.NewUnstartedServer(mux)
	srv.Config.ReadTimeout = readTimeout
	srv.Start()
	t.Cleanup(srv.Close)
	tr.Sesiones.Registrar(agente.Sesion{ID: "s1", Workspace: "acme", Terminal: "term-s1"})
	return &daemon{t: t, srv: srv, tr: tr, p: p}
}

func (d *daemon) do(metodo, ruta, cuerpo string, cab ...string) (int, string) {
	d.t.Helper()
	req, _ := http.NewRequest(metodo, d.srv.URL+ruta, strings.NewReader(cuerpo))
	for i := 0; i+1 < len(cab); i += 2 {
		req.Header.Set(cab[i], cab[i+1])
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		d.t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(b)
}

// hook manda el pedido del agente en una goroutine y devuelve el canal con la respuesta.
func (d *daemon) hook(cuerpo string) <-chan app.ResultadoPermiso {
	c := make(chan app.ResultadoPermiso, 1)
	go func() {
		code, b := d.do("POST", "/hooks/permiso", cuerpo)
		var r app.ResultadoPermiso
		if code != 200 || json.Unmarshal([]byte(b), &r) != nil {
			d.t.Errorf("POST /hooks/permiso = %d %s", code, b)
		}
		c <- r
	}()
	return c
}

const escribirS1 = `{"sesion":"s1","herramienta":"Write","entrada":{"file_path":"notas.txt","content":"hola"}}`

func (d *daemon) pendiente() app.Permiso {
	d.t.Helper()
	limite := time.Now().Add(5 * time.Second)
	for time.Now().Before(limite) {
		var v app.VistaPermisos
		if code, b := d.do("GET", "/api/permisos", ""); code == 200 && json.Unmarshal([]byte(b), &v) == nil && len(v.Pendientes) > 0 {
			return v.Pendientes[0]
		}
		time.Sleep(10 * time.Millisecond)
	}
	d.t.Fatal("el permiso no quedó pendiente")
	return app.Permiso{}
}

// pestana abre el WebSocket de la interfaz (una pestaña conectada) y devuelve el
// canal con los mensajes de estado que va recibiendo.
func (d *daemon) pestana() (<-chan permisosapi.MensajeEstado, func()) {
	d.t.Helper()
	ctx, cancelar := context.WithCancel(context.Background())
	url := "ws" + strings.TrimPrefix(d.srv.URL, "http") + "/api/permisos/ws"
	conn, _, err := websocket.Dial(ctx, url, nil)
	if err != nil {
		cancelar()
		d.t.Fatal(err)
	}
	msgs := make(chan permisosapi.MensajeEstado, 16)
	go func() {
		defer close(msgs)
		for {
			_, b, err := conn.Read(ctx)
			if err != nil {
				return
			}
			var m permisosapi.MensajeEstado
			if json.Unmarshal(b, &m) == nil {
				msgs <- m
			}
		}
	}()
	cerrar := func() { cancelar(); conn.CloseNow() }
	d.t.Cleanup(cerrar)
	// El saludo del WebSocket termina antes de que el daemon cuente la pestaña: un pedido que
	// llegue en medio no espera a nadie.
	for limite := time.Now().Add(5 * time.Second); !d.p.HayUI(); time.Sleep(time.Millisecond) {
		if time.Now().After(limite) {
			d.t.Fatal("el daemon no contó la pestaña")
		}
	}
	return msgs, cerrar
}

func siguiente(t *testing.T, c <-chan permisosapi.MensajeEstado, cond func(permisosapi.MensajeEstado) bool) permisosapi.MensajeEstado {
	t.Helper()
	limite := time.After(5 * time.Second)
	for {
		select {
		case m, ok := <-c:
			if !ok {
				t.Fatal("el WebSocket se cerró")
			}
			if cond(m) {
				return m
			}
		case <-limite:
			t.Fatal("el mensaje esperado no llegó")
		}
	}
}

func espera(t *testing.T, c <-chan app.ResultadoPermiso, plazo time.Duration) app.ResultadoPermiso {
	t.Helper()
	select {
	case r := <-c:
		return r
	case <-time.After(plazo):
		t.Fatal("el hook no respondió a tiempo")
		return app.ResultadoPermiso{}
	}
}

func TestElHookEsperaLaDecisionDeLaInterfazPorHTTP(t *testing.T) {
	d := nuevoDaemon(t, 30*time.Second, 0)
	msgs, _ := d.pestana()
	if m := siguiente(t, msgs, func(permisosapi.MensajeEstado) bool { return true }); m.Tipo != "estado" || len(m.Pendientes) != 0 || m.EsperaS != 30 || len(m.Destructivos[""]) != 5 {
		t.Fatalf("al conectar manda el estado completo: %+v", m)
	}

	inicio := time.Now()
	c := d.hook(escribirS1)
	m := siguiente(t, msgs, func(m permisosapi.MensajeEstado) bool { return len(m.Pendientes) == 1 })
	pd := m.Pendientes[0]
	if pd.Herramienta != "Write" || pd.Workspace != "acme" || !strings.Contains(pd.Detalle, "+hola") {
		t.Fatalf("la pestaña recibe el permiso con su diff: %+v", pd)
	}
	select {
	case r := <-c:
		t.Fatalf("el hook no debe responder antes de la decisión: %+v", r)
	case <-time.After(100 * time.Millisecond):
	}
	code, b := d.do("POST", "/api/permisos/"+pd.ID+"/decision", `{"decision":"aprobar"}`)
	if code != 200 || b != "{\"ok\":true,\"regla\":false}\n" {
		t.Fatalf("decidir = %d %s", code, b)
	}
	if r := espera(t, c, 2*time.Second); r.Decision != "allow" || r.Origen != "persona" {
		t.Fatalf("el hook responde allow: %+v", r)
	}
	if time.Since(inicio) > 2*time.Second {
		t.Fatalf("tardó %v", time.Since(inicio))
	}
	siguiente(t, msgs, func(m permisosapi.MensajeEstado) bool { return len(m.Pendientes) == 0 })
}

// «Siempre Write» por HTTP: el segundo Write no pregunta, un rm -rf sí, y SessionEnd
// (el hook http del receptor) hace morir la regla.
func TestSiempreYLaReglaMuereConElSessionEndDelHook(t *testing.T) {
	d := nuevoDaemon(t, 30*time.Second, 0)
	msgs, _ := d.pestana()

	c := d.hook(escribirS1)
	pd := d.pendiente()
	if code, b := d.do("POST", "/api/permisos/"+pd.ID+"/decision", `{"decision":"siempre"}`); code != 200 || !strings.Contains(b, `"regla":true`) {
		t.Fatalf("siempre = %d %s", code, b)
	}
	espera(t, c, 2*time.Second)
	m := siguiente(t, msgs, func(m permisosapi.MensajeEstado) bool { return len(m.Reglas) == 1 })
	if m.Reglas[0].Herramienta != "Write" || m.Reglas[0].Sesion != "s1" {
		t.Fatalf("regla: %+v", m.Reglas)
	}

	if r := espera(t, d.hook(`{"sesion":"s1","herramienta":"Write","entrada":{"file_path":"otro.txt","content":"x"}}`), 2*time.Second); r.Decision != "allow" || r.Origen != "regla" {
		t.Fatalf("el segundo Write no pregunta: %+v", r)
	}

	c = d.hook(`{"sesion":"s1","herramienta":"Bash","entrada":{"command":"rm -rf build"}}`)
	rm := d.pendiente()
	if rm.Destructivo != "rm -rf" || rm.Herramienta != "Bash" {
		t.Fatalf("rm -rf pregunta: %+v", rm)
	}
	d.do("POST", "/api/permisos/"+rm.ID+"/decision", `{"decision":"rechazar"}`)
	if r := espera(t, c, 2*time.Second); r.Decision != "deny" {
		t.Fatalf("rechazado: %+v", r)
	}

	// SessionEnd de la sesión: la regla muere y el siguiente Write vuelve a preguntar.
	if code, _ := d.do("POST", "/hooks/SessionEnd", `{"session_id":"s1","hook_event_name":"SessionEnd"}`, agente.CabeceraSesion, "s1"); code != 200 {
		t.Fatalf("SessionEnd = %d", code)
	}
	siguiente(t, msgs, func(m permisosapi.MensajeEstado) bool { return len(m.Reglas) == 0 })
	c = d.hook(escribirS1)
	pd = d.pendiente()
	d.do("POST", "/api/permisos/"+pd.ID+"/decision", `{"decision":"rechazar"}`)
	if r := espera(t, c, 2*time.Second); r.Decision != "deny" {
		t.Fatalf("muerta la sesión el Write pregunta de nuevo: %+v", r)
	}
}

// Sin pestaña conectada el hook responde al instante y vacío; cerrada la pestaña, también.
func TestSinPestanaConectadaElHookNoEspera(t *testing.T) {
	d := nuevoDaemon(t, 30*time.Second, 0)
	if r := espera(t, d.hook(escribirS1), time.Second); !r.Vacio() {
		t.Fatalf("sin interfaz no se decide nada: %+v", r)
	}
	_, cerrar := d.pestana()
	for !d.p.HayUI() {
		time.Sleep(5 * time.Millisecond)
	}
	cerrar()
	limite := time.Now().Add(3 * time.Second)
	for d.p.HayUI() && time.Now().Before(limite) {
		time.Sleep(10 * time.Millisecond)
	}
	if d.p.HayUI() {
		t.Fatal("cerrada la pestaña, ya no cuenta como interfaz conectada")
	}
	inicio := time.Now()
	if r := espera(t, d.hook(escribirS1), time.Second); !r.Vacio() || time.Since(inicio) > 500*time.Millisecond {
		t.Fatalf("cerrada la pestaña tampoco espera: %+v", r)
	}
}

// El servidor real pone ReadTimeout y el hook espera mucho más: la espera no puede
// cortarse con la conexión.
func TestLaEsperaLargaDelHookSobreviveAlReadTimeoutDelServidor(t *testing.T) {
	d := nuevoDaemon(t, 30*time.Second, 300*time.Millisecond)
	d.pestana()
	for !d.p.HayUI() {
		time.Sleep(5 * time.Millisecond)
	}
	c := d.hook(escribirS1)
	pd := d.pendiente()
	time.Sleep(900 * time.Millisecond) // el triple del ReadTimeout
	if ps := d.p.Estado(app.FiltroPermisos{}).Pendientes; len(ps) != 1 {
		t.Fatalf("el pedido se perdió con la conexión: %+v", ps)
	}
	d.do("POST", "/api/permisos/"+pd.ID+"/decision", `{"decision":"aprobar"}`)
	if r := espera(t, c, 2*time.Second); r.Decision != "allow" {
		t.Fatalf("la decisión tardía llegó al hook: %+v", r)
	}
}

// Si el agente cierra el hook (la persona contestó en su terminal), el pedido desaparece.
func TestSiElHookSeCierraElPedidoDesaparece(t *testing.T) {
	d := nuevoDaemon(t, 30*time.Second, 0)
	d.pestana()
	for !d.p.HayUI() {
		time.Sleep(5 * time.Millisecond)
	}
	ctx, cancelar := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, "POST", d.srv.URL+"/hooks/permiso", strings.NewReader(escribirS1))
	hecho := make(chan struct{})
	go func() { _, _ = http.DefaultClient.Do(req); close(hecho) }()
	d.pendiente()
	cancelar()
	<-hecho
	limite := time.Now().Add(3 * time.Second)
	for len(d.p.Estado(app.FiltroPermisos{}).Pendientes) > 0 && time.Now().Before(limite) {
		time.Sleep(10 * time.Millisecond)
	}
	if ps := d.p.Estado(app.FiltroPermisos{}).Pendientes; len(ps) != 0 {
		t.Fatalf("el pedido sigue pendiente aunque nadie lo espera: %+v", ps)
	}
}

func TestLaDecisionEsDeUnaPersonaYValida(t *testing.T) {
	d := nuevoDaemon(t, 30*time.Second, 0)
	d.pestana()
	for !d.p.HayUI() {
		time.Sleep(5 * time.Millisecond)
	}
	c := d.hook(escribirS1)
	pd := d.pendiente()
	url := "/api/permisos/" + pd.ID + "/decision"
	if code, _ := d.do("POST", url, `{"decision":"aprobar"}`, "X-Amnesia-Autor", "agente:s1:ana"); code != http.StatusForbidden {
		t.Fatalf("un agente no decide permisos: %d", code)
	}
	if code, _ := d.do("DELETE", "/api/permisos/reglas/x", "", "X-Amnesia-Autor", "agente:s1:ana"); code != http.StatusForbidden {
		t.Fatalf("un agente no gestiona reglas: %d", code)
	}
	if code, _ := d.do("POST", url, `{`); code != http.StatusBadRequest {
		t.Fatalf("cuerpo roto: %d", code)
	}
	if code, _ := d.do("POST", url, `{"decision":"allow"}`); code != http.StatusBadRequest {
		t.Fatalf("decisión inválida: %d", code)
	}
	if code, _ := d.do("POST", "/api/permisos/inexistente/decision", `{"decision":"aprobar"}`); code != http.StatusNotFound {
		t.Fatalf("permiso inexistente: %d", code)
	}
	select {
	case r := <-c:
		t.Fatalf("nada de eso decide: %+v", r)
	case <-time.After(100 * time.Millisecond):
	}
	if code, _ := d.do("POST", url, `{"decision":"rechazar"}`, "X-Amnesia-Autor", "persona:ana"); code != 200 {
		t.Fatalf("una persona sí: %d", code)
	}
	if r := espera(t, c, time.Second); r.Decision != "deny" {
		t.Fatalf("%+v", r)
	}
	if code, _ := d.do("POST", url, `{"decision":"aprobar"}`); code != http.StatusNotFound {
		t.Fatalf("decidir dos veces: %d", code)
	}
}

func TestQuitarUnaReglaPorHTTP(t *testing.T) {
	d := nuevoDaemon(t, 30*time.Second, 0)
	d.pestana()
	for !d.p.HayUI() {
		time.Sleep(5 * time.Millisecond)
	}
	c := d.hook(escribirS1)
	d.do("POST", "/api/permisos/"+d.pendiente().ID+"/decision", `{"decision":"siempre"}`)
	espera(t, c, time.Second)
	var v app.VistaPermisos
	_, b := d.do("GET", "/api/permisos?workspace=acme&terminal=term-s1", "")
	if json.Unmarshal([]byte(b), &v) != nil || len(v.Reglas) != 1 {
		t.Fatalf("la regla se ve filtrando por workspace y terminal: %s", b)
	}
	_, b = d.do("GET", "/api/permisos?workspace=otro", "")
	if json.Unmarshal([]byte(b), &v) != nil || len(v.Reglas) != 0 || v.Reglas == nil {
		t.Fatalf("otro workspace no la ve (lista vacía, no null): %s", b)
	}
	_, b = d.do("GET", "/api/permisos", "")
	var todo app.VistaPermisos
	_ = json.Unmarshal([]byte(b), &todo)
	if code, _ := d.do("DELETE", "/api/permisos/reglas/"+todo.Reglas[0].ID, ""); code != 200 {
		t.Fatalf("quitar la regla: %d", code)
	}
	if code, _ := d.do("DELETE", "/api/permisos/reglas/"+todo.Reglas[0].ID, ""); code != http.StatusNotFound {
		t.Fatalf("quitarla otra vez: %d", code)
	}
}

func TestElHookRechazaCuerpoInvalidoYSesionAjena(t *testing.T) {
	d := nuevoDaemon(t, 30*time.Second, 0)
	d.pestana()
	for !d.p.HayUI() {
		time.Sleep(5 * time.Millisecond)
	}
	if code, _ := d.do("POST", "/hooks/permiso", `{`); code != http.StatusBadRequest {
		t.Fatalf("cuerpo roto: %d", code)
	}
	if r := espera(t, d.hook(`{"sesion":"ajena","herramienta":"Bash","entrada":{"command":"ls"}}`), time.Second); !r.Vacio() {
		t.Fatalf("una sesión que no es de este daemon no recibe decisión: %+v", r)
	}
}

// La confirmación de «dar contexto a <host>» (pregunta de la terminal desde un ssh) viaja por
// la misma API que los permisos: aparece como pendiente con su tipo y su destino y la
// decide una persona; un agente no puede aprobársela.
func TestConfirmacionDeContextoRemotoPorLaAPI(t *testing.T) {
	d := nuevoDaemon(t, time.Minute, 0)
	if d.p.AutorizarContextoRemoto(app.ContextoRemoto{Terminal: "term-1", Workspace: "acme", Programa: "ssh", Destino: "qa-server", Detalle: "dar contexto a qa-server"}) {
		t.Fatal("autorizó sin confirmación")
	}
	p := d.pendiente()
	if p.Tipo != app.TipoContexto || p.Destino != "qa-server" || p.Terminal != "term-1" {
		t.Fatalf("pendiente: %+v", p)
	}
	if code, _ := d.do("POST", "/api/permisos/"+p.ID+"/decision", `{"decision":"siempre"}`, "X-Amnesia-Autor", "agente:claude"); code != http.StatusForbidden {
		t.Fatalf("un agente decidió: %d", code)
	}
	code, b := d.do("POST", "/api/permisos/"+p.ID+"/decision", `{"decision":"siempre"}`, "X-Amnesia-Autor", "persona:ana")
	var r permisosapi.RespuestaDecision
	if code != http.StatusOK || json.Unmarshal([]byte(b), &r) != nil || !r.OK || !r.Regla {
		t.Fatalf("decisión: %d %s", code, b)
	}
	var v app.VistaPermisos
	if code, b := d.do("GET", "/api/permisos", ""); code != 200 || json.Unmarshal([]byte(b), &v) != nil || len(v.Pendientes) != 0 || len(v.Reglas) != 1 || v.Reglas[0].Destino != "qa-server" {
		t.Fatalf("vista tras decidir: %d %s", code, b)
	}
	if !d.p.AutorizarContextoRemoto(app.ContextoRemoto{Terminal: "term-2", Programa: "ssh", Destino: "qa-server"}) {
		t.Fatal("tras «siempre» debía autorizar")
	}
	// La regla se quita por la API de reglas.
	if code, _ := d.do("DELETE", "/api/permisos/reglas/"+v.Reglas[0].ID, "", "X-Amnesia-Autor", "persona:ana"); code != 200 {
		t.Fatalf("quitar la regla: %d", code)
	}
	if d.p.AutorizarContextoRemoto(app.ContextoRemoto{Terminal: "term-2", Programa: "ssh", Destino: "qa-server"}) {
		t.Fatal("la regla quitada siguió valiendo")
	}
}
