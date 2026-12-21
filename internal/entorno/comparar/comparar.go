// Package comparar compara la respuesta que da la app de la tarjeta con la que
// da la misma app en la base (main): estado, algunas cabeceras y el cuerpo. Un
// cuerpo JSON se compara por estructura (qué claves se añadieron, quitaron o
// cambiaron, con su ruta); un cuerpo HTML o de texto, por líneas, en forma de
// diff con contexto.
//
// El paquete es puro: no hace peticiones ni toca archivos. Quien lo usa le da
// las dos respuestas ya leídas (las que devolvió el proxy del daemon) y recibe
// el resultado. Lo que compara es lo que la app respondió, que el agente o la
// persona ya pueden ver con la petición normal; aquí solo se enseña dónde
// difiere, recortado para que quepa en una respuesta de API o de herramienta.
package comparar

import (
	"fmt"
	"mime"
	"net/http"
	"strings"
)

// Formatos del cuerpo, según cómo se comparó.
const (
	FormatoJSON    = "json"
	FormatoHTML    = "html"
	FormatoTexto   = "texto"
	FormatoBinario = "binario"
	FormatoVacio   = "vacio"
)

// Tipos de diferencia en un cuerpo JSON.
const (
	// DifCambiado: la ruta existe en los dos lados con valores distintos.
	DifCambiado = "cambiado"
	// DifSoloRama: la ruta solo existe en la respuesta de la tarjeta (se añadió).
	DifSoloRama = "solo_rama"
	// DifSoloBase: la ruta solo existe en la respuesta de la base (se quitó).
	DifSoloBase = "solo_base"
)

// Topes de lo que se devuelve.
const (
	// MaxDiferencias es cuántas diferencias de JSON se listan por defecto.
	MaxDiferencias = 100
	// maxLineasDiff es cuántas líneas (contexto incluido) se devuelven de un diff de texto.
	maxLineasDiff = 300
	// maxValor es el largo máximo de un valor mostrado.
	maxValor = 200
	// maxLinea es el largo máximo de una línea mostrada.
	maxLinea = 300
	// contextoPorDefecto son las líneas de contexto alrededor de un cambio.
	contextoPorDefecto = 3
)

// cabecerasComparadas son las cabeceras, además del estado, que cuentan para
// decir que dos respuestas son iguales. El resto (Date, Server, ETag, cookies de
// sesión…) cambia en cada petición y no dice nada del cambio de código.
var cabecerasComparadas = []string{"Content-Type", "Location", "Cache-Control", "Content-Language"}

// Lado es una de las dos respuestas.
type Lado struct {
	Estado    int
	Cabeceras http.Header
	// Cuerpo es el texto del cuerpo (vacío si es binario o no hubo).
	Cuerpo string
	// CuerpoTam son los bytes recibidos.
	CuerpoTam int64
	// Truncado: el cuerpo pasó del tope de lectura y se cortó.
	Truncado bool
	// Binario: el cuerpo no es texto y no se incluye.
	Binario bool
}

// Opciones de la comparación.
type Opciones struct {
	// Ignorar son claves JSON que no se comparan, en cualquier nivel («updated_at»),
	// o rutas completas («$.data.token»): los valores que cambian en cada
	// petición y taparían el cambio que importa.
	Ignorar []string
	// MaxDiferencias limita las diferencias de JSON que se listan (0 = MaxDiferencias).
	MaxDiferencias int
	// Contexto son las líneas de contexto del diff de texto (0 = 3).
	Contexto int
}

// CabeceraDif es una cabecera que difiere entre las dos respuestas.
type CabeceraDif struct {
	Nombre string `json:"nombre"`
	Base   string `json:"base"`
	Rama   string `json:"rama"`
}

// Diferencia es un punto en el que dos cuerpos JSON difieren.
type Diferencia struct {
	// Ruta es la ruta del valor: «$.items[0].nombre».
	Ruta string `json:"ruta"`
	// Tipo es cambiado, solo_rama o solo_base.
	Tipo string `json:"tipo"`
	// Base y Rama son los valores en JSON compacto, recortados; vacío donde el valor no existe.
	Base string `json:"base,omitempty"`
	Rama string `json:"rama,omitempty"`
}

// Linea es una línea de un diff de texto.
type Linea struct {
	// Op es "-" (solo en la base), "+" (solo en la rama) o " " (contexto).
	Op    string `json:"op"`
	Texto string `json:"texto"`
}

