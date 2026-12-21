package workspace

import (
	"fmt"
	"strings"

	"gopkg.in/yaml.v3"
)

// PrefijoLibre propone el prefijo del tablero de un workspace que no tiene: las
// letras y dígitos de su nombre en mayúsculas (de 2 a 8, empezando por letra) y,
// si otro workspace ya lo usa, con un número al final.
func PrefijoLibre(nombre string, existentes []Workspace) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(nombre) {
		if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9' && b.Len() > 0) {
			b.WriteRune(r)
		}
	}
	base := b.String()
	if len(base) > 6 {
		base = base[:6]
	}
	if len(base) < 2 {
		base = "WS"
	}
	usado := func(p string) bool {
		for _, e := range existentes {
			if strings.EqualFold(e.Tablero.Prefijo, p) || e.Tablero.ID == strings.ToLower(p) {
				return true
			}
		}
		return false
	}
	if !usado(base) {
		return base
	}
	for n := 2; n < 100; n++ {
		if p := fmt.Sprintf("%s%d", base, n); !usado(p) && prefijoRe.MatchString(p) {
			return p
		}
	}
	return base
}

// FijarTablero anota en el yaml del workspace nombre (dentro de dir) su tablero.
// Solo para uno que no tiene: no cambia el de uno que ya lo declara.
func FijarTablero(dir, nombre string, t Tablero) error {
	if !prefijoRe.MatchString(t.Prefijo) || t.ID != strings.ToLower(t.Prefijo) {
		return fmt.Errorf("%w: tablero %q/%q no válido", ErrInvalido, t.ID, t.Prefijo)
	}
	return editarYAML(dir, nombre, func(raiz *yaml.Node) error {
		if v := valor(raiz, "board"); v != nil {
			if id := valor(v, "id"); id != nil && strings.TrimSpace(id.Value) != "" {
				return fmt.Errorf("%w: el workspace %s ya tiene tablero (%s)", ErrDuplicado, nombre, id.Value)
			}
		}
		quitarClave(raiz, "board")
		var n yaml.Node
		if err := n.Encode(t); err != nil {
			return err
		}
		raiz.Content = append(raiz.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "board"}, &n)
		return nil
	})
}
