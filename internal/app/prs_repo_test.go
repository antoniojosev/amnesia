package app

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/workspace"
)

// commitEn hace un commit vacío en la rama actual con fecha fija.
func commitEn(t *testing.T, dir, fecha string) {
	t.Helper()
	c := exec.Command("git", "commit", "--allow-empty", "-m", "c "+fecha)
	c.Dir = dir
	c.Env = append(os.Environ(), "GIT_COMMITTER_DATE="+fecha, "GIT_AUTHOR_DATE="+fecha)
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("commit: %v %s", err, out)
	}
}

// ramaCon crea en dir la rama (local o solo en origin) con un commit de esa fecha.
func ramaCon(t *testing.T, dir, rama, fecha string, remota bool) {
	t.Helper()
	gitEn(t, dir, "checkout", "-q", "-b", "tmp-"+strings.ReplaceAll(rama, "/", "-")+fecha[:4])
	commitEn(t, dir, fecha)
	if remota {
		gitEn(t, dir, "update-ref", "refs/remotes/origin/"+rama, "HEAD")
	} else {
		gitEn(t, dir, "branch", rama)
	}
	gitEn(t, dir, "checkout", "-q", "main")
}

func TestDeducirRepoDeLaRama(t *testing.T) {
	raiz := t.TempDir()
	for _, r := range []string{"vitrina", "brujula", "bodega"} {
		repoGit(t, filepath.Join(raiz, r))
	}
	// local: solo en brujula. remota: solo origin/ en bodega. dos: local en vitrina
	// (vieja) y en bodega (nueva). local-gana: origin/ nueva en vitrina, local vieja en brujula.
	// prefijo: «fix/a/b» en vitrina no vale para «fix/a».
	ramaCon(t, filepath.Join(raiz, "brujula"), "fix/local", "2026-01-01T00:00:00Z", false)
	ramaCon(t, filepath.Join(raiz, "bodega"), "fix/remota", "2026-01-01T00:00:00Z", true)
	ramaCon(t, filepath.Join(raiz, "vitrina"), "fix/dos", "2025-01-01T00:00:00Z", false)
	ramaCon(t, filepath.Join(raiz, "bodega"), "fix/dos", "2026-06-01T00:00:00Z", false)
	ramaCon(t, filepath.Join(raiz, "vitrina"), "fix/local-gana", "2026-06-01T00:00:00Z", true)
	ramaCon(t, filepath.Join(raiz, "brujula"), "fix/local-gana", "2025-01-01T00:00:00Z", false)
	ramaCon(t, filepath.Join(raiz, "vitrina"), "fix/a/b", "2026-01-01T00:00:00Z", false)

	ws := workspace.Workspace{Nombre: "nimbo", Host: "h", Raiz: raiz,
		Repos: workspace.Repos{Gestionados: []string{"vitrina", "brujula", "fantasma"}, Contexto: []string{"bodega", "../fuera"}}}
	casos := []struct {
		rama, repo string
	}{
		{"fix/local", "brujula"},
		{"fix/remota", "bodega"},
		{"fix/dos", "bodega"},
		{"fix/local-gana", "brujula"},
		{"fix/nada", ""},
		{"fix/a", ""},
		{"-x", ""},
		{"a..b", ""},
	}
	for _, c := range casos {
		t.Run(c.rama, func(t *testing.T) {
			repo, dir, ok := deducirRepo(context.Background(), ws, c.rama)
			if repo != c.repo || ok != (c.repo != "") {
				t.Fatalf("repo %q ok %v, quería %q", repo, ok, c.repo)
			}
			if ok && dir != filepath.Join(raiz, c.repo) {
				t.Fatalf("dir %q", dir)
			}
		})
	}
}

func TestPRsDeTarjetaSinRepoLoDeduce(t *testing.T) {
	s, g, id := armarPRsGitHub(t)
	ctx := context.Background()
	ws, _ := s.Trabajo.Workspace("nub")
	// vitrina es un repo de verdad con la rama solo en origin; la tarjeta no dice el repo.
	dir := filepath.Join(ws.Raiz, "vitrina")
	repoGit(t, dir)
	ramaCon(t, dir, "fix/nub-090", "2026-01-01T00:00:00Z", true)
	ws.Repos.Gestionados = []string{"brujula", "vitrina"}
	s.Trabajo.UsarWorkspaces([]workspace.Workspace{ws})
	yo := domain.Autor{Tipo: domain.AutorPersona, ID: "ana"}
	sinRepo := []domain.RepoTrabajo{{Repo: "", Rama: "fix/nub-090", Base: "main"}}
	if err := s.Trabajo.Svc.Campo(ctx, "nub", id, yo, "repos", sinRepo); err != nil {
		t.Fatal(err)
	}

	prs, avisos, err := s.Listar(ctx, ObjetivoPR{Tablero: "nub", Tarjeta: id}, false)
	if err != nil || len(avisos) != 0 || len(prs) != 2 || prs[0].Repo != "vitrina" {
		t.Fatalf("prs %+v avisos %v err %v", prs, avisos, err)
	}
	if e := s.EstadoTarjeta("nub", id); e == nil || e.Numero != 3920 {
		t.Fatalf("estado %+v", e)
	}
	if _, err := s.Detalle(ctx, ObjetivoPR{Tablero: "nub", Tarjeta: id}, "vitrina", 3920, false); err != nil {
		t.Fatalf("detalle: %v", err)
	}
	if b, err := s.Borrador(ctx, ObjetivoPR{Tablero: "nub", Tarjeta: id}, ""); err != nil || b.Repo != "vitrina" || b.Head != "fix/nub-090" {
		t.Fatalf("borrador %+v err %v", b, err)
	}
	if g.listas == 0 {
		t.Fatal("no consultó gh")
	}
	// La tarjeta no se escribe.
	tj, _ := s.Trabajo.Svc.Tarjeta("nub", id)
	if len(tj.Repos) != 1 || tj.Repos[0].Repo != "" {
		t.Fatalf("la tarjeta cambió: %+v", tj.Repos)
	}
	// En caché: aunque el repo pierda la rama, sigue deducido.
	gitEn(t, dir, "update-ref", "-d", "refs/remotes/origin/fix/nub-090")
	if prs, _, _ := s.Listar(ctx, ObjetivoPR{Tablero: "nub", Tarjeta: id}, false); len(prs) == 0 || prs[0].Repo != "vitrina" {
		t.Fatalf("no usó la caché: %+v", prs)
	}

	// Una rama que no está en ningún repo: aviso claro, sin «: » delante.
	otra := []domain.RepoTrabajo{{Repo: "", Rama: "fix/perdida", Base: "main"}}
	if err := s.Trabajo.Svc.Campo(ctx, "nub", id, yo, "repos", otra); err != nil {
		t.Fatal(err)
	}
	prs, avisos, _ = s.Listar(ctx, ObjetivoPR{Tablero: "nub", Tarjeta: id}, false)
	if len(prs) != 0 || len(avisos) != 1 || avisos[0] != "la rama fix/perdida no está en ningún repo de este workspace" {
		t.Fatalf("prs %+v avisos %q", prs, avisos)
	}
}
