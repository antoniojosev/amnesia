package workspace

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestPrefijoLibre(t *testing.T) {
	existentes := []Workspace{{Tablero: Tablero{ID: "acme", Prefijo: "ACME"}}, {Tablero: Tablero{ID: "acme2", Prefijo: "ACME2"}}}
	casos := []struct {
		nombre string
		quiero string
	}{
		{"nimbo", "NIMBO"},
		{"mi-empresa-grande", "MIEMPR"},
		{"acme", "ACME3"},
		{"x", "WS"},
		{"9-vidas", "VIDAS"},
	}
	for _, c := range casos {
		got := PrefijoLibre(c.nombre, existentes)
		if got != c.quiero || !prefijoRe.MatchString(got) {
			t.Errorf("PrefijoLibre(%q) = %q, quiero %q", c.nombre, got, c.quiero)
		}
	}
}

func TestFijarTablero(t *testing.T) {
	dir := t.TempDir()
	orig := "# sin tablero\nname: suelto\nroot: /home/a/suelto\n"
	ruta := filepath.Join(dir, "suelto.yaml")
	if err := os.WriteFile(ruta, []byte(orig), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := FijarTablero(dir, "suelto", Tablero{ID: "sue", Prefijo: "SUE"}); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(ruta)
	var ws Workspace
	if err := yaml.Unmarshal(b, &ws); err != nil {
		t.Fatal(err)
	}
	if ws.Tablero.ID != "sue" || ws.Tablero.Prefijo != "SUE" || !strings.Contains(string(b), "# sin tablero") {
		t.Fatalf("yaml: %s", b)
	}
	if err := FijarTablero(dir, "suelto", Tablero{ID: "otro", Prefijo: "OTRO"}); !errors.Is(err, ErrDuplicado) {
		t.Fatalf("uno que ya tiene tablero no se cambia: %v", err)
	}
	if err := FijarTablero(dir, "suelto", Tablero{ID: "x", Prefijo: "y"}); !errors.Is(err, ErrInvalido) {
		t.Fatalf("tablero inválido: %v", err)
	}
	if err := FijarTablero(dir, "nada", Tablero{ID: "nad", Prefijo: "NAD"}); !errors.Is(err, ErrNoExiste) {
		t.Fatalf("workspace que no existe: %v", err)
	}
}
