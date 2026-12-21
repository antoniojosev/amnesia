package app

import (
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	gitad "github.com/antoniojosev/amnesia/internal/adapters/git"
	"github.com/antoniojosev/amnesia/internal/agente"
	"github.com/antoniojosev/amnesia/internal/pty"
	"github.com/antoniojosev/amnesia/internal/workspace"
)

// preparadorQueFalla no consigue preparar nada (p. ej. git se niega a crear el worktree).
type preparadorQueFalla struct{}

var errPrepararFalso = errors.New("crear worktree: la ruta ya es un worktree de otra rama")

func (preparadorQueFalla) Preparar(context.Context, workspace.Workspace, string, string, string, string, string, string, string) (workspace.Resultado, error) {
	return workspace.Resultado{}, errPrepararFalso
}

func (preparadorQueFalla) Retomar(context.Context, workspace.Workspace, string, string, string) (workspace.Resultado, error) {
	return workspace.Resultado{}, errPrepararFalso
}

// puertoFijo reserva siempre el mismo puerto.
type puertoFijo int

func (p puertoFijo) Reservar(context.Context, string, string, int, int) (int, error) {
	return int(p), nil
}

// terminarAgente hace lo que el envoltorio avisa al daemon cuando claude sale con 0:
// la sesión queda terminada y en la terminal sigue el shell.
func terminarAgente(t *testing.T, e *entornoSesiones, res ResultadoTrabajo) *pty.Terminal {
	t.Helper()
	e.tr.AlSalirAgente(e.ctx, res.Sesion.ID, 0)
	if s, ok := e.tr.Sesiones.Obtener(res.Sesion.ID); !ok || s.Estado != agente.Terminada {
		t.Fatalf("la sesión debería estar terminada: %+v", s)
	}
	term, err := e.tr.Terminales.Obtener(res.Terminal)
	if err != nil || !term.Info().Viva {
		t.Fatalf("tras salir el agente el shell sigue vivo: %v", err)
	}
	return term
}

// responde comprueba que el shell de la terminal sigue recibiendo lo que se escribe.
func responde(t *testing.T, term *pty.Terminal) {
	t.Helper()
	c := term.Enganchar()
	defer c.Soltar()
	if err := term.Escribir([]byte("echo vivo-$((6*7))\n")); err != nil {
		t.Fatalf("escribir en el shell: %v", err)
	}
	var visto strings.Builder
	limite := time.After(10 * time.Second)
	for !strings.Contains(visto.String(), "vivo-42") {
		select {
		case b, ok := <-c.Salida:
			if !ok {
				t.Fatalf("el shell se cerró; salida: %q", visto.String())
			}
			visto.Write(b)
		case <-limite:
			t.Fatalf("el shell no respondió; salida: %q", visto.String())
		}
	}
}

// Retomar una tarjeta cuyo agente terminó cierra su shell para abrir otro, pero
// solo si todo lo demás salió bien: si preparar falla, el shell sigue ahí y se
// puede seguir usando (antes quedaba muerto y la pestaña parecía colgada).
func TestTrabajarQueFallaNoCierraElShell(t *testing.T) {
	t.Setenv("SHELL", "/bin/sh")
	e := nuevoEntornoSesiones(t)
	e.tr.Preparador = preparadorFalso{dir: e.repo}
	tj, err := e.tr.Svc.CrearTarjeta(e.ctx, "ls", olga, NuevaTarjeta{Titulo: "algo"})
	if err != nil {
		t.Fatal(err)
	}
	res, err := e.tr.Trabajar(e.ctx, PeticionTrabajo{Tablero: "ls", Tarjeta: tj.ID, Repo: "catalogo", Autor: olga})
	if err != nil {
		t.Fatal(err)
	}
	leerLanzamiento(t, e.repo)
	shell := terminarAgente(t, e, res)

	e.tr.Preparador = preparadorQueFalla{}
	if _, err := e.tr.Trabajar(e.ctx, PeticionTrabajo{Tablero: "ls", Tarjeta: tj.ID, Repo: "catalogo", Autor: olga}); !errors.Is(err, errPrepararFalso) {
		t.Fatalf("retomar debería fallar al preparar: %v", err)
	}
	if !shell.Info().Viva {
		t.Fatal("un retomar fallido cerró el shell de la tarjeta")
	}
	responde(t, shell)
}

