// Package terminalesapi expone la gestión de terminales extra: shells en el
// worktree de una tarjeta, shells aislados sin tarjeta y cierre de cualquiera.
// (El listado y el WebSocket viven en termws.)
package terminalesapi

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/antoniojosev/amnesia/internal/agente"
	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/pty"
)

// PeticionAislada es el cuerpo (opcional) de POST /api/terminales.
type PeticionAislada struct {
	Dir string `json:"dir,omitempty"` // por defecto $HOME
	// Asistente abre Claude con el MCP del asistente en vez de un shell (solo en el orquestador).
	Asistente bool `json:"asistente,omitempty"`
	// Shell es el nombre de un perfil (GET /api/terminales/perfiles); vacío = la predeterminada.
	Shell string `json:"shell,omitempty"`
	// Agente abre ese CLI (claude, opencode) suelto dentro de la shell: sin sesión ni hilo.
	Agente string `json:"agente,omitempty"`
	// GHLogin abre una shell con «gh auth login» escrito; con Workspace, en su
	// entorno (su GH_CONFIG_DIR). Ignora Dir, Shell y Agente.
	GHLogin   bool   `json:"gh_login,omitempty"`
	Workspace string `json:"workspace,omitempty"`
}

// PeticionMandar es el cuerpo de POST /api/terminales/{id}/mandar.
type PeticionMandar struct {
	// Destino es una de las sesiones de GET …/destinos (su «id»).
	Destino string `json:"destino"`
	// Cuanto es cuánta salida mandar, como en GET …/salida (vacío = el último comando).
	Cuanto string `json:"cuanto,omitempty"`
}

