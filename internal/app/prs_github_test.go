package app

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/adapters/gh"
	"github.com/antoniojosev/amnesia/internal/domain"
)

// ghPRsFalso simula gh: PRs por rama, detalle por número y anota las operaciones.
type ghPRsFalso struct {
	mu        sync.Mutex
	sinGH     bool
	errLista  error
	porRama   map[string][]gh.Resumen
	detalles  map[int]gh.Detalle
	ops       []gh.Operacion
	errOp     error
	salidaOp  string
	listas    int
	vistas    int
	logPedido int64
	cfgVista  string
	trasOp    func(gh.Operacion) // con g.mu tomado
}

func (g *ghPRsFalso) Disponible() bool { return !g.sinGH }

func (g *ghPRsFalso) ListarPRs(_ context.Context, _, rama, _ string) ([]gh.Resumen, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.listas++
	if g.errLista != nil {
		return nil, g.errLista
	}
	return append([]gh.Resumen(nil), g.porRama[rama]...), nil
}

func (g *ghPRsFalso) VerPR(_ context.Context, _, cfg string, n int) (gh.Detalle, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.vistas++
	g.cfgVista = cfg
	if g.errLista != nil { // sin sesión o sin remoto: tampoco hay detalle
		return gh.Detalle{}, g.errLista
	}
	d, ok := g.detalles[n]
	if !ok {
		return gh.Detalle{}, &gh.ErrSalida{Codigo: 1, Stderr: "no existe"}
	}
	return d, nil
}

func (g *ghPRsFalso) LogJob(_ context.Context, _, _, _ string, job int64, _ int) ([]string, error) {
	g.logPedido = job
	return []string{"Error: falla"}, nil
}

func (g *ghPRsFalso) Operar(_ context.Context, _, _ string, op gh.Operacion) (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if _, err := gh.Args(op); err != nil {
		return "", err // la misma red que el cliente real
	}
	g.ops = append(g.ops, op)
	if g.trasOp != nil && g.errOp == nil {
		g.trasOp(op)
	}
	return g.salidaOp, g.errOp
}

// gitPRsFalso: main por defecto; ramas empujadas a origin.
type gitPRsFalso struct{ empujadas map[string]bool }

func (gitPRsFalso) RamaPorDefecto(context.Context, string) (string, error) { return "origin/main", nil }
func (g gitPRsFalso) RefExiste(_ context.Context, _, ref string) bool {
	return g.empujadas[strings.TrimPrefix(ref, "refs/remotes/origin/")]
}

func detalleAbierto(n int) gh.Detalle {
	d := gh.Detalle{Numero: n, URL: "https://github.com/acme/vitrina/pull/" + itoaPR(n), Estado: gh.EstadoAbierto,
		Autor: gh.Usuario{Login: "ana"}, Head: "fix/nub-090", Base: "main", Slug: "acme/vitrina",
		Metodos: []string{"squash", "merge"}, Puede: gh.Permisos{Fusionar: true, Revisar: true, Editar: true},
		Checks: []gh.Check{
			{Nombre: "test", Estado: "terminado", Conclusion: "falla", RunID: 111, JobID: 222},
			{Nombre: "lint", Estado: "terminado", Conclusion: "ok", RunID: 112, JobID: 223},
		},
		HilosRevision: []gh.HiloRevision{{ID: "PRRT_1"}},
	}
	d.Vacio()
	return d
}

func itoaPR(n int) string {
	s := ""
	for n > 0 {
		s = string(rune('0'+n%10)) + s
		n /= 10
	}
	return s
}

