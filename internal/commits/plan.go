package commits

import "strings"

// Acción de Plan.Tipo.
const (
	TipoNota  = "nota"
	TipoMover = "mover"
)

// NotaCierra se añade cuando un commit pide cerrar.
const NotaCierra = "el commit pide cerrar; acepta una persona"

// Accion es un efecto a aplicar sobre una tarjeta.
type Accion struct {
	Tarjeta string
	Tipo    string // "nota" | "mover"
	Texto   string
	Columna string // solo en "mover"
	SHA     string
	Autor   string
}

// Plan es puro: por cada commit (en orden) genera una nota por tarjeta
// mencionada y un movimiento solo si avanza respecto a la columna simulada.
// Tarjetas inexistentes (estadoActual ok=false) se ignoran. orden devuelve
// <0 para columnas desconocidas (no se mueve a ellas ni desde ellas).
func Plan(commits []Commit, prefijos []string, mapeo Mapeo,
	estadoActual func(id string) (string, bool), orden func(col string) int) []Accion {
	estado := map[string]string{}
	var out []Accion
	for _, c := range commits {
		marcas, _ := Parsear(c.Mensaje, prefijos)
		if len(marcas) == 0 {
			continue
		}
		var tarjetas []string
		mejor := map[string]string{}
		cierra := map[string]bool{}
		for _, mk := range marcas {
			col, ok := estado[mk.Tarjeta]
			if !ok {
				col, ok = estadoActual(mk.Tarjeta)
				if !ok {
					continue
				}
				estado[mk.Tarjeta] = col
			}
			if _, seen := mejor[mk.Tarjeta]; !seen {
				tarjetas = append(tarjetas, mk.Tarjeta)
				mejor[mk.Tarjeta] = ""
			}
			if mk.Accion == AccionCierra {
				cierra[mk.Tarjeta] = true
			}
			if dest := mapeo[mk.Accion]; dest != "" && (mejor[mk.Tarjeta] == "" || orden(dest) > orden(mejor[mk.Tarjeta])) {
				mejor[mk.Tarjeta] = dest
			}
		}
		corto := c.SHA
		if len(corto) > 7 {
			corto = corto[:7]
		}
		asunto := strings.TrimSpace(strings.SplitN(strings.TrimSpace(c.Mensaje), "\n", 2)[0])
		for _, t := range tarjetas {
			texto := "commit " + corto + ": " + asunto
			if cierra[t] {
				texto += " (" + NotaCierra + ")"
			}
			out = append(out, Accion{Tarjeta: t, Tipo: TipoNota, Texto: texto, SHA: c.SHA, Autor: c.Autor})
			dest := mejor[t]
			actual := estado[t]
			if dest != "" && orden(dest) >= 0 && orden(actual) >= 0 && orden(dest) > orden(actual) {
				out = append(out, Accion{Tarjeta: t, Tipo: TipoMover, Texto: "commit " + corto, Columna: dest, SHA: c.SHA, Autor: c.Autor})
				estado[t] = dest
			}
		}
	}
	return out
}
