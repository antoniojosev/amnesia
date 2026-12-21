package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/hub"
)

// /api/yo dice si la persona la eligió alguien o es la del sistema (onboarding).
func TestYoDiceSiLaPersonaEsPorDefecto(t *testing.T) {
	for _, porDefecto := range []bool{true, false} {
		h, err := hub.Abrir(context.Background(), hub.NewMemStore())
		if err != nil {
			t.Fatal(err)
		}
		mux := http.NewServeMux()
		Registrar(mux, Dependencias{Servicio: app.NuevoServicio(h), Hub: h, Persona: "ana", Host: "pc", PersonaPorDefecto: porDefecto})
		s := httptest.NewServer(mux)
		res, err := http.Get(s.URL + "/api/yo")
		if err != nil {
			t.Fatal(err)
		}
		var yo struct {
			Persona           string `json:"persona"`
			Host              string `json:"host"`
			PersonaPorDefecto bool   `json:"persona_por_defecto"`
		}
		_ = json.NewDecoder(res.Body).Decode(&yo)
		res.Body.Close()
		s.Close()
		if yo.Persona != "ana" || yo.Host != "pc" || yo.PersonaPorDefecto != porDefecto {
			t.Errorf("porDefecto=%v: %+v", porDefecto, yo)
		}
	}
}
