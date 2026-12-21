package entornoapi

import (
	"errors"
	"net/http"

	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/hub"
)

// RegistrarRed monta la exposición del entorno de una tarjeta en la red local
// (E3.4), con la forma de ruta de /api/tarjetas/… y la de /api/tableros/…/tarjetas/…:
//   - GET    …/entorno/red         si está expuesto y dónde; con la URL con el token de un uso mientras no se gaste
//   - POST   …/entorno/red         expone la app del entorno (solo con permitir_red) y deja un token nuevo; con la
//     exposición ya activa renueva el token
//   - DELETE …/entorno/red         retira la exposición (idempotente)
//   - GET    …/entorno/red/qr.png  el QR, en PNG, de la URL con el token (410 si el token ya se gastó o caducó)
//
// Como toda la API, vive detrás de proteger: Host local o permitido y, en POST y
// DELETE, Origin propio; no abre ninguna excepción. Lo que se expone no es la
// API: es un listener aparte en la IP de la red local que solo hace de proxy
// hacia la app del entorno (ver entorno/lan). La petición no aporta puertos ni
// direcciones. Sin permitir_red, POST responde 403 con cómo activarlo.
func RegistrarRed(mux *http.ServeMux, s *app.RedEntorno) {
	for _, base := range []struct {
		prefijo, tablero string
	}{
		{"/api/tarjetas/{tablero}/{id}/entorno/red", "tablero"},
		{"/api/tableros/{t}/tarjetas/{id}/entorno/red", "t"},
	} {
		campo := base.tablero
		ids := func(r *http.Request) (string, string) { return r.PathValue(campo), r.PathValue("id") }
		// ruta de la API de esa tarjeta, con la forma con la que se pidió.
		rutaQR := func(r *http.Request) string {
			tab, id := ids(r)
			if campo == "t" {
				return "/api/tableros/" + tab + "/tarjetas/" + id + "/entorno/red/qr.png"
			}
			return "/api/tarjetas/" + tab + "/" + id + "/entorno/red/qr.png"
		}

		mux.HandleFunc("GET "+base.prefijo, func(w http.ResponseWriter, r *http.Request) {
			tab, id := ids(r)
			res, err := s.Estado(r.Context(), tab, id)
			respuestaRed(w, res, err, rutaQR(r))
		})
		mux.HandleFunc("POST "+base.prefijo, func(w http.ResponseWriter, r *http.Request) {
			if !leerCuerpo(w, r, &struct{}{}, true) {
				return
			}
			tab, id := ids(r)
			res, err := s.Exponer(r.Context(), tab, id)
			respuestaRed(w, res, err, rutaQR(r))
		})
		mux.HandleFunc("DELETE "+base.prefijo, func(w http.ResponseWriter, r *http.Request) {
			tab, id := ids(r)
			res, err := s.Retirar(r.Context(), tab, id)
			respuestaRed(w, res, err, rutaQR(r))
		})
		mux.HandleFunc("GET "+base.prefijo+"/qr.png", func(w http.ResponseWriter, r *http.Request) {
			tab, id := ids(r)
			png, err := s.QR(r.Context(), tab, id)
			if err != nil {
				responder(w, codigoRed(err), map[string]string{"error": err.Error()})
				return
			}
			w.Header().Set("Content-Type", "image/png")
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("X-Content-Type-Options", "nosniff")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(png)
		})
	}
}

func respuestaRed(w http.ResponseWriter, res app.RespuestaRed, err error, qr string) {
	if err != nil {
		cuerpo := map[string]any{"error": err.Error(), "permitida": res.Permitida}
		if res.Motivo != "" {
			cuerpo["motivo"] = res.Motivo
		}
		if res.Ayuda != "" {
			cuerpo["ayuda"] = res.Ayuda
		}
		responder(w, codigoRed(err), cuerpo)
		return
	}
	if res.URL != "" {
		res.QR = qr
	}
	responder(w, http.StatusOK, res)
}

// codigoRed traduce los errores de la exposición en red local a códigos HTTP:
// sin permitir_red es 403, sin app que exponer 409, el token gastado 410 y lo
// que el host no puede dar (sin IP de red local), 503.
func codigoRed(err error) int {
	switch {
	case errors.Is(err, domain.ErrTarjetaNoExiste), errors.Is(err, hub.ErrTableroNoExiste),
		errors.Is(err, app.ErrSinWorkspace), errors.Is(err, app.ErrRedNoActiva):
		return http.StatusNotFound
	case errors.Is(err, app.ErrRedNoPermitida):
		return http.StatusForbidden
	case errors.Is(err, app.ErrRedSinApp):
		return http.StatusConflict
	case errors.Is(err, app.ErrRedTokenUsado):
		return http.StatusGone
	case errors.Is(err, app.ErrRedNoDisponible):
		return http.StatusServiceUnavailable
	}
	return http.StatusInternalServerError
}
