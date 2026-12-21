package mcpenv

import (
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	gitadapter "github.com/antoniojosev/amnesia/internal/adapters/git"
)

// git corre git en dir y devuelve su salida; falla la prueba si git falla.
func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// repoDeLaTarjeta convierte el checkout del repo api en un repo git de verdad con
// main en la versión «uno» de la app, y deja en el worktree de la tarjeta
// (m.wt, que no necesita ser un worktree de git: solo es dónde corre el
// entorno) la versión «dos». Devuelve la carpeta del repo.
func (m *mundo) repoDeLaTarjeta() string {
	m.t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		m.t.Skip("falta git")
	}
	repo, err := m.tr.CarpetaRepo("personal", "api")
	if err != nil {
		m.t.Fatal(err)
	}
	git(m.t, repo, "init", "-q", "-b", "main")
	for _, kv := range [][2]string{{"user.email", "olga@example.com"}, {"user.name", "Olga Ruiz"}, {"commit.gpgsign", "false"}} {
		git(m.t, repo, "config", kv[0], kv[1])
	}
	m.ponerVersion(repo, "1", "taza")
	git(m.t, repo, "add", ".")
	git(m.t, repo, "commit", "-q", "-m", "version 1")
	m.ents.Git = gitadapter.Cliente{}
	m.ponerVersion(m.wt, "2", "taza grande")
	return repo
}

// ponerVersion escribe lo que la app sirve en /archivo/…: un JSON y una página.
func (m *mundo) ponerVersion(dir, version, nombre string) {
	m.t.Helper()
	escribir := func(rel, c string) {
		if err := os.WriteFile(filepath.Join(dir, rel), []byte(c), 0o644); err != nil {
			m.t.Fatal(err)
		}
	}
	escribir("version.json", `{"version":"`+version+`","items":[{"id":1,"nombre":"`+nombre+`"}],"generado":"`+version+`-`+nombre+`"}`)
	escribir("pagina.html", "<html><body><h1>Tienda</h1><ul><li>"+nombre+"</li></ul><footer>v"+version+"</footer></body></html>")
}

func puertoAbierto(puerto int) bool {
	c, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(puerto)), 200*time.Millisecond)
	if err != nil {
		return false
	}
	c.Close()
	return true
}

