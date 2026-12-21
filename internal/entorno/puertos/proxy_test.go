package puertos

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// app levanta una «app del entorno» en loopback y devuelve su puerto.
func app(t *testing.T, h http.Handler) int {
	t.Helper()
	s := httptest.NewServer(h)
	t.Cleanup(s.Close)
	return s.Listener.Addr().(*net.TCPAddr).Port
}

func destinos(m map[string]int) Destinos {
	return DestinosFunc(func(slug string) (int, bool) { p, ok := m[slug]; return p, ok })
}

// servir monta el proxy como lo hace el daemon (sin proteger) y da su dirección.
func servir(t *testing.T, p *Proxy, resto http.Handler) string {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if p.Atiende(r) {
			p.ServeHTTP(w, r)
			return
		}
		resto.ServeHTTP(w, r)
	}))
	t.Cleanup(s.Close)
	return s.Listener.Addr().String()
}

func pedir(t *testing.T, metodo, dir, ruta, host string, cab map[string]string, cuerpo string) (*http.Response, string) {
	t.Helper()
	req, err := http.NewRequest(metodo, "http://"+dir+ruta, strings.NewReader(cuerpo))
	if err != nil {
		t.Fatal(err)
	}
	if host != "" {
		req.Host = host
	}
	for k, v := range cab {
		req.Header.Set(k, v)
	}
	c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, string(b)
}

var propioDaemon = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
	w.WriteHeader(http.StatusTeapot) // «esto es el daemon»
})

func TestProxyPorHostLlegaALaApp(t *testing.T) {
	puerto := app(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Visto", r.Host+"|"+r.Method+"|"+r.URL.RequestURI())
		io.WriteString(w, "hola desde la app")
	}))
	dir := servir(t, &Proxy{Destinos: []Destinos{destinos(map[string]int{"x": puerto})}}, propioDaemon)

	resp, cuerpo := pedir(t, "GET", dir, "/pagina?a=1&b=%2F", "x.localhost", nil, "")
	if resp.StatusCode != 200 || cuerpo != "hola desde la app" {
		t.Fatalf("%d %q", resp.StatusCode, cuerpo)
	}
	if got := resp.Header.Get("X-Visto"); got != "x.localhost|GET|/pagina?a=1&b=%2F" {
		t.Fatalf("la app debía ver el host original y la ruta intacta: %q", got)
	}
	// Con puerto en el Host y mayúsculas.
	if resp, _ := pedir(t, "GET", dir, "/", "X.Localhost:9810", nil, ""); resp.StatusCode != 200 {
		t.Fatalf("host con puerto: %d", resp.StatusCode)
	}
}

func TestProxyHostAjenoOSinEntornoDa404(t *testing.T) {
	puerto := app(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "app") }))
	dir := servir(t, &Proxy{Destinos: []Destinos{destinos(map[string]int{"x": puerto})}}, propioDaemon)
	for _, host := range []string{"y.localhost", "a.b.localhost", "x_y.localhost", "-.localhost", "xx.localhost:80"} {
		resp, cuerpo := pedir(t, "GET", dir, "/", host, nil, "")
		if resp.StatusCode != 404 {
			t.Errorf("%s: %d %q, quería 404", host, resp.StatusCode, cuerpo)
		}
		if strings.Contains(cuerpo, "app") {
			t.Errorf("%s llegó a la app", host)
		}
	}
	// Sin destinos configurados todo es 404, también por prefijo.
	dir2 := servir(t, &Proxy{}, propioDaemon)
	for _, ruta := range []string{"/e/x/", "/e/x", "/e//", "/e/"} {
		if resp, _ := pedir(t, "GET", dir2, ruta, "127.0.0.1", nil, ""); resp.StatusCode != 404 {
			t.Errorf("%s: %d", ruta, resp.StatusCode)
		}
	}
}

