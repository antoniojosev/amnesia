package memoriaapi

import (
	"errors"
	"net/http"

	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/pty"
	"github.com/antoniojosev/amnesia/internal/workspace"
)

// PeticionAbrirHilo es el cuerpo de POST /api/workspaces/{ws}/hilos/abrir.
type PeticionAbrirHilo struct {
	// Repo es uno de los repos del workspace; vacío = la raíz del workspace.
	Repo string `json:"repo"`
	// Agente: claude (por defecto) | opencode | shell.
	Agente string `json:"agente"`
	// Rama: "" (la actual del repo) | "propia" (rama y worktree nuevos).
	Rama string `json:"rama"`
	// Nombre del hilo; vacío = lo pone el primer mensaje.
	Nombre string `json:"nombre,omitempty"`
	// Mensaje es el primer mensaje al agente (no con shell).
	Mensaje string `json:"mensaje,omitempty"`
	Modelo  string `json:"modelo,omitempty"`
}

// RespuestaRamaHilo es lo que devuelve POST …/hilos/{id}/rama.
type RespuestaRamaHilo struct {
	Hilo   app.HiloVista `json:"hilo"`
	Avisos []string      `json:"avisos,omitempty"`
}

// registrarHilosEntidad monta las rutas del hilo como entidad (interfaz v2).
// Van en el mux del daemon, detrás de proteger como el resto de la API:
//   - GET  /api/workspaces/{ws}/hilos/{id}            el hilo (id, clave o nombre) con sesiones_lista
//   - POST /api/workspaces/{ws}/hilos/abrir           {repo, agente, rama, nombre?, mensaje?, modelo?} → 201 {hilo, terminal, sesion?, avisos?}
//   - POST /api/workspaces/{ws}/hilos/{id}/confirmar  lo da por cerrado → el hilo
//   - POST /api/workspaces/{ws}/hilos/{id}/reabrir    lo vuelve a abrir → el hilo
//   - POST /api/workspaces/{ws}/hilos/{id}/rama       {} rama y worktree propios → {hilo, avisos?}
func registrarHilosEntidad(mux *http.ServeMux, tr *app.Trabajo, persona string) {
	mux.HandleFunc("GET /api/workspaces/{ws}/hilos/{id}", func(w http.ResponseWriter, r *http.Request) {
		d, err := tr.DetalleHilo(r.Context(), r.PathValue("ws"), r.PathValue("id"))
		if err != nil {
			responderErrorHilo(w, err)
			return
		}
		responder(w, http.StatusOK, d)
	})
	mux.HandleFunc("POST /api/workspaces/{ws}/hilos/abrir", func(w http.ResponseWriter, r *http.Request) {
		var p PeticionAbrirHilo
		if !leer(w, r, &p, false) {
			return
		}
		res, err := tr.AbrirHilo(r.Context(), app.PeticionAbrirHilo{
			Workspace: r.PathValue("ws"), Repo: p.Repo, Agente: p.Agente, Rama: p.Rama,
			Nombre: p.Nombre, Mensaje: p.Mensaje, Modelo: p.Modelo, Autor: autor(r, persona),
		})
		if err != nil {
			responderErrorHilo(w, err)
			return
		}
		responder(w, http.StatusCreated, res)
	})
	mux.HandleFunc("POST /api/workspaces/{ws}/hilos/{id}/confirmar", func(w http.ResponseWriter, r *http.Request) {
		v, err := tr.ConfirmarHilo(r.Context(), r.PathValue("ws"), r.PathValue("id"))
		if err != nil {
			responderErrorHilo(w, err)
			return
		}
		responder(w, http.StatusOK, v)
	})
	mux.HandleFunc("POST /api/workspaces/{ws}/hilos/{id}/reabrir", func(w http.ResponseWriter, r *http.Request) {
		v, err := tr.ReabrirHilo(r.Context(), r.PathValue("ws"), r.PathValue("id"))
		if err != nil {
			responderErrorHilo(w, err)
			return
		}
		responder(w, http.StatusOK, v)
	})
	mux.HandleFunc("POST /api/workspaces/{ws}/hilos/{id}/rama", func(w http.ResponseWriter, r *http.Request) {
		var vacio struct{}
		if !leer(w, r, &vacio, false) {
			return
		}
		v, avisos, err := tr.RamaPropiaHilo(r.Context(), r.PathValue("ws"), r.PathValue("id"))
		if err != nil {
			responderErrorHilo(w, err)
			return
		}
		responder(w, http.StatusOK, RespuestaRamaHilo{Hilo: v, Avisos: avisos})
	})
}

// responderErrorHilo traduce los errores de abrir y cambiar un hilo y deja el
// resto a responderError.
func responderErrorHilo(w http.ResponseWriter, err error) {
	codigo := 0
	switch {
	case errors.Is(err, app.ErrPeticionSesion), errors.Is(err, app.ErrDirInvalido), errors.Is(err, workspace.ErrInvalido):
		codigo = http.StatusBadRequest
	case errors.Is(err, app.ErrAgenteNoDisponible):
		codigo = http.StatusUnprocessableEntity
	case errors.Is(err, app.ErrHiloConRama), errors.Is(err, app.ErrTerminalDeOtra), errors.Is(err, pty.ErrExiste),
		errors.Is(err, workspace.ErrDuplicado):
		codigo = http.StatusConflict
	case errors.Is(err, app.ErrNoImplementado):
		codigo = http.StatusNotImplemented
	case errors.Is(err, app.ErrRelevoSinCarpeta):
		codigo = http.StatusServiceUnavailable
	}
	if codigo == 0 {
		responderError(w, err)
		return
	}
	responder(w, codigo, map[string]string{"error": err.Error()})
}
