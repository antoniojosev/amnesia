package app

import "testing"

func TestIDTerminal(t *testing.T) {
	casos := []struct{ tab, tj, want string }{
		{"per", "PER-001", "per-001"},
		{"per", "ABC-001", "per-abc-001"},
		{"ls", "BE-001", "ls-be-001"},
		{"PER", "per-7", "per-7"},
		{"pe", "PER-001", "pe-per-001"},
	}
	for _, c := range casos {
		if got := IDTerminal(c.tab, c.tj); got != c.want {
			t.Errorf("IDTerminal(%q,%q) = %q, quiero %q", c.tab, c.tj, got, c.want)
		}
	}
}

func TestCrearTarjetaConIDFijo(t *testing.T) {
	s, ctx := servicio(t)
	tj, err := s.CrearTarjeta(ctx, "ls", olga, NuevaTarjeta{ID: "BE-012", Titulo: "x"})
	if err != nil || tj.ID != "BE-012" {
		t.Fatalf("%v %+v", err, tj)
	}
	if _, err := s.CrearTarjeta(ctx, "ls", olga, NuevaTarjeta{ID: "BE-012", Titulo: "y"}); err == nil {
		t.Fatal("esperaba id duplicado")
	}
	if _, err := s.CrearTarjeta(ctx, "ls", olga, NuevaTarjeta{ID: "be-1", Titulo: "y"}); err == nil {
		t.Fatal("esperaba id inválido")
	}
	if tj, err := s.CrearTarjeta(ctx, "ls", olga, NuevaTarjeta{Titulo: "z"}); err != nil || tj.ID != "LS-001" {
		t.Fatalf("%v %+v", err, tj)
	}
}
