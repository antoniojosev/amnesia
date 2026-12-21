package app

import (
	"encoding/json"
	"errors"
	"github.com/antoniojosev/amnesia/internal/acceso"
	"os"
	"path/filepath"
	"strings"

	"github.com/antoniojosev/amnesia/internal/agente"
	"github.com/antoniojosev/amnesia/internal/pty"
	"github.com/antoniojosev/amnesia/internal/workspace"
)

// ErrSinAsistente: este daemon no es el orquestador y no sirve el MCP del asistente.
var ErrSinAsistente = errors.New("el asistente solo está disponible en el host orquestador")

// PromptAsistente orienta al Claude de la Terminal general.
const PromptAsistente = `Eres el asistente de amnesia, el tablero de tarjetas con el que el usuario lanza sesiones de Claude por workspace y distro WSL. Te habla desde la Terminal general de la interfaz.
- Antes de responder sobre «esto», «aquí», «esta tarjeta», «este tablero» o cualquier cosa de la pantalla, llama a ui_focus para saber qué está viendo.
- Usa las herramientas de amnesia-admin para consultar y cambiar tableros, tarjetas y workspaces: los cambios aparecen al instante en la interfaz. Para «por qué falta…» o «por qué no puedo…» sobre una tarjeta, empieza por card_diagnose.
- Explica las causas con datos concretos (campos, rutas, nombres de repo) y propone el arreglo. Antes de cambiar algo, di qué vas a cambiar.
- Si quieres enseñarle algo, usa ui_open. Llevar una tarjeta a hecho lo hace una persona.
- Responde en español, breve.`

// AbrirAsistente abre en la Terminal general un Claude con el MCP del asistente
// (amnesia-admin) y el foco de la interfaz a mano. dir vacío = $HOME.
func (t *Trabajo) AbrirAsistente(dir string) (pty.Info, error) {
	if t.ConfigMCPAdmin == nil {
		return pty.Info{}, ErrSinAsistente
	}
	if dir == "" {
		h, err := os.UserHomeDir()
		if err != nil {
			return pty.Info{}, err
		}
		dir = h
	}
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		return pty.Info{}, ErrDirInvalido
	}
	sesionID := agente.NuevoID()
	carpeta := filepath.Join(t.DirRun, "sesiones")
	if err := os.MkdirAll(carpeta, 0o700); err != nil {
		return pty.Info{}, err
	}
	b, err := json.MarshalIndent(t.ConfigMCPAdmin(t.URLDaemon, sesionID), "", "  ")
	if err != nil {
		return pty.Info{}, err
	}
	config := filepath.Join(carpeta, sesionID+".admin.mcp.json")
	if err := os.WriteFile(config, b, 0o600); err != nil {
		return pty.Info{}, err
	}

	t.muShell.Lock()
	defer t.muShell.Unlock()
	id := t.idLibre("as-")
	cmd := []string{"claude", "--mcp-config", config, "--session-id", sesionID, "--append-system-prompt", PromptAsistente}
	if len(t.PermitidasAsistente) > 0 {
		cmd = append(cmd, "--allowedTools", strings.Join(t.PermitidasAsistente, ","))
	}
	term, err := t.Terminales.Crear(pty.Opciones{
		ID: id, Dir: dir,
		Cmd: cmd,
		Env: workspace.EntornoMinimo(map[string]string{"AMNESIA_TERMINAL": id, "AMNESIA_URL": t.URLDaemon, acceso.EnvToken: t.TokenDaemon}),
	})
	if err != nil {
		return pty.Info{}, err
	}
	return term.Info(), nil
}
