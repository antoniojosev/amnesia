package inspector

import (
	"context"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/antoniojosev/amnesia/internal/entorno/puertos"
)

var _ puertos.Inspeccion = (*Inspector)(nil)

var tablaCRC = crc32.MakeTable(crc32.Castagnoli)

// tope copia hasta max bytes de lo que se le escribe y cuenta (y resume con un
// CRC) todo lo demás. Es lo único que el camino de la petición hace con los cuerpos.
//
// Lo escribe quien lee el cuerpo (el transporte puede seguir leyendo la petición
// mientras la respuesta ya llegó) y lo lee quien cierra el registro: de ahí el cerrojo.
type tope struct {
	mu     sync.Mutex
	buf    []byte
	total  int64
	crc    uint32
	max    int
	huella bool
}

func (t *tope) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.total += int64(len(p))
	if t.huella {
		t.crc = crc32.Update(t.crc, tablaCRC, p)
	}
	if hueco := t.max - len(t.buf); hueco > 0 {
		t.buf = append(t.buf, p[:min(len(p), hueco)]...)
	}
	return len(p), nil
}

// foto es lo copiado hasta ahora. El búfer devuelto no cambia aunque se siga escribiendo.
func (t *tope) foto() (buf []byte, total int64, crc uint32, truncado bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.buf[:len(t.buf):len(t.buf)], t.total, t.crc, t.total > int64(len(t.buf))
}

// reservar prepara el búfer al tamaño esperado del cuerpo (acotado) para no
// crecer a base de copias.
func (t *tope) reservar(n int64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if n > 0 && t.buf == nil {
		t.buf = make([]byte, 0, min(n, int64(t.max)))
	}
}

// huellaDe es el resumen del cuerpo completo de una respuesta: «<crc32c>-<bytes>».
// Sirve para saber si dos respuestas tienen el mismo cuerpo sin guardarlo entero.
func huellaDe(crc uint32, total int64) string { return fmt.Sprintf("%08x-%d", crc, total) }

// cuerpoPeticion copia lo que el proxy lee del cuerpo de la petición.
type cuerpoPeticion struct {
	rc io.ReadCloser
	t  *tope
}

func (c *cuerpoPeticion) Read(p []byte) (int, error) {
	n, err := c.rc.Read(p)
	if n > 0 {
		c.t.Write(p[:n])
	}
	return n, err
}

func (c *cuerpoPeticion) Close() error { return c.rc.Close() }

// captura sigue una petición desde que entra al proxy hasta que se entrega la
// respuesta. Implementa puertos.Captura.
type captura struct {
	i      *Inspector
	reg    *registro
	inicio time.Time
	req    *tope
	r      *http.Request
	resp   *tope
	hecha  atomic.Bool
	forz   *forzada // solo en repeticiones
}

// forzada marca una petición que sale de Repetir: se registra aunque el
// inspector esté apagado y lleva el número de la original. id lo rellena Iniciar.
type forzada struct {
	de int64
	id atomic.Int64
	// respondio: la app llegó a mandar sus cabeceras (distingue su respuesta del
	// 502 que escribe el manejador de errores del proxy cuando no hay ninguna).
	respondio atomic.Bool
}

type claveForzada struct{}

// Iniciar implementa puertos.Inspeccion.
func (i *Inspector) Iniciar(slug, ruta string, r *http.Request) puertos.Captura {
	var forz *forzada
	if !i.Activo(slug) {
		f, ok := r.Context().Value(claveForzada{}).(*forzada)
		if !ok {
			return nil
		}
		forz = f
	} else if f, ok := r.Context().Value(claveForzada{}).(*forzada); ok {
		forz = f
	}
	if i.cerrado.Load() {
		return nil
	}
	c := &captura{
		i: i, inicio: time.Now(), r: r,
		reg: &registro{
			ID: i.siguienteID(), Slug: slug, Hora: i.ahora().UTC(), Origen: OrigenProxy,
			Metodo: r.Method, Host: r.Host, Ruta: ruta, ReqCab: r.Header.Clone(),
		},
		req:  &tope{max: MaxCuerpo},
		resp: &tope{max: MaxCuerpo, huella: true},
	}
	if forz != nil {
		c.reg.Origen, c.reg.RepetidaDe = OrigenRepetida, forz.de
		forz.id.Store(c.reg.ID)
		c.forz = forz
	}
	if r.Body != nil && r.Body != http.NoBody && r.ContentLength != 0 {
		c.req.reservar(r.ContentLength)
		r.Body = &cuerpoPeticion{rc: r.Body, t: c.req}
	}
	return c
}

