package inspector

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"
)

// TopeRepetir es lo más que espera Repetir a la respuesta de la app.
const TopeRepetir = 30 * time.Second

// Detalle es una petición guardada completa, con las cabeceras enmascaradas.
type Detalle struct {
	Resumen
	// ReqCabeceras y RespCabeceras llevan los valores sensibles tapados
	// (Authorization, Cookie, tokens…): el disco tampoco guarda los reales.
	ReqCabeceras  http.Header `json:"req_cabeceras"`
	ReqCuerpo     Cuerpo      `json:"req_cuerpo"`
	RespCabeceras http.Header `json:"resp_cabeceras"`
	RespCuerpo    Cuerpo      `json:"resp_cuerpo"`
	// Repetible: la petición se puede enviar de nuevo (su cuerpo se guardó entero).
	Repetible bool `json:"repetible"`
	// SinValor son las cabeceras sensibles de la petición cuyo valor real ya no
	// está (los valores sensibles solo viven en memoria: se pierden al reiniciar
	// el daemon). Repetir las omite, a menos que la persona aporte el valor.
	SinValor []string `json:"cabeceras_sin_valor,omitempty"`
	// ConsultaSinValor son los parámetros sensibles de la consulta («token»,
	// «api_key»…) cuyo valor real ya no está: la ruta se guarda con ellos tapados
	// y los reales solo viven en memoria. Repetir los omite.
	ConsultaSinValor []string `json:"consulta_sin_valor,omitempty"`
}

// Detalle devuelve una petición guardada del entorno.
func (i *Inspector) Detalle(ctx context.Context, slug string, id int64) (Detalle, error) {
	if err := i.Vaciar(ctx); err != nil {
		return Detalle{}, err
	}
	r, err := i.obtener(ctx, slug, id)
	if err != nil {
		return Detalle{}, err
	}
	return Detalle{
		Resumen: Resumen{
			ID: r.ID, Hora: r.Hora, Origen: r.Origen, Webhook: r.Webhook, RepetidaDe: r.RepetidaDe,
			Metodo: r.Metodo, Host: r.Host, Ruta: enmascararRuta(r.Ruta), Estado: r.Estado,
			ReqTam: r.ReqTam, RespTam: r.RespTam, TTFBMS: ms(r.TTFB.Microseconds()), DuracionMS: ms(r.Dur.Microseconds()), Error: r.Error,
		},
		ReqCabeceras:     enmascararCabeceras(r.ReqCab),
		ReqCuerpo:        cuerpoDe(r.ReqCuerpo, r.ReqTam, r.ReqTrunc),
		RespCabeceras:    enmascararCabeceras(r.RespCab),
		RespCuerpo:       cuerpoDe(r.RespCuerpo, r.RespTam, r.RespTrunc),
		Repetible:        !r.ReqTrunc,
		SinValor:         i.sinValor(r),
		ConsultaSinValor: i.consultaSinValor(r),
	}, nil
}