func TestProxyNoTomaLaInterfazNiLosSlugsReservados(t *testing.T) {
	puerto := app(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "app") }))
	// Aunque un destino «conociera» amnesia, ni el host ni el prefijo se enrutan.
	dir := servir(t, &Proxy{Destinos: []Destinos{destinos(map[string]int{"amnesia": puerto, "localhost": puerto})}}, propioDaemon)
	for _, host := range []string{"amnesia.localhost", "amnesia.localhost:9810", "api.amnesia.localhost"} {
		if resp, _ := pedir(t, "GET", dir, "/", host, nil, ""); resp.StatusCode != http.StatusTeapot {
			t.Errorf("%s debía llegar al daemon, got %d", host, resp.StatusCode)
		}
	}
	for _, host := range []string{"localhost", "127.0.0.1:9810", "[::1]:9810"} {
		if resp, _ := pedir(t, "GET", dir, "/api/x", host, nil, ""); resp.StatusCode != http.StatusTeapot {
			t.Errorf("%s debía llegar al daemon, got %d", host, resp.StatusCode)
		}
	}
	if resp, _ := pedir(t, "GET", dir, "/e/amnesia/", "localhost", nil, ""); resp.StatusCode != 404 {
		t.Errorf("/e/amnesia/ debía dar 404, got %d", resp.StatusCode)
	}
}

func TestProxyPorPrefijo(t *testing.T) {
	puerto := app(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Ruta", r.URL.EscapedPath()+"?"+r.URL.RawQuery)
		w.Header().Set("X-Prefijo", r.Header.Get("X-Forwarded-Prefix"))
		io.WriteString(w, "ok:"+r.Method)
	}))
	dir := servir(t, &Proxy{Destinos: []Destinos{destinos(map[string]int{"nub-144": puerto})}}, propioDaemon)

	resp, cuerpo := pedir(t, "POST", dir, "/e/nub-144/api/a%20b/c?x=1", "127.0.0.1", nil, "{}")
	if resp.StatusCode != 200 || cuerpo != "ok:POST" {
		t.Fatalf("%d %q", resp.StatusCode, cuerpo)
	}
	if got := resp.Header.Get("X-Ruta"); got != "/api/a%20b/c?x=1" {
		t.Fatalf("la app debía ver la ruta sin el prefijo: %q", got)
	}
	if resp.Header.Get("X-Prefijo") != "/e/nub-144" {
		t.Fatalf("X-Forwarded-Prefix: %q", resp.Header.Get("X-Prefijo"))
	}
	// Raíz y mayúsculas.
	if _, c := pedir(t, "GET", dir, "/e/NUB-144/", "localhost", nil, ""); c != "ok:GET" {
		t.Fatalf("raíz: %q", c)
	}
	// Sin barra final: redirige conservando la consulta.
	resp, _ = pedir(t, "GET", dir, "/e/nub-144?q=1", "localhost", nil, "")
	if resp.StatusCode != http.StatusPermanentRedirect || resp.Header.Get("Location") != "/e/nub-144/?q=1" {
		t.Fatalf("%d %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	// Por prefijo, lo que no es de la app (otro daemon route) sigue su camino.
	if resp, _ := pedir(t, "GET", dir, "/otra", "localhost", nil, ""); resp.StatusCode != http.StatusTeapot {
		t.Fatalf("una ruta ajena al proxy debía seguir al daemon: %d", resp.StatusCode)
	}
}

func TestProxyNoSalePorElPuertoDeLaPeticion(t *testing.T) {
	// Nada de la petición elige el destino: ni cabeceras, ni la ruta, ni un host con puerto.
	secreto := app(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "SECRETO") }))
	permitido := app(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "permitido") }))
	dir := servir(t, &Proxy{Destinos: []Destinos{destinos(map[string]int{"x": permitido})}}, propioDaemon)
	cab := map[string]string{"X-Forwarded-Port": strconv.Itoa(secreto), "X-Forwarded-Host": "127.0.0.1:" + strconv.Itoa(secreto)}
	for _, h := range []string{"x.localhost", "x.localhost:" + strconv.Itoa(secreto)} {
		_, c := pedir(t, "GET", dir, "/", h, cab, "")
		if c != "permitido" {
			t.Fatalf("host %s: %q", h, c)
		}
	}
	_, c := pedir(t, "GET", dir, "/e/x/http://127.0.0.1:"+strconv.Itoa(secreto)+"/", "localhost", cab, "")
	if strings.Contains(c, "SECRETO") {
		t.Fatal("la ruta eligió el destino")
	}
}

