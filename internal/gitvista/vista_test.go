package gitvista

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/antoniojosev/amnesia/internal/archivos"
)

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	c := exec.Command("git", args...)
	c.Dir = dir
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
}

func escribir(t *testing.T, dir, ruta, s string) {
	t.Helper()
	p := filepath.Join(dir, ruta)
	os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

// escenario: main con a.txt y b.txt; feat con 2 commits (modifica a, crea c,
// borra b) publicado hasta el primero, y en su worktree un cambio sin commit y
// un archivo sin seguimiento.
func escenario(t *testing.T) (repo, wt string) {
	t.Helper()
	repo = t.TempDir()
	for _, a := range [][]string{{"init", "-b", "main"}, {"config", "user.email", "a@b.c"}, {"config", "user.name", "T"}, {"config", "commit.gpgsign", "false"}} {
		git(t, repo, a...)
	}
	escribir(t, repo, "a.txt", "uno\ndos\n")
	escribir(t, repo, "b.txt", "bee\n")
	git(t, repo, "add", ".")
	git(t, repo, "commit", "-m", "base")
	wt = filepath.Join(t.TempDir(), "wt")
	git(t, repo, "worktree", "add", "-b", "feat", wt)
	escribir(t, wt, "a.txt", "uno\ndos\ntres\n")
	escribir(t, wt, "src/c.txt", "ce\n")
	git(t, wt, "add", ".")
	git(t, wt, "commit", "-m", "feat: a y c")
	git(t, wt, "update-ref", "refs/remotes/origin/feat", "HEAD") // "publicado" hasta aquí
	git(t, wt, "rm", "-q", "b.txt")
	git(t, wt, "commit", "-m", "chore: sin b")
	escribir(t, wt, "src/c.txt", "ce\nde\n")
	git(t, wt, "add", "src/c.txt")                       // preparado
	escribir(t, wt, "a.txt", "uno\ndos\ntres\ncuatro\n") // sin preparar
	escribir(t, wt, "nuevo.txt", "n1\nn2\n")             // sin seguimiento
	// main avanza: la rama queda 1 atrás.
	escribir(t, repo, "z.txt", "z\n")
	git(t, repo, "add", ".")
	git(t, repo, "commit", "-m", "main avanza")
	return repo, wt
}

func TestEstadoWorktree(t *testing.T) {
	_, wt := escenario(t)
	e, err := Vista{}.Estado(context.Background(), Consulta{
		Raiz: archivos.Raiz{Dir: wt, Tipo: archivos.TipoWorktree}, Repo: "api", Rama: "feat", Bases: []string{"nope (x)", "main"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if e.Rama != "feat" || e.Base != "main" || e.Adelante != 2 || e.Atras != 1 || e.SinPush != 1 || e.SinCommit != 3 || e.SinCommits {
		t.Fatalf("cabecera: %+v", e)
	}
	// Como VS Code: lo preparado (HEAD↔índice) aparte de lo del árbol (índice↔disco).
	if len(e.Preparados) != 1 || e.Preparados[0].Ruta != "src/c.txt" || e.Preparados[0].Estado != "M" || e.Preparados[0].Anadidas != 1 {
		t.Fatalf("preparados: %+v", e.Preparados)
	}
	if len(e.Cambios) != 1 || e.Cambios[0].Ruta != "a.txt" || e.Cambios[0].Estado != "M" || e.Cambios[0].Anadidas != 1 {
		t.Fatalf("cambios: %+v", e.Cambios)
	}
	if len(e.SinSeguimiento) != 1 || e.SinSeguimiento[0] != "nuevo.txt" {
		t.Fatalf("sin seguimiento: %v", e.SinSeguimiento)
	}
	// Historial completo de la rama, no sólo lo que lleva sobre la base.
	if len(e.Commits) != 3 || e.Commits[0].Mensaje != "chore: sin b" || !e.Commits[0].SinPush || e.Commits[1].SinPush || e.Commits[2].Mensaje != "base" || len(e.Commits[0].Corto) < 4 {
		t.Fatalf("commits: %+v", e.Commits)
	}
}

func TestEstadoCheckoutSoloLectura(t *testing.T) {
	repo, _ := escenario(t)
	// feat no está en checkout en `repo` (main sí): se ve la rama, sin árbol sucio.
	e, err := Vista{}.Estado(context.Background(), Consulta{
		Raiz: archivos.Raiz{Dir: repo, Tipo: archivos.TipoRepo, SoloLectura: true}, Rama: "feat", RamaCheckout: "main", Bases: []string{"main"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !e.SoloLectura || e.RamaCheckout != "main" || e.Rama != "feat" || e.Adelante != 2 || len(e.Cambios) != 3 || len(e.SinSeguimiento) != 0 || e.SinCommit != 0 {
		t.Fatalf("%+v", e)
	}
}

func TestEstadoSinBaseYRamaInexistente(t *testing.T) {
	repo, _ := escenario(t)
	git(t, repo, "branch", "-m", "main", "trunk") // ni main ni master
	e, _ := Vista{}.Estado(context.Background(), Consulta{Raiz: archivos.Raiz{Dir: repo, Tipo: archivos.TipoRepo}, Rama: "feat"})
	if e.Base != "" || len(e.Commits) == 0 || len(e.Commits) > 20 {
		t.Fatalf("sin base: %+v", e)
	}
	e, err := Vista{}.Estado(context.Background(), Consulta{Raiz: archivos.Raiz{Dir: repo, Tipo: archivos.TipoRepo}, Rama: "fantasma"})
	if err != nil || len(e.Commits) != 0 || e.Rama != "fantasma" {
		t.Fatalf("rama inexistente: %+v %v", e, err)
	}
}

func TestDiff(t *testing.T) {
	_, wt := escenario(t)
	q := Consulta{Raiz: archivos.Raiz{Dir: wt, Tipo: archivos.TipoWorktree}, Rama: "feat", Bases: []string{"main"}}
	ctx := context.Background()

	d, err := Vista{}.Diff(ctx, q, "a.txt", "", false)
	if err != nil || strings.Contains(d.Diff, "+tres") || !strings.Contains(d.Diff, "+cuatro") || !strings.Contains(d.Diff, "@@") {
		t.Fatalf("a.txt: %q %v", d.Diff, err)
	}
	d, err = Vista{}.Diff(ctx, q, "src/c.txt", "", true)
	if err != nil || !strings.Contains(d.Diff, "+de") {
		t.Fatalf("preparado: %q %v", d.Diff, err)
	}
	d, err = Vista{}.Diff(ctx, q, "nuevo.txt", "", false)
	if err != nil || !strings.Contains(d.Diff, "+n1") || !strings.Contains(d.Diff, "new file") {
		t.Fatalf("sin seguimiento: %q %v", d.Diff, err)
	}
	e, _ := Vista{}.Estado(ctx, q)
	d, err = Vista{}.Diff(ctx, q, "b.txt", e.Commits[0].Hash, false)
	if err != nil || !strings.Contains(d.Diff, "-bee") {
		t.Fatalf("commit: %q %v", d.Diff, err)
	}
	for _, mala := range []string{"../x", "/etc/passwd", ".git/config", ""} {
		if _, err := (Vista{}).Diff(ctx, q, mala, "", false); !errors.Is(err, archivos.ErrRutaInvalida) {
			t.Errorf("ruta %q: %v", mala, err)
		}
	}
	if _, err := (Vista{}).Diff(ctx, q, "a.txt", "--output=/tmp/x", false); !errors.Is(err, ErrCommitInvalido) {
		t.Errorf("commit malo: %v", err)
	}
}

func TestDiffTruncaAUnMiB(t *testing.T) {
	_, wt := escenario(t)
	escribir(t, wt, "grande.txt", strings.Repeat("linea larga de relleno\n", 80_000))
	d, err := Vista{}.Diff(context.Background(), Consulta{Raiz: archivos.Raiz{Dir: wt}, Rama: "feat", Bases: []string{"main"}}, "grande.txt", "", false)
	if err != nil || !d.Truncado || len(d.Diff) != MaxDiff {
		t.Fatalf("truncado=%v len=%d err=%v", d.Truncado, len(d.Diff), err)
	}
}

// Un repo recién iniciado: todo lo que hay se ve, aunque main aún no exista.
func TestEstadoRepoSinCommits(t *testing.T) {
	repo := t.TempDir()
	git(t, repo, "init", "-b", "main")
	escribir(t, repo, "a.txt", "a\n")
	escribir(t, repo, "src/b.txt", "b\n")
	git(t, repo, "add", "a.txt")
	ctx := context.Background()
	q := Consulta{Raiz: archivos.Raiz{Dir: repo, Tipo: archivos.TipoRepo}, Rama: "main", Bases: []string{"main"}}
	e, err := Vista{}.Estado(ctx, q)
	if err != nil || e.Rama != "main" || !e.SinCommits || e.SinCommit != 2 || len(e.Commits) != 0 {
		t.Fatalf("%+v %v", e, err)
	}
	if len(e.Preparados) != 1 || e.Preparados[0].Ruta != "a.txt" || e.Preparados[0].Estado != "A" || len(e.SinSeguimiento) != 1 || e.SinSeguimiento[0] != "src/b.txt" {
		t.Fatalf("%+v", e)
	}
	d, err := Vista{}.Diff(ctx, q, "a.txt", "", true)
	if err != nil || !strings.Contains(d.Diff, "+a") {
		t.Fatalf("preparado: %q %v", d.Diff, err)
	}
	d, err = Vista{}.Diff(ctx, q, "src/b.txt", "", false)
	if err != nil || !strings.Contains(d.Diff, "+b") {
		t.Fatalf("sin seguimiento: %q %v", d.Diff, err)
	}
}

func TestParsearRenombrado(t *testing.T) {
	cs := parsearCambios("R100\x00viejo.txt\x00nuevo.txt\x00M\x00x.go\x00", "1\t0\t\x00viejo.txt\x00nuevo.txt\x003\t1\tx.go\x00")
	if len(cs) != 2 || cs[0].Ruta != "nuevo.txt" || cs[0].Estado != "R" || cs[1].Anadidas != 3 || cs[1].Quitadas != 1 {
		t.Fatalf("%+v", cs)
	}
}
