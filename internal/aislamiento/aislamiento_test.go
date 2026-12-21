package aislamiento

import (
	"os"
	"testing"
)

func TestRevisar(t *testing.T) {
	home := t.TempDir()
	if err := os.Chmod(home, 0o755); err != nil {
		t.Fatal(err)
	}
	hs := Revisar(Datos{AuthPermisivo: true, PermiteRed: true, Home: home, Grupos: []string{"users", "docker", "wheel"}, GOOS: "linux"})
	claves := map[string]string{}
	for _, h := range hs {
		claves[h.Clave] = h.Nivel
	}
	for clave, nivel := range map[string]string{"auth": Riesgo, "docker": Riesgo, "home": Riesgo, "sudo": Aviso, "red": Aviso} {
		if claves[clave] != nivel {
			t.Errorf("%s: %q, quiero %q (%+v)", clave, claves[clave], nivel, hs)
		}
	}
	for i, h := range hs {
		if h.Nivel == Aviso {
			for _, r := range hs[i:] {
				if r.Nivel == Riesgo {
					t.Fatalf("un riesgo después de un aviso: %+v", hs)
				}
			}
			break
		}
	}
	if err := os.Chmod(home, 0o750); err != nil {
		t.Fatal(err)
	}
	if hs := Revisar(Datos{Home: home, Grupos: []string{"users"}, GOOS: "linux"}); len(hs) != 0 {
		t.Fatalf("limpio: %+v", hs)
	}
	if hs := Revisar(Datos{Home: home, Grupos: []string{"docker"}, GOOS: "windows"}); len(hs) != 0 {
		t.Fatalf("en Windows no se mira el sistema: %+v", hs)
	}
}
