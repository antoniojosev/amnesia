package mcpcard

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"

	"github.com/antoniojosev/amnesia/internal/agente"
	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/domain"
)

// Cambios es lo que la herramienta context_changes necesita del canal de
// avisos: el detalle de lo que pasó desde un instante, y darlo por entregado.
// Lo implementa app.Avisos.
type Cambios interface {
	Cambios(ctx context.Context, s agente.Sesion, desde time.Time) ([]domain.AvisoCanal, error)
}

// desdePorDefecto es hasta dónde mira atrás context_changes si no se dice.
const desdePorDefecto = time.Hour

// maxCambios acota lo que devuelve context_changes: los que Cambios da por vistos.
const maxCambios = app.MaxCambiosMostrados

// desdeDe lee el parámetro «desde»: un instante RFC 3339 o una duración hacia
// atrás («30m», «2h»). Vacío = la última hora.
func desdeDe(s string, ahora time.Time) (time.Time, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return ahora.Add(-desdePorDefecto), nil
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, nil
	}
	if d, err := time.ParseDuration(s); err == nil && d >= 0 {
		return ahora.Add(-d), nil
	}
	return time.Time{}, fmt.Errorf("«desde» debe ser un instante RFC 3339 (2026-10-20T10:00:00Z) o una duración hacia atrás (30m, 2h): recibí %q", s)
}

func (h *herramientas) registrarCambios(s *server.MCPServer) {
	if h.d.Avisos == nil {
		return
	}
	s.AddTool(mcp.NewTool("context_changes",
		mcp.WithDescription("Lista lo que cambió en lo que sigues (tu tarjeta, su entorno, tu hilo, otras terminales de tu workspace) desde un momento: el detalle de los avisos que amnesia te dio, también los que te llegaron resumidos en una línea por el límite. Lo que aún no te había llegado se da por entregado."),
		mcp.WithReadOnlyHintAnnotation(false),
		mcp.WithString("desde", mcp.Description("Desde cuándo: una duración hacia atrás (\"30m\", \"2h\") o un instante RFC 3339. Por omisión, la última hora.")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		ses, ok := h.sesion(ctx)
		if !ok {
			return mcp.NewToolResultError("esta sesión no la lanzó amnesia: no tiene avisos"), nil
		}
		desde, err := desdeDe(req.GetString("desde", ""), time.Now())
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		as, err := h.d.Avisos.Cambios(ctx, ses, desde)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return mcp.NewToolResultText(textoCambios(as, desde)), nil
	})
}

// textoCambios da los avisos como los lee el agente: del más antiguo al más
// nuevo, con la hora, la prioridad y si ya se le habían dado.
func textoCambios(as []domain.AvisoCanal, desde time.Time) string {
	if len(as) == 0 {
		return "Nada cambió desde " + desde.Local().Format("15:04") + "."
	}
	extra := 0
	if len(as) > maxCambios {
		extra, as = len(as)-maxCambios, as[len(as)-maxCambios:]
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Cambios desde %s:\n", desde.Local().Format("2006-01-02 15:04"))
	if extra > 0 {
		fmt.Fprintf(&b, "(hay %d más antiguos que no se muestran)\n", extra)
	}
	for _, a := range as {
		estado := "nuevo"
		switch {
		case a.Resumido:
			estado = "te llegó resumido"
		case !a.Entregado.IsZero():
			estado = "ya te lo dije"
		}
		linea := fmt.Sprintf("- %s [%s] %s (%s)", a.Fecha.Local().Format("15:04"), a.Prioridad, a.Resumen, estado)
		if a.Cuenta > 1 {
			linea += fmt.Sprintf(" — agrupa %d cambios", a.Cuenta)
		}
		b.WriteString(linea + "\n")
	}
	return strings.TrimRight(b.String(), "\n")
}
