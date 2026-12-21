package mcpenv

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"

	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/entorno/datos"
	"github.com/antoniojosev/amnesia/internal/entorno/snapshots"
)

const (
	limiteSQLPorDefecto = 100
	maxLimiteSQL        = 500
)

func (h *herramientas) registrarDatos(s *server.MCPServer) {
	s.AddTool(mcp.NewTool("env_sql",
		mcp.WithDescription("Consulta de SOLO LECTURA a una base de datos registrada en el entorno de tu tarjeta (SQLite, Postgres o MySQL). La conexión es de solo lectura a nivel de la propia base: un INSERT, UPDATE o DELETE falla y no hay forma de activar la escritura desde aquí. Si no indicas «conexion» y hay una sola, se usa esa; las conexiones las registra una persona."),
		mcp.WithReadOnlyHintAnnotation(true),
		mcp.WithString("sentencia", mcp.Required(), mcp.Description("Un SELECT (o PRAGMA/SHOW/EXPLAIN de lectura)")),
		mcp.WithString("conexion", mcp.Description("Nombre de la conexión; opcional si hay una sola")),
		mcp.WithNumber("limite", mcp.Description("Máximo de filas (por defecto 100, tope 500)")),
	), h.envolver(func(ctx context.Context, tab, tj string, req mcp.CallToolRequest) (string, error) {
		if h.d.Datos == nil {
			return "", noDisponible("env_sql")
		}
		sentencia, err := req.RequireString("sentencia")
		if err != nil {
			return "", err
		}
		nombre, err := h.conexionDe(tab, tj, req.GetString("conexion", ""))
		if err != nil {
			return "", err
		}
		limite := min(max(req.GetInt("limite", limiteSQLPorDefecto), 1), maxLimiteSQL)
		res, err := h.d.Datos.Consultar(ctx, tab, tj, nombre, sentencia, datos.OpcionesConsulta{Limite: limite})
		if err != nil {
			return "", err
		}
		return formatoResultado(nombre, res), nil
	}))

	s.AddTool(mcp.NewTool("env_snapshot",
		mcp.WithDescription("Guarda una copia de los datos del entorno de tu tarjeta (una carpeta o un archivo del worktree, p. ej. una base SQLite, o un volumen de Docker del entorno) para poder volver a ella con env_restore: guardar, romper, volver, repetir. Sin «ruta» ni «volumen» no guarda nada: lista las copias que hay, lo que se puede copiar y cuánto cabe."),
		mcp.WithString("ruta", mcp.Description("Carpeta o archivo, relativo al worktree de la tarjeta")),
		mcp.WithString("volumen", mcp.Description("Nombre de un volumen del proyecto compose del entorno")),
		mcp.WithString("nombre", mcp.Description("Etiqueta libre para reconocer la copia")),
	), h.envolver(func(ctx context.Context, tab, tj string, req mcp.CallToolRequest) (string, error) {
		if h.d.Snapshots == nil {
			return "", noDisponible("env_snapshot")
		}
		ruta, volumen := strings.TrimSpace(req.GetString("ruta", "")), strings.TrimSpace(req.GetString("volumen", ""))
		switch {
		case ruta == "" && volumen == "":
			st, err := h.d.Snapshots.Estado(ctx, tab, tj)
			if err != nil {
				return "", errSnapshots(err)
			}
			return formatoSnapshots(st), nil
		case ruta != "" && volumen != "":
			return "", errors.New("indica «ruta» o «volumen», no los dos")
		}
		p := snapshots.Pedido{Tipo: domain.SnapshotCarpeta, Ruta: ruta, Nombre: strings.TrimSpace(req.GetString("nombre", ""))}
		if volumen != "" {
			p = snapshots.Pedido{Tipo: domain.SnapshotVolumen, Volumen: volumen, Nombre: p.Nombre}
		}
		sn, err := h.d.Snapshots.Guardar(ctx, tab, tj, p)
		if err != nil {
			return "", errSnapshots(err)
		}
		t := fmt.Sprintf("Copia %s guardada (%s %s, %s).", sn.ID, sn.Tipo, sn.Fuente, tamano(sn.Bytes))
		if sn.EnMarcha {
			t += " Se tomó con el entorno en marcha: una base que estaba escribiendo puede haber quedado a medias."
		}
		return t + " Vuelve a ella con env_restore.\n", nil
	}))

	s.AddTool(mcp.NewTool("env_restore",
		mcp.WithDescription("Vuelve los datos del entorno de tu tarjeta al estado de una copia guardada con env_snapshot: reemplaza lo que haya ahora en esa fuente. Sin «id» no restaura nada: lista las copias."),
		mcp.WithDestructiveHintAnnotation(true),
		mcp.WithString("id", mcp.Description("Id de la copia, tal como lo da env_snapshot")),
	), h.envolver(func(ctx context.Context, tab, tj string, req mcp.CallToolRequest) (string, error) {
		if h.d.Snapshots == nil {
			return "", noDisponible("env_restore")
		}
		id := strings.TrimSpace(req.GetString("id", ""))
		if id == "" {
			st, err := h.d.Snapshots.Estado(ctx, tab, tj)
			if err != nil {
				return "", errSnapshots(err)
			}
			return "Indica el «id» de la copia a restaurar.\n" + formatoSnapshots(st), nil
		}
		res, err := h.d.Snapshots.Restaurar(ctx, tab, tj, id)
		if err != nil {
			return "", errSnapshots(err)
		}
		var b strings.Builder
		fmt.Fprintf(&b, "Restaurada la copia %s (%s %s).\n", res.Snapshot.ID, res.Snapshot.Tipo, res.Snapshot.Fuente)
		for _, a := range res.Avisos {
			fmt.Fprintf(&b, "Aviso: %s\n", a)
		}
		return b.String(), nil
	}))
}

