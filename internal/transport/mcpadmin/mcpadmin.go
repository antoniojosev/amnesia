// Package mcpadmin es el MCP del asistente de la interfaz: un Claude abierto desde
// la Terminal general que ve lo que la persona está mirando (foco) y puede
// consultar y cambiar tableros, tarjetas y workspaces de cualquier host.
//
// Vive en el orquestador y no toca el dominio directamente: habla con la misma
// API HTTP que usa la UI (lo de otro host por el proxy /h/<host>/…), así que todo
// cambio pasa por el log de eventos y aparece en vivo en la interfaz.
package mcpadmin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/antoniojosev/amnesia/internal/acceso"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"

	"github.com/antoniojosev/amnesia/internal/agente"
	"github.com/antoniojosev/amnesia/internal/transport/httpapi"
)

// Deps son las piezas del servidor.
type Deps struct {
	URL        string // del propio daemon orquestador: http://127.0.0.1:9810
	HostPropio string
	Persona    string // por quien actúa el asistente
	UI         *EstadoUI
	Version    string
	Cliente    *http.Client // nil = uno con timeout de 2 min
	// Token es el del propio daemon: con él el asistente llama a su API, que
	// reenvía lo de otros hosts con el token de cada vínculo.
	Token string
}

// Ruta es donde se monta el servidor.
const Ruta = "/mcp-admin"

// Nuevo devuelve el handler HTTP del MCP.
func Nuevo(d Deps) http.Handler {
	if d.Cliente == nil {
		d.Cliente = &http.Client{Timeout: 2 * time.Minute}
	}
	s := server.NewMCPServer("amnesia-admin", d.Version, server.WithToolCapabilities(false))
	(&admin{d: d}).registrar(s)
	return server.NewStreamableHTTPServer(s,
		server.WithStateLess(true),
		server.WithHTTPContextFunc(func(ctx context.Context, r *http.Request) context.Context {
			return context.WithValue(ctx, claveSesion{}, r.Header.Get(agente.CabeceraSesion))
		}),
	)
}

// ConfigSesion es el JSON de --mcp-config del asistente.
func ConfigSesion(urlDaemon, sesionID string) map[string]any {
	return map[string]any{"mcpServers": map[string]any{"amnesia-admin": map[string]any{
		"type":    "http",
		"url":     strings.TrimRight(urlDaemon, "/") + Ruta,
		"headers": acceso.ConAutorizacion(map[string]string{agente.CabeceraSesion: sesionID}),
	}}}
}

// SoloLectura son las herramientas que el asistente usa sin pedir permiso
// (--allowedTools); las que cambian algo pasan por la confirmación de Claude.
// ui_open solo mueve la vista: tampoco pide permiso.
var SoloLectura = []string{
	"ui_focus", "hosts", "desk", "workspaces", "repos_on_disk", "card_list", "board_get", "card_show", "card_diagnose", "ui_open",
	"ws_search", "ws_read", "ws_git", "ws_memory", "card_result", "group_status",
}

// PermitidasClaude son los nombres de SoloLectura tal como los ve Claude.
func PermitidasClaude() []string {
	out := make([]string, len(SoloLectura))
	for i, n := range SoloLectura {
		out[i] = "mcp__amnesia-admin__" + n
	}
	return out
}

type claveSesion struct{}

type admin struct{ d Deps }

// errAPI es una respuesta no 2xx de la API, con su mensaje.
type errAPI struct {
	codigo int
	msg    string
}

func (e errAPI) Error() string { return fmt.Sprintf("%s (HTTP %d)", e.msg, e.codigo) }

