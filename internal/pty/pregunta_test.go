//go:build linux

package pty

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/sensor"
)

// TestAyudantePregunta no es una prueba: es el programa que pregunta a la terminal.
// Las pruebas de abajo lanzan este mismo binario dentro de una PTY del daemon, con
// el nombre de proceso que quieran (un enlace), y miran lo que imprime.
func TestAyudantePregunta(t *testing.T) {
	if os.Getenv("AMNESIA_HELPER") != "pregunta" {
		t.Skip("ayudante: solo lo lanzan las pruebas de la pregunta a la terminal")
	}
	tty, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
	if err != nil {
		fmt.Println("SINTTY")
		os.Exit(0)
	}
	defer tty.Close()
	ctx, ok := sensor.Preguntar(tty, 1500*time.Millisecond)
	if !ok {
		fmt.Println("SINRESP")
		os.Exit(0)
	}
	fmt.Printf("RESP terminal=%s permiso=%s texto=%s\n", ctx.Terminal, ctx.Permiso, ctx.Texto)
	os.Exit(0)
}

// ayudanteComo crea un enlace al binario de pruebas con el nombre de proceso dado y
// devuelve el comando que lo lanza (con args de más, como los de un ssh).
func ayudanteComo(t *testing.T, nombre string, args ...string) []string {
	t.Helper()
	enlace := filepath.Join(t.TempDir(), nombre)
	if err := os.Symlink(os.Args[0], enlace); err != nil {
		t.Fatal(err)
	}
	return append([]string{enlace, "-test.run=^TestAyudantePregunta$"}, args...)
}

func entornoAyudante() []string {
	return append(entorno(), "AMNESIA_HELPER=pregunta")
}

// correrAyudante lanza el ayudante en una terminal del gestor y devuelve lo que imprimió.
func correrAyudante(t *testing.T, g *Gestor, cmd []string) string {
	t.Helper()
	term, err := g.Crear(Opciones{ID: "p", Workspace: "acme", Cmd: cmd, Dir: t.TempDir(), Env: entornoAyudante()})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Terminar(time.Second)
	c := term.Enganchar()
	defer c.Soltar()
	var acum bytes.Buffer
	tope := time.After(10 * time.Second)
	for !strings.Contains(acum.String(), "RESP") && !strings.Contains(acum.String(), "SINRESP") && !strings.Contains(acum.String(), "SINTTY") {
		select {
		case b, ok := <-c.Salida:
			if !ok {
				t.Fatalf("la terminal terminó sin respuesta del ayudante; salida: %q", acum.String())
			}
			acum.Write(b)
		case <-tope:
			t.Fatalf("timeout; salida: %q", acum.String())
		}
	}
	return acum.String()
}