// conexionDe elige la conexión de datos: la pedida, o la única que hay.
func (h *herramientas) conexionDe(tablero, tarjeta, pedida string) (string, error) {
	pedida = strings.TrimSpace(pedida)
	st, err := h.d.Datos.Estado(tablero, tarjeta)
	if err != nil {
		return "", err
	}
	nombres := make([]string, len(st.Conexiones))
	for i, c := range st.Conexiones {
		nombres[i] = c.Nombre
	}
	switch {
	case pedida != "":
		return pedida, nil
	case len(nombres) == 1:
		return nombres[0], nil
	case len(nombres) == 0:
		return "", errors.New("este entorno no tiene bases registradas: una persona las registra en el explorador de datos (PUT …/entorno/datos/conexiones/{nombre}); desde aquí no se pueden registrar")
	}
	return "", fmt.Errorf("hay varias conexiones (%s): indica «conexion»", strings.Join(nombres, ", "))
}

func errSnapshots(err error) error {
	if errors.Is(err, snapshots.ErrNoExiste) {
		return fmt.Errorf("%w: mira los ids con env_snapshot sin argumentos", err)
	}
	return err
}

func formatoResultado(nombre string, r datos.Resultado) string {
	var b strings.Builder
	cols := make([]string, len(r.Columnas))
	for i, c := range r.Columnas {
		cols[i] = c.Nombre
	}
	fmt.Fprintf(&b, "%s (solo lectura) · %d filas · %d ms\n", nombre, len(r.Filas), r.DuracionMS)
	if len(cols) > 0 {
		b.WriteString(strings.Join(cols, " | ") + "\n")
	}
	for _, f := range r.Filas {
		celdas := make([]string, len(f))
		for i, v := range f {
			celdas[i] = celda(v)
		}
		b.WriteString(strings.Join(celdas, " | ") + "\n")
	}
	if r.Truncado {
		b.WriteString("(hay más filas: usa un WHERE, un LIMIT o sube «limite»)\n")
	}
	if r.CeldasRecortadas > 0 {
		fmt.Fprintf(&b, "(%d valores largos se cortaron)\n", r.CeldasRecortadas)
	}
	return b.String()
}

func celda(v any) string {
	switch x := v.(type) {
	case nil:
		return "NULL"
	case datos.Binario:
		return fmt.Sprintf("<binario %d bytes %s…>", x.Bytes, x.Hex)
	}
	return strings.NewReplacer("\n", "\\n", "\r", "\\r").Replace(fmt.Sprint(v))
}

func formatoSnapshots(st app.EstadoSnapshots) string {
	var b strings.Builder
	if len(st.Snapshots) == 0 {
		b.WriteString("Copias guardadas: ninguna.\n")
	} else {
		b.WriteString("Copias guardadas:\n")
		for _, s := range st.Snapshots {
			fmt.Fprintf(&b, "- %s", s.ID)
			if s.Nombre != "" {
				fmt.Fprintf(&b, " «%s»", s.Nombre)
			}
			fmt.Fprintf(&b, " · %s %s · %s · %s\n", s.Tipo, s.Fuente, tamano(s.Bytes), s.Creado.Local().Format("2006-01-02 15:04"))
		}
	}
	fmt.Fprintf(&b, "Uso: %d de %d copias · %s de %s\n", st.Uso.Copias, st.Uso.MaxCopias, tamano(st.Uso.Bytes), tamano(st.Uso.MaxBytes))
	if len(st.Fuentes) > 0 {
		b.WriteString("Se puede copiar:\n")
		for _, f := range st.Fuentes {
			if f.Disponible {
				fmt.Fprintf(&b, "- %s %s\n", f.Tipo, f.Nombre)
			} else {
				fmt.Fprintf(&b, "- %s %s: NO disponible (%s)\n", f.Tipo, f.Nombre, f.Motivo)
			}
		}
	} else {
		b.WriteString("No hay nada que copiar todavía (ni carpetas con datos conocidas ni volúmenes): pasa una «ruta» del worktree.\n")
	}
	if st.EnMarcha {
		b.WriteString("El entorno está en marcha: una base que escriba durante la copia puede quedar a medias.\n")
	}
	return b.String()
}

func tamano(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d B", n)
}