// pedir llama a la API del host (vacío = el propio) y decodifica en out (puede ser nil).
func (a *admin) pedir(ctx context.Context, host, metodo, ruta string, cuerpo, out any) error {
	u := strings.TrimRight(a.d.URL, "/")
	if host != "" && host != a.d.HostPropio {
		u += "/h/" + url.PathEscape(host)
	}
	var rd io.Reader
	if cuerpo != nil {
		b, err := json.Marshal(cuerpo)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, metodo, u+ruta, rd)
	if err != nil {
		return err
	}
	if cuerpo != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if a.d.Token != "" {
		req.Header.Set("Authorization", "Bearer "+a.d.Token)
	}
	// Lo que hace el asistente lo hace como agente de la Terminal general: cada
	// workspace decide qué le deja (general_access).
	req.Header.Set(acceso.CabeceraOrigen, acceso.OrigenAgenteGeneral)
	if sid, _ := ctx.Value(claveSesion{}).(string); sid != "" && a.d.Persona != "" {
		req.Header.Set(httpapi.CabeceraAutor, "agente:"+sid+":"+a.d.Persona)
	}
	res, err := a.d.Cliente.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, 8<<20))
	if err != nil {
		return err
	}
	if res.StatusCode/100 != 2 {
		var e struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(b, &e)
		if e.Error == "" {
			e.Error = strings.TrimSpace(string(b))
		}
		return errAPI{res.StatusCode, e.Error}
	}
	if out == nil || len(b) == 0 {
		return nil
	}
	return json.Unmarshal(b, out)
}

// host resuelve el host de una herramienta: el pedido, si no el del foco, si no el propio.
func (a *admin) host(req mcp.CallToolRequest) string {
	if h := strings.TrimSpace(req.GetString("host", "")); h != "" {
		return h
	}
	if f := a.d.UI.Foco(); f.Host != "" {
		return f.Host
	}
	return a.d.HostPropio
}

// tablero resuelve el tablero: el pedido o el del foco.
func (a *admin) tablero(req mcp.CallToolRequest) (string, error) {
	if t := strings.TrimSpace(req.GetString("tablero", "")); t != "" {
		return t, nil
	}
	if f := a.d.UI.Foco(); f.Tablero != "" {
		return f.Tablero, nil
	}
	return "", errors.New("falta tablero y la interfaz no está en ninguno")
}

// tarjeta resuelve la tarjeta: la pedida o la del foco.
func (a *admin) tarjeta(req mcp.CallToolRequest) (string, error) {
	if t := strings.TrimSpace(req.GetString("id", "")); t != "" {
		return t, nil
	}
	if f := a.d.UI.Foco(); f.Tarjeta != "" {
		return f.Tarjeta, nil
	}
	return "", errors.New("falta id y la interfaz no tiene ninguna tarjeta abierta")
}

type manejador func(ctx context.Context, req mcp.CallToolRequest) (any, error)

// envolver convierte el resultado en JSON (o texto si es string) y los errores en
// error de herramienta, para que el modelo ajuste.
func envolver(f manejador) server.ToolHandlerFunc {
	return func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		v, err := f(ctx, req)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		if s, ok := v.(string); ok {
			return mcp.NewToolResultText(s), nil
		}
		b, err := json.MarshalIndent(v, "", "  ")
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return mcp.NewToolResultText(string(b)), nil
	}
}

var (
	pHost    = mcp.WithString("host", mcp.Description("Host (distro) destino, p.ej. otra-distro. Por defecto el que está mirando la interfaz."))
	pTablero = mcp.WithString("tablero", mcp.Description("Id del tablero, p.ej. «ej». Por defecto el que está mirando la interfaz."))
	pID      = mcp.WithString("id", mcp.Description("Id de la tarjeta, p.ej. EJ-031. Por defecto la abierta en la interfaz."))
	soloLeer = mcp.WithReadOnlyHintAnnotation(true)
)

func esc(s string) string { return url.PathEscape(s) }

func rutaTarjeta(tablero, id string) string {
	return "/api/tableros/" + esc(tablero) + "/tarjetas/" + esc(id)
}

