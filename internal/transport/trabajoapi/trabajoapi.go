// Package trabajoapi expone "Trabajar una tarjeta" y el estado vivo de las sesiones.
package trabajoapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/coder/websocket"

	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/transport/termws"
	"github.com/antoniojosev/amnesia/internal/workspace"
)

// PeticionTrabajar es el cuerpo de POST .../trabajar.
type PeticionTrabajar struct {
	Repo   string `json:"repo,omitempty"`
	Base   string `json:"base,omitempty"`
	Rama   string `json:"rama,omitempty"` // nombre completo manual: gana sobre tipo
	Tipo   string `json:"tipo,omitempty"` // feature, fix, chore, refactor, docs, test
	Slug   string `json:"slug,omitempty"` // kebab ascii ≤ 48; sustituye al título en el slug
	Modelo string `json:"modelo,omitempty"`
}

// WorkspaceDTO es lo que la interfaz sabe de un workspace: nunca rutas de
// credenciales ni variables, solo si usa la identidad propia del host.
type WorkspaceDTO struct {
	Nombre          string   `json:"nombre"`
	Host            string   `json:"host"`
	Raiz            string   `json:"raiz"`
	Repos           []string `json:"repos"`
	Contexto        []string `json:"contexto"`
	Tablero         string   `json:"tablero"`
	Prefijo         string   `json:"prefijo"`
	IdentidadPropia bool     `json:"identidad_propia"`
	// Avisos: repo → workspace.RepoSinGit o RepoSinCommits (se trabaja sin worktree).
	Avisos map[string]string `json:"avisos,omitempty"`
	// CarpetaContexto es la carpeta que heredan sus sesiones (vacía = ninguna).
	CarpetaContexto   string `json:"carpeta_contexto,omitempty"`
	MemoriaCompartida bool   `json:"memoria_compartida,omitempty"`
	// ContextoPerdido: la carpeta configurada ya no existe (no se hereda).
	ContextoPerdido bool `json:"contexto_perdido,omitempty"`
	// EntornoShell es el modo de entorno.shell (heredar, lista o nada).
	EntornoShell string `json:"entorno_shell,omitempty"`
	// ProblemaShell: por qué sus terminales y agentes no reciben el entorno de la
	// shell de la persona (vacío = lo reciben o no lo piden).
	ProblemaShell string `json:"problema_shell,omitempty"`
	// AccesoGeneral es su general_access efectivo (el suyo, el del host o full):
	// lo que el asistente de la Terminal general puede hacer en él.
	AccesoGeneral string `json:"general_access,omitempty"`
	// Puertos es su rango reservable [desde, hasta] (ausente = sin rango propio).
	// Los entornos de una misma máquina comparten el loopback: la interfaz avisa
	// si dos rangos se pisan.
	Puertos *[2]int `json:"puertos,omitempty"`
}

// Registrar monta:
//   - POST /api/tableros/{t}/tarjetas/{id}/trabajar
//   - POST /api/tableros/{t}/tarjetas/{id}/repo  mover la tarjeta a otro repo (mover.go)
//   - POST /api/tableros/{t}/tarjetas/{id}/integrar[/relevo]  integrar una subtarea en su madre (integrar.go)
//   - GET  /api/workspaces                (los de este host, sin credenciales)
//   - GET/POST /api/sesiones, POST /api/sesiones/{id}/retomar (sesiones con o sin tarjeta; ver sesiones.go)
//   - GET  /api/sesiones/ws               (cambios de estado en vivo; primero un snapshot)
func Registrar(mux *http.ServeMux, tr *app.Trabajo, persona string) {
	mux.HandleFunc("POST /api/tableros/{t}/tarjetas/{id}/trabajar", func(w http.ResponseWriter, r *http.Request) {
		var p PeticionTrabajar
		if r.ContentLength != 0 {
			if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&p); err != nil {
				responder(w, http.StatusBadRequest, map[string]string{"error": "cuerpo inválido"})
				return
			}
		}
		res, err := tr.Trabajar(r.Context(), app.PeticionTrabajo{
			Tablero: r.PathValue("t"), Tarjeta: r.PathValue("id"), Repo: p.Repo, Base: p.Base, Rama: p.Rama, Tipo: p.Tipo, Slug: p.Slug, Modelo: p.Modelo,
			Autor: autor(r, persona),
		})
		if err != nil {
			codigo := http.StatusInternalServerError
			switch {
			case errors.Is(err, domain.ErrTarjetaNoExiste), errors.Is(err, app.ErrSinWorkspace):
				codigo = http.StatusNotFound
			case strings.Contains(err.Error(), "indica el repo"), errors.Is(err, workspace.ErrInvalido):
				codigo = http.StatusBadRequest
			}
			responder(w, codigo, map[string]string{"error": err.Error()})
			return
		}
		responder(w, http.StatusOK, res)
	})
	mux.HandleFunc("GET /api/workspaces", func(w http.ResponseWriter, r *http.Request) {
		wss := tr.Workspaces()
		out := make([]WorkspaceDTO, 0, len(wss))
		for _, ws := range wss {
			d := dtoWorkspace(ws)
			d.AccesoGeneral = tr.NivelGeneral(ws)
			out = append(out, d)
		}
		responder(w, http.StatusOK, out)
	})
	registrarSesiones(mux, tr, persona)
	registrarEjecutar(mux, tr)
	registrarIntegrar(mux, tr, persona)
	registrarMover(mux, tr, persona)
	mux.HandleFunc("GET /api/sesiones/ws", func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{OriginPatterns: termws.OrigenesPermitidos, CompressionMode: websocket.CompressionDisabled})
		if err != nil {
			return
		}
		ctx := conn.CloseRead(r.Context())
		cambios, cancelar := tr.Sesiones.Suscribir()
		defer cancelar()
		enviar := func(v any) error {
			b, _ := json.Marshal(v)
			wctx, c := context.WithTimeout(ctx, 5*time.Second)
			defer c()
			return conn.Write(wctx, websocket.MessageText, b)
		}
		if enviar(map[string]any{"tipo": "snapshot", "sesiones": tr.Sesiones.Listar()}) != nil {
			return
		}
		for {
			select {
			case <-ctx.Done():
				conn.Close(websocket.StatusNormalClosure, "")
				return
			case c, ok := <-cambios:
				if !ok {
					return
				}
				if enviar(map[string]any{"tipo": "cambio", "cambio": c}) != nil {
					return
				}
			}
		}
	})
}

func autor(r *http.Request, persona string) domain.Autor {
	if v := r.Header.Get("X-Amnesia-Autor"); strings.HasPrefix(v, "persona:") {
		return domain.Autor{Tipo: domain.AutorPersona, ID: strings.TrimPrefix(v, "persona:")}
	}
	return domain.Autor{Tipo: domain.AutorPersona, ID: persona}
}

func responder(w http.ResponseWriter, codigo int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(codigo)
	_ = json.NewEncoder(w).Encode(v)
}
