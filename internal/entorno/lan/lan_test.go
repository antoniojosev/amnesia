package lan

import (
	"bytes"
	"errors"
	"fmt"
	"image/png"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// app es una app de loopback de mentira: responde lo que vio, para comprobar
// qué le llega y qué no.
type app struct {
	*httptest.Server
	mu     sync.Mutex
	vistos []*http.Request
}

func nuevaApp(t *testing.T) *app {
	t.Helper()
	a := &app{}
	a.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		a.vistos = append(a.vistos, r)
		a.mu.Unlock()
		switch r.URL.Path {
		case "/redirige":
			http.Redirect(w, r, "http://"+r.Host[:strings.Index(r.Host, ":")]+":"+puertoDe(a.Server)+"/destino", http.StatusFound)
		case "/propia":
			http.SetCookie(w, &http.Cookie{Name: "app", Value: "1"})
		}
		w.Header().Set("X-App", "si")
		b, _ := io.ReadAll(r.Body)
		fmt.Fprintf(w, "%s %s host=%s cookie=%q token=%q sesion=%q body=%s", r.Method, r.URL.RequestURI(), r.Host,
			r.Header.Get("Cookie"), r.Header.Get(CabeceraToken), r.Header.Get(CabeceraSesion), b)
	}))
	t.Cleanup(a.Close)
	return a
}

func puertoDe(s *httptest.Server) string { return fmt.Sprint(s.Listener.Addr().(*net.TCPAddr).Port) }

func (a *app) puerto() int { return a.Listener.Addr().(*net.TCPAddr).Port }

func (a *app) cantidad() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.vistos)
}

// gestorPrueba escucha en loopback (en la máquina de pruebas no hay por qué haber red local).
func gestorPrueba(t *testing.T) *Gestor {
	t.Helper()
	g := &Gestor{IP: func() (string, error) { return "127.0.0.1", nil }}
	t.Cleanup(g.Cerrar)
	return g
}

