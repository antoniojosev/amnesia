package logs

import (
	"fmt"
	"strings"
	"testing"
)

func textos(ls []Linea) string {
	var p []string
	for _, l := range ls {
		p = append(p, l.Texto)
	}
	return strings.Join(p, ",")
}

func TestAnilloDescartaLasMasViejas(t *testing.T) {
	a := NuevoAnillo(3, 0)
	for i := 1; i <= 5; i++ {
		l := a.Poner(Linea{Miembro: "m", Texto: fmt.Sprint(i)})
		if l.Seq != uint64(i) {
			t.Fatalf("seq %d", l.Seq)
		}
	}
	if a.Len() != 3 || a.Ultimo() != 5 {
		t.Fatalf("len %d último %d", a.Len(), a.Ultimo())
	}
	if got := textos(a.Todas()); got != "3,4,5" {
		t.Fatal(got)
	}
	if got := textos(a.Cola(Filtro{}, 2)); got != "4,5" {
		t.Fatal(got)
	}
}

func TestAnilloTopeDeBytes(t *testing.T) {
	a := NuevoAnillo(100, 1000)
	for i := 0; i < 10; i++ {
		a.Poner(Linea{Miembro: "m", Texto: strings.Repeat("x", 300)})
	}
	if a.Len() >= 10 || a.Len() == 0 || a.bytes > 1000 {
		t.Fatalf("el tope de bytes no se respetó: %d líneas, %d bytes", a.Len(), a.bytes)
	}
	// Una línea más grande que el tope entero entra igual (y deja solo a ella).
	a.Poner(Linea{Miembro: "m", Texto: strings.Repeat("y", 5000)})
	if a.Len() != 1 {
		t.Fatalf("len %d", a.Len())
	}
}

func TestAnilloDespuesYFiltros(t *testing.T) {
	a := NuevoAnillo(4, 0)
	for i := 1; i <= 6; i++ {
		m, n := "api", ""
		if i%2 == 0 {
			m = "db"
		}
		if i == 3 {
			n = NivelError
		}
		a.Poner(Linea{Miembro: m, Nivel: n, Texto: fmt.Sprint(i)})
	}
	// En el anillo quedan 3,4,5,6.
	if got := textos(a.Despues(3, Filtro{}, 10)); got != "4,5,6" {
		t.Fatal(got)
	}
	if got := textos(a.Despues(0, Filtro{}, 10)); got != "3,4,5,6" {
		t.Fatalf("un seq anterior al anillo devuelve todo: %s", got)
	}
	if got := textos(a.Despues(6, Filtro{}, 10)); got != "" {
		t.Fatal(got)
	}
	if got := textos(a.Despues(99, Filtro{}, 10)); got != "" {
		t.Fatal(got)
	}
	for _, seq := range []uint64{1 << 63, 1<<64 - 1, 1<<63 + 5} {
		if got := a.Despues(seq, Filtro{}, 10); len(got) != 0 {
			t.Fatalf("un seq enorme no devuelve nada ni entra en pánico: %v", got)
		}
	}
	if got := NuevoAnillo(3, 0).Despues(0, Filtro{}, 10); len(got) != 0 {
		t.Fatal(got)
	}
	if got := textos(a.Despues(3, Filtro{}, 2)); got != "4,5" {
		t.Fatal(got)
	}
	if got := textos(a.Cola(Filtro{Miembro: "db"}, 10)); got != "4,6" {
		t.Fatal(got)
	}
	if got := textos(a.Cola(Filtro{Nivel: NivelError}, 10)); got != "3" {
		t.Fatal(got)
	}
	if a.Cola(Filtro{}, 0) != nil {
		t.Fatal("cola de 0 es vacía")
	}
}
