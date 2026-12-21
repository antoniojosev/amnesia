package memoria

import (
	"strings"
	"testing"

	"github.com/antoniojosev/amnesia/internal/domain"
)

func TestRecortarTurno(t *testing.T) {
	grande := domain.Turno{N: 1, Prompt: strings.Repeat("p", MaxPrompt+50), Respuesta: strings.Repeat("r", MaxRespuesta+50)}
	got := RecortarTurno(grande)
	if len(got.Prompt) > MaxPrompt+len("…") || len(got.Respuesta) > MaxRespuesta+len("…") || !strings.HasSuffix(got.Respuesta, "…") {
		t.Fatalf("sin recortar: %d %d", len(got.Prompt), len(got.Respuesta))
	}
}

func TestIDArchivoValido(t *testing.T) {
	for id, ok := range map[string]bool{
		"5e1b0001-0000-4000-8000-000000000001": true, "abc_1": true, "agent-x": true,
		"": false, ".oculto": false, "a/b": false, "..": false, "a b": false, "-x": false,
	} {
		if IDArchivoValido(id) != ok {
			t.Errorf("IDArchivoValido(%q) debía ser %v", id, ok)
		}
	}
}