// sinRedirecciones evita que el cliente de pruebas siga redirecciones solo.
func sinRedirecciones() *http.Client {
	return &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func leer(t *testing.T, res *http.Response) string {
	t.Helper()
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return string(b)
}

func get(t *testing.T, c *http.Client, u string, cab map[string]string) (*http.Response, string) {
	t.Helper()
	req, _ := http.NewRequest("GET", u, nil)
	for k, v := range cab {
		req.Header.Set(k, v)
	}
	res, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return res, leer(t, res)
}

// Sin token, o con uno que no es, la red local responde 401 y la app no se entera.
func TestSinTokenEs401(t *testing.T) {
	a := nuevaApp(t)
	g := gestorPrueba(t)
	st, err := g.Exponer("per/PER-001", a.puerto())
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		nombre, ruta string
		cab          map[string]string
	}{
		{"sin nada", "/", nil},
		{"token inventado", "/?" + ParamToken + "=nada", nil},
		{"token vacío", "/?" + ParamToken + "=", nil},
		{"cabecera inventada", "/", map[string]string{CabeceraToken: "nada"}},
		{"sesión inventada", "/", map[string]string{CabeceraSesion: "nada"}},
		{"cookie inventada", "/", map[string]string{"Cookie": prefijoCookie + fmt.Sprint(st.Puerto) + "=nada"}},
		{"otra ruta", "/api/x?a=1", nil},
	} {
		res, cuerpo := get(t, http.DefaultClient, st.Direccion+c.ruta, c.cab)
		if res.StatusCode != http.StatusUnauthorized {
			t.Errorf("%s: %d %s, quería 401", c.nombre, res.StatusCode, cuerpo)
		}
		if res.Header.Get("X-App") != "" || res.Header.Get("Cache-Control") != "no-store" {
			t.Errorf("%s: el 401 es de amnesia, no de la app: %v", c.nombre, res.Header)
		}
	}
	// Tampoco las escrituras.
	res, err := http.Post(st.Direccion+"/api", "application/json", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	if res.StatusCode != 401 {
		t.Errorf("POST sin token: %d", res.StatusCode)
	}
	if a.cantidad() != 0 {
		t.Errorf("la app recibió %d peticiones sin token", a.cantidad())
	}
}

// El token vale una vez: la primera petición entra y abre una sesión; el mismo
// token otra vez, de quien sea, es 401.
func TestTokenDeUnSoloUso(t *testing.T) {
	a := nuevaApp(t)
	g := gestorPrueba(t)
	st, _ := g.Exponer("k", a.puerto())
	if !st.TokenPendiente || !strings.Contains(st.URL, ParamToken+"=") || !strings.HasPrefix(st.URL, st.Direccion+"/?") {
		t.Fatalf("estado inicial: %+v", st)
	}

	cli := sinRedirecciones()
	res, cuerpo := get(t, cli, st.URL+"&x=1", nil) // API: sin Accept html, se proxea directo
	if res.StatusCode != 200 || !strings.HasPrefix(cuerpo, "GET /?x=1 ") {
		t.Fatalf("primer uso: %d %q (la app no debe ver el token)", res.StatusCode, cuerpo)
	}
	sesion := res.Header.Get(CabeceraSesion)
	if sesion == "" || !strings.Contains(strings.Join(res.Header.Values("Set-Cookie"), ";"), prefijoCookie) {
		t.Fatalf("el primer uso debe dar la sesión: %v", res.Header)
	}
	if st2 := g.Estado("k"); st2.TokenPendiente || st2.URL != "" || st2.Sesiones != 1 {
		t.Errorf("tras gastarlo: %+v", st2)
	}

	// El mismo token, otra vez: 401.
	if res, _ := get(t, http.DefaultClient, st.URL, nil); res.StatusCode != 401 {
		t.Errorf("segundo uso del token: %d", res.StatusCode)
	}
	if res, _ := get(t, http.DefaultClient, st.Direccion+"/", map[string]string{CabeceraToken: strings.SplitN(st.URL, "=", 2)[1]}); res.StatusCode != 401 {
		t.Errorf("segundo uso del token por cabecera: %d", res.StatusCode)
	}

	// Con la sesión (cabecera), entra y la app no ve la sesión.
	res, cuerpo = get(t, http.DefaultClient, st.Direccion+"/datos", map[string]string{CabeceraSesion: sesion})
	if res.StatusCode != 200 || !strings.Contains(cuerpo, `sesion=""`) || !strings.Contains(cuerpo, `cookie=""`) {
		t.Errorf("con la sesión: %d %q", res.StatusCode, cuerpo)
	}
}

// Dos peticiones a la vez con el mismo token: solo una lo gasta.
func TestTokenSeGastaUnaVezEnCarrera(t *testing.T) {
	a := nuevaApp(t)
	g := gestorPrueba(t)
	st, _ := g.Exponer("k", a.puerto())
	var wg sync.WaitGroup
	var mu sync.Mutex
	ok := 0
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, err := http.Get(st.URL)
			if err != nil {
				return
			}
			res.Body.Close()
			if res.StatusCode == 200 {
				mu.Lock()
				ok++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if ok != 1 {
		t.Fatalf("%d peticiones gastaron el mismo token", ok)
	}
}

// Un navegador (Accept: text/html) que abre la URL del QR recibe la cookie y se
// le lleva a la misma página sin el token; después navega con la cookie.
func TestNavegadorQuedaConCookieYSinTokenEnLaUrl(t *testing.T) {
	a := nuevaApp(t)
	g := gestorPrueba(t)
	st, _ := g.Exponer("k", a.puerto())
	jar, _ := cookiejar.New(nil)
	cli := &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

	res, _ := get(t, cli, st.Direccion+"/pagina?a=1&"+ParamToken+"="+strings.SplitN(st.URL, "=", 2)[1]+"&b=2", map[string]string{"Accept": "text/html"})
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/pagina?a=1&b=2" {
		t.Fatalf("redirección: %d %q", res.StatusCode, res.Header.Get("Location"))
	}
	if a.cantidad() != 0 {
		t.Error("la redirección no debe llegar a la app")
	}
	res, cuerpo := get(t, cli, st.Direccion+"/pagina?a=1&b=2", map[string]string{"Accept": "text/html"})
	if res.StatusCode != 200 || !strings.Contains(cuerpo, "GET /pagina?a=1&b=2 ") {
		t.Fatalf("con la cookie: %d %q", res.StatusCode, cuerpo)
	}
	if strings.Contains(cuerpo, prefijoCookie) {
		t.Errorf("la cookie de amnesia no es de la app: %q", cuerpo)
	}
}

// La ruta de redirección no puede salir del sitio aunque la URL empiece con //.
func TestRedireccionNoSaleDelSitio(t *testing.T) {
	r := httptest.NewRequest("GET", "http://x//evil.example.com/p?"+ParamToken+"=t", nil)
	if got := rutaSinToken(r); got != "/evil.example.com/p" {
		t.Errorf("rutaSinToken = %q", got)
	}
}

// La sesión solo vale desde la IP que gastó el token.
func TestSesionSoloDesdeSuIP(t *testing.T) {
	a := nuevaApp(t)
	g := gestorPrueba(t)
	st, _ := g.Exponer("k", a.puerto())
	e := g.exp["k"]
	tok := strings.SplitN(st.URL, "=", 2)[1]

	pedir := func(ip, cabecera, valor, consulta string) int {
		r := httptest.NewRequest("GET", "/"+consulta, nil)
		r.RemoteAddr = ip + ":50000"
		if cabecera != "" {
			r.Header.Set(cabecera, valor)
		}
		w := httptest.NewRecorder()
		e.ServeHTTP(w, r)
		return w.Code
	}
	if c := pedir("192.168.1.20", CabeceraToken, tok, ""); c != 200 {
		t.Fatalf("el teléfono gasta el token: %d", c)
	}
	id := e.sesiones[0].id
	if c := pedir("192.168.1.20", CabeceraSesion, id, ""); c != 200 {
		t.Errorf("la sesión desde su IP: %d", c)
	}
	if c := pedir("192.168.1.99", CabeceraSesion, id, ""); c != 401 {
		t.Errorf("la sesión robada desde otra IP: %d", c)
	}
	if c := pedir("192.168.1.99", CabeceraToken, tok, ""); c != 401 {
		t.Errorf("el token gastado desde otra IP: %d", c)
	}
}

// Renovar da un token nuevo (el viejo sin gastar deja de valer), conserva las
// sesiones y no abre otro listener.
func TestRenovarToken(t *testing.T) {
	a := nuevaApp(t)
	g := gestorPrueba(t)
	st1, _ := g.Exponer("k", a.puerto())
	st2, err := g.Exponer("k", a.puerto())
	if err != nil {
		t.Fatal(err)
	}
	if st2.Puerto != st1.Puerto || st2.URL == st1.URL {
		t.Fatalf("renovar: mismo listener, otro token: %+v %+v", st1, st2)
	}
	if res, _ := get(t, http.DefaultClient, st1.URL, nil); res.StatusCode != 401 {
		t.Errorf("el token viejo sin gastar: %d", res.StatusCode)
	}
	res, _ := get(t, http.DefaultClient, st2.URL, nil)
	if res.StatusCode != 200 {
		t.Fatalf("el token nuevo: %d", res.StatusCode)
	}
	sesion := res.Header.Get(CabeceraSesion)
	st3, _ := g.Exponer("k", a.puerto()) // otro dispositivo
	if st3.Sesiones != 1 {
		t.Errorf("las sesiones se conservan: %+v", st3)
	}
	if res, _ := get(t, http.DefaultClient, st3.Direccion+"/", map[string]string{CabeceraSesion: sesion}); res.StatusCode != 200 {
		t.Errorf("la primera sesión sigue valiendo: %d", res.StatusCode)
	}
}

// Un token sin gastar caduca.
func TestTokenCaduca(t *testing.T) {
	a := nuevaApp(t)
	ahora := time.Date(2026, 10, 12, 10, 0, 0, 0, time.UTC)
	g := &Gestor{IP: func() (string, error) { return "127.0.0.1", nil }, TTLToken: 10 * time.Minute, Ahora: func() time.Time { return ahora }}
	defer g.Cerrar()
	st, _ := g.Exponer("k", a.puerto())
	if !st.TokenCaduca.Equal(ahora.Add(10 * time.Minute)) {
		t.Errorf("caduca: %v", st.TokenCaduca)
	}
	ahora = ahora.Add(10*time.Minute + time.Second)
	if res, _ := get(t, http.DefaultClient, st.URL, nil); res.StatusCode != 401 {
		t.Errorf("token caducado: %d", res.StatusCode)
	}
	if s := g.Estado("k"); s.TokenPendiente || s.URL != "" {
		t.Errorf("caducado no queda pendiente: %+v", s)
	}
	if _, err := g.QR("k"); !errors.Is(err, ErrTokenUsado) {
		t.Errorf("QR sin token: %v", err)
	}
	if st2, _ := g.Exponer("k", a.puerto()); !st2.TokenPendiente {
		t.Error("renovar da un token vigente")
	}
}

// Apagar cierra el listener: nadie llega, ni con sesión.
func TestApagarCierraElListener(t *testing.T) {
	a := nuevaApp(t)
	g := gestorPrueba(t)
	st, _ := g.Exponer("k", a.puerto())
	res, _ := get(t, http.DefaultClient, st.URL, nil)
	sesion := res.Header.Get(CabeceraSesion)

	g.Apagar("k")
	g.Apagar("k") // idempotente
	if s := g.Estado("k"); s.Activa {
		t.Errorf("apagado: %+v", s)
	}
	req, _ := http.NewRequest("GET", st.Direccion+"/", nil)
	req.Header.Set(CabeceraSesion, sesion)
	if _, err := (&http.Client{Timeout: 2 * time.Second}).Do(req); err == nil {
		t.Error("el listener sigue abierto")
	}
	if _, err := g.QR("k"); !errors.Is(err, ErrNoExpuesto) {
		t.Errorf("QR apagado: %v", err)
	}
}

// Cerrar apaga todo y no admite más.
func TestCerrar(t *testing.T) {
	a := nuevaApp(t)
	g := gestorPrueba(t)
	g.Exponer("a", a.puerto())
	g.Exponer("b", a.puerto())
	g.Cerrar()
	if g.Estado("a").Activa || g.Estado("b").Activa {
		t.Error("Cerrar apaga todo")
	}
	if _, err := g.Exponer("c", a.puerto()); !errors.Is(err, ErrCerrado) {
		t.Errorf("tras cerrar: %v", err)
	}
}

// Solo escucha en la IP pedida, nunca en todas las interfaces, y rechaza IPs que
// abrirían todas.
func TestEscuchaEnLaIPDada(t *testing.T) {
	a := nuevaApp(t)
	g := gestorPrueba(t)
	st, _ := g.Exponer("k", a.puerto())
	ln := g.exp["k"].ln.Addr().(*net.TCPAddr)
	if ln.IP.String() != "127.0.0.1" || st.IP != "127.0.0.1" || ln.Port != st.Puerto {
		t.Errorf("escucha en %v, estado %+v", ln, st)
	}
	for _, ip := range []string{"0.0.0.0", "::", "no es ip", ""} {
		g2 := &Gestor{IP: func() (string, error) { return ip, nil }}
		if _, err := g2.Exponer("k", a.puerto()); !errors.Is(err, ErrSinIP) {
			t.Errorf("IP %q: %v", ip, err)
		}
	}
	// Una IP pública (de un VPS, de una interfaz con IP de Internet) no es «red
	// local»: no se abre ningún listener.
	for _, ip := range []string{"8.8.8.8", "203.0.113.9", "1.1.1.1", "2001:4860:4860::8888"} {
		g2 := &Gestor{IP: func() (string, error) { return ip, nil }}
		if _, err := g2.Exponer("k", a.puerto()); !errors.Is(err, ErrIPNoLocal) {
			t.Errorf("IP pública %q: %v", ip, err)
		}
		if st := g2.Estado("k"); st.Activa {
			t.Errorf("IP pública %q: no debía quedar expuesto", ip)
		}
	}
	g3 := &Gestor{IP: func() (string, error) { return "", ErrSinIP }}
	if _, err := g3.Exponer("k", a.puerto()); !errors.Is(err, ErrSinIP) {
		t.Errorf("sin IP: %v", err)
	}
	for _, p := range []int{0, -1, 70000} {
		if _, err := g.Exponer("z", p); !errors.Is(err, ErrDestino) {
			t.Errorf("destino %d: %v", p, err)
		}
	}
}

// Lo que llega a la app: ruta, consulta, cuerpo y cabeceras propias; nada de
// token, sesión ni la cookie de amnesia; las cookies de la app pasan; las
// redirecciones a loopback quedan dentro.
func TestProxyHaciaLaApp(t *testing.T) {
	a := nuevaApp(t)
	g := gestorPrueba(t)
	st, _ := g.Exponer("k", a.puerto())
	res, _ := get(t, http.DefaultClient, st.URL, nil)
	sesion := res.Header.Get(CabeceraSesion)
	cli := sinRedirecciones()

	req, _ := http.NewRequest("POST", st.Direccion+"/api/x?q=a%20b", strings.NewReader("hola"))
	req.Header.Set(CabeceraSesion, sesion)
	// Incluye la cookie de otro entorno expuesto en la misma IP (otro puerto): el
	// navegador la manda aquí porque las cookies no distinguen puertos.
	req.Header.Set("Cookie", "otra=1; "+prefijoCookie+fmt.Sprint(st.Puerto)+"="+sesion+"; "+prefijoCookie+"9999=sesion-de-otro-entorno; mas=2")
	r2, err := cli.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	cuerpo := leer(t, r2)
	if r2.StatusCode != 200 || !strings.HasPrefix(cuerpo, "POST /api/x?q=a%20b ") || !strings.HasSuffix(cuerpo, "body=hola") {
		t.Fatalf("POST: %d %q", r2.StatusCode, cuerpo)
	}
	if !strings.Contains(cuerpo, "host="+strings.TrimPrefix(st.Direccion, "http://")) {
		t.Errorf("la app ve el nombre con el que se llegó: %q", cuerpo)
	}
	if strings.Contains(cuerpo, sesion) || strings.Contains(cuerpo, prefijoCookie) || strings.Contains(cuerpo, "sesion-de-otro-entorno") || !strings.Contains(cuerpo, "otra=1") || !strings.Contains(cuerpo, "mas=2") {
		t.Errorf("cookies reenviadas: %q", cuerpo)
	}

	// Las cookies y redirecciones de la app.
	req, _ = http.NewRequest("GET", st.Direccion+"/propia", nil)
	req.Header.Set(CabeceraSesion, sesion)
	r3, _ := cli.Do(req)
	leer(t, r3)
	if !strings.Contains(strings.Join(r3.Header.Values("Set-Cookie"), ";"), "app=1") {
		t.Errorf("la cookie de la app debe pasar: %v", r3.Header)
	}
	req, _ = http.NewRequest("GET", st.Direccion+"/redirige", nil)
	req.Header.Set(CabeceraSesion, sesion)
	r4, _ := cli.Do(req)
	leer(t, r4)
	if r4.StatusCode != 302 || r4.Header.Get("Location") != "/destino" {
		t.Errorf("la redirección a loopback queda dentro: %d %q", r4.StatusCode, r4.Header.Get("Location"))
	}
}

// Si la app no responde, 502 con un mensaje claro (no 401: ya entró).
func TestAppCaida(t *testing.T) {
	g := gestorPrueba(t)
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	puerto := l.Addr().(*net.TCPAddr).Port
	l.Close()
	st, _ := g.Exponer("k", puerto)
	res, cuerpo := get(t, http.DefaultClient, st.URL, nil)
	if res.StatusCode != http.StatusBadGateway || !strings.Contains(cuerpo, fmt.Sprint(puerto)) {
		t.Errorf("app caída: %d %q", res.StatusCode, cuerpo)
	}
}

// Exponer de nuevo apunta a otro puerto de app sin abrir otro listener.
func TestRenovarCambiaElDestino(t *testing.T) {
	a, b := nuevaApp(t), nuevaApp(t)
	g := gestorPrueba(t)
	st, _ := g.Exponer("k", a.puerto())
	st2, _ := g.Exponer("k", b.puerto())
	if st2.Puerto != st.Puerto || st2.Destino != b.puerto() {
		t.Fatalf("%+v %+v", st, st2)
	}
	if res, _ := get(t, http.DefaultClient, st2.URL, nil); res.StatusCode != 200 || b.cantidad() != 1 || a.cantidad() != 0 {
		t.Errorf("debía llegar a la segunda app: a=%d b=%d", a.cantidad(), b.cantidad())
	}
}

// El QR es un PNG cuadrado y dibuja exactamente la URL con token.
func TestQRDeLaURLConToken(t *testing.T) {
	a := nuevaApp(t)
	g := gestorPrueba(t)
	st, _ := g.Exponer("k", a.puerto())
	b, err := g.QR("k")
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(b))
	if err != nil {
		t.Fatalf("no es un PNG: %v", err)
	}
	if r := img.Bounds(); r.Dx() != r.Dy() || r.Dx() < 200 {
		t.Errorf("tamaño %v", r)
	}
	esperado, _ := QRPNG(st.URL)
	if !bytes.Equal(b, esperado) {
		t.Error("el QR no dibuja la URL con el token")
	}
	otro, _ := QRPNG(st.Direccion)
	if bytes.Equal(b, otro) {
		t.Error("el QR no debe ser el de la dirección sin token")
	}
	// Gastado el token, no hay QR que mostrar.
	get(t, http.DefaultClient, st.URL, nil)
	if _, err := g.QR("k"); !errors.Is(err, ErrTokenUsado) {
		t.Errorf("QR con el token gastado: %v", err)
	}
	if _, err := g.QR("otra"); !errors.Is(err, ErrNoExpuesto) {
		t.Errorf("QR sin exposición: %v", err)
	}
}

