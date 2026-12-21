// Package logs unifica los logs del entorno de una tarjeta: los archivos que
// escriben los procesos que lanza amnesia (nivel proceso, compose y receta), el
// log de los contenedores con la etiqueta de la tarjeta (Docker, por su socket)
// y un anillo en memoria con lo último de todo eso, ordenado por llegada. Sobre
// el anillo hay lectura con filtros, suscripción en vivo (la usa el WebSocket) y
// búsqueda; los archivos se buscan completos sin cargarlos en memoria.
//
// Nada aquí ejecuta comandos ni arma rutas con texto de quien consulta: los
// archivos y contenedores los decide quien monta la colección, y lo que llega de
// fuera (miembro, nivel, texto a buscar) solo filtra o se compara.
package logs

import (
	"bytes"
	"regexp"
	"time"
	"unicode/utf8"
)

// Niveles que resalta la clasificación. Una línea sin ninguno es normal.
const (
	NivelError = "error"
	NivelAviso = "aviso"
)

// maxLinea acota una línea: lo que pasa de aquí se corta (un volcado binario o
// un JSON de megas no tiene por qué ocupar el anillo ni la pantalla).
const maxLinea = 16 << 10

// Linea es una línea de log de un miembro del entorno.
type Linea struct {
	// Seq crece con cada línea que entra al anillo de la colección; sirve para
	// pedir «lo posterior a» y para no repetir al combinar una lectura con la suscripción.
	Seq     uint64    `json:"seq"`
	Miembro string    `json:"miembro"`
	Hora    time.Time `json:"hora,omitzero"` // cuándo se capturó (o la que dio Docker); cero en lo que viene de la precarga de un archivo
	Nivel   string    `json:"nivel,omitempty"`
	Texto   string    `json:"texto"`
}

// Filtro elige líneas. Los campos vacíos no filtran.
type Filtro struct {
	// Miembro es el nombre exacto de la fuente.
	Miembro string
	// Nivel es el mínimo: «aviso» deja avisos y errores; «error» solo errores.
	Nivel string
}

// Valido dice si el nivel del filtro es uno conocido.
func (f Filtro) Valido() bool {
	return f.Nivel == "" || f.Nivel == NivelAviso || f.Nivel == NivelError
}

// Coincide dice si la línea pasa el filtro.
func (f Filtro) Coincide(l Linea) bool {
	if f.Miembro != "" && l.Miembro != f.Miembro {
		return false
	}
	return nivelAlcanza(l.Nivel, f.Nivel)
}

func nivelAlcanza(nivel, minimo string) bool {
	switch minimo {
	case NivelError:
		return nivel == NivelError
	case NivelAviso:
		return nivel == NivelError || nivel == NivelAviso
	}
	return true
}

var (
	reError = regexp.MustCompile(`(?i)\b(error|fatal|panic|exception|traceback|critical|segfault|unhandled|econnrefused|connection refused|permission denied|out of memory|failed|failure)\b|\bHTTP/\d(?:\.\d)?"?\s+5\d\d\b|\bstatus[=: ]+"?5\d\d\b`)
	reAviso = regexp.MustCompile(`(?i)\b(warn|warning|deprecated|deprecation)\b`)
)

// topeClasificacion es lo que se mira de una línea para clasificarla: el nivel
// va casi siempre al principio, y así una línea enorme no cuesta de más.
const topeClasificacion = 2048

// Fragmentos que tiene que contener una línea (en minúsculas) para que valga la
// pena pasarla por las expresiones regulares. Cada alternativa de reError y de
// reAviso tiene aquí un fragmento suyo: es un prefiltro, nunca decide por sí
// solo, y por eso puede ser más amplio que la expresión pero jamás más estrecho.
// Todos miden al menos cuatro bytes y sus cuatro primeros sirven de clave, así que
// se eligen poco comunes en un log normal (por eso «refused» y no «connection»).
var (
	pistasError = [][]byte{
		[]byte("error"), []byte("fatal"), []byte("panic"), []byte("exception"),
		[]byte("traceback"), []byte("critical"), []byte("segfault"), []byte("unhandled"),
		[]byte("refused"), // econnrefused y connection refused
		[]byte("denied"),  // permission denied
		[]byte("of memory"), []byte("failed"), []byte("failure"),
	}
	// El estado HTTP 5xx exige un «5» y lo que lo introduce: «HTTP/1.1 500» o «status=500».
	pistasEstado = [][]byte{[]byte("ttp/"), []byte("tus="), []byte("tus:"), []byte("tus ")}
	pistasAviso  = [][]byte{[]byte("warn"), []byte("deprecat")}
)

