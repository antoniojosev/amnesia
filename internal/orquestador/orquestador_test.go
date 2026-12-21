package orquestador_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/antoniojosev/amnesia/internal/agente"
	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/hub"
	"github.com/antoniojosev/amnesia/internal/orquestador"
	"github.com/antoniojosev/amnesia/internal/peers"
	"github.com/antoniojosev/amnesia/internal/transport/httpapi"
	"github.com/antoniojosev/amnesia/internal/transport/orqapi"
	"github.com/antoniojosev/amnesia/internal/transport/trabajoapi"
)

// daemonFalso monta healthz + API del hub + sesiones/ws como un daemon real.
type daemonFalso struct {
	srv *httptest.Server
	svc *app.Servicio
	reg *agente.Registro
}

// ws nil = daemon antiguo sin /api/workspaces (404).
func nuevoDaemon(t *testing.T, host string, ws []trabajoapi.WorkspaceDTO) *daemonFalso {
	t.Helper()
	st := hub.NewMemStore()
	h, err := hub.Abrir(context.Background(), st)
	if err != nil {
		t.Fatal(err)
	}
	d := &daemonFalso{svc: app.NuevoServicio(h), reg: agente.NuevoRegistro()}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"ok": true, "host": host, "version": "test"})
	})
	httpapi.Registrar(mux, httpapi.Dependencias{
		Servicio: d.svc, Hub: h, Persona: "olga",
		Tableros: func() []string { ids, _ := st.Tableros(context.Background()); return ids },
	})
	mux.HandleFunc("GET /api/sesiones/ws", func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		ctx := c.CloseRead(r.Context())
		ch, cancel := d.reg.Suscribir()
		defer cancel()
		b, _ := json.Marshal(map[string]any{"tipo": "snapshot", "sesiones": d.reg.Listar()})
		c.Write(ctx, websocket.MessageText, b)
		for {
			select {
			case <-ctx.Done():
				return
			case x := <-ch:
				b, _ := json.Marshal(map[string]any{"tipo": "cambio", "cambio": x})
				c.Write(ctx, websocket.MessageText, b)
			}
		}
	})
	if ws != nil {
		mux.HandleFunc("GET /api/workspaces", func(w http.ResponseWriter, _ *http.Request) { json.NewEncoder(w).Encode(ws) })
	}
	d.srv = httptest.NewServer(mux)
	t.Cleanup(d.srv.Close)
	return d
}

var olga = domain.Autor{Tipo: domain.AutorPersona, ID: "olga"}