func TestSinParametro(t *testing.T) {
	for _, c := range []struct{ in, quiero string }{
		{"", ""},
		{"a=1", "a=1"},
		{ParamToken + "=x", ""},
		{"a=1&" + ParamToken + "=x&b=%20", "a=1&b=%20"},
		{ParamToken + "=x&" + ParamToken + "=y&c", "c"},
		{"amnesia%5Ftoken=x&a=1", "a=1"},
		{"xamnesia_token=1", "xamnesia_token=1"},
	} {
		if got := sinParametro(c.in, ParamToken); got != c.quiero {
			t.Errorf("sinParametro(%q) = %q, quería %q", c.in, got, c.quiero)
		}
	}
}

func TestElegirIP(t *testing.T) {
	arriba := net.FlagUp | net.FlagBroadcast
	d := func(iface, ip string, f net.Flags) direccionIface {
		return direccionIface{Iface: iface, IP: net.ParseIP(ip), Flags: f}
	}
	casos := []struct {
		nombre string
		cs     []direccionIface
		quiero string // "" = error
	}{
		{"wifi", []direccionIface{d("lo", "127.0.0.1", net.FlagUp|net.FlagLoopback), d("wlan0", "192.168.1.20", arriba)}, "192.168.1.20"},
		{"prefiere 192.168 sobre 10 y 172", []direccionIface{d("a", "172.20.0.5", arriba), d("b", "10.0.0.7", arriba), d("c", "192.168.0.9", arriba)}, "192.168.0.9"},
		{"prefiere 10 sobre 172", []direccionIface{d("a", "172.20.0.5", arriba), d("b", "10.0.0.7", arriba)}, "10.0.0.7"},
		{"salta contenedores", []direccionIface{d("docker0", "172.17.0.1", arriba), d("br-1234", "192.168.49.1", arriba), d("veth12", "10.1.1.1", arriba), d("eth0", "172.28.1.2", arriba)}, "172.28.1.2"},
		{"salta lo que está caído", []direccionIface{d("eth0", "192.168.1.5", net.FlagBroadcast)}, ""},
		{"nunca una IP pública", []direccionIface{d("eth0", "203.0.113.9", arriba)}, ""},
		{"ni link-local ni IPv6", []direccionIface{d("eth0", "169.254.3.3", arriba), d("eth0", "fe80::1", arriba), d("eth0", "fd00::5", arriba)}, ""},
		{"ni CGNAT de VPN", []direccionIface{d("tailscale0", "100.64.0.3", arriba), d("eth1", "100.100.1.1", arriba)}, ""},
		{"sin nada", nil, ""},
	}
	for _, c := range casos {
		got, err := elegirIP(c.cs)
		if c.quiero == "" {
			if err == nil || !errors.Is(err, ErrSinIP) || !strings.Contains(err.Error(), "ip_red") {
				t.Errorf("%s: %q %v, quería ErrSinIP que explique ip_red", c.nombre, got, err)
			}
			continue
		}
		if err != nil || got != c.quiero {
			t.Errorf("%s: %q %v, quería %q", c.nombre, got, err, c.quiero)
		}
	}
}