// tieneAlguna dice si b contiene alguna de las pistas.
func tieneAlguna(b []byte, pistas [][]byte) bool {
	for _, p := range pistas {
		if bytes.Contains(b, p) {
			return true
		}
	}
	return false
}

// claves marca los cuatro primeros bytes de cada pista. Es un filtro todavía más
// barato que buscar cada pista: en la misma pasada que pasa la línea a minúsculas
// se mira si cuatro bytes seguidos pueden ser el comienzo de una pista, y una línea
// normal casi nunca los trae.
var claves [1 << 16]bool

// claveDe indexa claves con una ventana de cuatro bytes (el último en el byte bajo).
func claveDe(ventana uint32) uint16 {
	return uint16((ventana * 2654435761) >> 16)
}

func init() {
	for _, grupo := range [][][]byte{pistasError, pistasEstado, pistasAviso} {
		for _, p := range grupo {
			claves[claveDe(uint32(p[0])<<24|uint32(p[1])<<16|uint32(p[2])<<8|uint32(p[3]))] = true
		}
	}
}

// Clasificar devuelve NivelError, NivelAviso o "" según lo que dice la línea.
// Es una heurística de palabras (error, fatal, panic, exception, traceback, un
// estado HTTP 5xx…; warn, deprecated…): resalta, no diagnostica.
//
// Las expresiones regulares cuestan unos 13 µs por línea, y en un log casi todas
// las líneas son normales. Por eso antes se hace una pasada barata en minúsculas
// ASCII (sin reservar memoria) y solo las líneas que traen el comienzo de alguna
// palabra clave, y luego el fragmento entero, llegan a la expresión. La expresión
// (?i) pliega mayúsculas con reglas de Unicode: las dos únicas letras no ASCII que
// se pliegan con una ASCII (ſ y K) mandan la línea a la expresión sin prefiltro,
// para no diferir de ella.
func Clasificar(texto string) string { return clasificar(texto) }

// clasificarBytes es Clasificar sobre una línea que viene de un archivo, sin
// copiarla a un string si la línea es normal.
func clasificarBytes(texto []byte) string { return clasificar(texto) }

func clasificar[T string | []byte](texto T) string {
	if len(texto) > topeClasificacion {
		texto = texto[:topeClasificacion]
	}
	plegado, hay5, talvez := false, false, false
	var ventana uint32
	for i := 0; i < len(texto); i++ {
		c := texto[i]
		switch {
		case c >= utf8.RuneSelf:
			// Solo dos caracteres no ASCII se pliegan con una letra ASCII en (?i): la «ſ»
			// (U+017F, bytes C5 BF) con la s y el signo Kelvin (U+212A, E2 84 AA) con la
			// k. Cualquier otro (acentos, flechas, emojis…) no puede ser parte de una
			// pista y se deja pasar sin más: un log en español no cae por eso a la ruta lenta.
			if (c == 0xBF && byte(ventana) == 0xC5) || (c == 0xAA && byte(ventana) == 0x84 && byte(ventana>>8) == 0xE2) {
				plegado = true
			}
		case c >= 'A' && c <= 'Z':
			c += 'a' - 'A'
		case c == '5':
			hay5 = true
		}
		ventana = ventana<<8 | uint32(c)
		if i >= 3 && claves[claveDe(ventana)] {
			talvez = true
		}
	}
	if plegado {
		talvez = true
	}
	if !talvez {
		return ""
	}
	// Lo que sigue es la ruta lenta: la línea trae algo que se parece a una pista.
	var reserva [topeClasificacion]byte
	bajo := reserva[:len(texto)]
	for i := 0; i < len(texto); i++ {
		c := texto[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		bajo[i] = c
	}
	if plegado || tieneAlguna(bajo, pistasError) || (hay5 && tieneAlguna(bajo, pistasEstado)) {
		if reError.MatchString(string(texto)) {
			return NivelError
		}
	}
	if plegado || tieneAlguna(bajo, pistasAviso) {
		if reAviso.MatchString(string(texto)) {
			return NivelAviso
		}
	}
	return ""
}

// recortar corta una línea que pasa de maxLinea sin partir un carácter UTF-8.
func recortar(s string) string {
	if len(s) <= maxLinea {
		return s
	}
	s = s[:maxLinea]
	for i := 0; i < 3 && len(s) > 0 && s[len(s)-1]&0xC0 == 0x80; i++ {
		s = s[:len(s)-1] // byte de continuación suelto: el carácter quedó partido
	}
	if len(s) > 0 && s[len(s)-1] >= 0xC0 {
		s = s[:len(s)-1]
	}
	return s + "…"
}
