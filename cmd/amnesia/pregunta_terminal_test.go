//go:build linux

package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
	"unsafe"

	cpty "github.com/creack/pty"

	"github.com/antoniojosev/amnesia/internal/sensor"
)

// TestAyudanteHook no es una prueba: es el binario de amnesia ejecutando
// `amnesia hook terminal`, como lo lanza Claude Code (entrada y salida por pipes, la
// terminal solo como terminal de control).
func TestAyudanteHook(t *testing.T) {
	if os.Getenv("AMNESIA_HELPER") != "hook" {
		t.Skip("ayudante: solo lo lanzan las pruebas del hook")
	}
	cmd := raiz()
	cmd.SetArgs([]string{"hook", "terminal"})
	if err := cmd.Execute(); err != nil {
		os.Exit(1)
	}
	os.Exit(0)
}

// lanzaHook ejecuta `amnesia hook terminal` en un proceso aparte con la PTY como terminal de
// control y devuelve lo que imprimió y lo que tardó. env se suma al entorno (sin heredar el
// AMNESIA_* del que corre las pruebas).
func lanzaHook(t *testing.T, esclavo *os.File, env ...string) (string, time.Duration) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestAyudanteHook$")
	cmd.Env = append([]string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir(), "AMNESIA_HELPER=hook"}, env...)
	cmd.Stdin = strings.NewReader(`{"cwd":"/work/app","source":"startup"}`)
	var salida bytes.Buffer
	cmd.Stdout = &salida
	cmd.ExtraFiles = []*os.File{esclavo} // fd 3: la terminal de control
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 3}
	t0 := time.Now()
	if err := cmd.Run(); err != nil {
		t.Fatalf("el hook falló: %v", err)
	}
	return strings.TrimSpace(salida.String()), time.Since(t0)
}

func nuevaPTY(t *testing.T) (maestro, esclavo *os.File) {
	t.Helper()
	m, s, err := cpty.Open()
	if err != nil {
		t.Skipf("no hay PTY: %v", err)
	}
	t.Cleanup(func() { m.Close(); s.Close() })
	return m, s
}

