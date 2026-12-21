// Package correo es la bandeja del atrapa-correos del entorno (E3.5): lo que
// amnesia hace con la API de Mailpit, que corre en un contenedor en loopback.
//
// Dos cosas viven aquí, las dos sin Docker ni daemon:
//   - las variables que recibe la app del entorno para enviar el correo al
//     atrapa-correos (SMTP_HOST y SMTP_PORT);
//   - el proxy de la bandeja: pasa a Mailpit solo las peticiones de una lista
//     cerrada (leer, buscar y borrar mensajes) y nunca las que le harían salir
//     del equipo (liberar un mensaje a un SMTP real, enviar, comprobar enlaces).
//
// Seguridad: el destino es siempre 127.0.0.1 y el puerto del atrapa-correos del
// entorno; la petición no aporta host, puerto ni esquema, solo una ruta que
// tiene que coincidir con la lista y unos parámetros de consulta conocidos. No
// se reenvían cabeceras de quien pide (cookies, autorización) ni se siguen
// redirecciones, y el proxy de HTTP del entorno (HTTP_PROXY) no se aplica.
//
// Mailpit se protege con una contraseña aleatoria que solo conoce el daemon (ver
// adapters/docker): el acceso directo a su puerto, que una página web podría
// intentar con DNS rebinding, no sirve sin ella. Este proxy la añade.
package correo

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Variables con que la app del entorno recibe dónde enviar el correo.
const (
	VariableHost   = "SMTP_HOST"
	VariablePuerto = "SMTP_PORT"
)

// Host es la dirección del atrapa-correos: loopback, nunca otra.
const Host = "127.0.0.1"

// Variables son las que se inyectan al entorno para que su correo vaya al
// atrapa-correos que escucha en el puerto SMTP dado.
func Variables(puertoSMTP int) map[string]string {
	return map[string]string{VariableHost: Host, VariablePuerto: strconv.Itoa(puertoSMTP)}
}

// Errores de la bandeja.
var (
	// ErrNoPermitida: la petición no está en la lista de lo que amnesia deja pasar
	// a Mailpit (o es demasiado grande).
	ErrNoPermitida = errors.New("la bandeja no admite esa petición")
	// ErrBandeja: Mailpit no respondió como se esperaba (no escucha, tardó
	// demasiado, devolvió algo desproporcionado).
	ErrBandeja = errors.New("la bandeja de correo no responde")
)

// Topes de lo que se acepta y se devuelve.
const (
	// MaxCuerpo es lo más que puede pesar el cuerpo de una petición (la lista de
	// IDs de un borrado).
	MaxCuerpo = 64 << 10
	// MaxRespuesta es lo más que se acepta de Mailpit: un mensaje con adjuntos
	// grandes cabe, una respuesta sin fin no.
	MaxRespuesta = 32 << 20
	// PlazoPeticion es lo más que dura una petición a Mailpit.
	PlazoPeticion = 30 * time.Second

	maxValorConsulta = 512
)

const idMensaje = `[A-Za-z0-9_-]{1,64}`

// Lo que se deja pasar, por método. Las rutas son relativas a /api/v1/ de Mailpit.
// Quedan fuera a propósito: send (enviar), message/{id}/release (reenviar a un
// SMTP real), message/{id}/link-check y /sa-check (salen a la red), chaos,
// webui y la escritura de estados.
var permitidas = map[string][]*regexp.Regexp{
	http.MethodGet: {
		regexp.MustCompile(`^(?:info|messages|search|tags)$`),
		regexp.MustCompile(`^message/` + idMensaje + `$`),
		regexp.MustCompile(`^message/` + idMensaje + `/(?:headers|raw)$`),
		regexp.MustCompile(`^message/` + idMensaje + `/part/[A-Za-z0-9_.-]{1,64}(?:/thumb)?$`),
	},
	http.MethodDelete: {
		regexp.MustCompile(`^(?:messages|search)$`),
	},
}

// descargas son las rutas cuya respuesta es contenido del correo (el original,
// una parte, un adjunto), no JSON de Mailpit: se entregan como descarga.
var descargas = regexp.MustCompile(`/(?:raw|part/)`)

// consultaPermitida son los únicos parámetros de consulta que se pasan.
var consultaPermitida = map[string]bool{"start": true, "limit": true, "query": true, "tz": true}

// Permitida dice si amnesia pasa a Mailpit esa petición: método y ruta relativa
// a /api/v1/ (sin barra inicial).
func Permitida(metodo, ruta string) bool {
	for _, re := range permitidas[metodo] {
		if re.MatchString(ruta) {
			return true
		}
	}
	return false
}

// Peticion es lo que se pide a la bandeja.
type Peticion struct {
	// Metodo es GET o DELETE.
	Metodo string
	// Ruta es relativa a /api/v1/ de Mailpit, sin barra inicial («messages»,
	// «message/abc/raw»).
	Ruta string
	// Query son los parámetros de consulta; solo se pasan los conocidos.
	Query url.Values
	// Cuerpo es el cuerpo de un DELETE (la lista de IDs a borrar), JSON.
	Cuerpo []byte
}

