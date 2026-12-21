// Package salida convierte lo que una terminal escribió en texto para el agente:
// emula la pantalla (para los programas que redibujan: barras de progreso, TUIs),
// tacha los secretos y recorta a lo útil (los errores y el resumen de las
// pruebas). No sabe de terminales vivas ni de comandos: recibe bytes y devuelve
// líneas.
package salida

import (
	"bytes"
	"io"
	"regexp"
	"strings"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/vt"
)

const (
	// maxEmular es lo más que se pasa al emulador: de una salida enorme solo
	// importa el final, y emular megas cuesta tiempo de CPU en cada consulta.
	maxEmular = 1 << 20
	// anchoMin es el ancho mínimo del emulador. Con el de una terminal estrecha, una
	// línea larga se parte en dos y un secreto o un mensaje de error quedaría
	// cortado; un emulador más ancho no estorba a los programas que dibujan (lo que
	// sobra queda en blanco).
	anchoMin = 200
	// altoMin es el alto mínimo del emulador.
	altoMin = 24
	// lineasAtras es cuántas líneas se guardan por detrás de la pantalla.
	lineasAtras = 20000
)

// centinela marca el final de las respuestas del emulador en su tubería de entrada.
var centinela = []byte("\x00amnesia-fin-pantalla\x00")

// Pantalla devuelve como líneas de texto lo que la terminal mostraría tras recibir
// raw: el historial que se salió por arriba más la pantalla (o solo la pantalla
// alternativa si el programa usa una). Sin espacios al final de cada línea ni
// líneas vacías al final. cols y rows son el tamaño de la terminal real.
func Pantalla(raw []byte, cols, rows int) (lineas []string) {
	if len(raw) > maxEmular {
		raw = raw[len(raw)-maxEmular:]
		if i := bytes.IndexByte(raw, '\n'); i >= 0 { // no arrancar a mitad de una secuencia
			raw = raw[i+1:]
		}
	}
	rows = max(rows, altoMin)
	// El emulador tarda por línea: lo que pase del historial más la pantalla se
	// perdería igual, así que no se emula (350k líneas cortas son segundos).
	raw = ultimasLineas(raw, lineasAtras+rows)
	// El emulador es una dependencia de terceros que procesa bytes ajenos: si falla,
	// el agente recibe un texto plano aproximado en vez de nada.
	defer func() {
		if r := recover(); r != nil {
			lineas = textoPlano(raw)
		}
	}()
	return emular(raw, max(cols, anchoMin), rows)
}

// ultimasLineas deja de raw sus últimas n líneas completas, más la que quede a
// medias al final (todo, si tiene menos).
func ultimasLineas(raw []byte, n int) []byte {
	fin := len(raw)
	for n++; n > 0; n-- {
		i := bytes.LastIndexByte(raw[:fin], '\n')
		if i < 0 {
			return raw
		}
		fin = i
	}
	return raw[fin+1:]
}

func emular(raw []byte, cols, rows int) []string {
	em := vt.NewEmulator(cols, rows)
	em.SetScrollbackSize(lineasAtras)
	// El emulador contesta a las consultas del programa (DA1, DSR, colores…) por su
	// tubería de entrada y se bloquea si nadie la lee. Aquí no hay a quién
	// contestarle: se descarta. Se lee en bucle con Read y se para al ver un
	// centinela, en vez de cerrar el emulador con una lectura en curso: Read y
	// Close comparten el campo closed del emulador sin sincronizar (carrera de
	// datos). Close va al final, cuando ya no queda ninguna lectura.
	hecho := make(chan struct{})
	go func() {
		defer close(hecho)
		buf := make([]byte, 4096)
		var cola []byte // el final de lo leído, por si el centinela llega partido
		for {
			n, err := em.Read(buf)
			cola = append(cola, buf[:n]...)
			if bytes.Contains(cola, centinela) {
				return
			}
			if keep := len(centinela) - 1; len(cola) > keep {
				cola = cola[len(cola)-keep:]
			}
			if err != nil {
				return
			}
		}
	}()
	func() {
		// El centinela va por la misma tubería que las respuestas y detrás de todas
		// ellas: al leerlo, la goroutine sabe que ya no hay más que descartar. Va en
		// un defer para que, si el emulador entra en pánico escribiendo, la goroutine
		// no se quede esperando para siempre.
		defer func() {
			_, _ = io.WriteString(em.InputPipe(), string(centinela))
			<-hecho
		}()
		_, _ = em.Write(raw)
	}()
	var out []string
	if !em.IsAltScreen() {
		if sb := em.Scrollback(); sb != nil {
			for _, l := range sb.Lines() {
				out = append(out, textoLinea(l))
			}
		}
	}
	for y := 0; y < em.Height(); y++ {
		var b strings.Builder
		for x := 0; x < em.Width(); {
			c := em.CellAt(x, y)
			if c == nil {
				break
			}
			if c.Content == "" {
				b.WriteByte(' ')
				x++
				continue
			}
			b.WriteString(c.Content)
			x += max(c.Width, 1)
		}
		out = append(out, strings.TrimRight(b.String(), " \t"))
	}
	_ = em.Close()
	for len(out) > 0 && out[len(out)-1] == "" {
		out = out[:len(out)-1]
	}
	return out
}

func textoLinea(l uv.Line) string {
	var b strings.Builder
	for x := 0; x < len(l); {
		c := &l[x]
		if c.Content == "" {
			b.WriteByte(' ')
			x++
			continue
		}
		b.WriteString(c.Content)
		x += max(c.Width, 1)
	}
	return strings.TrimRight(b.String(), " \t")
}

var reEscapes = regexp.MustCompile("\x1b\\][^\x07\x1b]*(?:\x07|\x1b\\\\)|\x1b\\[[0-9;?<>=! ]*[ -/]*[@-~]|\x1b[()][0-9A-B]|\x1b[=>78DEHM]")

// textoPlano es el recurso si el emulador falla: quita los escapes y deja el
// resultado de los retornos de carro (la última escritura de cada línea gana).
func textoPlano(raw []byte) []string {
	s := reEscapes.ReplaceAllString(string(raw), "")
	var out []string
	for _, l := range strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n") {
		if i := strings.LastIndexByte(l, '\r'); i >= 0 && i < len(l)-1 {
			l = l[i+1:]
		}
		l = strings.Map(func(r rune) rune {
			if r < ' ' && r != '\t' {
				return -1
			}
			return r
		}, l)
		out = append(out, strings.TrimRight(l, " \t"))
	}
	for len(out) > 0 && out[len(out)-1] == "" {
		out = out[:len(out)-1]
	}
	return out
}
