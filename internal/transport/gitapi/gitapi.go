// Package gitapi expone la superficie Git de una tarjeta: cambios preparados y
// del árbol, stashes, commits y diff por archivo, y las acciones sobre el checkout.
package gitapi

import (
	"encoding/json"
	"errors"
	"github.com/antoniojosev/amnesia/internal/adapters/memstore"
	"net/http"
	"time"

	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/archivos"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/gitvista"
)

// Registrar monta, bajo /api/tableros/{t}/tarjetas/{id}:
//   - GET /git                        estado, cambios y commits
//   - GET /git/diff?ruta=<rel>[&commit=<hash>][&preparado=1]   diff unificado de un archivo
//   - GET /git/commit?hash=<hash>     mensaje completo y archivos de un commit
//   - POST /git/accion                {accion, rutas, todo, mensaje, enmendar, sin_seguimiento, indice}
//   - GET /git/pregunta               {pregunta: lo que git/ssh preguntan durante push/pull/fetch, o null}
//   - POST /git/pregunta              {id, respuesta, cancelar}
func Registrar(mux *http.ServeMux, a app.Archivos, v gitvista.Vista) {
	RegistrarEn(mux, "/api/tableros/{t}/tarjetas/{id}/git", v, func(r *http.Request) (app.Ubicacion, error) {
		return a.Ubicacion(r.PathValue("t"), r.PathValue("id"))
	}, clave)
	// La carpeta de trabajo de un hilo (ver app.Archivos.UbicacionHilo).
	RegistrarEn(mux, "/api/workspaces/{ws}/hilos/{id}/git", v, func(r *http.Request) (app.Ubicacion, error) {
		return a.UbicacionHilo(r.Context(), r.PathValue("ws"), r.PathValue("id"))
	}, func(r *http.Request) string { return "hilo:" + r.PathValue("ws") + "/" + r.PathValue("id") })
}

// RegistrarEn monta las rutas de git bajo base, con la ubicación que da resolver
// y la clave (de las preguntas de askpass) que da claveDe.
func RegistrarEn(mux *http.ServeMux, base string, v gitvista.Vista, resolver func(*http.Request) (app.Ubicacion, error), claveDe func(*http.Request) string) {
	clave := claveDe
	consulta := func(w http.ResponseWriter, r *http.Request) (gitvista.Consulta, bool) {
		u, err := resolver(r)
		if err != nil {
			fallo(w, err)
			return gitvista.Consulta{}, false
		}
		return gitvista.Consulta{Raiz: u.Raiz, Repo: u.Repo, Rama: u.Rama, RamaCheckout: u.RamaCheckout, Bases: u.Bases, Clave: clave(r)}, true
	}
	mux.HandleFunc("GET "+base, func(w http.ResponseWriter, r *http.Request) {
		q, ok := consulta(w, r)
		if !ok {
			return
		}
		e, err := v.Estado(r.Context(), q)
		responder(w, e, err)
	})
	mux.HandleFunc("GET "+base+"/diff", func(w http.ResponseWriter, r *http.Request) {
		q, ok := consulta(w, r)
		if !ok {
			return
		}
		d, err := v.Diff(r.Context(), q, r.URL.Query().Get("ruta"), r.URL.Query().Get("commit"), r.URL.Query().Get("preparado") == "1")
		responder(w, d, err)
	})
	mux.HandleFunc("GET "+base+"/commit", func(w http.ResponseWriter, r *http.Request) {
		q, ok := consulta(w, r)
		if !ok {
			return
		}
		d, err := v.Commit(r.Context(), q, r.URL.Query().Get("hash"))
		responder(w, d, err)
	})
	mux.HandleFunc("POST "+base+"/accion", func(w http.ResponseWriter, r *http.Request) {
		q, ok := consulta(w, r)
		if !ok {
			return
		}
		var a gitvista.Accion
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxCuerpo)).Decode(&a); err != nil {
			escribir(w, http.StatusBadRequest, map[string]string{"error": "cuerpo inválido"})
			return
		}
		// Push/pull pueden esperar minutos a una contraseña: el ReadTimeout del
		// servidor no debe cortar la conexión (y con ella el contexto) a los 30 s.
		_ = http.NewResponseController(w).SetReadDeadline(time.Time{})
		res, err := v.Ejecutar(r.Context(), q, a)
		responder(w, res, err)
	})
	mux.HandleFunc("GET "+base+"/pregunta", func(w http.ResponseWriter, r *http.Request) {
		var p *gitvista.Pregunta
		if v.Preguntas != nil {
			p = v.Preguntas.Pendiente(clave(r))
		}
		escribir(w, http.StatusOK, map[string]any{"pregunta": p})
	})
	mux.HandleFunc("POST "+base+"/pregunta", func(w http.ResponseWriter, r *http.Request) {
		var c struct {
			ID        string `json:"id"`
			Respuesta string `json:"respuesta"`
			Cancelar  bool   `json:"cancelar"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&c); err != nil {
			escribir(w, http.StatusBadRequest, map[string]string{"error": "cuerpo inválido"})
			return
		}
		if v.Preguntas == nil {
			fallo(w, gitvista.ErrSinPregunta)
			return
		}
		err := v.Preguntas.Responder(clave(r), c.ID, c.Respuesta, c.Cancelar)
		responder(w, map[string]bool{"ok": true}, err)
	})
}

func clave(r *http.Request) string { return r.PathValue("t") + "/" + r.PathValue("id") }

const maxCuerpo = 1 << 20

func responder(w http.ResponseWriter, v any, err error) {
	if err != nil {
		fallo(w, err)
		return
	}
	escribir(w, http.StatusOK, v)
}

func fallo(w http.ResponseWriter, err error) {
	codigo := http.StatusInternalServerError
	switch {
	case errors.Is(err, archivos.ErrRutaInvalida), errors.Is(err, gitvista.ErrCommitInvalido), errors.Is(err, gitvista.ErrAccionInvalida):
		codigo = http.StatusBadRequest
	case errors.Is(err, gitvista.ErrNoEscribible):
		codigo = http.StatusForbidden
	case errors.Is(err, gitvista.ErrSinPregunta):
		codigo = http.StatusGone
	case errors.Is(err, gitvista.ErrGit):
		codigo = http.StatusConflict
	case errors.Is(err, domain.ErrTarjetaNoExiste), errors.Is(err, app.ErrSinWorkspace), errors.Is(err, memstore.ErrNoEncontrado):
		codigo = http.StatusNotFound
	case errors.Is(err, app.ErrSinRepo), errors.Is(err, app.ErrHiloSinCarpeta):
		codigo = http.StatusUnprocessableEntity
	}
	escribir(w, codigo, map[string]string{"error": err.Error()})
}

func escribir(w http.ResponseWriter, codigo int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(codigo)
	_ = json.NewEncoder(w).Encode(v)
}