// Respuesta es lo que Mailpit contestó.
type Respuesta struct {
	// Estado es el código HTTP de Mailpit.
	Estado int
	// Tipo es su Content-Type (application/octet-stream si no dijo).
	Tipo string
	// Cuerpo es la respuesta, acotada por MaxRespuesta.
	Cuerpo []byte
	// Descarga: es contenido del correo (el original, una parte); quien lo sirva
	// debe darlo como descarga y no como página.
	Descarga bool
}

// Bandeja habla con el Mailpit de un entorno.
type Bandeja struct {
	// Puerto es el puerto HTTP de Mailpit en loopback.
	Puerto int
	// Credencial es «usuario:contraseña» de la autenticación básica de Mailpit
	// (vacía = sin autenticación). Es un secreto: no se registra.
	Credencial string
	// Cliente hace las peticiones (nil = uno propio, sin proxy ni redirecciones).
	Cliente *http.Client
}

func clientePropio() *http.Client {
	return &http.Client{
		Timeout:       PlazoPeticion,
		Transport:     &http.Transport{Proxy: nil, DisableKeepAlives: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func (b Bandeja) cliente() *http.Client {
	if b.Cliente != nil {
		return b.Cliente
	}
	return clientePropio()
}

// Pedir pasa la petición a Mailpit si está en la lista; si no, ErrNoPermitida.
func (b Bandeja) Pedir(ctx context.Context, p Peticion) (Respuesta, error) {
	if !Permitida(p.Metodo, p.Ruta) {
		return Respuesta{}, fmt.Errorf("%w: %s /%s", ErrNoPermitida, p.Metodo, p.Ruta)
	}
	if len(p.Cuerpo) > MaxCuerpo {
		return Respuesta{}, fmt.Errorf("%w: el cuerpo pasa de %d bytes", ErrNoPermitida, MaxCuerpo)
	}
	if b.Puerto < 1 || b.Puerto > 65535 {
		return Respuesta{}, fmt.Errorf("%w: sin puerto", ErrBandeja)
	}
	q := url.Values{}
	for k, vs := range p.Query {
		if !consultaPermitida[k] {
			continue
		}
		for _, v := range vs {
			if len(v) > maxValorConsulta {
				return Respuesta{}, fmt.Errorf("%w: el parámetro %q es demasiado largo", ErrNoPermitida, k)
			}
			q.Add(k, v)
		}
	}
	u := url.URL{Scheme: "http", Host: net.JoinHostPort(Host, strconv.Itoa(b.Puerto)), Path: "/api/v1/" + p.Ruta, RawQuery: q.Encode()}
	var cuerpo io.Reader
	if len(p.Cuerpo) > 0 {
		cuerpo = strings.NewReader(string(p.Cuerpo))
	}
	req, err := http.NewRequestWithContext(ctx, p.Metodo, u.String(), cuerpo)
	if err != nil {
		return Respuesta{}, fmt.Errorf("%w: %v", ErrBandeja, err)
	}
	if len(p.Cuerpo) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	if usuario, clave, ok := strings.Cut(b.Credencial, ":"); ok {
		req.SetBasicAuth(usuario, clave)
	}
	res, err := b.cliente().Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return Respuesta{}, ctx.Err()
		}
		return Respuesta{}, fmt.Errorf("%w: %s", ErrBandeja, errorRed(err))
	}
	defer res.Body.Close()
	datos, err := io.ReadAll(io.LimitReader(res.Body, MaxRespuesta+1))
	if err != nil {
		return Respuesta{}, fmt.Errorf("%w: %s", ErrBandeja, errorRed(err))
	}
	if len(datos) > MaxRespuesta {
		return Respuesta{}, fmt.Errorf("%w: la respuesta pasa de %d MB", ErrBandeja, MaxRespuesta>>20)
	}
	tipo := res.Header.Get("Content-Type")
	if tipo == "" {
		tipo = "application/octet-stream"
	}
	return Respuesta{Estado: res.StatusCode, Tipo: tipo, Cuerpo: datos, Descarga: descargas.MatchString("/" + p.Ruta)}, nil
}

// Lista comprueba que Mailpit responde (GET info).
func (b Bandeja) Lista(ctx context.Context) error {
	r, err := b.Pedir(ctx, Peticion{Metodo: http.MethodGet, Ruta: "info"})
	if err != nil {
		return err
	}
	if r.Estado != http.StatusOK {
		return fmt.Errorf("%w: info respondió %d", ErrBandeja, r.Estado)
	}
	return nil
}

// errorRed da el motivo de un fallo de red sin repetir la URL de la petición.
func errorRed(err error) string {
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	return err.Error()
}
