package entornoapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/coder/websocket"

	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/entorno/manifiesto"
	"github.com/antoniojosev/amnesia/internal/entorno/nivel"
	"github.com/antoniojosev/amnesia/internal/entorno/pruebas"
	"github.com/antoniojosev/amnesia/internal/hub"
)

// maxCuerpoCiclo acota el cuerpo de las peticiones del ciclo: son un par de campos.
const maxCuerpoCiclo = 16 << 10

// origenesPermitidos son los únicos orígenes de navegador que pueden abrir el
// WebSocket del entorno: la propia interfaz, en loopback.
var origenesPermitidos = []string{"127.0.0.1:*", "localhost:*", "[::1]:*", "amnesia.localhost", "amnesia.localhost:*", "*.amnesia.localhost", "*.amnesia.localhost:*"}

// PeticionUp es el cuerpo opcional de POST …/entorno/up.
type PeticionUp struct {
	// Repo es el repo de la tarjeta cuyo entorno se arranca (vacío = el único).
	Repo string `json:"repo,omitempty"`
	// Esperar bloquea la respuesta hasta que el entorno sale de «arrancando».
	Esperar bool `json:"esperar,omitempty"`
}

// PeticionAccion es el cuerpo de POST …/entorno/accion: el nombre de una acción
// del manifiesto. Solo elige; nunca es parte de un comando.
type PeticionAccion struct {
	Nombre string `json:"nombre"`
}

// PeticionTests es el cuerpo opcional de POST …/entorno/tests.
type PeticionTests struct {
	// Repo es el repo de la tarjeta cuyos tests se corren (vacío = el único).
	Repo string `json:"repo,omitempty"`
}

// RegistrarCiclo monta el ciclo de vida del entorno de una tarjeta, con la
// forma de ruta de /api/tarjetas/… y la de /api/tableros/…/tarjetas/…:
//   - POST …/entorno/up       arranca el entorno según el manifiesto del repo (cuerpo opcional: PeticionUp)
//   - POST …/entorno/down     lo apaga; los datos se conservan
//   - POST …/entorno/destroy  lo apaga y borra sus datos y lo que amnesia guardó de él
//   - POST …/entorno/accion   ejecuta una acción del manifiesto (cuerpo: PeticionAccion)
//   - POST …/entorno/tests    corre el comando tests: del manifiesto en el worktree de la tarjeta y responde app.ResultadoTests
//     (cuerpo opcional: PeticionTests); bloquea hasta que terminan y deja el resultado en la memoria y en la bitácora
//   - GET  …/entorno/ws       WebSocket: primero el entorno completo, luego un mensaje por cada cambio de estado
//   - …/entorno/base y …/entorno/comparar: la base de comparación (E3.6), ver registrarComparar
//
// Todas menos tests responden domain.Entorno (la misma respuesta que GET
// …/entorno, ya con el estado nuevo). Como toda la API, viven detrás de proteger: Host local o
// permitido y, en los POST, Origin propio; el WebSocket valida además el Origin
// de su handshake. Ninguna abre excepciones. El cuerpo nunca aporta texto a un
// comando: lo que se ejecuta sale del manifiesto del workspace.
func RegistrarCiclo(mux *http.ServeMux, en *app.Entornos) {
	registrarComparar(mux, en)
	for _, base := range []struct {
		prefijo, tablero string
	}{
		{"/api/tarjetas/{tablero}/{id}/entorno", "tablero"},
		{"/api/tableros/{t}/tarjetas/{id}/entorno", "t"},
	} {
		campo := base.tablero
		ids := func(r *http.Request) (string, string) { return r.PathValue(campo), r.PathValue("id") }

		mux.HandleFunc("POST "+base.prefijo+"/up", func(w http.ResponseWriter, r *http.Request) {
			var p PeticionUp
			if !leerCuerpo(w, r, &p, true) {
				return
			}
			tab, id := ids(r)
			res, err := en.Up(r.Context(), app.PeticionEntorno{Tablero: tab, Tarjeta: id, Repo: p.Repo, Esperar: p.Esperar})
			respuestaCiclo(w, res, err)
		})
		mux.HandleFunc("POST "+base.prefijo+"/down", func(w http.ResponseWriter, r *http.Request) {
			if !leerCuerpo(w, r, &struct{}{}, true) {
				return
			}
			tab, id := ids(r)
			res, err := en.Down(r.Context(), tab, id)
			respuestaCiclo(w, res, err)
		})
		mux.HandleFunc("POST "+base.prefijo+"/destroy", func(w http.ResponseWriter, r *http.Request) {
			if !leerCuerpo(w, r, &struct{}{}, true) {
				return
			}
			tab, id := ids(r)
			res, err := en.Destroy(r.Context(), tab, id)
			respuestaCiclo(w, res, err)
		})
		mux.HandleFunc("POST "+base.prefijo+"/accion", func(w http.ResponseWriter, r *http.Request) {
			var p PeticionAccion
			if !leerCuerpo(w, r, &p, false) {
				return
			}
			tab, id := ids(r)
			res, err := en.Accion(r.Context(), tab, id, p.Nombre)
			respuestaCiclo(w, res, err)
		})
		mux.HandleFunc("POST "+base.prefijo+"/tests", func(w http.ResponseWriter, r *http.Request) {
			var p PeticionTests
			if !leerCuerpo(w, r, &p, true) {
				return
			}
			tab, id := ids(r)
			res, err := en.Tests(r.Context(), app.PeticionTests{Tablero: tab, Tarjeta: id, Repo: p.Repo})
			if err != nil {
				responder(w, codigoCiclo(err), map[string]string{"error": err.Error()})
				return
			}
			responder(w, http.StatusOK, res)
		})
		mux.HandleFunc("GET "+base.prefijo+"/ws", func(w http.ResponseWriter, r *http.Request) {
			tab, id := ids(r)
			servirEstado(w, r, en, tab, id)
		})
	}
}

