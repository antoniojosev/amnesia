package mcpenv

import (
	"context"
	"fmt"
	"strings"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"

	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/entorno/comparar"
)

func (h *herramientas) registrarComparar(s *server.MCPServer) {
	s.AddTool(mcp.NewTool("env_compare",
		mcp.WithDescription("Compara tu cambio contra la base: hace la MISMA petición HTTP a la app de tu entorno y a la app de la base (main, o la rama de la que partió tu tarjeta, con el mismo manifiesto del repo) y te dice en qué difieren las respuestas: estado, cabeceras relevantes y cuerpo. Un cuerpo JSON se compara por estructura (qué rutas cambiaron, se añadieron o se quitaron: «$.items[0].nombre»); HTML y texto, por líneas. Si la base no está levantada la levanta (puede tardar la primera vez: crea su worktree y espera a que esté lista); tu entorno debe estar arriba. Útil para ver el efecto exacto de un cambio en un endpoint. Si la petición no es de lectura se ejecuta en los dos entornos, cada uno con sus datos. Los valores que cambian en cada petición (fechas, ids) tapan el diff: ignóralos con «ignorar»."),
		mcp.WithString("ruta", mcp.Required(), mcp.Description("Ruta de la app con su consulta, empezando por «/»")),
		mcp.WithString("metodo", mcp.Enum("GET", "POST", "PUT", "PATCH", "DELETE", "HEAD", "OPTIONS"), mcp.Description("Por defecto GET")),
		mcp.WithString("cuerpo", mcp.Description("Cuerpo de la petición (hasta 1 MB). Si parece JSON y no pones Content-Type, se envía como application/json")),
		mcp.WithObject("cabeceras", mcp.Description("Cabeceras propias, nombre → valor (p. ej. Authorization). Host y Content-Length las pone el transporte")),
		mcp.WithArray("ignorar", mcp.WithStringItems(), mcp.Description("Claves JSON (en cualquier nivel: «updated_at») o rutas completas («$.data.token») que no se comparan")),
		mcp.WithString("base", mcp.Description("Rama o commit con el que comparar; por defecto, la rama de la que partió tu tarjeta (normalmente main)")),
		mcp.WithString("repo", mcp.Description("Repo del entorno que se compara; por defecto el del entorno que corre (otro distinto da un conflicto)")),
		mcp.WithBoolean("arrancar_base", mcp.Description("Levantar la base si no está en marcha (por defecto true)"), mcp.DefaultBool(true)),
	), h.envolver(func(ctx context.Context, tab, tj string, req mcp.CallToolRequest) (string, error) {
		en, err := h.entornos("env_compare")
		if err != nil {
			return "", err
		}
		ruta, err := req.RequireString("ruta")
		if err != nil {
			return "", err
		}
		cab, err := cabecerasDe(req.GetArguments()["cabeceras"])
		if err != nil {
			return "", err
		}
		cuerpo := req.GetString("cuerpo", "")
		if cuerpo != "" && !tieneCabecera(cab, "Content-Type") && jsonValido(cuerpo) {
			cab["Content-Type"] = "application/json"
		}
		res, err := en.Comparar(ctx, app.PeticionComparar{
			Tablero: tab, Tarjeta: tj, Repo: req.GetString("repo", ""), Base: req.GetString("base", ""),
			NoArrancar: !req.GetBool("arrancar_base", true),
			Solicitud:  app.SolicitudEntorno{Metodo: req.GetString("metodo", ""), Ruta: ruta, Cabeceras: cab, Cuerpo: cuerpo},
			Opciones:   comparar.Opciones{Ignorar: req.GetStringSlice("ignorar", nil)},
		})
		if err != nil {
			return "", err
		}
		return formatoComparacion(res), nil
	}))
}

func formatoComparacion(c app.Comparacion) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s %s contra la base", c.Metodo, c.Ruta)
	if c.Base.Ref != "" {
		fmt.Fprintf(&b, " (%s", c.Base.Ref)
		if c.Base.Commit != "" {
			fmt.Fprintf(&b, " @ %s", corto(c.Base.Commit))
		}
		b.WriteString(")")
	}
	fmt.Fprintf(&b, "\n%s\n", c.Resumen)
	fmt.Fprintf(&b, "Base: HTTP %d (%d ms, %d bytes) · Tu entorno: HTTP %d (%d ms, %d bytes)\n",
		c.RespuestaBase.Estado, c.RespuestaBase.DuracionMS, c.RespuestaBase.CuerpoTam,
		c.RespuestaRama.Estado, c.RespuestaRama.DuracionMS, c.RespuestaRama.CuerpoTam)
	for _, a := range c.Base.Avisos {
		fmt.Fprintf(&b, "Aviso de la base: %s\n", a)
	}
	for _, a := range c.Avisos {
		fmt.Fprintf(&b, "Aviso: %s\n", a)
	}
	for _, d := range c.Cabeceras {
		fmt.Fprintf(&b, "Cabecera %s: %q en la base → %q en tu entorno\n", d.Nombre, d.Base, d.Rama)
	}
	if len(c.Diferencias) > 0 {
		b.WriteString("\nDiferencias del JSON (base → tu entorno):\n")
		for _, d := range c.Diferencias {
			switch d.Tipo {
			case comparar.DifSoloRama:
				fmt.Fprintf(&b, "+ %s: solo en tu entorno: %s\n", d.Ruta, d.Rama)
			case comparar.DifSoloBase:
				fmt.Fprintf(&b, "- %s: solo en la base: %s\n", d.Ruta, d.Base)
			default:
				fmt.Fprintf(&b, "~ %s: %s → %s\n", d.Ruta, d.Base, d.Rama)
			}
		}
	}
	for _, t := range c.Trozos {
		fmt.Fprintf(&b, "\n@@ base desde la línea %d · tu entorno desde la %d @@\n", t.DesdeBase, t.DesdeRama)
		for _, l := range t.Lineas {
			fmt.Fprintf(&b, "%s%s\n", l.Op, l.Texto)
		}
	}
	if c.Omitidas > 0 {
		fmt.Fprintf(&b, "\n(%d diferencias más sin mostrar: ignora lo que cambia en cada petición o acota la ruta)\n", c.Omitidas)
	}
	return b.String()
}

func corto(commit string) string {
	if len(commit) > 8 {
		return commit[:8]
	}
	return commit
}
