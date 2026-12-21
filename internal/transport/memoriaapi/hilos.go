package memoriaapi

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/domain"
)

// PeticionHilo es el cuerpo de POST /api/workspaces/{ws}/hilos.
type PeticionHilo struct {
	Nombre string   `json:"nombre"`
	Repos  []string `json:"repos,omitempty"`
}

// PeticionAsignarHilo es el cuerpo de PUT /api/workspaces/{ws}/sesiones/{id}/hilo.
// Hilo es el id o el nombre del hilo; vacío saca la sesión de su hilo.
type PeticionAsignarHilo struct {
	Hilo string `json:"hilo"`
}

// RespuestaAsignarHilo es lo que devuelve PUT .../sesiones/{id}/hilo.
type RespuestaAsignarHilo struct {
	Sesion domain.Sesion `json:"sesion"`
	// Hilo es el hilo asignado; ausente si la sesión quedó sin hilo.
	Hilo *domain.Hilo `json:"hilo,omitempty"`
}

// PeticionConversion es el cuerpo, opcional, de las rutas que pasan un hilo o
// una sesión a tarjeta.
type PeticionConversion struct {
	// Titulo de la tarjeta; vacío = el nombre del hilo, o el resumen de la sesión.
	Titulo string `json:"titulo,omitempty"`
	// Tablero es opcional: si se indica debe ser el del workspace.
	Tablero string `json:"tablero,omitempty"`
	// Columna de la tarjeta; vacía = la primera del tablero.
	Columna string `json:"columna,omitempty"`
	// Rama (solo de un hilo): "" sin rama | "seguir" su carpeta y rama | "propia" rama y worktree nuevos.
	Rama string `json:"rama,omitempty"`
	// Spec de la tarjeta (Qué y «Hecho cuando»); vacía = sin spec.
	Spec string `json:"spec,omitempty"`
}

