package mcpcard

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"

	"github.com/antoniojosev/amnesia/internal/adapters/memstore"
	"github.com/antoniojosev/amnesia/internal/agente"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/memoria"
)

// Las herramientas mem_* dan al agente la memoria de su workspace: la que
// escribió en otras sesiones, con o sin tarjeta. Sirven para dos cosas: guardar
// lo que otra sesión (o tú dentro de unos meses) va a necesitar (mem_note,
// mem_decide, mem_problem, mem_convention) y encontrarlo (mem_search, mem_get,
// mem_timeline). El workspace, el repo, el hilo y la tarjeta salen de la sesión:
// el agente no los elige, y no puede leer ni escribir en otro workspace.

const (
	limiteBusqueda  = 8  // resultados de mem_search
	limiteLinea     = 30 // observaciones de mem_timeline
	anchoVistaTexto = 220
)

// sesionMemoria resuelve la sesión de la petición y comprueba que haya memoria.
func (h *herramientas) sesionMemoria(ctx context.Context) (agente.Sesion, error) {
	s, ok := h.sesion(ctx)
	if !ok {
		return agente.Sesion{}, errors.New("esta sesión no la lanzó amnesia: no hay memoria asociada")
	}
	if s.Workspace == "" {
		return agente.Sesion{}, errors.New("esta sesión no tiene workspace: no hay memoria asociada")
	}
	if h.d.Memoria == nil {
		return agente.Sesion{}, errors.New("este host no tiene memoria")
	}
	return s, nil
}

type manejadorMem func(ctx context.Context, s agente.Sesion, req mcp.CallToolRequest) (string, error)

func (h *herramientas) envolverMem(f manejadorMem) server.ToolHandlerFunc {
	return func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		s, err := h.sesionMemoria(ctx)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		texto, err := f(ctx, s, req)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return mcp.NewToolResultText(texto), nil
	}
}