// armarPRsGitHub: la tarjeta NUB-090 en «en-curso» con la rama fix/nub-090 de vitrina.
func armarPRsGitHub(t *testing.T) (*PRsGitHub, *ghPRsFalso, string) {
	t.Helper()
	d, svc, id, _ := armarPRs(t, nil)
	yo := domain.Autor{Tipo: domain.AutorPersona, ID: "ana"}
	if _, err := svc.Mover(context.Background(), "nub", id, yo, "en-curso"); err != nil {
		t.Fatal(err)
	}
	g := &ghPRsFalso{porRama: map[string][]gh.Resumen{
		"fix/nub-090": {
			{Numero: 3920, Estado: gh.EstadoAbierto, Head: "fix/nub-090", Base: "main", Checks: gh.ResumenChecks{Estado: gh.ChecksFalla, Falla: 1, Total: 2}, Decision: "pendiente"},
			{Numero: 3893, Estado: gh.EstadoFusionado, Head: "fix/nub-090", Base: "qa", Checks: gh.ResumenChecks{Estado: gh.ChecksOK}},
		},
	}, detalles: map[int]gh.Detalle{3920: detalleAbierto(3920)}}
	s := &PRsGitHub{Trabajo: d.Trabajo, GH: g, Git: gitPRsFalso{empujadas: map[string]bool{"fix/nub-090": true}}}
	return s, g, id
}

func TestListarPRsDeTarjetaYEstado(t *testing.T) {
	s, g, id := armarPRsGitHub(t)
	ch, cancelar := s.Suscribir("nub")
	defer cancelar()
	o := ObjetivoPR{Tablero: "nub", Tarjeta: id}
	prs, avisos, err := s.Listar(context.Background(), o, false)
	if err != nil || len(avisos) != 0 || len(prs) != 2 || prs[0].Repo != "vitrina" || prs[0].Numero != 3920 {
		t.Fatalf("prs %+v avisos %v err %v", prs, avisos, err)
	}
	e := s.EstadoTarjeta("nub", id)
	if e == nil || *e != (EstadoPR{Numero: 3920, Estado: gh.EstadoAbierto, Checks: gh.ChecksFalla, Decision: "pendiente"}) {
		t.Fatalf("estado %+v", e)
	}
	select {
	case <-ch:
	default:
		t.Fatal("no avisó al tablero")
	}
	// De la caché: sin otra consulta, y sin aviso porque no cambió nada.
	s.Listar(context.Background(), o, false)
	if g.listas != 1 {
		t.Fatalf("consultas %d", g.listas)
	}
	select {
	case <-ch:
		t.Fatal("avisó sin cambios")
	default:
	}
	s.Listar(context.Background(), o, true)
	if g.listas != 2 {
		t.Fatal("fresco no consultó")
	}
}

func TestListarSinGHDaAvisosNoError(t *testing.T) {
	casos := []struct {
		nombre string
		prep   func(*ghPRsFalso)
		aviso  string
	}{
		{"sin instalar", func(g *ghPRsFalso) { g.sinGH = true }, "cli.github.com"},
		{"sin sesión", func(g *ghPRsFalso) { g.errLista = gh.ErrNoDisponible }, "gh auth login"},
		{"sin remoto", func(g *ghPRsFalso) {
			g.errLista = &gh.ErrSalida{Codigo: 1, Stderr: "none of the git remotes configured for this repository point to a known GitHub host"}
		}, "remoto de GitHub"},
	}
	for _, c := range casos {
		s, g, id := armarPRsGitHub(t)
		c.prep(g)
		prs, avisos, err := s.Listar(context.Background(), ObjetivoPR{Tablero: "nub", Tarjeta: id}, false)
		if err != nil || prs == nil || len(prs) != 0 || len(avisos) != 1 || !strings.Contains(avisos[0], c.aviso) {
			t.Errorf("%s: prs %v avisos %v err %v", c.nombre, prs, avisos, err)
		}
		d, err := s.Detalle(context.Background(), ObjetivoPR{Tablero: "nub", Tarjeta: id}, "vitrina", 3920, false)
		if err != nil || len(d.Avisos) == 0 || d.Numero != 3920 {
			t.Errorf("%s: detalle %+v err %v", c.nombre, d.Avisos, err)
		}
	}
}

