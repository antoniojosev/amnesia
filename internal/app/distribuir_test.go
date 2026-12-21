package app

import (
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/antoniojosev/amnesia/internal/distribucion"
	"github.com/antoniojosev/amnesia/internal/workspace"
)

// Antes de lanzar una sesión, el workspace recibe sus servidores MCP y sus
// agentes en su claude_config_dir (y nada en el repo).
func TestNuevaSesionDistribuyeAlWorkspaceAntesDeLanzar(t *testing.T) {
	e := nuevoEntornoSesiones(t)
	var llamadas atomic.Int32
	e.tr.Distribuir = func(ws workspace.Workspace) {
		llamadas.Add(1)
		if _, err := distribucion.Asegurar(ws.Identidad.ClaudeConfigDir, e.tr.URLDaemon); err != nil {
			t.Errorf("distribuir: %v", err)
		}
	}
	if _, err := e.tr.NuevaSesion(e.ctx, PeticionSesion{Workspace: "personal", Repo: "catalogo", Autor: olga}); err != nil {
		t.Fatal(err)
	}
	if llamadas.Load() != 1 {
		t.Fatalf("Distribuir se llama una vez por lanzamiento: %d", llamadas.Load())
	}
	dir := e.ws.Identidad.ClaudeConfigDir
	for _, f := range []string{"agents/probador.md", "agents/mecanico.md", ".claude.json"} {
		if _, err := os.Stat(filepath.Join(dir, f)); err != nil {
			t.Errorf("falta %s en el directorio de configuración: %v", f, err)
		}
	}
	b, _ := os.ReadFile(filepath.Join(dir, ".claude.json"))
	if !strings.Contains(string(b), "http://127.0.0.1:1/mcp-env") {
		t.Errorf("amnesia-env no quedó distribuido: %s", b)
	}
	// El repo de trabajo no ve nada.
	for _, f := range []string{".claude", ".mcp.json", "agents"} {
		if _, err := os.Stat(filepath.Join(e.repo, f)); err == nil {
			t.Errorf("no se debe escribir %s en el repo", f)
		}
	}
	leerLanzamiento(t, e.repo) // el claude falso arrancó igual
}
