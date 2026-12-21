package domain

import (
	"errors"
	"math/rand"
	"strings"
	"testing"
)

func suma(xs []int) int {
	n := 0
	for _, x := range xs {
		n += x
	}
	return n
}

func TestPesosDelPaqueteSuman100YEstanEnOrden(t *testing.T) {
	var pct int
	var nombres []string
	for _, p := range PesosPaquete() {
		pct += p.Pct
		nombres = append(nombres, p.Nombre)
	}
	if pct != 100 {
		t.Fatalf("los pesos suman %d", pct)
	}
	if got := strings.Join(nombres, ","); got != "tarjeta,convenciones,decisiones,sesiones,problemas" {
		t.Fatalf("orden de secciones: %s", got)
	}
	// §5: 35 / 15 / 20 / 20 / 10.
	quiere := []int{35, 15, 20, 20, 10}
	for i, p := range PesosPaquete() {
		if p.Pct != quiere[i] {
			t.Errorf("%s: %d%%, quiere %d%%", p.Nombre, p.Pct, quiere[i])
		}
	}
}

func TestRepartirRespetaTopesPorPeso(t *testing.T) {
	// Todas piden de más: cada una recibe su parte.
	got := Repartir(1000, []int{9999, 9999, 9999, 9999, 9999}, []int{35, 15, 20, 20, 10})
	quiere := []int{350, 150, 200, 200, 100}
	for i := range quiere {
		if got[i] != quiere[i] {
			t.Fatalf("reparto %v, quiere %v", got, quiere)
		}
	}
}

func TestRepartirDaLoQueSobraALasQueAunPiden(t *testing.T) {
	// La primera solo pide 100 de sus 350: los 250 restantes se reparten entre las demás por peso.
	got := Repartir(1000, []int{100, 9999, 9999, 9999, 9999}, []int{35, 15, 20, 20, 10})
	if got[0] != 100 {
		t.Fatalf("la primera recibe lo que pide: %v", got)
	}
	if suma(got) != 1000 {
		t.Fatalf("no se desperdicia nada si alguien aún pide: %v (suma %d)", got, suma(got))
	}
	// Las demás crecen en proporción a su peso (15:20:20:10).
	if !(got[1] > 150 && got[2] > 200 && got[3] > 200 && got[4] > 100) || got[2] != got[3] || got[1] >= got[2] || got[4] >= got[1] {
		t.Fatalf("sobrante repartido por peso: %v", got)
	}
}

func TestRepartirNuncaPasaDeLoPedidoNiDelTotal(t *testing.T) {
	got := Repartir(1000, []int{10, 20, 0, 5, 0}, []int{35, 15, 20, 20, 10})
	if got[0] != 10 || got[1] != 20 || got[2] != 0 || got[3] != 5 || got[4] != 0 {
		t.Fatalf("%v", got)
	}
	if got := Repartir(0, []int{5}, []int{1}); got[0] != 0 {
		t.Fatalf("sin presupuesto no hay nada: %v", got)
	}
	if got := Repartir(-5, []int{5}, []int{1}); got[0] != 0 {
		t.Fatalf("presupuesto negativo: %v", got)
	}
	if got := Repartir(100, []int{5, 5}, []int{1}); suma(got) != 0 {
		t.Fatalf("pesos que no calzan: %v", got)
	}
	// Una sección sin peso no recibe aunque pida.
	if got := Repartir(100, []int{50, 50}, []int{0, 1}); got[0] != 0 || got[1] != 50 {
		t.Fatalf("sin peso: %v", got)
	}
}

func TestRepartirPropiedades(t *testing.T) {
	rng := rand.New(rand.NewSource(7))
	for i := 0; i < 2000; i++ {
		n := 1 + rng.Intn(8)
		demandas, pesos := make([]int, n), make([]int, n)
		pedido := 0
		for j := range demandas {
			demandas[j], pesos[j] = rng.Intn(3000), 1+rng.Intn(50)
			pedido += demandas[j]
		}
		total := rng.Intn(6000)
		got := Repartir(total, demandas, pesos)
		for j := range got {
			if got[j] < 0 || got[j] > demandas[j] {
				t.Fatalf("caso %d: la sección %d recibe %d de %d pedidos (%v)", i, j, got[j], demandas[j], got)
			}
		}
		if suma(got) > total {
			t.Fatalf("caso %d: reparte %d de %d", i, suma(got), total)
		}
		// No se desperdicia: o se dio todo el presupuesto o se dio todo lo pedido.
		if suma(got) != total && suma(got) != pedido {
			t.Fatalf("caso %d: sobra presupuesto con demanda pendiente: total=%d pedido=%d dado=%d", i, total, pedido, suma(got))
		}
		// Determinista.
		otra := Repartir(total, demandas, pesos)
		for j := range got {
			if got[j] != otra[j] {
				t.Fatalf("caso %d: no es determinista", i)
			}
		}
	}
}

func TestConfigMemoriaDefectosYValidacion(t *testing.T) {
	c := ConfigMemoria{}.Normalizada()
	if c.PorMensaje != MensajeConservador || c.PaqueteChars != 10000 || c.Commits != CommitsInvisible {
		t.Fatalf("defectos: %+v", c)
	}
	if err := c.Validar(); err != nil {
		t.Fatal(err)
	}
	// Lo ya fijado no se pisa.
	c = ConfigMemoria{PorMensaje: MensajeAmplio, PaqueteChars: 4000, Commits: CommitsVisible}.Normalizada()
	if c.PorMensaje != MensajeAmplio || c.PaqueteChars != 4000 || c.Commits != CommitsVisible {
		t.Fatalf("normalizar pisó valores: %+v", c)
	}
	malos := map[string]ConfigMemoria{
		"modo raro":       {PorMensaje: "ruidoso", PaqueteChars: 5000, Commits: CommitsVisible},
		"chars de menos":  {PorMensaje: MensajeApagado, PaqueteChars: PaqueteCharsMin - 1, Commits: CommitsVisible},
		"chars de más":    {PorMensaje: MensajeApagado, PaqueteChars: PaqueteCharsMax + 1, Commits: CommitsVisible},
		"chars negativos": {PorMensaje: MensajeApagado, PaqueteChars: -1, Commits: CommitsVisible},
		"commits raro":    {PorMensaje: MensajeApagado, PaqueteChars: 5000, Commits: "a medias"},
	}
	for nombre, m := range malos {
		if err := m.Validar(); !errors.Is(err, ErrMemoriaInvalida) {
			t.Errorf("%s: esperaba ErrMemoriaInvalida, obtuve %v", nombre, err)
		}
	}
}

func TestLineaModoCommits(t *testing.T) {
	inv := LineaModoCommits(CommitsInvisible, "PER-001")
	if !strings.Contains(inv, "no escribas ids de tarjeta") || strings.Contains(inv, "PER-001") {
		t.Fatalf("invisible: %q", inv)
	}
	if v := LineaModoCommits(CommitsVisible, "PER-001"); !strings.Contains(v, "refs PER-001") {
		t.Fatalf("visible con tarjeta: %q", v)
	}
	if v := LineaModoCommits(CommitsVisible, ""); !strings.Contains(v, "refs ID") {
		t.Fatalf("visible sin tarjeta: %q", v)
	}
	for _, l := range []string{inv, LineaModoCommits(CommitsVisible, "")} {
		if strings.Contains(l, "\n") {
			t.Fatalf("es una línea: %q", l)
		}
	}
}
