package entornoapi

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/antoniojosev/amnesia/internal/entorno/manifiesto"
)

// maxCuerpoManifiesto acota el cuerpo del PUT: un manifiesto de verdad pesa unos KB.
const maxCuerpoManifiesto = 64 << 10

// RegistrarManifiesto monta:
//   - GET /api/workspaces/{ws}/entornos/{repo}/manifiesto   el manifiesto efectivo, el propio guardado, el borrador que sale de leer el repo y las fuentes (devcontainer, compose)
//   - PUT /api/workspaces/{ws}/entornos/{repo}/manifiesto   guarda el manifiesto propio del workspace y devuelve lo mismo que el GET
//
// Como toda la API, vive detrás de proteger: Host local o permitido y, en el
// PUT, Origin propio. Ninguna abre excepciones. El workspace y el repo solo
// llegan a una ruta si el daemon los conoce (Servicio.Repo); el PUT escribe un
// archivo del workspace, nunca del repo, y el cuerpo es el manifiesto, no un
// comando: lo que declare se ejecuta después por nombre, desde el manifiesto.
func RegistrarManifiesto(mux *http.ServeMux, s *manifiesto.Servicio) {
	const ruta = "/api/workspaces/{ws}/entornos/{repo}/manifiesto"
	mux.HandleFunc("GET "+ruta, func(w http.ResponseWriter, r *http.Request) {
		res, err := s.Obtener(r.PathValue("ws"), r.PathValue("repo"))
		if err != nil {
			responder(w, codigoManifiesto(err), map[string]string{"error": err.Error()})
			return
		}
		responder(w, http.StatusOK, res)
	})
	mux.HandleFunc("PUT "+ruta, func(w http.ResponseWriter, r *http.Request) {
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxCuerpoManifiesto))
		dec.DisallowUnknownFields()
		var m manifiesto.Manifiesto
		if err := dec.Decode(&m); err != nil {
			responder(w, http.StatusBadRequest, map[string]string{"error": "cuerpo inválido: " + motivoJSON(err)})
			return
		}
		if _, err := dec.Token(); !errors.Is(err, io.EOF) {
			responder(w, http.StatusBadRequest, map[string]string{"error": "cuerpo inválido: sobra contenido tras el manifiesto"})
			return
		}
		res, err := s.Guardar(r.PathValue("ws"), r.PathValue("repo"), m)
		if err != nil {
			responder(w, codigoManifiesto(err), map[string]string{"error": err.Error()})
			return
		}
		responder(w, http.StatusOK, res)
	})
}

func codigoManifiesto(err error) int {
	switch {
	case errors.Is(err, manifiesto.ErrNoExiste):
		return http.StatusNotFound
	case errors.Is(err, manifiesto.ErrInvalido):
		return http.StatusBadRequest
	}
	return http.StatusInternalServerError
}

// motivoJSON resume un error de decodificación sin citar el cuerpo recibido.
func motivoJSON(err error) string {
	var se *json.SyntaxError
	var te *json.UnmarshalTypeError
	var mb *http.MaxBytesError
	switch {
	case errors.As(err, &mb):
		return "demasiado grande"
	case errors.As(err, &se):
		return "JSON mal formado"
	case errors.As(err, &te):
		return "el campo " + te.Field + " tiene un tipo que no corresponde"
	}
	return err.Error() // campo desconocido, EOF: no citan valores
}
