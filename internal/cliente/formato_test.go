package cliente

import (
	"bytes"
	"strings"
	"testing"

	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/sensor"
)

func TestQuien(t *testing.T) {
	casos := []struct {
		nombre string
		autor  domain.Autor
		want   string
	}{
		{"persona", domain.Autor{Tipo: domain.AutorPersona, ID: "olga"}, "olga"},
		{"agente", domain.Autor{Tipo: domain.AutorAgente, ID: "3f2a9c1e-1111-2222-3333-444455556666", Persona: "olga"}, "agente de olga (sesión 3f2a9c1e)"},
		{"agente sin persona", domain.Autor{Tipo: domain.AutorAgente, ID: "3f2a9c1e-1111"}, "agente (sesión 3f2a9c1e)"},
		{"agente id corto", domain.Autor{Tipo: domain.AutorAgente, ID: "s1", Persona: "mateo"}, "agente de mateo (sesión s1)"},
		{"cierre", domain.Autor{Tipo: domain.AutorAgente, ID: "cierre:3f2a9c1e-1111-2222", Persona: "olga"}, "cierre (sesión 3f2a9c1e)"},
		{"commit", domain.Autor{Tipo: domain.AutorCommit, ID: "abc1234def5678", Persona: "mateo"}, "commit abc1234d (mateo)"},
		{"commit sin persona", domain.Autor{Tipo: domain.AutorCommit, ID: "abc1234"}, "commit abc1234"},
		{"sistema", domain.Autor{Tipo: domain.AutorSistema, ID: "amnesia"}, "amnesia"},
		{"sistema sin id", domain.Autor{Tipo: domain.AutorSistema}, "sistema"},
	}
	for _, c := range casos {
		if got := quien(c.autor); got != c.want {
			t.Errorf("%s: got %q, want %q", c.nombre, got, c.want)
		}
	}
}

func TestCasillasDesdeUno(t *testing.T) {
	tj := domain.Tarjeta{ID: "X-1", Spec: []domain.SpecVersion{{Version: 1, Que: "q", HechoCuando: []domain.Casilla{{Texto: "a"}, {Texto: "b", Marcada: true}}}}}
	var b bytes.Buffer
	ImprimirTarjeta(&b, tj)
	if !strings.Contains(b.String(), "  1. [ ] a") || !strings.Contains(b.String(), "  2. [x] b") || strings.Contains(b.String(), "  0. ") {
		t.Fatalf("numeración:\n%s", b.String())
	}
}

func TestImprimirHijasMarcaLosArchivosCompartidos(t *testing.T) {
	var b bytes.Buffer
	ImprimirHijas(&b, nil)
	if !strings.Contains(b.String(), "Sin subtareas") {
		t.Fatalf("sin hijas: %q", b.String())
	}
	b.Reset()
	ImprimirHijas(&b, []app.Hija{
		{ID: "ACME-2", Titulo: "Carrito", Estado: "en-curso", Agente: "trabajando", Archivos: []string{"web/a.go"},
			Sensor: &sensor.EstadoTerminal{Agente: "working"}, Comparte: []app.Choque{{Archivo: "web/a.go", Con: []string{"ACME-3"}}}},
		{ID: "ACME-3", Titulo: "Pagos", Estado: "backlog", Archivos: []string{"web/a.go", "b.go"}, Comparte: []app.Choque{{Archivo: "web/a.go", Con: []string{"ACME-2"}}}},
	})
	for _, quiero := range []string{"ACME-2", "working", "1 ⚠", "2 ⚠", "⚠ ACME-2 toca web/a.go, como ACME-3", "⚠ ACME-3 toca web/a.go, como ACME-2"} {
		if !strings.Contains(b.String(), quiero) {
			t.Errorf("falta %q en:\n%s", quiero, b.String())
		}
	}
}
