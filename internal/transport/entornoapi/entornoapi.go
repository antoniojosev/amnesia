// Package entornoapi expone el entorno de una tarjeta: lo que tiene corriendo,
// lo haya lanzado amnesia o la persona en su terminal.
package entornoapi

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/hub"
)

// Registrar monta:
//   - GET /api/tarjetas/{tablero}/{id}/entorno           domain.Entorno con los miembros observados ahora
//   - GET /api/tableros/{t}/tarjetas/{id}/entorno        la misma respuesta, con la forma de ruta del resto de la API de tarjetas
//
// Como toda la API, vive detrás de proteger (Host local o permitido): el daemon
// monta el mux entero tras él, y esta ruta no abre ninguna excepción. Solo
// lee: no lanza ni para nada.
func Registrar(mux *http.ServeMux, tr *app.Trabajo) {
	h := func(tablero, id func(*http.Request) string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			en, err := tr.EntornoTarjeta(r.Context(), tablero(r), id(r))
			if err != nil {
				codigo := http.StatusInternalServerError
				if errors.Is(err, domain.ErrTarjetaNoExiste) || errors.Is(err, hub.ErrTableroNoExiste) {
					codigo = http.StatusNotFound
				}
				responder(w, codigo, map[string]string{"error": err.Error()})
				return
			}
			responder(w, http.StatusOK, en)
		}
	}
	mux.HandleFunc("GET /api/tarjetas/{tablero}/{id}/entorno", h(
		func(r *http.Request) string { return r.PathValue("tablero") },
		func(r *http.Request) string { return r.PathValue("id") }))
	mux.HandleFunc("GET /api/tableros/{t}/tarjetas/{id}/entorno", h(
		func(r *http.Request) string { return r.PathValue("t") },
		func(r *http.Request) string { return r.PathValue("id") }))
}

func responder(w http.ResponseWriter, codigo int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(codigo)
	_ = json.NewEncoder(w).Encode(v)
}
