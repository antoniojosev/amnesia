// Package codigoapi expone la lectura del código de un workspace desde fuera de
// sus tarjetas (Terminal general, `amnesia ws …`):
//
//   - GET /api/workspaces/{ws}/codigo/buscar?q=&repo=&max=
//   - GET /api/workspaces/{ws}/codigo/archivo?repo=&ruta=
//   - GET /api/workspaces/{ws}/codigo/git?repo=&op=status|log|diff|ramas
//
// Solo lectura sobre el checkout de cada repo; nada de secretos. Lo que llega
// nunca se usa como comando: rutas por archivos.Raiz y operaciones de git de
// una lista fija. general_access decide si el asistente de la Terminal general
// puede usarlo (solo con full).
package codigoapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/archivos"
	"github.com/antoniojosev/amnesia/internal/entorno/manifiesto"
)

// Registrar monta las rutas.
func Registrar(mux *http.ServeMux, tr *app.Trabajo) {
	mux.HandleFunc("GET /api/workspaces/{ws}/codigo/buscar", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		max, _ := strconv.Atoi(q.Get("max"))
		res, err := tr.BuscarCodigo(r.PathValue("ws"), q.Get("repo"), q.Get("q"), max)
		if err != nil {
			fallar(w, err)
			return
		}
		responder(w, http.StatusOK, res)
	})
	mux.HandleFunc("GET /api/workspaces/{ws}/codigo/archivo", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		c, err := tr.LeerCodigo(r.PathValue("ws"), q.Get("repo"), q.Get("ruta"))
		if err != nil {
			fallar(w, err)
			return
		}
		responder(w, http.StatusOK, c)
	})
	mux.HandleFunc("GET /api/workspaces/{ws}/codigo/git", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		salida, err := tr.GitCodigo(r.Context(), r.PathValue("ws"), q.Get("repo"), q.Get("op"))
		if err != nil {
			fallar(w, err)
			return
		}
		responder(w, http.StatusOK, map[string]string{"salida": salida})
	})
}

func fallar(w http.ResponseWriter, err error) {
	codigo := http.StatusInternalServerError
	switch {
	case errors.Is(err, app.ErrSecreto):
		codigo = http.StatusForbidden
	case errors.Is(err, app.ErrSinWorkspace), errors.Is(err, manifiesto.ErrNoExiste), errors.Is(err, archivos.ErrNoExiste):
		codigo = http.StatusNotFound
	case errors.Is(err, archivos.ErrRutaInvalida), errors.Is(err, archivos.ErrConsulta), errors.Is(err, app.ErrDirInvalido),
		errors.Is(err, archivos.ErrEsDir), errors.Is(err, archivos.ErrGrande):
		codigo = http.StatusBadRequest
	}
	responder(w, codigo, map[string]string{"error": err.Error()})
}

func responder(w http.ResponseWriter, estado int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(estado)
	_ = json.NewEncoder(w).Encode(v)
}
