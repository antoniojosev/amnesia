// Package mcpcard es el servidor MCP con el que el agente escribe en su tarjeta
// y en la memoria de su workspace. Se sirve por HTTP en /mcp del daemon; cada
// sesión lo recibe con `claude --mcp-config <archivo>` y una cabecera
// X-Amnesia-Sesion que identifica la sesión, de la que salen su workspace, su
// repo y su tarjeta. El agente no elige workspace ni tarjeta: solo escribe en
// los suyos.
//
// Herramientas card_*: la tarjeta de la sesión. card_note, card_decide y
// card_problem escriben doble: en la memoria del workspace (la fuente) y, por
// reflejo, en el tablero. Herramientas mem_*: la memoria del workspace, con o
// sin tarjeta (ver memoria.go). Herramientas hilo_*: los hilos del workspace
// (ver hilos.go). Herramientas terminal_list y terminal_output: las terminales del
// workspace de la sesión (ver terminales.go). La herramienta subtask_create
// crea una tarjeta hija de la propia (ver subtareas.go).
package mcpcard

import (
	"context"
	"errors"
	"fmt"
	"github.com/antoniojosev/amnesia/internal/acceso"
	"log/slog"
	"net/http"
	"strings"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"

	"github.com/antoniojosev/amnesia/internal/agente"
	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/memoria"
)

type claveSesion struct{}

// Deps son las piezas que usa el servidor.
type Deps struct {
	Svc       *app.Servicio
	Contextos app.Contextos
	Sesiones  *agente.Registro
	Persona   string // persona por la que actúa el agente en este host
	Version   string
	// Memoria es la memoria de este host (nil = sin memoria: las mem_* responden
	// que no está disponible y card_* escribe solo en el tablero).
	Memoria *memoria.Servicio
	// Avisos es el canal de avisos por sesión (nil = sin canal: no se ofrece la
	// herramienta context_changes).
	Avisos Cambios
	// Terminales da las terminales del workspace de la sesión y su salida (nil = sin
	// ellas: no se ofrecen las herramientas terminal_list y terminal_output).
	Terminales Terminales
	// Mover muda una tarjeta a otro repo (nil = no se ofrece card_move_repo).
	Mover Mudanza
	Log   *slog.Logger // nil = slog.Default()
}

// Mudanza es lo que card_move_repo necesita de app.Trabajo.
type Mudanza interface {
	ComprobarMover(ctx context.Context, p app.PeticionMover) error
	MoverDeRepo(ctx context.Context, p app.PeticionMover) (app.ResultadoMover, error)
}

// Nuevo devuelve el handler HTTP del servidor MCP.
func Nuevo(d Deps) http.Handler {
	s := server.NewMCPServer("amnesia", d.Version, server.WithToolCapabilities(false))
	h := &herramientas{d: d}
	h.registrar(s)
	return server.NewStreamableHTTPServer(s,
		server.WithStateLess(true),
		server.WithHTTPContextFunc(func(ctx context.Context, r *http.Request) context.Context {
			return context.WithValue(ctx, claveSesion{}, r.Header.Get(agente.CabeceraSesion))
		}),
	)
}

type herramientas struct{ d Deps }

// sesion devuelve la sesión que hace la petición, si amnesia la lanzó.
func (h *herramientas) sesion(ctx context.Context) (agente.Sesion, bool) {
	id, _ := ctx.Value(claveSesion{}).(string)
	if id == "" {
		return agente.Sesion{}, false
	}
	return h.d.Sesiones.Obtener(id)
}

// tarjeta resuelve la sesión de la petición a (tablero, tarjeta, autor).
func (h *herramientas) tarjeta(ctx context.Context) (string, string, domain.Autor, error) {
	id, _ := ctx.Value(claveSesion{}).(string)
	s, ok := h.d.Sesiones.Obtener(id)
	if id == "" || !ok {
		return "", "", domain.Autor{}, errors.New("esta sesión no la lanzó amnesia: no hay tarjeta asociada")
	}
	if s.Tarjeta == "" {
		return "", "", domain.Autor{}, errors.New("esta sesión no tiene tarjeta: las herramientas card_* escriben en la tarjeta de la sesión")
	}
	return s.Tablero, s.Tarjeta, domain.Autor{Tipo: domain.AutorAgente, ID: s.ID, Persona: h.d.Persona}, nil
}

