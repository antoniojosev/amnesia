package salida

import (
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestPantallaTextoSimple(t *testing.T) {
	got := Pantalla([]byte("hola\r\nmundo\r\n"), 80, 24)
	if !reflect.DeepEqual(got, []string{"hola", "mundo"}) {
		t.Fatalf("%q", got)
	}
}

func TestPantallaQuitaColoresYTitulos(t *testing.T) {
	got := Pantalla([]byte("\x1b]0;titulo\x07\x1b[31mrojo\x1b[0m y \x1b[1;32mverde\x1b[0m\r\n"), 80, 24)
	if !reflect.DeepEqual(got, []string{"rojo y verde"}) {
		t.Fatalf("%q", got)
	}
}

// Una barra de progreso reescribe la misma línea con retornos de carro: la
// pantalla solo conserva el último estado.
func TestPantallaBarraDeProgreso(t *testing.T) {
	var b strings.Builder
	for i := 0; i <= 100; i += 10 {
		b.WriteString("\rdescargando " + strings.Repeat("#", i/10) + " " + itoa(i) + "%\x1b[K")
	}
	b.WriteString("\r\nlisto\r\n")
	got := Pantalla([]byte(b.String()), 80, 24)
	if len(got) != 2 || !strings.HasSuffix(got[0], "100%") || got[1] != "listo" {
		t.Fatalf("%q", got)
	}
}

// Un programa que redibuja con el cursor (arriba y reescribir) deja la pantalla
// final, no cada repintado.
func TestPantallaRedibujaConElCursor(t *testing.T) {
	flujo := "paso 1: pendiente\r\npaso 2: pendiente\r\n" +
		"\x1b[2A\r\x1b[Kpaso 1: ok\r\n\x1b[Kpaso 2: ok\r\n"
	got := Pantalla([]byte(flujo), 80, 24)
	if !reflect.DeepEqual(got, []string{"paso 1: ok", "paso 2: ok"}) {
		t.Fatalf("%q", got)
	}
}

// Lo que se salió por arriba de la pantalla sigue en el resultado.
func TestPantallaConservaElHistorial(t *testing.T) {
	var b strings.Builder
	for i := 1; i <= 100; i++ {
		b.WriteString("linea " + itoa(i) + "\r\n")
	}
	got := Pantalla([]byte(b.String()), 80, 24)
	if len(got) != 100 || got[0] != "linea 1" || got[99] != "linea 100" {
		t.Fatalf("%d líneas: %q ... %q", len(got), got[0], got[len(got)-1])
	}
}

// Una pantalla alternativa (vim, htop, un agente) se lee tal como se ve.
func TestPantallaAlternativa(t *testing.T) {
	flujo := "antes\r\n\x1b[?1049h\x1b[H\x1b[2JTUI arriba\r\nTUI abajo\x1b[?1049l\x1b[?1049h\x1b[H\x1b[2JOtra pantalla"
	got := Pantalla([]byte(flujo), 80, 24)
	if !reflect.DeepEqual(got, []string{"Otra pantalla"}) {
		t.Fatalf("%q", got)
	}
}

// El emulador contesta a las consultas por una tubería: no debe colgarse aunque
// nadie las lea.
func TestPantallaConConsultasNoSeCuelga(t *testing.T) {
	flujo := strings.Repeat("\x1b[c\x1b[6n\x1b]11;?\x07", 500) + "fin\r\n"
	got := Pantalla([]byte(flujo), 80, 24)
	if len(got) == 0 || got[len(got)-1] != "fin" {
		t.Fatalf("%q", got)
	}
}

func TestPantallaUnaLineaLargaNoSeParte(t *testing.T) {
	larga := strings.Repeat("x", 150)
	got := Pantalla([]byte(larga+"\r\n"), 80, 24)
	if len(got) != 1 || got[0] != larga {
		t.Fatalf("%q", got)
	}
}

func TestTextoPlanoDeRespaldo(t *testing.T) {
	got := textoPlano([]byte("\x1b[31mrojo\x1b[0m\r\nabc\rXY\r\n"))
	if !reflect.DeepEqual(got, []string{"rojo", "XY"}) {
		t.Fatalf("%q", got)
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var d []byte
	for ; n > 0; n /= 10 {
		d = append([]byte{byte('0' + n%10)}, d...)
	}
	return string(d)
}

func TestUltimasLineas(t *testing.T) {
	for _, c := range []struct {
		raw    string
		n      int
		quiero string
	}{
		{"a\nb\nc\n", 2, "b\nc\n"},
		{"a\nb\nc", 1, "b\nc"},
		{"a\nb\n", 5, "a\nb\n"},
		{"sin salto", 1, "sin salto"},
	} {
		if got := string(ultimasLineas([]byte(c.raw), c.n)); got != c.quiero {
			t.Errorf("ultimasLineas(%q, %d) = %q, quiero %q", c.raw, c.n, got, c.quiero)
		}
	}
}

// Muchas líneas cortas (cabe en el MiB del corte por bytes) no se emulan enteras:
// lo que pasa del historial se recorta antes. Sin el recorte tarda más de 10 s.
func TestPantallaConMuchasLineasCortasNoTarda(t *testing.T) {
	raw := []byte(strings.Repeat("x\r\n", 300000) + "fin\r\n")
	inicio := time.Now()
	ls := Pantalla(raw, 80, 24)
	if d := time.Since(inicio); d > 5*time.Second {
		t.Fatalf("tardó %v", d)
	}
	if len(ls) == 0 || ls[len(ls)-1] != "fin" || len(ls) > lineasAtras+altoMin {
		t.Fatalf("%d líneas, última %q", len(ls), ls[len(ls)-1])
	}
}
