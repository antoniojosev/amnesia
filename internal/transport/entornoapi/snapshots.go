package entornoapi

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/antoniojosev/amnesia/internal/adapters/docker"
	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/archivos"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/entorno/snapshots"
	"github.com/antoniojosev/amnesia/internal/hub"
)

// plazoSnapshot es lo más que dura guardar o volver a una copia: un volumen
// grande tarda, pero no para siempre.
const plazoSnapshot = 30 * time.Minute

// PeticionSnapshot es el cuerpo de POST …/entorno/snapshots.
type PeticionSnapshot struct {
	// Tipo es «carpeta» (una carpeta o un archivo del worktree de la tarjeta) o «volumen».
	Tipo string `json:"tipo"`
	// Ruta es relativa al worktree de la tarjeta (tipo carpeta).
	Ruta string `json:"ruta,omitempty"`
	// Volumen es el nombre de un volumen del proyecto Compose del entorno (tipo volumen).
	Volumen string `json:"volumen,omitempty"`
	// Nombre es una etiqueta libre para reconocer la copia (opcional).
	Nombre string `json:"nombre,omitempty"`
}

// RegistrarSnapshots monta las copias de datos del entorno de una tarjeta, con
// la forma de ruta de /api/tarjetas/… y la de /api/tableros/…/tarjetas/…:
//   - GET    …/entorno/snapshots                      copias, uso del tope y fuentes (disponibles o no, con su motivo)
//   - POST   …/entorno/snapshots                      guarda una copia (PeticionSnapshot); 201 con la copia
//   - GET    …/entorno/snapshots/{id}                 una copia
//   - POST   …/entorno/snapshots/{id}/restaurar       vuelve a esa copia; la copia sigue ahí para repetir
//   - DELETE …/entorno/snapshots/{id}                 la borra
//
// Como toda la API, viven detrás de proteger: Host local o permitido y, en
// POST y DELETE, Origin propio; no abren ninguna excepción. La petición solo
// elige una ruta relativa al worktree o el nombre de un volumen, que se validan
// contra los datos del daemon; nunca aporta texto a un comando. Los datos
// externos (un volumen «external», una carpeta fuera del worktree, una base en
// otro servidor) no se copian: aparecen como no disponibles con su motivo y
// pedirlos responde 409. Lo que hay dentro de las copias no sale por aquí.
func RegistrarSnapshots(mux *http.ServeMux, s *app.SnapshotsEntorno) {
	for _, base := range []struct {
		prefijo, tablero string
	}{
		{"/api/tarjetas/{tablero}/{id}/entorno/snapshots", "tablero"},
		{"/api/tableros/{t}/tarjetas/{id}/entorno/snapshots", "t"},
	} {
		campo := base.tablero
		ids := func(r *http.Request) (string, string) { return r.PathValue(campo), r.PathValue("id") }

		mux.HandleFunc("GET "+base.prefijo, func(w http.ResponseWriter, r *http.Request) {
			tab, id := ids(r)
			ctx, cancelar := context.WithTimeout(r.Context(), plazoSnapshot)
			defer cancelar()
			st, err := s.Estado(ctx, tab, id)
			respuestaSnapshots(w, http.StatusOK, st, err)
		})
		mux.HandleFunc("POST "+base.prefijo, func(w http.ResponseWriter, r *http.Request) {
			var p PeticionSnapshot
			if !leerCuerpo(w, r, &p, false) {
				return
			}
			tab, id := ids(r)
			ctx, cancelar := context.WithTimeout(r.Context(), plazoSnapshot)
			defer cancelar()
			sn, err := s.Guardar(ctx, tab, id, snapshots.Pedido{Tipo: p.Tipo, Ruta: p.Ruta, Volumen: p.Volumen, Nombre: p.Nombre})
			respuestaSnapshots(w, http.StatusCreated, sn, err)
		})
		mux.HandleFunc("GET "+base.prefijo+"/{snap}", func(w http.ResponseWriter, r *http.Request) {
			tab, id := ids(r)
			sn, err := s.Copia(r.Context(), tab, id, r.PathValue("snap"))
			respuestaSnapshots(w, http.StatusOK, sn, err)
		})
		mux.HandleFunc("POST "+base.prefijo+"/{snap}/restaurar", func(w http.ResponseWriter, r *http.Request) {
			var vacio struct{}
			if !leerCuerpo(w, r, &vacio, true) {
				return
			}
			tab, id := ids(r)
			ctx, cancelar := context.WithTimeout(r.Context(), plazoSnapshot)
			defer cancelar()
			res, err := s.Restaurar(ctx, tab, id, r.PathValue("snap"))
			respuestaSnapshots(w, http.StatusOK, res, err)
		})
		mux.HandleFunc("DELETE "+base.prefijo+"/{snap}", func(w http.ResponseWriter, r *http.Request) {
			tab, id := ids(r)
			if err := s.Borrar(r.Context(), tab, id, r.PathValue("snap")); err != nil {
				respuestaSnapshots(w, http.StatusOK, nil, err)
				return
			}
			st, err := s.Estado(r.Context(), tab, id)
			respuestaSnapshots(w, http.StatusOK, st, err)
		})
	}
}

func respuestaSnapshots(w http.ResponseWriter, codigo int, v any, err error) {
	if err != nil {
		cuerpo := map[string]any{"error": err.Error()}
		switch {
		case errors.Is(err, snapshots.ErrDeshabilitada):
			cuerpo["deshabilitada"] = true // la UI lo muestra apagado, con el motivo
		case errors.Is(err, snapshots.ErrTope):
			cuerpo["tope"] = true
		}
		responder(w, codigoSnapshots(err), cuerpo)
		return
	}
	responder(w, codigo, v)
}

// codigoSnapshots traduce los errores de las copias a códigos HTTP. Lo que pide
// mal quien llama es 4xx; lo que choca con el estado del entorno, 409; lo que el
// host no tiene (Docker), 503.
func codigoSnapshots(err error) int {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return http.StatusGatewayTimeout
	case errors.Is(err, domain.ErrTarjetaNoExiste), errors.Is(err, hub.ErrTableroNoExiste), errors.Is(err, app.ErrSinWorkspace),
		errors.Is(err, snapshots.ErrNoExiste), errors.Is(err, docker.ErrVolumenNoExiste):
		return http.StatusNotFound
	case errors.Is(err, snapshots.ErrFuente), errors.Is(err, archivos.ErrRutaInvalida), errors.Is(err, app.ErrEntornoPeticion):
		return http.StatusBadRequest
	case errors.Is(err, snapshots.ErrDeshabilitada), errors.Is(err, snapshots.ErrTope), errors.Is(err, snapshots.ErrEnUso),
		errors.Is(err, snapshots.ErrSoloLectura), errors.Is(err, snapshots.ErrConflicto),
		errors.Is(err, snapshots.ErrCambio), errors.Is(err, snapshots.ErrJournal):
		return http.StatusConflict
	case errors.Is(err, snapshots.ErrCorrupto):
		return http.StatusUnprocessableEntity
	case errors.Is(err, docker.ErrNoDisponible), errors.Is(err, app.ErrEntornosNoDisponibles):
		return http.StatusServiceUnavailable
	}
	return http.StatusInternalServerError
}
