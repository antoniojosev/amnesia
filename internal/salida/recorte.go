package salida

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/antoniojosev/amnesia/internal/sensor"
)

// MaxLineasUtiles es lo más que se entrega de la salida de un comando: las
// líneas con los errores y el resumen, no el torrente completo.
const MaxLineasUtiles = 40

// lineasDeCola es cuántas de las últimas líneas se conservan siempre: casi todo
// comando termina con su resumen (el «FAIL» de go test, el «Tests:» de jest, el
// «make: *** Error 2»).
const lineasDeCola = 10

// marcaClave es lo que queda de una clave privada tachada.
const marcaClave = "[clave privada tachada]"

var (
	// reResumen reconoce las líneas de resumen y de fallo de los ejecutores de
	// pruebas y de make más comunes.
	reResumen = regexp.MustCompile(`(?i)^\s*(?:---\s*(?:FAIL|PASS)|FAIL\b|ok\s+\S+\s+[\d.]+s|PASS\b|panic:|make(?:\[\d+\])?:\s+\*\*\*|npm ERR!|Tests?:|Test Suites?:|Ran \d+ tests?|test result:|FAILED\b|ERROR\b|={3,}.*\b(?:passed|failed|errors?)\b|\d+ (?:passed|failed|failing|passing)\b)|\bexit status [1-9]|\b[1-9]\d* (?:tests? |specs? )?(?:failed|failing)\b`)
	// reError reconoce una línea que cuenta un error.
	reError = regexp.MustCompile(`(?i)\b(?:error|errors|fatal|panic|exception|traceback|segfault|segmentation fault|undefined|cannot|can't|could not|no such file|not found|denied|refused|timed out|killed|assertion|failed|failure)\b|✗|✘|^\s*E\s{2,}|\bFAIL\b`)
	// reFalloFuerte es lo bastante inequívoco para dar un comando por fallido cuando
	// la shell no dijo su código. Más estrecho que reError a propósito: «0 errors»
	// no es un fallo.
	reFalloFuerte = regexp.MustCompile(`(?i)(?:^|\s)(?:error|fatal|panic)\b\s*[:\[]|---\s*FAIL|^\s*FAIL\b|\bFAILED\b|Traceback \(most recent call last\)|make(?:\[\d+\])?:\s+\*\*\*|npm ERR!|exit status [1-9]|command not found|segmentation fault|\b[1-9]\d* (?:tests? |specs? )?(?:failed|failing)\b|test result: FAILED`)

	reInicioClave = regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY(?: BLOCK)?-----`)
	reFinClave    = regexp.MustCompile(`-----END [A-Z0-9 ]*PRIVATE KEY(?: BLOCK)?-----`)
)

// Tachar tapa los secretos de cada línea con los patrones del inspector del
// entorno (nombres como token, password o api-key, claves con prefijo conocido,
// credenciales dentro de una URL) y los bloques de clave privada PEM enteros.
// Devuelve una copia: no modifica las líneas recibidas.
func Tachar(lineas []string) []string {
	out := make([]string, 0, len(lineas))
	dentro := false
	for _, l := range lineas {
		switch {
		case dentro:
			if reFinClave.MatchString(l) {
				dentro = false
			}
		case reInicioClave.MatchString(l):
			out = append(out, marcaClave)
			dentro = !reFinClave.MatchString(l)
		default:
			out = append(out, sensor.Tachar(l))
		}
	}
	return out
}

// HayFallo dice si la salida delata que el comando falló (lo que se usa cuando la
// shell no marcó el código de salida).
func HayFallo(lineas []string) bool {
	for _, l := range lineas {
		if reFalloFuerte.MatchString(l) {
			return true
		}
	}
	return false
}

// Util deja lo que sirve para razonar de la salida de un comando: sin líneas en
// blanco y, si pasa de tope líneas, con la cola (donde suele estar el resumen),
// las líneas de resumen y de fallo y los errores con la línea que los sigue, en
// su orden y con una marca donde se omitió algo. omitidas cuenta las líneas que
// no entraron.
func Util(lineas []string, tope int) (out []string, omitidas int) {
	if tope <= 0 {
		tope = MaxLineasUtiles
	}
	var ls []string
	for _, l := range lineas {
		if strings.TrimSpace(l) != "" {
			ls = append(ls, l)
		}
	}
	if len(ls) <= tope {
		return ls, 0
	}
	n := len(ls)
	elegida := make([]bool, n)
	total := 0
	tomar := func(i int) {
		if i >= 0 && i < n && !elegida[i] && total < tope {
			elegida[i] = true
			total++
		}
	}
	for i := max(n-lineasDeCola, 0); i < n; i++ {
		tomar(i)
	}
	for i, l := range ls {
		if reResumen.MatchString(l) {
			tomar(i)
		}
	}
	for i, l := range ls {
		if reError.MatchString(l) {
			tomar(i)
			if i+1 < n && !reError.MatchString(ls[i+1]) {
				tomar(i + 1)
			}
		}
	}
	hueco := 0
	for i, l := range ls {
		if !elegida[i] {
			hueco++
			continue
		}
		if hueco > 0 {
			out = append(out, fmt.Sprintf("… (%d líneas omitidas) …", hueco))
			omitidas += hueco
			hueco = 0
		}
		out = append(out, l)
	}
	if hueco > 0 {
		out = append(out, fmt.Sprintf("… (%d líneas omitidas) …", hueco))
		omitidas += hueco
	}
	return out, omitidas
}

// LineaTecleada saca de los bytes que van entre el prompt y el Enter (marcas 133
// B a C) lo que la persona escribió: sin escapes, con las correcciones con
// retroceso aplicadas, en una línea. Lo que la shell repinta al editar (cursor,
// autosugerencias) solo se aproxima.
func LineaTecleada(raw []byte) string {
	// El Enter que cierra la línea llega como «\r\n» antes de la marca de inicio.
	s := strings.TrimRight(reEscapes.ReplaceAllString(string(raw), ""), "\r\n")
	var linea []rune
	for _, r := range s {
		switch r {
		case '\b', 0x7f:
			if len(linea) > 0 {
				linea = linea[:len(linea)-1]
			}
		case '\r': // la shell repinta la línea desde el principio
			linea = linea[:0]
		case '\n':
		default:
			if r >= ' ' || r == '\t' {
				linea = append(linea, r)
			}
		}
	}
	return strings.Join(strings.Fields(string(linea)), " ")
}
