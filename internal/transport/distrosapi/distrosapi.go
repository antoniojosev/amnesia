// Package distrosapi expone las distros WSL, despertarlas e instalar, actualizar
// o reiniciar amnesia en ellas (solo el orquestador).
package distrosapi

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/antoniojosev/amnesia/internal/dialogo"
	"github.com/antoniojosev/amnesia/internal/distros"
)

// Registrar monta:
//   - GET  /api/distros
//   - POST /api/distros/{nombre}/despertar  (200 {ok, distro})
//   - POST /api/distros/{nombre}/instalar   (202 con {host, puerto, actualizada}); sobre una
//     distro que ya tiene amnesia es una actualización: copia el binario y reinicia su daemon
//   - POST /api/distros/{nombre}/reiniciar  (200 {ok, distro}); reinicia su daemon
//   - GET  /api/distros/{nombre}/sugerir?raiz=&nombre= (como /api/workspaces/sugerir, pero
//     resuelto con wsl.exe: sirve antes de instalar amnesia en la distro)
//   - POST /api/distros/{nombre}/elegir-carpeta {inicial?} (diálogo nativo de Windows en
//     la distro; {ruta} de Linux o {cancelado:true}; 400 ruta, 409 ocupado, 408 tiempo,
//     501 {sin_dialogo:true})
//
// Instalar y reiniciar cortan las sesiones vivas de esa distro. Las rutas las
// protege el middleware del daemon (Host local y Origin propio al escribir).
func Registrar(mux *http.ServeMux, s *distros.Servicio) {
	mux.HandleFunc("GET /api/distros", func(w http.ResponseWriter, r *http.Request) {
		ds, err := s.Listar(r.Context())
		if err != nil {
			responder(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
			return
		}
		if ds == nil {
			ds = []distros.Distro{}
		}
		responder(w, http.StatusOK, ds)
	})
	mux.HandleFunc("POST /api/distros/{nombre}/despertar", func(w http.ResponseWriter, r *http.Request) {
		if err := s.Despertar(r.Context(), r.PathValue("nombre")); err != nil {
			responderError(w, err)
			return
		}
		responder(w, http.StatusOK, map[string]any{"ok": true, "distro": r.PathValue("nombre")})
	})
	mux.HandleFunc("POST /api/distros/{nombre}/instalar", func(w http.ResponseWriter, r *http.Request) {
		res, err := s.Instalar(r.Context(), r.PathValue("nombre"))
		if err != nil {
			responderError(w, err)
			return
		}
		responder(w, http.StatusAccepted, res)
	})
	mux.HandleFunc("GET /api/distros/{nombre}/sugerir", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		sug, err := s.Sugerir(r.Context(), r.PathValue("nombre"), q.Get("raiz"), q.Get("nombre"))
		if err != nil {
			responderError(w, err)
			return
		}
		responder(w, http.StatusOK, sug)
	})
	mux.HandleFunc("POST /api/distros/{nombre}/elegir-carpeta", func(w http.ResponseWriter, r *http.Request) {
		var p struct {
			Inicial string `json:"inicial"`
		}
		if r.ContentLength != 0 {
			if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&p); err != nil {
				responder(w, http.StatusBadRequest, map[string]string{"error": "cuerpo inválido"})
				return
			}
		}
		ruta, cancelado, err := s.ElegirCarpeta(r.Context(), r.PathValue("nombre"), p.Inicial)
		switch {
		case err == nil && cancelado:
			responder(w, http.StatusOK, map[string]bool{"cancelado": true})
		case err == nil:
			responder(w, http.StatusOK, map[string]string{"ruta": ruta})
		case errors.Is(err, dialogo.ErrOcupado):
			responder(w, http.StatusConflict, map[string]string{"error": err.Error()})
		case errors.Is(err, dialogo.ErrTiempo):
			responder(w, http.StatusRequestTimeout, map[string]string{"error": err.Error()})
		case errors.Is(err, distros.ErrRuta):
			responder(w, http.StatusBadRequest, map[string]string{"error": sinPrefijo(err, distros.ErrRuta)})
		case errors.Is(err, dialogo.ErrSinDialogo):
			responder(w, http.StatusNotImplemented, map[string]any{"error": err.Error(), "sin_dialogo": true})
		default:
			responderError(w, err)
		}
	})
	mux.HandleFunc("POST /api/distros/{nombre}/reiniciar", func(w http.ResponseWriter, r *http.Request) {
		if err := s.Reiniciar(r.Context(), r.PathValue("nombre")); err != nil {
			responderError(w, err)
			return
		}
		responder(w, http.StatusOK, map[string]any{"ok": true, "distro": r.PathValue("nombre")})
	})
}

// sinPrefijo quita «<base>: » del mensaje para mostrárselo a la persona.
func sinPrefijo(err, base error) string {
	m, pre := err.Error(), base.Error()+": "
	if len(m) > len(pre) && m[:len(pre)] == pre {
		return m[len(pre):]
	}
	return m
}

// responderError da 422 a lo que la persona puede corregir (una distro que no
// vale, un binario de Linux que falta) y 502 a lo que falló en wsl.exe.
func responderError(w http.ResponseWriter, err error) {
	codigo := http.StatusBadGateway
	if errors.Is(err, distros.ErrRuta) {
		responder(w, http.StatusBadRequest, map[string]string{"error": sinPrefijo(err, distros.ErrRuta)})
		return
	}
	if errors.Is(err, distros.ErrDistro) || errors.Is(err, distros.ErrBinario) {
		codigo = http.StatusUnprocessableEntity
	}
	responder(w, codigo, map[string]string{"error": err.Error()})
}

func responder(w http.ResponseWriter, codigo int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(codigo)
	_ = json.NewEncoder(w).Encode(v)
}
