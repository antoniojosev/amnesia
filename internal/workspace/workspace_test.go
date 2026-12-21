package workspace

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/antoniojosev/amnesia/internal/adapters/git"
	"github.com/antoniojosev/amnesia/internal/adapters/puertos"
	"github.com/antoniojosev/amnesia/internal/domain"
	"gopkg.in/yaml.v3"
)

func TestSlug(t *testing.T) {
	casos := []struct{ id, t, want string }{
		{"PER-012", "Mapa por estado", "per-012-mapa-por-estado"},
		{"PER-1", "¡Añadir sesión: ñandú!", "per-1-anadir-sesion-nandu"},
		{"PER-2", "  --- ", "per-2"},
	}
	for _, c := range casos {
		if got := Slug(c.id, c.t); got != c.want {
			t.Errorf("Slug(%q,%q)=%q want %q", c.id, c.t, got, c.want)
		}
	}
	l := Slug("PER-3", strings.Repeat("palabra ", 20))
	if len(l) > 48 || strings.HasSuffix(l, "-") {
		t.Errorf("largo: %q", l)
	}
}

func wsValido(t *testing.T) Workspace {
	t.Helper()
	raiz := t.TempDir()
	repo := filepath.Join(raiz, "catalogo")
	crearRepo(t, repo)
	return Workspace{
		Nombre: "personal", Host: "h", Raiz: raiz,
		Repos:     Repos{Gestionados: []string{"catalogo"}},
		Worktrees: Worktrees{Ruta: "{repo}/.claude/worktrees/{slug}", Rama: "feat/{slug}", BasePorDefecto: "main"},
		Puertos:   Puertos{Desde: 41000, Hasta: 41999},
	}
}

func crearRepo(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, a := range [][]string{
		{"init", "-b", "main"},
		{"config", "user.email", "olga@example.com"},
		{"config", "user.name", "Olga Ruiz"},
		{"config", "commit.gpgsign", "false"},
		{"add", "."}, {"commit", "-m", "init"},
	} {
		cmd := exec.Command("git", a...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", a, err, out)
		}
	}
}

func TestValidar(t *testing.T) {
	if err := Validar(wsValido(t)); err != nil {
		t.Fatalf("válido falló: %v", err)
	}
	malos := map[string]func(*Workspace){
		"nombre":     func(w *Workspace) { w.Nombre = "" },
		"raiz rel":   func(w *Workspace) { w.Raiz = "rel" },
		"raiz falta": func(w *Workspace) { w.Raiz = "/no/existe/nunca" },
		"repo falta": func(w *Workspace) { w.Repos.Gestionados = []string{"nada"} },
		"repo no git": func(w *Workspace) {
			os.Mkdir(filepath.Join(w.Raiz, "plano"), 0o755)
			w.Repos.Gestionados = []string{"plano"}
		},
		"placeholder": func(w *Workspace) { w.Worktrees.Ruta = "{repo}/{foo}" },
		"rama vacia":  func(w *Workspace) { w.Worktrees.Rama = "" },
		"puertos":     func(w *Workspace) { w.Puertos = Puertos{Desde: 50, Hasta: 10} },
		"puerto max":  func(w *Workspace) { w.Puertos.Hasta = 70000 },
		"env valor":   func(w *Workspace) { w.Identidad.Env = map[string]string{"TOKEN": "sk-secreto"} },
		"bootstrap":   func(w *Workspace) { w.Worktrees.Bootstrap = "rel.sh" },
		"destruir":    func(w *Workspace) { w.Limpieza.DestruirDias = -2 },
		"rama qa":     func(w *Workspace) { w.PRs.RamaQA = "--force" },
	}
	for n, mut := range malos {
		w := wsValido(t)
		mut(&w)
		if Validar(w) == nil {
			t.Errorf("%s: esperaba error", n)
		}
	}
}

func TestCargar(t *testing.T) {
	dir := t.TempDir()
	y := `name: personal
host: ubuntu
root: /x
repos: {managed: [a], context: []}
identity: {claude_config_dir: "", env: {K: /tmp/k}}
worktrees: {path: "{repo}/w/{slug}", branch: "feat/{slug}", default_base: main}
ports: {from: 41000, to: 41999}
board: {id: per, prefix: PER}
closing: {model: haiku, blocking: false}
`
	os.WriteFile(filepath.Join(dir, "personal.yaml"), []byte(y), 0o644)
	os.WriteFile(filepath.Join(dir, "ignorar.txt"), []byte("x"), 0o644)
	l, err := Cargar(dir)
	if err != nil || len(l) != 1 {
		t.Fatalf("%v %v", l, err)
	}
	if l[0].Puertos.Hasta != 41999 || l[0].Identidad.Env["K"] != "/tmp/k" || l[0].Cierre.Modelo != "haiku" {
		t.Fatalf("%+v", l[0])
	}
}

