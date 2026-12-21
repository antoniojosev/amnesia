package lan

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// sesion es un dispositivo que ya gastó el token.
type sesion struct {
	id string
	ip string // solo vale desde esta IP
}

// exposicion es un entorno expuesto: un listener en la IP de la red local con su
// token, sus sesiones y el proxy hacia la app.
type exposicion struct {
	g     *Gestor
	clave string
	ip    string
	desde time.Time

	ln      net.Listener
	conns   *conexiones
	puerto  int
	srv     *http.Server
	tr      *http.Transport
	cerrada sync.Once

	mu       sync.Mutex
	destino  int
	token    string // vacío = gastado o caducado
	caduca   time.Time
	sesiones []sesion
}

// abrir abre el listener en ip:0 y empieza a atender.
func abrir(g *Gestor, clave, ip string, destino int) (*exposicion, error) {
	ln, err := net.Listen("tcp", net.JoinHostPort(ip, "0"))
	if err != nil {
		return nil, fmt.Errorf("no se pudo escuchar en %s: %w", ip, err)
	}
	e := &exposicion{g: g, clave: clave, ip: ip, desde: g.ahora(), conns: &conexiones{}, destino: destino}
	e.ln = &listenerRastreado{Listener: ln, c: e.conns}
	e.puerto = ln.Addr().(*net.TCPAddr).Port
	e.tr = transporteLoopback()
	e.token, e.caduca = aleatorio(), g.ahora().Add(g.ttl())
	e.srv = &http.Server{
		Handler:           e,
		ReadHeaderTimeout: 10 * time.Second, // sin plazos de lectura o escritura: la app puede hacer streaming y WebSockets
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    64 << 10,
		ErrorLog:          log.New(io.Discard, "", 0),
	}
	go func() { _ = e.srv.Serve(e.ln) }()
	return e, nil
}

func (e *exposicion) cerrar() {
	e.cerrada.Do(func() {
		e.mu.Lock()
		e.token, e.sesiones = "", nil
		e.mu.Unlock()
		_ = e.srv.Close()
		// Close solo cierra los listeners que Serve ya registró: si se apaga
		// antes de que arranque su goroutine, el puerto seguiría abierto un rato.
		_ = e.ln.Close()
		e.conns.cerrarTodas() // Close no toca las conexiones secuestradas (WebSockets): se cortan aquí
		e.tr.CloseIdleConnections()
	})
}

// renovar pone un token nuevo sin gastar y apunta a destino.
func (e *exposicion) renovar(destino int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.destino = destino
	e.token, e.caduca = aleatorio(), e.g.ahora().Add(e.g.ttl())
}

func (e *exposicion) estado() Estado {
	e.mu.Lock()
	defer e.mu.Unlock()
	st := Estado{
		Activa: true, IP: e.ip, Puerto: e.puerto, Direccion: urlBase(e.ip, e.puerto),
		Sesiones: len(e.sesiones), Destino: e.destino, Desde: e.desde,
	}
	if e.tokenVigente() {
		st.TokenPendiente, st.TokenCaduca = true, e.caduca
		st.URL = st.Direccion + "/?" + ParamToken + "=" + e.token
	}
	return st
}

// tokenVigente: con e.mu tomado.
func (e *exposicion) tokenVigente() bool {
	return e.token != "" && e.g.ahora().Before(e.caduca)
}

// canjear gasta el token si es el vigente y abre una sesión para esa IP. Devuelve
// el id de la sesión, o "" si el token no vale. Un token vale una sola vez: la
// comparación y el gasto son atómicos.
func (e *exposicion) canjear(presentado, ip string) string {
	e.mu.Lock()
	defer e.mu.Unlock()
	if !e.tokenVigente() {
		e.token = ""
		return ""
	}
	if subtle.ConstantTimeCompare([]byte(presentado), []byte(e.token)) != 1 {
		return ""
	}
	e.token = ""
	s := sesion{id: aleatorio(), ip: ip}
	e.sesiones = append(e.sesiones, s)
	if len(e.sesiones) > maxSesiones {
		e.sesiones = e.sesiones[len(e.sesiones)-maxSesiones:]
	}
	return s.id
}

// sesionValida dice si la petición trae una sesión abierta desde su misma IP.
func (e *exposicion) sesionValida(r *http.Request, ip string) bool {
	var candidatas []string
	if c, err := r.Cookie(e.nombreCookie()); err == nil && c.Value != "" {
		candidatas = append(candidatas, c.Value)
	}
	if v := r.Header.Get(CabeceraSesion); v != "" {
		candidatas = append(candidatas, v)
	}
	if len(candidatas) == 0 {
		return false
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	ok := false
	for _, s := range e.sesiones {
		if s.ip != ip {
			continue
		}
		for _, c := range candidatas {
			if subtle.ConstantTimeCompare([]byte(c), []byte(s.id)) == 1 {
				ok = true
			}
		}
	}
	return ok
}

func (e *exposicion) nombreCookie() string { return prefijoCookie + strconv.Itoa(e.puerto) }

func (e *exposicion) destinoActual() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.destino
}

