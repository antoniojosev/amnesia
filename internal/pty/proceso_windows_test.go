//go:build windows

package pty

import (
	"bytes"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/shellq"
)

// Pruebas de internal/pty en Windows, en dos grupos:
//
//   - Las que no necesitan ConPTY (primer grupo) corren con `go test` normal.
//   - Las que sí lo necesitan (segundo grupo, TestConPTY…) exigen una consola de
//     Windows real y quedan saltadas salvo con AMNESIA_TEST_CONPTY=1. Son la
//     verificación manual en Windows.

func TestEcoNoSeSabeEnWindows(t *testing.T) {
	if _, ok := ecoActivo(nil); ok {
		t.Fatal("en un ConPTY no se sabe el eco: el daemon no contesta la consulta 7501")
	}
}

func TestPrimerPlanoEnWindowsSinHijosEsLaShell(t *testing.T) {
	pid, nombre, ok := primerPlano(nil, os.Getpid())
	if !ok || pid != os.Getpid() || nombre == "" {
		t.Fatalf("pid %d nombre %q ok %v", pid, nombre, ok)
	}
}

func TestLanzarProgramaInexistenteFallaSinConPTY(t *testing.T) {
	g := NuevoGestor(nil)
	if _, err := g.Crear(Opciones{ID: "x", Cmd: []string{"programa-que-no-existe-amnesia.exe"}, Env: entornoWindows()}); err == nil {
		t.Fatal("un programa que no existe debe fallar al crear la terminal")
	}
}

// TestAyudanteArgs no es una prueba: es el programa que lanza la siguiente (el
// binario de pruebas copiado a una ruta con ^) y que dice qué argumentos le llegaron.
func TestAyudanteArgs(t *testing.T) {
	if os.Getenv("AMNESIA_HELPER_ARGS") == "" {
		t.Skip("solo como proceso auxiliar")
	}
	fmt.Println("ARGS:" + strings.Join(flag.Args(), "|"))
}

// Los argumentos y el programa llegan intactos a un cmd.exe real (sin ConPTY: basta
// CreateProcess con la línea tal cual) en las líneas que arma el envoltorio del
// agente: el programa en un directorio con espacios (el perfil «Ana María», `Program
// Files`) o con ^, !, %, & y paréntesis, con y sin un !v! de expansión retardada en la
// línea (el !c! del aviso de salida). Es la regla de shellq.CmdComando: el programa
// con espacios va entre comillas dobles reales, sin ^ (con ^" cmd corta el nombre en
// el espacio y «'"C:\…\a' no se reconoce como un comando»).
func TestCmdComandoEnUnCmdReal(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	datos, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	flagAyudante := "-test.run=TestAyudanteArgs"
	base := t.TempDir()
	// copia el ayudante a un directorio con ese nombre y devuelve la ruta del programa
	programa := func(dir string) string {
		d := filepath.Join(base, dir)
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Skipf("este sistema de archivos no admite %q en un nombre: %v", dir, err)
		}
		p := filepath.Join(d, "ayudante.exe")
		if err := os.WriteFile(p, datos, 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}
	ejecutar := func(nombre, linea, esperado string) {
		t.Helper()
		cmd := exec.Command("cmd.exe")
		cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: linea}
		cmd.Env = append(os.Environ(), "AMNESIA_HELPER_ARGS=1")
		salida, err := cmd.CombinedOutput()
		if err != nil || !strings.Contains(string(salida), esperado) {
			t.Errorf("%s: %q: %v\nsalida: %s", nombre, linea, err, salida)
		}
	}
	// Directorios del programa: sin espacios, con espacios y con lo que cmd interpreta.
	dirs := []string{"amn^rev", "a b", "a b^c", "a b!v!", "a b!c", "a b&(c)", "a b%PATH%", "a b%c!d^e"}
	for _, d := range dirs {
		prog := programa(d)
		casos := []struct {
			nombre   string
			cita     []string // el comando citado por shellq
			despues  string   // texto que añade quien arma la línea, sin citar
			esperado string
		}{
			{"sin !", shellq.CmdComando(false, prog, flagAyudante, `C:\a^b`), "", `ARGS:C:\a^b`},
			// El !v! lo añade quien arma la línea (como el !c! del aviso): retardada=true.
			{"!v! del llamador", shellq.CmdComando(true, prog, flagAyudante, `C:\a^b`), " !v!", `ARGS:C:\a^b|ok`},
			{"! en un argumento", shellq.CmdComando(false, prog, flagAyudante, `C:\a^b`, "y!"), "", `ARGS:C:\a^b|y!`},
			{"% y comillas", shellq.CmdComando(false, prog, flagAyudante, `100%`, `di "hola" & adiós`), "", `ARGS:100%|di "hola" & adiós`},
		}
		for _, c := range casos {
			linea := `cmd.exe /S /V:ON /C "set "v=ok" & ` + strings.Join(c.cita, " ") + c.despues + `"`
			ejecutar(d+" / "+c.nombre, linea, c.esperado)
		}
		// Como en el envoltorio real: el programa de la shell final tras otros comandos
		// (el de la shell sin ^, sin !) y el del aviso de salida (con un !c! al final).
		linea := `cmd.exe /S /V:ON /C "set "c=7" & ` + strings.Join(shellq.CmdComando(false, prog, flagAyudante, "NoLogo"), " ") + `"`
		ejecutar(d+" / shell final", linea, `ARGS:NoLogo`)
		aviso := shellq.CmdComando(true, prog, flagAyudante, "hook output", "s^1")
		linea = `cmd.exe /S /V:ON /C "set "c=7" & ` + strings.Join(aviso, " ") + ` !c!"`
		ejecutar(d+" / aviso de salida", linea, `ARGS:hook output|s^1|7`)
	}
}

