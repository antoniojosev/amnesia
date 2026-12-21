// Package commits traduce las marcas de los mensajes de commit
// (`refs PER-012`, `revisa ...`, `cierra ...`) en acciones sobre tarjetas.
package commits

import (
	"regexp"
	"strings"
)

// Acciones canónicas (claves de Mapeo).
const (
	AccionRefs   = "refs"
	AccionRevisa = "revisa"
	AccionCierra = "cierra"
)

// Marca es una mención de tarjeta con la acción pedida por el commit.
type Marca struct {
	Accion  string
	Tarjeta string
}

var (
	reBloque  = regexp.MustCompile("(?s)```.*?(?:```|$)|~~~.*?(?:~~~|$)")
	reInline  = regexp.MustCompile("`[^`\n]*`")
	reURL     = regexp.MustCompile(`(?i)\b[a-z][a-z0-9+.-]*://\S+`)
	reSinTarj = regexp.MustCompile(`(?i)\[sin-tarjeta\]`)
	// palabra clave (no precedida de letra/dígito/_/./-/) + lista de ids.
	reMarca = regexp.MustCompile(`(?i)(?:^|[^\p{L}\p{N}_/.\-])(refs?|revisa|cierra|closes?|closed|fix(?:es|ed)?)(?:[ \t]*:[ \t]*|[ \t]+)(#?[A-Za-z][A-Za-z0-9]*-\d+(?:(?:[ \t]*(?:,|;|&|\by\b|\band\b)[ \t]*|[ \t]+)#?[A-Za-z][A-Za-z0-9]*-\d+)*)`)
	reID    = regexp.MustCompile(`#?([A-Za-z][A-Za-z0-9]*)-(\d+)`)
)

func accionCanonica(palabra string) string {
	switch strings.ToLower(palabra) {
	case "ref", "refs":
		return AccionRefs
	case "revisa":
		return AccionRevisa
	default:
		return AccionCierra
	}
}

// Parsear extrae las marcas de un mensaje de commit. Solo se consideran ids
// cuyo prefijo esté en prefijos (sin distinguir mayúsculas). El código
// (bloques y `inline`) y las URLs se ignoran. sinTarjeta indica `[sin-tarjeta]`.
func Parsear(mensaje string, prefijos []string) (marcas []Marca, sinTarjeta bool) {
	sinTarjeta = reSinTarj.MatchString(mensaje)
	limpio := reBloque.ReplaceAllString(mensaje, " ")
	limpio = reInline.ReplaceAllString(limpio, " ")
	limpio = reURL.ReplaceAllString(limpio, " ")

	validos := make(map[string]bool, len(prefijos))
	for _, p := range prefijos {
		validos[strings.ToUpper(p)] = true
	}
	visto := map[Marca]bool{}
	for _, m := range reMarca.FindAllStringSubmatch(limpio, -1) {
		accion := accionCanonica(m[1])
		for _, id := range reID.FindAllStringSubmatch(m[2], -1) {
			if !validos[strings.ToUpper(id[1])] {
				continue
			}
			mk := Marca{Accion: accion, Tarjeta: strings.ToUpper(id[1]) + "-" + id[2]}
			if !visto[mk] {
				visto[mk] = true
				marcas = append(marcas, mk)
			}
		}
	}
	return marcas, sinTarjeta
}

// Mapeo traduce acción (refs|revisa|cierra) a columna destino.
type Mapeo map[string]string

// MapeoPorDefecto: un commit nunca lleva a hecho; cierra pide revisión.
func MapeoPorDefecto() Mapeo {
	return Mapeo{AccionRefs: "en-curso", AccionRevisa: "revision", AccionCierra: "revision"}
}
