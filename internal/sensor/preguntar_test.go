//go:build linux || darwin

package sensor

import (
	"io"
	"os"
	"sync"
	"testing"
	"time"

	cpty "github.com/creack/pty"
)

// terminalFalsa es una PTY real donde el papel de la terminal (el lado maestro) lo
// hace la prueba: lee lo que escribe quien pregunta y contesta lo que quiera.
func terminalFalsa(t *testing.T) (esclavo *os.File, maestro *os.File) {
	t.Helper()
	m, s, err := cpty.Open()
	if err != nil {
		t.Skipf("no hay PTY: %v", err)
	}
	t.Cleanup(func() { m.Close(); s.Close() })
	return s, m
}

// lee del maestro lo que escribió quien pregunta, hasta ver DA1 (lo último que manda).
func leerPregunta(t *testing.T, m *os.File) string {
	t.Helper()
	var acum []byte
	buf := make([]byte, 256)
	for limite := time.Now().Add(2 * time.Second); time.Now().Before(limite); {
		n, err := m.Read(buf)
		acum = append(acum, buf[:n]...)
		if string(acum) == Pregunta7600+ConsultaDA1 || err != nil {
			break
		}
	}
	return string(acum)
}

func TestPreguntarRecibeYDecodificaLaRespuesta(t *testing.T) {
	esclavo, maestro := terminalFalsa(t)
	go func() {
		if got := leerPregunta(t, maestro); got != Pregunta7600+ConsultaDA1 {
			t.Errorf("lo que escribió quien pregunta: %q", got)
		}
		_, _ = maestro.Write(CodificarRespuesta7600(ContextoPregunta{Host: "h", Terminal: "t-7", Texto: "hola", Permiso: AlcanceCompleto}))
		_, _ = maestro.WriteString("\x1b[?62;c")
	}()
	ctx, ok := Preguntar(esclavo, time.Second)
	if !ok || ctx.Terminal != "t-7" || ctx.Texto != "hola" || ctx.Permiso != AlcanceCompleto {
		t.Fatalf("ok=%v %+v", ok, ctx)
	}
}

// Sin respuesta de la terminal (ni a la pregunta ni a DA1) se rinde al tope: el
// hook de arranque no puede hacer esperar al agente.
func TestPreguntarSinRespuestaTerminaAlTope(t *testing.T) {
	esclavo, maestro := terminalFalsa(t)
	go func() { _, _ = io.Copy(io.Discard, maestro) }()
	t0 := time.Now()
	_, ok := Preguntar(esclavo, 300*time.Millisecond)
	if d := time.Since(t0); ok || d < 250*time.Millisecond || d > 400*time.Millisecond {
		t.Fatalf("ok=%v tardó %v (esperado ≈ 300 ms)", ok, d)
	}
}

// Una terminal que no entiende la pregunta pero contesta DA1 corta la espera enseguida.
func TestPreguntarTerminaEnCuantoLlegaDA1(t *testing.T) {
	esclavo, maestro := terminalFalsa(t)
	go func() {
		leerPregunta(t, maestro)
		_, _ = maestro.WriteString("\x1b[?62;4c")
	}()
	t0 := time.Now()
	_, ok := Preguntar(esclavo, 2*time.Second)
	if d := time.Since(t0); ok || d > gracia+250*time.Millisecond {
		t.Fatalf("ok=%v tardó %v (DA1 sin respuesta a 7600 debe cortar en ≈ %v)", ok, d, gracia)
	}
}

// El daemon contesta desde otra goroutine: la respuesta a DA1 puede llegar antes que
// la de la pregunta. La gracia la espera.
func TestPreguntarEsperaLaRespuestaQueLlegaTrasDA1(t *testing.T) {
	esclavo, maestro := terminalFalsa(t)
	var una sync.Once
	go func() {
		leerPregunta(t, maestro)
		_, _ = maestro.WriteString("\x1b[?62;4c")
		time.Sleep(gracia / 3)
		una.Do(func() {
			_, _ = maestro.Write(CodificarRespuesta7600(ContextoPregunta{Terminal: "tarde", Texto: "x", Permiso: AlcanceMinimo}))
		})
	}()
	ctx, ok := Preguntar(esclavo, 2*time.Second)
	if !ok || ctx.Terminal != "tarde" {
		t.Fatalf("ok=%v %+v", ok, ctx)
	}
}