func TestDetalleSoloDePRsDeLaRama(t *testing.T) {
	s, g, id := armarPRsGitHub(t)
	o := ObjetivoPR{Tablero: "nub", Tarjeta: id}
	d, err := s.Detalle(context.Background(), o, "vitrina", 3920, false)
	if err != nil || d.Repo != "vitrina" || d.Consultado.IsZero() || g.cfgVista != "/cfg/gh" {
		t.Fatalf("d %+v err %v cfg %q", d, err, g.cfgVista)
	}
	s.Detalle(context.Background(), o, "vitrina", 3920, false)
	if g.vistas != 1 {
		t.Fatalf("caché del detalle: %d vistas", g.vistas)
	}
	for _, c := range []struct {
		repo string
		n    int
		err  error
	}{
		{"vitrina", 1, ErrPRNoExiste},
		{"otro", 3920, ErrPRNoExiste},
		{"vitrina", 0, ErrPRInvalido},
	} {
		if _, err := s.Detalle(context.Background(), o, c.repo, c.n, false); !errors.Is(err, c.err) {
			t.Errorf("%s#%d: err %v", c.repo, c.n, err)
		}
	}
	if _, err := s.Detalle(context.Background(), ObjetivoPR{Tablero: "nub", Tarjeta: "NUB-999"}, "vitrina", 3920, false); !errors.Is(err, domain.ErrTarjetaNoExiste) {
		t.Errorf("tarjeta inexistente: %v", err)
	}
}

func TestLogDeUnJobDelPR(t *testing.T) {
	s, g, id := armarPRsGitHub(t)
	o := ObjetivoPR{Tablero: "nub", Tarjeta: id}
	l, err := s.Log(context.Background(), o, "vitrina", 3920, 222)
	if err != nil || len(l.Lineas) != 1 || g.logPedido != 222 {
		t.Fatalf("%+v %v", l, err)
	}
	if _, err := s.Log(context.Background(), o, "vitrina", 3920, 999); !errors.Is(err, ErrPRNoExiste) {
		t.Fatalf("job ajeno: %v", err)
	}
}