func (a *admin) registrar(s *server.MCPServer) {
	a.registrarCodigo(s)
	a.registrarGrupos(s)
	s.AddTool(mcp.NewTool("ui_focus",
		mcp.WithDescription("Qué está viendo la persona en la interfaz ahora mismo: vista, host, tablero, tarjeta, pestaña y workspace. Llámalo antes de responder a cualquier pregunta sobre «esto», «aquí» o «esta tarjeta»."),
		soloLeer,
	), envolver(func(ctx context.Context, _ mcp.CallToolRequest) (any, error) {
		f := a.d.UI.Foco()
		out := map[string]any{"foco": f, "pestanas_ui_conectadas": a.d.UI.Conectadas()}
		if f.Actualizado.IsZero() {
			out["aviso"] = "la interfaz no ha publicado foco (no está abierta o es anterior a esta versión)"
		} else {
			out["hace"] = time.Since(f.Actualizado).Round(time.Second).String()
		}
		if f.Tablero != "" && f.Tarjeta != "" {
			var tj map[string]any
			if err := a.pedir(ctx, f.Host, "GET", rutaTarjeta(f.Tablero, f.Tarjeta), nil, &tj); err == nil {
				out["tarjeta_titulo"] = tj["titulo"]
				out["tarjeta_estado"] = tj["estado"]
			}
		}
		return out, nil
	}))

	s.AddTool(mcp.NewTool("hosts",
		mcp.WithDescription("Hosts (distros WSL) que ve el orquestador, con su estado: despierto, dormido o inaccesible."),
		soloLeer,
	), envolver(func(ctx context.Context, _ mcp.CallToolRequest) (any, error) {
		var v any
		return v, a.pedir(ctx, a.d.HostPropio, "GET", "/api/hosts", nil, &v)
	}))

	s.AddTool(mcp.NewTool("desk",
		mcp.WithDescription("Lo que pide atención en todos los hosts: tarjetas que te necesitan, trabajando, idle y hechas hoy, con contadores por tablero."),
		soloLeer,
	), envolver(func(ctx context.Context, _ mcp.CallToolRequest) (any, error) {
		var m struct {
			Contadores  map[string]int    `json:"contadores"`
			Tableros    []json.RawMessage `json:"tableros"`
			TeNecesitan []filaMesa        `json:"te_necesitan"`
			Trabajando  []filaMesa        `json:"trabajando"`
			Idle        []filaMesa        `json:"idle"`
			HechoHoy    []filaMesa        `json:"hecho_hoy"`
		}
		if err := a.pedir(ctx, a.d.HostPropio, "GET", "/api/mesa", nil, &m); err != nil {
			return nil, err
		}
		return map[string]any{
			"contadores": m.Contadores, "tableros": m.Tableros,
			"te_necesitan": resumirMesa(m.TeNecesitan), "trabajando": resumirMesa(m.Trabajando),
			"idle": resumirMesa(m.Idle), "hecho_hoy": resumirMesa(m.HechoHoy),
		}, nil
	}))

	s.AddTool(mcp.NewTool("workspaces",
		mcp.WithDescription("Workspaces de un host: raíz en disco, repos registrados (de trabajo y de contexto), tablero y prefijo. Sin host, los de todos los hosts despiertos."),
		mcp.WithString("host", mcp.Description("Host concreto; vacío = todos los despiertos")),
		soloLeer,
	), envolver(func(ctx context.Context, req mcp.CallToolRequest) (any, error) {
		hosts := []string{strings.TrimSpace(req.GetString("host", ""))}
		if hosts[0] == "" {
			var hs []struct {
				Host   string `json:"host"`
				Estado string `json:"estado"`
			}
			if err := a.pedir(ctx, a.d.HostPropio, "GET", "/api/hosts", nil, &hs); err != nil {
				return nil, err
			}
			hosts = hosts[:0]
			for _, h := range hs {
				if h.Estado == "despierto" {
					hosts = append(hosts, h.Host)
				}
			}
		}
		out := map[string]any{}
		for _, h := range hosts {
			var v any
			if err := a.pedir(ctx, h, "GET", "/api/workspaces", nil, &v); err != nil {
				out[h] = map[string]string{"error": err.Error()}
				continue
			}
			out[h] = v
		}
		return out, nil
	}))

	s.AddTool(mcp.NewTool("repos_on_disk",
		mcp.WithDescription("Repos git que hay en el primer nivel de una carpeta del host (registrados o no). Útil para comparar con los repos registrados de un workspace."),
		pHost,
		mcp.WithString("raiz", mcp.Required(), mcp.Description("Ruta absoluta Linux dentro del home del host")),
		soloLeer,
	), envolver(func(ctx context.Context, req mcp.CallToolRequest) (any, error) {
		raiz, err := req.RequireString("raiz")
		if err != nil {
			return nil, err
		}
		var v any
		return v, a.pedir(ctx, a.host(req), "GET", "/api/workspaces/sugerir?raiz="+url.QueryEscape(raiz), nil, &v)
	}))

	s.AddTool(mcp.NewTool("card_list",
		mcp.WithDescription("Lista las tarjetas de un tablero (resumen: id, título, estado, repo, rama). Filtra por estado o por texto en id/título."),
		pHost, pTablero,
		mcp.WithString("estado", mcp.Description("Solo esta columna (id de columna)")),
		mcp.WithString("texto", mcp.Description("Subcadena en id o título, sin distinguir mayúsculas")),
		soloLeer,
	), envolver(func(ctx context.Context, req mcp.CallToolRequest) (any, error) {
		tab, err := a.tablero(req)
		if err != nil {
			return nil, err
		}
		var ts []httpapi.TarjetaResumen
		if err := a.pedir(ctx, a.host(req), "GET", "/api/tableros/"+esc(tab)+"/tarjetas", nil, &ts); err != nil {
			return nil, err
		}
		estado, texto := req.GetString("estado", ""), strings.ToLower(req.GetString("texto", ""))
		type fila struct {
			ID, Titulo, Estado, Repo, Rama string
			Bloqueada                      bool `json:",omitempty"`
		}
		out := []fila{}
		for _, t := range ts {
			if estado != "" && !strings.EqualFold(t.Estado, estado) {
				continue
			}
			if texto != "" && !strings.Contains(strings.ToLower(t.ID+" "+t.Titulo), texto) {
				continue
			}
			out = append(out, fila{t.ID, t.Titulo, t.Estado, t.Repo, t.Rama, t.Bloqueada})
		}
		return map[string]any{"tablero": tab, "total": len(out), "tarjetas": out}, nil
	}))

	s.AddTool(mcp.NewTool("board_get",
		mcp.WithDescription("Definición de un tablero: columnas, prefijo, personas."),
		pHost, pTablero, soloLeer,
	), envolver(func(ctx context.Context, req mcp.CallToolRequest) (any, error) {
		tab, err := a.tablero(req)
		if err != nil {
			return nil, err
		}
		var v map[string]any
		if err := a.pedir(ctx, a.host(req), "GET", "/api/tableros/"+esc(tab), nil, &v); err != nil {
			return nil, err
		}
		delete(v, "tarjetas")
		return v, nil
	}))

	s.AddTool(mcp.NewTool("card_show",
		mcp.WithDescription("Tarjeta completa: campos, repos (repo, rama, base, worktree), spec con casillas, decisiones, problemas y bitácora."),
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
		return v, a.pedir(ctx, a.host(req), "GET", rutaTarjeta(tab, id), nil, &v)
	}))

	s.AddTool(mcp.NewTool("card_diagnose",
		mcp.WithDescription("Cruza una tarjeta con su workspace y con lo que hay en disco y explica qué falta: repo sin asignar, repo no registrado en el workspace, repo registrado que no está en la raíz, worktree. Úsalo ante «por qué falta X» o «por qué no puedo trabajar esta tarjeta»."),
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
		return a.diagnosticar(ctx, a.host(req), tab, id)
	}))

	s.AddTool(mcp.NewTool("card_create",
		mcp.WithDescription("Crea una tarjeta en un tablero. Devuelve la tarjeta creada."),
		pHost, pTablero,
		mcp.WithString("titulo", mcp.Required()),
		mcp.WithString("spec", mcp.Description("Spec en markdown; las casillas «- [ ]» bajo «Hecho cuando» son los criterios")),
		mcp.WithString("estado", mcp.Description("Columna inicial; por defecto la primera")),
		mcp.WithString("repo", mcp.Description("Repo del workspace al que pertenece")),
		mcp.WithString("grupo", mcp.Description("Grupo: un id corto (minúsculas y guiones) que une las tarjetas de un mismo cambio en varios workspaces")),
		mcp.WithString("grupo_titulo", mcp.Description("Título del grupo (la primera vez)")),
	), envolver(func(ctx context.Context, req mcp.CallToolRequest) (any, error) {
		tab, err := a.tablero(req)
		if err != nil {
			return nil, err
		}
		titulo, err := req.RequireString("titulo")
		if err != nil {
			return nil, err
		}
		h := a.host(req)
		cuerpo := map[string]any{"titulo": titulo, "origen": map[string]string{"tipo": "manual"}}
		if v := req.GetString("spec", ""); v != "" {
			cuerpo["spec"] = v
		}
		if v := req.GetString("estado", ""); v != "" {
			cuerpo["estado"] = v
		}
		if g := strings.TrimSpace(req.GetString("grupo", "")); g != "" {
			cuerpo["grupo"] = map[string]string{"id": g, "titulo": req.GetString("grupo_titulo", "")}
		}
		var tj struct {
			ID string `json:"id"`
		}
		if err := a.pedir(ctx, h, "POST", "/api/tableros/"+esc(tab)+"/tarjetas", cuerpo, &tj); err != nil {
			return nil, err
		}
		if repo := req.GetString("repo", ""); repo != "" {
			if err := a.pedir(ctx, h, "POST", rutaTarjeta(tab, tj.ID)+"/campo",
				map[string]any{"campo": "repos", "valor": []map[string]string{{"repo": repo}}}, nil); err != nil {
				return nil, fmt.Errorf("tarjeta %s creada, pero no se pudo asignar el repo: %w", tj.ID, err)
			}
		}
		return map[string]string{"id": tj.ID, "host": h, "tablero": tab}, nil
	}))

	s.AddTool(mcp.NewTool("card_move",
		mcp.WithDescription("Mueve una tarjeta a otra columna (id de columna). Llevarla a hecho lo hace una persona: se rechaza."),
		pHost, pTablero, pID,
		mcp.WithString("a", mcp.Required(), mcp.Description("Id de la columna destino")),
	), envolver(func(ctx context.Context, req mcp.CallToolRequest) (any, error) {
		return a.accion(ctx, req, "mover", func() (any, error) {
			d, err := req.RequireString("a")
			return map[string]string{"a": d}, err
		})
	}))

	s.AddTool(mcp.NewTool("card_edit_field",
		mcp.WithDescription("Cambia un campo de una tarjeta. Campos: titulo, responsable, prioridad, etiquetas, modelo (el --model de claude para las sesiones de la tarjeta, p. ej. \"sonnet\"; \"\" vuelve al del workspace), tipo, repos, spec_refs, relacionadas, despliegue, depende_de, bloquea. «repos» reemplaza la lista entera: lee la tarjeta antes y copia cada elemento completo (repo, rama, base, worktree, prs…), cambiando solo lo necesario, o se pierden los PRs y el worktree. Para MUDAR la tarjeta a otro repo usa card_repo_change: editar «repos» no mueve la sesión ni el worktree. Ej.: [{\"repo\":\"api\",\"rama\":\"feat/x\",\"base\":\"qa\",\"prs\":{…}}]."),
		pHost, pTablero, pID,
		mcp.WithString("campo", mcp.Required()),
		mcp.WithString("valor_json", mcp.Required(), mcp.Description("Valor en JSON: \"texto\", [\"a\",\"b\"], [{...}]")),
	), envolver(func(ctx context.Context, req mcp.CallToolRequest) (any, error) {
		return a.accion(ctx, req, "campo", func() (any, error) {
			campo, err := req.RequireString("campo")
			if err != nil {
				return nil, err
			}
			v, err := req.RequireString("valor_json")
			if err != nil {
				return nil, err
			}
			if !json.Valid([]byte(v)) {
				return nil, errors.New("valor_json no es JSON válido (un texto va entre comillas)")
			}
			return map[string]any{"campo": campo, "valor": json.RawMessage(v)}, nil
		})
	}))

	s.AddTool(mcp.NewTool("card_repo_change",
		mcp.WithDescription("Muda una tarjeta a otro repo del workspace: prepara (o retoma) su worktree en el repo nuevo, cierra la sesión de la tarjeta y abre otra allí con un traspaso (hoja de relevo + resumen de la conversación). El worktree anterior no se borra. Si ese worktree tiene cambios sin commit, falla y lo dice: repite con confirmar=true solo si la persona lo acepta. Usa esto, no card_edit_field, para cambiar el repo de una tarjeta."),
		pHost, pTablero, pID,
		mcp.WithString("repo", mcp.Required(), mcp.Description("Repo destino, declarado en el workspace")),
		mcp.WithString("rama", mcp.Description("Rama exacta en el destino; por defecto la de la plantilla")),
		mcp.WithString("base", mcp.Description("Rama base en el destino")),
		mcp.WithBoolean("confirmar", mcp.Description("Mover aunque el worktree anterior tenga cambios sin commit")),
	), envolver(func(ctx context.Context, req mcp.CallToolRequest) (any, error) {
		return a.accion(ctx, req, "repo", func() (any, error) {
			repo, err := req.RequireString("repo")
			if err != nil {
				return nil, err
			}
			c := map[string]any{"repo": repo, "confirmar": req.GetBool("confirmar", false)}
			for _, k := range []string{"rama", "base"} {
				if v := req.GetString(k, ""); v != "" {
					c[k] = v
				}
			}
			return c, nil
		})
	}))

	s.AddTool(mcp.NewTool("card_annotate",
		mcp.WithDescription("Añade una línea a la bitácora de una tarjeta (o un problema con tipo=problema)."),
		pHost, pTablero, pID,
		mcp.WithString("texto", mcp.Required()),
		mcp.WithString("tipo", mcp.Enum("nota", "problema"), mcp.Description("nota (por defecto) o problema")),
	), envolver(func(ctx context.Context, req mcp.CallToolRequest) (any, error) {
		acc := req.GetString("tipo", "nota")
		if acc != "problema" {
			acc = "nota"
		}
		return a.accion(ctx, req, acc, func() (any, error) {
			t, err := req.RequireString("texto")
			return map[string]string{"texto": t}, err
		})
	}))

	s.AddTool(mcp.NewTool("repo_add",
		mcp.WithDescription("Registra un repo en un workspace: clona una url dentro de la raíz o registra una carpeta que ya está bajo la raíz. El workspace se recarga en caliente."),
		pHost,
		mcp.WithString("workspace", mcp.Required(), mcp.Description("Nombre del workspace (ver la herramienta workspaces)")),
		mcp.WithString("url", mcp.Description("URL git a clonar")),
		mcp.WithString("carpeta", mcp.Description("Carpeta ya existente bajo la raíz (nombre o ruta)")),
		mcp.WithString("nombre", mcp.Description("Nombre con el que registrarlo; por defecto el de la carpeta")),
		mcp.WithString("papel", mcp.Enum("trabajo", "contexto"), mcp.Description("trabajo (por defecto) o contexto (solo lectura)")),
	), envolver(func(ctx context.Context, req mcp.CallToolRequest) (any, error) {
		ws, err := req.RequireString("workspace")
		if err != nil {
			return nil, err
		}
		cuerpo := map[string]string{}
		for _, k := range []string{"url", "carpeta", "nombre", "papel"} {
			if v := req.GetString(k, ""); v != "" {
				cuerpo[k] = v
			}
		}
		if cuerpo["url"] == "" && cuerpo["carpeta"] == "" {
			return nil, errors.New("hace falta url o carpeta")
		}
		var v any
		return v, a.pedir(ctx, a.host(req), "POST", "/api/workspaces/"+esc(ws)+"/repos", cuerpo, &v)
	}))

	s.AddTool(mcp.NewTool("card_work",
		mcp.WithDescription("Trabaja una tarjeta: crea (o retoma) su worktree y abre una terminal con Claude y la tarjeta inyectada. Es lo mismo que el botón Trabajar."),
		pHost, pTablero, pID,
		mcp.WithString("repo", mcp.Description("Repo del workspace; por defecto el de la tarjeta")),
		mcp.WithString("base", mcp.Description("Rama base; por defecto la del workspace o main/master")),
	), envolver(func(ctx context.Context, req mcp.CallToolRequest) (any, error) {
		return a.accion(ctx, req, "trabajar", func() (any, error) {
			c := map[string]string{}
			for _, k := range []string{"repo", "base"} {
				if v := req.GetString(k, ""); v != "" {
					c[k] = v
				}
			}
			return c, nil
		})
	}))

	s.AddTool(mcp.NewTool("ui_open",
		mcp.WithDescription("Lleva la interfaz a una vista para enseñarle algo a la persona: una tarjeta (vista=card), un tablero (vista=board) o el inicio (vista=mesa)."),
		mcp.WithString("vista", mcp.Required(), mcp.Enum("card", "board", "mesa")),
		pHost, pTablero,
		mcp.WithString("id", mcp.Description("Id de la tarjeta, para vista=card")),
	), envolver(func(_ context.Context, req mcp.CallToolRequest) (any, error) {
		n := Navegacion{Vista: req.GetString("vista", "")}
		if n.Vista != "mesa" {
			n.Host = a.host(req)
			t, err := a.tablero(req)
			if err != nil {
				return nil, err
			}
			n.Tablero = t
		}
		if n.Vista == "card" {
			n.Tarjeta = req.GetString("id", "")
			if n.Tarjeta == "" {
				return nil, errors.New("vista=card necesita id")
			}
		}
		if a.d.UI.Navegar(n) == 0 {
			return nil, errors.New("no hay ninguna pestaña de la interfaz abierta")
		}
		return "Hecho: la interfaz muestra la vista pedida.", nil
	}))
}

