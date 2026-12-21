package app

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/archivos"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/hub"
	"github.com/antoniojosev/amnesia/internal/workspace"
)

func gitEn(t *testing.T, dir string, args ...string) {
	t.Helper()
	c := exec.Command("git", args...)
	c.Dir = dir
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
}

func repoGit(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(dir, "a.txt"), []byte("uno\n"), 0o644)
	for _, a := range [][]string{{"init", "-b", "main"}, {"config", "user.email", "a@b.c"}, {"config", "user.name", "T"}, {"config", "commit.gpgsign", "false"}, {"add", "."}, {"commit", "-m", "i"}} {
		gitEn(t, dir, a...)
	}
}

func rutaReal(t *testing.T, p string) string {
	t.Helper()
	r, err := filepath.EvalSymlinks(p)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestRaizPorRamaSinRepo(t *testing.T) {
	ctx := context.Background()
	h, _ := hub.Abrir(ctx, hub.NewMemStore())
	svc := NuevoServicio(h)
	yo := domain.Autor{Tipo: domain.AutorPersona, ID: "olga"}
	if _, err := svc.NuevoTablero(ctx, "nub", "NUB", "Nimbo", []string{"olga"}, yo); err != nil {
		t.Fatal(err)
	}
	conRama := func(rama, base string) string {
		tj, err := svc.CrearTarjeta(ctx, "nub", yo, NuevaTarjeta{Titulo: "x " + rama})
		if err != nil {
			t.Fatal(err)
		}
		if err := svc.Campo(ctx, "nub", tj.ID, yo, "repos", []domain.RepoTrabajo{{Rama: rama, Base: base}}); err != nil {
			t.Fatal(err)
		}
		return tj.ID
	}
	raiz := t.TempDir()
	repoGit(t, filepath.Join(raiz, "api"))
	repoGit(t, filepath.Join(raiz, "web"))
	// feat/wt: checkout en un worktree de web. feat/local: sólo rama local en api.
	// feat/remota: sólo origin/feat/remota en web.
	wt := filepath.Join(t.TempDir(), "wt")
	gitEn(t, filepath.Join(raiz, "web"), "worktree", "add", "-b", "feat/wt", wt)
	gitEn(t, filepath.Join(raiz, "api"), "branch", "feat/local")
	gitEn(t, filepath.Join(raiz, "web"), "update-ref", "refs/remotes/origin/feat/remota", "HEAD")

	idWT, idLocal, idRemota, idNada := conRama("feat/wt", "qa (x)"), conRama("feat/local", ""), conRama("feat/remota", ""), conRama("feat/nada", "")
	tr := &Trabajo{Svc: svc}
	tr.UsarWorkspaces([]workspace.Workspace{{
		Nombre: "nimbo", Host: "h", Raiz: raiz, Repos: workspace.Repos{Gestionados: []string{"api", "web"}},
		Worktrees: workspace.Worktrees{BasePorDefecto: "main"}, Tablero: workspace.Tablero{ID: "nub", Prefijo: "NUB"},
	}})
	ahora := time.Now()
	a := NuevoArchivos(tr)
	a.Cache.Ahora = func() time.Time { return ahora }

	u, err := a.Ubicacion("nub", idWT)
	if err != nil || u.Tipo != archivos.TipoWorktree || u.SoloLectura || rutaReal(t, u.Dir) != rutaReal(t, wt) || u.Repo != "web" || u.Rama != "feat/wt" {
		t.Fatalf("worktree: %+v %v", u, err)
	}
	if len(u.Bases) != 2 || u.Bases[0] != "qa (x)" || u.Bases[1] != "main" {
		t.Fatalf("bases: %v", u.Bases)
	}
	u, err = a.Ubicacion("nub", idLocal)
	if err != nil || u.Tipo != archivos.TipoRepo || !u.SoloLectura || u.Repo != "api" || u.Rama != "feat/local" || u.RamaCheckout != "main" {
		t.Fatalf("local: %+v %v", u, err)
	}
	u, err = a.Ubicacion("nub", idRemota)
	if err != nil || u.Tipo != archivos.TipoRepo || !u.SoloLectura || u.Repo != "web" || u.Rama != "feat/remota" || u.RamaCheckout != "main" {
		t.Fatalf("remota: %+v %v", u, err)
	}
	// Sin la rama en ningún repo y con dos gestionados: no hay a qué caer.
	if _, err := a.Ubicacion("nub", idNada); !errors.Is(err, ErrSinRepo) {
		t.Fatalf("nada: %v", err)
	}

	// Caché de 30 s: un worktree nuevo no se ve hasta que vence.
	wt2 := filepath.Join(t.TempDir(), "wt2")
	gitEn(t, filepath.Join(raiz, "api"), "worktree", "add", wt2, "feat/local")
	if u, _ = a.Ubicacion("nub", idLocal); u.Tipo != archivos.TipoRepo {
		t.Fatalf("dentro del TTL debía seguir en el checkout: %+v", u)
	}
	ahora = ahora.Add(TTLBusquedaRama + time.Second)
	if u, _ = a.Ubicacion("nub", idLocal); u.Tipo != archivos.TipoWorktree || rutaReal(t, u.Dir) != rutaReal(t, wt2) {
		t.Fatalf("vencido el TTL debía ver el worktree: %+v", u)
	}
}