func TestResolver(t *testing.T) {
	ws := Workspace{Raiz: "/r", Worktrees: Worktrees{Ruta: "{repo}/.claude/worktrees/{slug}", Rama: "feat/{slug}"}}
	if got := ResolverRuta(ws, "catalogo", "per-1-x", "PER-1"); got != "/r/catalogo/.claude/worktrees/per-1-x" {
		t.Error(got)
	}
	ws.Worktrees.Ruta = "{raiz}/wt/{repo}-{id}"
	if got := ResolverRuta(ws, "catalogo", "s", "PER-1"); got != "/r/wt/catalogo-per-1" {
		t.Error(got)
	}
	if got := ResolverRama(ws, "catalogo", "per-1-x", "PER-1", ""); got != "feat/per-1-x" {
		t.Error(got)
	}
}

func TestEntornoAislado(t *testing.T) {
	t.Setenv("HOME", "/home/u")
	t.Setenv("SECRETO_DEL_DAEMON", "no-debe-pasar")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "no")
	ws := Workspace{Nombre: "personal", Raiz: "/r", Identidad: Identidad{
		ClaudeConfigDir: "/cfg/claude", Env: map[string]string{"API": "/s/api"}}}
	env := EntornoProceso(ws, map[string]string{"AMNESIA_WORKTREE": "/wt", "AMNESIA_REPO": "/r/repo"})
	m := map[string]string{}
	for _, e := range env {
		k, v, _ := strings.Cut(e, "=")
		m[k] = v
	}
	if _, ok := m["SECRETO_DEL_DAEMON"]; ok {
		t.Fatal("heredó variable del daemon")
	}
	if _, ok := m["AWS_SECRET_ACCESS_KEY"]; ok {
		t.Fatal("heredó variable del daemon")
	}
	esperado := map[string]string{
		"HOME": "/home/u", "CLAUDE_CONFIG_DIR": "/cfg/claude", "API": "/s/api",
		"AMNESIA_WORKSPACE": "personal", "ORCA_ROOT_PATH": "/r/repo", "CONDUCTOR_ROOT_PATH": "/r/repo",
		"ORCA_WORKTREE_PATH": "/wt", "ORCA_WORKSPACE_NAME": "personal",
	}
	for k, v := range esperado {
		if m[k] != v {
			t.Errorf("%s=%q want %q", k, m[k], v)
		}
	}
	if _, ok := m["GH_CONFIG_DIR"]; ok {
		t.Error("GH_CONFIG_DIR vacío no debe exportarse")
	}
	// sin AMNESIA_WORKTREE no hay alias
	for _, e := range EntornoProceso(ws, nil) {
		if strings.HasPrefix(e, "ORCA_") {
			t.Errorf("alias inesperado %s", e)
		}
	}
}

func TestEntornoMinimoNoFiltraElDelDaemon(t *testing.T) {
	t.Setenv("SECRETO_DEL_DAEMON", "x")
	t.Setenv("HOME", "/home/prueba")
	env := EntornoMinimo(map[string]string{"AMNESIA_TERMINAL": "sh-1"})
	m := map[string]string{}
	for _, e := range env {
		k, v, _ := strings.Cut(e, "=")
		m[k] = v
	}
	if _, ok := m["SECRETO_DEL_DAEMON"]; ok {
		t.Error("el entorno del daemon se filtró")
	}
	if m["HOME"] != "/home/prueba" || m["AMNESIA_TERMINAL"] != "sh-1" {
		t.Errorf("env: %v", m)
	}
	if _, ok := m["AMNESIA_WORKSPACE"]; ok {
		t.Error("sin workspace no debe haber AMNESIA_WORKSPACE")
	}
}