// leerCuerpo decodifica el cuerpo JSON de la petición (sin campos desconocidos,
// con tope). Si opcional, un cuerpo vacío vale. Responde 400 y devuelve false si no sirve.
func leerCuerpo(w http.ResponseWriter, r *http.Request, v any, opcional bool) bool {
	return leerCuerpoMax(w, r, v, opcional, maxCuerpoCiclo)
}

// leerCuerpoMax es leerCuerpo con otro tope de tamaño.
func leerCuerpoMax(w http.ResponseWriter, r *http.Request, v any, opcional bool, max int64) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, max))
	dec.DisallowUnknownFields()
	err := dec.Decode(v)
	if errors.Is(err, io.EOF) && opcional {
		return true
	}
	if err == nil {
		if _, err = dec.Token(); errors.Is(err, io.EOF) {
			return true
		}
		responder(w, http.StatusBadRequest, map[string]string{"error": "cuerpo inválido: sobra contenido tras el JSON"})
		return false
	}
	responder(w, http.StatusBadRequest, map[string]string{"error": "cuerpo inválido: " + motivoJSON(err)})
	return false
}

func respuestaCiclo(w http.ResponseWriter, res domain.Entorno, err error) {
	if err != nil {
		responder(w, codigoCiclo(err), map[string]string{"error": err.Error()})
		return
	}
	responder(w, http.StatusOK, res)
}

// codigoCiclo traduce los errores del ciclo de vida a códigos HTTP: lo que pide
// mal quien llama es 4xx; lo que el host no tiene, 503; lo demás, 500.
func codigoCiclo(err error) int {
	switch {
	case errors.Is(err, domain.ErrTarjetaNoExiste), errors.Is(err, hub.ErrTableroNoExiste),
		errors.Is(err, app.ErrSinWorkspace), errors.Is(err, manifiesto.ErrNoExiste):
		return http.StatusNotFound
	case errors.Is(err, manifiesto.ErrInvalido), errors.Is(err, app.ErrEntornoPeticion), errors.Is(err, app.ErrSolicitudEntorno):
		return http.StatusBadRequest
	case errors.Is(err, app.ErrEntornoSinWorktree), errors.Is(err, app.ErrEntornoSinManifiesto), errors.Is(err, app.ErrEntornoNoCorre), errors.Is(err, app.ErrEntornoOtroRepo), errors.Is(err, nivel.ErrRecetaApagada),
		errors.Is(err, app.ErrTestsSinComando), errors.Is(err, app.ErrTestsEnCurso):
		return http.StatusConflict
	case errors.Is(err, nivel.ErrAccionFallo), errors.Is(err, pruebas.ErrNoArranco):
		return http.StatusUnprocessableEntity
	case errors.Is(err, app.ErrEntornosNoDisponibles), errors.Is(err, nivel.ErrNoDisponible):
		return http.StatusServiceUnavailable
	}
	return http.StatusInternalServerError
}

// servirEstado es el WebSocket del entorno: el entorno completo al conectar y
// después un mensaje (domain.Entorno) por cada cambio de estado de lo que amnesia
// lanza. Los observados no se reenvían: se consultan con GET …/entorno.
func servirEstado(w http.ResponseWriter, r *http.Request, en *app.Entornos, tablero, tarjeta string) {
	inicial, cambios, cancelar, err := en.Seguir(r.Context(), tablero, tarjeta)
	if err != nil {
		responder(w, codigoCiclo(err), map[string]string{"error": err.Error()})
		return
	}
	defer cancelar()
	c, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		OriginPatterns:  origenesPermitidos,
		CompressionMode: websocket.CompressionDisabled,
	})
	if err != nil {
		return // Accept ya respondió
	}
	defer c.CloseNow()
	ctx := c.CloseRead(r.Context()) // descarta lo que mande el cliente y se cancela al cerrarse
	enviar := func(e domain.Entorno) bool {
		b, err := json.Marshal(e)
		if err != nil {
			_ = c.Close(websocket.StatusInternalError, "entorno no serializable")
			return false
		}
		wctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		return c.Write(wctx, websocket.MessageText, b) == nil
	}
	if !enviar(inicial) {
		return
	}
	for {
		select {
		case <-ctx.Done():
			return
		case e, ok := <-cambios:
			if !ok || !enviar(e) {
				return
			}
		}
	}
}