// ServeHTTP autentica y reenvía a la app. Todo lo que no trae token vigente ni
// sesión de su IP es 401, sin tocar la app.
func (e *exposicion) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	ip := ipCliente(r)
	var nueva string
	if !e.sesionValida(r, ip) {
		presentado, enConsulta := tokenPresentado(r)
		if presentado == "" {
			noAutorizado(w)
			return
		}
		if nueva = e.canjear(presentado, ip); nueva == "" {
			e.g.log().Debug("petición a la red local con un token que no vale", "entorno", e.clave, "cliente", ip)
			noAutorizado(w)
			return
		}
		e.g.log().Info("un dispositivo entró al entorno expuesto en la red local", "entorno", e.clave, "cliente", ip)
		// Un navegador que abre la URL del QR no debe quedarse con el token en la
		// barra de direcciones ni en el historial: se le pone la cookie y se le
		// lleva a la misma página sin él.
		if enConsulta && (r.Method == http.MethodGet || r.Method == http.MethodHead) && strings.Contains(r.Header.Get("Accept"), "text/html") {
			http.SetCookie(w, e.cookie(nueva))
			w.Header().Set(CabeceraSesion, nueva)
			w.Header().Set("Cache-Control", "no-store")
			http.Redirect(w, r, rutaSinToken(r), http.StatusSeeOther)
			return
		}
	}
	e.reenviar(w, r, nueva)
}

func (e *exposicion) cookie(id string) *http.Cookie {
	return &http.Cookie{Name: e.nombreCookie(), Value: id, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode}
}

// reenviar pasa la petición a la app de loopback. nueva, si no es vacía, es la
// sesión recién abierta: va en la respuesta (cookie y cabecera).
func (e *exposicion) reenviar(w http.ResponseWriter, r *http.Request, nueva string) {
	destino := e.destinoActual()
	rp := &httputil.ReverseProxy{
		Transport: e.tr,
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.Out.URL.Scheme = "http"
			pr.Out.URL.Host = "127.0.0.1:" + strconv.Itoa(destino)
			// La app ve el nombre con el que se llegó: así genera bien sus URLs absolutas.
			pr.Out.Host = pr.In.Host
			// Ni el token ni la sesión son de la app.
			pr.Out.URL.RawQuery = sinParametro(pr.In.URL.RawQuery, ParamToken)
			pr.Out.Header.Del(CabeceraToken)
			pr.Out.Header.Del(CabeceraSesion)
			quitarCookiesDeSesion(pr.Out)
			pr.SetXForwarded()
		},
		ModifyResponse: func(resp *http.Response) error {
			reescribirLocation(resp, destino)
			if nueva != "" {
				resp.Header.Add("Set-Cookie", e.cookie(nueva).String())
				resp.Header.Set(CabeceraSesion, nueva)
			}
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, err error) {
			e.g.log().Debug("proxy de la red local", "entorno", e.clave, "destino", destino, "err", err.Error())
			responderJSON(w, http.StatusBadGateway, "la app del entorno no responde en su puerto "+strconv.Itoa(destino))
		},
		ErrorLog: log.New(io.Discard, "", 0),
	}
	rp.ServeHTTP(w, r)
}

// tokenPresentado es el token que trae la petición y si vino en la consulta.
func tokenPresentado(r *http.Request) (token string, enConsulta bool) {
	for _, par := range strings.Split(r.URL.RawQuery, "&") {
		k, v, _ := strings.Cut(par, "=")
		if k2, err := url.QueryUnescape(k); err == nil && k2 == ParamToken {
			if v2, err := url.QueryUnescape(v); err == nil && v2 != "" {
				return v2, true
			}
		}
	}
	return r.Header.Get(CabeceraToken), false
}

// sinParametro quita de una consulta cruda el parámetro dado, sin tocar ni
// recodificar los demás.
func sinParametro(raw, nombre string) string {
	if raw == "" {
		return raw
	}
	var quedan []string
	for _, par := range strings.Split(raw, "&") {
		k, _, _ := strings.Cut(par, "=")
		if k2, err := url.QueryUnescape(k); err == nil && k2 == nombre {
			continue
		}
		if par != "" {
			quedan = append(quedan, par)
		}
	}
	return strings.Join(quedan, "&")
}