func esperar(t *testing.T, que string, f func() bool) {
	t.Helper()
	fin := time.Now().Add(5 * time.Second)
	for !f() {
		if time.Now().After(fin) {
			t.Fatalf("timeout esperando: %s", que)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func host(o *orquestador.Orquestador, nombre string) (orquestador.Host, bool) {
	for _, h := range o.Hosts() {
		if h.Host == nombre {
			return h, true
		}
	}
	return orquestador.Host{}, false
}

func TestOrquestadorSigueHostsYCaeEnGris(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	personal := nuevoDaemon(t, "ubuntu-24.04", nil) // daemon antiguo: 404 en /api/workspaces
	empresa := nuevoDaemon(t, "ubuntu-trabajo", []trabajoapi.WorkspaceDTO{{Nombre: "nimbo", Host: "ubuntu-trabajo", Raiz: "/r", Repos: []string{"api"}, Tablero: "nub", Prefijo: "NUB"}})
	if _, err := empresa.svc.NuevoTablero(ctx, "nub", "NUB", "Nimbo", []string{"olga"}, olga); err != nil {
		t.Fatal(err)
	}
	if _, err := empresa.svc.CrearTarjeta(ctx, "nub", olga, app.NuevaTarjeta{Titulo: "uno"}); err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	ahora := time.Now()
	anuncioEmp := peers.Anuncio{Host: "ubuntu-trabajo", URL: empresa.srv.URL, Distro: "Ubuntu-Trabajo", Latido: ahora}
	if err := peers.Escribir(dir, anuncioEmp); err != nil {
		t.Fatal(err)
	}
	o := &orquestador.Orquestador{
		Dir:    dir,
		Propio: peers.Anuncio{Host: "ubuntu-24.04", URL: personal.srv.URL},
		Reloj:  func() time.Time { return ahora }, CadaDescubrir: 50 * time.Millisecond, Reintento: 50 * time.Millisecond, CadaSalud: 100 * time.Millisecond,
	}
	go o.Correr(ctx)

	esperar(t, "foto de empresa con 1 tarjeta", func() bool {
		h, ok := host(o, "ubuntu-trabajo")
		return ok && h.Estado == orquestador.Despierto && len(h.Tableros) == 1 && len(h.Tableros[0].Tarjetas) == 1
	})
	if h, _ := host(o, "ubuntu-24.04"); !h.Propio {
		t.Error("el host propio no está marcado")
	}
	if h, _ := host(o, "ubuntu-trabajo"); len(h.Workspaces) != 1 || h.Workspaces[0].Nombre != "nimbo" || h.Workspaces[0].Tablero != "nub" {
		t.Errorf("workspaces de empresa: %+v", h.Workspaces)
	}
	esperar(t, "host propio despierto", func() bool { h, _ := host(o, "ubuntu-24.04"); return h.Estado == orquestador.Despierto })
	if h, _ := host(o, "ubuntu-24.04"); h.Workspaces == nil || len(h.Workspaces) != 0 {
		t.Errorf("un 404 en /api/workspaces debe quedar como lista vacía: %#v", h.Workspaces)
	}

	// Un evento en el hub remoto llega por la suscripción y refresca la caché.
	if _, err := empresa.svc.CrearTarjeta(ctx, "nub", olga, app.NuevaTarjeta{Titulo: "dos"}); err != nil {
		t.Fatal(err)
	}
	esperar(t, "tarjeta nueva en caché", func() bool {
		h, _ := host(o, "ubuntu-trabajo")
		return len(h.Tableros) >= 1 && len(h.Tableros[0].Tarjetas) == 2
	})
	// Un tablero nuevo aparece al releer la lista (CadaSalud).
	if _, err := empresa.svc.NuevoTablero(ctx, "ops", "OPS", "Ops", []string{"olga"}, olga); err != nil {
		t.Fatal(err)
	}
	esperar(t, "tablero nuevo en caché", func() bool {
		h, _ := host(o, "ubuntu-trabajo")
		return len(h.Tableros) == 2
	})

	// Sesiones del agente: snapshot + cambios, sin el último mensaje.
	empresa.reg.Registrar(agente.Sesion{ID: "s1", Tablero: "nub", Tarjeta: "NUB-001", UltimoMsg: "secreto"})
	empresa.reg.Actualizar("s1", func(s *agente.Sesion) { s.Estado = agente.TeNecesita; s.Motivo = "permiso" })
	esperar(t, "sesión te-necesita", func() bool {
		h, _ := host(o, "ubuntu-trabajo")
		return len(h.Sesiones) == 1 && h.Sesiones[0].Estado == agente.TeNecesita
	})
	if h, _ := host(o, "ubuntu-trabajo"); h.Sesiones[0].UltimoMsg != "" {
		t.Error("la caché guarda el último mensaje del agente")
	}
	m := orqapi.ArmarMesa(o.Hosts(), ahora)
	if len(m.TeNecesitan) != 1 || m.TeNecesitan[0].Tarjeta.ID != "NUB-001" || m.TeNecesitan[0].Gris {
		t.Fatalf("mesa: %+v", m.TeNecesitan)
	}

	// Se apaga: con latido fresco es "inaccesible" y conserva la foto.
	empresa.srv.CloseClientConnections()
	empresa.srv.Close()
	esperar(t, "inaccesible", func() bool {
		h, _ := host(o, "ubuntu-trabajo")
		return h.Estado == orquestador.Inaccesible
	})
	// Con el anuncio "apagado" pasa a dormido; la foto sigue, en gris.
	anuncioEmp.Apagado = true
	peers.Escribir(dir, anuncioEmp)
	esperar(t, "dormido", func() bool {
		h, _ := host(o, "ubuntu-trabajo")
		return h.Estado == orquestador.Dormido
	})
	h, _ := host(o, "ubuntu-trabajo")
	if len(h.Tableros) != 2 || len(h.Tableros[0].Tarjetas) != 2 || h.Visto.IsZero() {
		t.Fatalf("la foto se perdió: %+v", h)
	}
	m = orqapi.ArmarMesa(o.Hosts(), ahora.Add(12*time.Minute))
	if len(m.TeNecesitan) != 1 || !m.TeNecesitan[0].Gris {
		t.Fatalf("mesa en gris: %+v", m.TeNecesitan)
	}
	for _, hr := range m.Hosts {
		if hr.Host == "ubuntu-trabajo" && hr.VistoHace != "hace 12 min" {
			t.Errorf("visto_hace = %q", hr.VistoHace)
		}
	}
}

func TestProxyHTTPYWebSocket(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	empresa := nuevoDaemon(t, "ubuntu-trabajo", nil)
	empresa.svc.NuevoTablero(ctx, "nub", "NUB", "Nimbo", []string{"olga"}, olga)
	dir := t.TempDir()
	peers.Escribir(dir, peers.Anuncio{Host: "ubuntu-trabajo", URL: empresa.srv.URL, Latido: time.Now()})
	o := &orquestador.Orquestador{Dir: dir, Propio: peers.Anuncio{Host: "yo", URL: "http://127.0.0.1:1"}, CadaDescubrir: 50 * time.Millisecond}
	go o.Correr(ctx)
	mux := http.NewServeMux()
	orqapi.Registrar(mux, o, nil, nil)
	front := httptest.NewServer(mux)
	defer front.Close()
	esperar(t, "host descubierto", func() bool { _, ok := o.Anuncio("ubuntu-trabajo"); return ok })

	res, err := http.Get(front.URL + "/h/ubuntu-trabajo/api/tableros")
	if err != nil {
		t.Fatal(err)
	}
	var ts []httpapi.TableroResumen
	json.NewDecoder(res.Body).Decode(&ts)
	res.Body.Close()
	if len(ts) != 1 || ts[0].ID != "nub" {
		t.Fatalf("tableros por proxy: %+v", ts)
	}
	if r, _ := http.Get(front.URL + "/h/nadie/api/tableros"); r.StatusCode != http.StatusNotFound {
		t.Errorf("host desconocido: %d", r.StatusCode)
	}

	// WebSocket del hub a través del proxy, con la query intacta.
	c, _, err := websocket.Dial(ctx, "ws"+front.URL[4:]+"/h/ubuntu-trabajo/api/tableros/nub/ws?desde=0", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	rctx, rc := context.WithTimeout(ctx, 3*time.Second)
	defer rc()
	_, b, err := c.Read(rctx)
	if err != nil {
		t.Fatal(err)
	}
	var ev domain.Evento
	json.Unmarshal(b, &ev)
	if ev.Tipo != domain.EvTableroCreado {
		t.Fatalf("primer evento por proxy: %s", ev.Tipo)
	}
}

// Una distro con la config antigua escucha en el 9810 del orquestador y su anuncio
// apunta a él: seguirla o hacerle de proxy mostraría los datos del orquestador con
// el nombre de la distro. Se ignora, se marca inaccesible con el arreglo y /h/<host>
// no cruza al daemon propio.
func TestUnAnuncioConLaDireccionDelOrquestadorNoSeSigueNiSeHaceProxy(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	propio := nuevoDaemon(t, "win-pc", nil)
	sano := nuevoDaemon(t, "ubuntu", nil)
	dir := t.TempDir()
	for _, a := range []peers.Anuncio{
		{Host: "debian", URL: propio.srv.URL, Distro: "Debian", Latido: time.Now()}, // la dirección del orquestador
		{Host: "ubuntu", URL: sano.srv.URL, Distro: "Ubuntu", Latido: time.Now()},
	} {
		if err := peers.Escribir(dir, a); err != nil {
			t.Fatal(err)
		}
	}
	o := &orquestador.Orquestador{Dir: dir, Propio: peers.Anuncio{Host: "win-pc", URL: propio.srv.URL}, CadaDescubrir: 20 * time.Millisecond, Reintento: 20 * time.Millisecond, CadaSalud: 50 * time.Millisecond}
	go o.Correr(ctx)
	mux := http.NewServeMux()
	orqapi.Registrar(mux, o, nil, nil)
	front := httptest.NewServer(mux)
	defer front.Close()

	esperar(t, "el anuncio ajeno queda marcado", func() bool { return o.Conflicto("debian") != "" })
	esperar(t, "la distro sana se sigue", func() bool { h, _ := host(o, "ubuntu"); return h.Estado == orquestador.Despierto })
	esperar(t, "el propio despierto", func() bool { h, _ := host(o, "win-pc"); return h.Estado == orquestador.Despierto })
	h, ok := host(o, "debian")
	if !ok || h.Estado != orquestador.Inaccesible || !strings.Contains(h.Error, "listen") || len(h.Tableros) != 0 {
		t.Fatalf("la distro en conflicto debe verse inaccesible con el arreglo: %+v", h)
	}
	if o.Conflicto("ubuntu") != "" || o.Conflicto("win-pc") != "" || o.Conflicto("nadie") != "" {
		t.Error("solo el anuncio con la dirección del orquestador es un conflicto")
	}
	// El proxy no lo cruza: sin la comprobación, /h/debian/healthz respondería el healthz del orquestador.
	res, err := http.Get(front.URL + "/h/debian/healthz")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusBadGateway || strings.Contains(string(body), `"win-pc"`) || !strings.Contains(string(body), "listen") {
		t.Fatalf("proxy del anuncio en conflicto: %d %s", res.StatusCode, body)
	}
	if res, err := http.Get(front.URL + "/h/ubuntu/healthz"); err != nil || res.StatusCode != http.StatusOK {
		t.Fatalf("la distro sana debe pasar por el proxy: %v %v", res, err)
	}

	// Al arreglar la config (otro puerto) el host se sigue con normalidad.
	if err := peers.Escribir(dir, peers.Anuncio{Host: "debian", URL: sano.srv.URL, Distro: "Debian", Latido: time.Now()}); err != nil {
		t.Fatal(err)
	}
	esperar(t, "el conflicto se levanta", func() bool { return o.Conflicto("debian") == "" })
}

// Revisar relee ya los tableros (y workspaces) de un host seguido: un tablero
// creado en él se ve sin esperar a CadaSalud, que aquí es de una hora.
func TestRevisarVeUnTableroNuevoSinEsperarAlIntervalo(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	propio := nuevoDaemon(t, "win-pc", nil)
	distro := nuevoDaemon(t, "ubuntu", nil)
	dir := t.TempDir()
	if err := peers.Escribir(dir, peers.Anuncio{Host: "ubuntu", URL: distro.srv.URL, Distro: "Ubuntu", Latido: time.Now()}); err != nil {
		t.Fatal(err)
	}
	o := &orquestador.Orquestador{
		Dir: dir, Propio: peers.Anuncio{Host: "win-pc", URL: propio.srv.URL},
		CadaDescubrir: 50 * time.Millisecond, Reintento: 50 * time.Millisecond, CadaSalud: time.Hour,
	}
	go o.Correr(ctx)
	esperar(t, "ubuntu despierto", func() bool { h, ok := host(o, "ubuntu"); return ok && h.Estado == orquestador.Despierto })

	if _, err := distro.svc.NuevoTablero(ctx, "prb", "PRB", "Prueba", []string{"olga"}, olga); err != nil {
		t.Fatal(err)
	}
	o.Revisar("ubuntu")
	o.Revisar("ubuntu") // un segundo aviso seguido no bloquea
	o.Revisar("nadie")  // un host desconocido se ignora
	esperar(t, "el tablero nuevo en la foto", func() bool { h, _ := host(o, "ubuntu"); return len(h.Tableros) == 1 })
}
