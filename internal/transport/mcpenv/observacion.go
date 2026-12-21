package mcpenv

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"

	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/entorno/logs"
)

const (
	limiteLogsPorDefecto = 200
	maxLimiteLogs        = 1000
)

func (h *herramientas) registrarObservacion(s *server.MCPServer) {
	s.AddTool(mcp.NewTool("env_logs",
		mcp.WithDescription("Lee los logs unificados del entorno de tu tarjeta (procesos lanzados por amnesia, contenedores, la salida de env_tests). Sin «buscar» devuelve las últimas líneas, o las posteriores a «desde». Con «buscar» busca ese texto literal en todo el log, no solo en lo reciente. Cada línea lleva su número (seq): pasa el último como «desde» para ver solo lo nuevo."),
		mcp.WithReadOnlyHintAnnotation(true),
		mcp.WithString("miembro", mcp.Description("Solo este miembro (p. ej. el nombre del proceso, o «tests»)")),
		mcp.WithString("nivel", mcp.Enum("aviso", "error"), mcp.Description("«error» solo errores; «aviso» avisos y errores")),
		mcp.WithNumber("desde", mcp.Description("Número de línea (seq): devuelve las posteriores. Ignorado con «buscar»")),
		mcp.WithNumber("limite", mcp.Description("Máximo de líneas (por defecto 200, tope 1000)")),
		mcp.WithString("buscar", mcp.Description("Texto literal a buscar; ignora mayúsculas")),
	), h.envolver(func(ctx context.Context, tab, tj string, req mcp.CallToolRequest) (string, error) {
		if h.d.Logs == nil {
			return "", noDisponible("env_logs")
		}
		limite := min(max(req.GetInt("limite", limiteLogsPorDefecto), 1), maxLimiteLogs)
		miembro, nivel := strings.TrimSpace(req.GetString("miembro", "")), req.GetString("nivel", "")
		if buscar := req.GetString("buscar", ""); strings.TrimSpace(buscar) != "" {
			res, err := h.d.Logs.Buscar(ctx, tab, tj, logs.Consulta{Texto: buscar, Miembro: miembro, Nivel: nivel, Limite: limite})
			if err != nil {
				return "", errLogs(err)
			}
			return formatoBusqueda(buscar, res), nil
		}
		desde := max(req.GetFloat("desde", 0), 0)
		res, err := h.d.Logs.Leer(ctx, tab, tj, logs.Filtro{Miembro: miembro, Nivel: nivel}, uint64(desde), limite)
		if err != nil {
			return "", errLogs(err)
		}
		return formatoLogs(res), nil
	}))

	s.AddTool(mcp.NewTool("env_request",
		mcp.WithDescription("Hace una petición HTTP a la app de tu entorno, por el proxy del daemon (así el inspector la registra si está activo). Devuelve el estado, las cabeceras y el cuerpo (hasta 64 KB). No sigue redirecciones. La ruta es de la app, absoluta y sin host: «/api/items?x=1». Para ver qué pasó dentro, mira después env_logs y env_errors."),
		mcp.WithString("ruta", mcp.Required(), mcp.Description("Ruta de la app con su consulta, empezando por «/»")),
		mcp.WithString("metodo", mcp.Enum("GET", "POST", "PUT", "PATCH", "DELETE", "HEAD", "OPTIONS"), mcp.Description("Por defecto GET")),
		mcp.WithString("cuerpo", mcp.Description("Cuerpo de la petición (hasta 1 MB). Si parece JSON y no pones Content-Type, se envía como application/json")),
		mcp.WithObject("cabeceras", mcp.Description("Cabeceras propias, nombre → valor (p. ej. Authorization). Host y Content-Length las pone el transporte")),
	), h.envolver(func(ctx context.Context, tab, tj string, req mcp.CallToolRequest) (string, error) {
		if h.d.Trabajo == nil {
			return "", noDisponible("env_request")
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
		res, err := h.d.Trabajo.PedirEntorno(ctx, tab, tj, app.SolicitudEntorno{
			Metodo: req.GetString("metodo", ""), Ruta: ruta, Cabeceras: cab, Cuerpo: cuerpo,
		})
		if err != nil {
			return "", err
		}
		return formatoRespuesta(res), nil
	}))

	s.AddTool(mcp.NewTool("env_errors",
		mcp.WithDescription("Los errores sin resolver del entorno de tu tarjeta en la herramienta de errores configurada (trapline, Sentry, un comando del workspace): cuántos hay, los últimos con cuántas veces ocurrieron y el enlace al panel. Si no hay herramienta o el entorno aún no tiene proyecto, lo dice y cómo arreglarlo."),
		mcp.WithReadOnlyHintAnnotation(true),
	), h.envolver(func(ctx context.Context, tab, tj string, _ mcp.CallToolRequest) (string, error) {
		if h.d.Errores == nil {
			return "", noDisponible("env_errors")
		}
		res, err := h.d.Errores.Estado(ctx, tab, tj)
		if err != nil {
			return "", err
		}
		return formatoErrores(res), nil
	}))
}

// errLogs vuelve entendible el error genérico de una petición de logs.
func errLogs(err error) error {
	if errors.Is(err, app.ErrLogsPeticion) {
		return fmt.Errorf("petición de logs inválida: «nivel» es aviso o error y «buscar» no admite saltos de línea")
	}
	return err
}

func formatoLogs(r app.RespuestaLogs) string {
	var b strings.Builder
	if len(r.Miembros) > 0 {
		b.WriteString("Miembros:")
		for _, m := range r.Miembros {
			fmt.Fprintf(&b, " %s [%s, %d líneas, %d errores]", m.Nombre, m.Tipo, m.Lineas, m.Errores)
		}
		b.WriteString("\n")
	}
	for _, a := range r.Avisos {
		fmt.Fprintf(&b, "Aviso: %s\n", a)
	}
	if r.Hueco {
		fmt.Fprintf(&b, "Aviso: faltan líneas: el log ya descartó las anteriores a la %d; lo que sigue no es continuo con lo que ya viste.\n", r.Primero)
	}
	if len(r.Lineas) == 0 {
		b.WriteString("(sin líneas")
		if r.Ultimo > 0 {
			fmt.Fprintf(&b, "; última línea del log: %d", r.Ultimo)
		}
		b.WriteString(")\n")
		return b.String()
	}
	for _, l := range r.Lineas {
		fmt.Fprintf(&b, "%d %s", l.Seq, l.Miembro)
		if l.Nivel != "" {
			fmt.Fprintf(&b, " [%s]", l.Nivel)
		}
		fmt.Fprintf(&b, ": %s\n", l.Texto)
	}
	fmt.Fprintf(&b, "(última línea: %d; pásala como «desde» para ver solo lo nuevo)\n", r.Ultimo)
	return b.String()
}

func formatoBusqueda(buscar string, r logs.Resultado) string {
	var b strings.Builder
	if len(r.Coincidencias) == 0 {
		fmt.Fprintf(&b, "Sin coincidencias de %q.\n", buscar)
		return b.String()
	}
	fmt.Fprintf(&b, "%d coincidencias de %q", len(r.Coincidencias), buscar)
	if r.Truncado {
		b.WriteString(" (hay más: afina la búsqueda o sube el límite)")
	}
	b.WriteString(":\n")
	for _, c := range r.Coincidencias {
		fmt.Fprintf(&b, "%s", c.Miembro)
		if c.Linea > 0 {
			fmt.Fprintf(&b, ":%d", c.Linea)
		}
		if c.Nivel != "" {
			fmt.Fprintf(&b, " [%s]", c.Nivel)
		}
		fmt.Fprintf(&b, ": %s\n", c.Texto)
	}
	return b.String()
}

// cabecerasDe lee el objeto «cabeceras» de la herramienta: nombre → texto.
func cabecerasDe(v any) (map[string]string, error) {
	out := map[string]string{}
	if v == nil {
		return out, nil
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("«cabeceras» debe ser un objeto nombre → valor")
	}
	for k, x := range m {
		s, ok := x.(string)
		if !ok {
			return nil, fmt.Errorf("el valor de la cabecera %s debe ser texto", k)
		}
		out[k] = s
	}
	return out, nil
}

func jsonValido(s string) bool { return json.Valid([]byte(s)) }

func tieneCabecera(m map[string]string, nombre string) bool {
	for k := range m {
		if strings.EqualFold(k, nombre) {
			return true
		}
	}
	return false
}

func formatoRespuesta(r app.RespuestaSolicitud) string {
	var b strings.Builder
	fmt.Fprintf(&b, "HTTP %d %s (%d ms) desde %s\n", r.Estado, http.StatusText(r.Estado), r.DuracionMS, r.URL)
	nombres := make([]string, 0, len(r.Cabeceras))
	for k := range r.Cabeceras {
		nombres = append(nombres, k)
	}
	sort.Strings(nombres)
	for _, k := range nombres {
		fmt.Fprintf(&b, "%s: %s\n", k, strings.Join(r.Cabeceras[k], ", "))
	}
	switch {
	case r.Binario:
		fmt.Fprintf(&b, "\n(cuerpo binario, %d bytes: no se muestra)\n", r.CuerpoTam)
	case r.Cuerpo != "":
		b.WriteString("\n" + r.Cuerpo)
		if !strings.HasSuffix(r.Cuerpo, "\n") {
			b.WriteString("\n")
		}
		if r.Truncado {
			fmt.Fprintf(&b, "(cuerpo incompleto: pasó de %d KB o la lectura se cortó)\n", app.MaxCuerpoRespuesta>>10)
		}
	default:
		b.WriteString("\n(sin cuerpo)\n")
	}
	return b.String()
}

func formatoErrores(r app.RespuestaErrores) string {
	var b strings.Builder
	switch {
	case !r.Configurado:
		b.WriteString("No hay herramienta de errores configurada para este workspace.\n")
	case !r.Disponible:
		fmt.Fprintf(&b, "La herramienta de errores (%s) no está disponible ahora.\n", r.Proveedor)
	default:
		fmt.Fprintf(&b, "Herramienta de errores: %s\n", r.Proveedor)
	}
	if r.Motivo != "" {
		fmt.Fprintf(&b, "Motivo: %s\n", r.Motivo)
	}
	if r.Ayuda != "" {
		fmt.Fprintf(&b, "Cómo arreglarlo: %s\n", r.Ayuda)
	}
	if r.Panel != "" {
		fmt.Fprintf(&b, "Panel: %s\n", r.Panel)
	}
	if r.Resumen != nil {
		fmt.Fprintf(&b, "Errores sin resolver: %d\n", r.Resumen.SinResolver)
		for _, e := range r.Resumen.Ultimos {
			fmt.Fprintf(&b, "- %s · %d veces", e.Titulo, e.Veces)
			if !e.UltimaVez.IsZero() {
				fmt.Fprintf(&b, " · última %s", e.UltimaVez.Local().Format(time.DateTime))
			}
			if e.URL != "" {
				fmt.Fprintf(&b, " · %s", e.URL)
			}
			b.WriteString("\n")
		}
	}
	return b.String()
}
