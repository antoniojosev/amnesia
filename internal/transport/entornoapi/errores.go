package entornoapi

import (
	"context"
	"errors"
	"net/http"

	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/hub"
)

// RegistrarErrores monta la herramienta de errores del entorno de una tarjeta
// (E3.1), con la forma de ruta de /api/tarjetas/… y la de /api/tableros/…/tarjetas/…:
//   - GET    …/entorno/errores   estado de la herramienta (trapline o el comando del workspace) y, si el entorno
//     ya tiene proyecto, su DSN, el resumen de errores sin resolver y el enlace al panel
//   - POST   …/entorno/errores   asegura el proyecto del entorno (idempotente) y responde como GET
//   - DELETE …/entorno/errores   borra el proyecto en la herramienta
//
// Como toda la API, viven detrás de proteger: Host local o permitido y, en POST y
// DELETE, Origin propio; no abren ninguna excepción. La petición no aporta texto a
// ningún comando: qué herramienta atiende y cómo se lanza sale de la configuración
// del workspace. Que no haya herramienta configurada o que trapline no esté
// instalado es una respuesta 200 con `disponible: false`, el motivo y cómo
// arreglarlo, no un error; solo falla (502) lo que la herramienta no pudo hacer.
func RegistrarErrores(mux *http.ServeMux, s *app.ErroresEntorno) {
	for _, base := range []struct {
		prefijo, tablero string
	}{
		{"/api/tarjetas/{tablero}/{id}/entorno/errores", "tablero"},
		{"/api/tableros/{t}/tarjetas/{id}/entorno/errores", "t"},
	} {
		campo := base.tablero
		ids := func(r *http.Request) (string, string) { return r.PathValue(campo), r.PathValue("id") }

		mux.HandleFunc("GET "+base.prefijo, func(w http.ResponseWriter, r *http.Request) {
			tab, id := ids(r)
			res, err := s.Estado(r.Context(), tab, id)
			respuestaErrores(w, res, err)
		})
		mux.HandleFunc("POST "+base.prefijo, func(w http.ResponseWriter, r *http.Request) {
			if !leerCuerpo(w, r, &struct{}{}, true) {
				return
			}
			tab, id := ids(r)
			res, err := s.Crear(r.Context(), tab, id)
			respuestaErrores(w, res, err)
		})
		mux.HandleFunc("DELETE "+base.prefijo, func(w http.ResponseWriter, r *http.Request) {
			tab, id := ids(r)
			res, err := s.Borrar(r.Context(), tab, id)
			respuestaErrores(w, res, err)
		})
	}
}

func respuestaErrores(w http.ResponseWriter, res app.RespuestaErrores, err error) {
	if err != nil {
		cuerpo := map[string]any{"error": err.Error()}
		if errors.Is(err, app.ErrErroresNoDisponible) {
			// La respuesta lleva el motivo y la ayuda para que la UI las muestre.
			cuerpo["configurado"], cuerpo["disponible"], cuerpo["proveedor"] = res.Configurado, res.Disponible, res.Proveedor
			if res.Ayuda != "" {
				cuerpo["ayuda"] = res.Ayuda
			}
		}
		responder(w, codigoErrores(err), cuerpo)
		return
	}
	responder(w, http.StatusOK, res)
}

// codigoErrores traduce los errores de la herramienta de errores a códigos HTTP.
// Lo que no existe es 404; lo que la herramienta no pudo atender, 502 (o 504 si
// se agotó el plazo); herramienta configurada pero no usable, 503.
func codigoErrores(err error) int {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return http.StatusGatewayTimeout
	case errors.Is(err, domain.ErrTarjetaNoExiste), errors.Is(err, hub.ErrTableroNoExiste),
		errors.Is(err, app.ErrSinWorkspace), errors.Is(err, app.ErrErroresSinProyecto):
		return http.StatusNotFound
	case errors.Is(err, app.ErrEntornoPeticion):
		return http.StatusBadRequest
	case errors.Is(err, app.ErrErroresNoDisponible):
		return http.StatusServiceUnavailable
	case errors.Is(err, app.ErrErroresProveedor):
		return http.StatusBadGateway
	}
	return http.StatusInternalServerError
}