// IPLAN en esta máquina: o da una IP privada o falla explicando; nunca entra en pánico.
func TestIPLANEnEstaMaquina(t *testing.T) {
	ip, err := IPLAN()
	if err != nil {
		if !errors.Is(err, ErrSinIP) {
			t.Fatalf("el error debe ser ErrSinIP: %v", err)
		}
		return
	}
	if p := net.ParseIP(ip); p == nil || !p.IsPrivate() {
		t.Errorf("IPLAN = %q no es una IP privada", ip)
	}
}

func TestValidarIP(t *testing.T) {
	buenas := map[string]string{
		"192.168.1.20": "192.168.1.20", "10.0.0.7": "10.0.0.7", "172.16.0.1": "172.16.0.1", "172.31.255.1": "172.31.255.1",
		"169.254.1.1": "169.254.1.1", "127.0.0.1": "127.0.0.1", "100.64.0.3": "100.64.0.3", "100.127.255.254": "100.127.255.254",
		"fd00::5": "fd00::5", "fe80::1": "fe80::1", "::1": "::1", " 192.168.0.9 ": "192.168.0.9",
	}
	for in, quiero := range buenas {
		if got, err := ValidarIP(in); err != nil || got != quiero {
			t.Errorf("ValidarIP(%q) = %q, %v; quería %q", in, got, err, quiero)
		}
	}
	// Públicas: justo fuera de los rangos privados y del CGNAT también.
	for _, in := range []string{"8.8.8.8", "203.0.113.9", "172.32.0.1", "172.15.255.1", "100.63.255.255", "100.128.0.1", "11.0.0.1", "192.169.0.1", "2001:4860:4860::8888"} {
		if got, err := ValidarIP(in); !errors.Is(err, ErrIPNoLocal) {
			t.Errorf("ValidarIP(%q) = %q, %v; debía rechazarse como pública", in, got, err)
		}
	}
	for _, in := range []string{"0.0.0.0", "::", "", "mi-pc.local", "192.168.1"} {
		if got, err := ValidarIP(in); !errors.Is(err, ErrSinIP) {
			t.Errorf("ValidarIP(%q) = %q, %v; debía rechazarse como no concreta", in, got, err)
		}
	}
}

func TestURLConIPv6(t *testing.T) {
	if got := urlBase("fd00::5", 8000); got != "http://[fd00::5]:8000" {
		t.Errorf("urlBase IPv6 = %q", got)
	}
}
