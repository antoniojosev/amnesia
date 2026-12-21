package mcpadmin

import (
	"context"
	"fmt"
	"net/url"
	"strings"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

// Cambios que tocan varios workspaces: una tarjeta por workspace (cada una en su
// tablero, con su worktree, su rama y su PR) unidas por un grupo. El asistente
// las crea con card_create(grupo=…), las lanza con card_work y sigue su resultado;
// con general_access full puede además editar y ejecutar en sus worktrees.

func (a *admin) registrarGrupos(s *server.MCPServer) {
	pHost := mcp.WithString("host", mcp.Description("Host de la tarjeta; vacío = el del foco o este"))
	pTablero := mcp.WithString("tablero", mcp.Description("Tablero; vacío = el del foco"))
	pID := mcp.WithString("id", mcp.Description("Tarjeta; vacío = la del foco"))

	s.AddTool(mcp.NewTool("card_result",
		mcp.WithDescription("Cómo va y qué salió de una tarjeta: estado, casillas, PR, últimas sesiones con su resultado y lo último de la bitácora. Es lo que se lee al delegar (sirve también con general_access delegate)."),
		pHost, pTablero, pID, soloLeer,
	), envolver(func(ctx context.Context, req mcp.CallToolRequest) (any, error) {
		tab, err := a.tablero(req)
		if err != nil {
			return nil, err
		}
		id, err := a.tarjeta(req)
		if err != nil {
			return nil, err
		}
		var v any
		if err := a.pedir(ctx, a.host(req), "GET", rutaTarjeta(tab, id)+"/resultado", nil, &v); err != nil {
			return nil, err
		}
		return v, nil
	}))

	s.AddTool(mcp.NewTool("group_status",
		mcp.WithDescription("Las tarjetas de un grupo en todos los hosts: dónde está cada una (host, tablero), su estado, sus casillas y su PR. Sin grupo, lista los grupos que hay."),
		mcp.WithString("grupo", mcp.Description("Id del grupo; vacío = listar los grupos")),
		soloLeer,
	), envolver(func(ctx context.Context, req mcp.CallToolRequest) (any, error) {
		return a.estadoGrupo(ctx, strings.TrimSpace(req.GetString("grupo", "")))
	}))

	s.AddTool(mcp.NewTool("card_group",
		mcp.WithDescription("Mete una tarjeta existente en un grupo (o la saca con grupo vacío)."),
		pHost, pTablero, pID,
		mcp.WithString("grupo", mcp.Description("Id del grupo; vacío = sacarla")),
		mcp.WithString("grupo_titulo", mcp.Description("Título del grupo")),
	), envolver(func(ctx context.Context, req mcp.CallToolRequest) (any, error) {
		tab, err := a.tablero(req)
		if err != nil {
			return nil, err
		}
		id, err := a.tarjeta(req)
		if err != nil {
			return nil, err
		}
		cuerpo := map[string]string{"id": strings.TrimSpace(req.GetString("grupo", "")), "titulo": req.GetString("grupo_titulo", "")}
		if err := a.pedir(ctx, a.host(req), "POST", rutaTarjeta(tab, id)+"/grupo", cuerpo, nil); err != nil {
			return nil, err
		}
		return "Hecho.", nil
	}))

	s.AddTool(mcp.NewTool("ws_exec",
		mcp.WithDescription("Ejecuta un comando (sin shell: argv) en el worktree de una tarjeta, con la identidad y el entorno de su workspace, y devuelve código y salida. Nunca en el checkout principal; lo destructivo (rm -rf, push --force…) se rechaza: eso se hace en una terminal de la tarjeta. Necesita general_access full."),
		pHost, pTablero, pID,
		mcp.WithArray("argv", mcp.Required(), mcp.Description("Comando y argumentos, p. ej. [\"go\", \"test\", \"./...\"]"), mcp.WithStringItems()),
		mcp.WithNumber("plazo_s", mcp.Description("Segundos como mucho (defecto y tope: 120)")),
	), envolver(func(ctx context.Context, req mcp.CallToolRequest) (any, error) {
		tab, err := a.tablero(req)
		if err != nil {
			return nil, err
		}
		id, err := a.tarjeta(req)
		if err != nil {
			return nil, err
		}
		argv := req.GetStringSlice("argv", nil)
		if len(argv) == 0 {
			return nil, fmt.Errorf("falta argv")
		}
		var v any
		cuerpo := map[string]any{"argv": argv, "plazo_s": req.GetInt("plazo_s", 0)}
		if err := a.pedir(ctx, a.host(req), "POST", rutaTarjeta(tab, id)+"/ejecutar", cuerpo, &v); err != nil {
			return nil, err
		}
		return v, nil
	}))

	s.AddTool(mcp.NewTool("ws_write",
		mcp.WithDescription("Escribe un archivo en el worktree de una tarjeta (ruta relativa; crea si se pide). Necesita general_access full."),
		pHost, pTablero, pID,
		mcp.WithString("path", mcp.Required(), mcp.Description("Ruta relativa dentro del worktree")),
		mcp.WithString("content", mcp.Required(), mcp.Description("Contenido completo del archivo")),
		mcp.WithBoolean("create", mcp.Description("Crear el archivo si no existe")),
	), envolver(func(ctx context.Context, req mcp.CallToolRequest) (any, error) {
		tab, err := a.tablero(req)
		if err != nil {
			return nil, err
		}
		id, err := a.tarjeta(req)
		if err != nil {
			return nil, err
		}
		q := url.Values{"ruta": {req.GetString("path", "")}}
		if req.GetBool("create", false) {
			q.Set("crear", "1")
		}
		if err := a.pedir(ctx, a.host(req), "PUT", rutaTarjeta(tab, id)+"/archivo?"+q.Encode(), map[string]string{"contenido": req.GetString("content", "")}, nil); err != nil {
			return nil, err
		}
		return "Guardado.", nil
	}))
}

// FilaGrupo es una tarjeta de un grupo vista desde el orquestador.
type FilaGrupo struct {
	Host     string `json:"host"`
	Tablero  string `json:"tablero"`
	ID       string `json:"id"`
	Titulo   string `json:"titulo"`
	Estado   string `json:"estado"`
	Casillas string `json:"casillas,omitempty"`
	PR       any    `json:"pr,omitempty"`
}

// estadoGrupo lee la foto del orquestador (o del propio daemon) y reúne las
// tarjetas del grupo; sin grupo, cuenta las tarjetas de cada grupo.
func (a *admin) estadoGrupo(ctx context.Context, grupo string) (any, error) {
	var foto struct {
		Hosts []struct {
			Host     string `json:"host"`
			Tableros []struct {
				ID       string `json:"id"`
				Tarjetas []struct {
					ID                 string `json:"id"`
					Titulo             string `json:"titulo"`
					Estado             string `json:"estado"`
					CasillasPendientes int    `json:"casillas_pendientes"`
					CasillasTotal      int    `json:"casillas_total"`
					Grupo              *struct {
						ID     string `json:"id"`
						Titulo string `json:"titulo"`
					} `json:"grupo"`
					PREstado any `json:"pr_estado"`
				} `json:"tarjetas"`
			} `json:"tableros"`
		} `json:"hosts"`
	}
	if err := a.pedir(ctx, a.d.HostPropio, "GET", "/api/foto", nil, &foto); err != nil {
		return nil, fmt.Errorf("la foto de los hosts solo la tiene el orquestador: %w", err)
	}
	if grupo == "" {
		type resumen struct {
			Titulo   string `json:"titulo,omitempty"`
			Tarjetas int    `json:"tarjetas"`
			Hechas   int    `json:"hechas_o_en_revision,omitempty"`
		}
		out := map[string]*resumen{}
		for _, h := range foto.Hosts {
			for _, t := range h.Tableros {
				for _, tj := range t.Tarjetas {
					if tj.Grupo == nil {
						continue
					}
					r := out[tj.Grupo.ID]
					if r == nil {
						r = &resumen{Titulo: tj.Grupo.Titulo}
						out[tj.Grupo.ID] = r
					}
					r.Tarjetas++
				}
			}
		}
		return out, nil
	}
	var filas []FilaGrupo
	for _, h := range foto.Hosts {
		for _, t := range h.Tableros {
			for _, tj := range t.Tarjetas {
				if tj.Grupo == nil || tj.Grupo.ID != grupo {
					continue
				}
				f := FilaGrupo{Host: h.Host, Tablero: t.ID, ID: tj.ID, Titulo: tj.Titulo, Estado: tj.Estado, PR: tj.PREstado}
				if tj.CasillasTotal > 0 {
					f.Casillas = fmt.Sprintf("%d/%d hechas", tj.CasillasTotal-tj.CasillasPendientes, tj.CasillasTotal)
				}
				filas = append(filas, f)
			}
		}
	}
	if len(filas) == 0 {
		return nil, fmt.Errorf("no hay tarjetas en el grupo %q (o no te dejan verlas)", grupo)
	}
	return filas, nil
}
