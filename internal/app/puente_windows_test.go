//go:build windows

package app

import (
	"os/exec"
	"strings"
	"testing"
)

// El puente en PowerShell y en cmd REALES de Windows (sin ConPTY): con el entorno que
// la Terminal general da a una shell, las dos ven las mismas variables del puente, con
// el JSON de OpenCode intacto. El separador es «;» porque en cmd un «|» sería una tubería. Lo corre una máquina Windows.
func TestElPuenteLlegaATodasLasShellsDeWindows(t *testing.T) {
	json := `{"plugin":["file:///C:/Users/ana/amnesia.js"],"mcp":{"amnesia":{"url":"http://127.0.0.1:9810/mcp-admin"}}}`
	tr := &Trabajo{URLDaemon: "http://127.0.0.1:9810", EnvAgentes: func() map[string]string {
		return map[string]string{"CLAUDE_CODE_PLUGIN_DIRS": `C:\Users\ana\agentes\claude`, "OPENCODE_CONFIG_CONTENT": json}
	}}
	env := tr.entornoShellAislado("sh-1")

	casos := []struct {
		nombre string
		args   []string
	}{
		{"cmd.exe", []string{"/D", "/C", "echo %AMNESIA_TERMINAL%;%AMNESIA_URL%;%CLAUDE_CODE_PLUGIN_DIRS%;%OPENCODE_CONFIG_CONTENT%"}},
		{"powershell.exe", []string{"-NoLogo", "-NoProfile", "-NonInteractive", "-Command",
			`Write-Output ($env:AMNESIA_TERMINAL + ';' + $env:AMNESIA_URL + ';' + $env:CLAUDE_CODE_PLUGIN_DIRS + ';' + $env:OPENCODE_CONFIG_CONTENT)`}},
		{"pwsh.exe", []string{"-NoLogo", "-NoProfile", "-NonInteractive", "-Command",
			`Write-Output ($env:AMNESIA_TERMINAL + ';' + $env:AMNESIA_URL + ';' + $env:CLAUDE_CODE_PLUGIN_DIRS + ';' + $env:OPENCODE_CONFIG_CONTENT)`}},
	}
	quiero := `sh-1;http://127.0.0.1:9810;C:\Users\ana\agentes\claude;` + json
	for _, c := range casos {
		bin, err := exec.LookPath(c.nombre)
		if err != nil {
			if c.nombre == "pwsh.exe" {
				continue // PowerShell 7 es opcional
			}
			t.Fatalf("%s no está en el PATH: %v", c.nombre, err)
		}
		cmd := exec.Command(bin, c.args...)
		cmd.Env = env
		salida, err := cmd.Output()
		if err != nil {
			t.Fatalf("%s: %v", c.nombre, err)
		}
		if got := strings.TrimSpace(string(salida)); got != quiero {
			t.Errorf("%s ve %q, quiero %q", c.nombre, got, quiero)
		}
	}
}