func TestProxyDestinosPorOrdenYPuertosInvalidos(t *testing.T) {
	a := app(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "A") }))
	b := app(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "B") }))
	dir := servir(t, &Proxy{Destinos: []Destinos{
		nil,
		destinos(map[string]int{"x": a, "malo": 0, "grande": 70000}),
		destinos(map[string]int{"x": b, "y": b, "malo": b}),
	}}, propioDaemon)
	if _, c := pedir(t, "GET", dir, "/", "x.localhost", nil, ""); c != "A" {
		t.Fatalf("gana el primero que conoce el slug: %q", c)
	}
	if _, c := pedir(t, "GET", dir, "/", "y.localhost", nil, ""); c != "B" {
		t.Fatalf("y: %q", c)
	}
	// Un puerto inválido de un destino se ignora y se sigue con el siguiente.
	if _, c := pedir(t, "GET", dir, "/", "malo.localhost", nil, ""); c != "B" {
		t.Fatalf("malo: %q", c)
	}
	if resp, _ := pedir(t, "GET", dir, "/", "grande.localhost", nil, ""); resp.StatusCode != 404 {
		t.Fatalf("grande: %d", resp.StatusCode)
	}
}

func TestProxyAppCaidaDa502SinFiltrarNada(t *testing.T) {
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	puerto := l.Addr().(*net.TCPAddr).Port
	l.Close() // nadie escucha
	dir := servir(t, &Proxy{Destinos: []Destinos{destinos(map[string]int{"x": puerto})}}, propioDaemon)
	resp, cuerpo := pedir(t, "GET", dir, "/secreto?token=abc", "x.localhost", map[string]string{"Authorization": "Bearer zzz"}, "")
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("%d", resp.StatusCode)
	}
	if strings.Contains(cuerpo, "abc") || strings.Contains(cuerpo, "zzz") {
		t.Fatalf("la respuesta de error no debe repetir la petición: %q", cuerpo)
	}
}

func TestProxyLlegaAAppsQueSoloEscuchanEnIPv6(t *testing.T) {
	l, err := net.Listen("tcp6", "[::1]:0")
	if err != nil {
		t.Skip("sin IPv6 de loopback")
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "v6") })}
	go srv.Serve(l)
	t.Cleanup(func() { srv.Close() })
	dir := servir(t, &Proxy{Destinos: []Destinos{destinos(map[string]int{"x": l.Addr().(*net.TCPAddr).Port})}}, propioDaemon)
	if _, c := pedir(t, "GET", dir, "/", "x.localhost", nil, ""); c != "v6" {
		t.Fatalf("%q", c)
	}
}

func TestProxyReescribeRedirecciones(t *testing.T) {
	var puerto int
	puerto = app(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/rel":
			http.Redirect(w, r, "/destino?a=1", http.StatusFound)
		case "/abs":
			http.Redirect(w, r, "http://localhost:"+strconv.Itoa(puerto)+"/destino?a=2#f", http.StatusFound)
		case "/ip":
			http.Redirect(w, r, "http://127.0.0.1:"+strconv.Itoa(puerto)+"/destino", http.StatusFound)
		case "/fuera":
			http.Redirect(w, r, "https://ejemplo.org/x", http.StatusFound)
		case "/otro-puerto":
			http.Redirect(w, r, "http://localhost:1/x", http.StatusFound)
		case "/esc":
			w.Header().Set("Location", "/a%2Fb/c")
			w.WriteHeader(http.StatusFound)
		case "/hijo":
			http.Redirect(w, r, "hermano", http.StatusFound)
		}
	}))
	dir := servir(t, &Proxy{Destinos: []Destinos{destinos(map[string]int{"x": puerto})}}, propioDaemon)
	loc := func(host, ruta string) string {
		resp, _ := pedir(t, "GET", dir, ruta, host, nil, "")
		return resp.Header.Get("Location")
	}
	// Por host: la app redirige a su puerto interno y el navegador se queda en el proxy.
	for _, c := range []struct{ ruta, quiere string }{
		{"/rel", "/destino?a=1"},
		{"/abs", "/destino?a=2#f"},
		{"/ip", "/destino"},
		{"/fuera", "https://ejemplo.org/x"},
		{"/otro-puerto", "http://localhost:1/x"},
	} {
		if got := loc("x.localhost", c.ruta); got != c.quiere {
			t.Errorf("host %s: %q, quería %q", c.ruta, got, c.quiere)
		}
	}
	// Por prefijo, las rutas absolutas ganan /e/x.
	for _, c := range []struct{ ruta, quiere string }{
		{"/e/x/rel", "/e/x/destino?a=1"},
		{"/e/x/abs", "/e/x/destino?a=2#f"},
		{"/e/x/fuera", "https://ejemplo.org/x"},
		{"/e/x/esc", "/e/x/a%2Fb/c"},
		{"/e/x/hijo", "/e/x/hermano"}, // http.Redirect ya la hizo absoluta
	} {
		if got := loc("localhost", c.ruta); got != c.quiere {
			t.Errorf("prefijo %s: %q, quería %q", c.ruta, got, c.quiere)
		}
	}
}

