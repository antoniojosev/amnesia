package trabajoapi

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/antoniojosev/amnesia/internal/ramas"
	"github.com/antoniojosev/amnesia/internal/workspace"
)

// Sugeridor propone tipo y slug de rama (ramas.Servicio).
type Sugeridor interface {
	Sugerir(ctx context.Context, titulo, spec string, env []string) ramas.Sugerencia
}

// PuenteWorkspaces da el workspace de un tablero (app.Trabajo).
type PuenteWorkspaces interface {
	Workspace(tablero string) (workspace.Workspace, bool)
}

// PeticionSugerirRama es el cuerpo de POST /api/tableros/{t}/sugerir-rama.
type PeticionSugerirRama struct {
	Titulo string `json:"titulo"`
	Spec   string `json:"spec,omitempty"`
	Repo   string `json:"repo,omitempty"`
	// Tipo fuerza el tipo (el usuario lo eligió): se recalcula la rama con el mismo slug.
	Tipo string `json:"tipo,omitempty"`
	// ID es el de la tarjeta (el siguiente, si aún no existe): la rama sale tal como la armará Preparar.
	ID string `json:"id,omitempty"`
}

// RespuestaSugerirRama: la rama es la plantilla del workspace con el slug sin id.
type RespuestaSugerirRama struct {
	Tipo   string `json:"tipo"`
	Slug   string `json:"slug"`
	Rama   string `json:"rama"`
	Origen string `json:"origen"` // "ia" | "heuristica"
}

// RegistrarSugerencias monta POST /api/tableros/{t}/sugerir-rama.
func RegistrarSugerencias(mux *http.ServeMux, s Sugeridor, wss PuenteWorkspaces) {
	mux.HandleFunc("POST /api/tableros/{t}/sugerir-rama", func(w http.ResponseWriter, r *http.Request) {
		var p PeticionSugerirRama
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&p); err != nil {
			responder(w, http.StatusBadRequest, map[string]string{"error": "cuerpo inválido"})
			return
		}
		if strings.TrimSpace(p.Titulo) == "" {
			responder(w, http.StatusBadRequest, map[string]string{"error": "falta el título"})
			return
		}
		ws, ok := wss.Workspace(r.PathValue("t"))
		var env []string
		if ok {
			env = workspace.EntornoProceso(ws, nil)
		} else {
			env = workspace.EntornoMinimo(nil)
			ws.Worktrees.Rama = "{tipo}/{slug}"
		}
		if p.Tipo != "" && !workspace.TipoValido(p.Tipo) {
			responder(w, http.StatusBadRequest, map[string]string{"error": "tipo no válido"})
			return
		}
		sug := s.Sugerir(r.Context(), p.Titulo, p.Spec, env)
		if p.Tipo != "" {
			sug.Tipo = p.Tipo
		}
		responder(w, http.StatusOK, RespuestaSugerirRama{
			Tipo: sug.Tipo, Slug: sug.Slug, Origen: sug.Origen,
			Rama: workspace.ResolverRama(ws, p.Repo, workspace.Slug(p.ID, sug.Slug), p.ID, sug.Tipo),
		})
	})
}
