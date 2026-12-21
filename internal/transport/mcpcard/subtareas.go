package mcpcard

import (
	"context"
	"fmt"
	"strings"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"

	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/domain"
)

// registrarSubtareas ofrece subtask_create: el agente reparte un trozo de su
// trabajo en una tarjeta hija. La crea y ya; quien la lanza («Trabajar») y quien
// la integra en la madre es una persona.
func (h *herramientas) registrarSubtareas(s *server.MCPServer) {
	s.AddTool(mcp.NewTool("subtask_create",
		mcp.WithDescription("Crea una tarjeta hija (subtarea) de tu tarjeta para repartir un trozo del trabajo. Tendrá su propio worktree, con una rama que parte de la tuya, así que no comparte carpeta contigo. No la lanza ni la integra: eso lo hace una persona. Devuelve el id de la nueva tarjeta."),
		mcp.WithString("titulo", mcp.Required(), mcp.Description("Título corto de la subtarea")),
		mcp.WithString("spec", mcp.Description("Qué hay que hacer y, si quieres, una sección «Hecho cuando» con casillas (- [ ] criterio)")),
		mcp.WithString("padre", mcp.Description("Tarjeta madre: la tuya (por defecto) o una subtarea tuya. No puede ser de otra tarjeta")),
	), h.envolver(func(ctx context.Context, tab, tj string, a domain.Autor, req mcp.CallToolRequest) (string, error) {
		titulo, err := req.RequireString("titulo")
		if err != nil {
			return "", err
		}
		padre := strings.TrimSpace(req.GetString("padre", ""))
		if padre == "" {
			padre = tj
		}
		// El agente solo escribe en lo suyo: su tarjeta o lo que cuelga de ella.
		if padre != tj && !h.d.Svc.EsDescendiente(tab, padre, tj) {
			return "", app.ErrSubtareaAjena
		}
		hija, err := h.d.Svc.CrearSubtarea(ctx, tab, a, app.NuevaSubtarea{Padre: padre, Titulo: titulo, Spec: req.GetString("spec", "")})
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("Subtarea %s creada bajo %s. Una persona la lanza con «Trabajar» y su rama partirá de la de %s.", hija.ID, padre, padre), nil
	}))
}
