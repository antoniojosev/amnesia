package cierre

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/antoniojosev/amnesia/internal/binario"

	"github.com/antoniojosev/amnesia/internal/app"
)

// Transcripcion pasa a texto una imagen adjunta con `claude -p`: corre dentro de
// la carpeta de adjuntos del workspace con solo la herramienta Read, así que
// solo puede leer esa carpeta. Sin guardar sesión ni settings del usuario.
type Transcripcion struct {
	Binario string // "claude" por defecto
	Modelo  string // "sonnet" por defecto
	Timeout time.Duration
	// ConContextoDeUsuario carga settings y MCP del usuario (ver Claude).
	ConContextoDeUsuario bool
}

var _ app.Transcriptor = Transcripcion{}

const promptTranscripcion = `Lee la imagen ./%s y transcríbela a texto para el spec de una tarea de programación, en español y en Markdown.
- Si es una captura de pantalla: el texto visible tal cual (errores, mensajes, valores y nombres, literales) y, en una línea, qué pantalla o componente es.
- Si es un diseño, boceto o diagrama: describe sus partes y su disposición con lo necesario para implementarlo.
- Si es una foto de un documento: su texto.
Sin preámbulo ni comentarios tuyos: solo la transcripción, como mucho 40 líneas. No copies secretos (tokens, contraseñas, claves): sustitúyelos por [oculto].`

func (c Transcripcion) Transcribir(ctx context.Context, dir, nombre string, env []string) (string, error) {
	bin := c.Binario
	if bin == "" {
		bin = "claude"
	}
	modelo := c.Modelo
	if modelo == "" {
		modelo = "sonnet"
	}
	if c.Timeout == 0 {
		c.Timeout = 3 * time.Minute
	}
	ctx, cancel := context.WithTimeout(ctx, c.Timeout)
	defer cancel()
	args := []string{"-p", "--tools", "Read", "--allowedTools", "Read", "--no-session-persistence", "--output-format", "json", "--model", modelo}
	if !c.ConContextoDeUsuario {
		args = append(args, "--setting-sources", "", "--strict-mcp-config")
	}
	cmd := exec.CommandContext(ctx, binario.Buscar(bin, env), args...)
	cmd.Dir = dir // solo la carpeta de adjuntos del workspace
	cmd.Env = env
	cmd.Stdin = strings.NewReader(fmt.Sprintf(promptTranscripcion, nombre))
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("claude -p: %w: %s", err, recortar(errOut.String()+out.String(), 400))
	}
	var r struct {
		IsError bool   `json:"is_error"`
		Result  string `json:"result"`
	}
	if err := json.Unmarshal(out.Bytes(), &r); err != nil {
		return "", fmt.Errorf("salida de claude no es JSON: %w", err)
	}
	if r.IsError {
		return "", fmt.Errorf("claude devolvió error: %s", recortar(r.Result, 400))
	}
	return strings.TrimSpace(r.Result), nil
}