func TestProxyConservaOrigenYCabeceras(t *testing.T) {
	puerto := app(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, r.Header.Get("Origin")+"|"+r.Header.Get("X-Forwarded-Host")+"|"+r.Header.Get("Cookie"))
	}))
	dir := servir(t, &Proxy{Destinos: []Destinos{destinos(map[string]int{"x": puerto})}}, propioDaemon)
	_, c := pedir(t, "POST", dir, "/", "x.localhost:9810", map[string]string{"Origin": "http://otra-app.localhost:3000", "Cookie": "s=1"}, "{}")
	if c != "http://otra-app.localhost:3000|x.localhost:9810|s=1" {
		t.Fatalf("la app decide sobre Origin; el proxy no lo toca: %q", c)
	}
}

func TestProxyWebSocketPorHostYPrefijo(t *testing.T) {
	puerto := app(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
		if err != nil {
			return
		}
		defer c.CloseNow()
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		for {
			tipo, b, err := c.Read(ctx)
			if err != nil {
				return
			}
			if c.Write(ctx, tipo, append([]byte(r.URL.Path+":"), b...)) != nil {
				return
			}
		}
	}))
	dir := servir(t, &Proxy{Destinos: []Destinos{destinos(map[string]int{"x": puerto})}}, propioDaemon)

	probar := func(ruta, host, quiere string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		u := url.URL{Scheme: "ws", Host: dir, Path: ruta}
		c, _, err := websocket.Dial(ctx, u.String(), &websocket.DialOptions{Host: host})
		if err != nil {
			t.Fatalf("%s: %v", ruta, err)
		}
		defer c.CloseNow()
		if err := c.Write(ctx, websocket.MessageText, []byte("ping")); err != nil {
			t.Fatal(err)
		}
		_, b, err := c.Read(ctx)
		if err != nil || string(b) != quiere {
			t.Fatalf("%s: %q %v, quería %q", ruta, b, err, quiere)
		}
	}
	probar("/hmr", "x.localhost", "/hmr:ping")
	probar("/e/x/hmr", "", "/hmr:ping")

	// Un WebSocket a un entorno que no existe no se abre.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if c, _, err := websocket.Dial(ctx, "ws://"+dir+"/hmr", &websocket.DialOptions{Host: "no.localhost"}); err == nil {
		c.CloseNow()
		t.Fatal("el WebSocket a un entorno inexistente debía fallar")
	}
}

func TestProxyStreamingNoSeBufferiza(t *testing.T) {
	puerto := app(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "data: uno\n\n")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	dir := servir(t, &Proxy{Destinos: []Destinos{destinos(map[string]int{"x": puerto})}}, propioDaemon)
	req, _ := http.NewRequest("GET", "http://"+dir+"/", nil)
	req.Host = "x.localhost"
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	resp, err := http.DefaultClient.Do(req.WithContext(ctx))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	buf := make([]byte, 11)
	if _, err := io.ReadFull(resp.Body, buf); err != nil || string(buf) != "data: uno\n\n" {
		t.Fatalf("el primer evento debía llegar sin esperar el final: %q %v", buf, err)
	}
}