func entornoWindows() []string {
	var env []string
	for _, k := range []string{"SystemRoot", "PATH", "PATHEXT", "COMSPEC", "USERPROFILE", "TEMP", "TMP"} {
		if v, ok := os.LookupEnv(k); ok {
			env = append(env, k+"="+v)
		}
	}
	return env
}

// ---- Necesitan ConPTY (verificación manual) ----

func requiereConPTY(t *testing.T) {
	t.Helper()
	if os.Getenv("AMNESIA_TEST_CONPTY") != "1" {
		t.Skip("necesita una consola de Windows con ConPTY: verificación manual (AMNESIA_TEST_CONPTY=1)")
	}
}

// leerHasta lee la salida de un cliente hasta que aparece texto o vence el plazo.
func leerHasta(t *testing.T, c *Cliente, texto string, plazo time.Duration) string {
	t.Helper()
	var acum bytes.Buffer
	fin := time.After(plazo)
	for {
		select {
		case b, ok := <-c.Salida:
			if !ok {
				return acum.String()
			}
			acum.Write(b)
			if strings.Contains(acum.String(), texto) {
				return acum.String()
			}
		case <-fin:
			t.Fatalf("no apareció %q en %v; salida: %q", texto, plazo, acum.String())
		}
	}
}

func TestConPTYSalidaYCodigo(t *testing.T) {
	requiereConPTY(t)
	g := NuevoGestor(nil)
	term, err := g.Crear(Opciones{ID: "c", Cmd: []string{"cmd.exe", "/C", "echo hola-conpty& exit 3"}, Env: entornoWindows()})
	if err != nil {
		t.Fatal(err)
	}
	cl := term.Enganchar()
	leerHasta(t, cl, "hola-conpty", 10*time.Second)
	select {
	case <-term.Hecho():
	case <-time.After(10 * time.Second):
		t.Fatal("la terminal no terminó")
	}
	if i := term.Info(); i.Viva || i.Codigo != 3 {
		t.Fatalf("código de salida: %+v", i)
	}
}

func TestConPTYEscribirYRedimensionar(t *testing.T) {
	requiereConPTY(t)
	g := NuevoGestor(nil)
	term, err := g.Crear(Opciones{ID: "i", Cmd: []string{"cmd.exe"}, Env: entornoWindows(), Cols: 100, Rows: 30})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Terminar(3 * time.Second)
	cl := term.Enganchar()
	if err := term.Escribir([]byte("echo escrito-por-amnesia\r\n")); err != nil {
		t.Fatal(err)
	}
	leerHasta(t, cl, "escrito-por-amnesia", 10*time.Second)
	if err := term.Redimensionar(80, 24); err != nil {
		t.Fatal(err)
	}
	if i := term.Info(); i.Cols != 80 || i.Rows != 24 {
		t.Fatalf("tamaño: %dx%d", i.Cols, i.Rows)
	}
}

