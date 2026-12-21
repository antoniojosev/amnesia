package ramas

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

type falso struct {
	tipo, slug string
	err        error
	llamadas   int
	spec       string
}

func (f *falso) Clasificar(_ context.Context, e Entrada) (string, string, error) {
	f.llamadas++
	f.spec = e.Spec
	return f.tipo, f.slug, f.err
}

func TestHeuristica(t *testing.T) {
	casos := []struct{ titulo, tipo, slug string }{
		{"Arreglar el login roto", "fix", "arreglar-el-login-roto"},
		{"Bug en el mapa", "fix", "bug-en-el-mapa"},
		{"Actualizar dependencias de Nuxt", "chore", "actualizar-dependencias-de-nuxt"},
		{"Refactorizar el servicio de pagos", "refactor", "refactorizar-el-servicio-de-pagos"},
		{"Documentar la API", "docs", "documentar-la-api"},
		{"Añadir tests e2e del checkout", "test", "anadir-tests-e2e-del-checkout"},
		{"Mapa por estado", "feature", "mapa-por-estado"},
	}
	for _, c := range casos {
		g := Heuristica(c.titulo)
		if g.Tipo != c.tipo || g.Slug != c.slug || g.Origen != OrigenHeuristica {
			t.Errorf("%q: %+v", c.titulo, g)
		}
	}
}

func TestSugerirIAYCache(t *testing.T) {
	f := &falso{tipo: "fix", slug: "Arregla El Mapa Por Estado Ahora Mismo"}
	ahora := time.Now()
	s := &Servicio{Clasificador: f, Ahora: func() time.Time { return ahora }}
	g := s.Sugerir(context.Background(), "mapa", strings.Repeat("ñ", 2000), nil)
	if g.Origen != OrigenIA || g.Tipo != "fix" || g.Slug != "arregla-el-mapa-por-estado" {
		t.Fatalf("%+v", g)
	}
	if n := len([]rune(f.spec)); n != MaxSpec {
		t.Errorf("spec no recortada: %d", n)
	}
	s.Sugerir(context.Background(), "mapa", strings.Repeat("ñ", 2000), nil)
	if f.llamadas != 1 {
		t.Errorf("la caché no se usó: %d", f.llamadas)
	}
	ahora = ahora.Add(TTLCache + time.Second)
	s.Sugerir(context.Background(), "mapa", strings.Repeat("ñ", 2000), nil)
	if f.llamadas != 2 {
		t.Errorf("la caché no venció: %d", f.llamadas)
	}
}

func TestSugerirFallbacks(t *testing.T) {
	for name, f := range map[string]*falso{
		"error":         {err: errors.New("timeout")},
		"tipo inválido": {tipo: "hotfix", slug: "x"},
	} {
		g := (&Servicio{Clasificador: f}).Sugerir(context.Background(), "Corregir error de login", "", nil)
		if g.Origen != OrigenHeuristica || g.Tipo != "fix" {
			t.Errorf("%s: %+v", name, g)
		}
	}
	g := (&Servicio{Clasificador: &falso{tipo: "docs", slug: "!!!"}}).Sugerir(context.Background(), "Leeme nuevo", "", nil)
	if g.Origen != OrigenIA || g.Tipo != "docs" || g.Slug != "leeme-nuevo" {
		t.Errorf("slug vacío: %+v", g)
	}
	if g := (&Servicio{}).Sugerir(context.Background(), "", "", nil); g.Tipo != "feature" {
		t.Errorf("sin título: %+v", g)
	}
}
