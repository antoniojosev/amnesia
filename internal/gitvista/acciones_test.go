package gitvista

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/antoniojosev/amnesia/internal/archivos"
)

func hacer(t *testing.T, q Consulta, a Accion) Resultado {
	t.Helper()
	r, err := Vista{}.Ejecutar(context.Background(), q, a)
	if err != nil {
		t.Fatalf("%s: %v", a.Accion, err)
	}
	return r
}

func estadoDe(t *testing.T, q Consulta) Estado {
	t.Helper()
	e, err := Vista{}.Estado(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func TestAccionesPrepararDespreparar(t *testing.T) {
	_, wt := escenario(t)
	q := Consulta{Raiz: archivos.Raiz{Dir: wt, Tipo: archivos.TipoWorktree}, Rama: "feat", Bases: []string{"main"}}
	if e := estadoDe(t, q); !e.Escribible {
		t.Fatalf("debería ser escribible: %+v", e)
	}
	hacer(t, q, Accion{Accion: Preparar, Rutas: []string{"a.txt", "nuevo.txt"}})
	e := estadoDe(t, q)
	if len(e.Preparados) != 3 || len(e.Cambios) != 0 || len(e.SinSeguimiento) != 0 {
		t.Fatalf("tras preparar: %+v", e)
	}
	hacer(t, q, Accion{Accion: Despreparar, Rutas: []string{"src/c.txt"}})
	e = estadoDe(t, q)
	if len(e.Preparados) != 2 || len(e.Cambios) != 1 || e.Cambios[0].Ruta != "src/c.txt" {
		t.Fatalf("tras despreparar uno: %+v", e)
	}
	hacer(t, q, Accion{Accion: Despreparar, Todo: true})
	e = estadoDe(t, q)
	if len(e.Preparados) != 0 || len(e.Cambios) != 2 || len(e.SinSeguimiento) != 1 {
		t.Fatalf("tras despreparar todo: %+v", e)
	}
	hacer(t, q, Accion{Accion: Preparar, Todo: true})
	if e = estadoDe(t, q); len(e.Preparados) != 3 {
		t.Fatalf("tras preparar todo: %+v", e)
	}
}

func TestAccionesDescartar(t *testing.T) {
	_, wt := escenario(t)
	q := Consulta{Raiz: archivos.Raiz{Dir: wt, Tipo: archivos.TipoWorktree}, Rama: "feat", Bases: []string{"main"}}
	hacer(t, q, Accion{Accion: Descartar, Rutas: []string{"a.txt", "nuevo.txt"}})
	if _, err := os.Stat(filepath.Join(wt, "nuevo.txt")); !os.IsNotExist(err) {
		t.Fatalf("nuevo.txt debería borrarse: %v", err)
	}
	b, _ := os.ReadFile(filepath.Join(wt, "a.txt"))
	if string(b) != "uno\ndos\ntres\n" {
		t.Fatalf("a.txt: %q", b)
	}
	e := estadoDe(t, q)
	if len(e.Preparados) != 1 || len(e.Cambios) != 0 || len(e.SinSeguimiento) != 0 {
		t.Fatalf("lo preparado no se toca: %+v", e)
	}
	escribir(t, wt, "a.txt", "x\n")
	escribir(t, wt, "dir/suelto.txt", "s\n")
	hacer(t, q, Accion{Accion: Descartar, Todo: true})
	if e = estadoDe(t, q); len(e.Cambios) != 0 || len(e.SinSeguimiento) != 0 || len(e.Preparados) != 1 {
		t.Fatalf("descartar todo: %+v", e)
	}
}

func TestAccionesCommitEnmendarDeshacer(t *testing.T) {
	_, wt := escenario(t)
	q := Consulta{Raiz: archivos.Raiz{Dir: wt, Tipo: archivos.TipoWorktree}, Rama: "feat", Bases: []string{"main"}}
	if _, err := (Vista{}).Ejecutar(context.Background(), q, Accion{Accion: HacerCommit, Mensaje: "  "}); !errors.Is(err, ErrAccionInvalida) {
		t.Fatalf("sin mensaje: %v", err)
	}
	hacer(t, q, Accion{Accion: HacerCommit, Mensaje: "feat: c con de"})
	e := estadoDe(t, q)
	if e.Commits[0].Mensaje != "feat: c con de" || len(e.Preparados) != 0 || len(e.Cambios) != 1 {
		t.Fatalf("commit: %+v", e)
	}
	hacer(t, q, Accion{Accion: HacerCommit, Mensaje: "feat: c con de\n\ncuerpo", Enmendar: true})
	e = estadoDe(t, q)
	if len(e.Commits) != 4 {
		t.Fatalf("enmendar no agrega commit: %+v", e.Commits)
	}
	det, err := Vista{}.Commit(context.Background(), q, e.Commits[0].Hash)
	if err != nil || det.Cuerpo != "cuerpo" || len(det.Archivos) != 1 || det.Archivos[0].Ruta != "src/c.txt" || det.Archivos[0].Anadidas != 1 {
		t.Fatalf("detalle: %+v %v", det, err)
	}
	// Commit de todo sin nada preparado: entra también lo sin seguimiento.
	hacer(t, q, Accion{Accion: HacerCommit, Mensaje: "todo", Todo: true})
	e = estadoDe(t, q)
	if len(e.Cambios) != 0 || len(e.SinSeguimiento) != 0 || e.Commits[0].Mensaje != "todo" {
		t.Fatalf("commit todo: %+v", e)
	}
	hacer(t, q, Accion{Accion: DeshacerCommit})
	e = estadoDe(t, q)
	if e.Commits[0].Mensaje != "feat: c con de" || len(e.Preparados) != 2 {
		t.Fatalf("deshacer: %+v", e)
	}
}

func TestAccionesStash(t *testing.T) {
	_, wt := escenario(t)
	q := Consulta{Raiz: archivos.Raiz{Dir: wt, Tipo: archivos.TipoWorktree}, Rama: "feat", Bases: []string{"main"}}
	hacer(t, q, Accion{Accion: Guardar, Mensaje: "a medias", SinSeguimiento: true})
	e := estadoDe(t, q)
	if len(e.Stashes) != 1 || !strings.Contains(e.Stashes[0].Mensaje, "a medias") || e.SinCommit != 0 {
		t.Fatalf("stash: %+v", e)
	}
	hacer(t, q, Accion{Accion: AplicarStash, Indice: 0})
	if e = estadoDe(t, q); len(e.Stashes) != 1 || e.SinCommit != 3 {
		t.Fatalf("aplicar: %+v", e)
	}
	hacer(t, q, Accion{Accion: Descartar, Todo: true})
	hacer(t, q, Accion{Accion: Despreparar, Todo: true})
	hacer(t, q, Accion{Accion: Descartar, Todo: true})
	hacer(t, q, Accion{Accion: SacarStash, Indice: 0})
	if e = estadoDe(t, q); len(e.Stashes) != 0 || e.SinCommit != 3 {
		t.Fatalf("pop: %+v", e)
	}
	hacer(t, q, Accion{Accion: Guardar})
	hacer(t, q, Accion{Accion: BorrarStash, Indice: 0})
	if e = estadoDe(t, q); len(e.Stashes) != 0 || len(e.SinSeguimiento) != 1 {
		t.Fatalf("drop: %+v", e)
	}
}

func TestAccionesPushPull(t *testing.T) {
	repo, wt := escenario(t)
	remoto := t.TempDir()
	git(t, remoto, "init", "-q", "--bare")
	git(t, repo, "remote", "add", "origin", remoto)
	q := Consulta{Raiz: archivos.Raiz{Dir: wt, Tipo: archivos.TipoWorktree}, Rama: "feat", Bases: []string{"main"}}
	hacer(t, q, Accion{Accion: Subir}) // sin upstream: lo crea
	e := estadoDe(t, q)
	if e.Upstream != "origin/feat" || e.SinPush != 0 {
		t.Fatalf("push: %+v", e)
	}
	hacer(t, q, Accion{Accion: Buscar})
	hacer(t, q, Accion{Accion: Traer})
}

func TestAccionesSoloLecturaYRutas(t *testing.T) {
	repo, wt := escenario(t)
	ctx := context.Background()
	// feat no está en checkout en repo.
	q := Consulta{Raiz: archivos.Raiz{Dir: repo, Tipo: archivos.TipoRepo}, Rama: "feat", Bases: []string{"main"}}
	if _, err := (Vista{}).Ejecutar(ctx, q, Accion{Accion: Preparar, Todo: true}); !errors.Is(err, ErrNoEscribible) {
		t.Fatalf("sin checkout: %v", err)
	}
	q = Consulta{Raiz: archivos.Raiz{Dir: wt, SoloLectura: true}, Rama: "feat"}
	if _, err := (Vista{}).Ejecutar(ctx, q, Accion{Accion: Preparar, Todo: true}); !errors.Is(err, ErrNoEscribible) {
		t.Fatalf("solo lectura: %v", err)
	}
	q.Raiz.SoloLectura = false
	for _, mala := range []string{"../x", "/etc/passwd", ".git/config"} {
		if _, err := (Vista{}).Ejecutar(ctx, q, Accion{Accion: Preparar, Rutas: []string{mala}}); !errors.Is(err, archivos.ErrRutaInvalida) {
			t.Errorf("ruta %q: %v", mala, err)
		}
	}
	if _, err := (Vista{}).Ejecutar(ctx, q, Accion{Accion: "rebase"}); !errors.Is(err, ErrAccionInvalida) {
		t.Errorf("acción desconocida: %v", err)
	}
	if _, err := (Vista{}).Ejecutar(ctx, q, Accion{Accion: Preparar}); !errors.Is(err, ErrAccionInvalida) {
		t.Errorf("sin rutas: %v", err)
	}
	if _, err := (Vista{}).Ejecutar(ctx, q, Accion{Accion: AplicarStash, Indice: 3}); !errors.Is(err, ErrGit) {
		t.Errorf("stash inexistente: %v", err)
	}
}

func TestAccionesRepoSinCommits(t *testing.T) {
	repo := t.TempDir()
	for _, a := range [][]string{{"init", "-b", "main"}, {"config", "user.email", "a@b.c"}, {"config", "user.name", "T"}, {"config", "commit.gpgsign", "false"}} {
		git(t, repo, a...)
	}
	escribir(t, repo, "a.txt", "a\n")
	escribir(t, repo, "b.txt", "b\n")
	q := Consulta{Raiz: archivos.Raiz{Dir: repo, Tipo: archivos.TipoRepo}, Rama: "main"}
	hacer(t, q, Accion{Accion: Preparar, Todo: true})
	hacer(t, q, Accion{Accion: Despreparar, Rutas: []string{"b.txt"}})
	e := estadoDe(t, q)
	if len(e.Preparados) != 1 || len(e.SinSeguimiento) != 1 {
		t.Fatalf("sin commits: %+v", e)
	}
	hacer(t, q, Accion{Accion: HacerCommit, Mensaje: "inicial"})
	if e = estadoDe(t, q); e.SinCommits || len(e.Commits) != 1 {
		t.Fatalf("primer commit: %+v", e)
	}
	det, err := Vista{}.Commit(context.Background(), q, e.Commits[0].Hash)
	if err != nil || len(det.Archivos) != 1 || det.Archivos[0].Estado != "A" {
		t.Fatalf("detalle raíz: %+v %v", det, err)
	}
	hacer(t, q, Accion{Accion: DeshacerCommit})
	if e = estadoDe(t, q); !e.SinCommits || len(e.Preparados) != 1 {
		t.Fatalf("deshacer primer commit: %+v", e)
	}
}
