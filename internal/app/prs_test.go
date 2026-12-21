package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/hub"
	"github.com/antoniojosev/amnesia/internal/workspace"
)

// ghFalso responde por rama y cuenta las consultas.
type ghFalso struct {
	mu      sync.Mutex
	porRama map[string][]domain.PR
	err     error
	llamas  int
	dirs    []string
	cfg     string
}

func (g *ghFalso) PRsDeRama(_ context.Context, dir, rama, cfg string) ([]domain.PR, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.llamas++
	g.dirs = append(g.dirs, dir)
	g.cfg = cfg
	if g.err != nil {
		return nil, g.err
	}
	return g.porRama[rama], nil
}

func (g *ghFalso) cuantas() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.llamas
}

// gitFalso: main es la rama por defecto y qa existe en origin si conQA.
type gitFalso struct{ conQA bool }

func (gitFalso) RamaPorDefecto(context.Context, string) (string, error) { return "origin/main", nil }
func (g gitFalso) RefExiste(_ context.Context, _, ref string) bool {
	return g.conQA && ref == "refs/remotes/origin/qa"
}

func armarPRs(t *testing.T, ws func(*workspace.Workspace)) (*DetectorPRs, *Servicio, string, *ghFalso) {
	t.Helper()
	ctx := context.Background()
	h, _ := hub.Abrir(ctx, hub.NewMemStore())
	svc := NuevoServicio(h)
	yo := domain.Autor{Tipo: domain.AutorPersona, ID: "ana"}
	if _, err := svc.NuevoTablero(ctx, "nub", "NUB", "Nimbo", []string{"ana"}, yo); err != nil {
		t.Fatal(err)
	}
	tj, err := svc.CrearTarjeta(ctx, "nub", yo, NuevaTarjeta{ID: "NUB-090", Titulo: "validar teléfono"})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.Campo(ctx, "nub", tj.ID, yo, "repos", []domain.RepoTrabajo{{Repo: "vitrina", Rama: "fix/nub-090", Base: "qa"}}); err != nil {
		t.Fatal(err)
	}
	raiz := t.TempDir()
	os.MkdirAll(filepath.Join(raiz, "vitrina"), 0o755)
	w := workspace.Workspace{Nombre: "nimbo", Host: "h", Raiz: raiz, Tablero: workspace.Tablero{ID: "nub", Prefijo: "NUB"},
		Identidad: workspace.Identidad{GhConfigDir: "/cfg/gh"}}
	if ws != nil {
		ws(&w)
	}
	tr := &Trabajo{Svc: svc}
	tr.UsarWorkspaces([]workspace.Workspace{w})
	g := &ghFalso{porRama: map[string][]domain.PR{}}
	return &DetectorPRs{Trabajo: tr, Consultor: g, Git: gitFalso{conQA: true}}, svc, tj.ID, g
}

var fusion = time.Date(2026, 10, 21, 21, 9, 32, 0, time.UTC)

func TestRefrescarEscribePRDeQAFusionado(t *testing.T) {
	d, svc, id, g := armarPRs(t, nil)
	g.porRama["fix/nub-090"] = []domain.PR{{Numero: 3893, Base: "qa", Estado: domain.PRFusionado, Fusionado: fusion}}
	res, err := d.Refrescar(context.Background(), "nub", id)
	if err != nil || !res.Consultado || !res.Cambio {
		t.Fatalf("res %+v err %v", res, err)
	}
	tj, _ := svc.Tarjeta("nub", id)
	r := tj.Repos[0]
	if r.PRs.QA != 3893 || len(r.PRs.Main) != 0 || len(r.PRs.Detalle) != 1 || r.PRs.Detalle[0].Estado != domain.PRFusionado {
		t.Fatalf("prs %+v", r.PRs)
	}
	if want := "fusionado " + fusion.Local().Format("2006-01-02"); tj.Despliegue.QA != want || tj.Despliegue.Prod != "" {
		t.Fatalf("despliegue %+v", tj.Despliegue)
	}
	if g.cfg != "/cfg/gh" || g.dirs[0] != filepath.Join(d.Trabajo.workspaces["nub"].Raiz, "vitrina") {
		t.Fatalf("gh corrió en %v con %q", g.dirs, g.cfg)
	}

	// Sin cambios en GitHub no se publica nada nuevo.
	antes := tj.UltimoSeq
	if res, _ = d.Refrescar(context.Background(), "nub", id); res.Cambio {
		t.Fatal("repitió la escritura")
	}
	if tj, _ = svc.Tarjeta("nub", id); tj.UltimoSeq != antes {
		t.Fatalf("seq %d → %d", antes, tj.UltimoSeq)
	}
}

func TestRefrescarPRsAMain(t *testing.T) {
	d, svc, id, g := armarPRs(t, nil)
	g.porRama["fix/nub-090"] = []domain.PR{
		{Numero: 3893, Base: "qa", Estado: domain.PRFusionado, Fusionado: fusion},
		{Numero: 3920, Base: "main", Estado: domain.PRAbierto},
		{Numero: 3901, Base: "main", Estado: domain.PRCerrado},
		{Numero: 3910, Base: "otra", Estado: domain.PRAbierto},
	}
	if _, err := d.Refrescar(context.Background(), "nub", id); err != nil {
		t.Fatal(err)
	}
	tj, _ := svc.Tarjeta("nub", id)
	if p := tj.Repos[0].PRs; p.QA != 3893 || !slices.Equal(p.Main, []int{3920}) {
		t.Fatalf("prs %+v", p)
	}
	if tj.Despliegue.Prod != "PR abierto #3920" {
		t.Fatalf("prod %q", tj.Despliegue.Prod)
	}
	// Se fusiona en main: prod pasa a fusionado.
	luego := fusion.Add(24 * time.Hour)
	g.porRama["fix/nub-090"][1] = domain.PR{Numero: 3920, Base: "main", Estado: domain.PRFusionado, Fusionado: luego}
	d.Refrescar(context.Background(), "nub", id)
	if tj, _ = svc.Tarjeta("nub", id); tj.Despliegue.Prod != "fusionado "+luego.Local().Format("2006-01-02") {
		t.Fatalf("prod %q", tj.Despliegue.Prod)
	}
}

