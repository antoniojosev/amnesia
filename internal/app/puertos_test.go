package app

import (
	"testing"

	"github.com/antoniojosev/amnesia/internal/workspace"
)

func TestRangoPuertos(t *testing.T) {
	tr := &Trabajo{}
	tr.UsarWorkspaces([]workspace.Workspace{
		{Nombre: "nub", Puertos: workspace.Puertos{Desde: 4700, Hasta: 4799}},
		{Nombre: "roto", Puertos: workspace.Puertos{Desde: 5000, Hasta: 4000}},
		{Nombre: "sin"},
	})
	if d, h, ok := tr.RangoPuertos("nub"); !ok || d != 4700 || h != 4799 {
		t.Fatalf("%d %d %v", d, h, ok)
	}
	for _, n := range []string{"roto", "sin", "no-existe", ""} {
		if _, _, ok := tr.RangoPuertos(n); ok {
			t.Errorf("%q no tiene rango válido", n)
		}
	}
}