// Un proceso de una terminal del daemon pregunta por OSC 7600 y recibe, ya
// decodificada, la respuesta que el daemon escribe.
func TestUnProcesoPreguntaYRecibeLaRespuesta(t *testing.T) {
	var mu sync.Mutex
	var vista []Pregunta
	g := NuevoGestor(nil)
	g.AlPreguntar = func(p Pregunta) []byte {
		mu.Lock()
		vista = append(vista, p)
		mu.Unlock()
		return sensor.CodificarRespuesta7600(sensor.ContextoPregunta{Terminal: p.Terminal.ID, Texto: "hola desde " + p.Comando, Permiso: sensor.AlcanceCompleto})
	}
	salida := correrAyudante(t, g, ayudanteComo(t, "ayudante"))
	if !strings.Contains(salida, "RESP terminal=p permiso=completo texto=hola desde ayudante") {
		t.Fatalf("no llegó la respuesta decodificada: %q", salida)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(vista) != 1 || vista[0].Comando != "ayudante" || vista[0].Terminal.Workspace != "acme" || sensor.EsRemoto(vista[0].Comando) {
		t.Fatalf("lo que supo el daemon de la pregunta: %+v", vista)
	}
}

// Una respuesta que el daemon tiene lista demasiado tarde (quien preguntó ya se rindió) no
// se escribe: con el eco apagado se la leería como teclado el agente.
func TestUnaRespuestaTardiaSeDescarta(t *testing.T) {
	g := NuevoGestor(nil)
	g.AlPreguntar = func(p Pregunta) []byte {
		time.Sleep(vigenciaPregunta + 200*time.Millisecond)
		return sensor.CodificarRespuesta7600(sensor.ContextoPregunta{Terminal: p.Terminal.ID, Texto: "tarde", Permiso: sensor.AlcanceCompleto})
	}
	salida := correrAyudante(t, g, ayudanteComo(t, "ayudante"))
	if !strings.Contains(salida, "SINRESP") {
		t.Fatalf("se escribió una respuesta fuera de vigencia: %q", salida)
	}
}

// El daemon ve el proceso en primer plano (aquí uno llamado ssh) y su línea de comando:
// con eso decide si la pregunta viene de otra máquina.
func TestLaPreguntaLlevaElProcesoEnPrimerPlano(t *testing.T) {
	var mu sync.Mutex
	var vista []Pregunta
	g := NuevoGestor(nil)
	g.AlPreguntar = func(p Pregunta) []byte {
		mu.Lock()
		vista = append(vista, p)
		mu.Unlock()
		return nil
	}
	salida := correrAyudante(t, g, ayudanteComo(t, "ssh", "qa-server"))
	if !strings.Contains(salida, "SINRESP") {
		t.Fatalf("sin respuesta del daemon, el ayudante debía quedarse sin contexto: %q", salida)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(vista) != 1 {
		t.Fatalf("preguntas atendidas: %d", len(vista))
	}
	p := vista[0]
	if p.Comando != "ssh" || !sensor.EsRemoto(p.Comando) || sensor.DestinoRemoto(p.Comando, p.Linea) != "qa-server" {
		t.Fatalf("comando %q, línea %q", p.Comando, p.Linea)
	}
	if p.Carpeta == "" {
		t.Fatal("falta la carpeta del proceso en primer plano")
	}
}

// Una terminal sin quien atienda la pregunta no la contesta.
func TestSinAtenderLaPreguntaNoSeContesta(t *testing.T) {
	salida := correrAyudante(t, NuevoGestor(nil), ayudanteComo(t, "ayudante"))
	if !strings.Contains(salida, "SINRESP") {
		t.Fatalf("%q", salida)
	}
}

// Un envoltorio (un script, «gcloud compute ssh», «vagrant ssh») es el líder del
// grupo en primer plano y lanza el ssh dentro del mismo grupo: la pregunta de ese
// ssh sigue siendo remota, con el destino que sale de la línea del ssh.
func TestUnEnvoltorioQueLanzaSshSigueSiendoRemoto(t *testing.T) {
	var mu sync.Mutex
	var vista []Pregunta
	g := NuevoGestor(nil)
	g.AlPreguntar = func(p Pregunta) []byte {
		mu.Lock()
		vista = append(vista, p)
		mu.Unlock()
		return nil
	}
	cmd := ayudanteComo(t, "ssh", "qa-server")
	// «; true» evita que sh haga exec del ssh: el líder del grupo es sh, no ssh.
	salida := correrAyudante(t, g, []string{"sh", "-c", strings.Join(cmd, " ") + "; true"})
	if !strings.Contains(salida, "SINRESP") {
		t.Fatalf("sin respuesta del daemon, el ayudante debía quedarse sin contexto: %q", salida)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(vista) != 1 {
		t.Fatalf("preguntas atendidas: %d", len(vista))
	}
	p := vista[0]
	if !sensor.EsRemoto(p.Comando) || p.Comando != "ssh" || sensor.DestinoRemoto(p.Comando, p.Linea) != "qa-server" {
		t.Fatalf("el envoltorio ocultó al ssh: comando %q, línea %q", p.Comando, p.Linea)
	}
}

// Un envoltorio sin ssh dentro sigue siendo local.
func TestUnEnvoltorioSinSshSigueSiendoLocal(t *testing.T) {
	var mu sync.Mutex
	var vista []Pregunta
	g := NuevoGestor(nil)
	g.AlPreguntar = func(p Pregunta) []byte {
		mu.Lock()
		vista = append(vista, p)
		mu.Unlock()
		return nil
	}
	cmd := ayudanteComo(t, "ayudante")
	correrAyudante(t, g, []string{"sh", "-c", strings.Join(cmd, " ") + "; true"})
	mu.Lock()
	defer mu.Unlock()
	if len(vista) != 1 || sensor.EsRemoto(vista[0].Comando) || vista[0].Comando != "sh" {
		t.Fatalf("%+v", vista)
	}
}