// El agente compara su cambio contra main: la base se levanta sola, en un worktree
// de main, y la misma petición a los dos muestra el diff.
func TestEnvCompareContraLaBase(t *testing.T) {
	m := montarMundo(t)
	m.manifiestoApp()
	repo := m.repoDeLaTarjeta()
	a := m.agente("s1")
	ctx := context.Background()

	// Sin entorno de la tarjeta no hay con qué comparar, y no se levanta ninguna base.
	a.falla("env_compare", map[string]any{"ruta": "/archivo/version.json"}, "levántalo con up")
	if b, _ := m.ents.EstadoBase(ctx, "per", "PER-001"); b.Estado != "vacio" {
		t.Fatalf("no debía haberse levantado la base: %+v", b)
	}

	a.ok("env_up", nil)

	// Una ruta inválida falla antes de levantar nada.
	a.falla("env_compare", map[string]any{"ruta": "http://otro-host/x"}, "ruta")
	if b, _ := m.ents.EstadoBase(ctx, "per", "PER-001"); b.Estado != "vacio" {
		t.Fatalf("una petición inválida no levanta la base: %+v", b)
	}
	// Sin permiso para arrancarla, dice cómo seguir.
	a.falla("env_compare", map[string]any{"ruta": "/archivo/version.json", "arrancar_base": false}, "base/up")

	txt := a.ok("env_compare", map[string]any{"ruta": "/archivo/version.json", "ignorar": []string{"generado"}})
	for _, quiere := range []string{
		"GET /archivo/version.json contra la base (main @ ",
		"Distinto",
		`~ $.items[0].nombre: "taza" → "taza grande"`,
		`~ $.version: "1" → "2"`,
		"Base: HTTP 200", "Tu entorno: HTTP 200",
	} {
		if !strings.Contains(txt, quiere) {
			t.Errorf("falta %q en:\n%s", quiere, txt)
		}
	}
	if strings.Contains(txt, "generado") {
		t.Errorf("«generado» se ignora:\n%s", txt)
	}

	// La base es un worktree de main con HEAD suelto, dentro de la carpeta de estado.
	base, err := m.ents.EstadoBase(ctx, "per", "PER-001")
	if err != nil {
		t.Fatal(err)
	}
	if base.Estado != "listo" || base.Slug != "per-001-base" || base.Ref != "main" || base.Commit != git(t, repo, "rev-parse", "main") || base.App == nil {
		t.Fatalf("base: %+v", base)
	}
	if !strings.Contains(base.URL, "per-001-base.localhost") {
		t.Fatalf("la base tiene su propio nombre en el proxy: %q", base.URL)
	}
	arbol := filepath.Join(m.ents.Dir, "personal", "per-001", "base", "arbol", "api")
	lista := git(t, repo, "worktree", "list", "--porcelain")
	if !strings.Contains(lista, arbol) || !strings.Contains(lista, "detached") {
		t.Fatalf("el worktree de la base no está registrado suelto:\n%s", lista)
	}
	if got := git(t, arbol, "rev-parse", "HEAD"); got != base.Commit {
		t.Fatalf("la base no está en main: %s", got)
	}

	// La tarjeta no se entera de la base: su entorno sigue siendo el suyo.
	en, err := m.tr.EntornoTarjeta(ctx, "per", "PER-001")
	if err != nil {
		t.Fatal(err)
	}
	if en.Slug != "per-001" || en.Estado != "listo" || len(en.Lanzados) != 1 || en.Lanzados[0].Nombre != "per-001" {
		t.Fatalf("el entorno de la tarjeta cambió: %+v", en)
	}
	for _, o := range en.Observados {
		if strings.Contains(o.Cwd, "base") {
			t.Fatalf("la base no es de la tarjeta: %+v", o)
		}
	}

	// La página, comparada por líneas.
	txt = a.ok("env_compare", map[string]any{"ruta": "/archivo/pagina.html"})
	for _, quiere := range []string{"-<li>taza</li>", "+<li>taza grande</li>", "-<footer>v1</footer>", "+<footer>v2</footer>", "@@ base desde la línea"} {
		if !strings.Contains(txt, quiere) {
			t.Errorf("falta %q en:\n%s", quiere, txt)
		}
	}

	// Con el mismo código en los dos, son iguales.
	m.ponerVersion(m.wt, "1", "taza")
	txt = a.ok("env_compare", map[string]any{"ruta": "/archivo/version.json"})
	if !strings.Contains(txt, "Igual: mismo estado, mismas cabeceras y mismo cuerpo") {
		t.Fatalf("debían ser iguales:\n%s", txt)
	}

	// Un estado distinto también es una diferencia: la base no tiene ese archivo.
	m.ponerVersion(m.wt, "2", "taza grande")
	if err := os.WriteFile(filepath.Join(m.wt, "nuevo.json"), []byte(`{"a":1}`), 0o644); err != nil {
		t.Fatal(err)
	}
	txt = a.ok("env_compare", map[string]any{"ruta": "/archivo/nuevo.json"})
	if !strings.Contains(txt, "estado 404 en la base, 200 en la rama") {
		t.Fatalf("el archivo solo existe en la tarjeta:\n%s", txt)
	}

	// main avanza. Al apagar el entorno de la tarjeta se apaga también la base (y
	// suelta sus puertos); al volver a levantarlos, la base sigue a main.
	puertoBase := base.App.Puerto
	if !puertoAbierto(puertoBase) {
		t.Fatal("la base debía estar sirviendo")
	}
	a.ok("env_down", nil)
	espera(t, "la base se apaga con el entorno de la tarjeta", func() bool { return !puertoAbierto(puertoBase) })
	if b, _ := m.ents.EstadoBase(ctx, "per", "PER-001"); b.Estado != "vacio" {
		t.Fatalf("la base debía quedar apagada: %+v", b)
	}
	if _, err := os.Stat(arbol); err != nil {
		t.Fatalf("apagar conserva el worktree de la base: %v", err)
	}
	m.ponerVersion(repo, "3", "plato")
	git(t, repo, "add", ".")
	git(t, repo, "commit", "-q", "-m", "version 3")

	a.ok("env_up", nil)
	txt = a.ok("env_compare", map[string]any{"ruta": "/archivo/version.json", "ignorar": []string{"generado"}})
	if !strings.Contains(txt, `~ $.version: "3" → "2"`) || !strings.Contains(txt, git(t, repo, "rev-parse", "--short=8", "main")) {
		t.Fatalf("la base debía seguir a main (versión 3):\n%s", txt)
	}
}

