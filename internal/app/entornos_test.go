package app

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/antoniojosev/amnesia/internal/domain"
)

func TestCarpetaSegura(t *testing.T) {
	if got := carpetaSegura("nimbo"); got != "nimbo" {
		t.Errorf("un nombre limpio queda igual: %q", got)
	}
	vistos := map[string]string{}
	for _, malo := range []string{"../etc", "a/b", `a\b`, "..", ".", "", "mi empresa", "Mi Empresa", "mi_empresa", "a/../b"} {
		got := carpetaSegura(malo)
		if got == "" || got == "." || got == ".." || strings.ContainsAny(got, `/\ `) {
			t.Errorf("carpetaSegura(%q) = %q no es segura", malo, got)
		}
		if previo, hay := vistos[got]; hay {
			t.Errorf("%q y %q comparten carpeta %q", previo, malo, got)
		}
		vistos[got] = malo
	}
}

func TestRepoDeEntorno(t *testing.T) {
	api := domain.RepoTrabajo{Repo: "api", Worktree: "h:/wt/api"}
	web := domain.RepoTrabajo{Repo: "web", Worktree: "h:/wt/web"}

	if _, err := repoDeEntorno(domain.Tarjeta{}, ""); !errors.Is(err, ErrEntornoSinWorktree) {
		t.Errorf("sin repos: %v", err)
	}
	if r, err := repoDeEntorno(domain.Tarjeta{Repos: []domain.RepoTrabajo{api}}, ""); err != nil || r.Repo != "api" {
		t.Errorf("un solo repo: %v %v", r, err)
	}
	dos := domain.Tarjeta{Repos: []domain.RepoTrabajo{api, web}}
	if _, err := repoDeEntorno(dos, ""); !errors.Is(err, ErrEntornoPeticion) || !strings.Contains(err.Error(), "api, web") {
		t.Errorf("con dos hay que decirlo: %v", err)
	}
	if r, err := repoDeEntorno(dos, "web"); err != nil || r.Repo != "web" {
		t.Errorf("repo pedido: %v %v", r, err)
	}
	if _, err := repoDeEntorno(dos, "otro"); !errors.Is(err, ErrEntornoSinWorktree) {
		t.Errorf("repo sin worktree: %v", err)
	}
	// El repo del entorno ya registrado desambigua.
	dos.Entorno.Repo = "web"
	if r, err := repoDeEntorno(dos, ""); err != nil || r.Repo != "web" {
		t.Errorf("repo del entorno registrado: %v %v", r, err)
	}
}

// Un suscriptor lento no frena a quien publica: se descartan los cambios más
// viejos y conserva los últimos. Cancelar cierra el canal y es idempotente.
func TestSuscribirDescartaLoMasViejo(t *testing.T) {
	e := &Entornos{}
	ch, cancelar := e.Suscribir("per", "PER-001")
	otro, cancelarOtro := e.Suscribir("per", "PER-002")
	defer cancelarOtro()

	for i := 0; i < 20; i++ {
		e.difundir(claveEntorno("per", "PER-001"), domain.Entorno{Slug: "per-001", Estado: domain.EntornoArrancando, Motivo: string(rune('a' + i))})
	}
	if len(otro) != 0 {
		t.Fatal("un cambio llegó a otra tarjeta")
	}
	var ultimo domain.Entorno
	n := 0
	for len(ch) > 0 {
		ultimo = <-ch
		n++
	}
	if n != cap(ch) || ultimo.Motivo != string(rune('a'+19)) {
		t.Fatalf("quedaron %d cambios y el último es %q: se conservan los más recientes", n, ultimo.Motivo)
	}
	cancelar()
	cancelar()
	if _, ok := <-ch; ok {
		t.Fatal("cancelar debe cerrar el canal")
	}
	e.difundir(claveEntorno("per", "PER-001"), domain.Entorno{}) // sin suscriptores: no pasa nada
}

func TestCerrarImpideNuevasOperaciones(t *testing.T) {
	e := &Entornos{}
	e.Cerrar()
	if _, err := e.Up(context.Background(), PeticionEntorno{Tablero: "per", Tarjeta: "PER-001"}); !errors.Is(err, ErrEntornosNoDisponibles) {
		t.Errorf("up: %v", err)
	}
	if _, err := e.Down(context.Background(), "per", "PER-001"); !errors.Is(err, ErrEntornosNoDisponibles) {
		t.Errorf("down: %v", err)
	}
	if _, err := e.Accion(context.Background(), "per", "PER-001", "x"); !errors.Is(err, ErrEntornosNoDisponibles) {
		t.Errorf("accion: %v", err)
	}
}