type manejador func(ctx context.Context, tablero, tarjeta string, autor domain.Autor, req mcp.CallToolRequest) (string, error)

func (h *herramientas) envolver(f manejador) server.ToolHandlerFunc {
	return func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		tab, tj, autor, err := h.tarjeta(ctx)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		texto, err := f(ctx, tab, tj, autor, req)
		if err != nil {
			// Los errores de regla vuelven al agente como texto para que ajuste, no como fallo del protocolo.
			return mcp.NewToolResultError(err.Error()), nil
		}
		return mcp.NewToolResultText(texto), nil
	}
}

// escribirTarjeta es la escritura doble de card_note, card_decide y card_problem:
// primero en la memoria del workspace, que refleja al tablero de la tarjeta
// (ver memoria.Servicio.Observar). Sin memoria, si la memoria falla o si no
// reflejó (memoria sin Reflejo), se escribe directo en el tablero: la tarjeta no
// pierde lo que el agente anota. Devuelve el aviso para el agente, o un error si
// no se pudo escribir en ningún sitio.
//
// Si lo que falla es el reflejo, la observación ya está en la memoria (la
// fuente): devolver un error invitaría al agente a reintentar y duplicarla, así
// que responde con éxito y un aviso («no reintentes»). El reintento del reflejo
// queda pendiente para M1.5 (cola de cierres).
func (h *herramientas) escribirTarjeta(ctx context.Context, tab, tj string, a domain.Autor, tipo domain.TipoObs, titulo, texto string, alternativas []string) (string, error) {
	if s, ok := h.sesion(ctx); ok && h.d.Memoria != nil && s.Workspace != "" {
		res, err := h.d.Memoria.Observar(ctx, memoria.Peticion{
			Observacion: domain.Observacion{
				Workspace: s.Workspace, Autor: domain.AutorObsAgente(s.ID), Tipo: tipo, Titulo: titulo, Texto: textoSiDifiere(titulo, texto),
				Repo: s.Repo, Hilo: s.Hilo, Tarjeta: tj, Sesion: s.ID,
			},
			Tablero: tab, Autor: a, Alternativas: alternativas,
		})
		switch {
		case err != nil:
			h.log().Warn("escritura en la memoria", "sesion", s.ID, "tarjeta", tj, "err", err)
		case res.ErrReflejo != nil:
			h.log().Warn("reflejo al tablero", "sesion", s.ID, "tarjeta", tj, "err", res.ErrReflejo)
			return "Guardado en la memoria, pero la tarjeta no se actualizó (" + res.ErrReflejo.Error() + "). No lo reintentes: ya está guardado.", nil
		case res.Reflejada:
			return "", nil
		}
	}
	switch tipo {
	case domain.ObsDecision:
		return "", h.d.Svc.Decidir(ctx, tab, tj, a, domain.PayloadDecision{Que: titulo, PorQue: texto, Alternativas: alternativas})
	case domain.ObsProblema:
		return "", h.d.Svc.Problema(ctx, tab, tj, a, texto)
	}
	return "", h.d.Svc.Nota(ctx, tab, tj, a, texto)
}

// conAviso devuelve la confirmación de una escritura en la tarjeta: el mensaje
// normal, o el aviso si el reflejo al tablero no llegó.
func conAviso(ok, aviso string, err error) (string, error) {
	if err != nil || aviso == "" {
		return ok, err
	}
	return aviso, nil
}

// textoSiDifiere evita guardar dos veces lo mismo: si el título ya es el texto
// entero, el cuerpo queda vacío.
func textoSiDifiere(titulo, texto string) string {
	if strings.TrimSpace(texto) == strings.TrimSpace(titulo) {
		return ""
	}
	return texto
}

func (h *herramientas) log() *slog.Logger {
	if h.d.Log != nil {
		return h.d.Log
	}
	return slog.Default()
}

