package mcpcard

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"

	"github.com/antoniojosev/amnesia/internal/adapters/memstore"
	"github.com/antoniojosev/amnesia/internal/agente"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/memoria"
)

// Las herramientas hilo_* dejan al agente ver los hilos abiertos de su repo y
// ponerse (o sacarse) de uno. Un hilo agrupa las sesiones de un mismo tema que
// no llegan a ser tarjeta: la sesión que se abre en un hilo recibe lo que
// dejaron las anteriores. El workspace sale de la sesión; el agente no puede
// tocar los hilos de otro.

// ningunHilo es lo que se pasa a thread_set para sacar la sesión de su hilo.
const ningunHilo = "ninguno"

func (h *herramientas) registrarHilos(s *server.MCPServer) {
	s.AddTool(mcp.NewTool("thread_list",
		mcp.WithDescription("Lista los hilos abiertos que sirven para tu repo y dice en cuál está esta sesión. Un hilo agrupa las sesiones de un mismo tema (p.ej. «checkout del cliente») que no llegan a ser tarjeta; quien trabaja en un hilo recibe lo que dejaron las sesiones anteriores. Si la sesión no tiene hilo propio (o solo el que amnesia le creó solo), también sugiere los que se parecen a lo que has trabajado."),
		mcp.WithReadOnlyHintAnnotation(true),
	), h.envolverMem(func(ctx context.Context, ses agente.Sesion, _ mcp.CallToolRequest) (string, error) {
		actual, err := h.hiloActual(ctx, ses)
		if err != nil {
			return "", err
		}
		hs, err := h.d.Memoria.HilosAbiertos(ctx, ses.Workspace, ses.Repo)
		if err != nil {
			return "", err
		}
		var b strings.Builder
		switch {
		case actual.ID != "":
			fmt.Fprintf(&b, "Esta sesión está en el hilo «%s» (%s).\n", actual.Nombre, actual.ID)
		default:
			b.WriteString("Esta sesión no está en ningún hilo.\n")
		}
		if len(hs) == 0 {
			b.WriteString("No hay hilos abiertos para este repo. Crea uno con `amnesia hilo new` o desde la interfaz.")
			return b.String(), nil
		}
		b.WriteString("\nHilos abiertos:\n")
		for _, x := range hs {
			b.WriteString(lineaHilo(x, x.ID == actual.ID))
		}
		// Sin hilo, o con el que se creó solo para esta sesión, también se sugieren
		// los que se parecen (SugerirHilos no devuelve nada si la sesión ya tiene uno propio).
		if sug, err := h.d.Memoria.SugerirHilos(ctx, ses.Workspace, ses.ID); err == nil && len(sug) > 0 {
			b.WriteString("\nSe parecen a lo que has trabajado:\n")
			for _, c := range sug {
				b.WriteString("- " + c.Hilo.ID + " «" + c.Hilo.Nombre + "»\n")
			}
		}
		b.WriteString("\nhilo_set {hilo} pone esta sesión en uno (id o nombre).")
		return b.String(), nil
	}))

	s.AddTool(mcp.NewTool("thread_set",
		mcp.WithDescription("Pone esta sesión en un hilo abierto del workspace (por su id o su nombre, ver thread_list), o la saca de su hilo con «ninguno». Lo que guardes con mem_* desde ahora, y lo que ya guardaste en esta sesión, queda en el hilo; las sesiones siguientes del hilo recibirán el resumen de esta."),
		mcp.WithString("hilo", mcp.Required(), mcp.Description("Id o nombre de un hilo abierto; «ninguno» para sacar la sesión de su hilo")),
	), h.envolverMem(func(ctx context.Context, ses agente.Sesion, req mcp.CallToolRequest) (string, error) {
		ref, err := req.RequireString("hilo")
		if err != nil {
			return "", err
		}
		ref = strings.TrimSpace(ref)
		if ref == "" {
			return "", errors.New("indica el hilo (id o nombre) o «ninguno»")
		}
		quitar := strings.EqualFold(ref, ningunHilo)
		if quitar {
			ref = ""
		}
		se, hilo, err := h.d.Memoria.AsignarHilo(ctx, ses.Workspace, ses.ID, ref)
		if errors.Is(err, memstore.ErrNoEncontrado) {
			return "", fmt.Errorf("no hay un hilo %q en este workspace (o esta sesión no está en la memoria): mira thread_list", ref)
		}
		if errors.Is(err, memoria.ErrHiloCerrado) {
			return "", fmt.Errorf("%w: elige uno abierto (thread_list)", err)
		}
		if se.ID != "" { // la asignación está hecha aunque limpiar la sugerencia fallara
			h.d.Sesiones.Actualizar(ses.ID, func(x *agente.Sesion) { x.Hilo = se.Hilo })
		}
		if err != nil {
			return "", err
		}
		if quitar {
			return "Listo: esta sesión ya no está en ningún hilo.", nil
		}
		return fmt.Sprintf("Listo: esta sesión está en el hilo «%s» (%s). Lo que guardes con mem_* queda en él y las sesiones siguientes del hilo recibirán el resumen de esta.", hilo.Nombre, hilo.ID), nil
	}))

	s.AddTool(mcp.NewTool("thread_finish",
		mcp.WithDescription("Marca como terminado el hilo de esta sesión cuando su trabajo está hecho: la persona lo verá «terminado» y lo confirmará o lo reabrirá. Úsalo solo cuando lo pedido en el hilo está completo (no al cerrar cada sesión). Si la sesión no está en un hilo, no hace nada."),
	), h.envolverMem(func(ctx context.Context, ses agente.Sesion, _ mcp.CallToolRequest) (string, error) {
		actual, err := h.hiloActual(ctx, ses)
		if err != nil {
			return "", err
		}
		if actual.ID == "" {
			return "Esta sesión no está en ningún hilo: no hay nada que terminar.", nil
		}
		hilo, err := h.d.Memoria.TerminarHilo(ctx, ses.Workspace, actual.ID)
		if errors.Is(err, memoria.ErrHiloCerrado) {
			return fmt.Sprintf("El hilo «%s» ya está confirmado por la persona: no hace falta terminarlo.", actual.Nombre), nil
		}
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("Listo: el hilo «%s» (%s) quedó terminado. La persona lo confirmará o lo reabrirá.", hilo.Nombre, hilo.ID), nil
	}))
}

// hiloActual devuelve el hilo de la sesión según la memoria (que manda sobre el
// registro vivo), o uno vacío si no tiene.
func (h *herramientas) hiloActual(ctx context.Context, ses agente.Sesion) (domain.Hilo, error) {
	id, ok, err := h.d.Memoria.HiloDeSesion(ctx, ses.Workspace, ses.ID)
	if err != nil {
		return domain.Hilo{}, err
	}
	if !ok {
		id = ses.Hilo // la memoria aún no conoce la sesión: vale lo que sabe el registro
	}
	if id == "" {
		return domain.Hilo{}, nil
	}
	hilo, err := h.d.Memoria.Hilo(ctx, ses.Workspace, id)
	if errors.Is(err, memstore.ErrNoEncontrado) {
		return domain.Hilo{}, nil
	}
	return hilo, err
}

func lineaHilo(hilo domain.Hilo, actual bool) string {
	var b strings.Builder
	fmt.Fprintf(&b, "- [%s] %s", hilo.ID, hilo.Nombre)
	if len(hilo.Repos) > 0 {
		b.WriteString(" · repos " + strings.Join(hilo.Repos, ", "))
	}
	if actual {
		b.WriteString(" ← esta sesión")
	}
	return b.String() + "\n"
}
