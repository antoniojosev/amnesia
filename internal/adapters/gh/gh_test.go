package gh

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/domain"
)

func TestPRsDeRamaPideLaRamaYParsea(t *testing.T) {
	var args, env []string
	var dir string
	c := Cliente{Ejecutar: func(_ context.Context, d string, e []string, a ...string) ([]byte, error) {
		dir, env, args = d, e, a
		return []byte(`[{"baseRefName":"qa","mergedAt":"2026-10-21T21:09:32Z","number":3893,"state":"MERGED"},
			{"baseRefName":"main","mergedAt":null,"number":3901,"state":"OPEN"},
			{"baseRefName":"main","mergedAt":null,"number":3800,"state":"CLOSED"}]`), nil
	}}
	prs, err := c.PRsDeRama(context.Background(), "/repo", "fix/nub-090", "/cfg/gh")
	if err != nil {
		t.Fatal(err)
	}
	want := []domain.PR{
		{Numero: 3893, Base: "qa", Estado: domain.PRFusionado, Fusionado: time.Date(2026, 10, 21, 21, 9, 32, 0, time.UTC)},
		{Numero: 3901, Base: "main", Estado: domain.PRAbierto},
		{Numero: 3800, Base: "main", Estado: domain.PRCerrado},
	}
	if !slices.Equal(prs, want) {
		t.Fatalf("prs = %+v", prs)
	}
	if dir != "/repo" || !slices.Contains(args, "--head") || args[slices.Index(args, "--head")+1] != "fix/nub-090" {
		t.Fatalf("dir %q args %v", dir, args)
	}
	if !slices.Contains(env, "GH_CONFIG_DIR=/cfg/gh") || !slices.Contains(env, "GH_PROMPT_DISABLED=1") {
		t.Fatalf("falta el entorno de gh: %v", env[len(env)-5:])
	}
}

func TestPRsDeRamaSinSesionEsNoDisponible(t *testing.T) {
	c := Cliente{Ejecutar: func(context.Context, string, []string, ...string) ([]byte, error) {
		return nil, &ErrSalida{Codigo: 4, Stderr: "To get started with GitHub CLI, please run:  gh auth login"}
	}}
	if _, err := c.PRsDeRama(context.Background(), "/r", "x", ""); !errors.Is(err, ErrNoDisponible) {
		t.Fatalf("err = %v", err)
	}
}

func TestPRsDeRamaRechazaRamaComoOpcion(t *testing.T) {
	llamado := false
	c := Cliente{Ejecutar: func(context.Context, string, []string, ...string) ([]byte, error) {
		llamado = true
		return []byte("[]"), nil
	}}
	for _, r := range []string{"", "--repo=otro/x", "  "} {
		if _, err := c.PRsDeRama(context.Background(), "/r", r, ""); err == nil {
			t.Fatalf("rama %q aceptada", r)
		}
	}
	if llamado {
		t.Fatal("se llamó a gh con una rama inválida")
	}
}

func TestParsearRechazaBasura(t *testing.T) {
	if _, err := Parsear([]byte("no json")); err == nil || !strings.Contains(err.Error(), "inesperada") {
		t.Fatalf("err = %v", err)
	}
}