// Si el agente (o la persona) se cambió de rama dentro del worktree de la tarjeta,
// retomar vuelve a ese worktree en esa rama: no recalcula la ruta ni la rama desde
// el título y la plantilla, no cambia de rama y la tarjeta pasa a la que hay, con
// su base de siempre y una línea en la bitácora.
func TestRetomarTarjetaEnElWorktreeQueCambioDeRama(t *testing.T) {
	t.Setenv("SHELL", "/bin/sh")
	e := nuevoEntornoSesiones(t)
	ws := e.ws
	ws.Worktrees = workspace.Worktrees{Ruta: "{repo}-{slug}", Rama: "feature/{slug}", BasePorDefecto: "main"}
	e.tr.UsarWorkspaces([]workspace.Workspace{ws})
	e.tr.Preparador = workspace.Preparador{Git: gitad.Cliente{}, Puertos: puertoFijo(4100)}

	tj, err := e.tr.Svc.CrearTarjeta(e.ctx, "ls", olga, NuevaTarjeta{Titulo: "Roles para fotos"})
	if err != nil {
		t.Fatal(err)
	}
	pedir := PeticionTrabajo{Tablero: "ls", Tarjeta: tj.ID, Repo: "catalogo", Autor: olga}
	res, err := e.tr.Trabajar(e.ctx, pedir)
	if err != nil {
		t.Fatal(err)
	}
	wt := res.Worktree
	if filepath.Dir(wt) != ws.Raiz || !strings.HasPrefix(res.Rama, "feature/") {
		t.Fatalf("primer trabajar: %+v", res)
	}
	leerLanzamiento(t, wt)
	terminarAgente(t, e, res)

	// El agente se pasó a una rama de arreglo dentro del worktree de la tarjeta.
	if out, err := exec.Command("git", "-C", wt, "checkout", "-q", "-b", "fix/otra").CombinedOutput(); err != nil {
		t.Fatalf("checkout: %v\n%s", err, out)
	}
	retomar := func(paso string) ResultadoTrabajo {
		t.Helper()
		limpiarLanzamiento(wt)
		r, err := e.tr.Trabajar(e.ctx, pedir)
		if err != nil {
			t.Fatalf("%s: %v", paso, err)
		}
		if r.Worktree != wt || r.Rama != "fix/otra" {
			t.Fatalf("%s: worktree %q rama %q (esperaba %q y fix/otra)", paso, r.Worktree, r.Rama, wt)
		}
		if _, env := leerLanzamiento(t, wt); env["cwd"] != wt {
			t.Fatalf("%s: claude arrancó en %q, no en el worktree %q", paso, env["cwd"], wt)
		}
		if actual := (gitad.Cliente{}).RamaActual(e.ctx, wt); actual != "fix/otra" {
			t.Fatalf("%s: cambió la rama del worktree a %q", paso, actual)
		}
		return r
	}
	terminarAgente(t, e, retomar("retomar tras cambiar de rama"))

	// La tarjeta cambia de título: la ruta que daría la plantilla ya no es la de su
	// worktree, y retomar sigue yendo al suyo (antes creaba otro worktree y otra rama).
	if err := e.tr.Svc.Campo(e.ctx, "ls", tj.ID, olga, "titulo", "Roles y permisos de fotos"); err != nil {
		t.Fatal(err)
	}
	retomar("retomar tras cambiar de título")

	tj, err = e.tr.Svc.Tarjeta("ls", tj.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(tj.Repos) != 1 || tj.Repos[0].Rama != "fix/otra" || tj.Repos[0].Base != "main" || tj.Repos[0].Worktree != "h:"+wt {
		t.Fatalf("repos de la tarjeta: %+v", tj.Repos)
	}
	notas := 0
	for _, b := range tj.Bitacora {
		if strings.Contains(b.Texto, "fix/otra") && strings.Contains(b.Texto, res.Rama) {
			notas++
		}
	}
	if notas != 1 {
		t.Fatalf("la bitácora debe contar el cambio de rama una vez: %+v", tj.Bitacora)
	}
}
