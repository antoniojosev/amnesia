// Package adjuntosapi expone las imágenes adjuntas de specs y mensajes (app/adjuntos.go).
package adjuntosapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"

	"github.com/antoniojosev/amnesia/internal/app"
)

// Registrar monta:
//   - POST /api/workspaces/{ws}/adjuntos                      cuerpo: la imagen (PNG, JPEG, GIF o WebP, hasta 20 MB).
//     Responde 201 {nombre, ref, tipo, bytes}; `ref` (adjunto:<nombre>) es lo que va en el texto.
//   - GET  /api/workspaces/{ws}/adjuntos/{nombre}             la imagen
//   - POST /api/workspaces/{ws}/adjuntos/{nombre}/transcribir {texto}: la imagen pasada a texto por un modelo
func Registrar(mux *http.ServeMux, tr *app.Trabajo) {
	mux.HandleFunc("POST /api/workspaces/{ws}/adjuntos", func(w http.ResponseWriter, r *http.Request) {
		a, err := tr.GuardarAdjunto(r.PathValue("ws"), http.MaxBytesReader(w, r.Body, app.MaxImagenPegada+1))
		if err != nil {
			fallo(w, err)
			return
		}
		responder(w, http.StatusCreated, a)
	})
	mux.HandleFunc("GET /api/workspaces/{ws}/adjuntos/{nombre}", func(w http.ResponseWriter, r *http.Request) {
		ruta, err := tr.RutaAdjunto(r.PathValue("ws"), r.PathValue("nombre"))
		if err != nil {
			fallo(w, err)
			return
		}
		b, err := os.ReadFile(ruta)
		if err != nil {
			fallo(w, err)
			return
		}
		w.Header().Set("Content-Type", http.DetectContentType(b))
		w.Header().Set("Cache-Control", "private, max-age=31536000, immutable") // el nombre nunca se reutiliza
		w.Header().Set("X-Content-Type-Options", "nosniff")
		_, _ = w.Write(b)
	})
	mux.HandleFunc("POST /api/workspaces/{ws}/adjuntos/{nombre}/transcribir", func(w http.ResponseWriter, r *http.Request) {
		texto, err := tr.TranscribirAdjunto(r.Context(), r.PathValue("ws"), r.PathValue("nombre"))
		if err != nil {
			fallo(w, err)
			return
		}
		responder(w, http.StatusOK, map[string]string{"texto": texto})
	})
}

func fallo(w http.ResponseWriter, err error) {
	codigo := http.StatusInternalServerError
	var mbe *http.MaxBytesError
	switch {
	case errors.Is(err, app.ErrSinWorkspace), errors.Is(err, app.ErrAdjuntoNoExiste):
		codigo = http.StatusNotFound
	case errors.Is(err, app.ErrImagenInvalida):
		codigo = http.StatusUnsupportedMediaType
	case errors.Is(err, app.ErrImagenGrande), errors.As(err, &mbe):
		codigo = http.StatusRequestEntityTooLarge
		err = app.ErrImagenGrande
	case errors.Is(err, app.ErrSinAdjuntos), errors.Is(err, app.ErrSinTranscriptor):
		codigo = http.StatusNotImplemented
	}
	responder(w, codigo, map[string]string{"error": err.Error()})
}

func responder(w http.ResponseWriter, codigo int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(codigo)
	_ = json.NewEncoder(w).Encode(v)
}
