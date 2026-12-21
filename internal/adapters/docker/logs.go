package docker

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"time"
)

// idContenedorRe es la forma de un id de contenedor: hexadecimal, corto o largo.
// Se comprueba antes de ponerlo en una ruta de la API.
var idContenedorRe = regexp.MustCompile(`^[a-f0-9]{12,64}$`)

// OpcionesLogs acota qué se trae del log de un contenedor.
type OpcionesLogs struct {
	// Cola son las últimas líneas que se traen (0 = todas las que haya).
	Cola int
	// Desde trae solo lo posterior a esta hora (cero = sin límite).
	Desde time.Time
	// Seguir mantiene la conexión abierta y entrega lo nuevo hasta que el
	// contenedor termina o se cancela el contexto.
	Seguir bool
	// Marcas antepone a cada línea su hora (RFC 3339 con nanosegundos y un espacio).
	Marcas bool
}

// Logs devuelve stdout y stderr de un contenedor como un solo flujo de texto,
// ya sin el encabezado de multiplexado que Docker usa cuando el contenedor no
// tiene TTY. El llamador cierra el lector. Con Seguir, la conexión no tiene tope
// de tiempo propio: la corta el contexto.
func (c *Cliente) Logs(ctx context.Context, id string, o OpcionesLogs) (io.ReadCloser, error) {
	if !idContenedorRe.MatchString(id) {
		return nil, fmt.Errorf("docker: id de contenedor inválido")
	}
	tty, err := c.conTTY(ctx, id)
	if err != nil {
		return nil, err
	}
	q := url.Values{"stdout": {"1"}, "stderr": {"1"}}
	if o.Cola > 0 {
		q.Set("tail", strconv.Itoa(o.Cola))
	}
	if !o.Desde.IsZero() {
		q.Set("since", strconv.FormatFloat(float64(o.Desde.UnixNano())/1e9, 'f', 3, 64))
	}
	if o.Seguir {
		q.Set("follow", "1")
	}
	if o.Marcas {
		q.Set("timestamps", "1")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://docker/containers/"+id+"/logs?"+q.Encode(), nil)
	if err != nil {
		return nil, err
	}
	res, err := c.largo.Do(req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode != http.StatusOK {
		res.Body.Close()
		return nil, fmt.Errorf("docker logs %s: %s", id, res.Status)
	}
	if tty {
		return res.Body, nil
	}
	return &desmultiplexado{r: bufio.NewReaderSize(res.Body, 64<<10), c: res.Body}, nil
}

// conTTY dice si el contenedor tiene TTY (su log llega sin multiplexar).
func (c *Cliente) conTTY(ctx context.Context, id string) (bool, error) {
	b, err := c.get(ctx, "/containers/"+id+"/json", nil)
	if err != nil {
		return false, err
	}
	var v struct {
		Config struct {
			Tty bool `json:"Tty"`
		} `json:"Config"`
	}
	if err := json.Unmarshal(b, &v); err != nil {
		return false, fmt.Errorf("docker: respuesta inválida: %w", err)
	}
	return v.Config.Tty, nil
}

// maxMarco acota un marco del flujo multiplexado: un marco más grande no es de
// Docker y se corta la lectura en vez de reservar memoria sin límite.
const maxMarco = 16 << 20

// desmultiplexado lee el formato de Docker para contenedores sin TTY: marcos de
// 8 bytes de encabezado (flujo, tres ceros, tamaño en 32 bits big endian) y su
// contenido. Entrega solo el contenido, de stdout y stderr mezclados en orden.
type desmultiplexado struct {
	r      *bufio.Reader
	c      io.Closer
	resto  int // bytes que faltan del marco en curso
	cabeza [8]byte
}

func (d *desmultiplexado) Read(p []byte) (int, error) {
	for d.resto == 0 {
		if _, err := io.ReadFull(d.r, d.cabeza[:]); err != nil {
			return 0, err
		}
		n := binary.BigEndian.Uint32(d.cabeza[4:])
		if n > maxMarco {
			return 0, fmt.Errorf("docker: marco de log de %d bytes", n)
		}
		d.resto = int(n)
	}
	if len(p) > d.resto {
		p = p[:d.resto]
	}
	n, err := d.r.Read(p)
	d.resto -= n
	return n, err
}

func (d *desmultiplexado) Close() error { return d.c.Close() }