func TestSlugValido(t *testing.T) {
	for _, s := range []string{"x", "nub-144", "a1", "0abc", strings.Repeat("a", 63)} {
		if !SlugValido(s) {
			t.Errorf("%q debía valer", s)
		}
	}
	for _, s := range []string{"", "-a", "a-", "A", "a.b", "a_b", "a b", "amnesia", "localhost", strings.Repeat("a", 64), "é"} {
		if SlugValido(s) {
			t.Errorf("%q no debía valer", s)
		}
	}
}

// Por prefijo la app comparte origen con el daemon: toda respuesta (la de la
// app, el 404, el 502 y la redirección) lleva el sandbox que la deja con origen
// opaco. Por host no hace falta: es otro origen.
func TestProxyPorPrefijoAislaElOrigen(t *testing.T) {
	puerto := app(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "default-src 'self'") // el de la app se conserva
		io.WriteString(w, "<h1>app</h1>")
	}))
	dir := servir(t, &Proxy{Destinos: []Destinos{destinos(map[string]int{"x": puerto, "caido": 1})}}, propioDaemon)

	for _, ruta := range []string{"/e/x/", "/e/x/pagina.html", "/e/x", "/e/nada/", "/e/caido/"} {
		resp, _ := pedir(t, "GET", dir, ruta, "127.0.0.1", nil, "")
		csp := strings.Join(resp.Header.Values("Content-Security-Policy"), "; ")
		if !strings.Contains(csp, "sandbox") || strings.Contains(csp, "allow-same-origin") {
			t.Errorf("%s (%d) sin sandbox o con allow-same-origin: %q", ruta, resp.StatusCode, csp)
		}
	}
	resp, _ := pedir(t, "GET", dir, "/e/x/", "127.0.0.1", nil, "")
	if !strings.Contains(strings.Join(resp.Header.Values("Content-Security-Policy"), ";"), "default-src 'self'") {
		t.Errorf("la CSP de la app debía conservarse: %v", resp.Header.Values("Content-Security-Policy"))
	}
	resp, _ = pedir(t, "GET", dir, "/", "x.localhost", nil, "")
	if resp.Header.Get("Content-Security-Policy") != "default-src 'self'" {
		t.Errorf("por host no se añade nada: %v", resp.Header.Values("Content-Security-Policy"))
	}
}

// Un prefijo o slug codificado no se recorta mal: se rechaza.
func TestProxyPrefijoCodificadoDa400(t *testing.T) {
	puerto := app(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "ruta:"+r.URL.EscapedPath())
	}))
	dir := servir(t, &Proxy{Destinos: []Destinos{destinos(map[string]int{"x": puerto})}}, propioDaemon)

	for _, ruta := range []string{"/%65/x/foo", "/e/%78/foo", "/%65/%78/foo", "/e%2Fx/foo"} {
		resp, cuerpo := pedir(t, "GET", dir, ruta, "127.0.0.1", nil, "")
		if resp.StatusCode == 200 {
			t.Errorf("%s llegó a la app: %q", ruta, cuerpo)
		}
	}
	// Lo literal sigue funcionando, con la ruta de la app codificada intacta.
	if resp, c := pedir(t, "GET", dir, "/e/x/a%2Fb/%65", "127.0.0.1", nil, ""); resp.StatusCode != 200 || c != "ruta:/a%2Fb/%65" {
		t.Errorf("%d %q", resp.StatusCode, c)
	}
}

// Los hosts_permitidos son del daemon aunque acaben en .localhost: la interfaz
// se sigue sirviendo ahí. Por prefijo se atienden igual.
func TestProxyNoTomaLosHostsPropios(t *testing.T) {
	puerto := app(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "app") }))
	dir := servir(t, &Proxy{
		Destinos:     []Destinos{destinos(map[string]int{"x": puerto, "mipc": puerto})},
		HostsPropios: []string{"MiPC.localhost"},
	}, propioDaemon)

	if resp, _ := pedir(t, "GET", dir, "/", "mipc.localhost:9810", nil, ""); resp.StatusCode != http.StatusTeapot {
		t.Fatalf("el host propio debía llegar al daemon, no al proxy: %d", resp.StatusCode)
	}
	if resp, c := pedir(t, "GET", dir, "/e/x/", "mipc.localhost", nil, ""); resp.StatusCode != 200 || c != "app" {
		t.Fatalf("el prefijo sigue siendo del proxy: %d %q", resp.StatusCode, c)
	}
	if resp, c := pedir(t, "GET", dir, "/", "x.localhost", nil, ""); resp.StatusCode != 200 || c != "app" {
		t.Fatalf("otros .localhost siguen siendo entornos: %d %q", resp.StatusCode, c)
	}
}

