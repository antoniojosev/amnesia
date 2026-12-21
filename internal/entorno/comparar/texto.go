package comparar

import (
	"regexp"
	"strings"
)

// maxCelda acota la tabla del diff (líneas de la base × líneas de la rama, ya
// sin el principio y el final comunes): con cuerpos de 64 KB nunca se alcanza
// salvo en cuerpos de líneas casi todas distintas, donde un diff no ayuda.
const maxCelda = 4_000_000

var (
	entreEtiquetas = regexp.MustCompile(`>\s*<`)
	espacios       = regexp.MustCompile(`[ \t]+`)
)

// lineasDe parte el cuerpo en líneas comparables. En HTML cada etiqueta cae en
// su línea (una página minificada es una sola línea y un diff de eso no dice
// nada), se pliegan los espacios y se descartan las líneas vacías.
func lineasDe(s string, html bool) []string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	if html {
		s = entreEtiquetas.ReplaceAllString(s, ">\n<")
	}
	crudas := strings.Split(s, "\n")
	out := make([]string, 0, len(crudas))
	for _, l := range crudas {
		if html {
			l = strings.TrimSpace(espacios.ReplaceAllString(l, " "))
			if l == "" {
				continue
			}
		} else {
			l = strings.TrimRight(l, " \t\r")
		}
		out = append(out, l)
	}
	// Un salto final no es una línea más.
	if !html && len(out) > 0 && out[len(out)-1] == "" {
		out = out[:len(out)-1]
	}
	return out
}

// op es un paso del diff: igual, solo en la base o solo en la rama.
type op struct {
	tipo byte // ' ', '-', '+'
	txt  string
}

// diffTexto compara dos cuerpos por líneas y devuelve los trozos con contexto.
// igual es true si no difieren. omitidas cuenta las líneas cambiadas que no
// caben en lo que se devuelve. Si los cuerpos son demasiado distintos para
// calcular un diff, devuelve igual=false sin trozos.
func diffTexto(base, rama string, html bool, o Opciones) (trozos []Trozo, omitidas int, igual bool) {
	a, b := lineasDe(base, html), lineasDe(rama, html)
	ops, ok := diffLineas(a, b)
	if !ok {
		return nil, 0, false
	}
	cambios := 0
	for _, p := range ops {
		if p.tipo != ' ' {
			cambios++
		}
	}
	if cambios == 0 {
		return nil, 0, true
	}
	ctx := o.Contexto
	if ctx <= 0 {
		ctx = contextoPorDefecto
	}
	trozos, omitidas = agrupar(ops, ctx)
	return trozos, omitidas, false
}

// diffLineas calcula el diff mínimo por subsecuencia común más larga, tras
// quitar el principio y el final iguales. ok=false si la parte distinta es
// demasiado grande.
func diffLineas(a, b []string) ([]op, bool) {
	ini := 0
	for ini < len(a) && ini < len(b) && a[ini] == b[ini] {
		ini++
	}
	finA, finB := len(a), len(b)
	for finA > ini && finB > ini && a[finA-1] == b[finB-1] {
		finA--
		finB--
	}
	ma, mb := a[ini:finA], b[ini:finB]
	if len(ma) > 0 && len(mb) > 0 && len(ma)*len(mb) > maxCelda {
		return nil, false
	}
	ops := make([]op, 0, len(a)+len(b))
	for _, l := range a[:ini] {
		ops = append(ops, op{' ', l})
	}
	ops = append(ops, lcs(ma, mb)...)
	for _, l := range a[finA:] {
		ops = append(ops, op{' ', l})
	}
	return ops, true
}

// lcs es el diff de dos secuencias por programación dinámica.
func lcs(a, b []string) []op {
	if len(a) == 0 || len(b) == 0 {
		out := make([]op, 0, len(a)+len(b))
		for _, l := range a {
			out = append(out, op{'-', l})
		}
		for _, l := range b {
			out = append(out, op{'+', l})
		}
		return out
	}
	// t[i][j] = largo de la subsecuencia común de a[i:] y b[j:].
	t := make([][]int32, len(a)+1)
	for i := range t {
		t[i] = make([]int32, len(b)+1)
	}
	for i := len(a) - 1; i >= 0; i-- {
		for j := len(b) - 1; j >= 0; j-- {
			if a[i] == b[j] {
				t[i][j] = t[i+1][j+1] + 1
			} else {
				t[i][j] = max(t[i+1][j], t[i][j+1])
			}
		}
	}
	out := make([]op, 0, len(a)+len(b))
	i, j := 0, 0
	for i < len(a) && j < len(b) {
		switch {
		case a[i] == b[j]:
			out = append(out, op{' ', a[i]})
			i++
			j++
		case t[i+1][j] >= t[i][j+1]:
			out = append(out, op{'-', a[i]})
			i++
		default:
			out = append(out, op{'+', b[j]})
			j++
		}
	}
	for ; i < len(a); i++ {
		out = append(out, op{'-', a[i]})
	}
	for ; j < len(b); j++ {
		out = append(out, op{'+', b[j]})
	}
	return out
}

// agrupar reparte los cambios en trozos con ctx líneas de contexto a cada lado
// (los cambios cercanos comparten trozo) y corta lo que pase de maxLineasDiff.
func agrupar(ops []op, ctx int) (trozos []Trozo, omitidas int) {
	// Posición (1-based) de cada op en la base y en la rama.
	nb, nr := make([]int, len(ops)), make([]int, len(ops))
	b, r := 1, 1
	for i, p := range ops {
		nb[i], nr[i] = b, r
		if p.tipo != '+' {
			b++
		}
		if p.tipo != '-' {
			r++
		}
	}
	emitidas := 0
	i := 0
	for i < len(ops) {
		if ops[i].tipo == ' ' {
			i++
			continue
		}
		// Un trozo: desde ctx líneas antes del primer cambio hasta ctx líneas
		// después del último, juntando cambios separados por ≤ 2*ctx de contexto.
		desde := max(i-ctx, 0)
		fin := i
		for j := i; j < len(ops); j++ {
			if ops[j].tipo != ' ' {
				fin = j
				continue
			}
			if j-fin > 2*ctx {
				break
			}
		}
		hasta := min(fin+ctx, len(ops)-1)
		t := Trozo{DesdeBase: nb[desde], DesdeRama: nr[desde]}
		for k := desde; k <= hasta; k++ {
			if emitidas >= maxLineasDiff {
				if ops[k].tipo != ' ' {
					omitidas++
				}
				continue
			}
			t.Lineas = append(t.Lineas, Linea{Op: string(ops[k].tipo), Texto: recortar(ops[k].txt, maxLinea)})
			emitidas++
		}
		if len(t.Lineas) > 0 {
			trozos = append(trozos, t)
		}
		i = hasta + 1
	}
	return trozos, omitidas
}