// Trozo es un grupo de cambios con su contexto, como un hunk de diff unificado.
type Trozo struct {
	// DesdeBase y DesdeRama son la línea (desde 1) donde empieza el trozo en cada lado.
	DesdeBase int     `json:"desde_base"`
	DesdeRama int     `json:"desde_rama"`
	Lineas    []Linea `json:"lineas"`
}

// Resultado es la comparación de las dos respuestas.
type Resultado struct {
	// Igual: mismo estado, mismas cabeceras comparadas y mismo cuerpo (tras ignorar).
	Igual bool `json:"igual"`
	// Resumen dice en una frase qué difiere.
	Resumen string `json:"resumen"`

	EstadoBase  int  `json:"estado_base"`
	EstadoRama  int  `json:"estado_rama"`
	EstadoIgual bool `json:"estado_igual"`

	// Cabeceras son las cabeceras comparadas que difieren.
	Cabeceras []CabeceraDif `json:"cabeceras,omitempty"`

	// Formato es como se comparó el cuerpo: json, html, texto, binario o vacio.
	Formato     string `json:"formato"`
	CuerpoIgual bool   `json:"cuerpo_igual"`
	// Diferencias (formato json) son los puntos que difieren, en orden de ruta.
	Diferencias []Diferencia `json:"diferencias,omitempty"`
	// Trozos (formato html o texto) son los cambios por líneas con su contexto.
	Trozos []Trozo `json:"trozos,omitempty"`
	// Omitidas es cuántas diferencias (o líneas cambiadas) hay y no se listan por el tope.
	Omitidas int `json:"omitidas,omitempty"`
	// Truncado: algún cuerpo se cortó al leerlo; la comparación es de lo que se leyó.
	Truncado bool `json:"truncado,omitempty"`
	// Avisos son cosas que conviene saber para fiarse del resultado.
	Avisos []string `json:"avisos,omitempty"`
}

// Comparar compara la respuesta de la base con la de la rama (la tarjeta).
func Comparar(base, rama Lado, op Opciones) Resultado {
	r := Resultado{
		EstadoBase: base.Estado, EstadoRama: rama.Estado,
		EstadoIgual: base.Estado == rama.Estado,
		Truncado:    base.Truncado || rama.Truncado,
	}
	r.Cabeceras = cabecerasQueDifieren(base.Cabeceras, rama.Cabeceras)
	compararCuerpo(&r, base, rama, op)
	if r.Truncado {
		r.Avisos = append(r.Avisos, "Algún cuerpo pasó del tope de lectura y se cortó: se comparó solo lo leído.")
	}
	r.Igual = r.EstadoIgual && len(r.Cabeceras) == 0 && r.CuerpoIgual
	r.Resumen = resumir(r)
	return r
}

func compararCuerpo(r *Resultado, base, rama Lado, op Opciones) {
	r.Formato = formatoDe(base, rama)
	switch r.Formato {
	case FormatoVacio:
		r.CuerpoIgual = true
	case FormatoBinario:
		// El cuerpo binario no se incluye: solo se sabe el tamaño.
		r.CuerpoIgual = base.CuerpoTam == rama.CuerpoTam
		r.Avisos = append(r.Avisos, "Cuerpo binario: solo se comparó el tamaño.")
	case FormatoJSON:
		difs, omitidas, ok := diffJSON(base.Cuerpo, rama.Cuerpo, op)
		if ok {
			r.Diferencias, r.Omitidas = difs, omitidas
			r.CuerpoIgual = len(difs) == 0 && omitidas == 0
			return
		}
		// Uno de los dos no es JSON válido (cortado, o una página de error): se compara como texto.
		r.Formato = FormatoTexto
		r.Avisos = append(r.Avisos, "Uno de los cuerpos no es JSON válido: se comparó como texto.")
		fallthrough
	default:
		trozos, omitidas, igual := diffTexto(base.Cuerpo, rama.Cuerpo, r.Formato == FormatoHTML, op)
		r.Trozos, r.Omitidas, r.CuerpoIgual = trozos, omitidas, igual
	}
}

// formatoDe decide cómo comparar los cuerpos según lo que dicen las cabeceras y lo que son.
func formatoDe(base, rama Lado) string {
	if base.Binario || rama.Binario {
		return FormatoBinario
	}
	if base.Cuerpo == "" && rama.Cuerpo == "" {
		return FormatoVacio
	}
	tb, tr := tipoMedio(base.Cabeceras), tipoMedio(rama.Cabeceras)
	switch {
	case esJSON(tb) || esJSON(tr):
		return FormatoJSON
	case esHTML(tb) || esHTML(tr):
		return FormatoHTML
	case pareceJSON(base.Cuerpo) && pareceJSON(rama.Cuerpo):
		return FormatoJSON
	}
	return FormatoTexto
}

