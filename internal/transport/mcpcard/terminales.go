package mcpcard

import (
	"context"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"

	"github.com/antoniojosev/amnesia/internal/agente"
	"github.com/antoniojosev/amnesia/internal/app"
)

// Terminales es lo que las herramientas terminal_list y terminal_output necesitan
// del daemon: la lista de terminales de la sesión y la salida de una de ellas,
// ya recortada y con los secretos tachados. Solo ve las terminales del
// workspace de la sesión y de su misma persona. Lo implementa *app.Trabajo.
type Terminales interface {
	TextoTerminales(s agente.Sesion) string
	TextoSalidaTerminal(s agente.Sesion, id, cuanto string) (string, error)
}

func (h *herramientas) registrarTerminales(s *server.MCPServer) {
	if h.d.Terminales == nil {
		return
	}
	s.AddTool(mcp.NewTool("terminal_list",
		mcp.WithDescription("Lista las terminales de tu workspace (solo las de tu misma persona; nunca las de otro workspace): id, carpeta, tarjeta, agente, último comando, si falló y hace cuánto. "+app.ReglaOtraTerminal),
		mcp.WithReadOnlyHintAnnotation(true),
	), func(ctx context.Context, _ mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		ses, ok := h.sesion(ctx)
		if !ok {
			return mcp.NewToolResultError("esta sesión no la lanzó amnesia: no ve terminales"), nil
		}
		return mcp.NewToolResultText(h.d.Terminales.TextoTerminales(ses)), nil
	})

	s.AddTool(mcp.NewTool("terminal_output",
		mcp.WithDescription("Lee la salida de una terminal de tu workspace, recortada: el comando, su código de salida y hasta 40 líneas útiles (errores y resumen de las pruebas). Los secretos van tachados. Los ids salen de `terminal_list`."),
		mcp.WithReadOnlyHintAnnotation(true),
		mcp.WithString("id", mcp.Required(), mcp.Description("Id de la terminal (de `terminal_list`)")),
		mcp.WithString("cuanto", mcp.Description(`Cuánto leer: "ultimo" (el último comando; por defecto), "fallo" (el último que falló), "pantalla" (lo que se ve ahora) o un número de 1 a 10 (los últimos comandos)`)),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		ses, ok := h.sesion(ctx)
		if !ok {
			return mcp.NewToolResultError("esta sesión no la lanzó amnesia: no ve terminales"), nil
		}
		id, err := req.RequireString("id")
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		texto, err := h.d.Terminales.TextoSalidaTerminal(ses, id, req.GetString("cuanto", ""))
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return mcp.NewToolResultText(texto), nil
	})
}
