package workspace

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestNombreProyectoClaude(t *testing.T) {
	for in, want := range map[string]string{
		"/home/ana-dev/proyectos/central":                         "-home-ana-dev-proyectos-central",
		"/home/a/proyectos/tienda/tienda-web/.claude/worktrees/x": "-home-a-proyectos-tienda-tienda-web--claude-worktrees-x",
		"/home/a/mi_carpeta":                                      "-home-a-mi-carpeta",
	} {
		if got := NombreProyectoClaude(in); got != want {
			t.Errorf("%s: %s (quería %s)", in, got, want)
		}
	}
}

func TestContextoSeguro(t *testing.T) {
	home := t.TempDir()
	ctx := filepath.Join(home, "central")
	repo := filepath.Join(home, "proyectos", "api")
	for _, d := range []string{ctx, filepath.Join(repo, ".git"), filepath.Join(repo, "docs")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	afuera := t.TempDir()

	if c, err := ContextoSeguro(ctx, home); err != nil || c != ctx {
		t.Fatalf("carpeta válida: %q %v", c, err)
	}
	if c, err := ContextoSeguro("", home); err != nil || c != "" {
		t.Fatalf("vacía quita la carpeta: %q %v", c, err)
	}
	for nombre, c := range map[string]string{
		"relativa":    "central",
		"no existe":   filepath.Join(home, "nada"),
		"el home":     home,
		"fuera":       afuera,
		"un repo":     repo,
		"dentro repo": filepath.Join(repo, "docs"),
	} {
		if _, err := ContextoSeguro(c, home); !errors.Is(err, ErrInvalido) {
			t.Errorf("%s: debió rechazarse (%v)", nombre, err)
		}
	}
}

func TestCarpetaYMemoriaContexto(t *testing.T) {
	home := t.TempDir()
	real := filepath.Join(home, "proyectos", "central")
	if err := os.MkdirAll(real, 0o755); err != nil {
		t.Fatal(err)
	}
	enlace := filepath.Join(home, "central")
	if err := os.Symlink(real, enlace); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(home, ".claude-x")
	ws := Workspace{Contexto: Contexto{Carpeta: enlace}, Identidad: Identidad{ClaudeConfigDir: cfg}}
	if got := ws.CarpetaContexto(); got != real {
		t.Fatalf("se resuelve el enlace: %q", got)
	}
	if ws.MemoriaContexto() != "" {
		t.Fatal("sin memoria compartida no hay carpeta de memoria")
	}
	ws.Contexto.MemoriaCompartida = true
	if got, want := ws.MemoriaContexto(), filepath.Join(cfg, "projects", NombreProyectoClaude(real), "memory"); got != want {
		t.Fatalf("memoria: %q (quería %q)", got, want)
	}
	ws.Contexto.Carpeta = filepath.Join(home, "borrada")
	if ws.CarpetaContexto() != "" || ws.MemoriaContexto() != "" {
		t.Fatal("una carpeta que ya no existe no se hereda")
	}
}

func TestFijarContextoConservaElYAML(t *testing.T) {
	dir := t.TempDir()
	orig := "# Workspace nimbo: la identidad es la distro.\nname: nimbo\nroot: /home/a/nimbo/repos\nrepos:\n  managed: [vitrina, brujula]\n  context: []\n"
	ruta := filepath.Join(dir, "nimbo.yaml")
	if err := os.WriteFile(ruta, []byte(orig), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := FijarContexto(dir, "nimbo", Contexto{Carpeta: "/home/a/nimbo"}); err != nil {
		t.Fatal(err)
	}
	// Otra vez, con memoria: reemplaza el bloque, no lo duplica.
	if err := FijarContexto(dir, "nimbo", Contexto{Carpeta: "/home/a/nimbo", MemoriaCompartida: true}); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(ruta)
	if !strings.Contains(string(b), "# Workspace nimbo") || strings.Count(string(b), "context:") != 2 { // repos.context + el bloque
		t.Fatalf("yaml: %s", b)
	}
	var ws Workspace
	if err := yaml.Unmarshal(b, &ws); err != nil {
		t.Fatal(err)
	}
	if ws.Contexto.Carpeta != "/home/a/nimbo" || !ws.Contexto.MemoriaCompartida || len(ws.Repos.Gestionados) != 2 {
		t.Fatalf("leído: %+v", ws)
	}
	if err := FijarContexto(dir, "nimbo", Contexto{}); err != nil {
		t.Fatal(err)
	}
	b, _ = os.ReadFile(ruta)
	if strings.Contains(string(b), "folder:") {
		t.Fatalf("vacía debió quitar el bloque: %s", b)
	}
	if err := FijarContexto(dir, "otro", Contexto{Carpeta: "/x"}); !errors.Is(err, ErrNoExiste) {
		t.Fatalf("workspace inexistente: %v", err)
	}
}

func TestSugerirContexto(t *testing.T) {
	home := t.TempDir()
	cfg := filepath.Join(home, ".claude")
	raiz := filepath.Join(home, "proyectos")
	orquesta := filepath.Join(home, "proyectos", "central") // hermana de los repos
	ajena := filepath.Join(home, "otra")                    // sesiones que no tocan el workspace
	repo := filepath.Join(raiz, "api")
	for _, d := range []string{orquesta, ajena, filepath.Join(repo, ".git")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	os.WriteFile(filepath.Join(orquesta, "CLAUDE.md"), []byte("x"), 0o644)
	sesion := func(cwd, cuerpo string, n int) {
		d := filepath.Join(cfg, "projects", NombreProyectoClaude(cwd))
		os.MkdirAll(d, 0o755)
		for i := 0; i < n; i++ {
			l := `{"type":"user","cwd":"` + cwd + `","message":"` + cuerpo + `"}` + "\n"
			os.WriteFile(filepath.Join(d, strings.Repeat("a", i+1)+".jsonl"), []byte(l), 0o644)
		}
	}
	sesion(orquesta, "edita "+filepath.Join(repo, "main.go"), 3)
	sesion(ajena, "nada que ver", 9)
	sesion(repo, "dentro del repo "+filepath.Join(repo, "x"), 5) // un repo nunca es candidato

	ws := Workspace{Raiz: raiz, Repos: Repos{Gestionados: []string{"api"}}, Identidad: Identidad{ClaudeConfigDir: cfg}}
	l := SugerirContexto(ws, home)
	if len(l) != 1 || l[0].Ruta != orquesta || l[0].Sesiones != 3 || l[0].Menciones != 3 || !l[0].Instrucciones {
		t.Fatalf("sugerencias: %+v", l)
	}

	// La carpeta que contiene los repos se sugiere aunque sus sesiones no los nombren.
	contiene := filepath.Join(home, "nimbo")
	ws2 := Workspace{Raiz: filepath.Join(contiene, "repos"), Identidad: Identidad{ClaudeConfigDir: cfg}}
	os.MkdirAll(ws2.Raiz, 0o755)
	sesion(contiene, "hola", 2)
	l = SugerirContexto(ws2, home)
	if len(l) != 1 || l[0].Ruta != contiene || !l[0].Contiene {
		t.Fatalf("contenedora: %+v", l)
	}
}