func (h *herramientas) registrarMemoria(s *server.MCPServer) {
	tipos := []string{string(domain.ObsNota), string(domain.ObsDecision), string(domain.ObsProblema),
		string(domain.ObsConvencion), string(domain.ObsHecho), string(domain.ObsResumenSesion)}

	s.AddTool(mcp.NewTool("mem_search",
		mcp.WithDescription("Busca en la memoria del workspace (decisiones, convenciones, problemas, notas y resúmenes de sesiones anteriores, tuyas o de otras personas). Úsala antes de decidir algo que quizá ya se decidió, o cuando te pregunten por qué algo es como es. Devuelve lo más relevante primero; usa mem_get con el id para leer una entrada completa."),
		mcp.WithReadOnlyHintAnnotation(true),
		mcp.WithString("q", mcp.Required(), mcp.Description("Palabras clave, p.ej. \"webhook pagos\". Todas deben aparecer.")),
		mcp.WithString("tipo", mcp.Enum(tipos...), mcp.Description("Solo este tipo de entrada")),
		mcp.WithString("repo", mcp.Description("Solo este repo; por omisión busca en todo el workspace")),
		mcp.WithBoolean("incluir_antiguas", mcp.Description("true para incluir también las reemplazadas y archivadas; por omisión solo las vigentes")),
	), h.envolverMem(func(ctx context.Context, ses agente.Sesion, req mcp.CallToolRequest) (string, error) {
		q, err := req.RequireString("q")
		if err != nil {
			return "", err
		}
		if strings.TrimSpace(q) == "" {
			return "", errors.New("escribe qué buscar")
		}
		c := memstore.Consulta{Q: q, Repo: req.GetString("repo", ""), Limite: limiteBusqueda}
		if t := req.GetString("tipo", ""); t != "" {
			if !domain.TipoObs(t).Valido() {
				return "", fmt.Errorf("tipo %q no válido (%s)", t, strings.Join(tipos, ", "))
			}
			c.Tipos = []domain.TipoObs{domain.TipoObs(t)}
		}
		if !req.GetBool("incluir_antiguas", false) {
			c.Estados = []domain.EstadoObs{domain.ObsVigente}
		}
		rs, err := h.d.Memoria.Buscar(ctx, ses.Workspace, c)
		if err != nil {
			return "", err
		}
		if len(rs) == 0 {
			return "Sin resultados en la memoria.", nil
		}
		var b strings.Builder
		for _, r := range rs {
			b.WriteString(lineaObservacion(r.Observacion))
		}
		b.WriteString("\nmem_get {id} muestra una entrada completa.")
		return b.String(), nil
	}))

	s.AddTool(mcp.NewTool("mem_get",
		mcp.WithDescription("Lee una entrada de la memoria completa, por el id que dan mem_search y mem_timeline."),
		mcp.WithReadOnlyHintAnnotation(true),
		mcp.WithString("id", mcp.Required()),
	), h.envolverMem(func(ctx context.Context, ses agente.Sesion, req mcp.CallToolRequest) (string, error) {
		id, err := req.RequireString("id")
		if err != nil {
			return "", err
		}
		o, err := h.d.Memoria.Observacion(ctx, ses.Workspace, strings.TrimSpace(id))
		if errors.Is(err, memstore.ErrNoEncontrado) {
			return "", fmt.Errorf("no hay una entrada %q en la memoria de este workspace", id)
		}
		if err != nil {
			return "", err
		}
		return detalleObservacion(o), nil
	}))

	s.AddTool(mcp.NewTool("mem_timeline",
		mcp.WithDescription("Lista cronológicamente (de la más antigua a la más reciente) lo último que se guardó en la memoria: del repo, del hilo o de todo el workspace. Sirve para ponerte al día de lo que pasó."),
		mcp.WithReadOnlyHintAnnotation(true),
		mcp.WithString("repo", mcp.Description("Solo este repo; por omisión, el de tu sesión si tiene uno, si no todo el workspace")),
		mcp.WithString("hilo", mcp.Description("Solo este hilo; por omisión, el de tu sesión si tiene uno")),
		mcp.WithString("desde", mcp.Description("Solo desde esta fecha (AAAA-MM-DD o RFC 3339)")),
	), h.envolverMem(func(ctx context.Context, ses agente.Sesion, req mcp.CallToolRequest) (string, error) {
		c := memstore.Consulta{
			Repo: req.GetString("repo", ""), Hilo: req.GetString("hilo", ""), Limite: limiteLinea,
			Estados: []domain.EstadoObs{domain.ObsVigente, domain.ObsReemplazada},
		}
		if c.Repo == "" && c.Hilo == "" { // sin filtro explícito, el contexto de la sesión
			c.Repo, c.Hilo = ses.Repo, ses.Hilo
			if c.Hilo != "" {
				// Un hilo ya acota; no se restringe además por repo. Salvo el que se
				// creó solo para esta sesión: nace vacío y esconde el historial
				// del repo, así que se trata como si no hubiera hilo.
				if solo, err := h.d.Memoria.HiloAutoSoloDe(ctx, ses.Workspace, ses.ID); err == nil && solo {
					c.Hilo = ""
				} else {
					c.Repo = ""
				}
			}
		}
		if d := req.GetString("desde", ""); d != "" {
			t, err := parseFecha(d)
			if err != nil {
				return "", err
			}
			c.Desde = t
		}
		rs, err := h.d.Memoria.Buscar(ctx, ses.Workspace, c)
		if err != nil {
			return "", err
		}
		if len(rs) == 0 {
			return "No hay nada guardado con ese filtro.", nil
		}
		var b strings.Builder
		for i := len(rs) - 1; i >= 0; i-- { // la consulta trae lo más reciente primero
			b.WriteString(lineaObservacion(rs[i].Observacion))
		}
		return b.String(), nil
	}))

	s.AddTool(mcp.NewTool("mem_note",
		mcp.WithDescription("Guarda en la memoria del workspace algo que otra sesión va a querer saber: un hallazgo, un hecho del proyecto, cómo funciona algo. Una o dos frases; funciona con o sin tarjeta."),
		mcp.WithString("texto", mcp.Required(), mcp.Description("Lo que hay que recordar")),
		mcp.WithString("titulo", mcp.Description("Título corto; por omisión, la primera línea del texto")),
		mcp.WithString("tema", mcp.Description("Clave estable opcional, p.ej. \"pagos/webhook\"")),
	), h.envolverMem(func(ctx context.Context, ses agente.Sesion, req mcp.CallToolRequest) (string, error) {
		texto, err := req.RequireString("texto")
		if err != nil {
			return "", err
		}
		return h.guardar(ctx, ses, domain.ObsNota, req.GetString("titulo", ""), texto, req.GetString("tema", ""), nil)
	}))

	s.AddTool(mcp.NewTool("mem_decide",
		mcp.WithDescription("Guarda una decisión no obvia en la memoria del workspace: qué se decidió, por qué y qué se descartó. Es lo que alguien buscará dentro de meses. Si ya hay una decisión vigente con el mismo tema en el mismo repo, esta la reemplaza. Funciona con o sin tarjeta."),
		mcp.WithString("que", mcp.Required(), mcp.Description("La decisión, en una frase")),
		mcp.WithString("por_que", mcp.Required(), mcp.Description("La razón; si viene de una persona o de un DEC, dilo")),
		mcp.WithString("tema", mcp.Description("Clave estable, p.ej. \"pagos/webhook\": la próxima decisión sobre lo mismo la reemplaza. Búscalo con mem_search antes de inventar uno.")),
		mcp.WithArray("alternativas", mcp.WithStringItems(), mcp.Description("Opciones razonables que no se eligieron")),
	), h.envolverMem(func(ctx context.Context, ses agente.Sesion, req mcp.CallToolRequest) (string, error) {
		que, err := req.RequireString("que")
		if err != nil {
			return "", err
		}
		porQue, err := req.RequireString("por_que")
		if err != nil {
			return "", err
		}
		if strings.TrimSpace(que) == "" || strings.TrimSpace(porQue) == "" {
			return "", errors.New("una decisión necesita qué y por qué")
		}
		return h.guardar(ctx, ses, domain.ObsDecision, que, porQue, req.GetString("tema", ""), req.GetStringSlice("alternativas", nil))
	}))

	s.AddTool(mcp.NewTool("mem_problem",
		mcp.WithDescription("Guarda en la memoria del workspace un problema, riesgo o pendiente que encontraste y no vas a resolver ahora. Funciona con o sin tarjeta."),
		mcp.WithString("texto", mcp.Required()),
		mcp.WithString("tema", mcp.Description("Clave estable opcional")),
	), h.envolverMem(func(ctx context.Context, ses agente.Sesion, req mcp.CallToolRequest) (string, error) {
		texto, err := req.RequireString("texto")
		if err != nil {
			return "", err
		}
		return h.guardar(ctx, ses, domain.ObsProblema, "", texto, req.GetString("tema", ""), nil)
	}))

	s.AddTool(mcp.NewTool("mem_convention",
		mcp.WithDescription("Guarda una convención del repo o del workspace: una regla de cómo se hace aquí (nombres, estructura, flujo, qué no tocar). Las vigentes llegan al inicio de cada sesión. Con el mismo tema, la nueva reemplaza a la anterior."),
		mcp.WithString("texto", mcp.Required(), mcp.Description("La regla, en una o dos frases")),
		mcp.WithString("titulo", mcp.Description("Título corto; por omisión, la primera línea del texto")),
		mcp.WithString("tema", mcp.Description("Clave estable, p.ej. \"ramas\"")),
	), h.envolverMem(func(ctx context.Context, ses agente.Sesion, req mcp.CallToolRequest) (string, error) {
		texto, err := req.RequireString("texto")
		if err != nil {
			return "", err
		}
		return h.guardar(ctx, ses, domain.ObsConvencion, req.GetString("titulo", ""), texto, req.GetString("tema", ""), nil)
	}))
}