func TestConPTYLineaDeComandoCompleta(t *testing.T) {
	requiereConPTY(t)
	g := NuevoGestor(nil)
	term, err := g.Crear(Opciones{ID: "l", Cmd: []string{"cmd.exe"}, LineaCmd: `cmd.exe /S /V:ON /C "set "a=uno" & echo [!a!] con "comillas""`, Env: entornoWindows()})
	if err != nil {
		t.Fatal(err)
	}
	leerHasta(t, term.Enganchar(), `[uno] con "comillas"`, 10*time.Second)
}

func TestConPTYTerminarCierraLaTerminal(t *testing.T) {
	requiereConPTY(t)
	g := NuevoGestor(nil)
	term, err := g.Crear(Opciones{ID: "t", Cmd: []string{"cmd.exe", "/K"}, Env: entornoWindows()})
	if err != nil {
		t.Fatal(err)
	}
	inicio := time.Now()
	term.Terminar(3 * time.Second)
	if term.Info().Viva || time.Since(inicio) > 8*time.Second {
		t.Fatalf("Terminar no cerró a tiempo: %+v", term.Info())
	}
}

func TestConPTYTerminarMataLosHijos(t *testing.T) {
	requiereConPTY(t)
	g := NuevoGestor(nil)
	term, err := g.Crear(Opciones{ID: "h", Cmd: []string{"cmd.exe", "/C", "ping -n 60 127.0.0.1 >NUL"}, Env: entornoWindows()})
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Second)
	term.Terminar(time.Second)
	time.Sleep(time.Second)
	out, _ := exec.Command("tasklist", "/FI", "IMAGENAME eq PING.EXE", "/NH").Output()
	if strings.Contains(strings.ToUpper(string(out)), "PING.EXE") {
		t.Fatalf("el ping hijo sobrevivió a Terminar:\n%s", out)
	}
}

func TestConPTYComandoEnPrimerPlano(t *testing.T) {
	requiereConPTY(t)
	g := NuevoGestor(nil)
	term, err := g.Crear(Opciones{ID: "p", Cmd: []string{"cmd.exe", "/K"}, Env: entornoWindows()})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Terminar(3 * time.Second)
	_ = term.Escribir([]byte("ping -n 20 127.0.0.1 >NUL\r\n"))
	fin := time.Now().Add(10 * time.Second)
	for {
		if e := term.Estado(); strings.Contains(strings.ToLower(e.Comando), "ping") {
			return
		}
		if time.Now().After(fin) {
			t.Fatalf("el sensor no vio el ping en primer plano: %+v", term.Estado())
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// Un ^ de un argumento llega intacto al programa tanto en un comando sin ! (cmd lee
// los ^ una vez) como en uno con !…! (los lee dos veces): shellq.CmdComando elige el
// escape según el caso. Es la comprobación real de la regla de internal/shellq.
func TestConPTYCaretEnArgumentos(t *testing.T) {
	requiereConPTY(t)
	ruta := `C:\a^b`
	sin := shellq.CmdComando(false, ruta)[0]
	con := shellq.CmdComando(true, ruta)[0]
	linea := `cmd.exe /S /V:ON /C "set "v=ok" & echo [` + sin + `] & echo {` + con + ` !v!}"`
	g := NuevoGestor(nil)
	term, err := g.Crear(Opciones{ID: "k", Cmd: []string{"cmd.exe"}, LineaCmd: linea, Env: entornoWindows()})
	if err != nil {
		t.Fatal(err)
	}
	cl := term.Enganchar()
	salida := leerHasta(t, cl, `{C:\a^b ok}`, 10*time.Second)
	if !strings.Contains(salida, `[C:\a^b]`) {
		t.Fatalf("sin !: el ^ no llegó intacto; salida: %q", salida)
	}
}
