package domain

import (
	"regexp"
	"strings"
)

var reCasilla = regexp.MustCompile(`^\s*[-*]\s+\[([ xX])\]\s+(.*\S)\s*$`)

// ParsearCasillas convierte el texto de "Hecho cuando" en casillas.
// Acepta "- [ ] texto" y "- [x] texto". Las líneas que no son casillas
// pero tienen texto (viñetas simples, frases) se convierten en casillas sin marcar,
// porque al pegar desde Notion las casillas a veces llegan como viñetas.
func ParsearCasillas(texto string) []Casilla {
	var out []Casilla
	for _, l := range strings.Split(texto, "\n") {
		if m := reCasilla.FindStringSubmatch(l); m != nil {
			out = append(out, Casilla{Texto: m[2], Marcada: m[1] != " "})
			continue
		}
		l = strings.TrimSpace(l)
		l = strings.TrimLeft(l, "-*• ")
		if l != "" {
			out = append(out, Casilla{Texto: strings.TrimSpace(l)})
		}
	}
	return out
}

// ArrastrarMarcas copia el estado marcado de las casillas anteriores a las nuevas
// cuando el texto coincide (normalizado). Una casilla reescrita vuelve a sin marcar.
func ArrastrarMarcas(antes, nuevas []Casilla) []Casilla {
	marcadas := map[string]bool{}
	for _, c := range antes {
		if c.Marcada {
			marcadas[normalizar(c.Texto)] = true
		}
	}
	out := make([]Casilla, len(nuevas))
	for i, c := range nuevas {
		out[i] = c
		if marcadas[normalizar(c.Texto)] {
			out[i].Marcada = true
		}
	}
	return out
}

func normalizar(s string) string {
	return strings.Join(strings.Fields(strings.ToLower(s)), " ")
}

// SpecIgual dice si dos specs tienen el mismo contenido (para no versionar un pegado idéntico).
func SpecIgual(a SpecVersion, que string, casillas []Casilla) bool {
	if normalizar(a.Que) != normalizar(que) || len(a.HechoCuando) != len(casillas) {
		return false
	}
	for i := range casillas {
		if normalizar(a.HechoCuando[i].Texto) != normalizar(casillas[i].Texto) {
			return false
		}
	}
	return true
}

// encabezados que separan "Qué" de "Hecho cuando" en un texto pegado (Notion, Jira, a mano).
var reEncabezadoHecho = regexp.MustCompile(`(?im)^\s*(#{1,6}\s*)?(\*\*)?\s*(hecho cuando|criterios de aceptaci[oó]n|acceptance criteria|definition of done|definici[oó]n de hecho|dod)\s*:?\s*(\*\*)?\s*:?\s*$`)

var reEncabezadoQue = regexp.MustCompile(`(?im)^\s*(#{1,6}\s*)?(\*\*)?\s*(qu[eé]|descripci[oó]n|description|contexto)\s*:?\s*(\*\*)?\s*:?\s*$`)

// SepararSpec divide un texto pegado en Qué y Hecho cuando.
//   - Si hay un encabezado de criterios ("Hecho cuando", "Criterios de aceptación",
//     "Acceptance criteria", "Definition of done"), lo de antes es Qué y lo de después Hecho cuando.
//   - Si no, las líneas con casilla "- [ ]" van a Hecho cuando y el resto a Qué.
//
// Un encabezado "Qué"/"Descripción" al principio se quita.
func SepararSpec(texto string) (que, hechoCuando string) {
	texto = strings.ReplaceAll(texto, "\r\n", "\n")
	if loc := reEncabezadoHecho.FindStringIndex(texto); loc != nil {
		que, hechoCuando = texto[:loc[0]], texto[loc[1]:]
	} else {
		var q, h []string
		for _, l := range strings.Split(texto, "\n") {
			if reCasilla.MatchString(l) {
				h = append(h, l)
			} else {
				q = append(q, l)
			}
		}
		que, hechoCuando = strings.Join(q, "\n"), strings.Join(h, "\n")
	}
	if loc := reEncabezadoQue.FindStringIndex(que); loc != nil && strings.TrimSpace(que[:loc[0]]) == "" {
		que = que[loc[1]:]
	}
	return strings.TrimSpace(que), strings.TrimSpace(hechoCuando)
}