// sinValor son los nombres de las cabeceras sensibles de la petición cuyo valor
// real no se recuerda, en orden.
func (i *Inspector) sinValor(r *registro) []string {
	reales := i.secretos.de(r.Slug, r.ID)
	var out []string
	for k := range r.ReqCab {
		if _, ok := reales[k]; sensible(k) && !ok {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

// consultaSinValor son los nombres de los parámetros sensibles de la consulta
// cuyo valor real no se recuerda.
func (i *Inspector) consultaSinValor(r *registro) []string {
	if _, ok := i.secretos.rutaReal(r.Slug, r.ID); ok {
		return nil
	}
	_, nombres := quitarEnmascarados(r.Ruta)
	sort.Strings(nombres)
	return nombres
}

// Repeticion es el resultado de repetir una petición.
type Repeticion struct {
	// ID es el número con el que quedó guardada la repetición.
	ID         int64 `json:"id"`
	RepetidaDe int64 `json:"repetida_de"`
	Estado     int   `json:"estado"`
	// Igual: la respuesta tiene el mismo estado, el mismo Content-Type y el mismo
	// cuerpo (completo, no solo lo guardado) que la de la petición original.
	Igual          bool        `json:"igual"`
	EstadoOriginal int         `json:"estado_original"`
	RespCabeceras  http.Header `json:"resp_cabeceras"`
	RespCuerpo     Cuerpo      `json:"resp_cuerpo"`
	DuracionMS     float64     `json:"duracion_ms"`
	// CabecerasOmitidas son las cabeceras sensibles que se enviaron sin valor
	// porque ya no se recuerda y no se aportó (la respuesta puede diferir).
	CabecerasOmitidas []string `json:"cabeceras_omitidas,omitempty"`
	// ConsultaOmitida son los parámetros sensibles de la consulta que no se
	// enviaron porque su valor real ya no se recuerda.
	ConsultaOmitida []string `json:"consulta_omitida,omitempty"`
	// Error, si no está vacío, dice que la respuesta de la app no llegó entera
	// (la app cortó la conexión a mitad del cuerpo, o no terminó dentro de
	// TopeRepetir, como un flujo SSE). Lo recibido hasta entonces va en el resto
	// de los campos y Igual es siempre falso.
	Error string `json:"error,omitempty"`
}

// Límites de las cabeceras que la persona aporta al repetir.
const (
	maxCabecerasAportadas = 32
	maxValorCabecera      = 8 << 10
)

var nombreCabeceraRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,63}$`)

// cabecerasAportadas valida las cabeceras que llegan con la petición de repetir.
func cabecerasAportadas(m map[string]string) (http.Header, error) {
	if len(m) > maxCabecerasAportadas {
		return nil, fmt.Errorf("%w: como mucho %d cabeceras", ErrPeticion, maxCabecerasAportadas)
	}
	h := make(http.Header, len(m))
	for k, v := range m {
		if !nombreCabeceraRe.MatchString(k) {
			return nil, fmt.Errorf("%w: nombre de cabecera inválido", ErrPeticion)
		}
		if len(v) > maxValorCabecera || strings.ContainsAny(v, "\r\n\x00") {
			return nil, fmt.Errorf("%w: valor inválido para la cabecera %q", ErrPeticion, k)
		}
		h.Set(k, v)
	}
	return h, nil
}

// cabecerasQueNoSeRepiten son las que describen la conexión o el mensaje y no la
// petición: las rearma el proxy y el transporte.
var cabecerasQueNoSeRepiten = []string{
	"Connection", "Proxy-Connection", "Keep-Alive", "Te", "Trailer", "Transfer-Encoding", "Upgrade",
	"Content-Length", "Host", "Expect",
}

// Repetir envía de nuevo la petición guardada a la app del entorno, por el propio
// proxy (que decide el puerto por el slug), y devuelve su respuesta. La repetición
// queda guardada como una petición más (origen «repetida»), esté o no activo el
// inspector.
//
// Una petición del proxy se repite a su misma ruta. Un webhook no tiene ruta en la
// app: rutaApp dice a cuál reenviarlo (ruta absoluta de la app, sin esquema ni
// host; nunca bajo /_amnesia/). Para el resto rutaApp no se admite.
//
// La petición llega a la app igual que la primera vez: si entró por
// <slug>.localhost se repite por ese nombre; si entró por el prefijo /e/<slug>/
// (u otro host que no es de un entorno) se repite por el prefijo y con el mismo
// Host, con lo que la app ve el mismo Host y el mismo X-Forwarded-Prefix.
//
// Los valores de las cabeceras sensibles no están en el disco: se usan los que el
// inspector recuerda en memoria y, encima, los que aporte la persona
// (aportadas, nombre → valor). Sin valor, la cabecera se omite y se dice.
func (i *Inspector) Repetir(ctx context.Context, slug string, id int64, rutaApp string, aportadas map[string]string) (Repeticion, error) {
	if i.Proxy == nil {
		return Repeticion{}, ErrNoDisponible
	}
	propias, err := cabecerasAportadas(aportadas)
	if err != nil {
		return Repeticion{}, err
	}
	if err := i.Vaciar(ctx); err != nil {
		return Repeticion{}, err
	}
	orig, err := i.obtener(ctx, slug, id)
	if err != nil {
		return Repeticion{}, err
	}
	if orig.ReqTrunc {
		return Repeticion{}, fmt.Errorf("%w: el cuerpo de la petición pasó de %d KB y no se guardó entero", ErrNoRepetible, MaxCuerpo>>10)
	}
	ruta := orig.Ruta
	var consultaOmitida []string
	switch {
	case orig.Origen == OrigenWebhook:
		if rutaApp == "" {
			return Repeticion{}, fmt.Errorf("%w: un webhook no tiene ruta en la app; indica a cuál reenviarlo", ErrPeticion)
		}
		if ruta, err = rutaValida(rutaApp); err != nil {
			return Repeticion{}, err
		}
	case rutaApp != "":
		return Repeticion{}, fmt.Errorf("%w: solo un webhook se reenvía a otra ruta", ErrPeticion)
	default:
		// La ruta guardada lleva tapados los valores sensibles de la consulta: los
		// reales, si siguen en memoria; si no, esos parámetros no se envían.
		if real, ok := i.secretos.rutaReal(orig.Slug, orig.ID); ok {
			ruta = real
		} else {
			ruta, consultaOmitida = quitarEnmascarados(ruta)
			sort.Strings(consultaOmitida)
		}
	}

	u, err := url.ParseRequestURI(ruta)
	if err != nil {
		return Repeticion{}, fmt.Errorf("%w: la ruta guardada no sirve", ErrNoRepetible)
	}
	host, destino := destinoDeRepeticion(slug, orig.Host, u.RequestURI())
	rctx, cancel := context.WithTimeout(ctx, TopeRepetir)
	defer cancel()
	forz := &forzada{de: orig.ID}
	rctx = contextoForzada(rctx, forz)
	req, err := http.NewRequestWithContext(rctx, orig.Metodo, "http://"+host+destino, nil)
	if err != nil {
		return Repeticion{}, fmt.Errorf("%w: %w", ErrNoRepetible, err)
	}
	req.Host = host
	req.Header = orig.ReqCab.Clone()
	if req.Header == nil {
		req.Header = http.Header{}
	}
	omitidas := i.ponerSecretos(req.Header, orig, propias)
	for _, c := range cabecerasQueNoSeRepiten {
		req.Header.Del(c)
	}
	if len(orig.ReqCuerpo) > 0 {
		req.Body = io.NopCloser(bytes.NewReader(orig.ReqCuerpo))
		req.ContentLength = int64(len(orig.ReqCuerpo))
		cuerpo := orig.ReqCuerpo
		req.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(cuerpo)), nil }
	}
	req.RemoteAddr = "127.0.0.1:0"

	rec := &grabadora{cab: http.Header{}, t: &tope{max: MaxCuerpo, huella: true}}
	inicio := time.Now()
	cortada := i.servir(rec, req)
	dur := time.Since(inicio)
	if forz.id.Load() == 0 {
		// El proxy no llegó a la app (el entorno no tiene destino): no hay nada guardado.
		return Repeticion{}, ErrSinEntorno
	}
	// El plazo (TopeRepetir o el contexto de la API) venció antes de que la app
	// mandara sus cabeceras: lo único que hay en la grabadora es el 502 que escribe
	// el manejador de errores del proxy, no una respuesta de la app.
	if err := rctx.Err(); err != nil && !forz.respondio.Load() {
		if !errors.Is(err, context.DeadlineExceeded) {
			return Repeticion{}, fmt.Errorf("repetición cancelada: %w", err)
		}
		return Repeticion{
			ID: forz.id.Load(), RepetidaDe: orig.ID, Estado: http.StatusGatewayTimeout, EstadoOriginal: orig.Estado,
			RespCabeceras:     http.Header{},
			RespCuerpo:        cuerpoDe(nil, 0, false),
			DuracionMS:        ms(dur.Microseconds()),
			CabecerasOmitidas: omitidas,
			ConsultaOmitida:   consultaOmitida,
			Error:             "la app no respondió a tiempo y se dejó de esperar",
		}, nil
	}
	var errResp string
	if cortada {
		errResp = "la respuesta de la app se cortó antes de terminar"
		if errors.Is(rctx.Err(), context.DeadlineExceeded) {
			errResp = fmt.Sprintf("la respuesta de la app no terminó en %d s y se cortó", int(TopeRepetir/time.Second))
		}
	}
	estado := rec.estado
	if estado == 0 {
		estado = http.StatusOK
	}
	buf, total, crc, trunc := rec.t.foto()
	igual := !cortada && estado == orig.Estado &&
		rec.cab.Get("Content-Type") == orig.RespCab.Get("Content-Type") &&
		huellaDe(crc, total) == orig.RespHuella
	return Repeticion{
		ID: forz.id.Load(), RepetidaDe: orig.ID, Estado: estado, Igual: igual, EstadoOriginal: orig.Estado,
		RespCabeceras:     enmascararCabeceras(rec.cab),
		RespCuerpo:        cuerpoDe(buf, total, trunc),
		DuracionMS:        ms(dur.Microseconds()),
		CabecerasOmitidas: omitidas,
		ConsultaOmitida:   consultaOmitida,
		Error:             errResp,
	}, nil
}

// servir pasa la petición por el proxy y dice si la respuesta de la app quedó a
// medias. Con un contexto que viene del servidor HTTP (el de la petición a la
// API), httputil.ReverseProxy aborta con panic(http.ErrAbortHandler) cuando
// falla la copia del cuerpo (la app cortó la conexión, o venció el tope en una
// respuesta en flujo): net/http lo traga en un handler, pero aquí cortaría la
// propia API. Cualquier otro pánico se propaga.
func (i *Inspector) servir(rec *grabadora, req *http.Request) (cortada bool) {
	defer func() {
		if v := recover(); v != nil {
			if v != http.ErrAbortHandler {
				panic(v)
			}
			cortada = true
		}
	}()
	i.Proxy.ServeHTTP(rec, req)
	return false
}

// ponerSecretos devuelve a h (las cabeceras guardadas, con lo sensible tapado)
// los valores reales: los aportados por la persona y, si no, los que el
// inspector recuerda. Las sensibles sin valor se quitan; devuelve sus nombres.
func (i *Inspector) ponerSecretos(h http.Header, orig *registro, aportadas http.Header) []string {
	reales := i.secretos.de(orig.Slug, orig.ID)
	var omitidas []string
	for k := range h {
		if !sensible(k) {
			continue
		}
		if vs, ok := aportadas[k]; ok {
			h[k] = vs
		} else if vs, ok := reales[k]; ok {
			h[k] = vs
		} else {
			delete(h, k)
			omitidas = append(omitidas, k)
		}
	}
	for k, vs := range aportadas {
		h[k] = vs
	}
	sort.Strings(omitidas)
	return omitidas
}

// destinoDeRepeticion decide cómo se repite una petición: el Host con el que se
// envía y la ruta (con consulta) que ve el proxy. Por <slug>.localhost si así
// llegó la original (o no se sabe); por el prefijo /e/<slug> y con el Host
// original si llegó por ahí. Un host «*.localhost» que no es el del entorno no se
// copia: el proxy lo enrutaría a otro entorno, y el destino lo decide el slug.
func destinoDeRepeticion(slug, hostOrig, rutaApp string) (host, ruta string) {
	sinPuerto, puerto := hostOrig, ""
	if h, p, err := net.SplitHostPort(hostOrig); err == nil {
		sinPuerto, puerto = h, p
	}
	sinPuerto = strings.ToLower(strings.TrimSuffix(sinPuerto, "."))
	if hostOrig != "" && sinPuerto != "" && !strings.HasSuffix(sinPuerto, ".localhost") {
		return hostOrig, "/e/" + slug + rutaApp
	}
	host = slug + ".localhost"
	if puerto != "" {
		host = net.JoinHostPort(host, puerto)
	}
	return host, rutaApp
}

// rutaValida comprueba la ruta de reenvío de un webhook: absoluta, de la app
// (sin esquema, host ni «//»), sin caracteres de control y fuera de /_amnesia/.
func rutaValida(s string) (string, error) {
	if !strings.HasPrefix(s, "/") || strings.HasPrefix(s, "//") || strings.ContainsAny(s, "\\\r\n\x00 ") {
		return "", fmt.Errorf("%w: la ruta debe ser absoluta (/…) y sin host", ErrPeticion)
	}
	u, err := url.ParseRequestURI(s)
	if err != nil || u.Host != "" || u.Scheme != "" {
		return "", fmt.Errorf("%w: la ruta no es válida", ErrPeticion)
	}
	if strings.HasPrefix(strings.ToLower(u.Path), "/_amnesia/") {
		return "", fmt.Errorf("%w: /_amnesia/ es de amnesia, no de la app", ErrPeticion)
	}
	return s, nil
}

func contextoForzada(ctx context.Context, f *forzada) context.Context {
	return context.WithValue(ctx, claveForzada{}, f)
}

// grabadora es el ResponseWriter con el que Repetir recibe la respuesta del
// proxy: estado, cabeceras y el cuerpo con tope.
type grabadora struct {
	cab    http.Header
	estado int
	t      *tope
}

func (g *grabadora) Header() http.Header { return g.cab }

func (g *grabadora) WriteHeader(codigo int) {
	if g.estado == 0 && codigo >= 200 {
		g.estado = codigo
	}
}

func (g *grabadora) Write(p []byte) (int, error) {
	if g.estado == 0 {
		g.estado = http.StatusOK
	}
	return g.t.Write(p)
}

// Flush existe para que el proxy pueda vaciar respuestas en flujo; aquí no hay a quién.
func (g *grabadora) Flush() {}
