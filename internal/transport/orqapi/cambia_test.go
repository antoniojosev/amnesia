package orqapi

import "testing"

func TestCambiaLaFoto(t *testing.T) {
	casos := []struct {
		metodo, resto string
		quiero        bool
	}{
		{"POST", "api/workspaces", true},
		{"PUT", "api/workspaces/prueba/contexto", true},
		{"POST", "api/tableros/prb/tarjetas", true},
		{"GET", "api/workspaces", false},
		{"POST", "api/terminales", false},
	}
	for _, c := range casos {
		if got := cambiaLaFoto(c.metodo, c.resto); got != c.quiero {
			t.Errorf("%s %s = %v, quiero %v", c.metodo, c.resto, got, c.quiero)
		}
	}
}