// accion hace POST …/tarjetas/{id}/{acc} con el cuerpo que arma f.
func (a *admin) accion(ctx context.Context, req mcp.CallToolRequest, acc string, f func() (any, error)) (any, error) {
	tab, err := a.tablero(req)
	if err != nil {
		return nil, err
	}
	id, err := a.tarjeta(req)
	if err != nil {
		return nil, err
	}
	cuerpo, err := f()
	if err != nil {
		return nil, err
	}
	var v any
	if err := a.pedir(ctx, a.host(req), "POST", rutaTarjeta(tab, id)+"/"+acc, cuerpo, &v); err != nil {
		return nil, err
	}
	return v, nil
}

type filaMesa struct {
	Host      string                  `json:"host"`
	Workspace string                  `json:"workspace"`
	Repo      string                  `json:"repo"`
	Tablero   string                  `json:"tablero"`
	Tarjeta   *httpapi.TarjetaResumen `json:"tarjeta"` // nil = sesión sin tarjeta
	Agente    *struct {
		ID     string `json:"id"`
		Estado string `json:"estado"`
	} `json:"agente"`
	Gris bool `json:"gris"`
}

func resumirMesa(fs []filaMesa) []map[string]any {
	out := make([]map[string]any, 0, len(fs))
	for _, f := range fs {
		m := map[string]any{"host": f.Host}
		if f.Tarjeta != nil {
			m["tablero"], m["id"], m["titulo"], m["estado"] = f.Tablero, f.Tarjeta.ID, f.Tarjeta.Titulo, f.Tarjeta.Estado
		} else { // sesión sin tarjeta
			m["workspace"], m["repo"] = f.Workspace, f.Repo
		}
		if f.Agente != nil {
			m["agente"] = f.Agente.Estado
			m["sesion"] = f.Agente.ID
		}
		if f.Gris {
			m["host_dormido"] = true
		}
		out = append(out, m)
	}
	return out
}

