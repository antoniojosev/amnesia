package app

import (
	"strings"
	"testing"
)

// amnesia es un producto público: el prompt que recibe el Claude de cada
// usuario no nombra a su autor ni nada de su máquina.
func TestPromptAsistenteNoNombraAPersonasNiMaquinas(t *testing.T) {
	for _, prohibido := range []string{"Olga", "Nimbo", "Mateo", "Ubuntu-Trabajo"} {
		if strings.Contains(PromptAsistente, prohibido) {
			t.Errorf("PromptAsistente contiene %q", prohibido)
		}
	}
	if !strings.Contains(PromptAsistente, "el usuario lanza sesiones") {
		t.Error("el prompt habla del usuario, no de una persona concreta")
	}
}
