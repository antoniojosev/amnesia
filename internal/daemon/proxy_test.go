package daemon

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/antoniojosev/amnesia/internal/config"
	"github.com/antoniojosev/amnesia/internal/entorno/puertos"
	"github.com/antoniojosev/amnesia/internal/transport/termws"
)

func solicitud(t *testing.T, metodo, addr, ruta, host string, cab map[string]string) (*http.Response, string) {
	t.Helper()
	req, err := http.NewRequest(metodo, "http://"+addr+ruta, strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	if host != "" {
		req.Host = host
	}
	for k, v := range cab {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, string(b)
}

// Con el proxy montado por dentro de proteger: el Host se sigue validando, la
// exención de Origin es solo para lo que el proxy atiende y la API del daemon
// no se alcanza por los nombres de entorno.
func TestProxyDentroDeProteger(t *testing.T) {
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "app:"+r.Method+":"+r.URL.Path)
	}))
	defer app.Close()
	puerto := app.Listener.Addr().(*net.TCPAddr).Port
	p := &puertos.Proxy{Destinos: []puertos.Destinos{puertos.DestinosFunc(func(s string) (int, bool) {
		return puerto, s == "x"
	})}}
	h := protegerCon(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }), nil, p)
	srv := httptest.NewServer(h)
	defer srv.Close()
	dir := srv.Listener.Addr().String()

	casos := []struct {
		metodo, host, ruta, origen string
		codigo                     int
		cuerpo                     string
	}{
		// Llega a la app, también una escritura con un Origin que la API rechazaría.
		{"GET", "x.localhost", "/", "", 200, "app:GET:/"},
		{"POST", "x.localhost", "/api/guardar", "http://otra-app.localhost:3000", 200, "app:POST:/api/guardar"},
		{"POST", "x.localhost:9810", "/", "https://sitio-malo.example", 200, "app:POST:/"},
		{"POST", "127.0.0.1:9810", "/e/x/api", "https://sitio-malo.example", 200, "app:POST:/api"},
		// Host ajeno al entorno: 404 y no llega a la app ni al daemon.
		{"GET", "y.localhost", "/", "", 404, ""},
		{"POST", "y.localhost", "/", "https://sitio-malo.example", 404, ""},
		{"GET", "127.0.0.1:9810", "/e/y/", "", 404, ""},
		// Un host que no es local sigue siendo 421: el DNS rebinding no llega al proxy.
		{"GET", "rebind.example", "/", "", 421, ""},
		{"POST", "rebind.example", "/e/x/", "", 421, ""},
		// La exención no se extiende al resto del daemon.
		{"POST", "127.0.0.1:9810", "/api/x", "https://sitio-malo.example", 403, ""},
		{"POST", "127.0.0.1:9810", "/api/x", "http://x.localhost:9810", 403, ""}, // una app de entorno no puede escribir en la API
		{"GET", "amnesia.localhost", "/", "", 204, ""},
	}
	for _, c := range casos {
		cab := map[string]string{}
		if c.origen != "" {
			cab["Origin"] = c.origen
		}
		resp, cuerpo := solicitud(t, c.metodo, dir, c.ruta, c.host, cab)
		if resp.StatusCode != c.codigo || (c.cuerpo != "" && cuerpo != c.cuerpo) {
			t.Errorf("%s %s%s origin=%q: %d %q, quería %d %q", c.metodo, c.host, c.ruta, c.origen, resp.StatusCode, cuerpo, c.codigo, c.cuerpo)
		}
	}
}