func TestValidarPeticiones(t *testing.T) {
	largo := strings.Repeat("x", gh.MaxCuerpo+1)
	crear := []struct {
		nombre string
		p      PeticionCrearPR
		ok     bool
	}{
		{"bien", PeticionCrearPR{Repo: "vitrina", Titulo: "Arregla", Base: "main"}, true},
		{"sin base", PeticionCrearPR{Repo: "vitrina", Titulo: "Arregla"}, true},
		{"sin repo", PeticionCrearPR{Titulo: "Arregla"}, false},
		{"sin título", PeticionCrearPR{Repo: "vitrina", Titulo: " "}, false},
		{"título de dos líneas", PeticionCrearPR{Repo: "vitrina", Titulo: "a\nb"}, false},
		{"título largo", PeticionCrearPR{Repo: "vitrina", Titulo: strings.Repeat("t", gh.MaxTitulo+1)}, false},
		{"cuerpo largo", PeticionCrearPR{Repo: "vitrina", Titulo: "t", Cuerpo: largo}, false},
		{"base opción", PeticionCrearPR{Repo: "vitrina", Titulo: "t", Base: "--force"}, false},
	}
	for _, c := range crear {
		if err := c.p.Validar(); (err == nil) != c.ok || (err != nil && !errors.Is(err, ErrPRInvalido)) {
			t.Errorf("crear %s: %v", c.nombre, err)
		}
	}
	acciones := []struct {
		nombre string
		a      AccionPR
		ok     bool
	}{
		{"fusionar", AccionPR{Tipo: gh.OpFusionar, Metodo: "squash"}, true},
		{"fusionar sin método", AccionPR{Tipo: gh.OpFusionar}, true},
		{"fusionar método raro", AccionPR{Tipo: gh.OpFusionar, Metodo: "fast-forward"}, false},
		{"auto y cancelar", AccionPR{Tipo: gh.OpFusionar, Auto: true, CancelarAuto: true}, false},
		{"listo", AccionPR{Tipo: gh.OpListo}, true},
		{"reejecutar", AccionPR{Tipo: gh.OpReejecutar, SoloFallidos: true}, true},
		{"reejecutar run negativo", AccionPR{Tipo: gh.OpReejecutar, RunID: -1}, false},
		{"aprobar sin cuerpo", AccionPR{Tipo: gh.OpRevision, Evento: "aprobar"}, true},
		{"cambios sin cuerpo", AccionPR{Tipo: gh.OpRevision, Evento: "cambios"}, false},
		{"revisión evento raro", AccionPR{Tipo: gh.OpRevision, Evento: "rechazar", Cuerpo: "x"}, false},
		{"comentar vacío", AccionPR{Tipo: gh.OpComentar, Cuerpo: "\n"}, false},
		{"comentar largo", AccionPR{Tipo: gh.OpComentar, Cuerpo: largo}, false},
		{"responder", AccionPR{Tipo: gh.OpResponder, Hilo: "PRRT_1", Cuerpo: "hecho"}, true},
		{"responder hilo raro", AccionPR{Tipo: gh.OpResponder, Hilo: "../x", Cuerpo: "hecho"}, false},
		{"resolver sin hilo", AccionPR{Tipo: gh.OpResolver}, false},
		{"acción rara", AccionPR{Tipo: "borrar"}, false},
	}
	for _, c := range acciones {
		if err := c.a.Validar(); (err == nil) != c.ok || (err != nil && !errors.Is(err, ErrPRInvalido)) {
			t.Errorf("acción %s: %v", c.nombre, err)
		}
	}
	s := func(v string) *string { return &v }
	ediciones := []struct {
		nombre string
		e      EdicionPR
		ok     bool
	}{
		{"título", EdicionPR{Titulo: s("nuevo")}, true},
		{"vacía", EdicionPR{}, false},
		{"título vacío", EdicionPR{Titulo: s("")}, false},
		{"cuerpo vacío vale", EdicionPR{Cuerpo: s("")}, true},
		{"labels", EdicionPR{LabelsPoner: []string{"bug"}, LabelsQuitar: []string{"wip"}}, true},
		{"label con coma", EdicionPR{LabelsPoner: []string{"a,b"}}, false},
		{"demasiados", EdicionPR{AsignadosPoner: make([]string, gh.MaxLista+1)}, false},
		{"revisor equipo", EdicionPR{RevisoresPoner: []string{"acme/backend"}}, true},
		{"asignado equipo", EdicionPR{AsignadosPoner: []string{"acme/backend"}}, false},
		{"revisor opción", EdicionPR{RevisoresPoner: []string{"-x"}}, false},
	}
	for _, c := range ediciones {
		if err := c.e.Validar(); (err == nil) != c.ok || (err != nil && !errors.Is(err, ErrPRInvalido)) {
			t.Errorf("edición %s: %v", c.nombre, err)
		}
	}
}

