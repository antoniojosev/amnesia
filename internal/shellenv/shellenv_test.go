//go:build !windows

package shellenv

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestParsearIgnoraLoQueImprimeLaShellYDescartaLoDeLaSesion(t *testing.T) {
	var b bytes.Buffer
	b.WriteString("Bienvenido, banner del .zshrc\n")
	if err := Volcar(&b, []string{"PATH=/usr/bin:/opt/x", "GRAFANA_URL=https://g", "PWD=/tmp", "SHLVL=3", "AMNESIA_TERMINAL=t1", "VACIA="}); err != nil {
		t.Fatal(err)
	}
	b.WriteString("adiós\n")
	env, err := Parsear(b.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if env["PATH"] != "/usr/bin:/opt/x" || env["GRAFANA_URL"] != "https://g" {
		t.Errorf("faltan variables: %v", env)
	}
	for _, k := range []string{"PWD", "SHLVL", "AMNESIA_TERMINAL"} {
		if _, ok := env[k]; ok {
			t.Errorf("%s no debe heredarse", k)
		}
	}
	if _, ok := env["VACIA"]; !ok {
		t.Errorf("una variable vacía también se hereda")
	}
}

func TestParsearSinMarcasOSinPathEsError(t *testing.T) {
	if _, err := Parsear([]byte("nada útil")); err == nil {
		t.Error("sin marcas debe fallar")
	}
	var b bytes.Buffer
	_ = Volcar(&b, []string{"FOO=1"})
	if _, err := Parsear(b.Bytes()); err == nil {
		t.Error("sin PATH debe fallar")
	}
}

// entornoFalso arma un HOME temporal con un .bashrc, un «amnesia» falso que
// vuelca el entorno que recibe y cuenta cuántas veces se le llamó.
func entornoFalso(t *testing.T, script string) (home, binario, contador string) {
	t.Helper()
	bash := "/bin/bash"
	if _, err := os.Stat(bash); err != nil {
		t.Skip("sin bash")
	}
	home = t.TempDir()
	contador = filepath.Join(home, "llamadas")
	binario = filepath.Join(home, "amnesia falso")
	if err := os.WriteFile(binario, []byte("#!/bin/sh\necho x >> '"+contador+"'\n"+script), 0o755); err != nil {
		t.Fatal(err)
	}
	return home, binario, contador
}

func llamadas(t *testing.T, contador string) int {
	b, _ := os.ReadFile(contador)
	return strings.Count(string(b), "x")
}

func TestResolutorLeeLaShellDeLoginYGuarda(t *testing.T) {
	home, bin, cont := entornoFalso(t, `printf '\n`+Marca+`{"PATH":"%s","MI_VAR":"%s","RESOLVIENDO":"%s"}`+Marca+`\n' "$PATH" "$MI_VAR" "$`+EnvResolviendo+`"`+"\n")
	rc := filepath.Join(home, ".bashrc")
	if err := os.WriteFile(rc, []byte("export MI_VAR=desde-bashrc\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// .bash_profile carga .bashrc, como en casi todas las distros.
	_ = os.WriteFile(filepath.Join(home, ".bash_profile"), []byte(". ~/.bashrc\n"), 0o644)
	r := Nuevo(Opciones{Shell: "/bin/bash", Binario: bin, Home: home, Base: []string{"HOME=" + home, "PATH=/usr/bin:/bin"}})
	env, err := r.Entorno()
	if err != nil {
		t.Fatal(err)
	}
	if env["MI_VAR"] != "desde-bashrc" {
		t.Errorf("MI_VAR = %q, quería lo del .bashrc", env["MI_VAR"])
	}
	if env["RESOLVIENDO"] != "1" {
		t.Errorf("la shell debe saber que se está leyendo su entorno")
	}
	if _, err := r.Entorno(); err != nil || llamadas(t, cont) != 1 {
		t.Errorf("la segunda vez debe salir de lo guardado (llamadas=%d)", llamadas(t, cont))
	}
	// Cambiar un archivo de inicio obliga a leer de nuevo.
	time.Sleep(10 * time.Millisecond)
	if err := os.WriteFile(rc, []byte("export MI_VAR=otra\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	env, _ = r.Entorno()
	if env["MI_VAR"] != "otra" || llamadas(t, cont) != 2 {
		t.Errorf("tras cambiar el .bashrc: MI_VAR=%q llamadas=%d", env["MI_VAR"], llamadas(t, cont))
	}
	if !r.Estado().OK || r.Problema() != "" {
		t.Errorf("estado: %+v", r.Estado())
	}
}

func TestResolutorRecuerdaElFalloYNoReintentaEnSeguida(t *testing.T) {
	home, bin, cont := entornoFalso(t, "echo 'sin entorno'\n")
	r := Nuevo(Opciones{Shell: "/bin/bash", Binario: bin, Home: home, Base: []string{"HOME=" + home, "PATH=/usr/bin:/bin"}})
	if _, err := r.Entorno(); err == nil {
		t.Fatal("debía fallar")
	}
	if _, err := r.Entorno(); err == nil || llamadas(t, cont) != 1 {
		t.Errorf("el fallo debe recordarse sin volver a correr la shell (llamadas=%d)", llamadas(t, cont))
	}
	if r.Problema() == "" {
		t.Error("el problema debe quedar a la vista")
	}
	// Pasado el tiempo de reintento, se vuelve a intentar.
	r.ahora = func() time.Time { return time.Now().Add(ReintentoPorDefecto + time.Second) }
	_, _ = r.Entorno()
	if llamadas(t, cont) != 2 {
		t.Errorf("tras el reintento debió correr otra vez (llamadas=%d)", llamadas(t, cont))
	}
}

func TestResolutorCortaUnaShellColgada(t *testing.T) {
	home, bin, _ := entornoFalso(t, "sleep 30\n")
	r := Nuevo(Opciones{Shell: "/bin/bash", Binario: bin, Home: home, Plazo: 300 * time.Millisecond, Base: []string{"HOME=" + home, "PATH=/usr/bin:/bin"}})
	inicio := time.Now()
	_, err := r.Entorno()
	if err == nil || !strings.Contains(err.Error(), "tardó") {
		t.Errorf("err = %v", err)
	}
	if d := time.Since(inicio); d > 5*time.Second {
		t.Errorf("tardó %s: el plazo no cortó la shell", d)
	}
}

func TestNuevoSinShellUtilizable(t *testing.T) {
	if Nuevo(Opciones{Shell: "/no/existe", Binario: "/x"}) != nil {
		t.Error("una shell inexistente no da resolutor")
	}
	if Nuevo(Opciones{Shell: "bash", Binario: "/x"}) != nil {
		t.Error("una shell sin ruta absoluta no da resolutor")
	}
	var r *Resolutor
	if _, err := r.Entorno(); err == nil || r.Problema() != "" {
		t.Error("un resolutor nil no lee nada ni reporta problema")
	}
}

func TestCitar(t *testing.T) {
	if got := citar("/home/a b/amnesia"); got != "'/home/a b/amnesia'" {
		t.Errorf("got %s", got)
	}
	if got := citar("/x/it's"); got != `'/x/it'\''s'` {
		t.Errorf("got %s", got)
	}
}