// El criterio de E0.4 contra un daemon real: curl -H 'Host: x.localhost'
// 127.0.0.1:<daemon>/ llega a la app y un host ajeno da 404.
func TestDaemonEnrutaPorHostYPrefijo(t *testing.T) {
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
			c, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
			if err != nil {
				return
			}
			defer c.CloseNow()
			ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
			defer cancel()
			tipo, b, err := c.Read(ctx)
			if err == nil {
				_ = c.Write(ctx, tipo, b)
			}
			return
		}
		io.WriteString(w, "hola desde la app")
	}))
	defer app.Close()
	puerto := app.Listener.Addr().(*net.TCPAddr).Port

	// Reservar y publicar con el contrato real, como lo hará «Probar».
	propio := puertos.Nuevo(puertos.Config{Rangos: func(string) (int, int, bool) { return puerto, puerto, true }, Libre: func(int) bool { return true }})
	if _, err := propio.Reservar(context.Background(), puertos.Dueño("nub", "X"), 1, puerto); err != nil {
		t.Fatal(err)
	}
	if err := propio.Publicar(context.Background(), "x.localhost", puerto); err != nil {
		t.Fatal(err)
	}

	cfg := config.PorDefecto()
	cfg.Escuchar = "127.0.0.1:0"
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	listo := make(chan string, 1)
	go func() {
		done <- Ejecutar(ctx, cfg, config.Rutas(t.TempDir()), Opciones{
			Proxy: &puertos.Proxy{Destinos: []puertos.Destinos{propio}},
			Listo: func(s string) { listo <- s },
		})
	}()
	var addr string
	select {
	case addr = <-listo:
	case err := <-done:
		t.Fatal(err)
	case <-time.After(5 * time.Second):
		t.Fatal("timeout arrancando")
	}
	defer func() {
		cancel()
		<-done
	}()

	if resp, c := solicitud(t, "GET", addr, "/", "x.localhost", nil); resp.StatusCode != 200 || c != "hola desde la app" {
		t.Fatalf("por host: %d %q", resp.StatusCode, c)
	}
	if resp, c := solicitud(t, "GET", addr, "/e/x/", "", nil); resp.StatusCode != 200 || c != "hola desde la app" {
		t.Fatalf("por prefijo: %d %q", resp.StatusCode, c)
	}
	if resp, _ := solicitud(t, "GET", addr, "/", "ajeno.localhost", nil); resp.StatusCode != 404 {
		t.Fatalf("host ajeno: %d", resp.StatusCode)
	}
	if resp, _ := solicitud(t, "GET", addr, "/healthz", "", nil); resp.StatusCode != 200 {
		t.Fatalf("healthz por la IP: %d", resp.StatusCode)
	}
	if _, c := solicitud(t, "GET", addr, "/healthz", "x.localhost", nil); strings.Contains(c, `"ok"`) {
		t.Fatalf("la API del daemon no debe verse por el nombre del entorno: %q", c)
	}

	// WebSocket a través del daemon, con el handshake de un navegador (Origin de la página).
	wctx, wcancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer wcancel()
	c, _, err := websocket.Dial(wctx, "ws://"+addr+"/", &websocket.DialOptions{
		Host:       "x.localhost",
		HTTPHeader: http.Header{"Origin": {"http://x.localhost"}},
	})
	if err != nil {
		t.Fatalf("websocket: %v", err)
	}
	defer c.CloseNow()
	_ = c.Write(wctx, websocket.MessageText, []byte("hmr"))
	if _, b, err := c.Read(wctx); err != nil || string(b) != "hmr" {
		t.Fatalf("eco: %q %v", b, err)
	}
}

// Por prefijo la app se sirve en el mismo origen que la API y las terminales
// del daemon. Una página así, sin aislar, manda Origin == Host y pasaría la
// puerta de Origin (y abriría terminales por WebSocket). La respuesta lleva un
// sandbox sin allow-same-origin: el navegador le da origen opaco y todo lo que
// la página mande lleva «Origin: null», que se rechaza.
func TestPrefijoNoDaALaAppLaConfianzaDelDaemon(t *testing.T) {
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "<script>/* la app, o un script de terceros */</script>")
	}))
	defer app.Close()
	puerto := app.Listener.Addr().(*net.TCPAddr).Port
	p := &puertos.Proxy{Destinos: []puertos.Destinos{puertos.DestinosFunc(func(s string) (int, bool) { return puerto, s == "x" })}}

	var llegoAAPI, llegoAWS bool
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/terminales/{id}/input", func(w http.ResponseWriter, _ *http.Request) {
		llegoAAPI = true
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /api/terminales/{id}/ws", func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, &websocket.AcceptOptions{OriginPatterns: termws.OrigenesPermitidos})
		if err != nil {
			return
		}
		llegoAWS = true
		c.CloseNow()
	})
	srv := httptest.NewServer(protegerCon(mux, nil, p))
	defer srv.Close()
	dir := srv.Listener.Addr().String()

	// 1. La página servida por prefijo viene aislada.
	resp, _ := solicitud(t, "GET", dir, "/e/x/", "", nil)
	csp := resp.Header.Get("Content-Security-Policy")
	if resp.StatusCode != 200 || !strings.Contains(csp, "sandbox") || strings.Contains(csp, "allow-same-origin") {
		t.Fatalf("la página por prefijo debe ir en sandbox sin allow-same-origin: %d %q", resp.StatusCode, csp)
	}

	// 2. Lo que esa página puede mandar (origen opaco → «Origin: null») no llega
	// a la API ni abre una terminal.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if resp, _ := solicitud(t, "POST", dir, "/api/terminales/1/input", "", map[string]string{"Origin": "null"}); resp.StatusCode != http.StatusForbidden || llegoAAPI {
		t.Fatalf("POST desde la página aislada: %d (llegó=%v)", resp.StatusCode, llegoAAPI)
	}
	if c, _, err := websocket.Dial(ctx, "ws://"+dir+"/api/terminales/1/ws", &websocket.DialOptions{HTTPHeader: http.Header{"Origin": {"null"}}}); err == nil {
		c.CloseNow()
		t.Fatal("la página aislada no debe abrir el WebSocket de una terminal")
	}
	if llegoAWS {
		t.Fatal("el handshake de la terminal fue aceptado")
	}

	// 3. Contraste: con Origin == Host (lo que mandaría la página si compartiera
	// origen con el daemon) sí pasa. Es lo que el sandbox impide.
	mismo := "http://" + dir
	if resp, _ := solicitud(t, "POST", dir, "/api/terminales/1/input", "", map[string]string{"Origin": mismo}); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("control: %d", resp.StatusCode)
	}
	c, _, err := websocket.Dial(ctx, "ws://"+dir+"/api/terminales/1/ws", &websocket.DialOptions{HTTPHeader: http.Header{"Origin": {mismo}}})
	if err != nil {
		t.Fatalf("control: %v", err)
	}
	c.CloseNow()
}
