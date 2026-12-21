package workspace

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNombreDeURL(t *testing.T) {
	ok := map[string]string{
		"git@github.com:acme/api.git":       "api",
		"https://github.com/acme/web":       "web",
		"https://github.com/acme/libs.git/": "libs",
		"ssh://git@host/x/y.z.git":          "y.z",
	}
	for u, want := range ok {
		if got, err := NombreDeURL(u); err != nil || got != want {
			t.Errorf("%s = %q, %v", u, got, err)
		}
	}
	for _, u := range []string{"", "--upload-pack=x", "-c core.x=y", "ext::sh -c id", "file:///etc", "/tmp/x", "https://h/ a", "https://h/.."} {
		if _, err := NombreDeURL(u); !errors.Is(err, ErrInvalido) {
			t.Errorf("%q debía ser inválida: %v", u, err)
		}
	}
	for _, n := range []string{"", ".x", "-x", "a/b", "a b", "..", "a..b"} {
		if NombreRepoValido(n) {
			t.Errorf("nombre %q no debería valer", n)
		}
	}
}

func TestRamaValida(t *testing.T) {
	for _, r := range []string{"feat/per-1-x", "qa", "fix_1.2"} {
		if !RamaValida(r) {
			t.Errorf("%q debía valer", r)
		}
	}
	for _, r := range []string{"", "-x", "a b", "a..b", "a//b", "a/", "x.lock", "a~b", "a:b"} {
		if RamaValida(r) {
			t.Errorf("%q no debía valer", r)
		}
	}
}

const yamlBase = `# workspace a mano
name: acme
root: /x
repos:
  managed: [vitrina]   # los de trabajo
  context: []
board:
  id: acm
`

func TestAnadirRepoConservaComentarios(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "otro.yaml"), []byte("name: otro\nrepos:\n  managed: [z]\n"), 0o600)
	ruta := filepath.Join(dir, "acme.yaml")
	os.WriteFile(ruta, []byte(yamlBase), 0o600)

	if err := AnadirRepo(dir, "acme", "web", PapelTrabajo); err != nil {
		t.Fatal(err)
	}
	if err := AnadirRepo(dir, "acme", "docs", PapelContexto); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(ruta)
	s := string(b)
	for _, quiero := range []string{"# workspace a mano", "# los de trabajo", "web", "docs", "id: acm"} {
		if !strings.Contains(s, quiero) {
			t.Errorf("falta %q en:\n%s", quiero, s)
		}
	}
	ws, err := Cargar(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range ws {
		switch w.Nombre {
		case "acme":
			if strings.Join(w.Repos.Gestionados, ",") != "vitrina,web" || strings.Join(w.Repos.Contexto, ",") != "docs" {
				t.Errorf("repos: %+v", w.Repos)
			}
		case "otro":
			if len(w.Repos.Gestionados) != 1 {
				t.Errorf("otro tocado: %+v", w.Repos)
			}
		}
	}
	if err := AnadirRepo(dir, "acme", "web", PapelContexto); !errors.Is(err, ErrDuplicado) {
		t.Errorf("duplicado: %v", err)
	}
	if err := AnadirRepo(dir, "nada", "x", PapelTrabajo); !errors.Is(err, ErrNoExiste) {
		t.Errorf("no existe: %v", err)
	}
	if err := AnadirRepo(dir, "acme", "x", "raro"); !errors.Is(err, ErrInvalido) {
		t.Errorf("papel: %v", err)
	}
	if ents, _ := os.ReadDir(dir); len(ents) != 2 {
		t.Errorf("quedaron temporales: %v", ents)
	}
}

func TestAnadirRepoCreaListasAusentes(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "a.yaml"), []byte("name: a\n"), 0o600)
	if err := AnadirRepo(dir, "a", "r", PapelContexto); err != nil {
		t.Fatal(err)
	}
	ws, _ := Cargar(dir)
	if len(ws) != 1 || len(ws[0].Repos.Contexto) != 1 {
		t.Fatalf("%+v", ws)
	}
}