// Sin AMNESIA_URL el hook le pregunta a la terminal (OSC 7600 con DA1 detrás) y, con la
// respuesta, imprime el contexto como additionalContext de un SessionStart.
func TestHookTerminalSinUrlPreguntaALaTerminalYUsaLaRespuesta(t *testing.T) {
	maestro, esclavo := nuevaPTY(t)
	var visto atomic.Value
	go func() {
		buf := make([]byte, 256)
		var acum []byte
		for {
			n, err := maestro.Read(buf)
			acum = append(acum, buf[:n]...)
			if err != nil || strings.HasSuffix(string(acum), sensor.ConsultaDA1) {
				break
			}
		}
		visto.Store(string(acum))
		_, _ = maestro.Write(sensor.CodificarRespuesta7600(sensor.ContextoPregunta{
			Host: "h", Terminal: "t-1", Texto: "contexto de prueba", MCP: "http://127.0.0.1:9810/mcp-admin", Permiso: sensor.AlcanceCompleto,
		}))
		_, _ = maestro.WriteString("\x1b[?62;4c")
	}()
	salida, _ := lanzaHook(t, esclavo)
	var res struct {
		HookSpecificOutput struct {
			HookEventName     string `json:"hookEventName"`
			AdditionalContext string `json:"additionalContext"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal([]byte(salida), &res); err != nil {
		t.Fatalf("la salida no es JSON: %q", salida)
	}
	h := res.HookSpecificOutput
	if h.HookEventName != "SessionStart" || !strings.HasPrefix(h.AdditionalContext, "contexto de prueba") || !strings.Contains(h.AdditionalContext, "/mcp-admin") {
		t.Fatalf("salida: %q", salida)
	}
	if v, _ := visto.Load().(string); v != sensor.Pregunta7600+sensor.ConsultaDA1 {
		t.Fatalf("lo que el hook le escribió a la terminal: %q", v)
	}
}

// ponerCrudo deja la terminal f en modo crudo sin eco, como la tiene un agente (Claude
// Code) mientras corre, para ver con exactitud lo que le llega como teclado.
func ponerCrudo(t *testing.T, f *os.File) {
	t.Helper()
	rc, err := f.SyscallConn() // no f.Fd(): dejaría el descriptor en modo bloqueante y sin plazos
	if err != nil {
		t.Skipf("sin acceso al descriptor: %v", err)
	}
	var e syscall.Errno
	_ = rc.Control(func(fd uintptr) {
		var tm syscall.Termios
		if _, _, e = syscall.Syscall(syscall.SYS_IOCTL, fd, syscall.TCGETS, uintptr(unsafe.Pointer(&tm))); e != 0 {
			return
		}
		tm.Iflag &^= syscall.IGNBRK | syscall.BRKINT | syscall.PARMRK | syscall.ISTRIP | syscall.INLCR | syscall.IGNCR | syscall.ICRNL | syscall.IXON
		tm.Lflag &^= syscall.ECHO | syscall.ECHONL | syscall.ICANON | syscall.ISIG | syscall.IEXTEN
		tm.Cc[syscall.VMIN], tm.Cc[syscall.VTIME] = 1, 0
		_, _, e = syscall.Syscall(syscall.SYS_IOCTL, fd, syscall.TCSETS, uintptr(unsafe.Pointer(&tm)))
	})
	if e != 0 {
		t.Skipf("no se pudo poner la terminal en modo crudo: %v", e)
	}
}

// La terminal contesta la pregunta y, un instante después, DA1 (el daemon contesta dentro
// del mismo proceso; la terminal que dibuja, por el navegador). Con el agente en modo
// crudo en la misma terminal, el hook no puede irse antes de leer la respuesta a DA1: si
// no, al agente le llegaría ESC[?62;4c como si la persona lo hubiera tecleado.
func TestHookTerminalNoDejaLaRespuestaDA1ParaElAgente(t *testing.T) {
	maestro, esclavo := nuevaPTY(t)
	agente, err := os.OpenFile(esclavo.Name(), os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Skipf("no se pudo abrir la terminal como agente: %v", err)
	}
	defer agente.Close()
	ponerCrudo(t, agente)
	go func() {
		buf := make([]byte, 256)
		var acum []byte
		for !strings.HasSuffix(string(acum), sensor.ConsultaDA1) {
			n, err := maestro.Read(buf)
			acum = append(acum, buf[:n]...)
			if err != nil {
				return
			}
		}
		_, _ = maestro.Write(sensor.CodificarRespuesta7600(sensor.ContextoPregunta{Host: "h", Terminal: "t-1", Texto: "ctx", Permiso: sensor.AlcanceCompleto}))
		time.Sleep(10 * time.Millisecond)
		_, _ = maestro.WriteString("\x1b[?62;4c")
	}()
	salida, _ := lanzaHook(t, esclavo)
	if !strings.Contains(salida, "additionalContext") {
		t.Fatalf("el hook no usó la respuesta: %q", salida)
	}
	_ = agente.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
	buf := make([]byte, 64)
	if n, _ := agente.Read(buf); n > 0 {
		t.Fatalf("al agente le llegó como teclado %q", buf[:n])
	}
}

// Sin respuesta de la terminal el hook imprime {} y termina en menos de 400 ms, con el
// arranque del proceso incluido: un agente no debe notar que amnesia tarda.
func TestHookTerminalSinRespuestaTerminaEnMenosDe400ms(t *testing.T) {
	maestro, esclavo := nuevaPTY(t)
	go func() { _, _ = io.Copy(io.Discard, maestro) }() // la terminal lee y no contesta nada
	salida, d := lanzaHook(t, esclavo)
	if salida != "{}" {
		t.Fatalf("salida: %q", salida)
	}
	if d >= 400*time.Millisecond {
		t.Fatalf("tardó %v", d)
	}
}

// Una terminal que no conoce 7600 pero contesta DA1 corta la espera todavía antes.
func TestHookTerminalConDA1SinRespuestaTerminaPronto(t *testing.T) {
	maestro, esclavo := nuevaPTY(t)
	go func() {
		buf := make([]byte, 256)
		for {
			n, err := maestro.Read(buf)
			if err != nil {
				return
			}
			if strings.Contains(string(buf[:n]), sensor.ConsultaDA1) {
				_, _ = maestro.WriteString("\x1b[?62;4c")
			}
		}
	}()
	salida, d := lanzaHook(t, esclavo)
	if salida != "{}" || d >= 400*time.Millisecond {
		t.Fatalf("salida %q en %v", salida, d)
	}
}

// Con AMNESIA_URL el hook no le pregunta nada a la terminal (va al daemon por HTTP).
func TestHookTerminalConUrlNoPreguntaALaTerminal(t *testing.T) {
	maestro, esclavo := nuevaPTY(t)
	var escrito atomic.Int32
	go func() {
		buf := make([]byte, 256)
		for {
			n, err := maestro.Read(buf)
			escrito.Add(int32(n))
			if err != nil {
				return
			}
		}
	}()
	// Terminal de amnesia pero sin daemon alcanzable: imprime {} por el camino de HTTP.
	salida, _ := lanzaHook(t, esclavo, "AMNESIA_URL=http://127.0.0.1:1", "AMNESIA_TERMINAL=t-1")
	if salida != "{}" {
		t.Fatalf("salida: %q", salida)
	}
	time.Sleep(50 * time.Millisecond)
	if n := escrito.Load(); n != 0 {
		t.Fatalf("el hook escribió %d bytes a la terminal teniendo AMNESIA_URL", n)
	}
}

// Sin terminal de control (un proceso sin /dev/tty) el hook no falla.
func TestContextoPorPreguntaSinTerminalImprimeVacio(t *testing.T) {
	var out bytes.Buffer
	contextoPorPregunta(&out, func() (*os.File, error) { return nil, os.ErrNotExist }, 300*time.Millisecond)
	if strings.TrimSpace(out.String()) != "{}" {
		t.Fatalf("%q", out.String())
	}
}
