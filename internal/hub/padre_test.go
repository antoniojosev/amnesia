package hub

import (
	"context"
	"errors"
	"testing"

	"github.com/antoniojosev/amnesia/internal/domain"
)

func publicarErr(t *testing.T, h *Hub, tipo domain.TipoEvento, tarjeta string, p any) error {
	t.Helper()
	ev, err := domain.NuevoEvento("ls", tipo, tarjeta, olga, p)
	if err != nil {
		t.Fatal(err)
	}
	_, err = h.Publicar(context.Background(), ev)
	return err
}

// La madre de una tarjeta se fija al crearla o con tarjeta.padre: tiene que
// existir en el mismo tablero y la cadena de madres no puede dar la vuelta.
func TestPadreDeUnaTarjeta(t *testing.T) {
	ctx := context.Background()
	s := NewMemStore()
	h := nuevoHub(t, s)
	if _, err := h.CrearTablero(ctx, tablero(), olga); err != nil {
		t.Fatal(err)
	}
	otro := tablero()
	otro.ID, otro.Prefijo = "per", "PER"
	if _, err := h.CrearTablero(ctx, otro, olga); err != nil {
		t.Fatal(err)
	}
	madre := publicar(t, h, domain.EvTarjetaCreada, "", olga, domain.PayloadTarjetaCreada{Titulo: "Madre"}).Evento.Tarjeta
	hija := publicar(t, h, domain.EvTarjetaCreada, "", olga, domain.PayloadTarjetaCreada{Titulo: "Hija", Padre: madre}).Evento.Tarjeta
	nieta := publicar(t, h, domain.EvTarjetaCreada, "", olga, domain.PayloadTarjetaCreada{Titulo: "Nieta", Padre: hija}).Evento.Tarjeta

	if tj, _ := h.Tarjeta("ls", hija); tj.Padre != madre {
		t.Fatalf("la hija debe nacer con su madre: %+v", tj)
	}
	// Sin ciclos: ni consigo misma, ni con una descendiente.
	if err := publicarErr(t, h, domain.EvTarjetaPadre, madre, domain.PayloadPadre{Padre: madre}); !errors.Is(err, domain.ErrPadreCiclo) {
		t.Fatalf("madre de sí misma: %v", err)
	}
	if err := publicarErr(t, h, domain.EvTarjetaPadre, madre, domain.PayloadPadre{Padre: nieta}); !errors.Is(err, domain.ErrPadreCiclo) {
		t.Fatalf("madre de su nieta daría un ciclo: %v", err)
	}
	if tj, _ := h.Tarjeta("ls", madre); tj.Padre != "" {
		t.Fatalf("el rechazo no debe cambiar la tarjeta: %+v", tj)
	}
	// Mismo tablero: una tarjeta de otro tablero (o que no existe) no vale.
	ajena := publicar(t, h, domain.EvTarjetaCreada, "", olga, domain.PayloadTarjetaCreada{Titulo: "x"}).Evento.Tarjeta
	otraEnPer, err := domain.NuevoEvento("per", domain.EvTarjetaCreada, "", olga, domain.PayloadTarjetaCreada{Titulo: "En per"})
	if err != nil {
		t.Fatal(err)
	}
	rp, err := h.Publicar(ctx, otraEnPer)
	if err != nil {
		t.Fatal(err)
	}
	if rp.Evento.Tarjeta != "PER-001" {
		t.Fatalf("id en el otro tablero: %s", rp.Evento.Tarjeta)
	}
	if err := publicarErr(t, h, domain.EvTarjetaPadre, ajena, domain.PayloadPadre{Padre: "PER-001"}); !errors.Is(err, domain.ErrPadreNoExiste) {
		t.Fatalf("madre de otro tablero: %v", err)
	}
	if err := publicarErr(t, h, domain.EvTarjetaCreada, "", domain.PayloadTarjetaCreada{Titulo: "y", Padre: "LS-099"}); !errors.Is(err, domain.ErrPadreNoExiste) {
		t.Fatalf("madre inexistente al crear: %v", err)
	}
	// Reasignar y quitar la madre.
	publicar(t, h, domain.EvTarjetaPadre, nieta, olga, domain.PayloadPadre{Padre: madre})
	if tj, _ := h.Tarjeta("ls", nieta); tj.Padre != madre {
		t.Fatalf("reasignar: %+v", tj)
	}
	publicar(t, h, domain.EvTarjetaPadre, nieta, olga, domain.PayloadPadre{})
	if tj, _ := h.Tarjeta("ls", nieta); tj.Padre != "" {
		t.Fatalf("quitar: %+v", tj)
	}

	// Reconstruir desde el log deja la misma madre.
	h2 := nuevoHub(t, s)
	if tj, err := h2.Tarjeta("ls", hija); err != nil || tj.Padre != madre {
		t.Fatalf("tras reabrir: %v %+v", err, tj)
	}
}
