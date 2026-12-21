package pty

import (
	"strings"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/sensor"
)

// sensorTransicion arma una transición del sensor: tipo 1 entrada, 2 inicio, 3 fin.
func sensorTransicion(tipo sensor.TipoTransicion, pos int, nombre string, codigo *int) sensor.Transicion {
	return sensor.Transicion{Tipo: tipo, Pos: pos, Nombre: nombre, Codigo: codigo}
}

func TestAnilloRango(t *testing.T) {
	a := nuevoAnillo(8)
	a.escribir([]byte("abcdef"))
	if b, tr := a.rango(2, 5); string(b) != "cde" || tr {
		t.Fatalf("%q %v", b, tr)
	}
	a.escribir([]byte("ghij")) // total 10, el anillo guarda "cdefghij"
	if b, tr := a.rango(2, 10); string(b) != "cdefghij" || tr {
		t.Fatalf("%q %v", b, tr)
	}
	if b, tr := a.rango(0, 5); string(b) != "cde" || !tr {
		t.Fatalf("lo que se salió del anillo se avisa: %q %v", b, tr)
	}
	if b, tr := a.rango(7, 100); string(b) != "hij" || tr {
		t.Fatalf("hasta ahora: %q %v", b, tr)
	}
	if b, _ := a.rango(9, 4); len(b) != 0 {
		t.Fatalf("rango vacío: %q", b)
	}
	// Dar la vuelta a mitad del rango.
	a.escribir([]byte("klm")) // total 13: "fghijklm"
	if b, tr := a.rango(8, 12); string(b) != "ijkl" || tr {
		t.Fatalf("%q %v", b, tr)
	}
}