// guardar escribe una observación de la sesión en la memoria, con su workspace,
// repo, hilo y tarjeta. Sin título, lo saca de la primera línea del texto.
// Si la sesión tiene tarjeta, Observar la refleja también en el tablero.
func (h *herramientas) guardar(ctx context.Context, ses agente.Sesion, tipo domain.TipoObs, titulo, texto, tema string, alternativas []string) (string, error) {
	texto = strings.TrimSpace(texto)
	if texto == "" {
		return "", errors.New("el texto no puede estar vacío")
	}
	titulo = strings.TrimSpace(titulo)
	if titulo == "" { // mem_note, mem_problem y mem_convention sin título: sale del texto
		titulo, _ = domain.TituloDeTexto(texto, memoria.MaxTitulo)
	}
	autor := domain.Autor{Tipo: domain.AutorAgente, ID: ses.ID, Persona: h.d.Persona}
	res, err := h.d.Memoria.Observar(ctx, memoria.Peticion{
		Observacion: domain.Observacion{
			Workspace: ses.Workspace, Autor: domain.AutorObsAgente(ses.ID), Tipo: tipo, Titulo: titulo, Texto: textoSiDifiere(titulo, texto),
			Tema: tema, Repo: ses.Repo, Hilo: ses.Hilo, Tarjeta: ses.Tarjeta, Sesion: ses.ID,
		},
		Tablero: ses.Tablero, Autor: autor, Alternativas: alternativas,
	})
	if err != nil {
		return "", err
	}
	msg := fmt.Sprintf("Guardado en la memoria (%s, id %s)", tipo, res.Observacion.ID)
	if n := len(res.Reemplazadas); n > 0 {
		msg += fmt.Sprintf("; reemplaza a %d anterior(es) con el mismo tema", n)
	}
	msg += "."
	if res.Reflejada {
		msg += " También quedó en tu tarjeta."
	}
	if res.ErrReflejo != nil {
		msg += " Aviso: no se pudo copiar a la tarjeta (" + res.ErrReflejo.Error() + ")."
	}
	return msg, nil
}

