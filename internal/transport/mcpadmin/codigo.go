package mcpadmin

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

// Lectura entre workspaces: cada consulta la hace el daemon dueño del workspace
// (con su usuario y en su máquina), por el proxy /h/<host>/ cuando es de otro
// host. Cada uno aplica su general_access: un workspace que no lo permite sale
// en «omitidos» con el motivo, no como error de toda la consulta.

// wsDe es un workspace con su host y su nivel.
type wsDe struct {
	Host   string `json:"host"`
	Nombre string `json:"workspace"`
	Nivel  string `json:"general_access,omitempty"`
}

// omitido explica por qué un workspace no entró en una consulta.
type omitido struct {
	Host      string `json:"host"`
	Workspace string `json:"workspace"`
	Motivo    string `json:"motivo"`
}

// objetivos resuelve los workspaces de una consulta: uno (host + nombre) o, con
// workspace vacío o «*», todos los de los hosts despiertos.
func (a *admin) objetivos(ctx context.Context, req mcp.CallToolRequest) ([]wsDe, []omitido, error) {
	nombre := strings.TrimSpace(req.GetString("workspace", ""))
	hostPedido := strings.TrimSpace(req.GetString("host", ""))
	var hosts []string
	if hostPedido != "" {
		hosts = []string{hostPedido}
	} else {
		var hs []struct {
			Host    string `json:"host"`
			Estado  string `json:"estado"`
			Alcance string `json:"alcance"`
		}
		if err := a.pedir(ctx, a.d.HostPropio, "GET", "/api/hosts", nil, &hs); err != nil {
			// Un daemon que no es el orquestador: solo él.
			hosts = []string{a.d.HostPropio}
		} else {
			for _, h := range hs {
				if h.Estado == "despierto" {
					hosts = append(hosts, h.Host)
				}
			}
		}
	}
	var out []wsDe
	var omit []omitido
	for _, h := range hosts {
		var wss []struct {
			Nombre        string `json:"nombre"`
			AccesoGeneral string `json:"general_access"`
		}
		if err := a.pedir(ctx, h, "GET", "/api/workspaces", nil, &wss); err != nil {
			omit = append(omit, omitido{Host: h, Motivo: err.Error()})
			continue
		}
		for _, w := range wss {
			if nombre != "" && nombre != "*" && w.Nombre != nombre {
				continue
			}
			out = append(out, wsDe{Host: h, Nombre: w.Nombre, Nivel: w.AccesoGeneral})
		}
	}
	if nombre != "" && nombre != "*" && len(out) == 0 {
		return nil, omit, fmt.Errorf("no encuentro el workspace %q (o no te deja verlo)", nombre)
	}
	return out, omit, nil
}

// puedeLeerCodigo: solo con full. Un daemon antiguo no dice el nivel: se intenta.
func puedeLeerCodigo(w wsDe) string {
	switch w.Nivel {
	case "", "full":
		return ""
	case "delegate":
		return "solo deja delegar: pide el trabajo con card_create + card_work y lee card_result"
	}
	return "general_access " + w.Nivel + ": no deja leer su código"
}

func motivoDe(err error) string {
	var e errAPI
	if errors.As(err, &e) {
		return e.msg
	}
	return err.Error()
}

