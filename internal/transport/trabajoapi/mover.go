package trabajoapi

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/workspace"
)

// PeticionMover es el cuerpo de POST .../repo.
type PeticionMover struct {
	Repo      string `json:"repo"`
	Rama      string `json:"rama,omitempty"`
	Base      string `json:"base,omitempty"`
	Confirmar bool   `json:"confirmar,omitempty"` // mover aunque el worktree que se deja tenga cambios sin commit
	SinSesion bool   `json:"sin_sesion,omitempty"`
	Modelo    string `json:"modelo,omitempty"`
}

// registrarMover monta POST /api/tableros/{t}/tarjetas/{id}/repo: muda la
// tarjeta a otro repo con su conversación resumida (app.MoverDeRepo). Si el
// worktree que se deja tiene cambios sin commit y no se confirmó, responde 409
// con {"error", "sin_commit": {"worktree", "archivos"}}.
func registrarMover(mux *http.ServeMux, tr *app.Trabajo, persona string) {
	mux.HandleFunc("POST /api/tableros/{t}/tarjetas/{id}/repo", func(w http.ResponseWriter, r *http.Request) {
		var p PeticionMover
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&p); err != nil {
			responder(w, http.StatusBadRequest, map[string]string{"error": "cuerpo inválido"})
			return
		}
		res, err := tr.MoverDeRepo(r.Context(), app.PeticionMover{
			Tablero: r.PathValue("t"), Tarjeta: r.PathValue("id"), Repo: p.Repo, Rama: p.Rama, Base: p.Base,
			Confirmar: p.Confirmar, SinSesion: p.SinSesion, Modelo: p.Modelo, Autor: autor(r, persona),
		})
		if err == nil {
			responder(w, http.StatusOK, res)
			return
		}
		var sc *app.CambiosSinCommit
		switch {
		case errors.As(err, &sc):
			responder(w, http.StatusConflict, map[string]any{"error": err.Error(),
				"sin_commit": map[string]any{"worktree": sc.Worktree, "archivos": sc.Archivos}})
		case errors.Is(err, domain.ErrTarjetaNoExiste), errors.Is(err, app.ErrSinWorkspace):
			responder(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		case errors.Is(err, app.ErrPeticionSesion), errors.Is(err, workspace.ErrInvalido):
			responder(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		default:
			responder(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		}
	})
}