// diagnosticar cruza tarjeta, workspace y disco.
func (a *admin) diagnosticar(ctx context.Context, host, tab, id string) (any, error) {
	var tj struct {
		ID     string `json:"id"`
		Titulo string `json:"titulo"`
		Estado string `json:"estado"`
		Repos  []struct {
			Repo     string `json:"repo"`
			Rama     string `json:"rama"`
			Base     string `json:"base"`
			Worktree string `json:"worktree"`
		} `json:"repos"`
	}
	if err := a.pedir(ctx, host, "GET", rutaTarjeta(tab, id), nil, &tj); err != nil {
		return nil, err
	}
	var wss []struct {
		Nombre   string   `json:"nombre"`
		Raiz     string   `json:"raiz"`
		Repos    []string `json:"repos"`
		Contexto []string `json:"contexto"`
		Tablero  string   `json:"tablero"`
	}
	if err := a.pedir(ctx, host, "GET", "/api/workspaces", nil, &wss); err != nil {
		return nil, err
	}
	out := map[string]any{"host": host, "tablero": tab, "tarjeta": map[string]any{"id": tj.ID, "titulo": tj.Titulo, "estado": tj.Estado, "repos": tj.Repos}}
	hallazgos := []string{}
	ws := -1
	for i, w := range wss {
		if w.Tablero == tab {
			ws = i
		}
	}
	if ws < 0 {
		hallazgos = append(hallazgos, fmt.Sprintf("El tablero %s no tiene workspace en %s: no se pueden crear worktrees ni registrar repos para sus tarjetas.", tab, host))
		out["hallazgos"] = hallazgos
		return out, nil
	}
	w := wss[ws]
	out["workspace"] = w
	registrados := map[string]bool{}
	for _, r := range w.Repos {
		registrados[r] = true
	}
	var disco struct {
		Existe bool     `json:"existe"`
		Repos  []string `json:"repos"`
	}
	if err := a.pedir(ctx, host, "GET", "/api/workspaces/sugerir?raiz="+url.QueryEscape(w.Raiz), nil, &disco); err != nil {
		hallazgos = append(hallazgos, "No se pudo leer la raíz en disco: "+err.Error())
	} else {
		out["repos_en_disco"] = disco.Repos
		enDisco := map[string]bool{}
		for _, r := range disco.Repos {
			enDisco[r] = true
		}
		if !disco.Existe {
			hallazgos = append(hallazgos, "La raíz del workspace ("+w.Raiz+") no existe en disco.")
		}
		var faltan, sinRegistrar []string
		for _, r := range w.Repos {
			if disco.Existe && !enDisco[r] {
				faltan = append(faltan, r)
			}
		}
		for _, r := range disco.Repos {
			if !registrados[r] && !contiene(w.Contexto, r) {
				sinRegistrar = append(sinRegistrar, r)
			}
		}
		sort.Strings(faltan)
		sort.Strings(sinRegistrar)
		if len(faltan) > 0 {
			hallazgos = append(hallazgos, "Repos registrados que no están en la raíz: "+strings.Join(faltan, ", ")+".")
		}
		if len(sinRegistrar) > 0 {
			hallazgos = append(hallazgos, "Repos en la raíz sin registrar en el workspace: "+strings.Join(sinRegistrar, ", ")+" (repo_add con carpeta).")
		}
	}
	if len(tj.Repos) == 0 {
		h := "La tarjeta no tiene repo asignado (campo repos vacío)"
		if len(w.Repos) == 1 {
			h += "; al trabajarla se usará " + w.Repos[0] + ", el único del workspace."
		} else {
			h += ": la interfaz muestra «sin repo» y Trabajar pedirá elegir uno. Se arregla con card_edit_field repos."
		}
		hallazgos = append(hallazgos, h)
	}
	for _, r := range tj.Repos {
		if r.Repo != "" && !registrados[r.Repo] {
			hallazgos = append(hallazgos, "La tarjeta apunta al repo «"+r.Repo+"», que no está registrado en el workspace "+w.Nombre+".")
		}
		if r.Worktree == "" && r.Rama != "" {
			hallazgos = append(hallazgos, "El repo «"+r.Repo+"» tiene rama "+r.Rama+" pero ningún worktree en este host: aún no se ha trabajado aquí (o vino importada).")
		}
	}
	if len(hallazgos) == 0 {
		hallazgos = append(hallazgos, "No se ve nada raro entre la tarjeta, el workspace y el disco.")
	}
	out["hallazgos"] = hallazgos
	return out, nil
}

func contiene(xs []string, x string) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}
