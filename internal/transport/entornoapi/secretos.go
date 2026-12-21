package entornoapi

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/entorno/proveedor"
	"github.com/antoniojosev/amnesia/internal/entorno/secretos"
	"github.com/antoniojosev/amnesia/internal/hub"
)

// maxCuerpoSecretos acota el cuerpo de las peticiones de secretos: un enlace y
// unos nombres de variables, nada más.
const maxCuerpoSecretos = 16 << 10

// RegistrarSecretos monta los secretos del entorno de una tarjeta (E3.2), con la
// forma de ruta de /api/tarjetas/… y la de /api/tableros/…/tarjetas/…:
//   - GET  …/entorno/secretos            de dónde salen las variables, sus NOMBRES, y si se puede compartir e importar
//   - POST …/entorno/secretos/compartir  {variables?, ttl_s?, max_lecturas?} → enlace (con su clave, una sola vez)
//   - POST …/entorno/secretos/importar   {enlace, aplicar?} o {pendiente} → diferencia por nombre; con aplicar escribe el .env
//
// Como toda la API, viven detrás de proteger: Host local o permitido y, en los
// POST, Origin propio; no abren ninguna excepción. La petición no aporta texto a
// ningún comando: quién atiende y cómo se lanza sale de la configuración del
// workspace. Ninguna respuesta lleva valores de variables: solo nombres. La
// única que lleva una clave es la de compartir, con el enlace pedido.
//
// Que no haya proveedor o que kip no esté instalado es una respuesta 200 en GET
// (con el motivo y cómo arreglarlo) y un 503 con ese motivo al compartir o importar.
func RegistrarSecretos(mux *http.ServeMux, s *app.SecretosEntorno) {
	for _, base := range []struct {
		prefijo, tablero string
	}{
		{"/api/tarjetas/{tablero}/{id}/entorno/secretos", "tablero"},
		{"/api/tableros/{t}/tarjetas/{id}/entorno/secretos", "t"},
	} {
		campo := base.tablero
		ids := func(r *http.Request) (string, string) { return r.PathValue(campo), r.PathValue("id") }

		mux.HandleFunc("GET "+base.prefijo, func(w http.ResponseWriter, r *http.Request) {
			tab, id := ids(r)
			res, err := s.Estado(r.Context(), tab, id)
			respuestaSecretos(w, res, err)
		})
		mux.HandleFunc("POST "+base.prefijo+"/compartir", func(w http.ResponseWriter, r *http.Request) {
			var cuerpo struct {
				Variables   []string `json:"variables"`
				TTLS        int64    `json:"ttl_s"`
				MaxLecturas int      `json:"max_lecturas"`
			}
			if !leerCuerpoMax(w, r, &cuerpo, true, maxCuerpoSecretos) {
				return
			}
			tab, id := ids(r)
			res, err := s.Compartir(r.Context(), tab, id, app.PeticionCompartir{
				Variables: cuerpo.Variables, TTL: time.Duration(cuerpo.TTLS) * time.Second, MaxLecturas: cuerpo.MaxLecturas,
			})
			respuestaSecretos(w, res, err)
		})
		mux.HandleFunc("POST "+base.prefijo+"/importar", func(w http.ResponseWriter, r *http.Request) {
			var cuerpo struct {
				Enlace    string `json:"enlace"`
				Aplicar   bool   `json:"aplicar"`
				Pendiente string `json:"pendiente"`
			}
			if !leerCuerpoMax(w, r, &cuerpo, false, maxCuerpoSecretos) {
				return
			}
			tab, id := ids(r)
			res, err := s.Importar(r.Context(), tab, id, app.PeticionImportar{
				Enlace: cuerpo.Enlace, Aplicar: cuerpo.Aplicar, Pendiente: cuerpo.Pendiente,
			})
			respuestaSecretos(w, res, err)
		})
	}
}

// respuestaSecretos responde con el resultado o con el error traducido. Los
// mensajes de error no citan valores ni enlaces: el adaptador los limpia.
func respuestaSecretos(w http.ResponseWriter, res any, err error) {
	if err != nil {
		cuerpo := map[string]any{"error": err.Error()}
		if errors.Is(err, app.ErrSecretosNoDisponible) {
			cuerpo["disponible"] = false
		}
		responder(w, codigoSecretos(err), cuerpo)
		return
	}
	responder(w, http.StatusOK, res)
}

// codigoSecretos traduce los errores de los secretos a códigos HTTP. Lo que no
// existe es 404; lo que se pide mal, 400; lo que el proveedor no pudo atender,
// 502 (o 504 si se agotó el plazo); sin proveedor o con kip sin instalar, 503;
// un .env que no se puede leer o escribir, 422.
func codigoSecretos(err error) int {
	switch {
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, proveedor.ErrTimeout):
		return http.StatusGatewayTimeout
	case errors.Is(err, domain.ErrTarjetaNoExiste), errors.Is(err, hub.ErrTableroNoExiste),
		errors.Is(err, app.ErrSinWorkspace), errors.Is(err, app.ErrSecretosPendiente):
		return http.StatusNotFound
	case errors.Is(err, app.ErrEntornoPeticion):
		return http.StatusBadRequest
	case errors.Is(err, app.ErrSecretosNoDisponible):
		return http.StatusServiceUnavailable
	case errors.Is(err, app.ErrSecretosEnv), errors.Is(err, secretos.ErrArchivo), errors.Is(err, secretos.ErrSinRaiz):
		return http.StatusUnprocessableEntity
	case errors.Is(err, app.ErrSecretosProveedor):
		return http.StatusBadGateway
	}
	return http.StatusInternalServerError
}
