package permisos

import (
	"encoding/json"
	"strings"
)

// HerramientaPregunta es la herramienta con la que Claude Code hace una pregunta
// con opciones a la persona. No es un permiso: se contesta, no se aprueba.
const HerramientaPregunta = "AskUserQuestion"

// EsPregunta dice si la herramienta es la pregunta con opciones del agente.
func EsPregunta(herramienta string) bool {
	return strings.EqualFold(strings.TrimSpace(herramienta), HerramientaPregunta)
}

// Pregunta es una de las preguntas de AskUserQuestion, tal como la interfaz la pinta.
type Pregunta struct {
	Texto    string   `json:"texto"`
	Cabecera string   `json:"cabecera,omitempty"`
	Opciones []Opcion `json:"opciones"`
	Multiple bool     `json:"multiple,omitempty"`
}

// Opcion es una respuesta posible, con su explicación.
type Opcion struct {
	Etiqueta    string `json:"etiqueta"`
	Descripcion string `json:"descripcion,omitempty"`
}

// Preguntas lee las preguntas de la entrada de AskUserQuestion. Una entrada sin
// preguntas devuelve nil: la interfaz muestra entonces la entrada en bruto.
func Preguntas(entrada json.RawMessage) []Pregunta {
	var e struct {
		Questions []struct {
			Question    string `json:"question"`
			Header      string `json:"header"`
			MultiSelect bool   `json:"multiSelect"`
			Options     []struct {
				Label       string `json:"label"`
				Description string `json:"description"`
			} `json:"options"`
		} `json:"questions"`
	}
	if json.Unmarshal(entrada, &e) != nil || len(e.Questions) == 0 {
		return nil
	}
	out := make([]Pregunta, 0, len(e.Questions))
	for _, q := range e.Questions {
		if strings.TrimSpace(q.Question) == "" {
			continue
		}
		p := Pregunta{Texto: q.Question, Cabecera: q.Header, Multiple: q.MultiSelect}
		for _, o := range q.Options {
			if strings.TrimSpace(o.Label) != "" {
				p.Opciones = append(p.Opciones, Opcion{Etiqueta: o.Label, Descripcion: o.Description})
			}
		}
		out = append(out, p)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// DetallePregunta es el texto plano de las preguntas (para la franja, la Bandeja
// y los clientes que no pintan opciones): una línea por pregunta y sus opciones.
func DetallePregunta(ps []Pregunta) string {
	var b strings.Builder
	for i, p := range ps {
		if i > 0 {
			b.WriteString("\n")
		}
		b.WriteString(p.Texto)
		for _, o := range p.Opciones {
			b.WriteString("\n  · ")
			b.WriteString(o.Etiqueta)
		}
	}
	return b.String()
}
