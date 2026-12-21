package trabajoapi

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"

	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/memoria"
	"github.com/antoniojosev/amnesia/internal/pty"
	"github.com/antoniojosev/amnesia/internal/workspace"
)

// PeticionSesion es el cuerpo de POST /api/sesiones. Solo workspace es obligatorio.
type PeticionSesion struct {
	Workspace string `json:"workspace"`
	Repo      string `json:"repo,omitempty"`
	Dir       string `json:"dir,omitempty"`
	Hilo      string `json:"hilo,omitempty"`
	Tablero   string `json:"tablero,omitempty"`
	Tarjeta   string `json:"tarjeta,omitempty"`
	Modelo    string `json:"modelo,omitempty"`
}

// PeticionRetomar es el cuerpo, opcional, de POST /api/sesiones/{id}/retomar.
type PeticionRetomar struct {
	Modelo string `json:"modelo,omitempty"`
}

// registrarSesiones monta las rutas de sesiones propias del workspace (con o
// sin tarjeta). Van en el mux del daemon, detrás de proteger como todo lo demás:
//   - POST /api/sesiones                  lanza claude en una terminal nueva
//   - POST /api/sesiones/{id}/retomar     claude --resume de esa sesión
//   - GET  /api/sesiones?workspace&repo&hilo&tarjeta&estado&vivas=1&limite
//     lista las sesiones en curso (las que te necesitan primero) y luego el
//     historial de la memoria como «terminada». Con vivas=1 solo las del registro
//     vivo de este daemon. Cada fila conserva los campos de agente.Sesion
//     (agente, worktree, desde, estado…) y añade los de la sesión y «viva».
//   - GET  /api/sesiones/{id}/turnos      la conversación: un objeto por turno
//     (n, ts, prompt, respuesta y archivos tocados), en orden
//   - GET  /api/sesiones/{id}/transcript  el transcript crudo (.jsonl, aunque la
//     copia ya esté comprimida); 404 si la sesión no tiene copia
func registrarSesiones(mux *http.ServeMux, tr *app.Trabajo, persona string) {
	mux.HandleFunc("POST /api/sesiones", func(w http.ResponseWriter, r *http.Request) {
		var p PeticionSesion
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&p); err != nil {
			responder(w, http.StatusBadRequest, map[string]string{"error": "cuerpo inválido"})
			return
		}
		res, err := tr.NuevaSesion(r.Context(), app.PeticionSesion{
			Workspace: p.Workspace, Repo: p.Repo, Dir: p.Dir, Hilo: p.Hilo, Tablero: p.Tablero, Tarjeta: p.Tarjeta,
			Modelo: p.Modelo, Autor: autor(r, persona),
		})
		if err != nil {
			responderErrorSesion(w, err)
			return
		}
		responder(w, http.StatusCreated, res)
	})
	mux.HandleFunc("POST /api/sesiones/{id}/retomar", func(w http.ResponseWriter, r *http.Request) {
		var p PeticionRetomar
		if r.ContentLength != 0 {
			if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&p); err != nil {
				responder(w, http.StatusBadRequest, map[string]string{"error": "cuerpo inválido"})
				return
			}
		}
		res, err := tr.Retomar(r.Context(), r.PathValue("id"), p.Modelo, autor(r, persona))
		if err != nil {
			responderErrorSesion(w, err)
			return
		}
		responder(w, http.StatusOK, res)
	})
	mux.HandleFunc("GET /api/sesiones", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		limite, _ := strconv.Atoi(q.Get("limite"))
		out, err := tr.ListarSesiones(r.Context(), app.FiltroSesiones{
			Workspace: q.Get("workspace"), Repo: q.Get("repo"), Hilo: q.Get("hilo"), Tarjeta: q.Get("tarjeta"),
			Estado: q.Get("estado"), SoloVivas: q.Get("vivas") == "1" || q.Get("vivas") == "true", Limite: limite,
		})
		if err != nil {
			responder(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		responder(w, http.StatusOK, out)
	})
	mux.HandleFunc("GET /api/sesiones/{id}/turnos", func(w http.ResponseWriter, r *http.Request) {
		turnos, err := tr.TurnosDeSesion(r.Context(), r.PathValue("id"))
		if err != nil {
			responderErrorSesion(w, err)
			return
		}
		if turnos == nil {
			turnos = []domain.Turno{}
		}
		responder(w, http.StatusOK, turnos)
	})
	mux.HandleFunc("GET /api/sesiones/{id}/transcript", func(w http.ResponseWriter, r *http.Request) {
		lector, err := tr.TranscriptDeSesion(r.Context(), r.PathValue("id"))
		if err != nil {
			responderErrorSesion(w, err)
			return
		}
		defer lector.Close()
		w.Header().Set("Content-Type", "application/x-ndjson; charset=utf-8")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = io.Copy(w, lector)
	})
}

func responderErrorSesion(w http.ResponseWriter, err error) {
	codigo := http.StatusInternalServerError
	switch {
	case errors.Is(err, app.ErrWorkspaceDesconocido), errors.Is(err, app.ErrSesionNoExiste), errors.Is(err, domain.ErrTarjetaNoExiste),
		errors.Is(err, memoria.ErrSinTranscript):
		codigo = http.StatusNotFound
	case errors.Is(err, app.ErrPeticionSesion), errors.Is(err, app.ErrDirInvalido), errors.Is(err, workspace.ErrInvalido):
		codigo = http.StatusBadRequest
	case errors.Is(err, app.ErrSesionNoRetomable), errors.Is(err, app.ErrTerminalDeOtra), errors.Is(err, pty.ErrExiste):
		codigo = http.StatusConflict
	case errors.Is(err, app.ErrSinMemoria):
		codigo = http.StatusServiceUnavailable
	}
	responder(w, codigo, map[string]string{"error": err.Error()})
}
