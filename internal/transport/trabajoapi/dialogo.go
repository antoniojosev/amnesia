package trabajoapi

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/antoniojosev/amnesia/internal/dialogo"
)

// registrarElegirCarpeta monta POST /api/fs/elegir-carpeta {inicial?}: abre el
// selector nativo de Windows y responde {ruta} (Linux, dentro del home) o
// {cancelado:true}. 400 ruta inválida, 409 ya hay un diálogo, 408 timeout,
// 501 {sin_dialogo:true} si no hay diálogo nativo (la UI usa su explorador).
func registrarElegirCarpeta(mux *http.ServeMux, s *dialogo.Servicio) {
	mux.HandleFunc("POST /api/fs/elegir-carpeta", func(w http.ResponseWriter, r *http.Request) {
		var p struct {
			Inicial string `json:"inicial"`
		}
		if r.ContentLength != 0 {
			if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&p); err != nil {
				responder(w, http.StatusBadRequest, map[string]string{"error": "cuerpo inválido"})
				return
			}
		}
		ruta, cancelado, err := s.Elegir(r.Context(), p.Inicial)
		switch {
		case err == nil && cancelado:
			responder(w, http.StatusOK, map[string]bool{"cancelado": true})
		case err == nil:
			responder(w, http.StatusOK, map[string]string{"ruta": ruta})
		case errors.Is(err, dialogo.ErrOcupado):
			responder(w, http.StatusConflict, map[string]string{"error": err.Error()})
		case errors.Is(err, dialogo.ErrTiempo):
			responder(w, http.StatusRequestTimeout, map[string]string{"error": err.Error()})
		case errors.Is(err, dialogo.ErrRuta):
			responder(w, http.StatusBadRequest, map[string]string{"error": mensajeRuta(err)})
		default:
			responder(w, http.StatusNotImplemented, map[string]any{"error": err.Error(), "sin_dialogo": true})
		}
	})
}

// mensajeRuta quita el prefijo técnico «ruta inválida: » del error.
func mensajeRuta(err error) string {
	const pre = "ruta inválida: "
	m := err.Error()
	if len(m) > len(pre) && m[:len(pre)] == pre {
		return m[len(pre):]
	}
	return m
}
