package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	puertosentorno "github.com/antoniojosev/amnesia/internal/entorno/puertos"
)

// Topes de PedirEntorno: lo que una petición a la app de un entorno puede
// enviar, recibir y tardar.
const (
	// MaxCuerpoSolicitud es el cuerpo más grande que se envía a la app.
	MaxCuerpoSolicitud = 1 << 20
	// MaxCuerpoRespuesta es lo que se lee del cuerpo de la respuesta; el resto se descarta.
	MaxCuerpoRespuesta = 64 << 10
	// TopeSolicitud es lo más que se espera a la respuesta de la app.
	TopeSolicitud = 30 * time.Second
)

// ErrSolicitudEntorno: la petición a la app del entorno no sirve (método, ruta,
// cabeceras o cuerpo inválidos). Es un error de quien pide.
var ErrSolicitudEntorno = errors.New("petición a la app del entorno inválida")

// SolicitudEntorno es una petición HTTP a la app del entorno de una tarjeta.
type SolicitudEntorno struct {
	// Metodo: GET, POST, PUT, PATCH, DELETE, HEAD u OPTIONS. Vacío = GET.
	Metodo string
	// Ruta es la ruta de la app con su consulta, absoluta y sin host: «/api/items?x=1».
	Ruta string
	// Cabeceras propias de la petición (Authorization, Content-Type…). Host,
	// Content-Length y las de conexión no se aceptan.
	Cabeceras map[string]string
	// Cuerpo de la petición (hasta MaxCuerpoSolicitud).
	Cuerpo string
}

// RespuestaSolicitud es lo que la app respondió.
type RespuestaSolicitud struct {
	Estado     int         `json:"estado"`
	Cabeceras  http.Header `json:"cabeceras"`
	Cuerpo     string      `json:"cuerpo,omitempty"`
	CuerpoTam  int64       `json:"cuerpo_tam"`         // bytes recibidos de la app (hasta el tope de lectura)
	Truncado   bool        `json:"truncado,omitempty"` // el cuerpo pasó de MaxCuerpoRespuesta
	Binario    bool        `json:"binario,omitempty"`  // el cuerpo no es texto: no se incluye
	DuracionMS int64       `json:"duracion_ms"`
	// URL es la dirección del entorno a la que se pidió (sin la ruta).
	URL string `json:"url"`
}

var metodosSolicitud = map[string]bool{
	http.MethodGet: true, http.MethodPost: true, http.MethodPut: true, http.MethodPatch: true,
	http.MethodDelete: true, http.MethodHead: true, http.MethodOptions: true,
}

// cabecerasVetadas las pone el transporte, no quien pide.
var cabecerasVetadas = map[string]bool{
	"host": true, "content-length": true, "connection": true, "transfer-encoding": true,
	"upgrade": true, "te": true, "trailer": true, "proxy-authorization": true, "proxy-connection": true,
	"keep-alive": true, "expect": true,
}

// PedirEntorno envía una petición HTTP a la app del entorno de la tarjeta por el
// proxy del daemon (<slug>.localhost), como lo haría un navegador: así el
// inspector, si está activo en el entorno, la registra como las demás. No sigue
// redirecciones: devuelve la respuesta tal cual.
//
// Seguridad: el destino sale siempre del daemon (su propia dirección con el host
// del entorno de la tarjeta), nunca de la petición, que solo aporta método, ruta
// (que debe ser absoluta y sin host), cabeceras y cuerpo. El proxy solo
// enruta a puertos de loopback que pertenecen a un entorno. Nada de la petición
// ni de la respuesta se escribe en logs.
func (t *Trabajo) PedirEntorno(ctx context.Context, tablero, tarjeta string, p SolicitudEntorno) (RespuestaSolicitud, error) {
	metodo, ruta, err := validarSolicitud(p)
	if err != nil {
		return RespuestaSolicitud{}, err
	}
	tj, err := t.Svc.Tarjeta(tablero, tarjeta)
	if err != nil {
		return RespuestaSolicitud{}, err
	}
	slug := strings.ToLower(tj.ID)
	if !puertosentorno.SlugValido(slug) {
		return RespuestaSolicitud{}, fmt.Errorf("%w: el id %q no sirve de nombre de entorno", ErrEntornoPeticion, tj.ID)
	}
	d, err := t.destinoEntorno(slug)
	if err != nil {
		return RespuestaSolicitud{}, err
	}
	return pedirA(ctx, d, metodo, ruta, p)
}

