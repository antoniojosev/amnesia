package app

import (
	"errors"
	"slices"
	"testing"

	"github.com/antoniojosev/amnesia/internal/commits"
	"github.com/antoniojosev/amnesia/internal/workspace"
)

func TestAplicarCommitsIdempotente(t *testing.T) {
	s, ctx := servicio(t)
	tj, _ := s.CrearTarjeta(ctx, "ls", olga, NuevaTarjeta{Titulo: "Mapa", Estado: "por-hacer"})
	cs := []commits.Commit{
		{SHA: "aaaaaaa1", Autor: "Olga", Mensaje: "feat: capa\n\nrefs LS-001"},
		{SHA: "bbbbbbb2", Autor: "Olga", Mensaje: "cierra LS-001"},
	}
	for i := 0; i < 2; i++ { // la segunda pasada simula un reescaneo tras rebase
		if err := s.AplicarCommits(ctx, "ls", cs, commits.MapeoPorDefecto()); err != nil {
			t.Fatal(err)
		}
	}
	got, _ := s.Tarjeta("ls", tj.ID)
	if got.Estado != "revision" {
		t.Fatalf("cierra lleva a revisión, no a hecho: %s", got.Estado)
	}
	n := 0
	for _, e := range got.Bitacora {
		if e.Autor.Tipo == "commit" {
			n++
		}
	}
	if n != 2 {
		t.Fatalf("una nota por commit sin duplicar: %d (%+v)", n, got.Bitacora)
	}
}

func TestEntornoDeCierrePorWorkspaceOPorTablero(t *testing.T) {
	tr := &Trabajo{}
	tr.UsarWorkspaces([]workspace.Workspace{
		{Nombre: "personal", Tablero: workspace.Tablero{ID: "ls"}, Cierre: workspace.Cierre{Modelo: "sonnet"}},
		{Nombre: "freelance"}, // sin tablero: solo se alcanza por nombre
	})
	for _, c := range []struct {
		ws, tablero, nombre, modelo string
	}{
		{"personal", "", "personal", "sonnet"},
		{"", "ls", "personal", "sonnet"}, // cola de antes del cierre v2
		{"freelance", "", "freelance", "haiku"},
	} {
		nombre, env, modelo, err := tr.Entorno(c.ws, c.tablero, "/wt")
		if err != nil || nombre != c.nombre || modelo != c.modelo {
			t.Errorf("Entorno(%q, %q) = %q %q %v", c.ws, c.tablero, nombre, modelo, err)
		}
		if !slices.Contains(env, "AMNESIA_WORKTREE=/wt") {
			t.Errorf("el entorno lleva el worktree: %v", env)
		}
	}
	if _, _, _, err := tr.Entorno("nada", "", "/wt"); !errors.Is(err, ErrSinWorkspace) {
		t.Errorf("workspace desconocido: %v", err)
	}
	if _, _, _, err := tr.Entorno("", "xx", "/wt"); !errors.Is(err, ErrSinWorkspace) {
		t.Errorf("tablero desconocido: %v", err)
	}
}