// rutaSinToken es la ruta de la petición con su consulta, sin el token, siempre
// como ruta absoluta del mismo sitio (nunca «//otro-host»).
func rutaSinToken(r *http.Request) string {
	ruta := "/" + strings.TrimLeft(r.URL.EscapedPath(), "/")
	if q := sinParametro(r.URL.RawQuery, ParamToken); q != "" {
		ruta += "?" + q
	}
	return ruta
}

// quitarCookiesDeSesion quita de la petición todas las cookies de sesión de
// amnesia (las de cualquier puerto) y deja las demás. Las cookies no distinguen
// puertos: con dos entornos expuestos en la misma IP, el navegador manda a cada
// app también la cookie del otro, y ninguna es de la app.
func quitarCookiesDeSesion(r *http.Request) {
	cs := r.Cookies()
	r.Header.Del("Cookie")
	for _, c := range cs {
		if !strings.HasPrefix(c.Name, prefijoCookie) {
			r.AddCookie(c)
		}
	}
}

// ipCliente es la IP de origen de la conexión (sin puerto).
func ipCliente(r *http.Request) string {
	h, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return h
}

func noAutorizado(w http.ResponseWriter) {
	responderJSON(w, http.StatusUnauthorized,
		"hace falta el token de un solo uso que da amnesia (?"+ParamToken+"=… o la cabecera "+CabeceraToken+"); si ya se usó, pide uno nuevo")
}

func responderJSON(w http.ResponseWriter, codigo int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(codigo)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

// transporteLoopback es el transporte hacia la app: solo marca a loopback (IPv4
// y, si no responde, IPv6, porque los servidores de Node escuchan «localhost»
// como ::1), sin proxies del entorno del daemon y sin tocar la codificación.
func transporteLoopback() *http.Transport {
	d := &net.Dialer{Timeout: 5 * time.Second}
	return &http.Transport{
		Proxy:              nil,
		DisableCompression: true,
		DialContext: func(ctx context.Context, _, addr string) (net.Conn, error) {
			_, puerto, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			c, err := d.DialContext(ctx, "tcp4", net.JoinHostPort("127.0.0.1", puerto))
			if err == nil {
				return c, nil
			}
			if c6, err6 := d.DialContext(ctx, "tcp6", net.JoinHostPort("::1", puerto)); err6 == nil {
				return c6, nil
			}
			return nil, err
		},
		MaxIdleConnsPerHost:   8,
		IdleConnTimeout:       60 * time.Second,
		ResponseHeaderTimeout: 0, // un servidor de desarrollo puede tardar en compilar
	}
}

// reescribirLocation mantiene al dispositivo dentro del listener cuando la app
// redirige a su propio puerto de loopback: la dirección absoluta pasa a ruta.
func reescribirLocation(resp *http.Response, puerto int) {
	loc := resp.Header.Get("Location")
	if loc == "" {
		return
	}
	u, err := url.Parse(loc)
	if err != nil || !u.IsAbs() {
		return
	}
	ps := strconv.Itoa(puerto)
	switch strings.ToLower(u.Host) {
	case "127.0.0.1:" + ps, "localhost:" + ps, "[::1]:" + ps:
		rel := &url.URL{Path: u.Path, RawPath: u.RawPath, RawQuery: u.RawQuery, Fragment: u.Fragment}
		if rel.Path == "" {
			rel.Path = "/"
		}
		resp.Header.Set("Location", rel.String())
	}
}

// conexiones recuerda las conexiones aceptadas por el listener de una
// exposición. http.Server.Close no cierra las secuestradas (las de WebSocket, que
// el proxy toma para sí), y la exposición debe cortar todo al apagarse.
type conexiones struct {
	mu      sync.Mutex
	vivas   map[net.Conn]struct{}
	cerrado bool
}

func (c *conexiones) agregar(x net.Conn) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cerrado {
		return false
	}
	if c.vivas == nil {
		c.vivas = map[net.Conn]struct{}{}
	}
	c.vivas[x] = struct{}{}
	return true
}

func (c *conexiones) quitar(x net.Conn) {
	c.mu.Lock()
	delete(c.vivas, x)
	c.mu.Unlock()
}

func (c *conexiones) cerrarTodas() {
	c.mu.Lock()
	c.cerrado = true
	vivas := c.vivas
	c.vivas = nil
	c.mu.Unlock()
	for x := range vivas {
		_ = x.Close()
	}
}

type listenerRastreado struct {
	net.Listener
	c *conexiones
}

func (l *listenerRastreado) Accept() (net.Conn, error) {
	x, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	r := &conexionRastreada{Conn: x, c: l.c}
	if !l.c.agregar(r) {
		_ = x.Close()
		return nil, net.ErrClosed
	}
	return r, nil
}

type conexionRastreada struct {
	net.Conn
	c *conexiones
}

func (x *conexionRastreada) Close() error {
	x.c.quitar(x)
	return x.Conn.Close()
}
