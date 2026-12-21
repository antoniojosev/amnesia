package trabajoapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/antoniojosev/amnesia/internal/ramas"
	"github.com/antoniojosev/amnesia/internal/workspace"
)

type clasifFalso struct{}

func (clasifFalso) Clasificar(context.Context, ramas.Entrada) (string, string, error) {
	return "fix", "mapa por estado", nil
}

type wsFalso map[string]workspace.Workspace

func (m wsFalso) Workspace(t string) (workspace.Workspace, bool) { ws, ok := m[t]; return ws, ok }

func TestSugerirRama(t *testing.T) {
	mux := http.NewServeMux()
	RegistrarSugerencias(mux, &ramas.Servicio{Clasificador: clasifFalso{}},
		wsFalso{"per": {Worktrees: workspace.Worktrees{Rama: "{tipo}/{slug}"}}})
	pedir := func(t, cuerpo string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest("POST", "/api/tableros/"+t+"/sugerir-rama", strings.NewReader(cuerpo)))
		return rec
	}
	if rec := pedir("per", `{"titulo":"Mapa roto"}`); rec.Code != 200 ||
		!strings.Contains(rec.Body.String(), `"rama":"fix/mapa-por-estado"`) || !strings.Contains(rec.Body.String(), `"origen":"ia"`) {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if rec := pedir("otro", `{"titulo":"x"}`); !strings.Contains(rec.Body.String(), `"rama":"fix/mapa-por-estado"`) {
		t.Fatalf("sin workspace: %s", rec.Body)
	}
	if rec := pedir("per", `{"titulo":"Mapa roto","tipo":"docs"}`); !strings.Contains(rec.Body.String(), `"rama":"docs/mapa-por-estado"`) {
		t.Fatalf("tipo forzado: %s", rec.Body)
	}
	if rec := pedir("per", `{"titulo":"Mapa roto","id":"PER-012"}`); !strings.Contains(rec.Body.String(), `"rama":"fix/per-012-mapa-por-estado"`) {
		t.Fatalf("con id: %s", rec.Body)
	}
	if rec := pedir("per", `{"titulo":"x","tipo":"zzz"}`); rec.Code != 400 {
		t.Fatalf("tipo inválido: %d", rec.Code)
	}
	if rec := pedir("per", `{"titulo":" "}`); rec.Code != 400 {
		t.Fatalf("sin título: %d", rec.Code)
	}
}