// validarSolicitud comprueba lo que la petición aporta (método, ruta, cuerpo y
// cabeceras) y devuelve el método y la ruta normalizados. Todo lo que no sirva
// es un error de quien pide (ErrSolicitudEntorno).
func validarSolicitud(p SolicitudEntorno) (metodo, ruta string, err error) {
	metodo = strings.ToUpper(strings.TrimSpace(p.Metodo))
	if metodo == "" {
		metodo = http.MethodGet
	}
	if !metodosSolicitud[metodo] {
		return "", "", fmt.Errorf("%w: método %q no admitido (GET, POST, PUT, PATCH, DELETE, HEAD, OPTIONS)", ErrSolicitudEntorno, p.Metodo)
	}
	ruta, err = rutaDeApp(p.Ruta)
	if err != nil {
		return "", "", err
	}
	if len(p.Cuerpo) > MaxCuerpoSolicitud {
		return "", "", fmt.Errorf("%w: el cuerpo pasa de %d KB", ErrSolicitudEntorno, MaxCuerpoSolicitud>>10)
	}
	for k, v := range p.Cabeceras {
		k = strings.TrimSpace(k)
		if !tokenHTTP(k) {
			return "", "", fmt.Errorf("%w: nombre de cabecera %q no válido", ErrSolicitudEntorno, k)
		}
		if cabecerasVetadas[strings.ToLower(k)] {
			return "", "", fmt.Errorf("%w: la cabecera %s la pone el transporte", ErrSolicitudEntorno, k)
		}
		if strings.ContainsAny(v, "\r\n\x00") {
			return "", "", fmt.Errorf("%w: valor de la cabecera %s no válido", ErrSolicitudEntorno, k)
		}
	}
	return metodo, ruta, nil
}

// destinoPeticion es adónde va una petición a un entorno: la dirección a la
// que se conecta y el Host que presenta (con él el proxy elige el entorno).
type destinoPeticion struct {
	// Base es el esquema y la dirección a la que se conecta: http://127.0.0.1:9810.
	Base string
	// Host es el nombre del entorno: nub-144.localhost:9810.
	Host string
}

// destinoEntorno es el destino del entorno de un slug: el propio daemon, por su
// puerto, con el Host del entorno. Nunca sale de la petición.
func (t *Trabajo) destinoEntorno(slug string) (destinoPeticion, error) {
	u, err := url.Parse(t.URLDaemon)
	if err != nil || u.Port() == "" {
		return destinoPeticion{}, fmt.Errorf("%w: el daemon no conoce su propio puerto", ErrEntornosNoDisponibles)
	}
	dir := u.Hostname()
	if dir == "" || dir == "0.0.0.0" || dir == "::" {
		dir = "127.0.0.1"
	}
	return destinoPeticion{
		Base: "http://" + net.JoinHostPort(dir, u.Port()),
		Host: slug + ".localhost:" + u.Port(),
	}, nil
}