// Registrar monta:
//   - POST   /api/tableros/{t}/tarjetas/{id}/shells   shell extra en el worktree de la tarjeta
//   - POST   /api/terminales                          shell aislado sin tarjeta {"dir","shell","agente"}, o
//     {"gh_login":true,"workspace"}: una shell con «gh auth login» escrito, en el entorno de ese workspace
//   - DELETE /api/terminales/{id}[?forzar=1]          termina y olvida la terminal
//   - GET    /api/terminales/{id}/salida[?cuanto=]    la salida recortada y sin secretos: el último comando
//     ("ultimo", por defecto), el último que falló ("fallo"), la pantalla ("pantalla") o los últimos N (1 a 10)
//   - GET    /api/terminales/{id}/destinos            {destinos}: las sesiones vivas de su mismo workspace a las que
//     se puede mandar su salida («Mandar a…»)
//   - POST   /api/terminales/{id}/mandar              {"destino","cuanto"}: manda la salida recortada y sin secretos
//     a esa sesión por el canal de avisos (prioridad normal, clave terminal:<id>); le llega con su siguiente mensaje
//   - POST   /api/terminales/{id}/imagen              cuerpo: la imagen (PNG, JPEG, GIF o WebP, hasta 20 MB). La guarda
//     en un archivo de la persona y responde {ruta}: la interfaz pega esa ruta en la terminal (ver app/pegados.go)
//   - GET    /api/tableros/{t}/tarjetas/{id}/interfaces  {interfaces}: lo que su navegador puede mostrar
//   - POST   /hooks/terminal/contexto                  contexto de un agente abierto a mano en una terminal
//     (lo piden `amnesia hook terminal` y el plugin de OpenCode; responde como un hook SessionStart)
//   - POST   /hooks/terminal/archivo                   {terminal, cwd, agente, ruta}: el plugin de OpenCode avisa de
//     que su agente va a escribir un archivo; la tarjeta cuyo worktree es la carpeta lo anota (lo que la madre ve
//     de sus hijas). Responde {anotado}.
func Registrar(mux *http.ServeMux, tr *app.Trabajo) {
	mux.HandleFunc("POST /hooks/terminal/contexto", func(w http.ResponseWriter, r *http.Request) {
		var p app.PeticionContextoTerminal
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&p); err != nil {
			responder(w, http.StatusBadRequest, map[string]string{"error": "cuerpo inválido"})
			return
		}
		responder(w, http.StatusOK, agente.SalidaHook{HookSpecificOutput: &agente.Especifica{
			HookEventName: "SessionStart", AdditionalContext: tr.ContextoTerminal(p),
		}})
	})
	mux.HandleFunc("POST /hooks/terminal/archivo", func(w http.ResponseWriter, r *http.Request) {
		var p app.PeticionArchivoTocado
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&p); err != nil {
			responder(w, http.StatusBadRequest, map[string]string{"error": "cuerpo inválido"})
			return
		}
		responder(w, http.StatusOK, map[string]bool{"anotado": tr.ArchivoTocadoEnTerminal(p)})
	})
	mux.HandleFunc("GET /api/tableros/{t}/tarjetas/{id}/interfaces", func(w http.ResponseWriter, r *http.Request) {
		is, err := tr.Interfaces(r.Context(), r.PathValue("t"), r.PathValue("id"))
		if err != nil {
			fallo(w, err)
			return
		}
		responder(w, http.StatusOK, map[string]any{"interfaces": is})
	})
	mux.HandleFunc("POST /api/tableros/{t}/tarjetas/{id}/shells", func(w http.ResponseWriter, r *http.Request) {
		info, err := tr.AbrirShell(r.PathValue("t"), r.PathValue("id"))
		if err != nil {
			fallo(w, err)
			return
		}
		responder(w, http.StatusCreated, info)
	})
	mux.HandleFunc("POST /api/terminales", func(w http.ResponseWriter, r *http.Request) {
		var p PeticionAislada
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&p); err != nil && !errors.Is(err, io.EOF) {
			responder(w, http.StatusBadRequest, map[string]string{"error": "cuerpo inválido"})
			return
		}
		var info pty.Info
		var err error
		switch {
		case p.GHLogin:
			info, err = tr.AbrirLoginGitHub(p.Workspace)
		case p.Asistente:
			info, err = tr.AbrirAsistente(p.Dir)
		case p.Agente != "":
			info, err = tr.AbrirAgenteSuelto(p.Dir, p.Shell, p.Agente)
		default:
			info, err = tr.AbrirShellAisladoCon(p.Dir, p.Shell)
		}
		if err != nil {
			fallo(w, err)
			return
		}
		responder(w, http.StatusCreated, info)
	})
	mux.HandleFunc("POST /api/terminales/{id}/imagen", func(w http.ResponseWriter, r *http.Request) {
		ruta, err := tr.GuardarImagenPegada(r.PathValue("id"), http.MaxBytesReader(w, r.Body, app.MaxImagenPegada+1))
		if err != nil {
			fallo(w, err)
			return
		}
		responder(w, http.StatusCreated, map[string]string{"ruta": ruta})
	})
	mux.HandleFunc("GET /api/terminales/perfiles", func(w http.ResponseWriter, r *http.Request) {
		responder(w, http.StatusOK, map[string]any{"shells": tr.Perfiles(), "asistente": tr.ConfigMCPAdmin != nil})
	})
	mux.HandleFunc("GET /api/terminales/{id}/salida", func(w http.ResponseWriter, r *http.Request) {
		cuanto, err := app.ParseCuanto(r.URL.Query().Get("cuanto"))
		if err != nil {
			responder(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		o, err := tr.SalidaTerminal(r.PathValue("id"), cuanto)
		if err != nil {
			fallo(w, err)
			return
		}
		responder(w, http.StatusOK, o)
	})
	mux.HandleFunc("GET /api/terminales/{id}/destinos", func(w http.ResponseWriter, r *http.Request) {
		ds, err := tr.DestinosDe(r.PathValue("id"))
		if err != nil {
			fallo(w, err)
			return
		}
		if ds == nil {
			ds = []app.Destino{}
		}
		responder(w, http.StatusOK, map[string]any{"destinos": ds})
	})
	mux.HandleFunc("POST /api/terminales/{id}/mandar", func(w http.ResponseWriter, r *http.Request) {
		var p PeticionMandar
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&p); err != nil || strings.TrimSpace(p.Destino) == "" {
			responder(w, http.StatusBadRequest, map[string]string{"error": "hace falta el destino"})
			return
		}
		cuanto, err := app.ParseCuanto(p.Cuanto)
		if err != nil {
			responder(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		m, err := tr.MandarSalida(r.PathValue("id"), p.Destino, cuanto)
		if err != nil {
			fallo(w, err)
			return
		}
		responder(w, http.StatusOK, m)
	})
	mux.HandleFunc("DELETE /api/terminales/{id}", func(w http.ResponseWriter, r *http.Request) {
		forzar := r.URL.Query().Get("forzar")
		if err := tr.CerrarTerminal(r.PathValue("id"), forzar == "1" || forzar == "true"); err != nil {
			fallo(w, err)
			return
		}
		responder(w, http.StatusOK, map[string]bool{"ok": true})
	})
}

func fallo(w http.ResponseWriter, err error) {
	codigo := http.StatusInternalServerError
	switch {
	case errors.Is(err, domain.ErrTarjetaNoExiste), errors.Is(err, app.ErrSinWorkspace), errors.Is(err, pty.ErrNoExiste),
		errors.Is(err, app.ErrDestinoNoValido), errors.Is(err, app.ErrSinGH):
		codigo = http.StatusNotFound
	case errors.Is(err, app.ErrSinWorktree), errors.Is(err, app.ErrTerminalOcupada), errors.Is(err, pty.ErrExiste),
		errors.Is(err, app.ErrTerminalSinWorkspace), errors.Is(err, app.ErrNadaQueMandar):
		codigo = http.StatusConflict
	case errors.Is(err, app.ErrDirInvalido), errors.Is(err, app.ErrShellDesconocida), errors.Is(err, app.ErrAgenteDesconocido),
		errors.Is(err, app.ErrImagenInvalida):
		codigo = http.StatusBadRequest
	case errors.Is(err, app.ErrImagenGrande):
		codigo = http.StatusRequestEntityTooLarge
	case errors.Is(err, app.ErrSinAsistente), errors.Is(err, app.ErrSinCanalMandar):
		codigo = http.StatusNotImplemented
	}
	responder(w, codigo, map[string]string{"error": err.Error()})
}

func responder(w http.ResponseWriter, codigo int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(codigo)
	_ = json.NewEncoder(w).Encode(v)
}
