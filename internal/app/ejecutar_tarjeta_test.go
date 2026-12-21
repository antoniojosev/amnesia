package app

import (
	"errors"
	"strings"
	"testing"
	"time"
)

// ws_exec: corre en el worktree de la tarjeta con el entorno de su workspace;
// rechaza lo destructivo y lo que no tiene worktree.
func TestEjecutarEnTarjeta(t *testing.T) {
	t.Setenv("SHELL", "/bin/sh")
	e := nuevoEntornoSesiones(t)
	e.tr.Preparador = preparadorFalso{dir: e.repo}
	tj, err := e.tr.Svc.CrearTarjeta(e.ctx, "ls", olga, NuevaTarjeta{Titulo: "algo"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.tr.EjecutarEnTarjeta(e.ctx, "ls", tj.ID, []string{"pwd"}, 0); !errors.Is(err, ErrSinWorktree) {
		t.Fatalf("sin trabajar aún: %v", err)
	}
	if _, err := e.tr.Trabajar(e.ctx, PeticionTrabajo{Tablero: "ls", Tarjeta: tj.ID, Repo: "catalogo", Autor: olga}); err != nil {
		t.Fatal(err)
	}
	leerLanzamiento(t, e.repo)
	res, err := e.tr.EjecutarEnTarjeta(e.ctx, "ls", tj.ID, []string{"sh", "-c", "pwd; echo ws=$AMNESIA_WORKSPACE; exit 3"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if res.Codigo != 3 || !strings.Contains(res.Salida, e.repo) || !strings.Contains(res.Salida, "ws=personal") {
		t.Fatalf("%+v", res)
	}
	if _, err := e.tr.EjecutarEnTarjeta(e.ctx, "ls", tj.ID, []string{"rm", "-rf", "dist"}, 0); !errors.Is(err, ErrDestructivo) {
		t.Fatalf("destructivo: %v", err)
	}
	if _, err := e.tr.EjecutarEnTarjeta(e.ctx, "ls", tj.ID, nil, 0); !errors.Is(err, ErrDirInvalido) {
		t.Fatalf("sin comando: %v", err)
	}
	res, err = e.tr.EjecutarEnTarjeta(e.ctx, "ls", tj.ID, []string{"sleep", "5"}, 200*time.Millisecond)
	if err != nil || res.Codigo != -1 || !strings.Contains(res.Salida, "cortado") {
		t.Fatalf("plazo: %+v %v", res, err)
	}
}