// lineaObservacion es la vista de una línea de una observación para listas.
func lineaObservacion(o domain.Observacion) string {
	var b strings.Builder
	fmt.Fprintf(&b, "- [%s] %s", o.ID, o.Tipo)
	if o.Estado != domain.ObsVigente {
		fmt.Fprintf(&b, " (%s)", o.Estado)
	}
	if o.Tema != "" {
		b.WriteString(" · tema " + o.Tema)
	}
	if o.Repo != "" {
		b.WriteString(" · repo " + o.Repo)
	}
	if o.Tarjeta != "" {
		b.WriteString(" · " + o.Tarjeta)
	}
	b.WriteString(" · " + o.TS.Local().Format("2006-01-02"))
	b.WriteString("\n    " + o.Titulo)
	if o.Texto != "" {
		b.WriteString(" — " + recortarVista(o.Texto, anchoVistaTexto))
	}
	b.WriteString("\n")
	return b.String()
}

// detalleObservacion es la vista completa de una observación.
func detalleObservacion(o domain.Observacion) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n", o.Titulo)
	fmt.Fprintf(&b, "id %s · %s · %s · %s · autor %s\n", o.ID, o.Tipo, o.Estado, o.TS.Local().Format("2006-01-02 15:04"), o.Autor)
	for _, c := range [][2]string{{"tema", o.Tema}, {"repo", o.Repo}, {"tarjeta", o.Tarjeta}, {"hilo", o.Hilo}, {"sesión", o.Sesion}, {"reemplaza a", o.Reemplaza}} {
		if c[1] != "" {
			fmt.Fprintf(&b, "%s: %s\n", c[0], c[1])
		}
	}
	if len(o.Archivos) > 0 {
		fmt.Fprintf(&b, "archivos: %s\n", strings.Join(o.Archivos, ", "))
	}
	if o.Texto != "" {
		b.WriteString("\n" + o.Texto + "\n")
	}
	return b.String()
}

// recortarVista deja el texto en una línea de a lo sumo n caracteres.
func recortarVista(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return strings.TrimSpace(string([]rune(s)[:n])) + "…"
}

func parseFecha(s string) (time.Time, error) {
	s = strings.TrimSpace(s)
	for _, f := range []string{"2006-01-02", time.RFC3339} {
		if t, err := time.ParseInLocation(f, s, time.Local); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("fecha %q no válida: usa AAAA-MM-DD o RFC 3339", s)
}