func TestRefrescarSinGhNoTocaNada(t *testing.T) {
	d, svc, id, g := armarPRs(t, nil)
	ctx := context.Background()
	yo := domain.Autor{Tipo: domain.AutorPersona, ID: "ana"}
	svc.Campo(ctx, "nub", id, yo, "despliegue", domain.Despliegue{QA: "importado"})
	g.err = errors.New("gh no está disponible: no está instalado")
	antes, _ := svc.Tarjeta("nub", id)
	res, err := d.Refrescar(ctx, "nub", id)
	if err != nil || res.Consultado || res.Cambio || len(res.Avisos) != 1 {
		t.Fatalf("res %+v err %v", res, err)
	}
	if tj, _ := svc.Tarjeta("nub", id); tj.UltimoSeq != antes.UltimoSeq || tj.Despliegue.QA != "importado" {
		t.Fatalf("cambió la tarjeta: %+v", tj.Despliegue)
	}
	// Sin PRs detectados tampoco se borra lo importado.
	g.err = nil
	if res, _ = d.Refrescar(ctx, "nub", id); !res.Consultado || res.Cambio {
		t.Fatalf("res %+v", res)
	}
}

func TestRamaQAConfigurableYSinQA(t *testing.T) {
	d, svc, id, g := armarPRs(t, func(w *workspace.Workspace) { w.PRs.RamaQA = "develop" })
	g.porRama["fix/nub-090"] = []domain.PR{{Numero: 7, Base: "develop", Estado: domain.PRAbierto}, {Numero: 8, Base: "qa", Estado: domain.PRAbierto}}
	d.Refrescar(context.Background(), "nub", id)
	if tj, _ := svc.Tarjeta("nub", id); tj.Repos[0].PRs.QA != 7 || tj.Despliegue.QA != "PR abierto #7" {
		t.Fatalf("%+v %+v", tj.Repos[0].PRs, tj.Despliegue)
	}

	// Sin rama_qa y sin origin/qa: no hay QA.
	d2, svc2, id2, g2 := armarPRs(t, nil)
	d2.Git = gitFalso{}
	g2.porRama["fix/nub-090"] = []domain.PR{{Numero: 8, Base: "qa", Estado: domain.PRAbierto}}
	d2.Refrescar(context.Background(), "nub", id2)
	if tj, _ := svc2.Tarjeta("nub", id2); tj.Repos[0].PRs.QA != 0 || tj.Despliegue.QA != "" {
		t.Fatalf("%+v %+v", tj.Repos[0].PRs, tj.Despliegue)
	}
}

func TestPedirEsAsincronoYConTope(t *testing.T) {
	d, svc, id, g := armarPRs(t, nil)
	ahora := time.Now()
	d.Reloj = func() time.Time { return ahora }
	g.porRama["fix/nub-090"] = []domain.PR{{Numero: 3893, Base: "qa", Estado: domain.PRFusionado, Fusionado: fusion}}
	tj, _ := svc.Tarjeta("nub", id)
	d.Pedir("nub", tj)
	d.Pedir("nub", tj)
	d.Esperar()
	if g.cuantas() != 1 {
		t.Fatalf("consultas = %d", g.cuantas())
	}
	if tj, _ = svc.Tarjeta("nub", id); tj.Repos[0].PRs.QA != 3893 {
		t.Fatalf("no escribió: %+v", tj.Repos[0].PRs)
	}
	// Dentro del minuto no se vuelve a preguntar; pasado, sí.
	ahora = ahora.Add(30 * time.Second)
	d.Pedir("nub", tj)
	d.Esperar()
	ahora = ahora.Add(31 * time.Second)
	d.Pedir("nub", tj)
	d.Esperar()
	if g.cuantas() != 2 {
		t.Fatalf("consultas = %d", g.cuantas())
	}
	// Una tarjeta sin rama no lanza nada.
	d.Pedir("nub", domain.Tarjeta{ID: "NUB-1"})
	d.Esperar()
	if g.cuantas() != 2 {
		t.Fatalf("consultas = %d", g.cuantas())
	}
}

func TestRefrescarRepoEnOtroHost(t *testing.T) {
	d, svc, id, g := armarPRs(t, nil)
	ctx := context.Background()
	yo := domain.Autor{Tipo: domain.AutorPersona, ID: "ana"}
	svc.Campo(ctx, "nub", id, yo, "repos", []domain.RepoTrabajo{{Repo: "no-esta", Rama: "fix/x"}})
	res, err := d.Refrescar(ctx, "nub", id)
	if err != nil || res.Consultado || len(res.Avisos) != 1 || g.cuantas() != 0 {
		t.Fatalf("res %+v err %v llamadas %d", res, err, g.cuantas())
	}
	if _, err := d.Refrescar(ctx, "otro", id); !errors.Is(err, ErrSinWorkspace) {
		t.Fatalf("err %v", err)
	}
}
