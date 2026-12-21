package orquestador

import "testing"

func TestMismaDireccion(t *testing.T) {
	for _, c := range []struct {
		a, b   string
		quiero bool
	}{
		{"http://127.0.0.1:9810", "http://127.0.0.1:9810", true},
		{"http://localhost:9810", "http://127.0.0.1:9810", true},
		{"http://[::1]:9810", "http://127.0.0.1:9810", true},
		{"http://127.0.0.1:9810", "http://0.0.0.0:9810", true}, // el orquestador escucha en todas
		{"http://127.0.0.1:9810", "http://:9810", true},
		{"http://127.0.0.1:9812", "http://127.0.0.1:9810", false},
		{"http://127.0.0.1:9810", "http://10.0.0.5:9810", false},
		{"http://127.0.0.1", "http://127.0.0.1", false}, // sin puerto no hay qué comparar
		{"::mal", "http://127.0.0.1:9810", false},
	} {
		if got := mismaDireccion(c.a, c.b); got != c.quiero {
			t.Errorf("mismaDireccion(%q, %q) = %v, quiero %v", c.a, c.b, got, c.quiero)
		}
	}
}
