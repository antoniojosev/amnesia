package domain

import (
	"encoding/json"
	"testing"
)

func TestRolColumnaNormalizar(t *testing.T) {
	casos := map[RolColumna]RolColumna{
		"revision": RolRevision, "hecho": RolHecho, "descartada": RolDescartada, "en-curso": RolEnCurso,
		"review": RolRevision, "done": RolHecho, "discarded": RolDescartada, "in-progress": RolEnCurso,
		" Hecho ": RolHecho, "": RolNinguno, "qa": "qa",
	}
	for in, quiere := range casos {
		if got := in.Normalizar(); got != quiere {
			t.Errorf("Normalizar(%q) = %q, quiere %q", in, got, quiere)
		}
	}
	if !RolColumna("hecho").Es(RolHecho) || RolColumna("hecho").Es(RolRevision) {
		t.Error("Es debe comparar tras normalizar")
	}
}

func TestRolColumnaJSONCompatible(t *testing.T) {
	var tab Tablero
	viejo := `{"id":"ls","prefijo":"LS","personas":["a"],"columnas":[
		{"id":"por-hacer","nombre":"Por hacer"},
		{"id":"en-curso","nombre":"En curso"},
		{"id":"revision","nombre":"Revisión","rol":"revision"},
		{"id":"hecho","nombre":"Hecho","rol":"hecho"},
		{"id":"descartada","nombre":"Descartada","rol":"descartada"}]}`
	if err := json.Unmarshal([]byte(viejo), &tab); err != nil {
		t.Fatal(err)
	}
	if err := tab.Validar(); err != nil {
		t.Fatalf("tablero viejo debe validar: %v", err)
	}
	for rol, id := range map[RolColumna]string{RolRevision: "revision", RolHecho: "hecho", RolDescartada: "descartada"} {
		c, ok := tab.ConRol(rol)
		if !ok || c.ID != id || c.Rol != rol {
			t.Errorf("ConRol(%q) = %+v, %v; quiere columna %q con rol normalizado", rol, c, ok, id)
		}
	}
	if _, ok := tab.ConRol(RolEnCurso); ok {
		t.Error("el tablero viejo no tiene rol in-progress")
	}
	if tab.ColumnaInicial() != "por-hacer" {
		t.Errorf("ColumnaInicial = %q", tab.ColumnaInicial())
	}
	out, _ := json.Marshal(tab.Columnas[2])
	if string(out) != `{"id":"revision","nombre":"Revisión","rol":"review"}` {
		t.Errorf("al escribir sale el valor nuevo: %s", out)
	}
}

func TestColumnasBaseRoles(t *testing.T) {
	tab := Tablero{ID: "x", Prefijo: "XX", Personas: []string{"a"}, Columnas: ColumnasBase()}
	if err := tab.Validar(); err != nil {
		t.Fatal(err)
	}
	c, ok := tab.ConRol(RolEnCurso)
	if !ok || c.ID != ColumnaEnCurso {
		t.Errorf("ColumnasBase debe tener rol in-progress en %q: %+v %v", ColumnaEnCurso, c, ok)
	}
	if tab.ColumnaInicial() != "backlog" {
		t.Errorf("ColumnaInicial = %q", tab.ColumnaInicial())
	}
	dos := tab
	dos.Columnas = append(append([]Columna{}, tab.Columnas...), Columna{ID: "otra", Rol: "en-curso"})
	if dos.Validar() == nil {
		t.Error("dos columnas con rol in-progress (una con el valor viejo) deben fallar")
	}
}
