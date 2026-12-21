// Package archivosapi expone los archivos de una tarjeta (worktree o checkout
// del repo) para la superficie Archivos. El cliente solo manda rutas relativas.
package archivosapi

import (
	"encoding/json"
	"errors"
	"github.com/antoniojosev/amnesia/internal/adapters/memstore"
	"net/http"
	"strconv"

	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/archivos"
	"github.com/antoniojosev/amnesia/internal/domain"
)

// maxCuerpo cubre MaxTam más el escapado JSON.
const maxCuerpo = 4 * archivos.MaxTam

// Registrar monta, bajo /api/tableros/{t}/tarjetas/{id}:
//   - GET  /archivos?dir=<rel>              un nivel del árbol
//   - GET  /archivo?ruta=<rel>              contenido + líneas cambiadas
//   - PUT  /archivo?ruta=<rel>[&crear=1]    {"contenido"} guarda atómico
//   - POST /archivo?ruta=<rel>&tipo=dir|archivo   crea vacío (409 si existe)
//   - GET  /buscar?q=<texto>&max=200        git grep literal
//
// Las mismas rutas existen bajo /api/workspaces/{ws}/hilos/{id}: la carpeta de
// trabajo de un hilo (app.Archivos.UbicacionHilo).
func Registrar(mux *http.ServeMux, a app.Archivos) {
	RegistrarEn(mux, "/api/tableros/{t}/tarjetas/{id}", func(r *http.Request) (archivos.Raiz, error) {
		return a.Raiz(r.PathValue("t"), r.PathValue("id"))
	})
	RegistrarEn(mux, "/api/workspaces/{ws}/hilos/{id}", func(r *http.Request) (archivos.Raiz, error) {
		u, err := a.UbicacionHilo(r.Context(), r.PathValue("ws"), r.PathValue("id"))
		return u.Raiz, err
	})
}

// RegistrarEn monta las rutas de archivos bajo base, con la raíz que da resolver.
func RegistrarEn(mux *http.ServeMux, base string, resolver func(*http.Request) (archivos.Raiz, error)) {
	raiz := func(w http.ResponseWriter, r *http.Request) (archivos.Raiz, bool) {
		rz, err := resolver(r)
		if err != nil {
			fallo(w, err)
			return archivos.Raiz{}, false
		}
		return rz, true
	}
	mux.HandleFunc("GET "+base+"/archivos", func(w http.ResponseWriter, r *http.Request) {
		rz, ok := raiz(w, r)
		if !ok {
			return
		}
		l, err := rz.Listar(r.URL.Query().Get("dir"))
		responder(w, http.StatusOK, l, err)
	})
	mux.HandleFunc("GET "+base+"/archivo", func(w http.ResponseWriter, r *http.Request) {
		rz, ok := raiz(w, r)
		if !ok {
			return
		}
		c, err := rz.Leer(r.URL.Query().Get("ruta"))
		responder(w, http.StatusOK, c, err)
	})
	mux.HandleFunc("PUT "+base+"/archivo", func(w http.ResponseWriter, r *http.Request) {
		rz, ok := raiz(w, r)
		if !ok {
			return
		}
		var p struct {
			Contenido string `json:"contenido"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxCuerpo)).Decode(&p); err != nil {
			var mb *http.MaxBytesError
			if errors.As(err, &mb) {
				fallo(w, archivos.ErrGrande)
				return
			}
			escribir(w, http.StatusBadRequest, map[string]string{"error": "cuerpo inválido"})
			return
		}
		err := rz.Escribir(r.URL.Query().Get("ruta"), p.Contenido, r.URL.Query().Get("crear") == "1")
		responder(w, http.StatusOK, map[string]bool{"ok": true}, err)
	})
	mux.HandleFunc("POST "+base+"/archivo", func(w http.ResponseWriter, r *http.Request) {
		rz, ok := raiz(w, r)
		if !ok {
			return
		}
		tipo := r.URL.Query().Get("tipo")
		if tipo != "dir" && tipo != "archivo" {
			escribir(w, http.StatusBadRequest, map[string]string{"error": "tipo debe ser dir o archivo"})
			return
		}
		err := rz.Crear(r.URL.Query().Get("ruta"), tipo == "dir")
		responder(w, http.StatusCreated, map[string]bool{"ok": true}, err)
	})
	mux.HandleFunc("GET "+base+"/buscar", func(w http.ResponseWriter, r *http.Request) {
		rz, ok := raiz(w, r)
		if !ok {
			return
		}
		max, _ := strconv.Atoi(r.URL.Query().Get("max"))
		res, err := rz.Buscar(r.URL.Query().Get("q"), max)
		responder(w, http.StatusOK, map[string]any{"resultados": res}, err)
	})
}

func responder(w http.ResponseWriter, codigo int, v any, err error) {
	if err != nil {
		fallo(w, err)
		return
	}
	escribir(w, codigo, v)
}

func fallo(w http.ResponseWriter, err error) {
	codigo := http.StatusInternalServerError
	switch {
	case errors.Is(err, archivos.ErrRutaInvalida), errors.Is(err, archivos.ErrEsDir), errors.Is(err, archivos.ErrConsulta):
		codigo = http.StatusBadRequest
	case errors.Is(err, archivos.ErrSoloLectura):
		codigo = http.StatusForbidden
	case errors.Is(err, archivos.ErrNoExiste), errors.Is(err, domain.ErrTarjetaNoExiste), errors.Is(err, app.ErrSinWorkspace), errors.Is(err, memstore.ErrNoEncontrado):
		codigo = http.StatusNotFound
	case errors.Is(err, archivos.ErrExiste):
		codigo = http.StatusConflict
	case errors.Is(err, archivos.ErrGrande):
		codigo = http.StatusRequestEntityTooLarge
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
