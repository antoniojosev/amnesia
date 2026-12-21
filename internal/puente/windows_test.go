package puente

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/antoniojosev/amnesia/internal/shellq"
)

func conWindows(t *testing.T, v bool) {
	t.Helper()
	antes := shellq.Windows
	shellq.Windows = v
	t.Cleanup(func() { shellq.Windows = antes })
}

func comandosDeHooks(t *testing.T, p Puente) map[string]string {
	t.Helper()
	if err := p.Instalar(); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(p.DirClaude(), "hooks", "hooks.json"))
	if err != nil {
		t.Fatal(err)
	}
	var h struct {
		Hooks map[string][]struct {
			Hooks []struct {
				Command string `json:"command"`
			} `json:"hooks"`
		} `json:"hooks"`
	}
	if err := json.Unmarshal(b, &h); err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for ev, l := range h.Hooks {
		out[ev] = l[0].Hooks[0].Command
	}
	return out
}

// En Windows los hooks llevan la ruta del binario entre comillas dobles: valen
// para cmd /C y para Git Bash, y no hay comillas simples que cmd no entienda.
func TestHooksDeWindowsUsanComillasDobles(t *testing.T) {
	conWindows(t, true)
	bin := `C:\Users\ana\AppData\Local\amnesia\amnesia.exe`
	c := comandosDeHooks(t, Puente{Dir: t.TempDir(), Binario: bin})
	for ev, quiero := range map[string]string{
		"SessionStart":      `"` + bin + `" hook terminal`,
		"UserPromptSubmit":  `"` + bin + `" hook notices`,
		"PermissionRequest": `"` + bin + `" hook permission`,
	} {
		if c[ev] != quiero {
			t.Errorf("%s: %q, quiero %q", ev, c[ev], quiero)
		}
		if strings.Contains(c[ev], "'") {
			t.Errorf("%s lleva comillas simples: %q", ev, c[ev])
		}
	}
}

func TestHooksEnLinuxSiguenConComillasSimples(t *testing.T) {
	conWindows(t, false)
	c := comandosDeHooks(t, Puente{Dir: t.TempDir(), Binario: "/usr/bin/amnesia"})
	if c["SessionStart"] != "'/usr/bin/amnesia' hook terminal" {
		t.Fatalf("%q", c["SessionStart"])
	}
}

func TestURLArchivo(t *testing.T) {
	conWindows(t, false)
	if got := urlArchivo("/home/ana/.amnesia/agentes/opencode/amnesia.js"); got != "file:///home/ana/.amnesia/agentes/opencode/amnesia.js" {
		t.Errorf("linux: %q", got)
	}
	conWindows(t, true)
	if got := urlArchivo(`C:\Users\ana\AppData\Local\amnesia\agentes\opencode\amnesia.js`); got != "file:///C:/Users/ana/AppData/Local/amnesia/agentes/opencode/amnesia.js" {
		t.Errorf("windows: %q", got)
	}
}

func TestEntornoOpenCodeUsaLaURLDelPlugin(t *testing.T) {
	conWindows(t, true)
	p := Puente{Dir: `C:\a\agentes`, Binario: `C:\a\amnesia.exe`}
	var cfg struct {
		Plugin []string `json:"plugin"`
	}
	if err := json.Unmarshal([]byte(p.Entorno("http://127.0.0.1:9810")[EnvOpenCode]), &cfg); err != nil {
		t.Fatal(err)
	}
	if len(cfg.Plugin) != 1 || !strings.HasPrefix(cfg.Plugin[0], "file:///") {
		t.Fatalf("%v", cfg.Plugin)
	}
}
