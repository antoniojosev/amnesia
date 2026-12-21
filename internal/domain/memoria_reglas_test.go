package domain

import (
	"reflect"
	"testing"
	"time"
)

func TestReemplazadasPor(t *testing.T) {
	t0 := time.Date(2026, 10, 1, 10, 0, 0, 0, time.UTC)
	dec := func(id, tema, repo string, dias int, estado EstadoObs) Observacion {
		return Observacion{ID: id, Workspace: "w", Tipo: ObsDecision, Tema: tema, Repo: repo, Estado: estado, TS: t0.AddDate(0, 0, dias)}
	}
	nueva := dec("n", "pagos/webhook", "api", 10, ObsVigente)

	casos := []struct {
		nombre     string
		nueva      Observacion
		existentes []Observacion
		ids        []string
		ultima     string
	}{
		{"mismo tema y repo: la más reciente primero", nueva, []Observacion{
			dec("a", "pagos/webhook", "api", 1, ObsVigente), dec("b", "pagos/webhook", "api", 5, ObsVigente),
		}, []string{"b", "a"}, "b"},
		{"otro repo no", nueva, []Observacion{dec("a", "pagos/webhook", "web", 1, ObsVigente)}, nil, ""},
		{"otro tema no", nueva, []Observacion{dec("a", "pagos/otro", "api", 1, ObsVigente)}, nil, ""},
		{"ya reemplazada o archivada no", nueva, []Observacion{
			dec("a", "pagos/webhook", "api", 1, ObsReemplazada), dec("b", "pagos/webhook", "api", 2, ObsArchivada),
		}, nil, ""},
		{"una posterior a la nueva no se toca", nueva, []Observacion{dec("a", "pagos/webhook", "api", 20, ObsVigente)}, nil, ""},
		{"otro tipo no", nueva, []Observacion{{ID: "a", Workspace: "w", Tipo: ObsNota, Tema: "pagos/webhook", Repo: "api", Estado: ObsVigente, TS: t0}}, nil, ""},
		{"otro workspace no", nueva, []Observacion{{ID: "a", Workspace: "x", Tipo: ObsDecision, Tema: "pagos/webhook", Repo: "api", Estado: ObsVigente, TS: t0}}, nil, ""},
		{"ella misma no", nueva, []Observacion{nueva}, nil, ""},
		{"sin tema no reemplaza", Observacion{ID: "n", Workspace: "w", Tipo: ObsDecision, Estado: ObsVigente, TS: t0.AddDate(0, 0, 10)},
			[]Observacion{{ID: "a", Workspace: "w", Tipo: ObsDecision, Estado: ObsVigente, TS: t0}}, nil, ""},
		{"una nota con tema no reemplaza", Observacion{ID: "n", Workspace: "w", Tipo: ObsNota, Tema: "x", Estado: ObsVigente, TS: t0.AddDate(0, 0, 10)},
			[]Observacion{{ID: "a", Workspace: "w", Tipo: ObsNota, Tema: "x", Estado: ObsVigente, TS: t0}}, nil, ""},
		{"una nueva archivada no reemplaza", dec("n", "pagos/webhook", "api", 10, ObsArchivada),
			[]Observacion{dec("a", "pagos/webhook", "api", 1, ObsVigente)}, nil, ""},
	}
	for _, c := range casos {
		ids, ultima := ReemplazadasPor(c.nueva, c.existentes)
		if !reflect.DeepEqual(ids, c.ids) || ultima != c.ultima {
			t.Errorf("%s: ids=%v ultima=%q, quería %v %q", c.nombre, ids, ultima, c.ids, c.ultima)
		}
	}

	conv := Observacion{ID: "c2", Workspace: "w", Tipo: ObsConvencion, Tema: "ramas", Estado: ObsVigente, TS: t0.AddDate(0, 0, 3)}
	ids, _ := ReemplazadasPor(conv, []Observacion{{ID: "c1", Workspace: "w", Tipo: ObsConvencion, Tema: "ramas", Estado: ObsVigente, TS: t0}})
	if !reflect.DeepEqual(ids, []string{"c1"}) {
		t.Errorf("una convención también se reemplaza por tema: %v", ids)
	}
}

func TestTituloDeTexto(t *testing.T) {
	casos := []struct {
		texto    string
		max      int
		titulo   string
		completo bool
	}{
		{"  una línea  ", 50, "una línea", true},
		{"primera\nsegunda", 50, "primera", false},
		{"primera\n\n  ", 50, "primera", true},
		{"abcdefghij", 5, "abcde…", false},
		{"ñandú ñandú ñandú", 5, "ñandú…", false},
		{"", 5, "", true},
	}
	for _, c := range casos {
		tt, comp := TituloDeTexto(c.texto, c.max)
		if tt != c.titulo || comp != c.completo {
			t.Errorf("TituloDeTexto(%q,%d) = %q,%v; quería %q,%v", c.texto, c.max, tt, comp, c.titulo, c.completo)
		}
	}
}
