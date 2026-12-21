//go:build windows

package app

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

// TestMain convierte el binario de pruebas en el programa auxiliar de
// TestEnvoltorioCmdEnUnCmdReal: con AMNESIA_HELPER_LOG apunta en ese archivo los
// argumentos que recibió (y si AMNESIA_MANAGED estaba puesta) y sale con el código
// que pidió un argumento `--sale=N`; sin ella, corre las pruebas de siempre.
func TestMain(m *testing.M) {
	if log := os.Getenv("AMNESIA_HELPER_LOG"); log != "" {
		codigo := 0
		for _, a := range os.Args[1:] {
			if n, ok := strings.CutPrefix(a, "--sale="); ok {
				codigo, _ = strconv.Atoi(n)
			}
		}
		f, err := os.OpenFile(log, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if err == nil {
			_, _ = f.WriteString("G=" + os.Getenv("AMNESIA_MANAGED") + "|" + strings.Join(os.Args[1:], "|") + "\n")
			_ = f.Close()
		}
		os.Exit(codigo)
	}
	os.Exit(m.Run())
}

// El envoltorio completo en un cmd.exe real (sin ConPTY): el agente, el binario del aviso
// de salida y la shell final en directorios con espacios (`Program Files`, el perfil de
// «Ana María»), con ^ y con ! llegan a ejecutarse, con sus argumentos intactos, el código
// de salida del agente llega al aviso y la marca AMNESIA_MANAGED solo está en el
// agente. Con ^" en vez de comillas dobles reales cmd cortaba el nombre en el espacio y
// la terminal de la tarjeta se cerraba sin abrir la shell.
func TestEnvoltorioCmdEnUnCmdReal(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	datos, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	// el binario de pruebas pesa: una copia por directorio (pwsh.exe, que se abre con -NoLogo)
	base := t.TempDir()
	copias := map[string]string{}
	copiar := func(dir string) string {
		if p, ok := copias[dir]; ok {
			return p
		}
		d := filepath.Join(base, dir)
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Skipf("este sistema de archivos no admite %q en un nombre: %v", dir, err)
		}
		p := filepath.Join(d, "pwsh.exe")
		if err := os.WriteFile(p, datos, 0o755); err != nil {
			t.Fatal(err)
		}
		copias[dir] = p
		return p
	}
	casos := []struct{ agente, aviso, shell string }{
		{"Program Files", `Ana María`, "Program Files"},
		{"a b^c", "a b^c", "a b!c"},
		{"a b%c!d", "Program Files", "a b^c"},
	}
	for _, c := range casos {
		log := filepath.Join(t.TempDir(), "log.txt")
		agente, aviso, shell := copiar(c.agente), copiar(c.aviso), copiar(c.shell)
		linea := `cmd.exe /S /V:ON /C "` + envoltorioCmd([]string{agente, "--sale=3", `C:\a^b`, "dice!"}, aviso, "http://127.0.0.1:9810", "s-1", true, shell) + `"`
		cmd := exec.Command("cmd.exe")
		cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: linea}
		cmd.Env = append(os.Environ(), "AMNESIA_HELPER_LOG="+log)
		salida, err := cmd.CombinedOutput()
		if err != nil {
			t.Errorf("%+v: %v\nlínea: %s\nsalida: %s", c, err, linea, salida)
			continue
		}
		datosLog, _ := os.ReadFile(log)
		quiero := "G=1|--sale=3|C:\\a^b|dice!\n" +
			"G=|hook|output|--url|http://127.0.0.1:9810|--session|s-1|--code|3\n" +
			"G=|-NoLogo\n"
		if string(datosLog) != quiero {
			t.Errorf("%+v:\nlínea: %s\nsalida: %s\nlog:\n%s\nquiero:\n%s", c, linea, salida, datosLog, quiero)
		}
	}
}
