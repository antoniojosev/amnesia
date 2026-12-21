package hub

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/antoniojosev/amnesia/internal/domain"
)

// repos con un PR como URL: el caso real de nub seq 3717 (2026-11-05).
var reposConPRTexto = json.RawMessage(`[{"repo":"bodega","rama":"feature/x","base":"qa","prs":{"qa":"https://github.com/acme/bodega/pull/2055"}}]`)

// Un campo cuyo valor no encaja con su tipo se rechaza y no entra al log.
func TestCampoConValorDeOtroTipoNoEntraAlLog(t *testing.T) {
	ctx := context.Background()
	s := NewMemStore()
	h := nuevoHub(t, s)
	if _, err := h.CrearTablero(ctx, tablero(), olga); err != nil {
		t.Fatal(err)
	}
	publicar(t, h, domain.EvTarjetaCreada, "", olga, domain.PayloadTarjetaCreada{Titulo: "Mapa"})
	ev, _ := domain.NuevoEvento("ls", domain.EvTarjetaCampo, "LS-001", olga, domain.PayloadCampo{Campo: "repos", Valor: reposConPRTexto})
	if _, err := h.Publicar(ctx, ev); !errors.Is(err, domain.ErrValorCampo) {
		t.Fatalf("debía rechazarse: %v", err)
	}
	evs, _ := s.Desde(ctx, "ls", 0, 0)
	if len(evs) != 2 {
		t.Errorf("el evento rechazado no debía guardarse: %d eventos", len(evs))
	}
}

// Un evento malo que ya está en el log (de antes de validar) se salta al
// reconstruir: el hub abre, la tarjeta queda con lo demás y el salto se informa.
func TestReconstruirSaltaUnEventoQueNoSePuedeProyectar(t *testing.T) {
	ctx := context.Background()
	s := NewMemStore()
	h := nuevoHub(t, s)
	if _, err := h.CrearTablero(ctx, tablero(), olga); err != nil {
		t.Fatal(err)
	}
	publicar(t, h, domain.EvTarjetaCreada, "", olga, domain.PayloadTarjetaCreada{Titulo: "Mapa"})
	malo, _ := domain.NuevoEvento("ls", domain.EvTarjetaCampo, "LS-001", olga, domain.PayloadCampo{Campo: "repos", Valor: reposConPRTexto})
	malo.Seq, malo.ID = 3, domain.NuevoID()
	if err := s.Append(ctx, "ls", []domain.Evento{malo}); err != nil {
		t.Fatal(err)
	}
	bueno, _ := domain.NuevoEvento("ls", domain.EvTarjetaCampo, "LS-001", olga, domain.PayloadCampo{Campo: "repos", Valor: json.RawMessage(`[{"repo":"bodega","prs":{"qa":2055}}]`)})
	bueno.Seq, bueno.ID = 4, domain.NuevoID()
	if err := s.Append(ctx, "ls", []domain.Evento{bueno}); err != nil {
		t.Fatal(err)
	}

	h2, err := Abrir(ctx, s)
	if err != nil {
		t.Fatalf("un evento malo no debe impedir abrir: %v", err)
	}
	if sal := h2.Saltados(); len(sal) != 1 || sal[0].Seq != 3 || sal[0].Tarjeta != "LS-001" {
		t.Errorf("saltados: %+v", sal)
	}
	tj, err := h2.Tarjeta("ls", "LS-001")
	if err != nil {
		t.Fatal(err)
	}
	if len(tj.Repos) != 1 || tj.Repos[0].PRs.QA != 2055 {
		t.Errorf("la tarjeta debía quedar con el evento bueno: %+v", tj.Repos)
	}
	// El siguiente evento sigue la secuencia.
	r := publicar(t, h2, domain.EvBitacora, "LS-001", olga, domain.PayloadTexto{Texto: "sigue"})
	if r.Evento.Seq != 5 {
		t.Errorf("seq tras el salto: %d", r.Evento.Seq)
	}
}
