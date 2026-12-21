// Package integracionesapi expone qué herramientas externas (pm, Docker,
// trapline, kip, Caddy, systemd) hay en este host y cómo está configurada su
// integración.
package integracionesapi

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/antoniojosev/amnesia/internal/integraciones"
)

// Registrar monta:
//   - GET /api/integraciones                   detección y configuración del daemon
//   - GET /api/integraciones?workspace=<nombre> la configuración efectiva de ese workspace
//   - &refrescar=1                             sondea de nuevo en vez de usar la detección reciente
//
// Como toda la API vive detrás de proteger (Host local o permitido): esta ruta
// no abre ninguna excepción. Solo lee, y nunca devuelve el texto de un
// comando configurado (puede llevar credenciales): solo el nombre del programa.
func Registrar(mux *http.ServeMux, s *integraciones.Servicio) {
	mux.HandleFunc("GET /api/integraciones", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		res, err := s.Respuesta(r.Context(), q.Get("workspace"), q.Get("refrescar") == "1")
		if err != nil {
			codigo := http.StatusInternalServerError
			if errors.Is(err, integraciones.ErrWorkspaceDesconocido) {
				codigo = http.StatusNotFound
			}
			responder(w, codigo, map[string]string{"error": err.Error()})
			return
		}
		responder(w, http.StatusOK, res)
	})
}

func responder(w http.ResponseWriter, codigo int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(codigo)
	_ = json.NewEncoder(w).Encode(v)
}
