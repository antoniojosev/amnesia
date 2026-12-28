package domain

import "testing"

func TestConPorqueNoDuplicaElPunto(t *testing.T) {
	for _, c := range []struct{ que, porque, quiero string }{
		{"Usar sqlite", "ya está", "Usar sqlite. Por qué: ya está"},
		{"Usar sqlite.", "ya está", "Usar sqlite. Por qué: ya está"},
		{" Usar sqlite. \n", " ya está ", "Usar sqlite. Por qué: ya está"},
		{"¿Usar sqlite?", "ya está", "¿Usar sqlite? Por qué: ya está"},
		{"Usar sqlite…", "ya está", "Usar sqlite… Por qué: ya está"},
		{"Usar sqlite.", "", "Usar sqlite."},
		{"", "ya está", "Por qué: ya está"},
		{"", "", ""},
	} {
		if got := ConPorque(c.que, c.porque); got != c.quiero {
			t.Errorf("ConPorque(%q, %q) = %q, quiero %q", c.que, c.porque, got, c.quiero)
		}
	}
}