func TestPrepararE2E(t *testing.T) {
	ws := wsValido(t)
	home := t.TempDir()
	salida := filepath.Join(t.TempDir(), "salida.txt")
	script := filepath.Join(t.TempDir(), "boot.sh")
	os.WriteFile(script, []byte("#!/bin/sh\necho \"$PORT $AMNESIA_CARD $PWD $ORCA_WORKTREE_PATH\" > "+salida+"\n"), 0o755)
	ws.Worktrees.Bootstrap = script

	r, err := puertos.Abrir(filepath.Join(home, "puertos.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer r.Cerrar()
	p := Preparador{Git: git.Cliente{}, Puertos: r, Home: home}

	res, err := p.Preparar(context.Background(), ws, "PER-012", "Mapa por estado", "catalogo", "", "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if res.Rama != "feat/per-012-mapa-por-estado" || res.Puerto < 41000 {
		t.Fatalf("%+v", res)
	}
	if _, err := os.Stat(filepath.Join(res.Worktree, "a.txt")); err != nil {
		t.Fatalf("worktree sin archivos: %v", err)
	}
	b, _ := os.ReadFile(salida)
	got := strings.Fields(string(b))
	if len(got) != 4 || got[0] != strconv.Itoa(res.Puerto) || got[1] != "PER-012" || got[3] != res.Worktree {
		t.Fatalf("salida bootstrap: %q (res=%+v)", b, res)
	}
	if _, err := os.Stat(res.LogBootstrap); err != nil {
		t.Fatal(err)
	}
	// idempotente: mismo puerto y worktree
	res2, err := p.Preparar(context.Background(), ws, "PER-012", "Mapa por estado", "catalogo", "", "", "", "")
	if err != nil || res2.Puerto != res.Puerto {
		t.Fatalf("no idempotente: %+v %v", res2, err)
	}
}

// Retomar vuelve al worktree de la tarjeta tal como está aunque quien trabaja en él
// se haya cambiado de rama: Preparar se niega (la ruta es de otra rama) y Retomar
// no crea nada ni cambia de rama.
func TestRetomarVuelveAlWorktreeEnLaRamaQueTenga(t *testing.T) {
	ws := wsValido(t)
	home := t.TempDir()
	r, err := puertos.Abrir(filepath.Join(home, "puertos.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer r.Cerrar()
	p := Preparador{Git: git.Cliente{}, Puertos: r, Home: home}
	ctx := context.Background()

	res, err := p.Preparar(ctx, ws, "PER-013", "Roles de fotos", "catalogo", "", "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "-C", res.Worktree, "checkout", "-q", "-b", "fix/otra").CombinedOutput(); err != nil {
		t.Fatalf("checkout: %v\n%s", err, out)
	}
	if _, err := p.Preparar(ctx, ws, "PER-013", "Roles de fotos", "catalogo", "", "", "", ""); err == nil {
		t.Fatal("Preparar debería negarse: la ruta ya es un worktree de otra rama")
	}

	ret, err := p.Retomar(ctx, ws, "PER-013", "catalogo", res.Worktree)
	if err != nil {
		t.Fatal(err)
	}
	if ret.Worktree != res.Worktree || ret.Rama != "fix/otra" || ret.Puerto != res.Puerto || ret.Base != "" {
		t.Fatalf("retomar: %+v (preparar: %+v)", ret, res)
	}
	if actual := (git.Cliente{}).RamaActual(ctx, res.Worktree); actual != "fix/otra" {
		t.Fatalf("Retomar cambió de rama: %q", actual)
	}
	if _, err := p.Retomar(ctx, ws, "PER-013", "catalogo", filepath.Join(t.TempDir(), "no-existe")); err == nil {
		t.Fatal("un worktree que no existe no se retoma")
	}
	if _, err := p.Retomar(ctx, ws, "PER-013", "otro", res.Worktree); err == nil {
		t.Fatal("un repo no gestionado no se retoma")
	}
}

func TestPrepararBootstrapFallaConservaWorktree(t *testing.T) {
	ws := wsValido(t)
	home := t.TempDir()
	script := filepath.Join(t.TempDir(), "mal.sh")
	os.WriteFile(script, []byte("#!/bin/sh\necho roto\nexit 3\n"), 0o755)
	ws.Worktrees.Bootstrap = script
	r, _ := puertos.Abrir(filepath.Join(home, "p.db"))
	defer r.Cerrar()
	res, err := Preparador{Git: git.Cliente{}, Puertos: r, Home: home}.Preparar(context.Background(), ws, "PER-1", "x", "catalogo", "main", "", "", "")
	if !errors.Is(err, ErrBootstrap) {
		t.Fatalf("esperaba ErrBootstrap, llegó %v", err)
	}
	if _, e := os.Stat(res.Worktree); e != nil {
		t.Fatal("el worktree no debe borrarse")
	}
	if b, _ := os.ReadFile(res.LogBootstrap); !strings.Contains(string(b), "roto") {
		t.Fatalf("log: %q", b)
	}
}

// Sin commits (o sin git) no hay worktree posible: se trabaja en la carpeta
// del repo, sin rama ni bootstrap, con un aviso.
func TestPrepararSinCommitsOSinGitTrabajaEnLaCarpeta(t *testing.T) {
	for _, c := range []struct{ nombre, estado string }{{"vacio", RepoSinCommits}, {"suelta", RepoSinGit}} {
		ws := wsValido(t)
		ws.Worktrees.BasePorDefecto = ""
		ws.Worktrees.Bootstrap = "/no/existe.sh" // no debe correr
		dir := filepath.Join(ws.Raiz, c.nombre)
		os.MkdirAll(dir, 0o755)
		if c.estado == RepoSinCommits {
			if out, err := exec.Command("git", "init", "-b", "main", dir).CombinedOutput(); err != nil {
				t.Fatalf("git init: %v %s", err, out)
			}
		}
		ws.Repos.Gestionados = append(ws.Repos.Gestionados, c.nombre)
		r, _ := puertos.Abrir(filepath.Join(t.TempDir(), "p.db"))
		defer r.Cerrar()
		res, err := Preparador{Git: git.Cliente{}, Puertos: r}.Preparar(context.Background(), ws, "PER-1", "x", c.nombre, "", "", "", "")
		if err != nil {
			t.Fatalf("%s: %v", c.nombre, err)
		}
		if res.Worktree != dir || res.Rama != "" || res.Aviso != AvisoRepo(c.estado) || res.Puerto == 0 {
			t.Fatalf("%s: %+v", c.nombre, res)
		}
		if EstadoRepo(dir) != c.estado {
			t.Fatalf("%s: estado %q", c.nombre, EstadoRepo(dir))
		}
	}
}

func TestPrepararSinMainNiMasterPartedeLaRamaActual(t *testing.T) {
	ws := wsValido(t)
	ws.Worktrees.BasePorDefecto = ""
	repo := filepath.Join(ws.Raiz, "catalogo")
	if out, err := exec.Command("git", "-C", repo, "branch", "-m", "main", "develop").CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	r, _ := puertos.Abrir(filepath.Join(t.TempDir(), "p.db"))
	defer r.Cerrar()
	res, err := Preparador{Git: git.Cliente{}, Puertos: r}.Preparar(context.Background(), ws, "PER-1", "x", "catalogo", "", "", "", "")
	if err != nil || res.Base != "develop" || res.Aviso != "" {
		t.Fatalf("%+v %v", res, err)
	}
	if _, err := os.Stat(filepath.Join(res.Worktree, "a.txt")); err != nil {
		t.Fatalf("worktree sin archivos: %v", err)
	}
}

func TestEstadoRepoConRefsEmpaquetadas(t *testing.T) {
	ws := wsValido(t)
	repo := filepath.Join(ws.Raiz, "catalogo")
	if out, err := exec.Command("git", "-C", repo, "pack-refs", "--all").CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	if e := EstadoRepo(repo); e != "" {
		t.Fatalf("repo con commits en packed-refs: %q", e)
	}
}

func TestPrepararRepoNoGestionado(t *testing.T) {
	ws := wsValido(t)
	_, err := Preparador{}.Preparar(context.Background(), ws, "PER-1", "x", "otro", "main", "", "", "")
	if err == nil {
		t.Fatal("esperaba error")
	}
}

func TestPrepararRamaElegida(t *testing.T) {
	ws := wsValido(t)
	home := t.TempDir()
	r, _ := puertos.Abrir(filepath.Join(home, "p.db"))
	defer r.Cerrar()
	p := Preparador{Git: git.Cliente{}, Puertos: r, Home: home}
	res, err := p.Preparar(context.Background(), ws, "PER-7", "Algo", "catalogo", "", "feat/mi-rama", "", "")
	if err != nil || res.Rama != "feat/mi-rama" {
		t.Fatalf("%+v %v", res, err)
	}
	if _, err := p.Preparar(context.Background(), ws, "PER-8", "Otro", "catalogo", "", "--malo", "", ""); !errors.Is(err, ErrInvalido) {
		t.Fatalf("rama inválida: %v", err)
	}
}

func TestRamaConTipo(t *testing.T) {
	ws := wsValido(t)
	ws.Worktrees.Rama = "{tipo}/{slug}"
	if err := Validar(ws); err != nil {
		t.Fatal(err)
	}
	if got := ResolverRama(ws, "catalogo", "per-1-x", "PER-1", ""); got != "feature/per-1-x" {
		t.Errorf("por defecto: %q", got)
	}
	if got := ResolverRama(ws, "catalogo", "mapa", "", "fix"); got != "fix/mapa" {
		t.Errorf("fix: %q", got)
	}
	if got := Slug("", "Mapa por Estado"); got != "mapa-por-estado" {
		t.Errorf("slug sin id: %q", got)
	}
	ws.Worktrees.Rama = "feat/{slug}" // sin {tipo}: se ignora
	if got := ResolverRama(ws, "catalogo", "x", "", "fix"); got != "feat/x" {
		t.Errorf("sin placeholder: %q", got)
	}
	ws.Worktrees.Ruta = "{repo}/{tipo}/{slug}" // {tipo} no vale en la ruta
	if err := Validar(ws); err == nil {
		t.Error("{tipo} en la ruta debería ser inválido")
	}
}

func TestPrepararTipo(t *testing.T) {
	ws := wsValido(t)
	ws.Worktrees.Rama = "{tipo}/{slug}"
	home := t.TempDir()
	r, _ := puertos.Abrir(filepath.Join(home, "p.db"))
	defer r.Cerrar()
	p := Preparador{Git: git.Cliente{}, Puertos: r, Home: home}
	res, err := p.Preparar(context.Background(), ws, "PER-9", "Arreglar login", "catalogo", "", "", "fix", "")
	if err != nil || res.Rama != "fix/per-9-arreglar-login" {
		t.Fatalf("%+v %v", res, err)
	}
	if _, err := p.Preparar(context.Background(), ws, "PER-10", "X", "catalogo", "", "", "hotfix", ""); !errors.Is(err, ErrInvalido) {
		t.Fatalf("tipo inválido: %v", err)
	}
}

func TestPrepararSlugDado(t *testing.T) {
	ws := wsValido(t)
	ws.Worktrees.Rama = "{tipo}/{slug}"
	home := t.TempDir()
	r, _ := puertos.Abrir(filepath.Join(home, "p.db"))
	defer r.Cerrar()
	p := Preparador{Git: git.Cliente{}, Puertos: r, Home: home}
	res, err := p.Preparar(context.Background(), ws, "PER-11", "Título largo que se ignora", "catalogo", "", "", "fix", "mapa-por-estado")
	if err != nil || res.Rama != "fix/per-11-mapa-por-estado" || !strings.HasSuffix(res.Worktree, "/per-11-mapa-por-estado") {
		t.Fatalf("%+v %v", res, err)
	}
	if _, err := p.Preparar(context.Background(), ws, "PER-12", "X", "catalogo", "", "", "fix", "Mal Slug"); !errors.Is(err, ErrInvalido) {
		t.Fatalf("slug inválido: %v", err)
	}
	if SlugValido(strings.Repeat("a", 49)) || SlugValido("-a") || !SlugValido("a-b-1") {
		t.Error("SlugValido")
	}
}

func TestModeloSesion(t *testing.T) {
	var ws Workspace
	if got := ws.ModeloSesion("", ""); got != "opusplan" {
		t.Errorf("sin nada fijado: %q, quiero opusplan", got)
	}
	ws.Modelo = "sonnet"
	if got := ws.ModeloSesion("", ""); got != "sonnet" {
		t.Errorf("el del workspace: %q", got)
	}
	if got := ws.ModeloSesion("", "haiku"); got != "haiku" {
		t.Errorf("el de la tarjeta gana sobre el del workspace: %q", got)
	}
	if got := ws.ModeloSesion("opus", ""); got != "opus" {
		t.Errorf("la petición gana: %q", got)
	}
	if got := ws.ModeloSesion("opus", "haiku"); got != "opus" {
		t.Errorf("la petición gana sobre la tarjeta: %q", got)
	}
}

func TestModeloValido(t *testing.T) {
	for _, m := range []string{"opusplan", "sonnet", "opus[1m]", "claude-sonnet-4-5", "claude-opus-4-1@20250805", "us.anthropic.claude-x:0"} {
		if !ModeloValido(m) {
			t.Errorf("%q debería valer", m)
		}
	}
	for _, m := range []string{"", "-x", "--model", "a b", "a;b", "$(x)", "a\nb", "opus\\"} {
		if ModeloValido(m) {
			t.Errorf("%q no debería valer", m)
		}
	}
}

func TestCargarYValidarModelo(t *testing.T) {
	dir := t.TempDir()
	raiz := t.TempDir()
	yml := "name: personal\nhost: h\nroot: " + raiz + "\nmodel: sonnet\nworktrees: {path: '{repo}/wt/{slug}', branch: '{tipo}/{slug}'}\nports: {from: 4700, to: 4799}\n"
	if err := os.WriteFile(filepath.Join(dir, "personal.yaml"), []byte(yml), 0o600); err != nil {
		t.Fatal(err)
	}
	wss, err := Cargar(dir)
	if err != nil || len(wss) != 1 || wss[0].Modelo != "sonnet" {
		t.Fatalf("%v %+v", err, wss)
	}
	if err := Validar(wss[0]); err != nil {
		t.Fatalf("workspace válido: %v", err)
	}
	wss[0].Modelo = "--dangerously"
	if err := Validar(wss[0]); err == nil || !strings.Contains(err.Error(), "modelo") {
		t.Fatalf("modelo inválido debe fallar: %v", err)
	}
}

func TestIntegracionesDelWorkspace(t *testing.T) {
	dir := t.TempDir()
	y := `name: nimbo
host: h
root: ` + dir + `
worktrees: { path: "{repo}/wt/{slug}", branch: "feat/{slug}" }
ports: { from: 41000, to: 41999 }
integrations:
  processes: propio
  secrets:
    load: { command: "op inject -i plantilla.env" }
`
	if err := os.WriteFile(filepath.Join(dir, "nimbo.yaml"), []byte(y), 0o600); err != nil {
		t.Fatal(err)
	}
	wss, err := Cargar(dir)
	if err != nil || len(wss) != 1 {
		t.Fatalf("%v %v", wss, err)
	}
	i := wss[0].Integraciones
	if i.Procesos != "propio" || len(i.Secretos.Cargar.Comando) != 4 || i.Secretos.Cargar.Comando[0] != "op" {
		t.Fatalf("%+v", i)
	}
	if err := Validar(wss[0]); err != nil {
		t.Fatal(err)
	}
	wss[0].Integraciones.Procesos = "inventado"
	if err := Validar(wss[0]); err == nil || !strings.Contains(err.Error(), "integrations.processes") {
		t.Fatalf("un valor inválido de integraciones debe invalidar el workspace: %v", err)
	}
}

// Un workspace sin integraciones no las escribe: los archivos que crea la
// interfaz no ganan una sección vacía.
func TestWorkspaceSinIntegracionesNoLasSerializa(t *testing.T) {
	b, err := yaml.Marshal(wsValido(t))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "integraciones") {
		t.Fatalf("sección vacía serializada:\n%s", b)
	}
}

func TestCargarYValidarMemoria(t *testing.T) {
	dir := t.TempDir()
	raiz := t.TempDir()
	yml := "name: personal\nhost: h\nroot: " + raiz + "\nmemory: {per_message: amplio, package_chars: 5000, commits: visible}\nworktrees: {path: '{repo}/wt/{slug}', branch: '{tipo}/{slug}'}\nports: {from: 4700, to: 4799}\n"
	if err := os.WriteFile(filepath.Join(dir, "personal.yaml"), []byte(yml), 0o600); err != nil {
		t.Fatal(err)
	}
	wss, err := Cargar(dir)
	if err != nil || len(wss) != 1 {
		t.Fatalf("%v %+v", err, wss)
	}
	c := wss[0].Memoria.Config()
	if c.PorMensaje != "amplio" || c.PaqueteChars != 5000 || c.Commits != "visible" {
		t.Fatalf("memoria del yaml: %+v", c)
	}
	if err := Validar(wss[0]); err != nil {
		t.Fatalf("válido: %v", err)
	}
	wss[0].Memoria.PaqueteChars = 5
	if err := Validar(wss[0]); err == nil || !strings.Contains(err.Error(), "memory") {
		t.Fatalf("package_chars fuera de rango debe fallar: %v", err)
	}
	wss[0].Memoria = Memoria{Commits: "a veces"}
	if err := Validar(wss[0]); err == nil || !strings.Contains(err.Error(), "commits") {
		t.Fatalf("commits inválido debe fallar: %v", err)
	}
	// Sin bloque `memoria:` todo vale: son los defectos.
	wss[0].Memoria = Memoria{}
	if err := Validar(wss[0]); err != nil {
		t.Fatalf("sin memoria: %v", err)
	}
}

// `commits:` en la raíz del yaml (la forma del plan) es un alias de
// memoria.commits; sin ninguno el modo es el defecto, invisible.
func TestCommitsEnLaRaizDelYaml(t *testing.T) {
	dir := t.TempDir()
	raiz := t.TempDir()
	base := "name: personal\nhost: h\nroot: " + raiz + "\n%sworktrees: {path: '{repo}/wt/{slug}', branch: '{tipo}/{slug}'}\nports: {from: 4700, to: 4799}\n"
	cargar := func(extra string) Workspace {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, "personal.yaml"), []byte(strings.Replace(base, "%s", extra, 1)), 0o600); err != nil {
			t.Fatal(err)
		}
		wss, err := Cargar(dir)
		if err != nil || len(wss) != 1 {
			t.Fatalf("%v %+v", err, wss)
		}
		return wss[0]
	}
	if c := cargar("").ConfigMemoria().Normalizada(); c.Commits != domain.CommitsInvisible {
		t.Fatalf("sin declarar el modo es invisible: %q", c.Commits)
	}
	ws := cargar("commits: visible\n")
	if c := ws.ConfigMemoria().Normalizada(); c.Commits != domain.CommitsVisible {
		t.Fatalf("commits en la raíz: %q", c.Commits)
	}
	if err := Validar(ws); err != nil {
		t.Fatalf("válido: %v", err)
	}
	ws = cargar("memory: {commits: visible}\ncommits: visible\n")
	if err := Validar(ws); err != nil {
		t.Fatalf("el mismo valor en los dos sitios es válido: %v", err)
	}
	ws = cargar("memory: {commits: visible}\ncommits: invisible\n")
	if err := Validar(ws); err == nil || !strings.Contains(err.Error(), "declara uno solo") {
		t.Fatalf("valores distintos deben fallar: %v", err)
	}
	if err := Validar(cargar("commits: a veces\n")); err == nil || !strings.Contains(err.Error(), "commits") {
		t.Fatalf("modo inválido en la raíz: %v", err)
	}
}

func TestLimpiezaDelWorkspaceSeLeeYSeValida(t *testing.T) {
	var ws Workspace
	if err := yaml.Unmarshal([]byte("cleanup: {destroy_days: 3}\n"), &ws); err != nil || ws.Limpieza.DestruirDias != 3 {
		t.Fatalf("limpieza: %+v %v", ws.Limpieza, err)
	}
	for _, ok := range []int{0, -1, 1, 30} {
		w := wsValido(t)
		w.Limpieza.DestruirDias = ok
		if err := Validar(w); err != nil {
			t.Errorf("destruir_dias %d debe valer: %v", ok, err)
		}
	}
}

// BootstrapEn corre el bootstrap del workspace en un worktree que amnesia creó
// fuera de Preparar (la base de comparación): mismas variables, sin puerto de tarjeta.
func TestBootstrapEnUnWorktreeAjenoAPreparar(t *testing.T) {
	ws := wsValido(t)
	dir := t.TempDir()
	log := filepath.Join(t.TempDir(), "logs", "bootstrap.log")

	// Sin bootstrap configurado no hace nada (ni crea el log).
	if err := BootstrapEn(context.Background(), ws, "PER-012", "/repo", dir, log); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(log); err == nil {
		t.Fatal("sin bootstrap no se crea el log")
	}

	salida := filepath.Join(t.TempDir(), "salida.txt")
	script := filepath.Join(t.TempDir(), "boot.sh")
	os.WriteFile(script, []byte("#!/bin/sh\necho \"[$PORT] $AMNESIA_CARD $AMNESIA_REPO $PWD $AMNESIA_WORKTREE\" > "+salida+"\necho listo\n"), 0o755)
	ws.Worktrees.Bootstrap = script
	if err := BootstrapEn(context.Background(), ws, "PER-012", "/repo", dir, log); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(salida)
	real, _ := filepath.EvalSymlinks(dir)
	if got := strings.Fields(string(b)); len(got) != 5 || got[0] != "[]" || got[1] != "PER-012" || got[2] != "/repo" || got[4] != dir {
		t.Fatalf("salida del bootstrap: %q (carpeta %s, real %s)", b, dir, real)
	}
	if l, _ := os.ReadFile(log); !strings.Contains(string(l), "listo") {
		t.Fatalf("la salida va al log: %q", l)
	}

	// Un fallo se devuelve.
	os.WriteFile(script, []byte("#!/bin/sh\necho roto >&2\nexit 3\n"), 0o755)
	if err := BootstrapEn(context.Background(), ws, "PER-012", "/repo", dir, log); err == nil {
		t.Fatal("un bootstrap que falla es un error")
	}
}

func TestPermisosDelWorkspaceSeLeenYSeValidan(t *testing.T) {
	var ws Workspace
	if err := yaml.Unmarshal([]byte("permissions: {destructive: [kubectl delete, \"rm -rf\"]}\n"), &ws); err != nil ||
		len(ws.Permisos.Destructivos) != 2 || ws.Permisos.Destructivos[0] != "kubectl delete" {
		t.Fatalf("permisos: %+v %v", ws.Permisos, err)
	}
	w := wsValido(t)
	w.Permisos.Destructivos = []string{"terraform destroy"}
	if err := Validar(w); err != nil {
		t.Fatalf("una lista propia vale: %v", err)
	}
	w.Permisos.Destructivos = []string{"ok", "  "}
	if err := Validar(w); err == nil || !strings.Contains(err.Error(), "permissions.destructive") {
		t.Fatalf("un patrón vacío es un error: %v", err)
	}
}

func TestRamaSinID(t *testing.T) {
	ws := Workspace{Worktrees: Worktrees{Rama: "{tipo}/{titulo}"}}
	slug := Slug("NUB-090", "Validar teléfono antes finiquito")
	if got := ResolverRama(ws, "api", slug, "NUB-090", "fix"); got != "fix/validar-telefono-antes-finiquito" {
		t.Fatalf("rama = %q", got)
	}
	if got := ResolverRama(ws, "api", "mapa", "", ""); got != "feature/mapa" {
		t.Fatalf("sin id = %q", got)
	}
	if err := validarPlantilla("rama", "{tipo}/{titulo}", true); err != nil {
		t.Fatal(err)
	}
}

// La rama ya tiene checkout en otro worktree (hecho a mano, con otra ruta): se reutiliza ese en
// vez de fallar con «already used by worktree». Si el checkout es la carpeta del repo, error claro.
func TestPrepararRamaYaEnOtroWorktree(t *testing.T) {
	ws := wsValido(t)
	home := t.TempDir()
	r, _ := puertos.Abrir(filepath.Join(home, "p.db"))
	defer r.Cerrar()
	p := Preparador{Git: git.Cliente{}, Puertos: r, Home: home}
	repo := filepath.Join(ws.Raiz, "catalogo")
	aMano := filepath.Join(ws.Raiz, "catalogo-a-mano")
	if err := (git.Cliente{}).WorktreeAdd(context.Background(), repo, aMano, "feat/ya-sacada", "main"); err != nil {
		t.Fatal(err)
	}
	res, err := p.Preparar(context.Background(), ws, "PER-9", "Timeline", "catalogo", "", "feat/ya-sacada", "", "")
	if err != nil {
		t.Fatalf("debería reutilizar el worktree: %v", err)
	}
	if !mismaRuta(res.Worktree, aMano) || res.Rama != "feat/ya-sacada" {
		t.Fatalf("worktree %q rama %q, quería %q", res.Worktree, res.Rama, aMano)
	}
	actual := (git.Cliente{}).RamaActual(context.Background(), repo)
	if _, err := p.Preparar(context.Background(), ws, "PER-10", "Otra", "catalogo", "", actual, "", ""); err == nil || !strings.Contains(err.Error(), "carpeta del repo") {
		t.Fatalf("rama del checkout principal: %v", err)
	}
}

func TestIdentidadGitYSSHEnElEntorno(t *testing.T) {
	ws := Workspace{Nombre: "w", Identidad: Identidad{GitNombre: "Olga Ruiz", GitCorreo: "olga@empresa.example", LlaveSSH: "/home/olga/.ssh/id empresa"}}
	env := map[string]string{}
	for _, kv := range EntornoProceso(ws, nil) {
		k, v, _ := strings.Cut(kv, "=")
		env[k] = v
	}
	if env["GIT_AUTHOR_NAME"] != "Olga Ruiz" || env["GIT_COMMITTER_EMAIL"] != "olga@empresa.example" {
		t.Fatalf("git: %v", env)
	}
	if env["GIT_SSH_COMMAND"] != "ssh -i '/home/olga/.ssh/id empresa' -o IdentitiesOnly=yes" {
		t.Fatalf("ssh: %q", env["GIT_SSH_COMMAND"])
	}
	ws.Identidad = Identidad{GitCorreo: "sin-arroba", LlaveSSH: "relativa/id"}
	err := Validar(ws)
	if err == nil || !strings.Contains(err.Error(), "git_email") || !strings.Contains(err.Error(), "ssh_key") {
		t.Fatalf("validar: %v", err)
	}
}
