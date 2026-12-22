package puertos

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// prefijo es la ruta del proxy por prefijo: /e/<slug>/…
const prefijo = "/e/"

// cspPrefijo aísla el origen de lo servido por prefijo (ver Proxy): sandbox sin
// allow-same-origin deja a la página con origen opaco. Se permiten scripts,
// formularios, ventanas, diálogos y descargas para que la app siga funcionando.
const cspPrefijo = "sandbox allow-scripts allow-forms allow-popups allow-modals allow-downloads"

// prefijoWebhooks es la ruta del receptor de webhooks del inspector: lo que
// llegue a <entorno>/_amnesia/webhooks/<nombre> lo atiende amnesia, no la app.
const prefijoWebhooks = "/_amnesia/webhooks/"

// Inspeccion es lo que el proxy le pide al inspector de peticiones (E2.2). Es
// opcional: sin ella el proxy no registra nada ni atiende webhooks.
type Inspeccion interface {
	// Iniciar decide si esta petición se registra (el inspector está activo para
	// el slug) y, si sí, devuelve la Captura que sigue su respuesta. Puede
	// sustituir r.Body por un lector que copia lo que pasa. Devuelve nil para no
	// registrar. ruta es la ruta con consulta que ve la app (sin el prefijo
	// /e/<slug>). Va en el camino caliente de cada petición: no puede bloquear.
	Iniciar(slug, ruta string, r *http.Request) Captura
	// Webhook atiende una petición a /_amnesia/webhooks/<nombre> de un entorno
	// que existe: la guarda y responde él mismo.
	Webhook(w http.ResponseWriter, r *http.Request, slug, nombre, ruta string)
}

// Captura sigue la respuesta de una petición que el inspector registra.
type Captura interface {
	// Respuesta se llama con la respuesta de la app, antes de entregarla.
	Respuesta(resp *http.Response)
	// Fallo se llama si la app no respondió.
	Fallo(err error)
}

// Destinos dice a qué puerto de loopback va el nombre de un entorno. Un slug
// sin destino responde 404. Quien implementa garantiza que el puerto es del
// entorno: el proxy nunca elige puertos por su cuenta ni a partir de la petición.
type Destinos interface {
	Destino(slug string) (puerto int, ok bool)
}

// DestinosFunc adapta una función a Destinos.
type DestinosFunc func(slug string) (int, bool)

// Destino implementa Destinos.
func (f DestinosFunc) Destino(slug string) (int, bool) { return f(slug) }

// Proxy enruta peticiones hacia las apps de los entornos, por nombre
// (Host: <slug>.localhost) o por prefijo (/e/<slug>/…), con WebSocket.
//
// Va montado por dentro de proteger: el Host ya está validado, y como sirve
// páginas ajenas (que mandan su propio Origin) queda exento de la comprobación
// de Origin de las escrituras. Esa exención es solo para lo que el proxy
// atiende, que se acota así:
//
//   - solo llega a 127.0.0.1 o ::1, en el puerto que dan los Destinos del slug;
//   - un slug sin destino da 404 y nada de lo demás del daemon (API, interfaz) se
//     alcanza por estos nombres;
//   - no se enruta a slugs reservados ni inválidos.
//
// Aislamiento del prefijo. Por prefijo la app se sirve en el mismo origen que la
// API y la interfaz del daemon (http://127.0.0.1:<daemon>/e/<slug>/): cualquier
// script que cargue esa página mandaría Origin == Host y pasaría la comprobación
// de Origin de la API y de los WebSockets de terminales. Por eso toda respuesta
// por prefijo lleva «Content-Security-Policy: sandbox» sin allow-same-origin: la
// página queda con origen opaco («Origin: null»), que el daemon rechaza. El costo
// es que esa app no tiene localStorage/cookies y sus fetch al mismo sitio son
// entre orígenes; por host (<slug>.localhost, otro origen) no hay ese límite, y
// por eso el prefijo es solo el fallback.
//
// El valor cero sirve (sin destinos, todo es 404).
type Proxy struct {
	// Destinos se consultan en orden; gana el primero que conozca el slug.
	Destinos []Destinos
	// Log recibe los fallos de enrutado (nil = slog.Default). Nunca lleva la
	// URL ni cabeceras: pueden traer secretos.
	Log *slog.Logger
	// HostsPropios son nombres que son del daemon aunque acaben en «.localhost»
	// (los hosts_permitidos de la configuración): por host no se enrutan a un
	// entorno, así la interfaz sigue sirviéndose ahí. Por prefijo sí se atienden.
	HostsPropios []string
	// Inspeccion, si no es nil, registra las peticiones de los entornos con el
	// inspector activo y atiende /_amnesia/webhooks/<nombre> (E2.2).
	Inspeccion Inspeccion

	una sync.Once
	tr  *http.Transport
}