// cerrarPeticion deja en el registro lo que se alcanzó a copiar de la petición.
func (c *captura) cerrarPeticion() {
	buf, total, _, trunc := c.req.foto()
	c.reg.ReqCuerpo, c.reg.ReqTam = buf, total
	// Si la app respondió sin leer todo el cuerpo, lo guardado no es la petición entera.
	c.reg.ReqTrunc = trunc || (c.r.ContentLength > 0 && total < c.r.ContentLength)
	if c.r.ContentLength > total {
		c.reg.ReqTam = c.r.ContentLength
	}
}

// Respuesta implementa puertos.Captura.
func (c *captura) Respuesta(resp *http.Response) {
	if c.forz != nil {
		c.forz.respondio.Store(true)
	}
	c.reg.Estado = resp.StatusCode
	c.reg.RespCab = resp.Header.Clone()
	c.reg.TTFB = time.Since(c.inicio)
	if resp.StatusCode == http.StatusSwitchingProtocols || resp.Body == nil || resp.Body == http.NoBody {
		// Un upgrade (WebSocket) deja de ser HTTP: solo se anota el apretón.
		c.terminar("")
		return
	}
	c.resp.reservar(resp.ContentLength)
	resp.Body = &cuerpoRespuesta{rc: resp.Body, c: c}
}

// Fallo implementa puertos.Captura.
//
// Tras un upgrade (101) el registro ya se encoló y el escritor puede estar
// leyéndolo: httputil.ReverseProxy aún puede llamar al manejador de errores si
// falla el apretón. Por eso no se toca el registro antes de ganar la marca de
// «hecha» (la comprobación y las escrituras van juntas en terminarCon).
func (c *captura) Fallo(err error) {
	estado, motivo := http.StatusBadGateway, "el entorno no responde"
	switch {
	case errors.Is(err, context.Canceled):
		motivo = "el cliente cerró la conexión"
	case errors.Is(err, context.DeadlineExceeded):
		estado, motivo = http.StatusGatewayTimeout, "la app no respondió a tiempo"
	}
	c.terminarCon(motivo, func() {
		c.reg.Estado = estado
		c.reg.TTFB = time.Since(c.inicio)
	})
}

// terminar completa el registro y lo encola, una sola vez.
func (c *captura) terminar(motivo string) { c.terminarCon(motivo, nil) }

// terminarCon es terminar con un paso previo (antes) que solo corre si esta
// llamada es la que cierra el registro: quien llega tarde no escribe nada.
func (c *captura) terminarCon(motivo string, antes func()) {
	if !c.hecha.CompareAndSwap(false, true) {
		return
	}
	if antes != nil {
		antes()
	}
	c.cerrarPeticion()
	buf, total, crc, trunc := c.resp.foto()
	c.reg.RespCuerpo, c.reg.RespTam, c.reg.RespTrunc = buf, total, trunc
	c.reg.RespHuella = huellaDe(crc, total)
	c.reg.Dur = time.Since(c.inicio)
	c.reg.Error = motivo
	c.i.encolar(c.reg)
}

// cuerpoRespuesta copia lo que el proxy entrega del cuerpo de la respuesta y
// completa el registro al llegar al final o al cerrarse.
type cuerpoRespuesta struct {
	rc  io.ReadCloser
	c   *captura
	eof bool
}

func (b *cuerpoRespuesta) Read(p []byte) (int, error) {
	n, err := b.rc.Read(p)
	if n > 0 {
		b.c.resp.Write(p[:n])
	}
	switch {
	case err == nil:
	case errors.Is(err, io.EOF):
		b.eof = true
		b.c.terminar("")
	default:
		b.c.terminar("la respuesta se cortó")
	}
	return n, err
}

func (b *cuerpoRespuesta) Close() error {
	err := b.rc.Close()
	if !b.eof {
		b.c.terminar("la respuesta se cortó")
	}
	return err
}

func crc32Bytes(b []byte) uint32 { return crc32.Checksum(b, tablaCRC) }
