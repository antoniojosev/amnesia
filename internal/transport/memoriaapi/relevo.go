package memoriaapi

import (
	"errors"
	"net/http"

	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/pty"
	"github.com/antoniojosev/amnesia/internal/workspace"
)

// PeticionRelevo es el cuerpo, opcional, de las rutas que arman un relevo.
type PeticionRelevo struct {
	// Repo es el repo de la tarjeta que sigue; vacío = el de la tarjeta (o el único).
	Repo string `json:"repo,omitempty"`
}

// PeticionSeguir es el cuerpo, opcional, de las rutas «seguir».
type PeticionSeguir struct {
	// Agente es claude (por defecto) u opencode.
	Agente string `json:"agente,omitempty"`
	// Hoja es la hoja de relevo, tal vez editada por la persona; vacía = la del momento.
	Hoja   string `json:"hoja,omitempty"`
	Modelo string `json:"modelo,omitempty"`
	Repo   string `json:"repo,omitempty"`
}

// registrarRelevo monta las rutas del relevo. Van en el mux del daemon, detrás de
// proteger como el resto de la API:
//   - POST /api/hilos/{id}/relevo?workspace=            arma el relevo del hilo (id o nombre; sin workspace se busca en los cargados)
//   - POST /api/workspaces/{ws}/hilos/{id}/relevo       lo mismo, en ese workspace
//   - POST /api/tableros/{t}/tarjetas/{id}/relevo       arma el relevo de la tarjeta
//     Responden la hoja (≤ 40 líneas, secciones fijas) y dónde quedó el anexo, que vive en <home>/relevos.
//   - POST /api/workspaces/{ws}/hilos/{id}/seguir       {agente?, hoja?, modelo?} lanza el agente (claude u opencode) en la carpeta del hilo con la hoja como contexto de inicio
//   - POST /api/tableros/{t}/tarjetas/{id}/seguir       {agente?, hoja?, modelo?, repo?} lo mismo en el worktree de la tarjeta
func registrarRelevo(mux *http.ServeMux, tr *app.Trabajo, persona string) {
	armar := func(w http.ResponseWriter, r *http.Request, p app.PeticionRelevo) {
		var cuerpo PeticionRelevo
		if !leer(w, r, &cuerpo, false) {
			return
		}
		if p.Repo == "" {
			p.Repo = cuerpo.Repo
		}
		res, err := tr.ArmarRelevo(r.Context(), p)
		if err != nil {
			responderErrorRelevo(w, err)
			return
		}
		responder(w, http.StatusOK, res)
	}
	seguir := func(w http.ResponseWriter, r *http.Request, p app.PeticionRelevo) {
		var cuerpo PeticionSeguir
		if !leer(w, r, &cuerpo, false) {
			return
		}
		if p.Repo == "" {
			p.Repo = cuerpo.Repo
		}
		res, err := tr.SeguirCon(r.Context(), app.PeticionSeguir{
			Relevo: p, Agente: cuerpo.Agente, Hoja: cuerpo.Hoja, Modelo: cuerpo.Modelo, Autor: autor(r, persona),
		})
		if err != nil {
			responderErrorRelevo(w, err)
			return
		}
		responder(w, http.StatusCreated, res)
	}
	mux.HandleFunc("POST /api/hilos/{id}/relevo", func(w http.ResponseWriter, r *http.Request) {
		armar(w, r, app.PeticionRelevo{Workspace: r.URL.Query().Get("workspace"), Hilo: r.PathValue("id")})
	})
	mux.HandleFunc("POST /api/workspaces/{ws}/hilos/{id}/relevo", func(w http.ResponseWriter, r *http.Request) {
		armar(w, r, app.PeticionRelevo{Workspace: r.PathValue("ws"), Hilo: r.PathValue("id")})
	})
	mux.HandleFunc("POST /api/workspaces/{ws}/hilos/{id}/seguir", func(w http.ResponseWriter, r *http.Request) {
		seguir(w, r, app.PeticionRelevo{Workspace: r.PathValue("ws"), Hilo: r.PathValue("id")})
	})
	mux.HandleFunc("POST /api/tableros/{t}/tarjetas/{id}/relevo", func(w http.ResponseWriter, r *http.Request) {
		armar(w, r, app.PeticionRelevo{Tablero: r.PathValue("t"), Tarjeta: r.PathValue("id")})
	})
	mux.HandleFunc("POST /api/tableros/{t}/tarjetas/{id}/seguir", func(w http.ResponseWriter, r *http.Request) {
		seguir(w, r, app.PeticionRelevo{Tablero: r.PathValue("t"), Tarjeta: r.PathValue("id")})
	})
}

// responderErrorRelevo traduce los errores propios del relevo y deja el resto a
// responderError.
func responderErrorRelevo(w http.ResponseWriter, err error) {
	codigo := 0
	switch {
	case errors.Is(err, app.ErrSinWorkspace):
		codigo = http.StatusNotFound
	case errors.Is(err, app.ErrHojaInvalida), errors.Is(err, app.ErrPeticionSesion), errors.Is(err, app.ErrDirInvalido), errors.Is(err, workspace.ErrInvalido):
		codigo = http.StatusBadRequest
	case errors.Is(err, app.ErrAgenteNoDisponible):
		codigo = http.StatusUnprocessableEntity
	case errors.Is(err, app.ErrTerminalDeOtra), errors.Is(err, pty.ErrExiste):
		codigo = http.StatusConflict
	case errors.Is(err, app.ErrRelevoSinCarpeta):
		codigo = http.StatusServiceUnavailable
	}
	if codigo == 0 {
		responderError(w, err)
		return
	}
	responder(w, codigo, map[string]string{"error": err.Error()})
}