// Destruir la base (o el entorno de la tarjeta) quita su worktree del repo y lo
// que amnesia guardó de ella; solo eso.
func TestDestruirLaBaseQuitaSuWorktree(t *testing.T) {
	m := montarMundo(t)
	m.manifiestoApp()
	repo := m.repoDeLaTarjeta()
	a := m.agente("s1")
	ctx := context.Background()
	a.ok("env_up", nil)
	a.ok("env_compare", map[string]any{"ruta": "/archivo/version.json"})

	arbol := filepath.Join(m.ents.Dir, "personal", "per-001", "base", "arbol", "api")
	if !strings.Contains(git(t, repo, "worktree", "list", "--porcelain"), arbol) {
		t.Fatal("la base debía tener worktree")
	}
	b, err := m.ents.DestroyBase(ctx, "per", "PER-001")
	if err != nil || b.Estado != "vacio" {
		t.Fatalf("%+v %v", b, err)
	}
	if strings.Contains(git(t, repo, "worktree", "list", "--porcelain"), arbol) {
		t.Fatal("el repo sigue registrando el worktree de la base")
	}
	if _, err := os.Stat(filepath.Join(m.ents.Dir, "personal", "per-001", "base")); !os.IsNotExist(err) {
		t.Fatalf("la carpeta de la base debía borrarse: %v", err)
	}
	// El entorno de la tarjeta y su worktree siguen intactos.
	if _, err := os.Stat(filepath.Join(m.wt, "version.json")); err != nil {
		t.Fatalf("no se toca el worktree de la tarjeta: %v", err)
	}
	if en, _ := m.tr.EntornoTarjeta(ctx, "per", "PER-001"); en.Estado != "listo" {
		t.Fatalf("el entorno de la tarjeta debía seguir listo: %+v", en)
	}

	// Destruir el entorno de la tarjeta destruye también su base.
	a.ok("env_compare", map[string]any{"ruta": "/archivo/version.json"})
	if _, err := m.ents.Destroy(ctx, "per", "PER-001"); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(git(t, repo, "worktree", "list", "--porcelain"), arbol) {
		t.Fatal("destroy debía quitar el worktree de la base")
	}
	if _, err := os.Stat(filepath.Join(m.ents.Dir, "personal", "per-001")); !os.IsNotExist(err) {
		t.Fatalf("la carpeta de estado de la tarjeta debía borrarse: %v", err)
	}
}

func TestEnvCompareSinGitODeLaBaseQueNoExiste(t *testing.T) {
	m := montarMundo(t)
	m.manifiestoApp()
	a := m.agente("s1")
	a.ok("env_up", nil)
	// Sin git montado, la comparación dice por qué no puede.
	a.falla("env_compare", map[string]any{"ruta": "/archivo/version.json"}, "sin git")

	m.repoDeLaTarjeta()
	a.falla("env_compare", map[string]any{"ruta": "/archivo/version.json", "base": "no-existe"}, "no existe en el repo")
	a.falla("env_compare", map[string]any{"ruta": "/archivo/version.json", "base": "--upload-pack=x"}, "no es un nombre de rama")
	// Lo que falló no deja una base a medias.
	if b, _ := m.ents.EstadoBase(context.Background(), "per", "PER-001"); b.Estado != "vacio" {
		t.Fatalf("%+v", b)
	}
	// Con una rama o un commit válidos sí.
	main := git(t, mustRepo(t, m), "rev-parse", "HEAD")
	txt := a.ok("env_compare", map[string]any{"ruta": "/archivo/version.json", "base": main})
	if !strings.Contains(txt, "contra la base ("+main+" @ "+main[:8]+")") {
		t.Fatalf("%s", txt)
	}
}

func mustRepo(t *testing.T, m *mundo) string {
	t.Helper()
	repo, err := m.tr.CarpetaRepo("personal", "api")
	if err != nil {
		t.Fatal(err)
	}
	return repo
}
