package trabajoapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/workspace"
)

// cabeceraAutor dice quién hace la petición (la misma que usa httpapi).
const cabeceraAutor = "X-Amnesia-Autor"

// errAutorInvalido: la cabecera de autor no tiene la forma persona:<id> ni agente:<sesión>:<persona>.
var errAutorInvalido = errors.New("cabecera " + cabeceraAutor + " inválida: usa persona:<id> o agente:<sesion>:<persona>")

// autorEstricto lee quién pide. Sin cabecera, la persona del daemon. A diferencia
// de autor, no toma por persona una cabecera que no entiende ni una de agente:
// integrar solo es de personas y nunca debe colarse un agente como una.
func autorEstricto(r *http.Request, persona string) (domain.Autor, error) {
	v := strings.TrimSpace(r.Header.Get(cabeceraAutor))
	if v == "" {
		return domain.Autor{Tipo: domain.AutorPersona, ID: persona}, nil
	}
	p := strings.Split(v, ":")
	switch {
	case len(p) == 2 && p[0] == "persona" && p[1] != "":
		return domain.Autor{Tipo: domain.AutorPersona, ID: p[1]}, nil
	case len(p) == 3 && p[0] == "agente" && p[1] != "" && p[2] != "":
		return domain.Autor{Tipo: domain.AutorAgente, ID: p[1], Persona: p[2]}, nil
	}
	return domain.Autor{}, errAutorInvalido
}

// registrarIntegrar monta, detrás de proteger como el resto de la API (ver
// internal/daemon/proteger.go):
//   - POST /api/tableros/{t}/tarjetas/{id}/integrar         integra la subtarea {id} en su madre: git merge --no-ff de
//     su rama en el worktree de la madre. Solo una persona (un agente recibe 403). Responde app.ResultadoIntegrar:
//     estado integrada | ya-integrada | conflicto (con los archivos y la ruta de la vista Git de la madre). Con
//     conflicto el merge queda a medias en la madre; resuelto, volver a llamarla lo concluye.
//   - POST /api/tableros/{t}/tarjetas/{id}/integrar/relevo  pasa el conflicto a un agente: arma el relevo de la madre
//     con los archivos en conflicto (app.Relevo). Mismo control de autor.
func registrarIntegrar(mux *http.ServeMux, tr *app.Trabajo, persona string) {
	// El merge puede correr hooks del repo: el ReadTimeout del servidor no debe
	// cortar la conexión a los 30 s. Y si el cliente se va a mitad (cierra la
	// pestaña, se corta el proxy), git no debe morir con el contexto de la petición:
	// un merge o un commit cortado deja un index.lock o una fusión a medias. El
	// límite lo pone app.Trabajo con su propio tiempo máximo.
	sinLimite := func(w http.ResponseWriter) { _ = http.NewResponseController(w).SetReadDeadline(time.Time{}) }
	sinCancelar := func(r *http.Request) context.Context { return context.WithoutCancel(r.Context()) }
	mux.HandleFunc("POST /api/tableros/{t}/tarjetas/{id}/integrar", func(w http.ResponseWriter, r *http.Request) {
		a, err := autorEstricto(r, persona)
		if err != nil {
			responder(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		sinLimite(w)
		res, err := tr.Integrar(sinCancelar(r), app.PeticionIntegrar{Tablero: r.PathValue("t"), Tarjeta: r.PathValue("id"), Autor: a})
		if err != nil {
			responderErrorIntegrar(w, err)
			return
		}
		responder(w, http.StatusOK, res)
	})
	mux.HandleFunc("POST /api/tableros/{t}/tarjetas/{id}/integrar/relevo", func(w http.ResponseWriter, r *http.Request) {
		a, err := autorEstricto(r, persona)
		if err != nil {
			responder(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		sinLimite(w)
		res, err := tr.RelevoDeConflicto(sinCancelar(r), app.PeticionIntegrar{Tablero: r.PathValue("t"), Tarjeta: r.PathValue("id"), Autor: a})
		if err != nil {
			responderErrorIntegrar(w, err)
			return
		}
		responder(w, http.StatusOK, res)
	})
}

// responderErrorIntegrar traduce los errores de integrar: 403 si pide un agente,
// 404 si no existe la tarjeta o el workspace, 409 si el estado del worktree no
// deja integrar, 422 si la tarjeta no es una subtarea.
func responderErrorIntegrar(w http.ResponseWriter, err error) {
	codigo := http.StatusInternalServerError
	switch {
	case errors.Is(err, domain.ErrSoloPersona):
		codigo = http.StatusForbidden
	case errors.Is(err, domain.ErrTarjetaNoExiste), errors.Is(err, app.ErrSinWorkspace):
		codigo = http.StatusNotFound
	case errors.Is(err, app.ErrIntegrarNoPosible):
		codigo = http.StatusConflict
	case errors.Is(err, app.ErrIntegrarSinMadre):
		codigo = http.StatusUnprocessableEntity
	case errors.Is(err, workspace.ErrInvalido), errors.Is(err, app.ErrPeticionMemoria), errors.Is(err, app.ErrPeticionSesion):
		codigo = http.StatusBadRequest
	case errors.Is(err, app.ErrSinMemoria):
		codigo = http.StatusServiceUnavailable
	}
	msg := err.Error()
	if codigo == http.StatusInternalServerError {
		msg = fmt.Sprintf("integrar: %s", msg)
	}
	responder(w, codigo, map[string]string{"error": msg})
}
