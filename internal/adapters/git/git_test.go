package git

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func repoTemporal(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, a := range [][]string{
		{"init", "-b", "main"},
		{"config", "user.email", "olga@example.com"},
		{"config", "user.name", "Olga Ruiz"},
		{"config", "commit.gpgsign", "false"},
	} {
		cmd := exec.Command("git", a...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", a, err, out)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, a := range [][]string{{"add", "."}, {"commit", "-m", "init"}} {
		cmd := exec.Command("git", a...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", a, err, out)
		}
	}
	return dir
}

func TestEsRepo(t *testing.T) {
	c := Cliente{}
	ctx := context.Background()
	if !c.EsRepo(ctx, repoTemporal(t)) {
		t.Fatal("debería ser repo")
	}
	if c.EsRepo(ctx, t.TempDir()) {
		t.Fatal("no debería ser repo")
	}
}

func TestWorktreeCicloCompleto(t *testing.T) {
	c := Cliente{}
	ctx := context.Background()
	repo := repoTemporal(t)
	ruta := filepath.Join(t.TempDir(), "wt", "uno")

	if ok, _ := c.RamaExiste(ctx, repo, "feat/uno"); ok {
		t.Fatal("rama no debería existir")
	}
	if err := c.WorktreeAdd(ctx, repo, ruta, "feat/uno", "main"); err != nil {
		t.Fatal(err)
	}
	if ok, err := c.RamaExiste(ctx, repo, "feat/uno"); err != nil || !ok {
		t.Fatalf("rama debería existir: %v %v", ok, err)
	}
	// idempotente
	if err := c.WorktreeAdd(ctx, repo, ruta, "feat/uno", "main"); err != nil {
		t.Fatalf("no idempotente: %v", err)
	}
	// misma ruta, otra rama: error
	if err := c.WorktreeAdd(ctx, repo, ruta, "feat/otra", "main"); err == nil {
		t.Fatal("esperaba error por ruta con otra rama")
	}
	lista, err := c.WorktreeList(ctx, repo)
	if err != nil || len(lista) != 2 {
		t.Fatalf("lista=%v err=%v", lista, err)
	}
	if lista[1].Rama != "feat/uno" {
		t.Fatalf("rama=%q", lista[1].Rama)
	}
	if err := c.WorktreeRemove(ctx, repo, ruta, false); err != nil {
		t.Fatal(err)
	}
	// la rama sobrevive: se reutiliza
	ruta2 := filepath.Join(t.TempDir(), "dos")
	if err := c.WorktreeAdd(ctx, repo, ruta2, "feat/uno", "main"); err != nil {
		t.Fatalf("reutilizar rama: %v", err)
	}
	// forzar borrado con cambios
	if err := os.WriteFile(filepath.Join(ruta2, "sucio.txt"), []byte("s"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := c.WorktreeRemove(ctx, repo, ruta2, true); err != nil {
		t.Fatal(err)
	}
}

func TestAddSinBaseYRamaInexistente(t *testing.T) {
	c := Cliente{}
	if err := c.WorktreeAdd(context.Background(), repoTemporal(t), filepath.Join(t.TempDir(), "x"), "nueva", ""); err == nil {
		t.Fatal("esperaba error")
	}
}

func TestParsePorcelain(t *testing.T) {
	s := "worktree /a\nHEAD abc\nbranch refs/heads/main\n\nworktree /b\nHEAD def\ndetached\n\n"
	l := parsePorcelain(s)
	if len(l) != 2 || l[0].Rama != "main" || !l[1].Detached || l[1].Ruta != "/b" {
		t.Fatalf("%+v", l)
	}
}

func TestRamaPorDefecto(t *testing.T) {
	ctx := context.Background()
	c := Cliente{}
	dir := repoTemporal(t)
	git := func(a ...string) {
		cmd := exec.Command("git", a...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", a, err, out)
		}
	}
	if r, err := c.RamaPorDefecto(ctx, dir); err != nil || r != "main" {
		t.Fatalf("con main: %q %v", r, err)
	}
	git("branch", "-m", "main", "master")
	if r, err := c.RamaPorDefecto(ctx, dir); err != nil || r != "master" {
		t.Fatalf("con master: %q %v", r, err)
	}
	git("branch", "-m", "master", "qa")
	if _, err := c.RamaPorDefecto(ctx, dir); err == nil {
		t.Fatal("sin main ni master debería fallar")
	}
	// Un worktree nuevo sin base parte de la rama por defecto.
	git("branch", "-m", "qa", "master")
	base, _ := c.RamaPorDefecto(ctx, dir)
	if err := c.WorktreeAdd(ctx, dir, filepath.Join(t.TempDir(), "wt"), "per-001-x", base); err != nil {
		t.Fatal(err)
	}
}

func TestClonar(t *testing.T) {
	origen := repoTemporal(t)
	destino := filepath.Join(t.TempDir(), "copia")
	c := Cliente{}
	if err := c.Clonar(context.Background(), origen, destino); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(destino, "a.txt")); err != nil {
		t.Fatal(err)
	}
	// la url nunca se lee como opción
	if err := c.Clonar(context.Background(), "--upload-pack=touch "+filepath.Join(t.TempDir(), "x"), filepath.Join(t.TempDir(), "y")); err == nil {
		t.Fatal("una url con forma de opción debía fallar")
	}
}

func TestWorktreeDetachedDeLaBase(t *testing.T) {
	c := Cliente{}
	ctx := context.Background()
	repo := repoTemporal(t) // main tiene checkout aquí
	ruta := filepath.Join(t.TempDir(), "base", "repo")

	if err := c.WorktreeAddDetach(ctx, repo, ruta, "main"); err != nil {
		t.Fatalf("un worktree suelto de main no puede fallar aunque main tenga checkout: %v", err)
	}
	if err := c.WorktreeAddDetach(ctx, repo, ruta, "main"); err != nil {
		t.Fatalf("no idempotente: %v", err)
	}
	lista, err := c.WorktreeList(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	var visto bool
	for _, w := range lista {
		if canonica(w.Ruta) == canonica(ruta) {
			visto = true
			if !w.Detached || w.Rama != "" {
				t.Fatalf("debe estar suelto: %+v", w)
			}
		}
	}
	if !visto {
		t.Fatalf("el worktree no está en la lista: %+v", lista)
	}

	// main avanza; el worktree de la base lo sigue y descarta lo que tenga encima.
	for _, a := range [][]string{{"commit", "--allow-empty", "-m", "dos"}} {
		cmd := exec.Command("git", a...)
		cmd.Dir = repo
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", a, err, out)
		}
	}
	if err := os.WriteFile(filepath.Join(ruta, "a.txt"), []byte("sucio"), 0o644); err != nil {
		t.Fatal(err)
	}
	antes, err := c.Cabeza(ctx, ruta)
	if err != nil {
		t.Fatal(err)
	}
	cambio, err := c.CheckoutDetach(ctx, ruta, "main")
	if err != nil || !cambio {
		t.Fatalf("debía moverse al commit nuevo: %v %v", cambio, err)
	}
	despues, _ := c.Cabeza(ctx, ruta)
	if despues == antes {
		t.Fatal("HEAD no cambió")
	}
	if b, _ := os.ReadFile(filepath.Join(ruta, "a.txt")); string(b) != "x" {
		t.Fatalf("lo sin commitear debía descartarse: %q", b)
	}
	if cambio, err := c.CheckoutDetach(ctx, ruta, "main"); err != nil || cambio {
		t.Fatalf("sin cambios: %v %v", cambio, err)
	}
	if _, err := c.CheckoutDetach(ctx, ruta, "no-existe"); err == nil {
		t.Fatal("una ref que no existe es un error")
	}
	if err := c.WorktreeRemove(ctx, repo, ruta, true); err != nil {
		t.Fatal(err)
	}
}

func TestWorktreeDetachedRegistradoSinCarpeta(t *testing.T) {
	c := Cliente{}
	ctx := context.Background()
	repo := repoTemporal(t)
	ruta := filepath.Join(t.TempDir(), "base", "repo")
	ajeno := filepath.Join(t.TempDir(), "ajeno")
	if err := c.WorktreeAddDetach(ctx, repo, ruta, "main"); err != nil {
		t.Fatal(err)
	}
	// Un worktree que no es de la base, cuya carpeta no está accesible ahora
	// (un disco desmontado, otra distro): no se puede tocar su registro.
	if err := c.WorktreeAddDetach(ctx, repo, ajeno, "main"); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{ruta, ajeno} { // alguien borró las carpetas sin git worktree remove
		if err := os.RemoveAll(p); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.WorktreeAddDetach(ctx, repo, ruta, "main"); err != nil {
		t.Fatalf("debía recrearlo: %v", err)
	}
	if _, err := os.Stat(filepath.Join(ruta, "a.txt")); err != nil {
		t.Fatalf("el worktree recreado no tiene los archivos: %v", err)
	}
	lista, err := c.WorktreeList(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	registrado := func(p string) bool {
		for _, w := range lista {
			if canonica(w.Ruta) == canonica(p) {
				return true
			}
		}
		return false
	}
	if !registrado(ruta) {
		t.Fatal("el worktree de la base debía quedar registrado")
	}
	if !registrado(ajeno) {
		t.Fatal("recrear la base no debía olvidar el registro de un worktree ajeno sin carpeta (git worktree prune)")
	}
}

func TestCommitDeYRepoDeWorktree(t *testing.T) {
	c := Cliente{}
	ctx := context.Background()
	repo := repoTemporal(t)
	cabeza, err := c.CommitDe(ctx, repo, "main")
	if err != nil || len(cabeza) < 40 {
		t.Fatalf("CommitDe(main) = %q, %v", cabeza, err)
	}
	if _, err := c.CommitDe(ctx, repo, "no-existe"); err == nil {
		t.Fatal("una ref que no existe es un error")
	}
	if _, err := c.CommitDe(ctx, repo, "--help"); err == nil {
		t.Fatal("una ref con forma de opción es un error")
	}
	ruta := filepath.Join(t.TempDir(), "base", "repo")
	if err := c.WorktreeAddDetach(ctx, repo, ruta, "main"); err != nil {
		t.Fatal(err)
	}
	comun, err := c.RepoDeWorktree(ctx, ruta)
	if err != nil {
		t.Fatal(err)
	}
	if canonica(comun) != canonica(filepath.Join(repo, ".git")) {
		t.Fatalf("carpeta común = %q, quería %q", comun, filepath.Join(repo, ".git"))
	}
	// Con esa carpeta se puede quitar el worktree sin saber el repo.
	if err := c.WorktreeRemove(ctx, comun, ruta, true); err != nil {
		t.Fatalf("quitar desde la carpeta común: %v", err)
	}
	lista, _ := c.WorktreeList(ctx, repo)
	for _, w := range lista {
		if canonica(w.Ruta) == canonica(ruta) {
			t.Fatal("el worktree debía quedar quitado del repo")
		}
	}
}

func TestDisponibleSegunElPATH(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("falta git")
	}
	if !(Cliente{}).Disponible() {
		t.Fatal("con git en el PATH debía estar disponible")
	}
	t.Setenv("PATH", t.TempDir())
	if (Cliente{}).Disponible() {
		t.Fatal("sin git en el PATH no debía estar disponible")
	}
}