func (h *herramientas) registrar(s *server.MCPServer) {
	h.registrarMemoria(s)
	h.registrarHilos(s)
	h.registrarCambios(s)
	h.registrarTerminales(s)
	h.registrarSubtareas(s)
	s.AddTool(mcp.NewTool("card_get",
		mcp.WithDescription("Lee tu tarjeta completa: spec vigente con casillas numeradas, decisiones, problemas y bitácora reciente."),
		mcp.WithReadOnlyHintAnnotation(true),
	), h.envolver(func(_ context.Context, tab, tj string, _ domain.Autor, _ mcp.CallToolRequest) (string, error) {
		texto, _, err := h.d.Contextos.Tarjeta(tab, tj)
		return texto, err
	}))

	s.AddTool(mcp.NewTool("card_note",
		mcp.WithDescription("Añade una línea a la bitácora de tu tarjeta: un hito o algo hecho, en una frase."),
		mcp.WithString("texto", mcp.Required(), mcp.Description("Una frase en pasado, p.ej. \"migración de estados escrita\"")),
	), h.envolver(func(ctx context.Context, tab, tj string, a domain.Autor, req mcp.CallToolRequest) (string, error) {
		t, err := req.RequireString("texto")
		if err != nil {
			return "", err
		}
		titulo, _ := domain.TituloDeTexto(t, memoria.MaxTitulo)
		aviso, err := h.escribirTarjeta(ctx, tab, tj, a, domain.ObsNota, titulo, t, nil)
		return conAviso("Anotado en la bitácora.", aviso, err)
	}))

	s.AddTool(mcp.NewTool("card_decide",
		mcp.WithDescription("Registra una decisión no obvia: qué se decidió, por qué y qué alternativas se descartaron. Es lo que alguien buscará dentro de meses."),
		mcp.WithString("que", mcp.Required(), mcp.Description("La decisión, en una frase")),
		mcp.WithString("por_que", mcp.Required(), mcp.Description("La razón; si viene de una persona o de un DEC, dilo")),
		mcp.WithArray("alternativas", mcp.WithStringItems(), mcp.Description("Opciones razonables que no se eligieron")),
	), h.envolver(func(ctx context.Context, tab, tj string, a domain.Autor, req mcp.CallToolRequest) (string, error) {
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
		aviso, err := h.escribirTarjeta(ctx, tab, tj, a, domain.ObsDecision, que, porQue, req.GetStringSlice("alternativas", nil))
		return conAviso("Decisión registrada.", aviso, err)
	}))

	s.AddTool(mcp.NewTool("card_problem",
		mcp.WithDescription("Registra un problema, riesgo o pendiente encontrado."),
		mcp.WithString("texto", mcp.Required()),
	), h.envolver(func(ctx context.Context, tab, tj string, a domain.Autor, req mcp.CallToolRequest) (string, error) {
		t, err := req.RequireString("texto")
		if err != nil {
			return "", err
		}
		titulo, _ := domain.TituloDeTexto(t, memoria.MaxTitulo)
		aviso, err := h.escribirTarjeta(ctx, tab, tj, a, domain.ObsProblema, titulo, t, nil)
		return conAviso("Problema registrado.", aviso, err)
	}))

	s.AddTool(mcp.NewTool("card_check",
		mcp.WithDescription("Marca como cumplida una casilla de \"Hecho cuando\" (número como aparece en card_get, desde 1). Solo cuando esté cumplida de verdad."),
		mcp.WithNumber("numero", mcp.Required(), mcp.Description("Número de casilla, desde 1")),
		mcp.WithBoolean("cumplida", mcp.Description("false para desmarcar; por defecto true")),
	), h.envolver(func(ctx context.Context, tab, tj string, a domain.Autor, req mcp.CallToolRequest) (string, error) {
		n, err := req.RequireInt("numero")
		if err != nil {
			return "", err
		}
		if err := h.d.Svc.Casilla(ctx, tab, tj, a, n-1, req.GetBool("cumplida", true)); err != nil {
			return "", fmt.Errorf("casilla %d: %w", n, err)
		}
		return fmt.Sprintf("Casilla %d actualizada.", n), nil
	}))

	s.AddTool(mcp.NewTool("card_status",
		mcp.WithDescription("Mueve tu tarjeta de columna. Úsalo para pasar a revisión cuando todo esté hecho. Llevarla a hecho lo hace una persona: si lo intentas, se rechaza."),
		mcp.WithString("columna", mcp.Required(), mcp.Description("Id de la columna destino, p.ej. revision")),
	), h.envolver(func(ctx context.Context, tab, tj string, a domain.Autor, req mcp.CallToolRequest) (string, error) {
		col, err := req.RequireString("columna")
		if err != nil {
			return "", err
		}
		avisos, err := h.d.Svc.Mover(ctx, tab, tj, a, col)
		if err != nil {
			return "", err
		}
		msg := "Tarjeta movida a " + col + "."
		for _, av := range avisos {
			msg += " Aviso: " + string(av) + "."
		}
		return msg, nil
	}))

	if h.d.Mover != nil {
		s.AddTool(mcp.NewTool("card_move_repo",
			mcp.WithDescription("Muda tu tarjeta a otro repo del workspace cuando el trabajo resulta ser de ese repo. Esta sesión se cerrará y otra seguirá en un worktree del repo nuevo, con un traspaso (hoja de relevo + resumen de esta conversación). Antes, deja anotado lo importante con card_note o card_decide. Si tu worktree tiene cambios sin commit falla: commitéalos o, si la persona acepta dejarlos ahí, repite con confirmar=true."),
			mcp.WithString("repo", mcp.Required(), mcp.Description("Repo destino, declarado en el workspace")),
			mcp.WithBoolean("confirmar", mcp.Description("Mover aunque el worktree actual tenga cambios sin commit")),
		), h.envolver(func(ctx context.Context, tab, tj string, a domain.Autor, req mcp.CallToolRequest) (string, error) {
			repo, err := req.RequireString("repo")
			if err != nil {
				return "", err
			}
			p := app.PeticionMover{Tablero: tab, Tarjeta: tj, Repo: repo, Confirmar: req.GetBool("confirmar", false), Autor: a}
			if err := h.d.Mover.ComprobarMover(ctx, p); err != nil {
				return "", err
			}
			// Mover cierra esta misma sesión: va en segundo plano, sin el contexto de
			// la petición (se cancela al morir el agente que la hizo).
			log := h.log()
			go func() {
				if _, err := h.d.Mover.MoverDeRepo(context.WithoutCancel(ctx), p); err != nil {
					log.Warn("mover la tarjeta de repo", "tablero", tab, "tarjeta", tj, "repo", repo, "err", err)
				}
			}()
			return "Mudanza a " + repo + " en marcha: esta sesión se cerrará en unos segundos y otra seguirá en el worktree de " + repo + " con el traspaso. No hagas nada más aquí.", nil
		}))
	}

	s.AddTool(mcp.NewTool("card_block",
		mcp.WithDescription("Marca tu tarjeta como bloqueada (o la desbloquea) indicando qué espera."),
		mcp.WithBoolean("bloqueada", mcp.Required()),
		mcp.WithArray("espera_a", mcp.WithStringItems(), mcp.Description("Tarjetas o personas que se esperan")),
	), h.envolver(func(ctx context.Context, tab, tj string, a domain.Autor, req mcp.CallToolRequest) (string, error) {
		b, err := req.RequireBool("bloqueada")
		if err != nil {
			return "", err
		}
		esp := req.GetStringSlice("espera_a", nil)
		if err := h.d.Svc.Bloquear(ctx, tab, tj, a, b, esp); err != nil {
			return "", err
		}
		if b {
			return "Tarjeta marcada como bloqueada (espera a " + strings.Join(esp, ", ") + ").", nil
		}
		return "Tarjeta desbloqueada.", nil
	}))

	s.AddTool(mcp.NewTool("spec_reason",
		mcp.WithDescription("Guarda por qué cambió una versión de la spec, según lo que te diga la persona. Si nadie lo sabe, usa \"motivo desconocido\"."),
		mcp.WithNumber("version", mcp.Required()),
		mcp.WithString("motivo", mcp.Required()),
	), h.envolver(func(ctx context.Context, tab, tj string, a domain.Autor, req mcp.CallToolRequest) (string, error) {
		v, err := req.RequireInt("version")
		if err != nil {
			return "", err
		}
		m, err := req.RequireString("motivo")
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("Motivo de la v%d guardado.", v), h.d.Svc.Motivo(ctx, tab, tj, a, v, m)
	}))
}

// ConfigSesion es el JSON para `claude --mcp-config`: el servidor amnesia con la cabecera de la sesión.
func ConfigSesion(urlDaemon, sesionID string) map[string]any {
	return map[string]any{"mcpServers": map[string]any{"amnesia": map[string]any{
		"type":    "http",
		"url":     strings.TrimRight(urlDaemon, "/") + "/mcp",
		"headers": acceso.ConAutorizacion(map[string]string{agente.CabeceraSesion: sesionID}),
	}}}
}
