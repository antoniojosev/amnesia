package app

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/workspace"
)

// conPuente suma a extra las variables del puente de agentes (EnvAgentes): con
// ellas, un claude u opencode abierto a mano en la terminal conoce amnesia.
func (t *Trabajo) conPuente(extra map[string]string) map[string]string {
	if t.EnvAgentes == nil {
		return extra
	}
	for k, v := range t.EnvAgentes() {
		if _, ya := extra[k]; !ya {
			extra[k] = v
		}
	}
	return extra
}

// PeticionContextoTerminal es lo que manda el hook de un agente abierto a mano en
// una terminal de amnesia (o el plugin de OpenCode) al empezar.
type PeticionContextoTerminal struct {
	Terminal string `json:"terminal"`
	Cwd      string `json:"cwd"`
	Agente   string `json:"agente,omitempty"` // claude, opencode…
	Fuente   string `json:"fuente,omitempty"` // startup, resume, clear, compact
}

// ContextoTerminal es el texto que recibe un agente abierto a mano en una terminal
// de amnesia: qué es amnesia, qué herramientas tiene y dónde está su carpeta (la
// tarjeta cuyo worktree es, o el workspace que la contiene).
func (t *Trabajo) ContextoTerminal(p PeticionContextoTerminal) string {
	// El agente que empieza queda en el canal desde ahora: lo que cambie antes de su
	// primer mensaje le llega con él.
	t.Avisos.AltaTerminal(PeticionAvisosTerminal{Terminal: p.Terminal, Cwd: p.Cwd, Agente: p.Agente})
	// Otro agente en el mismo shell (startup) o la conversación vaciada (clear)
	// empieza de cero: los errores de antes no son «nuevos» para él. resume y
	// compact conservan el inicio.
	if p.Fuente == "startup" || p.Fuente == "clear" {
		t.olvidarInicio(p.Terminal)
	}
	return t.textoContextoTerminal(p)
}

// textoContextoTerminal arma el texto de ContextoTerminal sin tocar nada del daemon
// (no da de alta al agente en el canal): lo usa también la respuesta a la pregunta
// de la terminal (OSC 7600).
func (t *Trabajo) textoContextoTerminal(p PeticionContextoTerminal) string {
	var b strings.Builder
	host := t.Host
	if host == "" {
		host, _ = os.Hostname()
	}
	fmt.Fprintf(&b, "Estás en una terminal de amnesia (host %s). amnesia es el tablero de tarjetas de esta persona: cada tarjeta lanza sesiones de agentes en su propio worktree, por workspace y distro WSL.\n", host)
	b.WriteString("- Tienes las herramientas del servidor MCP «amnesia»: hosts, la Mesa, workspaces, tableros y tarjetas de todos los hosts (ver, crear, mover, comentar), card_diagnose, y la interfaz: ui_focus (qué está mirando la persona) y ui_open (abrir algo en la pantalla). Los cambios aparecen al instante en la interfaz.\n")
	b.WriteString("- Antes de responder sobre «esto», «aquí», «esta tarjeta» o «este tablero», llama a ui_focus.\n")
	if p.Cwd != "" {
		fmt.Fprintf(&b, "- Carpeta de la terminal: %s.", p.Cwd)
		if d := t.dondeEsta(filepath.Clean(p.Cwd)); d != "" {
			b.WriteString(" " + d)
		}
		b.WriteString("\n")
		// El entorno de esa tarjeta, solo si hay algo que decir (cayó, fallan los tests,
		// errores nuevos desde que empezó el agente); el detalle, por la API (este
		// agente no tiene las herramientas env_*).
		if u, ok := t.ubicar(filepath.Clean(p.Cwd)); ok && u.Tarjeta != nil {
			if e := t.textoEntornoTerminal(u.WS.Nombre, p.Terminal, u.WS.Tablero.ID, u.Tarjeta.ID); e != "" {
				b.WriteString("- Entorno de la tarjeta:\n" + e + "\n")
			}
		}
	}
	b.WriteString("- Antes de cambiar algo, di qué vas a cambiar. Llevar una tarjeta a hecho lo hace una persona.")
	return b.String()
}

// ubicacion es dónde está una carpeta dentro de amnesia: el worktree de una
// tarjeta (Tarjeta no vacía) o solo dentro de un workspace.
type ubicacion struct {
	WS workspace.Workspace
	// Tarjeta y Repo: la tarjeta cuyo worktree contiene la carpeta y su repo. Vacíos
	// si la carpeta solo está dentro del workspace.
	Tarjeta *domain.Tarjeta
	Repo    domain.RepoTrabajo
}

// ubicar busca dónde está la carpeta: el worktree de una tarjeta de este host (el
// más profundo que la contenga) o, si no, el workspace que la contiene.
func (t *Trabajo) ubicar(cwd string) (ubicacion, bool) {
	var mejor ubicacion
	largo := -1
	for _, ws := range t.Workspaces() {
		if ws.Tablero.ID == "" {
			continue
		}
		tjs, err := t.Svc.Tarjetas(ws.Tablero.ID)
		if err != nil {
			continue
		}
		for _, tj := range tjs {
			for _, r := range tj.Repos {
				wt, ok := strings.CutPrefix(r.Worktree, ws.Host+":")
				if !ok || wt == "" || len(wt) <= largo || !dentro(cwd, wt) {
					continue
				}
				largo = len(wt)
				tj := tj
				mejor = ubicacion{WS: ws, Tarjeta: &tj, Repo: r}
			}
		}
	}
	if mejor.Tarjeta != nil {
		return mejor, true
	}
	for _, ws := range t.Workspaces() {
		if ws.Raiz != "" && dentro(cwd, ws.Raiz) {
			return ubicacion{WS: ws}, true
		}
	}
	return ubicacion{}, false
}

// dondeEsta describe la carpeta: el worktree de una tarjeta de este host (el más
// profundo que la contenga) o, si no, el workspace (y el repo) que la contiene.
func (t *Trabajo) dondeEsta(cwd string) string {
	u, ok := t.ubicar(cwd)
	if !ok {
		return ""
	}
	ws := u.WS
	if tj := u.Tarjeta; tj != nil {
		return fmt.Sprintf("Es el worktree de la tarjeta %s «%s» (tablero %s, columna %s, repo %s, rama %s, workspace %s). Para su spec y su bitácora usa la herramienta tarjeta.",
			tj.ID, tj.Titulo, ws.Tablero.ID, tj.Estado, u.Repo.Repo, u.Repo.Rama, ws.Nombre)
	}
	d := fmt.Sprintf("Está dentro del workspace %s", ws.Nombre)
	if ws.Tablero.ID != "" {
		d += fmt.Sprintf(" (tablero %s)", ws.Tablero.ID)
	}
	if rel, err := filepath.Rel(ws.Raiz, cwd); err == nil && rel != "." {
		repo := strings.Split(rel, string(filepath.Separator))[0]
		for _, g := range ws.Repos.Gestionados {
			if g == repo {
				d += fmt.Sprintf(", en el repo %s", repo)
			}
		}
	}
	return d + "."
}

func dentro(ruta, base string) bool {
	base = filepath.Clean(base)
	return ruta == base || strings.HasPrefix(ruta, base+string(filepath.Separator))
}