// Atiende dice si la petición es del proxy: un host «*.localhost» que no es
// amnesia.localhost (ni un subdominio suyo) ni uno de HostsPropios, o una ruta
// bajo /e/. Lo que atiende, lo responde el proxy, exista o no el entorno.
func (p *Proxy) Atiende(r *http.Request) bool {
	_, _, ok := p.clasificar(r)
	return ok
}

// modo de una petición al proxy.
type modo int

const (
	porHost modo = iota + 1
	porPrefijo
)

// clasificar devuelve el slug pedido (vacío si no es un nombre válido) y cómo
// llegó. ok=false: la petición no es del proxy.
func (p *Proxy) clasificar(r *http.Request) (slug string, m modo, ok bool) {
	host := strings.ToLower(strings.TrimSuffix(soloHost(r.Host), "."))
	if etiq, sufijo := strings.CutSuffix(host, ".localhost"); sufijo && !p.hostPropio(host) {
		if etiq == "amnesia" || strings.HasSuffix(etiq, ".amnesia") {
			return "", 0, false // la interfaz de amnesia, no un entorno
		}
		if SlugValido(etiq) {
			return etiq, porHost, true
		}
		return "", porHost, true // a.b.localhost, nombres raros: 404
	}
	if resto, ok := strings.CutPrefix(r.URL.Path, prefijo); ok {
		s, _, _ := strings.Cut(resto, "/")
		s = strings.ToLower(s)
		if SlugValido(s) {
			return s, porPrefijo, true
		}
		return "", porPrefijo, true
	}
	return "", 0, false
}

// hostPropio dice si host (en minúsculas, sin punto final) es uno de HostsPropios.
func (p *Proxy) hostPropio(host string) bool {
	for _, h := range p.HostsPropios {
		if strings.EqualFold(strings.TrimSuffix(h, "."), host) {
			return true
		}
	}
	return false
}

func (p *Proxy) destino(slug string) (int, bool) {
	if !SlugValido(slug) {
		return 0, false
	}
	for _, d := range p.Destinos {
		if d == nil {
			continue
		}
		if puerto, ok := d.Destino(slug); ok && puerto >= 1 && puerto <= 65535 {
			return puerto, true
		}
	}
	return 0, false
}

func (p *Proxy) log() *slog.Logger {
	if p.Log != nil {
		return p.Log
	}
	return slog.Default()
}

