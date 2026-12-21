package gitvista

import (
	"sort"
	"strconv"
	"strings"
)

// parsearCambios une `diff --name-status -z -M` con `diff --numstat -z -M`.
func parsearCambios(nameStatus, numstat string) []Cambio {
	type delta struct{ a, q int }
	deltas := map[string]delta{}
	c := strings.Split(numstat, "\x00")
	for i := 0; i < len(c); i++ {
		p := strings.SplitN(c[i], "\t", 3)
		if len(p) < 3 {
			continue
		}
		ruta := p[2]
		if ruta == "" { // renombrado: siguen origen y destino
			if i+2 >= len(c) {
				break
			}
			ruta = c[i+2]
			i += 2
		}
		a, _ := strconv.Atoi(p[0]) // "-" (binario) cuenta 0
		q, _ := strconv.Atoi(p[1])
		deltas[ruta] = delta{a, q}
	}
	var out []Cambio
	f := strings.Split(nameStatus, "\x00")
	for i := 0; i < len(f); i++ {
		if f[i] == "" {
			continue
		}
		est := estado(f[i][0])
		var ruta, origen string
		if f[i][0] == 'R' || f[i][0] == 'C' {
			if i+2 >= len(f) {
				break
			}
			ruta = f[i+2]
			if f[i][0] == 'R' {
				origen = f[i+1]
			}
			i += 2
		} else {
			if i+1 >= len(f) {
				break
			}
			ruta = f[i+1]
			i++
		}
		d := deltas[ruta]
		out = append(out, Cambio{Ruta: ruta, Origen: origen, Estado: est, Anadidas: d.a, Quitadas: d.q})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Ruta < out[j].Ruta })
	return out
}

func estado(l byte) string {
	switch l {
	case 'A', 'C':
		return "A"
	case 'D':
		return "D"
	case 'R':
		return "R"
	case 'U':
		return "U"
	default: // M, T
		return "M"
	}
}

func partirNUL(s string) []string {
	var out []string
	for _, p := range strings.Split(s, "\x00") {
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

// formatoLog: hash, corto, autor, fecha ISO, asunto; registros separados por RS.
const formatoLog = "--format=%H%x1f%h%x1f%an%x1f%aI%x1f%s%x1e"

func parsearLog(s string) []Commit {
	var out []Commit
	for _, reg := range strings.Split(s, "\x1e") {
		reg = strings.TrimLeft(reg, "\n")
		p := strings.Split(reg, "\x1f")
		if len(p) < 5 {
			continue
		}
		out = append(out, Commit{Hash: p[0], Corto: p[1], Autor: p[2], Fecha: p[3], Mensaje: p[4]})
	}
	return out
}

// contarPorcelain cuenta las entradas de `status --porcelain=v1 -z`.
func contarPorcelain(s string) int {
	n := 0
	campos := strings.Split(s, "\x00")
	for i := 0; i < len(campos); i++ {
		c := campos[i]
		if len(c) < 4 {
			continue
		}
		if c[0] == 'R' || c[0] == 'C' {
			i++
		}
		n++
	}
	return n
}

// limpiarBase quita anotaciones de las bases importadas
// ("fix/x (depende de ella)" → "fix/x").
func limpiarBase(b string) string {
	b = strings.TrimSpace(b)
	if i := strings.IndexAny(b, " \t("); i >= 0 {
		b = b[:i]
	}
	return b
}
