package entornoapi

import (
	"errors"
	"io"
	"net/http"

	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/entorno/correo"
	"github.com/antoniojosev/amnesia/internal/hub"
)

// RegistrarCorreo monta el atrapa-correos del entorno de una tarjeta (E3.5), con
// la forma de ruta de /api/tarjetas/… y la de /api/tableros/…/tarjetas/…:
//   - GET    …/entorno/correo               si hay atrapa-correos, dónde envía su correo la app
//     (SMTP_HOST y SMTP_PORT) y, sin Docker, por qué no se puede
//   - POST   …/entorno/correo               lo arranca (idempotente; sin Docker, 503 con el motivo)
//   - DELETE …/entorno/correo               lo quita, con los correos que guardó (idempotente)
//   - GET    …/entorno/correo/api/v1/{ruta} la bandeja: proxy a la API de Mailpit (messages,
//     message/{id}, message/{id}/raw, search…)
//   - DELETE …/entorno/correo/api/v1/{ruta} vaciar la bandeja o la búsqueda (messages, search)
//
// Como toda la API, vive detrás de proteger: Host local o permitido y, en POST y
// DELETE, Origin propio; no abre ninguna excepción. El proxy de la bandeja solo
// pasa las peticiones de una lista cerrada (ver entorno/correo): nada que haga
// salir un correo del equipo. Lo que sirve es contenido de correos ajenos, así
// que va con CSP «sandbox», nosniff y, para el original y las partes, como
// descarga: un correo con HTML o un adjunto SVG no ejecuta nada en el origen de amnesia.
func RegistrarCorreo(mux *http.ServeMux, s *app.CorreoEntorno) {
	for _, base := range []struct {
		prefijo, tablero string
	}{
		{"/api/tarjetas/{tablero}/{id}/entorno/correo", "tablero"},
		{"/api/tableros/{t}/tarjetas/{id}/entorno/correo", "t"},
	} {
		campo := base.tablero
		ids := func(r *http.Request) (string, string) { return r.PathValue(campo), r.PathValue("id") }
		// ruta de la API de esa tarjeta, con la forma con la que se pidió.
		rutaAPI := func(r *http.Request) string {
			tab, id := ids(r)
			if campo == "t" {
				return "/api/tableros/" + tab + "/tarjetas/" + id + "/entorno/correo/api/v1"
			}
			return "/api/tarjetas/" + tab + "/" + id + "/entorno/correo/api/v1"
		}

		mux.HandleFunc("GET "+base.prefijo, func(w http.ResponseWriter, r *http.Request) {
			tab, id := ids(r)
			res, err := s.Estado(r.Context(), tab, id)
			respuestaCorreo(w, res, err, rutaAPI(r))
		})
		mux.HandleFunc("POST "+base.prefijo, func(w http.ResponseWriter, r *http.Request) {
			if !leerCuerpo(w, r, &struct{}{}, true) {
				return
			}
			tab, id := ids(r)
			res, err := s.Activar(r.Context(), tab, id)
			respuestaCorreo(w, res, err, rutaAPI(r))
		})
		mux.HandleFunc("DELETE "+base.prefijo, func(w http.ResponseWriter, r *http.Request) {
			tab, id := ids(r)
			res, err := s.Retirar(r.Context(), tab, id)
			respuestaCorreo(w, res, err, rutaAPI(r))
		})
		bandeja := func(w http.ResponseWriter, r *http.Request) {
			tab, id := ids(r)
			var cuerpo []byte
			if r.Body != nil && r.Method != http.MethodGet {
				var err error
				cuerpo, err = io.ReadAll(http.MaxBytesReader(w, r.Body, correo.MaxCuerpo))
				if err != nil {
					responder(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "el cuerpo de la petición es demasiado grande"})
					return
				}
			}
			res, err := s.Bandeja(r.Context(), tab, id, correo.Peticion{
				Metodo: r.Method, Ruta: r.PathValue("ruta"), Query: r.URL.Query(), Cuerpo: cuerpo,
			})
			if err != nil {
				responder(w, codigoCorreo(err), map[string]string{"error": err.Error()})
				return
			}
			servirBandeja(w, res)
		}
		mux.HandleFunc("GET "+base.prefijo+"/api/v1/{ruta...}", bandeja)
		mux.HandleFunc("DELETE "+base.prefijo+"/api/v1/{ruta...}", bandeja)
	}
}

// servirBandeja entrega lo que contestó Mailpit. El contenido es de correos
// ajenos: nunca debe poder ejecutar nada en el origen de amnesia.
func servirBandeja(w http.ResponseWriter, res correo.Respuesta) {
	h := w.Header()
	h.Set("Content-Type", res.Tipo)
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	if res.Descarga {
		h.Set("Content-Disposition", "attachment")
	}
	estado := res.Estado
	// Un fallo de Mailpit (5xx) o una redirección (3xx: no se sigue y su Location
	// no se reenvía, así que sola no dice nada) es un fallo de la bandeja, no de
	// quien pide. Pasan los 2xx y los 4xx (404 de un mensaje que no existe).
	if estado < 200 || estado > 499 || (estado >= 300 && estado < 400) {
		estado = http.StatusBadGateway
	}
	w.WriteHeader(estado)
	_, _ = w.Write(res.Cuerpo)
}

func respuestaCorreo(w http.ResponseWriter, res app.RespuestaCorreo, err error, api string) {
	if err != nil {
		cuerpo := map[string]any{"error": err.Error(), "disponible": res.Disponible}
		if res.Motivo != "" {
			cuerpo["motivo"] = res.Motivo
		}
		if res.Ayuda != "" {
			cuerpo["ayuda"] = res.Ayuda
		}
		responder(w, codigoCorreo(err), cuerpo)
		return
	}
	if res.Activo {
		res.API = api
	}
	responder(w, http.StatusOK, res)
}

// codigoCorreo traduce los errores del atrapa-correos a códigos HTTP: sin
// tarjeta o sin atrapa-correos en marcha 404, una petición fuera de la lista
// 403, sin Docker 503 y un atrapa-correos que no arranca o no responde 502.
func codigoCorreo(err error) int {
	switch {
	case errors.Is(err, domain.ErrTarjetaNoExiste), errors.Is(err, hub.ErrTableroNoExiste),
		errors.Is(err, app.ErrSinWorkspace), errors.Is(err, app.ErrCorreoNoActivo):
		return http.StatusNotFound
	case errors.Is(err, app.ErrCorreoPeticion):
		return http.StatusForbidden
	case errors.Is(err, app.ErrCorreoNoDisponible):
		return http.StatusServiceUnavailable
	case errors.Is(err, app.ErrCorreoArranque), errors.Is(err, app.ErrCorreoBandeja):
		return http.StatusBadGateway
	}
	return http.StatusInternalServerError
}