func TestPreguntarDejaLaTerminalComoEstaba(t *testing.T) {
	esclavo, maestro := terminalFalsa(t)
	go func() { _, _ = io.Copy(io.Discard, maestro) }()
	antes, ok := EcoActivo(esclavo)
	if !ok || !antes {
		t.Skipf("la PTY nueva no tiene eco (ok=%v antes=%v)", ok, antes)
	}
	Preguntar(esclavo, 100*time.Millisecond)
	if despues, _ := EcoActivo(esclavo); !despues {
		t.Fatal("Preguntar dejó la terminal sin eco")
	}
}

func TestPreguntarEnAlgoQueNoEsUnaTerminal(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "x")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, ok := Preguntar(f, 50*time.Millisecond); ok {
		t.Fatal("un archivo no contesta")
	}
}

// leerConPlazo lee de f lo que haya en los próximos d; vacío si no llega nada.
func leerConPlazo(f *os.File, d time.Duration) string {
	_ = f.SetReadDeadline(time.Now().Add(d))
	defer f.SetReadDeadline(time.Time{})
	buf := make([]byte, 256)
	n, _ := f.Read(buf)
	return string(buf[:n])
}

// Con la respuesta a la pregunta Preguntar no vuelve hasta ver también la de DA1: si
// volviera antes, el \x1b[?62;4c de la terminal le llegaría como teclado a quien tiene
// la terminal en modo crudo (el agente), que es lo que DA1 de centinela debía evitar.
func TestPreguntarConsumeLaRespuestaDA1QueLlegaDespuesDeLaRespuesta(t *testing.T) {
	esclavo, maestro := terminalFalsa(t)
	// El dueño de la terminal (un agente) la tiene en modo crudo antes y después.
	if _, ok := ponerRaw(esclavo); !ok {
		t.Skip("la PTY no admite modo crudo")
	}
	go func() {
		leerPregunta(t, maestro)
		_, _ = maestro.Write(CodificarRespuesta7600(ContextoPregunta{Terminal: "t-9", Texto: "hola", Permiso: AlcanceCompleto}))
		time.Sleep(30 * time.Millisecond)
		_, _ = maestro.WriteString("\x1b[?62;4c")
	}()
	ctx, ok := Preguntar(esclavo, 2*time.Second)
	if !ok || ctx.Terminal != "t-9" {
		t.Fatalf("ok=%v %+v", ok, ctx)
	}
	if resto := leerConPlazo(esclavo, 200*time.Millisecond); resto != "" {
		t.Fatalf("a la terminal le quedó por leer %q de la respuesta a DA1", resto)
	}
}

// Si la terminal contesta la pregunta pero nunca DA1, Preguntar devuelve la respuesta
// al agotar el tope (no la pierde).
func TestPreguntarSinDA1DevuelveLaRespuestaAlTope(t *testing.T) {
	esclavo, maestro := terminalFalsa(t)
	go func() {
		leerPregunta(t, maestro)
		_, _ = maestro.Write(CodificarRespuesta7600(ContextoPregunta{Terminal: "t-9", Permiso: AlcanceMinimo}))
	}()
	t0 := time.Now()
	ctx, ok := Preguntar(esclavo, 300*time.Millisecond)
	if !ok || ctx.Terminal != "t-9" || time.Since(t0) > 450*time.Millisecond {
		t.Fatalf("ok=%v %+v tardó %v", ok, ctx, time.Since(t0))
	}
}

// Al volver, Preguntar no deja ninguna goroutine leyendo la terminal: lo que la persona
// teclee después es para el dueño de la terminal, no para una lectura que quedó colgada.
func TestPreguntarNoDejaNadieLeyendoLaEntrada(t *testing.T) {
	esclavo, maestro := terminalFalsa(t)
	go func() {
		leerPregunta(t, maestro)
		_, _ = maestro.Write(CodificarRespuesta7600(ContextoPregunta{Terminal: "t-1", Permiso: AlcanceMinimo}))
		_, _ = maestro.WriteString("\x1b[?62;4c")
	}()
	if _, ok := Preguntar(esclavo, time.Second); !ok {
		t.Fatal("no hubo respuesta")
	}
	time.Sleep(400 * time.Millisecond)
	_, _ = maestro.WriteString("teclas\n")
	if got := leerConPlazo(esclavo, time.Second); got != "teclas\n" {
		t.Fatalf("el dueño de la terminal leyó %q; una lectura de Preguntar le robó la entrada", got)
	}
}