// Inspeccion falsa: anota lo que el proxy le pide.
type inspeccionFalsa struct {
	activa   bool
	webhooks []string // slug|nombre|ruta
	iniciada []string // slug|ruta
	capturas []*capturaFalsa
}

type capturaFalsa struct{ estado int }

func (c *capturaFalsa) Respuesta(r *http.Response) { c.estado = r.StatusCode }
func (c *capturaFalsa) Fallo(error)                { c.estado = -1 }

func (f *inspeccionFalsa) Iniciar(slug, ruta string, _ *http.Request) Captura {
	if !f.activa {
		return nil
	}
	f.iniciada = append(f.iniciada, slug+"|"+ruta)
	c := &capturaFalsa{}
	f.capturas = append(f.capturas, c)
	return c
}

func (f *inspeccionFalsa) Webhook(w http.ResponseWriter, _ *http.Request, slug, nombre, ruta string) {
	f.webhooks = append(f.webhooks, slug+"|"+nombre+"|"+ruta)
	io.WriteString(w, "recibido")
}

// Sin inspector, /_amnesia/webhooks/… es una ruta más de la app; con él, lo
// atiende amnesia (por host y por prefijo) solo si el entorno existe, y el
// proxy le pasa la ruta que ve la app y la respuesta de cada petición.
func TestProxyWebhooksEInspeccion(t *testing.T) {
	puerto := app(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "app:"+r.URL.RequestURI())
	}))
	dest := []Destinos{destinos(map[string]int{"x": puerto})}

	dir := servir(t, &Proxy{Destinos: dest}, propioDaemon)
	if _, cuerpo := pedir(t, "POST", dir, "/_amnesia/webhooks/a", "x.localhost", nil, ""); cuerpo != "app:/_amnesia/webhooks/a" {
		t.Fatalf("sin inspector, la ruta es de la app: %q", cuerpo)
	}

	f := &inspeccionFalsa{activa: true}
	dir = servir(t, &Proxy{Destinos: dest, Inspeccion: f}, propioDaemon)
	if _, cuerpo := pedir(t, "POST", dir, "/_amnesia/webhooks/stripe/x?y=1", "x.localhost", nil, "{}"); cuerpo != "recibido" {
		t.Fatalf("por host: %q", cuerpo)
	}
	if _, cuerpo := pedir(t, "POST", dir, "/e/x/_amnesia/webhooks/gh", "127.0.0.1", nil, "{}"); cuerpo != "recibido" {
		t.Fatalf("por prefijo: %q", cuerpo)
	}
	if _, cuerpo := pedir(t, "POST", dir, "/_amnesia/webhooks/a", "otro.localhost", nil, ""); strings.Contains(cuerpo, "recibido") {
		t.Fatalf("un entorno que no existe no recibe webhooks: %q", cuerpo)
	}
	if got := strings.Join(f.webhooks, ","); got != "x|stripe|/_amnesia/webhooks/stripe/x?y=1,x|gh|/_amnesia/webhooks/gh" {
		t.Fatalf("webhooks: %s", got)
	}

	// Lo demás pasa por Iniciar con la ruta que ve la app y la captura sigue la respuesta.
	pedir(t, "GET", dir, "/api/x?q=1", "x.localhost", nil, "")
	pedir(t, "GET", dir, "/e/x/api/y%20z?q=2", "127.0.0.1", nil, "")
	if got := strings.Join(f.iniciada, ","); got != "x|/api/x?q=1,x|/api/y%20z?q=2" {
		t.Fatalf("iniciadas: %s", got)
	}
	for _, c := range f.capturas {
		if c.estado != 200 {
			t.Fatalf("la captura recibe la respuesta: %+v", c)
		}
	}
	// Inactivo (Iniciar devuelve nil): todo sigue igual.
	f.activa = false
	if _, cuerpo := pedir(t, "GET", dir, "/z", "x.localhost", nil, ""); cuerpo != "app:/z" {
		t.Fatalf("%q", cuerpo)
	}
}
