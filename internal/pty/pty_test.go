package pty

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/testsys"
)

func TestAnillo(t *testing.T) {
	a := nuevoAnillo(8)
	a.escribir([]byte("abc"))
	if string(a.copia()) != "abc" {
		t.Fatalf("%q", a.copia())
	}
	a.escribir([]byte("defgh"))
	if string(a.copia()) != "abcdefgh" {
		t.Fatalf("lleno: %q", a.copia())
	}
	a.escribir([]byte("x\nyz"))
	// dio la vuelta: contiene "efghx\nyz" y la copia empieza tras el salto
	if string(a.copia()) != "yz" {
		t.Fatalf("vuelta: %q", a.copia())
	}
	a.escribir([]byte(strings.Repeat("q", 20)))
	if string(a.copia()) != strings.Repeat("q", 8) || a.total != 32 {
		t.Fatalf("grande: %q total %d", a.copia(), a.total)
	}
}

func entorno() []string {
	return []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME"), "TERM=xterm-256color", "LANG=C.UTF-8"}
}

// esperar lee del cliente hasta ver patron o agotar el tiempo.
func esperar(t *testing.T, c *Cliente, patron string, acum *bytes.Buffer) {
	t.Helper()
	tope := time.After(5 * time.Second)
	for !strings.Contains(acum.String(), patron) {
		select {
		case b, ok := <-c.Salida:
			if !ok {
				t.Fatalf("salida cerrada (%v) antes de ver %q; visto: %q", c.Err(), patron, acum.String())
			}
			acum.Write(b)
		case <-tope:
			t.Fatalf("timeout esperando %q; visto: %q", patron, acum.String())
		}
	}
}

