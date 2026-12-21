package agente

import (
	"strings"
	"testing"

	"github.com/antoniojosev/amnesia/internal/shellq"
)

// Los hooks de comando de una sesión de «Trabajar» llevan el binario y la URL entre
// comillas dobles en Windows (cmd /C y Git Bash) y entre simples en el resto.
func TestSettingsSesionCitaElBinarioSegunElSistema(t *testing.T) {
	antes := shellq.Windows
	defer func() { shellq.Windows = antes }()

	shellq.Windows = true
	b, err := SettingsSesion("http://127.0.0.1:9810", "s1", `C:\amnesia\amnesia.exe`, "")
	if err != nil {
		t.Fatal(err)
	}
	// El JSON escapa las comillas dobles y las barras.
	for _, quiero := range []string{
		`\"C:\\amnesia\\amnesia.exe\" hook session-start --url \"http://127.0.0.1:9810\" --session s1`,
		`\"C:\\amnesia\\amnesia.exe\" hook permission --url \"http://127.0.0.1:9810\" --session s1`,
	} {
		if !strings.Contains(string(b), quiero) {
			t.Errorf("windows: falta %s en:\n%s", quiero, b)
		}
	}

	shellq.Windows = false
	b, err = SettingsSesion("http://127.0.0.1:9810", "s1", "/usr/bin/amnesia", "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `'/usr/bin/amnesia' hook session-start --url 'http://127.0.0.1:9810' --session s1`) {
		t.Errorf("linux:\n%s", b)
	}
}