func esJSON(t string) bool { return t == "application/json" || strings.HasSuffix(t, "+json") }
func esHTML(t string) bool { return t == "text/html" || t == "application/xhtml+xml" }

func pareceJSON(s string) bool {
	s = strings.TrimSpace(s)
	return strings.HasPrefix(s, "{") || strings.HasPrefix(s, "[")
}

// tipoMedio es el tipo del Content-Type sin parámetros, en minúsculas.
func tipoMedio(h http.Header) string {
	v := h.Get("Content-Type")
	if v == "" {
		return ""
	}
	if t, _, err := mime.ParseMediaType(v); err == nil {
		return t
	}
	t, _, _ := strings.Cut(v, ";")
	return strings.ToLower(strings.TrimSpace(t))
}

func cabecerasQueDifieren(base, rama http.Header) []CabeceraDif {
	var out []CabeceraDif
	for _, n := range cabecerasComparadas {
		b, r := valorCabecera(base, n), valorCabecera(rama, n)
		if b != r {
			out = append(out, CabeceraDif{Nombre: n, Base: b, Rama: r})
		}
	}
	return out
}

func valorCabecera(h http.Header, nombre string) string {
	if nombre == "Content-Type" {
		return tipoMedio(h)
	}
	return strings.Join(h.Values(nombre), ", ")
}

func resumir(r Resultado) string {
	if r.Igual {
		if r.Truncado {
			return "Igual en lo leído (el cuerpo se cortó al leerlo)."
		}
		return "Igual: mismo estado, mismas cabeceras y mismo cuerpo."
	}
	var partes []string
	if !r.EstadoIgual {
		partes = append(partes, fmt.Sprintf("estado %d en la base, %d en la rama", r.EstadoBase, r.EstadoRama))
	}
	for _, c := range r.Cabeceras {
		partes = append(partes, fmt.Sprintf("cabecera %s: %q en la base, %q en la rama", c.Nombre, c.Base, c.Rama))
	}
	if !r.CuerpoIgual {
		partes = append(partes, resumenCuerpo(r))
	}
	return "Distinto: " + strings.Join(partes, "; ") + "."
}

func resumenCuerpo(r Resultado) string {
	switch r.Formato {
	case FormatoJSON:
		var cambiadas, soloRama, soloBase int
		for _, d := range r.Diferencias {
			switch d.Tipo {
			case DifCambiado:
				cambiadas++
			case DifSoloRama:
				soloRama++
			case DifSoloBase:
				soloBase++
			}
		}
		total := len(r.Diferencias) + r.Omitidas
		s := fmt.Sprintf("el JSON difiere en %d %s", total, plural(total, "punto", "puntos"))
		var det []string
		if cambiadas > 0 {
			det = append(det, fmt.Sprintf("%d %s", cambiadas, plural(cambiadas, "cambiado", "cambiados")))
		}
		if soloRama > 0 {
			det = append(det, fmt.Sprintf("%d solo en la rama", soloRama))
		}
		if soloBase > 0 {
			det = append(det, fmt.Sprintf("%d solo en la base", soloBase))
		}
		if len(det) > 0 && r.Omitidas == 0 {
			s += " (" + strings.Join(det, ", ") + ")"
		}
		return s
	case FormatoBinario:
		return "el cuerpo binario tiene otro tamaño"
	}
	var mas, menos int
	for _, t := range r.Trozos {
		for _, l := range t.Lineas {
			switch l.Op {
			case "+":
				mas++
			case "-":
				menos++
			}
		}
	}
	if len(r.Trozos) == 0 {
		return "el cuerpo difiere (demasiado distinto para mostrar el diff)"
	}
	s := fmt.Sprintf("el cuerpo difiere (%d líneas quitadas, %d añadidas", menos, mas)
	if r.Omitidas > 0 {
		s += fmt.Sprintf(", %d más sin mostrar", r.Omitidas)
	}
	return s + ")"
}

func plural(n int, uno, varios string) string {
	if n == 1 {
		return uno
	}
	return varios
}

// recortar corta s a n caracteres (runas) y lo marca.
func recortar(s string, n int) string {
	if len(s) <= n { // los bytes acotan a las runas
		return s
	}
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}
