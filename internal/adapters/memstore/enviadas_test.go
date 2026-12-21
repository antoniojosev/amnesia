package memstore

import (
	"context"
	"reflect"
	"testing"

	"github.com/antoniojosev/amnesia/internal/domain"
)

func TestEnviadasPorSesionEIdempotente(t *testing.T) {
	s, ctx := nuevo(t), context.Background()
	if e, err := s.Enviadas(ctx, "s1"); err != nil || len(e) != 0 {
		t.Fatalf("sin nada enviado: %v %v", e, err)
	}
	if err := s.MarcarEnviadas(ctx, "s1", []string{"a", "b", "a", ""}); err != nil {
		t.Fatal(err)
	}
	if err := s.MarcarEnviadas(ctx, "s1", []string{"b", "c"}); err != nil { // repetir no falla
		t.Fatal(err)
	}
	if err := s.MarcarEnviadas(ctx, "s2", []string{"z"}); err != nil {
		t.Fatal(err)
	}
	e, _ := s.Enviadas(ctx, "s1")
	if !reflect.DeepEqual(e, map[string]bool{"a": true, "b": true, "c": true}) {
		t.Fatalf("s1: %v", e)
	}
	if e, _ := s.Enviadas(ctx, "s2"); !reflect.DeepEqual(e, map[string]bool{"z": true}) {
		t.Fatalf("s2 no se mezcla con s1: %v", e)
	}
	// Sin sesión o sin ids no hace nada.
	if err := s.MarcarEnviadas(ctx, " ", []string{"x"}); err != nil {
		t.Fatal(err)
	}
	if err := s.MarcarEnviadas(ctx, "s3", nil); err != nil {
		t.Fatal(err)
	}
	if e, _ := s.Enviadas(ctx, " "); len(e) != 0 {
		t.Fatalf("sesión vacía: %v", e)
	}
}

func TestDesmarcarEnviadas(t *testing.T) {
	s, ctx := nuevo(t), context.Background()
	if err := s.MarcarEnviadas(ctx, "s1", []string{"a", "b", "c"}); err != nil {
		t.Fatal(err)
	}
	if err := s.MarcarEnviadas(ctx, "s2", []string{"a"}); err != nil {
		t.Fatal(err)
	}
	if err := s.DesmarcarEnviadas(ctx, "s1", []string{"a", "c", "inexistente"}); err != nil {
		t.Fatal(err)
	}
	if e, _ := s.Enviadas(ctx, "s1"); !reflect.DeepEqual(e, map[string]bool{"b": true}) {
		t.Fatalf("s1: %v", e)
	}
	if e, _ := s.Enviadas(ctx, "s2"); !reflect.DeepEqual(e, map[string]bool{"a": true}) {
		t.Fatalf("no toca a otras sesiones: %v", e)
	}
	if err := s.DesmarcarEnviadas(ctx, " ", []string{"x"}); err != nil {
		t.Fatal(err)
	}
}

func TestBuscarPorVariosRepos(t *testing.T) {
	s, ctx := nuevo(t), context.Background()
	guardar(t, s, obs("del api", func(o *domain.Observacion) { o.Repo = "api" }))
	guardar(t, s, obs("del web", func(o *domain.Observacion) { o.Repo = "web" }))
	guardar(t, s, obs("de todo el workspace"))

	rs, err := s.Buscar(ctx, Consulta{Workspace: "personal", Repos: []string{"api", ""}})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, t := range titulos(rs) {
		got[t] = true
	}
	if len(got) != 2 || !got["del api"] || !got["de todo el workspace"] {
		t.Fatalf("api y sin repo: %v", got)
	}
	rs, _ = s.Buscar(ctx, Consulta{Workspace: "personal", Repos: []string{""}})
	if len(rs) != 1 || rs[0].Observacion.Titulo != "de todo el workspace" {
		t.Fatalf("solo sin repo: %v", titulos(rs))
	}
	// Sin Repos no filtra.
	if rs, _ = s.Buscar(ctx, Consulta{Workspace: "personal"}); len(rs) != 3 {
		t.Fatalf("sin filtro: %v", titulos(rs))
	}
}
