package app

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/adapters/memstore"
	"github.com/antoniojosev/amnesia/internal/agente"
	"github.com/antoniojosev/amnesia/internal/commits"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/memoria"
	"github.com/antoniojosev/amnesia/internal/workspace"
)

func gitTmp(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func commitTmp(t *testing.T, dir, archivo, msg string) string {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, archivo), []byte(msg+time.Now().String()), 0o644); err != nil {
		t.Fatal(err)
	}
	gitTmp(t, dir, "add", "-A")
	gitTmp(t, dir, "commit", "-q", "-m", msg)
	return gitTmp(t, dir, "rev-parse", "HEAD")
}

// entornoRama es una tarjeta de LS en backlog con su worktree (una rama sobre
// main) y la memoria del workspace «personal», lista para recibir sus commits.
type entornoRama struct {
	tr      *Trabajo
	svc     *Servicio
	ctx     context.Context
	tarjeta domain.Tarjeta
	dir     string
}

func nuevoEntornoRama(t *testing.T, modoCommits string) *entornoRama {
	t.Helper()
	svc, ctx := servicio(t)
	tj, err := svc.CrearTarjeta(ctx, "ls", olga, NuevaTarjeta{Titulo: "Mapa", Estado: "backlog", Responsable: "olga"})
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	gitTmp(t, dir, "init", "-q", "-b", "main")
	gitTmp(t, dir, "config", "user.email", "dev@example.com")
	gitTmp(t, dir, "config", "user.name", "Dev")
	gitTmp(t, dir, "config", "commit.gpgsign", "false")
	commitTmp(t, dir, "base", "base")
	gitTmp(t, dir, "checkout", "-q", "-b", "feature/ls-001-mapa")
	if err := svc.Campo(ctx, "ls", tj.ID, sistema(), "repos", []domain.RepoTrabajo{
		{Repo: "catalogo", Rama: "feature/ls-001-mapa", Base: "main", Worktree: "h:" + dir},
	}); err != nil {
		t.Fatal(err)
	}
	tr := &Trabajo{Svc: svc, Sesiones: agente.NuevoRegistro(), Memoria: &memstore.Almacenes{Dir: t.TempDir()}}
	t.Cleanup(func() { _ = tr.Memoria.Cerrar() })
	tr.UsarWorkspaces([]workspace.Workspace{
		{Nombre: "personal", Host: "h", Raiz: t.TempDir(), Tablero: workspace.Tablero{ID: "ls", Prefijo: "LS"}, Commits: modoCommits},
	})
	mem, err := tr.Memoria.De("personal")
	if err != nil {
		t.Fatal(err)
	}
	if err := mem.GuardarSesion(ctx, domain.Sesion{
		ID: "s1", Workspace: "personal", Repo: "catalogo", Dir: dir, Herramienta: domain.HerramientaClaude, Origen: domain.OrigenAmnesia,
		Tablero: "ls", Tarjeta: tj.ID, Inicio: time.Now().Add(-time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	return &entornoRama{tr: tr, svc: svc, ctx: ctx, tarjeta: tj, dir: dir}
}

func (e *entornoRama) estado(t *testing.T) domain.Tarjeta {
	t.Helper()
	tj, err := e.svc.Tarjeta("ls", e.tarjeta.ID)
	if err != nil {
		t.Fatal(err)
	}
	return tj
}

func notasDeCommit(tj domain.Tarjeta) []domain.Entrada {
	var out []domain.Entrada
	for _, b := range tj.Bitacora {
		if b.Autor.Tipo == domain.AutorCommit {
			out = append(out, b)
		}
	}
	return out
}

// Criterio de M1.8, modo invisible: git log sin ids ni marcas, y aun así la
// tarjeta pasa a en-curso con el primer commit de su rama y registra sus commits.
func TestModoInvisibleLaTarjetaAvanzaYRegistraSusCommitsSinMarcas(t *testing.T) {
	e := nuevoEntornoRama(t, "") // sin declarar el modo: invisible
	cfg, err := e.tr.ConfigMemoria(e.ctx, "personal")
	if err != nil || cfg.Commits != domain.CommitsInvisible {
		t.Fatalf("el defecto es invisible: %+v %v", cfg, err)
	}

	// Recién creado el worktree no hay commits propios: la tarjeta no se mueve.
	if movida, err := e.svc.AvanzarPorRama(e.ctx, "ls", e.tarjeta.ID, e.dir); err != nil || movida || e.estado(t).Estado != "backlog" {
		t.Fatalf("sin commits en la rama: movida=%v err=%v estado=%s", movida, err, e.estado(t).Estado)
	}

	c1 := commitTmp(t, e.dir, "mapa.go", "añade el mapa por estado")
	c2 := commitTmp(t, e.dir, "mapa_test.go", "prueba el mapa")
	if log := gitTmp(t, e.dir, "log", "--format=%B", "main..HEAD"); strings.Contains(log, "LS-") || strings.Contains(strings.ToLower(log), "refs") {
		t.Fatalf("el git log no debe llevar ids ni marcas:\n%s", log)
	}

	if err := e.tr.RegistrarCommits(e.ctx, memoria.PeticionCommits{
		Workspace: "personal", Sesion: "s1", Dir: e.dir, Base: BaseDeWorktree(e.estado(t), e.dir), Tablero: "ls", Tarjeta: e.tarjeta.ID,
	}); err != nil {
		t.Fatal(err)
	}

	tj := e.estado(t)
	if tj.Estado != "en-curso" {
		t.Fatalf("el primer commit de la rama la pasa a en-curso: %s", tj.Estado)
	}
	notas := notasDeCommit(tj)
	if len(notas) != 2 || notas[0].Autor.ID != c1 || notas[1].Autor.ID != c2 || !strings.Contains(notas[0].Texto, "añade el mapa por estado") {
		t.Fatalf("la tarjeta registra sus commits: %+v", notas)
	}
	// Y en la memoria, un hecho por commit.
	rs, err := e.tr.BuscarMemoria(e.ctx, "personal", ConsultaMemoria{Tarjeta: e.tarjeta.ID, Tipos: []domain.TipoObs{domain.ObsHecho}})
	if err != nil || len(rs) != 2 {
		t.Fatalf("hechos en la memoria: %v %v", rs, err)
	}

	// Repetir (otro cierre, otro Stop) no duplica nada ni vuelve a mover.
	if err := e.tr.RegistrarCommits(e.ctx, memoria.PeticionCommits{Workspace: "personal", Sesion: "s1", Dir: e.dir, Base: "main", Tablero: "ls", Tarjeta: e.tarjeta.ID}); err != nil {
		t.Fatal(err)
	}
	if n := len(notasDeCommit(e.estado(t))); n != 2 {
		t.Fatalf("sin duplicados: %d", n)
	}
}

// Una rama que solo trae commits ajenos por un merge (la base local está
// atrasada) no tiene commits propios: la tarjeta no avanza.
func TestAvanzarPorRamaNoCuentaLoQueEntraPorMerge(t *testing.T) {
	e := nuevoEntornoRama(t, "")
	gitTmp(t, e.dir, "checkout", "-q", "-b", "ajena", "main")
	commitTmp(t, e.dir, "ajeno.go", "commit de otra rama")
	gitTmp(t, e.dir, "checkout", "-q", "feature/ls-001-mapa")
	gitTmp(t, e.dir, "merge", "-q", "--no-ff", "-m", "trae lo ajeno", "ajena")
	if movida, err := e.svc.AvanzarPorRama(e.ctx, "ls", e.tarjeta.ID, e.dir); err != nil || movida || e.estado(t).Estado != "backlog" {
		t.Fatalf("lo que entra por merge no es de la tarjeta: movida=%v err=%v estado=%s", movida, err, e.estado(t).Estado)
	}
	commitTmp(t, e.dir, "propio.go", "commit propio")
	if movida, err := e.svc.AvanzarPorRama(e.ctx, "ls", e.tarjeta.ID, e.dir); err != nil || !movida {
		t.Fatalf("con un commit propio sí avanza: movida=%v err=%v", movida, err)
	}
}

// El avance respeta el flujo: solo desde columnas anteriores a en-curso.
func TestAvanzarPorRamaSoloAvanza(t *testing.T) {
	e := nuevoEntornoRama(t, "")
	commitTmp(t, e.dir, "a.go", "trabajo")
	for _, c := range []struct{ desde, quiere string }{{"por-hacer", "en-curso"}, {"revision", "revision"}} {
		if _, err := e.svc.Mover(e.ctx, "ls", e.tarjeta.ID, olga, c.desde); err != nil {
			t.Fatal(err)
		}
		if _, err := e.svc.AvanzarPorRama(e.ctx, "ls", e.tarjeta.ID, e.dir); err != nil || e.estado(t).Estado != c.quiere {
			t.Fatalf("desde %s: %v estado=%s, quería %s", c.desde, err, e.estado(t).Estado, c.quiere)
		}
	}
	// Un worktree que la tarjeta no conoce, o vacío, no mueve nada.
	e2 := nuevoEntornoRama(t, "")
	commitTmp(t, e2.dir, "a.go", "trabajo")
	for _, wt := range []string{"", "/otra/carpeta"} {
		if movida, err := e2.svc.AvanzarPorRama(e2.ctx, "ls", e2.tarjeta.ID, wt); err != nil || movida {
			t.Fatalf("worktree %q: movida=%v err=%v", wt, movida, err)
		}
	}
}

// El vigilante (AplicarCommits) y el cierre (ReflejoHub) pueden llegar a la vez
// con el mismo commit: la nota entra una sola vez aunque comprobar y escribir
// fueran dos pasos separados.
func TestModoVisibleNoDuplicaLaNotaDelCommitEnConcurrencia(t *testing.T) {
	for i := 0; i < 20; i++ {
		e := nuevoEntornoRama(t, domain.CommitsVisible)
		sha := commitTmp(t, e.dir, "a.go", "feat: mapa\n\nrefs LS-001")
		cs := []commits.Commit{{SHA: sha, Autor: "Dev", Mensaje: "feat: mapa\n\nrefs LS-001"}}
		var wg sync.WaitGroup
		salida := make(chan struct{})
		for j := 0; j < 8; j++ {
			wg.Add(1)
			go func(j int) {
				defer wg.Done()
				<-salida
				if j%2 == 0 {
					if err := e.svc.AplicarCommits(e.ctx, "ls", cs, commits.MapeoPorDefecto()); err != nil {
						t.Error(err)
					}
					return
				}
				o := domain.Observacion{Tipo: domain.ObsHecho, Tarjeta: e.tarjeta.ID, Titulo: "commit " + corto(sha) + ": feat: mapa"}
				if _, err := (ReflejoHub{Svc: e.svc}).Reflejar(e.ctx, "ls", domain.Autor{Tipo: domain.AutorCommit, ID: sha}, o, nil); err != nil {
					t.Error(err)
				}
			}(j)
		}
		close(salida)
		wg.Wait()
		if n := len(notasDeCommit(e.estado(t))); n != 1 {
			t.Fatalf("vuelta %d: la nota del commit debía entrar una vez, entró %d", i, n)
		}
	}
}

// Modo visible con marcas: la nota del commit entra una sola vez, venga primero
// de las marcas (AplicarCommits) o de la memoria (RegistrarCommits).
func TestModoVisibleNoDuplicaLaNotaDelCommit(t *testing.T) {
	for _, ordenInverso := range []bool{false, true} {
		e := nuevoEntornoRama(t, domain.CommitsVisible)
		sha := commitTmp(t, e.dir, "a.go", "feat: mapa\n\nrefs LS-001")
		cs := []commits.Commit{{SHA: sha, Autor: "Dev", Mensaje: "feat: mapa\n\nrefs LS-001"}}
		aplicar := func() {
			if err := e.svc.AplicarCommits(e.ctx, "ls", cs, commits.MapeoPorDefecto()); err != nil {
				t.Fatal(err)
			}
		}
		registrar := func() {
			if err := e.tr.RegistrarCommits(e.ctx, memoria.PeticionCommits{Workspace: "personal", Sesion: "s1", Dir: e.dir, Base: "main", Tablero: "ls", Tarjeta: e.tarjeta.ID}); err != nil {
				t.Fatal(err)
			}
		}
		if ordenInverso {
			registrar()
			aplicar()
		} else {
			aplicar()
			registrar()
		}
		tj := e.estado(t)
		if n := len(notasDeCommit(tj)); n != 1 {
			t.Fatalf("inverso=%v: una sola nota por commit, hay %d: %+v", ordenInverso, n, tj.Bitacora)
		}
		if tj.Estado != "en-curso" {
			t.Fatalf("inverso=%v: estado %s", ordenInverso, tj.Estado)
		}
	}
}

// Los objetivos del vigilante llevan la tarjeta de cada sesión.
func TestObjetivosLlevanLaTarjeta(t *testing.T) {
	tr := &Trabajo{Sesiones: agente.NuevoRegistro()}
	tr.Sesiones.Registrar(agente.Sesion{ID: "a", Tablero: "ls", Tarjeta: "LS-001", Worktree: "/wt/a"})
	tr.Sesiones.Registrar(agente.Sesion{ID: "libre", Workspace: "personal", Worktree: "/wt/b"}) // sin tarjeta: no hay a quién aplicar
	got := tr.Objetivos()
	if len(got) != 1 || got[0] != (commits.Objetivo{Tablero: "ls", Tarjeta: "LS-001", Worktree: "/wt/a"}) {
		t.Fatalf("%+v", got)
	}
}

// El `commits:` de la raíz del yaml del workspace gobierna lo que el paquete le
// dice al agente: invisible (defecto) le pide no escribir ids; visible, citarlos.
func TestElPaqueteSigueElModoDeCommitsDelWorkspace(t *testing.T) {
	for modo, quiere := range map[string]string{"": "no escribas ids de tarjeta", domain.CommitsInvisible: "no escribas ids de tarjeta", domain.CommitsVisible: "cita"} {
		e := nuevoEntornoRama(t, modo)
		p, err := e.tr.PaqueteMemoria(e.ctx, "personal", PeticionPaquete{Repo: "catalogo"})
		if err != nil || !strings.Contains(p.Texto, quiere) {
			t.Errorf("modo %q: debía decir %q: %v\n%s", modo, quiere, err, p.Texto)
		}
	}
}
