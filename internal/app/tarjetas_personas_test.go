package app

import (
	"context"
	"testing"

	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/hub"
)

// Un tablero creado por un daemon sin persona no guarda una persona vacía.
func TestNuevoTableroDescartaPersonasVacias(t *testing.T) {
	h, err := hub.Abrir(context.Background(), hub.NewMemStore())
	if err != nil {
		t.Fatal(err)
	}
	def, err := NuevoServicio(h).NuevoTablero(context.Background(), "prb", "prb", "Prueba", []string{"", "  ", "ana"},
		domain.Autor{Tipo: domain.AutorPersona, ID: "ana"})
	if err != nil {
		t.Fatal(err)
	}
	if len(def.Personas) != 1 || def.Personas[0] != "ana" {
		t.Fatalf("personas: %q", def.Personas)
	}
}