func TestOperacionesSegunEstado(t *testing.T) {
	abierto := detalleAbierto(5)
	borrador := detalleAbierto(5)
	borrador.Estado = gh.EstadoBorrador
	fusionado := detalleAbierto(5)
	fusionado.Estado = gh.EstadoFusionado
	cerrado := detalleAbierto(5)
	cerrado.Estado = gh.EstadoCerrado
	conAuto := detalleAbierto(5)
	conAuto.AutoMerge = &gh.AutoMerge{Metodo: "squash"}
	propio := detalleAbierto(5)
	propio.Puede.Revisar = false
	casos := []struct {
		nombre string
		d      gh.Detalle
		a      AccionPR
		err    error
		n      int
	}{
		{"fusionar abierto (método por defecto)", abierto, AccionPR{Tipo: gh.OpFusionar}, nil, 1},
		{"fusionar con método no permitido", abierto, AccionPR{Tipo: gh.OpFusionar, Metodo: "rebase"}, ErrPRInvalido, 0},
		{"fusionar borrador", borrador, AccionPR{Tipo: gh.OpFusionar, Metodo: "squash"}, ErrPRConflicto, 0},
		{"auto en borrador", borrador, AccionPR{Tipo: gh.OpFusionar, Metodo: "squash", Auto: true}, nil, 1},
		{"fusionar fusionado", fusionado, AccionPR{Tipo: gh.OpFusionar}, ErrPRConflicto, 0},
		{"cancelar auto sin auto", abierto, AccionPR{Tipo: gh.OpFusionar, CancelarAuto: true}, ErrPRConflicto, 0},
		{"cancelar auto", conAuto, AccionPR{Tipo: gh.OpFusionar, CancelarAuto: true}, nil, 1},
		{"listo de abierto", abierto, AccionPR{Tipo: gh.OpListo}, ErrPRConflicto, 0},
		{"listo de borrador", borrador, AccionPR{Tipo: gh.OpListo}, nil, 1},
		{"borrador de borrador", borrador, AccionPR{Tipo: gh.OpBorrador}, ErrPRConflicto, 0},
		{"cerrar cerrado", cerrado, AccionPR{Tipo: gh.OpCerrar}, ErrPRConflicto, 0},
		{"reabrir cerrado", cerrado, AccionPR{Tipo: gh.OpReabrir}, nil, 1},
		{"reabrir fusionado", fusionado, AccionPR{Tipo: gh.OpReabrir}, ErrPRConflicto, 0},
		{"actualizar rama", abierto, AccionPR{Tipo: gh.OpActualizarRama}, nil, 1},
		{"reejecutar fallidos", abierto, AccionPR{Tipo: gh.OpReejecutar, SoloFallidos: true}, nil, 1},
		{"reejecutar todos", abierto, AccionPR{Tipo: gh.OpReejecutar}, nil, 2},
		{"reejecutar run ajeno", abierto, AccionPR{Tipo: gh.OpReejecutar, RunID: 9}, ErrPRNoExiste, 0},
		{"reejecutar run", abierto, AccionPR{Tipo: gh.OpReejecutar, RunID: 112}, nil, 1},
		{"aprobar el propio", propio, AccionPR{Tipo: gh.OpRevision, Evento: "aprobar"}, ErrPRConflicto, 0},
		{"comentar el propio", propio, AccionPR{Tipo: gh.OpRevision, Evento: "comentario", Cuerpo: "x"}, nil, 1},
		{"revisar cerrado", cerrado, AccionPR{Tipo: gh.OpRevision, Evento: "aprobar"}, ErrPRConflicto, 0},
		{"responder hilo ajeno", abierto, AccionPR{Tipo: gh.OpResponder, Hilo: "PRRT_9", Cuerpo: "x"}, ErrPRNoExiste, 0},
		{"resolver hilo", abierto, AccionPR{Tipo: gh.OpResolver, Hilo: "PRRT_1", Resuelto: true}, nil, 1},
	}
	for _, c := range casos {
		ops, err := operacionesDe(c.d, c.a)
		if (c.err == nil && err != nil) || (c.err != nil && !errors.Is(err, c.err)) || len(ops) != c.n {
			t.Errorf("%s: %d ops, err %v", c.nombre, len(ops), err)
			continue
		}
		for _, op := range ops {
			if _, err := gh.Args(op); err != nil {
				t.Errorf("%s: la operación no pasa por gh: %v", c.nombre, err)
			}
		}
	}
}

