// Package permisos reúne lo que no depende del daemon en las decisiones de
// permiso del agente: qué texto mostrarle a la persona (el comando o el diff
// completo) y qué comandos cuentan como destructivos (los que siempre
// preguntan, aunque haya una regla «siempre»).
package permisos

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// DestructivosPorDefecto son los comandos que siempre piden confirmación a la
// persona aunque exista una regla «siempre» para su herramienta. Cada entrada
// es un comando (con sus banderas) o una palabra suelta (DROP, TRUNCATE).
var DestructivosPorDefecto = []string{"rm -rf", "git push --force", "git reset --hard", "DROP", "TRUNCATE"}

// MaxDetalle es lo más largo que llega a la persona: lo que pasa se corta y se
// avisa. Un diff mayor no se puede revisar en una ventana.
const MaxDetalle = 64 << 10

// MaxPatron acota cada entrada de la lista de destructivos.
const MaxPatron = 200

// ValidarPatrones comprueba la lista de destructivos de una configuración.
func ValidarPatrones(patrones []string) error {
	for _, p := range patrones {
		switch {
		case strings.TrimSpace(p) == "":
			return fmt.Errorf("hay un patrón vacío en la lista de destructivos")
		case len(p) > MaxPatron:
			return fmt.Errorf("el patrón %.20q… pasa de %d caracteres", p, MaxPatron)
		}
	}
	return nil
}

// Efectivos devuelve la lista que se aplica: la primera no vacía de las dadas
// y, si todas lo están, la de por defecto. No hay forma de dejar la lista
// vacía: «ninguno es destructivo» no es una configuración que amnesia ofrezca.
func Efectivos(listas ...[]string) []string {
	for _, l := range listas {
		if len(limpios(l)) > 0 {
			return limpios(l)
		}
	}
	return append([]string(nil), DestructivosPorDefecto...)
}

