package cierre

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/agente"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/memoria"
)

// fuenteConCommits es la fuente falsa de siempre más el registro de commits.
type fuenteConCommits struct {
	fuenteFalsa
	peticiones []memoria.PeticionCommits
	err        error
}

func (f *fuenteConCommits) RegistrarCommits(_ context.Context, p memoria.PeticionCommits) error {
	f.peticiones = append(f.peticiones, p)
	return f.err
}

// Al cerrar una sesión con tarjeta, el cierre pide registrar los commits de la
// rama de la tarjeta: la base sale de su worktree.
func TestCierreRegistraLosCommitsDeLaRamaDeLaTarjeta(t *testing.T) {
	ej := &ejecutorFalso{}
	ej.res.Resumen = "Hecho."
	w, svc, reg, id := montar(t, ej)
	fuente := &fuenteConCommits{}
	w.Fuente = fuente
	ctx := context.Background()
	if err := svc.Campo(ctx, "per", id, domain.Autor{Tipo: domain.AutorSistema, ID: "amnesia"}, "repos", []domain.RepoTrabajo{
		{Repo: "mapa", Rama: "feature/per-1", Base: "main", Worktree: "h:/wt"},
	}); err != nil {
		t.Fatal(err)
	}
	reg.Actualizar("s1", func(x *agente.Sesion) { x.Tocado, x.UltimoMsg, x.Estado = true, "listo", agente.Terminada })
	s, _ := reg.Obtener("s1")
	w.AlParar(s)
	ts, err := w.Cola.Tomar(time.Now(), 5)
	if err != nil || len(ts) != 1 {
		t.Fatalf("%v %d", err, len(ts))
	}
	w.procesar(ctx, ts[0])

	if len(fuente.peticiones) != 1 {
		t.Fatalf("peticiones de commits: %+v", fuente.peticiones)
	}
	p := fuente.peticiones[0]
	if p.Workspace != "personal" || p.Sesion != "s1" || p.Dir != "/wt" || p.Base != "main" || p.Tablero != "per" || p.Tarjeta != id || p.Repo != "mapa" {
		t.Fatalf("petición: %+v", p)
	}
}

// Sin tarjeta no hay base: el registro parte del HEAD de inicio de la sesión.
// Y un fallo al registrar commits no tumba el cierre.
func TestCierreSinTarjetaRegistraCommitsSinBaseYNoFallaPorEllos(t *testing.T) {
	ej := &ejecutorFalso{res: resultadoV2()}
	w, _, reg, _ := montar(t, ej)
	fuente := &fuenteConCommits{err: errors.New("git no responde")}
	w.Fuente = fuente
	ctx := context.Background()
	sesionEnMemoria(t, w, domain.Sesion{ID: "libre", Workspace: "personal", Repo: "catalogo", Dir: "/wt"}, "arregla el checkout")
	registrarEn(reg, agente.Sesion{ID: "libre", Worktree: "/wt", Workspace: "personal", Repo: "catalogo"}, agente.Terminada)
	s, _ := reg.Obtener("libre")
	w.AlParar(s)
	ts, _ := w.Cola.Tomar(time.Now(), 5)
	if len(ts) != 1 {
		t.Fatalf("encolado: %d", len(ts))
	}
	w.procesar(ctx, ts[0])

	if len(fuente.peticiones) != 1 || fuente.peticiones[0].Base != "" || fuente.peticiones[0].Tarjeta != "" || fuente.peticiones[0].Sesion != "libre" {
		t.Fatalf("petición: %+v", fuente.peticiones)
	}
	if l, _ := w.Cola.Listar("", "", 5); len(l) != 1 || l[0].Estado != Hecho {
		t.Fatalf("el cierre termina aunque fallen los commits: %+v", l)
	}
}