func TestCrearPR(t *testing.T) {
	s, g, id := armarPRsGitHub(t)
	o := ObjetivoPR{Tablero: "nub", Tarjeta: id}
	// Ya hay uno abierto a main.
	if _, err := s.Crear(context.Background(), o, PeticionCrearPR{Repo: "vitrina", Titulo: "x", Base: "main"}); !errors.Is(err, ErrPRConflicto) {
		t.Fatalf("duplicado: %v", err)
	}
	// Sin empujar.
	s.Git = gitPRsFalso{}
	if _, err := s.Crear(context.Background(), o, PeticionCrearPR{Repo: "vitrina", Titulo: "x", Base: "qa"}); !errors.Is(err, ErrPRConflicto) || !strings.Contains(err.Error(), "empuja") {
		t.Fatalf("sin empujar: %v", err)
	}
	s.Git = gitPRsFalso{empujadas: map[string]bool{"fix/nub-090": true}}
	if _, err := s.Crear(context.Background(), o, PeticionCrearPR{Repo: "vitrina", Titulo: "x", Base: "fix/nub-090"}); !errors.Is(err, ErrPRInvalido) {
		t.Fatalf("base = head: %v", err)
	}
	// A qa (el de qa está fusionado): se crea y devuelve el detalle.
	g.salidaOp = "https://github.com/acme/vitrina/pull/4000"
	g.detalles[4000] = detalleAbierto(4000)
	g.trasOp = func(gh.Operacion) {
		g.porRama["fix/nub-090"] = append(g.porRama["fix/nub-090"], gh.Resumen{Numero: 4000, Estado: gh.EstadoBorrador, Base: "qa"})
	}
	res, err := s.Crear(context.Background(), o, PeticionCrearPR{Repo: "vitrina", Titulo: " Valida teléfono ", Cuerpo: "c", Base: "origin/qa", Borrador: true})
	if err != nil || res.Detalle == nil || res.Detalle.Numero != 4000 {
		t.Fatalf("res %+v err %v", res, err)
	}
	op := g.ops[len(g.ops)-1]
	if op.Tipo != gh.OpCrear || op.Head != "fix/nub-090" || op.Base != "qa" || op.Titulo != "Valida teléfono" || !op.Borrador {
		t.Fatalf("op %+v", op)
	}
	// Sin gh: 422, no 500.
	g.sinGH = true
	if _, err := s.Crear(context.Background(), o, PeticionCrearPR{Repo: "vitrina", Titulo: "x", Base: "dev"}); !errors.Is(err, ErrPRRechazo) {
		t.Fatalf("sin gh: %v", err)
	}
}

func TestAccionYRechazoDeGitHub(t *testing.T) {
	s, g, id := armarPRsGitHub(t)
	o := ObjetivoPR{Tablero: "nub", Tarjeta: id}
	res, err := s.Accion(context.Background(), o, "vitrina", 3920, AccionPR{Tipo: gh.OpFusionar, Metodo: "squash", BorrarRama: true})
	if err != nil || res.Detalle == nil {
		t.Fatalf("res %+v err %v", res, err)
	}
	if op := g.ops[0]; op.Slug != "acme/vitrina" || op.Numero != 3920 || op.Metodo != "squash" || !op.BorrarRama {
		t.Fatalf("op %+v", op)
	}
	g.errOp = &gh.ErrSalida{Codigo: 1, Stderr: "Pull request is not mergeable"}
	if _, err := s.Accion(context.Background(), o, "vitrina", 3920, AccionPR{Tipo: gh.OpComentar, Cuerpo: "x"}); !errors.Is(err, ErrPRRechazo) || !strings.Contains(err.Error(), "not mergeable") {
		t.Fatalf("rechazo: %v", err)
	}
	if _, err := s.Accion(context.Background(), o, "vitrina", 3920, AccionPR{Tipo: gh.OpComentar}); !errors.Is(err, ErrPRInvalido) {
		t.Fatalf("validación: %v", err)
	}
	s.Esperar()
}

func TestBorradorDelPR(t *testing.T) {
	s, _, id := armarPRsGitHub(t)
	svc := s.Trabajo.Svc
	yo := domain.Autor{Tipo: domain.AutorPersona, ID: "ana"}
	ctx := context.Background()
	if _, err := svc.PegarSpec(ctx, "nub", id, yo, "Validar el teléfono\n\nHecho cuando:\n- [ ] acepta +58\n- [ ] rechaza letras", domain.Origen{Tipo: "manual"}, ""); err != nil {
		t.Fatal(err)
	}
	svc.Casilla(ctx, "nub", id, yo, 0, true)
	if err := svc.Decidir(ctx, "nub", id, yo, domain.PayloadDecision{Que: "usar libphonenumber", PorQue: "cubre todos los países"}); err != nil {
		t.Fatal(err)
	}
	b, err := s.Borrador(ctx, ObjetivoPR{Tablero: "nub", Tarjeta: id}, "")
	if err != nil {
		t.Fatal(err)
	}
	if b.Titulo != "validar teléfono" || b.Repo != "vitrina" || b.Head != "fix/nub-090" || b.Base != "qa" {
		t.Fatalf("%+v", b)
	}
	for _, w := range []string{"Validar el teléfono", "- [x] acepta +58", "- [ ] rechaza letras", "usar libphonenumber — cubre todos los países", "Refs " + id} {
		if !strings.Contains(b.Cuerpo, w) {
			t.Errorf("falta %q en\n%s", w, b.Cuerpo)
		}
	}
	if _, err := s.Borrador(ctx, ObjetivoPR{Tablero: "nub", Tarjeta: id}, "otro"); !errors.Is(err, ErrPRNoExiste) {
		t.Fatalf("repo ajeno: %v", err)
	}
}

