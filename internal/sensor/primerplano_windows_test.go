//go:build windows

package sensor

import (
	"os"
	"testing"
)

// No necesitan ConPTY: solo la API de procesos de Windows.

func TestLineaDeComandoEnWindows(t *testing.T) {
	if l := LineaDeComando(os.Getpid()); l == "" {
		t.Fatal("la línea de comando del propio proceso no puede estar vacía")
	}
	if l := LineaDeComando(0); l != "" {
		t.Fatalf("pid 0: %q", l)
	}
}

func TestGrupoPrimerPlanoNoExisteEnWindows(t *testing.T) {
	if !SoportaPrimerPlano {
		t.Fatal("Windows sabe el primer plano (por el árbol de procesos)")
	}
	if _, _, ok := GrupoPrimerPlano(nil); ok {
		t.Fatal("no hay grupos de procesos en Windows")
	}
}