// pedirA envía la petición (ya validada) al destino y lee la respuesta con los
// topes de siempre: sin redirecciones, sin proxy de entorno, cuerpo hasta
// MaxCuerpoRespuesta. Nada de la petición ni de la respuesta va a logs.
func pedirA(ctx context.Context, d destinoPeticion, metodo, ruta string, p SolicitudEntorno) (RespuestaSolicitud, error) {
	var cuerpo io.Reader
	if p.Cuerpo != "" {
		cuerpo = strings.NewReader(p.Cuerpo)
	}
	rctx, cancelar := context.WithTimeout(ctx, TopeSolicitud)
	defer cancelar()
	req, err := http.NewRequestWithContext(rctx, metodo, d.Base+ruta, cuerpo)
	if err != nil {
		return RespuestaSolicitud{}, fmt.Errorf("%w: %w", ErrSolicitudEntorno, errSinURL(err))
	}
	req.Host = d.Host
	for k, v := range p.Cabeceras {
		req.Header.Set(strings.TrimSpace(k), v)
	}
	cliente := &http.Client{
		// Sin proxy de entorno ni redirecciones: se devuelve lo que la app respondió.
		Transport:     &http.Transport{Proxy: nil, DisableKeepAlives: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	inicio := time.Now()
	res, err := cliente.Do(req)
	if err != nil {
		if errors.Is(rctx.Err(), context.DeadlineExceeded) {
			return RespuestaSolicitud{}, fmt.Errorf("la app no respondió en %d s", int(TopeSolicitud/time.Second))
		}
		return RespuestaSolicitud{}, fmt.Errorf("no se pudo pedir a la app del entorno: %w", errSinURL(err))
	}
	defer res.Body.Close()
	buf, err := io.ReadAll(io.LimitReader(res.Body, MaxCuerpoRespuesta+1))
	if err != nil && len(buf) == 0 && !errors.Is(rctx.Err(), context.DeadlineExceeded) {
		return RespuestaSolicitud{}, fmt.Errorf("leyendo la respuesta de la app: %w", errSinURL(err))
	}
	// Si la lectura se cortó (el plazo, la app cerró a medias) lo que llegó se
	// devuelve, pero marcado como cortado: no es el cuerpo entero.
	incompleto := err != nil
	out := RespuestaSolicitud{
		Estado: res.StatusCode, Cabeceras: res.Header, DuracionMS: time.Since(inicio).Milliseconds(),
		URL: "http://" + d.Host,
	}
	if len(buf) > MaxCuerpoRespuesta {
		buf, incompleto = buf[:MaxCuerpoRespuesta], true
	}
	out.Truncado = incompleto
	out.CuerpoTam = int64(len(buf))
	if out.Truncado { // el corte pudo caer en medio de un carácter
		for i := 0; i < utf8.UTFMax && len(buf) > 0 && !utf8.Valid(buf); i++ {
			buf = buf[:len(buf)-1]
		}
	}
	switch {
	case metodo == http.MethodHead || len(buf) == 0:
	case !utf8.Valid(buf) || strings.ContainsRune(string(buf), 0):
		out.Binario = true
	default:
		out.Cuerpo = string(buf)
	}
	return out, nil
}

// rutaDeApp valida y normaliza la ruta de una petición a la app: absoluta, sin
// esquema ni host, sin caracteres de control.
func rutaDeApp(r string) (string, error) {
	r = strings.TrimSpace(r)
	if r == "" {
		return "", fmt.Errorf("%w: falta la ruta («/api/items»)", ErrSolicitudEntorno)
	}
	// Un fragmento («#…») no viaja al servidor y ParseRequestURI lo dejaría dentro
	// de la query: se rechaza en vez de enviar otra cosa de lo que se pidió.
	if strings.Contains(r, "#") {
		return "", fmt.Errorf("%w: la ruta no puede llevar un fragmento («#…»): no llega a la app", ErrSolicitudEntorno)
	}
	if len(r) > 4096 || !strings.HasPrefix(r, "/") || strings.HasPrefix(r, "//") || strings.ContainsAny(r, "\\\r\n\x00 ") {
		return "", fmt.Errorf("%w: la ruta debe empezar por «/», sin host ni espacios", ErrSolicitudEntorno)
	}
	u, err := url.ParseRequestURI(r)
	if err != nil || u.Scheme != "" || u.Host != "" {
		return "", fmt.Errorf("%w: la ruta no sirve", ErrSolicitudEntorno)
	}
	return u.RequestURI(), nil
}

func tokenHTTP(s string) bool {
	if s == "" || len(s) > 100 {
		return false
	}
	for _, c := range s {
		if !(c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || strings.ContainsRune("!#$%&'*+-.^_`|~", c)) {
			return false
		}
	}
	return true
}

// errSinURL quita la URL de un error de net/http (lleva la ruta pedida, que
// puede llevar parámetros sensibles).
func errSinURL(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		return ue.Err
	}
	return err
}