func limpios(l []string) []string {
	var out []string
	for _, p := range l {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// EsEdicion dice si la herramienta modifica archivos: su detalle es un diff, no
// un comando, y no se compara con los destructivos (un «DROP» en el texto que
// se escribe no es un comando que se ejecute).
func EsEdicion(herramienta string) bool {
	switch strings.ToLower(herramienta) {
	case "write", "edit", "multiedit", "notebookedit", "patch", "apply_patch":
		return true
	}
	return false
}

// Destructivo dice si el texto (un comando o una consulta) contiene alguno de
// los patrones, y cuál. No distingue mayúsculas. Un patrón de una sola palabra
// (DROP) coincide con esa palabra entera; uno con varias coincide como texto
// seguido o, para los comandos con banderas, con cualquier forma equivalente de
// escribirlas: «rm -rf» también es `rm -fr`, `rm -r -f` y `rm --recursive
// --force`; «git push --force» también es `git push origin main -f`.
func Destructivo(texto string, patrones []string) (string, bool) {
	for _, p := range limpios(patrones) {
		if coincide(texto, p) {
			return p, true
		}
	}
	return "", false
}

var separadores = regexp.MustCompile("[;&|\n\r()`{}]+")

func coincide(texto, patron string) bool {
	t := strings.ToLower(texto)
	pt := strings.Fields(strings.ToLower(patron))
	if len(pt) == 0 {
		return false
	}
	if len(pt) == 1 && esPalabra(pt[0]) {
		for _, w := range strings.FieldsFunc(t, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' }) {
			if w == pt[0] {
				return true
			}
		}
		return false
	}
	if strings.Contains(strings.Join(strings.Fields(t), " "), strings.Join(pt, " ")) {
		return true
	}
	for _, seg := range separadores.Split(t, -1) {
		if coincideSegmento(strings.Fields(seg), pt) {
			return true
		}
	}
	return false
}

func esPalabra(s string) bool {
	for _, r := range s {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' {
			return false
		}
	}
	return s != ""
}

// banderas largas con una forma corta equivalente en los comandos que importan.
var cortaDe = map[string]rune{"--force": 'f', "--recursive": 'r'}

// coincideSegmento: el segmento (un comando sin separadores) tiene el programa
// del patrón y, en cualquier orden, sus banderas y palabras.
func coincideSegmento(tokens, patron []string) bool {
	for i, tk := range tokens {
		if base(tk) != patron[0] {
			continue
		}
		resto := tokens[i+1:]
		letras := letrasCortas(resto)
		ok := true
		for _, q := range patron[1:] {
			switch {
			case strings.HasPrefix(q, "--"):
				ok = contiene(resto, q) || (cortaDe[q] != 0 && letras[cortaDe[q]])
			case strings.HasPrefix(q, "-"):
				for _, l := range q[1:] {
					if !letras[l] && !largaDe(resto, l) {
						ok = false
					}
				}
			default:
				ok = contiene(resto, q)
			}
			if !ok {
				break
			}
		}
		if ok {
			return true
		}
	}
	return false
}

func base(s string) string {
	if i := strings.LastIndexByte(s, '/'); i >= 0 {
		return s[i+1:]
	}
	return s
}

func contiene(tokens []string, q string) bool {
	for _, t := range tokens {
		if strings.Trim(t, `"'`) == q {
			return true
		}
	}
	return false
}

// letrasCortas junta las letras de las banderas cortas (-r, -rf, -fv).
func letrasCortas(tokens []string) map[rune]bool {
	out := map[rune]bool{}
	for _, t := range tokens {
		if len(t) > 1 && t[0] == '-' && t[1] != '-' {
			for _, r := range t[1:] {
				if !unicode.IsLetter(r) {
					break
				}
				out[r] = true
			}
		}
	}
	return out
}

func largaDe(tokens []string, letra rune) bool {
	for larga, corta := range cortaDe {
		if corta == letra && contiene(tokens, larga) {
			return true
		}
	}
	return false
}

// Detalle da lo que la herramienta va a hacer, para mostrárselo a la persona:
// el comando de una shell, el diff de una edición o, para cualquier otra
// herramienta, su entrada. Se corta en MaxDetalle (truncado lo dice): es solo
// para mostrar. Para decidir si es destructivo se usa DetalleCompleto.
func Detalle(herramienta string, entrada json.RawMessage) (detalle string, truncado bool) {
	return Recortar(DetalleCompleto(herramienta, entrada))
}

// DetalleCompleto es el mismo texto que Detalle pero entero, sin cortar. Es lo
// que hay que comparar con los destructivos: un comando peligroso detrás de
// 64 KiB de relleno no puede escaparse por quedar fuera de lo que se muestra.
func DetalleCompleto(herramienta string, entrada json.RawMessage) string {
	var e struct {
		Command      string `json:"command"`
		FilePath     string `json:"file_path"`
		NotebookPath string `json:"notebook_path"`
		Content      string `json:"content"`
		OldString    string `json:"old_string"`
		NewString    string `json:"new_string"`
		ReplaceAll   bool   `json:"replace_all"`
		NewSource    string `json:"new_source"`
		Edits        []struct {
			OldString  string `json:"old_string"`
			NewString  string `json:"new_string"`
			ReplaceAll bool   `json:"replace_all"`
		} `json:"edits"`
	}
	_ = json.Unmarshal(entrada, &e)
	var b strings.Builder
	switch strings.ToLower(herramienta) {
	case "bash":
		b.WriteString(e.Command)
	case "write":
		fmt.Fprintf(&b, "Escribir %s (contenido completo)\n", e.FilePath)
		lineas(&b, '+', e.Content)
	case "edit":
		fmt.Fprintf(&b, "Editar %s\n", e.FilePath)
		cambio(&b, e.OldString, e.NewString, e.ReplaceAll)
	case "multiedit":
		fmt.Fprintf(&b, "Editar %s\n", e.FilePath)
		for i, x := range e.Edits {
			if i > 0 {
				b.WriteString("@@\n")
			}
			cambio(&b, x.OldString, x.NewString, x.ReplaceAll)
		}
	case "notebookedit":
		fmt.Fprintf(&b, "Editar el cuaderno %s\n", e.NotebookPath)
		lineas(&b, '+', e.NewSource)
	default:
		if len(entrada) > 0 && string(entrada) != "null" {
			var v any
			if json.Unmarshal(entrada, &v) == nil {
				pretty, _ := json.MarshalIndent(v, "", "  ")
				b.Write(pretty)
			} else {
				b.Write(entrada)
			}
		}
	}
	return b.String()
}

// Recortar corta el texto en MaxDetalle sin partir un carácter.
func Recortar(s string) (string, bool) {
	if len(s) <= MaxDetalle {
		return s, false
	}
	n := MaxDetalle
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n], true
}

func cambio(b *strings.Builder, antes, despues string, todos bool) {
	if todos {
		b.WriteString("(reemplaza todas las apariciones)\n")
	}
	lineas(b, '-', antes)
	lineas(b, '+', despues)
}

func lineas(b *strings.Builder, marca byte, texto string) {
	if texto == "" {
		return
	}
	for _, l := range strings.Split(strings.TrimSuffix(texto, "\n"), "\n") {
		b.WriteByte(marca)
		b.WriteString(l)
		b.WriteByte('\n')
	}
}
