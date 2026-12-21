// Package configapi expone los ajustes de config.yaml y del yaml de cada
// workspace para la vista Configuración (P8).
package configapi

import (
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"strings"

	"github.com/antoniojosev/amnesia/internal/ajustes"
	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/workspace"
)

// PeticionCambios es el cuerpo de PATCH: clave → valor (null = quitar la clave
// y volver al valor por defecto).
type PeticionCambios struct {
	Cambios map[string]json.RawMessage `json:"cambios"`
}

// Registrar monta:
//   - GET   /api/config                        ajustes de config.yaml: escritos, en uso y pendientes de reiniciar
//   - PATCH /api/config                        {cambios} los escribe en config.yaml (se aplican al reiniciar)
//   - GET   /api/workspaces/{nombre}/config    ajustes del yaml del workspace
//   - PATCH /api/workspaces/{nombre}/config    {cambios} los escribe y recarga el workspace en caliente
//
// Como toda la API, viven detrás de proteger (Host local o permitido y, en
// PATCH, Origin propio). Además: solo una persona cambia ajustes (un agente, con
// X-Amnesia-Autor «agente:…», recibe 403), solo se tocan las claves de la lista
// de ajustes, y las que cambian cómo se llega al daemon solo desde este equipo
// (loopback y sin pasar por el proxy de otro daemon). Nada de lo que llega se
// usa como ruta ni como comando.
func Registrar(mux *http.ServeMux, a *app.Ajustes) {
	mux.HandleFunc("GET /api/config", func(w http.ResponseWriter, r *http.Request) {
		v, err := a.Host()
		responderVista(w, v, err)
	})
	mux.HandleFunc("PATCH /api/config", func(w http.ResponseWriter, r *http.Request) {
		p, ok := leer(w, r)
		if !ok {
			return
		}
		v, err := a.CambiarHost(p.Cambios, local(r))
		responderVista(w, v, err)
	})
	mux.HandleFunc("GET /api/workspaces/{nombre}/config", func(w http.ResponseWriter, r *http.Request) {
		v, err := a.Workspace(r.PathValue("nombre"))
		responderVista(w, v, err)
	})
	mux.HandleFunc("PATCH /api/workspaces/{nombre}/config", func(w http.ResponseWriter, r *http.Request) {
		p, ok := leer(w, r)
		if !ok {
			return
		}
		v, err := a.CambiarWorkspace(r.PathValue("nombre"), p.Cambios, local(r))
		responderVista(w, v, err)
	})
}

func leer(w http.ResponseWriter, r *http.Request) (PeticionCambios, bool) {
	var p PeticionCambios
	if strings.HasPrefix(r.Header.Get("X-Amnesia-Autor"), "agente:") {
		responder(w, http.StatusForbidden, map[string]string{"error": "un agente no cambia la configuración"})
		return p, false
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&p); err != nil {
		responder(w, http.StatusBadRequest, map[string]string{"error": "cuerpo inválido: se espera {\"cambios\": {clave: valor}}"})
		return p, false
	}
	return p, true
}

// local: la petición viene de este equipo (loopback) y no la reenvía el proxy de otro daemon.
func local(r *http.Request) bool {
	if r.Header.Get("X-Forwarded-For") != "" || r.Header.Get("Forwarded") != "" {
		return false
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func responderVista(w http.ResponseWriter, v app.VistaAjustes, err error) {
	if err != nil {
		responder(w, codigo(err), map[string]string{"error": err.Error()})
		return
	}
	if v.Valores == nil {
		v.Valores = map[string]any{}
	}
	responder(w, http.StatusOK, v)
}

func codigo(err error) int {
	switch {
	case errors.Is(err, ajustes.ErrSoloLocal):
		return http.StatusForbidden
	case errors.Is(err, ajustes.ErrInvalido):
		return http.StatusBadRequest
	case errors.Is(err, workspace.ErrNoExiste), errors.Is(err, os.ErrNotExist):
		return http.StatusNotFound
	}
	return http.StatusInternalServerError
}

func responder(w http.ResponseWriter, codigo int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(codigo)
	_ = json.NewEncoder(w).Encode(v)
}
