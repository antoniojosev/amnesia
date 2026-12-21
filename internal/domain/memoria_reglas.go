package domain

import (
	"sort"
	"strings"
	"unicode/utf8"
)

// Reglas puras de la bitácora de memoria: qué observación reemplaza a cuál y
// cómo se arma un título a partir de un texto.

// ReemplazablePorTema dice si una observación de este tipo con tema se
// reemplaza por otra posterior con el mismo tema y repo. Una decisión o una
// convención nueva sobre un tema anula la vigente; las notas, problemas, hechos
// y resúmenes se acumulan.
func (t TipoObs) ReemplazablePorTema() bool {
	return t == ObsDecision || t == ObsConvencion
}

// ReemplazadasPor devuelve los ids de las observaciones vigentes que nueva
// deja en estado «reemplazada», y el id de la más reciente de ellas (el que
// debe llevar nueva.Reemplaza). Reemplaza solo si nueva es vigente, tiene tema y
// es de un tipo reemplazable; una candidata debe ser del mismo tipo, tema y
// repo, estar vigente y no ser posterior a nueva (importar una decisión vieja no
// anula a una más nueva). existentes puede traer observaciones de cualquier
// tipo o estado: aquí se filtra.
func ReemplazadasPor(nueva Observacion, existentes []Observacion) (ids []string, ultima string) {
	if nueva.Tema == "" || nueva.Estado != ObsVigente || !nueva.Tipo.ReemplazablePorTema() {
		return nil, ""
	}
	var cand []Observacion
	for _, e := range existentes {
		if e.ID == nueva.ID || e.Estado != ObsVigente || e.Tipo != nueva.Tipo ||
			e.Tema != nueva.Tema || e.Repo != nueva.Repo || e.Workspace != nueva.Workspace || e.TS.After(nueva.TS) {
			continue
		}
		cand = append(cand, e)
	}
	if len(cand) == 0 {
		return nil, ""
	}
	sort.SliceStable(cand, func(i, j int) bool {
		if !cand[i].TS.Equal(cand[j].TS) {
			return cand[i].TS.After(cand[j].TS)
		}
		return cand[i].ID > cand[j].ID
	})
	for _, c := range cand {
		ids = append(ids, c.ID)
	}
	return ids, cand[0].ID
}

// TituloDeTexto saca un título de un texto libre: su primera línea no vacía,
// cortada a max caracteres con «…». Devuelve también si el título ya es el
// texto completo (una sola línea y sin cortar).
func TituloDeTexto(texto string, max int) (titulo string, completo bool) {
	texto = strings.TrimSpace(texto)
	linea, resto, hayMas := strings.Cut(texto, "\n")
	linea = strings.TrimSpace(linea)
	completo = !hayMas || strings.TrimSpace(resto) == ""
	if utf8.RuneCountInString(linea) > max {
		r := []rune(linea)
		return strings.TrimSpace(string(r[:max])) + "…", false
	}
	return linea, completo
}
