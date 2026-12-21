package entornovar

import "testing"

func TestLeerPrefiereElNuevoYCaeAlAntiguo(t *testing.T) {
	casos := map[string]struct {
		nuevo, antiguo, quiero string
	}{
		"solo nuevo":        {"n", "", "n"},
		"solo antiguo":      {"", "a", "a"},
		"los dos: el nuevo": {"n", "a", "n"},
		"ninguno":           {"", "", ""},
	}
	for nombre, c := range casos {
		t.Run(nombre, func(t *testing.T) {
			t.Setenv("AMNESIA_PERSON", c.nuevo)
			t.Setenv("AMNESIA_PERSONA", c.antiguo)
			if got := Leer("AMNESIA_PERSON", "AMNESIA_PERSONA"); got != c.quiero {
				t.Errorf("Leer = %q, quiero %q", got, c.quiero)
			}
		})
	}
}

func TestLeerConUsaLaFuente(t *testing.T) {
	env := map[string]string{"AMNESIA_GESTIONADA": "1"}
	f := func(k string) string { return env[k] }
	if got := LeerCon(f, "AMNESIA_MANAGED", "AMNESIA_GESTIONADA"); got != "1" {
		t.Errorf("LeerCon = %q, quiero 1", got)
	}
}
