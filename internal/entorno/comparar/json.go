package comparar

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// diffJSON compara dos cuerpos JSON por estructura. ok=false si alguno no es
// JSON válido (un solo valor, sin texto detrás).
//
// Los objetos se comparan por clave; las listas, por posición: un elemento
// insertado al principio desplaza a los demás y aparecen como cambiados. Los
// números se comparan por valor (1 y 1.0 son iguales).
func diffJSON(base, rama string, op Opciones) (difs []Diferencia, omitidas int, ok bool) {
	a, okA := leerJSON(base)
	b, okB := leerJSON(rama)
	if !okA || !okB {
		return nil, 0, false
	}
	c := &comp{max: op.MaxDiferencias, ignorar: map[string]bool{}}
	if c.max <= 0 {
		c.max = MaxDiferencias
	}
	for _, i := range op.Ignorar {
		if i = strings.TrimSpace(i); i != "" {
			c.ignorar[i] = true
		}
	}
	c.comparar("$", a, b)
	return c.difs, c.omitidas, true
}

func leerJSON(s string) (any, bool) {
	dec := json.NewDecoder(strings.NewReader(s))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, false
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, false // texto sobrante tras el valor
	}
	return v, true
}

type comp struct {
	max      int
	ignorar  map[string]bool
	difs     []Diferencia
	omitidas int
}

func (c *comp) anotar(d Diferencia) {
	if len(c.difs) >= c.max {
		c.omitidas++
		return
	}
	c.difs = append(c.difs, d)
}

func (c *comp) comparar(ruta string, a, b any) {
	switch x := a.(type) {
	case map[string]any:
		if y, ok := b.(map[string]any); ok {
			c.objetos(ruta, x, y)
			return
		}
	case []any:
		if y, ok := b.([]any); ok {
			c.listas(ruta, x, y)
			return
		}
	default:
		if igualEscalar(a, b) {
			return
		}
	}
	c.anotar(Diferencia{Ruta: ruta, Tipo: DifCambiado, Base: valor(a), Rama: valor(b)})
}

func (c *comp) objetos(ruta string, a, b map[string]any) {
	claves := make([]string, 0, len(a)+len(b))
	for k := range a {
		claves = append(claves, k)
	}
	for k := range b {
		if _, hay := a[k]; !hay {
			claves = append(claves, k)
		}
	}
	sort.Strings(claves)
	for _, k := range claves {
		r := rutaClave(ruta, k)
		if c.ignorar[k] || c.ignorar[r] {
			continue
		}
		va, enA := a[k]
		vb, enB := b[k]
		switch {
		case enA && enB:
			c.comparar(r, va, vb)
		case enA:
			c.anotar(Diferencia{Ruta: r, Tipo: DifSoloBase, Base: valor(va)})
		default:
			c.anotar(Diferencia{Ruta: r, Tipo: DifSoloRama, Rama: valor(vb)})
		}
	}
}

func (c *comp) listas(ruta string, a, b []any) {
	for i := 0; i < len(a) || i < len(b); i++ {
		r := ruta + "[" + strconv.Itoa(i) + "]"
		if c.ignorar[r] {
			continue
		}
		switch {
		case i < len(a) && i < len(b):
			c.comparar(r, a[i], b[i])
		case i < len(a):
			c.anotar(Diferencia{Ruta: r, Tipo: DifSoloBase, Base: valor(a[i])})
		default:
			c.anotar(Diferencia{Ruta: r, Tipo: DifSoloRama, Rama: valor(b[i])})
		}
	}
}

var claveSimple = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func rutaClave(ruta, k string) string {
	if claveSimple.MatchString(k) {
		return ruta + "." + k
	}
	return ruta + "[" + strconv.Quote(k) + "]"
}

func igualEscalar(a, b any) bool {
	na, okA := a.(json.Number)
	nb, okB := b.(json.Number)
	if okA && okB {
		ra, ok1 := new(big.Rat).SetString(na.String())
		rb, ok2 := new(big.Rat).SetString(nb.String())
		if ok1 && ok2 {
			return ra.Cmp(rb) == 0
		}
		return na == nb
	}
	return a == b // string, bool y nil; un tipo distinto es distinto
}

// valor es el JSON compacto de v, recortado a maxValor caracteres.
func valor(v any) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return "?"
	}
	return recortar(strings.TrimSpace(buf.String()), maxValor)
}