// ServeHTTP responde una petición que Atiende dijo que era suya.
func (p *Proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	slug, m, ok := p.clasificar(r)
	if !ok {
		responderJSON(w, http.StatusNotFound, "no es una ruta de entorno")
		return
	}
	if m == porPrefijo {
		w.Header().Set("Content-Security-Policy", cspPrefijo)
	}
	puerto, ok := p.destino(slug)
	if !ok {
		responderJSON(w, http.StatusNotFound, "no hay un entorno con ese nombre")
		return
	}

	var ruta, rawRuta string
	rutaApp := r.URL.RequestURI() // lo que ve la app: ruta y consulta tal como llegaron
	if m == porPrefijo {
		// El prefijo y el slug deben venir literales: si llegan codificados
		// (/%65/x/…) clasificar los reconoce por la ruta decodificada pero lo que
		// se recortaría de la ruta cruda no coincidiría con lo que ve la app.
		esc, okPre := strings.CutPrefix(r.URL.EscapedPath(), prefijo)
		seg, resto, hayRuta := strings.Cut(esc, "/") // seg es el slug, resto lo que sigue
		if !okPre || !strings.EqualFold(seg, slug) {
			responderJSON(w, http.StatusBadRequest, "el prefijo del entorno no puede ir codificado")
			return
		}
		if !hayRuta { // /e/<slug> → /e/<slug>/
			u := url.URL{Path: prefijo + slug + "/", RawQuery: r.URL.RawQuery}
			http.Redirect(w, r, u.String(), http.StatusPermanentRedirect)
			return
		}
		rawRuta = "/" + resto
		var err error
		if ruta, err = url.PathUnescape(rawRuta); err != nil {
			responderJSON(w, http.StatusBadRequest, "ruta inválida")
			return
		}
		rutaApp = rawRuta
		if r.URL.RawQuery != "" {
			rutaApp += "?" + r.URL.RawQuery
		}
	}

	if p.Inspeccion != nil {
		rutaDec := r.URL.Path
		if m == porPrefijo {
			rutaDec = ruta
		}
		// El receptor de webhooks es de amnesia, no de la app: solo existe donde hay
		// un entorno (el destino ya se comprobó) y nunca sale a otro puerto.
		if resto, ok := strings.CutPrefix(rutaDec, prefijoWebhooks); ok {
			nombre, _, _ := strings.Cut(resto, "/")
			p.Inspeccion.Webhook(w, r, slug, nombre, rutaApp)
			return
		}
	}
	var captura Captura
	if p.Inspeccion != nil {
		captura = p.Inspeccion.Iniciar(slug, rutaApp, r)
	}

	// La app es de quien la corre: sin los plazos del daemon, que cortarían
	// subidas grandes y WebSockets (la conexión secuestrada los hereda).
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Time{})
	_ = rc.SetWriteDeadline(time.Time{})
	// Dúplex completo: en HTTP/1, Go deja de poder leer el cuerpo de la petición en cuanto se escribe la
	// respuesta. Si la app contesta mientras el transporte aún lee el cuerpo entrante (aunque sea la
	// última lectura que confirma el final), esa lectura falla, el transporte cierra la conexión con la
	// app y la respuesta llega cortada al navegador. Un proxy lee y escribe a la vez.
	_ = rc.EnableFullDuplex()

	pre := prefijo + slug
	destino := "127.0.0.1:" + strconv.Itoa(puerto)
	rp := &httputil.ReverseProxy{
		Transport: p.transporte(),
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.Out.URL.Scheme = "http"
			pr.Out.URL.Host = destino
			if m == porPrefijo {
				pr.Out.URL.Path, pr.Out.URL.RawPath = ruta, rawRuta
				pr.Out.Header.Set("X-Forwarded-Prefix", pre)
			}
			// La app ve el nombre con el que la persona llegó: así genera bien sus URLs absolutas.
			pr.Out.Host = pr.In.Host
			pr.SetXForwarded()
		},
		ModifyResponse: func(resp *http.Response) error {
			reescribirLocation(resp, puerto, m, pre)
			if captura != nil {
				captura.Respuesta(resp)
			}
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, err error) {
			if captura != nil {
				captura.Fallo(err)
			}
			p.log().Debug("proxy de entorno", "slug", slug, "puerto", puerto, "err", err.Error())
			responderJSON(w, http.StatusBadGateway, "el entorno «"+slug+"» no responde en su puerto "+strconv.Itoa(puerto))
		},
		ErrorLog: log.New(io.Discard, "", 0),
	}
	rp.ServeHTTP(w, r)
}

// transporte es el único que usa el proxy: solo marca a loopback, sin proxies
// del entorno del daemon, y no toca la codificación del cuerpo.
func (p *Proxy) transporte() *http.Transport {
	p.una.Do(func() {
		d := &net.Dialer{Timeout: 5 * time.Second}
		p.tr = &http.Transport{
			Proxy:              nil,
			DisableCompression: true,
			// Ignora el host de la URL: siempre loopback, IPv4 y si no responde IPv6
			// (los servidores de Node escuchan «localhost» como ::1).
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
	})
	return p.tr
}

// reescribirLocation mantiene al navegador dentro del proxy cuando la app
// redirige: a su propio puerto (absoluta hacia loopback) pasa a ruta relativa y,
// en modo prefijo, las rutas absolutas ganan el /e/<slug>.
func reescribirLocation(resp *http.Response, puerto int, m modo, pre string) {
	loc := resp.Header.Get("Location")
	if loc == "" {
		return
	}
	u, err := url.Parse(loc)
	if err != nil {
		return
	}
	if u.IsAbs() {
		h := strings.ToLower(u.Host)
		ps := strconv.Itoa(puerto)
		if h != "127.0.0.1:"+ps && h != "localhost:"+ps && h != "[::1]:"+ps {
			return
		}
		u = &url.URL{Path: u.Path, RawPath: u.RawPath, RawQuery: u.RawQuery, Fragment: u.Fragment}
	} else if u.Host != "" { // //otro-host/x
		return
	}
	if m == porPrefijo && strings.HasPrefix(u.Path, "/") {
		raw := u.RawPath
		u.Path, u.RawPath = pre+u.Path, ""
		if raw != "" {
			u.RawPath = pre + raw
		}
	}
	resp.Header.Set("Location", u.String())
}

func responderJSON(w http.ResponseWriter, codigo int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(codigo)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}