func TestCicloRefrescaSoloActivasYConTope(t *testing.T) {
	s, g, id := armarPRsGitHub(t)
	ctx := context.Background()
	svc := s.Trabajo.Svc
	yo := domain.Autor{Tipo: domain.AutorPersona, ID: "ana"}
	// Una segunda tarjeta con rama pero en backlog: no se consulta.
	tj2, _ := svc.CrearTarjeta(ctx, "nub", yo, NuevaTarjeta{ID: "NUB-091", Titulo: "otra"})
	svc.Campo(ctx, "nub", tj2.ID, yo, "repos", []domain.RepoTrabajo{{Repo: "vitrina", Rama: "fix/nub-091"}})
	if n := s.Ciclo(ctx); n != 1 || g.listas != 1 {
		t.Fatalf("ciclo %d, consultas %d", n, g.listas)
	}
	if s.EstadoTarjeta("nub", id) == nil || s.EstadoTarjeta("nub", tj2.ID) != nil {
		t.Fatal("estados")
	}
	// Con tope 1 y dos activas, cada vuelta consulta una distinta.
	svc.Mover(ctx, "nub", tj2.ID, yo, "en-curso")
	s.MaxPorCiclo = 1
	s.Ciclo(ctx)
	s.Ciclo(ctx)
	if g.listas != 3 {
		t.Fatalf("consultas %d", g.listas)
	}
	// Sin gh: no consulta nada.
	g.sinGH = true
	if n := s.Ciclo(ctx); n != 0 {
		t.Fatalf("sin gh consultó %d", n)
	}
}

func TestPRDeHilo(t *testing.T) {
	e := nuevoEntornoSesiones(t)
	if out, err := exec.Command("git", "-C", e.repo, "checkout", "-q", "-b", "feat/checkout").CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	g := &ghPRsFalso{porRama: map[string][]gh.Resumen{"feat/checkout": {{Numero: 7, Estado: gh.EstadoAbierto, Head: "feat/checkout", Base: "main", Checks: gh.ResumenChecks{Estado: gh.ChecksOK}, Decision: "aprobado"}}}}
	s := &PRsGitHub{Trabajo: e.tr, GH: g, Reloj: func() time.Time { return time.Now() }}
	e.tr.PRDeHilo = s.PRDeHilo
	res, err := e.tr.AbrirHilo(e.ctx, PeticionAbrirHilo{Workspace: "personal", Repo: "catalogo", Agente: "shell", Nombre: "Checkout"})
	if err != nil {
		t.Fatal(err)
	}
	s.Esperar() // la consulta en segundo plano que lanzó la vista
	prs, avisos, err := s.Listar(e.ctx, ObjetivoPR{Workspace: "personal", Hilo: res.Hilo.Clave}, false)
	if err != nil || len(prs) != 1 || prs[0].Repo != "catalogo" || len(avisos) != 0 {
		t.Fatalf("prs %+v avisos %v err %v", prs, avisos, err)
	}
	vs, err := e.tr.ListarHilos(e.ctx, "personal", "", "")
	if err != nil || len(vs) != 1 {
		t.Fatalf("%v %v", vs, err)
	}
	if vs[0].PR != 7 || vs[0].PREstado == nil || vs[0].PREstado.Checks != gh.ChecksOK {
		t.Fatalf("hilo: pr %d estado %+v", vs[0].PR, vs[0].PREstado)
	}
	s.Esperar()
}
