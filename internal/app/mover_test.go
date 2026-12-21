package app

import (
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/workspace"
)

// resumidorFalso devuelve un resumen fijo y guarda lo que recibió.
type resumidorFalso struct {
	recibido *EntradaTraspaso
	resumen  string
	err      error
}

func (r resumidorFalso) ResumirTraspaso(_ context.Context, e EntradaTraspaso) (string, error) {
	*r.recibido = e
	return r.resumen, r.err
}

// montarMudanza parte del mundo del relevo (tarjeta en catalogo, con cambios sin
// commit y una sesión de Claude con turnos) y añade el repo «pagos» al workspace.
func montarMudanza(t *testing.T) (*mundoRelevo, *EntradaTraspaso) {
	t.Helper()
	m := montarMundoRelevo(t)
	pagos := filepath.Join(m.ws.Raiz, "pagos")
	for _, args := range [][]string{
		{"init", "-q", "-b", "main", pagos},
		{"-C", pagos, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "--allow-empty", "-m", "x"},
	} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	ws := m.ws
	ws.Repos = workspace.Repos{Gestionados: []string{"catalogo", "pagos"}}
	m.tr.UsarWorkspaces([]workspace.Workspace{ws})
	m.tr.Preparador = &preparadorGit{}

	// La conversación de la sesión anterior: la tarjeta la cuenta como suya.
	mem, _ := m.tr.Memoria.De("personal")
	if err := mem.GuardarTurno(m.ctx, domain.Turno{Sesion: "s-anterior", N: 1, Prompt: "el cobro va en pagos, no en catalogo", Respuesta: "Entendido: muevo la lógica de cobro a pagos."}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.tr.Svc.publicar(m.ctx, "ls", domain.EvSesionIniciada, m.tj.ID, olga,
		domain.PayloadSesion{Agente: "claude", SesionID: "s-anterior", Host: "h"}); err != nil {
		t.Fatal(err)
	}
	recibido := &EntradaTraspaso{}
	m.tr.Traspaso = resumidorFalso{recibido: recibido, resumen: "## Qué se pidió\n- llevar el cobro a pagos"}
	return m, recibido
}

// Con cambios sin commit en el worktree que se deja, mover pide confirmación y
// no toca nada.
func TestMoverDeRepoConCambiosSinCommitPideConfirmar(t *testing.T) {
	m, _ := montarMudanza(t)
	_, err := m.tr.MoverDeRepo(m.ctx, PeticionMover{Tablero: "ls", Tarjeta: m.tj.ID, Repo: "pagos", Autor: olga})
	var sc *CambiosSinCommit
	if !errors.As(err, &sc) || !errors.Is(err, ErrCambiosSinCommit) {
		t.Fatalf("debía pedir confirmar: %v", err)
	}
	if sc.Worktree != m.wt || !contiene(sc.Archivos, "roles.go") || !contiene(sc.Archivos, "config.env") {
		t.Errorf("detalle: %+v", sc)
	}
	if err := m.tr.ComprobarMover(m.ctx, PeticionMover{Tablero: "ls", Tarjeta: m.tj.ID, Repo: "pagos"}); !errors.Is(err, ErrCambiosSinCommit) {
		t.Errorf("ComprobarMover debía decir lo mismo: %v", err)
	}
	tj, _ := m.tr.Svc.Tarjeta("ls", m.tj.ID)
	if len(tj.Repos) != 1 || tj.Repos[0].Repo != "catalogo" {
		t.Errorf("la tarjeta no debía cambiar: %+v", tj.Repos)
	}
}

// Confirmado, la tarjeta pasa a un worktree de pagos, la sesión nueva arranca
// allí y su contexto de inicio lleva el traspaso: aviso de repo, hoja de relevo
// de catalogo y resumen de la conversación.
func TestMoverDeRepoArrancaEnElRepoNuevoConElTraspaso(t *testing.T) {
	m, recibido := montarMudanza(t)
	res, err := m.tr.MoverDeRepo(m.ctx, PeticionMover{Tablero: "ls", Tarjeta: m.tj.ID, Repo: "pagos", Confirmar: true, Autor: olga})
	if err != nil {
		t.Fatal(err)
	}
	pagos := filepath.Join(m.ws.Raiz, "pagos")
	if !strings.HasPrefix(res.Worktree, pagos+string(filepath.Separator)) || res.RepoAnterior != "catalogo" || res.WorktreeAnterior != m.wt {
		t.Fatalf("resultado: %+v", res)
	}
	if !esDir(m.wt) {
		t.Error("el worktree anterior no se borra")
	}

	// La tarjeta: pagos es su repo; catalogo (sin PRs) sale de la lista.
	tj, _ := m.tr.Svc.Tarjeta("ls", m.tj.ID)
	if len(tj.Repos) != 1 || tj.Repos[0].Repo != "pagos" || tj.Repos[0].Worktree != "h:"+res.Worktree {
		t.Errorf("repos: %+v", tj.Repos)
	}
	notas := strings.Join(notasDe(t, m.entornoSesiones, m.tj.ID), "\n")
	if !strings.Contains(notas, "movida de catalogo a pagos") || !strings.Contains(notas, m.wt) {
		t.Errorf("bitácora: %s", notas)
	}

	// La sesión nueva corre en el worktree de pagos, en la terminal de la tarjeta.
	args, env := leerLanzamiento(t, res.Worktree)
	if env["cwd"] != res.Worktree || valorDe(args, "--session-id") != res.Sesion || res.Terminal != IDTerminal("ls", m.tj.ID) {
		t.Errorf("lanzamiento: cwd=%q args=%v res=%+v", env["cwd"], args, res)
	}
	for _, a := range args {
		if a == "--resume" {
			t.Error("mover arranca una sesión nueva, no retoma")
		}
	}

	// Al modelo le llegó la conversación y los dos repos.
	if !strings.Contains(recibido.Conversacion, "el cobro va en pagos") || recibido.RepoAnterior != "catalogo" || recibido.RepoNuevo != "pagos" {
		t.Errorf("entrada del resumidor: %+v", recibido)
	}

	ctxIni := sessionStart(t, m.entornoSesiones, res.Sesion)
	for _, quiero := range []string{
		"# Relevo de la sesión anterior", "## Traspaso de repo", "de catalogo a pagos", "no edites allí",
		"## Objetivo", "Que cada rol vea solo sus fotos", "## Conversación anterior (resumen)", "llevar el cobro a pagos",
	} {
		if !strings.Contains(ctxIni, quiero) {
			t.Errorf("el contexto de inicio debía decir %q:\n%s", quiero, ctxIni)
		}
	}
}

// Sin resumidor (o si falla) se mueve igual: el traspaso lleva solo la hoja.
func TestMoverDeRepoSinResumenSigueConLaHoja(t *testing.T) {
	m, recibido := montarMudanza(t)
	m.tr.Traspaso = resumidorFalso{recibido: recibido, err: errors.New("sin red")}
	res, err := m.tr.MoverDeRepo(m.ctx, PeticionMover{Tablero: "ls", Tarjeta: m.tj.ID, Repo: "pagos", Confirmar: true, Autor: olga})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(res.Traspaso, "Conversación anterior") || !strings.Contains(res.Traspaso, "## Objetivo") {
		t.Errorf("traspaso:\n%s", res.Traspaso)
	}
	if !strings.Contains(strings.Join(res.Avisos, "\n"), "no se pudo resumir la conversación: sin red") {
		t.Errorf("avisos: %v", res.Avisos)
	}
}

// Un repo que no es del workspace, o el mismo en el que ya trabaja, se rechaza.
func TestMoverDeRepoRechazaDestinosInvalidos(t *testing.T) {
	m, _ := montarMudanza(t)
	for _, repo := range []string{"catalogo", "ajeno", "../pagos", ""} {
		_, err := m.tr.MoverDeRepo(m.ctx, PeticionMover{Tablero: "ls", Tarjeta: m.tj.ID, Repo: repo, Confirmar: true, Autor: olga})
		if !errors.Is(err, ErrPeticionSesion) {
			t.Errorf("%q: debía rechazarse como petición inválida: %v", repo, err)
		}
	}
}

func TestReposTrasMoverConservaElOrigenConPRs(t *testing.T) {
	repos := []domain.RepoTrabajo{
		{Repo: "api", PRs: domain.PRs{QA: 12}},
		{Repo: "web", PRs: domain.PRs{Main: []int{3}}},
	}
	out := reposTrasMover(repos, "api", domain.RepoTrabajo{Repo: "web", Rama: "feat/x"})
	if len(out) != 2 || out[0].Repo != "api" || out[1].Repo != "web" || out[1].Rama != "feat/x" || len(out[1].PRs.Main) != 1 {
		t.Errorf("repos: %+v", out)
	}
}