// esperarComandos espera a que cond cumpla sobre los comandos de la terminal.
func esperarComandos(t *testing.T, term *Terminal, cond func([]Comando) bool) []Comando {
	t.Helper()
	tope := time.Now().Add(8 * time.Second)
	for {
		cs := term.Comandos()
		if cond(cs) {
			return cs
		}
		if time.Now().After(tope) {
			t.Fatalf("timeout; comandos: %+v", cs)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// Una shell que marca los comandos con OSC 133 (A/B al pintar el prompt, C al
// ejecutar, D con el código): cada comando queda segmentado con su línea, su
// código y exactamente su salida.
func TestComandosPorMarcas133(t *testing.T) {
	g := NuevoGestor(nil)
	script := `
printf '\033]133;A\007\033]133;B\007echo uno\r\n\033]133;C\007uno\r\n\033]133;D;0\007'
printf '\033]133;A\007\033]133;B\007make test\r\n\033]133;C\007'
printf 'ok  acme/a\r\nmain.go:9: error: boom\r\nFAIL\r\n'
printf '\033]133;D;2\007'
sleep 30`
	term, err := g.Crear(Opciones{ID: "m", Workspace: "acme", Persona: "ana", Cmd: []string{"bash", "--norc", "--noprofile", "-c", script}, Dir: t.TempDir(), Env: entorno()})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Terminar(time.Second)

	cs := esperarComandos(t, term, func(cs []Comando) bool { return len(cs) == 2 && !cs[1].EnCurso })
	if cs[0].Linea != "echo uno" || cs[0].Codigo == nil || *cs[0].Codigo != 0 || cs[0].FinAproximado {
		t.Fatalf("primero: %+v", cs[0])
	}
	if cs[1].Linea != "make test" || cs[1].Codigo == nil || *cs[1].Codigo != 2 || cs[1].FinAproximado || cs[1].N != 2 {
		t.Fatalf("segundo: %+v", cs[1])
	}
	b1, _ := term.SalidaDe(cs[0])
	if !strings.Contains(string(b1), "uno") || strings.Contains(string(b1), "boom") {
		t.Fatalf("salida del primero: %q", b1)
	}
	b2, trunc := term.SalidaDe(cs[1])
	if trunc || !strings.Contains(string(b2), "error: boom") || strings.Contains(string(b2), "uno\r\n") {
		t.Fatalf("salida del segundo: %q", b2)
	}
	if info := term.Info(); info.Workspace != "acme" || info.Persona != "ana" {
		t.Fatalf("la terminal no lleva su dueño: %+v", info)
	}
}

// Sin marcas de la shell, el sondeo del primer plano segmenta: el comando se
// ve corriendo, termina sin código (aproximado) y su salida es la suya.
func TestComandosPorSondeoDelPrimerPlano(t *testing.T) {
	g := NuevoGestor(nil)
	term, err := g.Crear(Opciones{ID: "s", Cmd: []string{"bash", "--norc", "--noprofile", "-i"}, Dir: t.TempDir(), Env: entorno()})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Terminar(time.Second)
	_ = term.Escribir([]byte("echo antes\n"))
	// Pasan dos sondeos con la shell libre: el comando siguiente empieza después.
	time.Sleep(2*IntervaloPrimerPlano + 100*time.Millisecond)
	_ = term.Escribir([]byte("bash -c 'echo ejecutando; echo \"error: boom\"; sleep 2; exit 3'\n"))

	cs := esperarComandos(t, term, func(cs []Comando) bool { return len(cs) == 1 && cs[0].EnCurso })
	if !strings.Contains(cs[0].Linea, "sleep 2") {
		t.Fatalf("la línea sale de la línea de comando del proceso: %+v", cs[0])
	}
	cs = esperarComandos(t, term, func(cs []Comando) bool { return len(cs) == 1 && !cs[0].EnCurso })
	c := cs[0]
	if c.Codigo != nil || !c.FinAproximado || !c.Hasta.After(c.Desde) {
		t.Fatalf("sin marcas no hay código y el fin es aproximado: %+v", c)
	}
	b, _ := term.SalidaDe(c)
	s := string(b)
	if !strings.Contains(s, "ejecutando") || !strings.Contains(s, "error: boom") {
		t.Fatalf("salida: %q", s)
	}
	if strings.Contains(s, "antes\r\n") {
		t.Fatalf("no debe traer la salida del comando anterior: %q", s)
	}
}

// Un fin de la shell que llega justo después de que el sondeo cerrara el comando
// completa su código en vez de abrir un comando fantasma.
func TestFinConCodigoCompletaElComandoCerradoPorElSondeo(t *testing.T) {
	g := NuevoGestor(nil)
	term, err := g.Crear(Opciones{ID: "x", Cmd: []string{"bash", "--norc", "--noprofile", "-c", "sleep 30"}, Dir: t.TempDir(), Env: entorno()})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Terminar(time.Second)
	cero := 4
	term.alTransicion(sensorTransicion(2, -1, "cmd", nil)) // inicio por sondeo
	term.alTransicion(sensorTransicion(3, -1, "", nil))    // fin por sondeo
	term.alTransicion(sensorTransicion(3, 0, "", &cero))   // la shell trae el código
	cs := term.Comandos()
	if len(cs) != 1 || cs[0].Codigo == nil || *cs[0].Codigo != 4 || cs[0].FinAproximado {
		t.Fatalf("%+v", cs)
	}
}

// El sensor entrega desde dos goroutines: el fin que vio el sondeo puede llegar
// después del prompt nuevo (B) que entregó el lector. Ese fin no borra la entrada
// y el comando siguiente lleva la línea tecleada.
func TestUnFinTardioDelSondeoNoBorraLaEntrada(t *testing.T) {
	g := NuevoGestor(nil)
	term, err := g.Crear(Opciones{ID: "x", Cmd: []string{"bash", "--norc", "--noprofile", "-c", "sleep 30"}, Dir: t.TempDir(), Env: entorno()})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Terminar(time.Second)
	cero, tecleado := 0, "make test\r\n"
	term.mu.Lock()
	base := int(term.anillo.total)
	term.anillo.escribir([]byte(tecleado))
	term.baseTrozo = uint64(base)
	term.mu.Unlock()
	term.alTransicion(sensorTransicion(sensor.TransFin, 0, "", &cero))                  // D del lector
	term.alTransicion(sensorTransicion(sensor.TransEntrada, 0, "", nil))                // B del lector
	term.alTransicion(sensorTransicion(sensor.TransFin, -1, "", nil))                   // el fin del sondeo, tarde
	term.alTransicion(sensorTransicion(sensor.TransInicio, len(tecleado), "make", nil)) // C
	cs := term.Comandos()
	if len(cs) == 0 || cs[len(cs)-1].Linea != "make test" {
		t.Fatalf("el comando perdió la línea tecleada: %+v", cs)
	}
}
