package domain

import (
	"testing"
	"time"
)

func TestClaveHilo(t *testing.T) {
	casos := []struct {
		prefijo string
		numero  int
		quiero  string
	}{
		{"NUB", 7, "NUB-H07"},
		{"NUB", 12, "NUB-H12"},
		{"LS", 123, "LS-H123"},
		{"NUB", 0, ""},
	}
	for _, c := range casos {
		if got := ClaveHilo(c.prefijo, c.numero); got != c.quiero {
			t.Errorf("ClaveHilo(%q, %d) = %q, quiero %q", c.prefijo, c.numero, got, c.quiero)
		}
	}
}

func TestNumeroDeClaveHilo(t *testing.T) {
	casos := []struct {
		ref     string
		prefijo string
		numero  int
		ok      bool
	}{
		{"NUB-H12", "NUB", 12, true},
		{"nub-h07", "NUB", 7, true},
		{" MI-WS-H3 ", "MI-WS", 3, true},
		{"NUB-H", "", 0, false},
		{"NUB-H0", "", 0, false},
		{"NUB-H1a", "", 0, false},
		{"-H12", "", 0, false},
		{"checkout-3fa9", "", 0, false},
		{"Checkout del cliente", "", 0, false},
	}
	for _, c := range casos {
		p, n, ok := NumeroDeClaveHilo(c.ref)
		if p != c.prefijo || n != c.numero || ok != c.ok {
			t.Errorf("NumeroDeClaveHilo(%q) = %q %d %v, quiero %q %d %v", c.ref, p, n, ok, c.prefijo, c.numero, c.ok)
		}
	}
}

func TestPrefijoHilos(t *testing.T) {
	if got := PrefijoHilos("nub", "acme"); got != "NUB" {
		t.Errorf("con tablero: %q", got)
	}
	if got := PrefijoHilos("", "acme"); got != "ACME" {
		t.Errorf("sin tablero: %q", got)
	}
}

func TestEstadoVisibleYTransiciones(t *testing.T) {
	t0 := time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC)
	abierto := Hilo{ID: "h", Workspace: "w", Nombre: "n", Estado: HiloAbierto, Creado: t0}
	casos := []struct {
		nombre string
		h      Hilo
		quiero string
	}{
		{"abierto", abierto, HiloAbierto},
		{"archivado", abierto.ArchivadoEn(t0), HiloArchivadoVisible},
		{"terminado", abierto.TerminadoEn(), HiloTerminado},
		{"confirmado", abierto.CerradoEn(t0), HiloConfirmado},
		{"cerrado viejo", Hilo{Estado: "cerrado"}, HiloConfirmado},
		{"reabierto", abierto.CerradoEn(t0).Reabierto(), HiloAbierto},
	}
	for _, c := range casos {
		if got := c.h.EstadoVisible(); got != c.quiero {
			t.Errorf("%s: %q, quiero %q", c.nombre, got, c.quiero)
		}
	}
	if !abierto.TerminadoEn().AdmiteSesiones() || abierto.CerradoEn(t0).AdmiteSesiones() {
		t.Error("admite sesiones: el terminado sí, el confirmado no")
	}
	if err := abierto.TerminadoEn().Validar(); err != nil {
		t.Errorf("terminado válido: %v", err)
	}
	if HiloCerrado != HiloConfirmado || NormalizarEstadoHilo("cerrado") != HiloConfirmado {
		t.Error("cerrado es el nombre viejo de confirmado")
	}
}