// registrarHilos monta las rutas de los hilos. Van en el mux del daemon, detrás
// de proteger como el resto de la API:
//   - GET  /api/workspaces/{ws}/hilos?abiertos=1&semana=1&estado&repo  los hilos (abiertos=1 o estado=abierto: los abiertos a la vista; estado=archivado: los archivados por falta de actividad; estado=terminado; estado=confirmado o cerrado; semana=1: abiertos y terminados más los confirmados o archivados con actividad en 7 días; repo: los que sirven para ese repo), con clave, repo, rama, diff, última actividad, terminal viva, sus sesiones, su tarjeta y, en uno creado solo, a qué hilo se propone unirlo
//     (más las rutas de registrarHilosEntidad: detalle, abrir, confirmar, reabrir y rama)
//   - POST /api/workspaces/{ws}/hilos                       {nombre, repos?} crea un hilo abierto
//   - POST /api/workspaces/{ws}/hilos/{id}/cerrar           lo confirma (id, clave o nombre); igual que …/confirmar pero responde el hilo sin calcular
//   - POST /api/workspaces/{ws}/hilos/{id}/tarjeta          {titulo?, tablero?, columna?, rama?: seguir|propia, spec?} lo convierte en tarjeta: le cuelga sus sesiones y observaciones (sin tablero, crea el primero)
//   - GET  /api/workspaces/{ws}/hilos/sugerencia?sesion=    el hilo que dejó sugerido el cierre y los candidatos por términos
//   - PUT  /api/workspaces/{ws}/sesiones/{id}/hilo          {hilo} asigna la sesión a un hilo (vacío la saca)
//   - POST /api/workspaces/{ws}/sesiones/{id}/tarjeta       {titulo?, tablero?} convierte la sesión en tarjeta
func registrarHilos(mux *http.ServeMux, tr *app.Trabajo, persona string) {
	registrarHilosEntidad(mux, tr, persona)
	mux.HandleFunc("GET /api/workspaces/{ws}/hilos", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		estado := q.Get("estado")
		semana := q.Get("semana") == "1" || q.Get("semana") == "true"
		if v := q.Get("abiertos"); v == "1" || v == "true" {
			if (estado != "" && estado != domain.HiloAbierto) || semana {
				responder(w, http.StatusBadRequest, map[string]string{"error": "abiertos=1 no se combina con estado ni con semana"})
				return
			}
			estado = domain.HiloAbierto
		}
		hs, err := tr.ListarHilosCon(r.Context(), app.FiltroHilos{Workspace: r.PathValue("ws"), Estado: estado, Repo: q.Get("repo"), Semana: semana})
		if err != nil {
			responderError(w, err)
			return
		}
		responder(w, http.StatusOK, hs)
	})
	mux.HandleFunc("POST /api/workspaces/{ws}/hilos", func(w http.ResponseWriter, r *http.Request) {
		var p PeticionHilo
		if !leer(w, r, &p, true) {
			return
		}
		h, err := tr.CrearHilo(r.Context(), app.PeticionHilo{Workspace: r.PathValue("ws"), Nombre: p.Nombre, Repos: p.Repos})
		if err != nil {
			responderError(w, err)
			return
		}
		responder(w, http.StatusCreated, h)
	})
	mux.HandleFunc("POST /api/workspaces/{ws}/hilos/{id}/cerrar", func(w http.ResponseWriter, r *http.Request) {
		h, err := tr.CerrarHilo(r.Context(), r.PathValue("ws"), r.PathValue("id"))
		if err != nil {
			responderError(w, err)
			return
		}
		responder(w, http.StatusOK, h)
	})
	mux.HandleFunc("POST /api/workspaces/{ws}/hilos/{id}/tarjeta", func(w http.ResponseWriter, r *http.Request) {
		var p PeticionConversion
		if !leer(w, r, &p, false) {
			return
		}
		res, err := tr.ConvertirEnTarjeta(r.Context(), app.PeticionConversion{
			Workspace: r.PathValue("ws"), Hilo: r.PathValue("id"), Titulo: p.Titulo, Tablero: p.Tablero,
			Columna: p.Columna, Rama: p.Rama, Spec: p.Spec, Autor: autor(r, persona),
		})
		if err != nil {
			responderErrorHilo(w, err)
			return
		}
		responder(w, http.StatusCreated, res)
	})
	mux.HandleFunc("GET /api/workspaces/{ws}/hilos/sugerencia", func(w http.ResponseWriter, r *http.Request) {
		sesion := r.URL.Query().Get("sesion")
		if sesion == "" {
			responder(w, http.StatusBadRequest, map[string]string{"error": "falta el parámetro sesion"})
			return
		}
		s, err := tr.SugerenciaDeHilo(r.Context(), r.PathValue("ws"), sesion)
		if err != nil {
			responderError(w, err)
			return
		}
		responder(w, http.StatusOK, s)
	})
	mux.HandleFunc("PUT /api/workspaces/{ws}/sesiones/{id}/hilo", func(w http.ResponseWriter, r *http.Request) {
		var p PeticionAsignarHilo
		if !leer(w, r, &p, true) {
			return
		}
		se, h, err := tr.AsignarHilo(r.Context(), r.PathValue("ws"), r.PathValue("id"), p.Hilo)
		if err != nil {
			responderError(w, err)
			return
		}
		out := RespuestaAsignarHilo{Sesion: se}
		if h.ID != "" {
			out.Hilo = &h
		}
		responder(w, http.StatusOK, out)
	})
	mux.HandleFunc("POST /api/workspaces/{ws}/sesiones/{id}/tarjeta", func(w http.ResponseWriter, r *http.Request) {
		var p PeticionConversion
		if !leer(w, r, &p, false) {
			return
		}
		res, err := tr.ConvertirEnTarjeta(r.Context(), app.PeticionConversion{
			Workspace: r.PathValue("ws"), Sesion: r.PathValue("id"), Titulo: p.Titulo, Tablero: p.Tablero,
			Columna: p.Columna, Spec: p.Spec, Autor: autor(r, persona),
		})
		if err != nil {
			responderError(w, err)
			return
		}
		responder(w, http.StatusCreated, res)
	})
}

// leer decodifica el cuerpo JSON (de hasta 64 KB). Con obligatorio falso un
// cuerpo vacío es válido y deja v como está, también el que llega sin
// Content-Length (chunked) y sin bytes.
func leer(w http.ResponseWriter, r *http.Request, v any, obligatorio bool) bool {
	if r.ContentLength == 0 && !obligatorio {
		return true
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(v); err != nil && !(errors.Is(err, io.EOF) && !obligatorio) {
		responder(w, http.StatusBadRequest, map[string]string{"error": "cuerpo inválido"})
		return false
	}
	return true
}
