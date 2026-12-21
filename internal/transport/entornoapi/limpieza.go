package entornoapi

import (
	"errors"
	"net/http"

	"github.com/antoniojosev/amnesia/internal/adapters/docker"
	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/entorno/limpieza"
)

// RegistrarLimpieza monta el ciclo de vida de los entornos y sus huérfanos:
//   - GET    /api/entornos/huerfanos        lo que sobra: carpetas de estado y proyectos de Compose que amnesia creó
//     (borrables) y las arenas anteriores (solo registro, no borrables)
//   - DELETE /api/entornos/huerfanos/{id}   borra un huérfano por id; solo lo que amnesia creó
//   - POST   /api/entornos/limpieza         hace un barrido ahora: apaga los entornos de tarjetas hechas o descartadas
//     y destruye los apagados a los N días
//
// Todas van detrás de proteger (Host local o permitido; los métodos que escriben
// exigen además un Origin propio si vienen de un navegador). Ninguna acepta una
// ruta ni un nombre en la petición: el id solo elige entre lo que amnesia ya
// reconoció, y lo que amnesia no creó responde 409 y no se toca.
func RegistrarLimpieza(mux *http.ServeMux, l *app.Limpieza) {
	mux.HandleFunc("GET /api/entornos/huerfanos", func(w http.ResponseWriter, r *http.Request) {
		responder(w, http.StatusOK, l.Huerfanos(r.Context()))
	})
	mux.HandleFunc("DELETE /api/entornos/huerfanos/{id}", func(w http.ResponseWriter, r *http.Request) {
		h, err := l.BorrarHuerfano(r.Context(), r.PathValue("id"))
		if err != nil {
			codigo := http.StatusInternalServerError
			switch {
			case errors.Is(err, app.ErrHuerfanoNoExiste):
				codigo = http.StatusNotFound
			case errors.Is(err, app.ErrHuerfanoNoBorrable):
				codigo = http.StatusConflict
			case errors.Is(err, app.ErrEntornosNoDisponibles), errors.Is(err, docker.ErrNoDisponible):
				codigo = http.StatusServiceUnavailable
			}
			responder(w, codigo, map[string]string{"error": err.Error()})
			return
		}
		responder(w, http.StatusOK, struct {
			Borrado limpieza.Huerfano `json:"borrado"`
		}{h})
	})
	mux.HandleFunc("POST /api/entornos/limpieza", func(w http.ResponseWriter, r *http.Request) {
		if !leerCuerpo(w, r, &struct{}{}, true) {
			return
		}
		responder(w, http.StatusOK, l.Barrer(r.Context()))
	})
}