func (a *admin) registrarCodigo(s *server.MCPServer) {
	host := mcp.WithString("host", mcp.Description("Host del workspace; vacío = todos los despiertos"))
	ws := mcp.WithString("workspace", mcp.Description("Workspace; vacío o «*» = todos los que te dejen"))

	s.AddTool(mcp.NewTool("ws_search",
		mcp.WithDescription("Busca texto literal en el código de uno o varios workspaces (git grep sobre el checkout de cada repo; sin archivos de secretos). Cada workspace decide si te deja (general_access): los que no, salen en «omitidos» con el motivo."),
		mcp.WithString("query", mcp.Required(), mcp.Description("Texto a buscar, literal")),
		ws, host,
		mcp.WithString("repo", mcp.Description("Solo este repo (con un workspace concreto)")),
		mcp.WithNumber("max", mcp.Description("Coincidencias por workspace (defecto 50, máximo 500)")),
		soloLeer,
	), envolver(a.wsSearch))

	s.AddTool(mcp.NewTool("ws_read",
		mcp.WithDescription("Lee un archivo del checkout de un repo de un workspace (de cualquier host). No lee archivos de secretos. Necesita general_access full en ese workspace."),
		mcp.WithString("workspace", mcp.Required(), mcp.Description("Workspace")),
		mcp.WithString("repo", mcp.Required(), mcp.Description("Repo del workspace")),
		mcp.WithString("path", mcp.Required(), mcp.Description("Ruta relativa dentro del repo")),
		host,
		soloLeer,
	), envolver(func(ctx context.Context, req mcp.CallToolRequest) (any, error) {
		w, r, p := req.GetString("workspace", ""), req.GetString("repo", ""), req.GetString("path", "")
		h := a.hostDeWorkspace(ctx, req, w)
		var c struct {
			Ruta      string `json:"ruta"`
			Contenido string `json:"contenido"`
			Binario   bool   `json:"binario"`
		}
		v := url.Values{"repo": {r}, "ruta": {p}}
		if err := a.pedir(ctx, h, "GET", "/api/workspaces/"+esc(w)+"/codigo/archivo?"+v.Encode(), nil, &c); err != nil {
			return nil, err
		}
		if c.Binario {
			return "(archivo binario: no se muestra)", nil
		}
		return c.Contenido, nil
	}))

	s.AddTool(mcp.NewTool("ws_git",
		mcp.WithDescription("Consulta de git de solo lectura en el checkout de un repo de un workspace: status, log, diff (--stat) o ramas. Necesita general_access full."),
		mcp.WithString("workspace", mcp.Required(), mcp.Description("Workspace")),
		mcp.WithString("repo", mcp.Required(), mcp.Description("Repo del workspace")),
		mcp.WithString("op", mcp.Required(), mcp.Description("status | log | diff | ramas"), mcp.Enum("status", "log", "diff", "ramas")),
		host,
		soloLeer,
	), envolver(func(ctx context.Context, req mcp.CallToolRequest) (any, error) {
		w := req.GetString("workspace", "")
		h := a.hostDeWorkspace(ctx, req, w)
		v := url.Values{"repo": {req.GetString("repo", "")}, "op": {req.GetString("op", "")}}
		var out struct {
			Salida string `json:"salida"`
		}
		if err := a.pedir(ctx, h, "GET", "/api/workspaces/"+esc(w)+"/codigo/git?"+v.Encode(), nil, &out); err != nil {
			return nil, err
		}
		return out.Salida, nil
	}))

	s.AddTool(mcp.NewTool("ws_memory",
		mcp.WithDescription("Busca en la memoria (decisiones, problemas, convenciones, notas) de uno o varios workspaces. Necesita general_access full en cada uno; los demás salen en «omitidos»."),
		mcp.WithString("query", mcp.Required(), mcp.Description("Qué buscar")),
		ws, host,
		soloLeer,
	), envolver(func(ctx context.Context, req mcp.CallToolRequest) (any, error) {
		q, err := req.RequireString("query")
		if err != nil {
			return nil, err
		}
		objs, omit, err := a.objetivos(ctx, req)
		if err != nil {
			return nil, err
		}
		out := map[string]any{}
		for _, o := range objs {
			if m := puedeLeerCodigo(o); m != "" {
				omit = append(omit, omitido{Host: o.Host, Workspace: o.Nombre, Motivo: strings.Replace(m, "su código", "su memoria", 1)})
				continue
			}
			var v any
			if err := a.pedir(ctx, o.Host, "GET", "/api/workspaces/"+esc(o.Nombre)+"/memoria?"+url.Values{"q": {q}}.Encode(), nil, &v); err != nil {
				omit = append(omit, omitido{Host: o.Host, Workspace: o.Nombre, Motivo: motivoDe(err)})
				continue
			}
			out[o.Host+"/"+o.Nombre] = v
		}
		return map[string]any{"resultados": out, "omitidos": omit}, nil
	}))
}

// hostDeWorkspace: el host pedido o, si no, el primero despierto que tenga un
// workspace con ese nombre (el propio primero).
func (a *admin) hostDeWorkspace(ctx context.Context, req mcp.CallToolRequest, nombre string) string {
	if h := strings.TrimSpace(req.GetString("host", "")); h != "" {
		return h
	}
	objs, _, err := a.objetivos(ctx, mcp.CallToolRequest{Params: mcp.CallToolParams{Arguments: map[string]any{"workspace": nombre}}})
	if err != nil || len(objs) == 0 {
		return a.d.HostPropio
	}
	for _, o := range objs {
		if o.Host == a.d.HostPropio {
			return o.Host
		}
	}
	return objs[0].Host
}

// wsSearch busca en el código de los workspaces pedidos (ver ws_search).
func (a *admin) wsSearch(ctx context.Context, req mcp.CallToolRequest) (any, error) {
	q, err := req.RequireString("query")
	if err != nil {
		return nil, err
	}
	objs, omit, err := a.objetivos(ctx, req)
	if err != nil {
		return nil, err
	}
	max := req.GetInt("max", 50)
	type res struct {
		Host      string `json:"host"`
		Workspace string `json:"workspace"`
		Repo      string `json:"repo"`
		Ruta      string `json:"ruta"`
		Linea     int    `json:"linea"`
		Texto     string `json:"texto"`
	}
	var out []res
	for _, o := range objs {
		if m := puedeLeerCodigo(o); m != "" {
			omit = append(omit, omitido{Host: o.Host, Workspace: o.Nombre, Motivo: m})
			continue
		}
		v := url.Values{"q": {q}, "max": {fmt.Sprint(max)}}
		if r := req.GetString("repo", ""); r != "" {
			v.Set("repo", r)
		}
		var rs []res
		if err := a.pedir(ctx, o.Host, "GET", "/api/workspaces/"+esc(o.Nombre)+"/codigo/buscar?"+v.Encode(), nil, &rs); err != nil {
			omit = append(omit, omitido{Host: o.Host, Workspace: o.Nombre, Motivo: motivoDe(err)})
			continue
		}
		for _, x := range rs {
			x.Host, x.Workspace = o.Host, o.Nombre
			out = append(out, x)
		}
	}
	return map[string]any{"resultados": out, "omitidos": omit}, nil
}