func TestEcoReengancheYVariosClientes(t *testing.T) {
	salidas := make(chan Info, 1)
	g := NuevoGestor(func(i Info) { salidas <- i })
	term, err := g.Crear(Opciones{ID: "t1", Tarjeta: "PER-001", Cmd: []string{"bash", "--norc", "--noprofile"}, Dir: t.TempDir(), Env: entorno()})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Terminar(time.Second)

	c1 := term.Enganchar()
	var v1 bytes.Buffer
	if err := c1.Escribir([]byte("echo MARCA-$((40+2))\n")); err != nil {
		t.Fatal(err)
	}
	esperar(t, c1, "MARCA-42", &v1)

	// El cliente se va; la terminal sigue; otro cliente recibe el historial.
	c1.Soltar()
	if _, ok := <-c1.Salida; ok {
		// puede quedar un frame en cola; lo vaciamos
		for range c1.Salida {
		}
	}
	if !term.Info().Viva {
		t.Fatal("la terminal debe sobrevivir sin clientes")
	}
	c2 := term.Enganchar()
	c3 := term.Enganchar()
	var v2, v3 bytes.Buffer
	esperar(t, c2, "MARCA-42", &v2) // replay del anillo
	_ = c2.Escribir([]byte("echo OTRA-$((1+1))\n"))
	esperar(t, c2, "OTRA-2", &v2)
	esperar(t, c3, "OTRA-2", &v3) // los dos clientes ven la salida en vivo

	if err := c2.Redimensionar(200, 50); err != nil {
		t.Fatal(err)
	}
	_ = c2.Escribir([]byte("stty size; exit 3\n"))
	esperar(t, c2, "50 200", &v2)

	select {
	case i := <-salidas:
		if i.Viva || i.Codigo != 3 || i.Tarjeta != "PER-001" {
			t.Fatalf("info de salida: %+v", i)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no se avisó la salida")
	}
	for range c3.Salida {
	}
	if !errors.Is(c3.Err(), ErrTerminada) {
		t.Fatalf("c3 debe cerrarse por terminada: %v", c3.Err())
	}
	// Una terminal terminada aún enseña su historial.
	c4 := term.Enganchar()
	var v4 bytes.Buffer
	for b := range c4.Salida {
		v4.Write(b)
	}
	if !strings.Contains(v4.String(), "OTRA-2") {
		t.Fatal("el anillo de una terminal terminada debe seguir legible")
	}
	if err := c4.Escribir([]byte("x")); !errors.Is(err, ErrTerminada) {
		t.Fatalf("escribir en terminada: %v", err)
	}
	// El id se puede reutilizar.
	if _, err := g.Crear(Opciones{ID: "t1", Cmd: []string{"true"}, Env: entorno()}); err != nil {
		t.Fatalf("reutilizar id: %v", err)
	}
}

func TestClienteLentoSeCortaSinBloquear(t *testing.T) {
	g := NuevoGestor(nil)
	term, err := g.Crear(Opciones{ID: "lento", Cmd: []string{"bash", "-c", "yes | head -c 20000000; sleep 0.2"}, Env: entorno()})
	if err != nil {
		t.Fatal(err)
	}
	lento := term.Enganchar() // nunca lee
	select {
	case <-term.Hecho():
	case <-time.After(10 * time.Second):
		t.Fatal("la terminal se bloqueó por un cliente que no lee")
	}
	n := 0
	for range lento.Salida {
		n++
	}
	if !errors.Is(lento.Err(), ErrClienteLento) {
		t.Fatalf("debe cortarse por lento: %v (frames %d)", lento.Err(), n)
	}
}

func TestTerminarMataElGrupo(t *testing.T) {
	g := NuevoGestor(nil)
	// El proceso y su hijo ignoran SIGHUP: Terminar debe acabar con SIGKILL al grupo.
	marca := filepath.Join(t.TempDir(), "hijo.pid")
	term, err := g.Crear(Opciones{ID: "grupo", Cmd: []string{"bash", "-c", "trap '' HUP; sleep 30 & echo $! > " + marca + "; wait"}, Env: entorno()})
	if err != nil {
		t.Fatal(err)
	}
	var pidHijo int
	for i := 0; i < 100 && pidHijo == 0; i++ {
		if b, err := os.ReadFile(marca); err == nil {
			pidHijo, _ = strconv.Atoi(strings.TrimSpace(string(b)))
		}
		time.Sleep(20 * time.Millisecond)
	}
	if pidHijo == 0 {
		t.Fatal("el hijo no arrancó")
	}
	inicio := time.Now()
	term.Terminar(300 * time.Millisecond)
	if time.Since(inicio) > 3*time.Second {
		t.Fatal("Terminar tardó demasiado")
	}
	if term.Info().Viva {
		t.Fatal("debe estar muerta")
	}
	time.Sleep(50 * time.Millisecond)
	if testsys.Vivo(pidHijo) {
		testsys.Matar(pidHijo)
		t.Fatal("el hijo sobrevivió a Terminar")
	}
	if _, err := g.Crear(Opciones{ID: "x", Env: entorno()}); err == nil {
		t.Fatal("sin comando debe fallar")
	}
	if len(g.Listar()) != 1 {
		t.Fatal("listar")
	}
	if err := g.Olvidar("grupo"); err != nil {
		t.Fatal(err)
	}
}

// TerminarTodas no vuelve hasta que el aviso de salida de cada terminal
// terminó: el daemon cierra la memoria justo después y el aviso la usa.
func TestTerminarTodasEsperaElAvisoDeSalida(t *testing.T) {
	var avisos atomic.Int32
	g := NuevoGestor(func(Info) {
		time.Sleep(300 * time.Millisecond) // el aviso tarda más que recoger el proceso
		avisos.Add(1)
	})
	for _, id := range []string{"a", "b"} {
		if _, err := g.Crear(Opciones{ID: id, Cmd: []string{"bash", "--norc"}, Env: entorno()}); err != nil {
			t.Fatal(err)
		}
	}
	g.TerminarTodas(time.Second)
	if n := avisos.Load(); n != 2 {
		t.Fatalf("TerminarTodas volvió con %d de 2 avisos terminados", n)
	}
	for _, i := range g.Listar() {
		if i.Viva {
			t.Errorf("%s sigue viva", i.ID)
		}
	}
}

func TestDirInexistenteDaErrorClaro(t *testing.T) {
	g := NuevoGestor(func(Info) {})
	dir := filepath.Join(t.TempDir(), "no-existe")
	_, err := g.Crear(Opciones{ID: "t1", Cmd: []string{"bash", "--norc"}, Dir: dir, Env: entorno()})
	if err == nil || !strings.Contains(err.Error(), dir) {
		t.Fatalf("esperaba error que nombre %s, llegó %v", dir, err)
	}
}

func TestConTerminal(t *testing.T) {
	got := strings.Join(conTerminal([]string{"HOME=/h", "TERM="}), " ")
	if got != "HOME=/h TERM=xterm-256color COLORTERM=truecolor" {
		t.Fatal(got)
	}
	got = strings.Join(conTerminal([]string{"TERM=screen", "COLORTERM=24bit"}), " ")
	if got != "TERM=screen COLORTERM=24bit" {
		t.Fatal(got)
	}
}

// El daemon contesta la consulta de OSC 7501 y NINGUNA otra (DA1, DA2, DSR,
// colores…): esas las contesta xterm.js, y dos respuestas a DA1 meterían basura
// en la entrada del agente.
func TestSensorSoloContestaLaConsulta7501(t *testing.T) {
	g := NuevoGestor(nil)
	script := `stty raw -echo
printf '\033[c\033[0c\033[>c\033[=c\033[5n\033[6n\033]10;?\033\\\033]11;?\007\033]4;1;?\007\033[>0q\033[?u'
read -r -s -t 1 -n 64 x
printf 'A=[%s]\n' "$(printf %s "$x" | od -An -tx1 | tr -d ' \n')"
printf '\033]7501;?\033\\'
read -r -s -t 5 -n 10 y
printf 'B=[%s]\n' "$(printf %s "$y" | od -An -tx1 | tr -d ' \n')"
echo FIN`
	term, err := g.Crear(Opciones{ID: "q", Cmd: []string{"bash", "--norc", "--noprofile", "-c", script}, Dir: t.TempDir(), Env: entorno()})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Terminar(time.Second)
	c := term.Enganchar()
	defer c.Soltar()
	var acum bytes.Buffer
	esperar(t, c, "FIN", &acum)
	salida := acum.String()
	if !strings.Contains(salida, "A=[]") {
		t.Fatalf("el daemon contestó a una consulta que no es de OSC 7501: %q", salida)
	}
	// La respuesta a 7501 es exactamente ESC ] 7 5 0 1 ; ? ESC \ (10 bytes).
	if !strings.Contains(salida, "B=[1b5d373530313b3f1b5c]") {
		t.Fatalf("falta la respuesta a la consulta 7501: %q", salida)
	}
}

// Con el eco encendido la respuesta a 7501 (idéntica a la consulta) volvería a la
// salida como eco de la línea y el sensor la tomaría por otra consulta: un bucle
// sin fin. Con `stty -echoctl` el eco de ESC es el byte crudo, así que el bucle se
// reproduce sin más; el daemon no debe contestar y la salida lleva solo la consulta
// que el propio script imprimió.
func TestNoHayBucleDeEcoConLaConsulta7501(t *testing.T) {
	g := NuevoGestor(nil)
	script := `stty -echoctl
printf '\033]7501;?\033\\'
sleep 1
echo FIN`
	term, err := g.Crear(Opciones{ID: "eco", Cmd: []string{"bash", "--norc", "--noprofile", "-c", script}, Dir: t.TempDir(), Env: entorno()})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Terminar(time.Second)
	c := term.Enganchar()
	defer c.Soltar()
	var acum bytes.Buffer
	esperar(t, c, "FIN", &acum)
	if n := strings.Count(acum.String(), "\x1b]7501;?"); n != 1 {
		t.Fatalf("la salida lleva %d consultas 7501 (1 es la del script, el resto son respuestas devueltas por el eco): %d bytes", n, acum.Len())
	}
}

// SuscribirEstados reparte los cambios de estado de todas las terminales del
// gestor: las que ya existían al suscribirse y las que se crean después, y
// también el último estado al cerrarse una terminal.
func TestSuscribirEstadosRecibeLosCambiosDeTodasLasTerminales(t *testing.T) {
	g := NuevoGestor(nil)
	cambios, soltar := g.SuscribirEstados()
	defer soltar()
	script := `printf '\033]7501;state=working:app=x\033\\'; sleep 0.3; printf '\033]7501;state=blocked:app=x:kind=permission\033\\'; sleep 0.3`
	for _, id := range []string{"a", "b"} {
		term, err := g.Crear(Opciones{ID: id, Tarjeta: "ACME-1", Cmd: []string{"bash", "--norc", "--noprofile", "-c", script}, Dir: t.TempDir(), Env: entorno()})
		if err != nil {
			t.Fatal(err)
		}
		defer term.Terminar(time.Second)
	}
	visto := map[string]map[string]bool{"a": {}, "b": {}}
	tope := time.After(5 * time.Second)
	for !(visto["a"]["blocked"] && visto["b"]["blocked"]) {
		select {
		case c := <-cambios:
			if c.Terminal.Tarjeta != "ACME-1" {
				t.Fatalf("el cambio lleva la terminal: %+v", c.Terminal)
			}
			visto[c.Terminal.ID][c.Estado.Agente] = true
		case <-tope:
			t.Fatalf("faltan cambios de estado: %v", visto)
		}
	}
	// Soltar la suscripción deja de entregar.
	soltar()
	g.mu.Lock()
	n := len(g.subsEstado)
	g.mu.Unlock()
	if n != 0 {
		t.Fatalf("la suscripción debía soltarse: %d", n)
	}
}
