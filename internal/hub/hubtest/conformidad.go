// Package hubtest contiene la suite de conformidad que todo hub.Store debe pasar.
package hubtest

import (
	"context"
	"encoding/json"
	"reflect"
	"sort"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/hub"
)

// ValidadorSecuencia lo implementan los stores que rechazan Seq no contiguos.
// La suite solo prueba ese comportamiento si el store lo declara.
type ValidadorSecuencia interface{ ValidaSecuencia() bool }

func evento(tablero string, seq uint64) domain.Evento {
	return domain.Evento{
		ID: domain.NuevoID(), Seq: seq, Tablero: tablero, Tipo: domain.EvBitacora, Tarjeta: "X-001",
		Autor: domain.Autor{Tipo: domain.AutorPersona, ID: "ana"},
		Ts:    time.Date(2026, 10, 10, 12, 0, int(seq), 123456789, time.UTC),
	}
}

func lote(tablero string, desde, hasta uint64) []domain.Evento {
	var out []domain.Evento
	for s := desde; s <= hasta; s++ {
		out = append(out, evento(tablero, s))
	}
	return out
}

func seqs(evs []domain.Evento) []uint64 {
	out := []uint64{}
	for _, e := range evs {
		out = append(out, e.Seq)
	}
	return out
}

// Store ejecuta la suite contra stores creados por nuevo (uno vacío por subtest).
func Store(t *testing.T, nuevo func(t *testing.T) hub.Store) {
	ctx := context.Background()

	t.Run("vacio", func(t *testing.T) {
		s := nuevo(t)
		ts, err := s.Tableros(ctx)
		if err != nil || len(ts) != 0 {
			t.Fatalf("tableros iniciales = %v, %v", ts, err)
		}
		evs, err := s.Desde(ctx, "a", 0, 0)
		if err != nil || len(evs) != 0 {
			t.Fatalf("desde en vacío = %v, %v", evs, err)
		}
	})

	t.Run("orden_cursor_limite", func(t *testing.T) {
		s := nuevo(t)
		if err := s.Append(ctx, "a", lote("a", 1, 3)); err != nil {
			t.Fatal(err)
		}
		if err := s.Append(ctx, "a", lote("a", 4, 6)); err != nil {
			t.Fatal(err)
		}
		casos := []struct {
			cursor uint64
			limite int
			want   []uint64
		}{
			{0, 0, []uint64{1, 2, 3, 4, 5, 6}},
			{3, 0, []uint64{4, 5, 6}},
			{0, 2, []uint64{1, 2}},
			{2, 3, []uint64{3, 4, 5}},
			{5, 10, []uint64{6}},
			{6, 0, []uint64{}},
		}
		for _, c := range casos {
			got, err := s.Desde(ctx, "a", c.cursor, c.limite)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(seqs(got), c.want) {
				t.Errorf("Desde(%d,%d) = %v, quiero %v", c.cursor, c.limite, seqs(got), c.want)
			}
		}
	})

	t.Run("tableros_aislados", func(t *testing.T) {
		s := nuevo(t)
		if err := s.Append(ctx, "a", lote("a", 1, 2)); err != nil {
			t.Fatal(err)
		}
		if err := s.Append(ctx, "b", lote("b", 1, 3)); err != nil {
			t.Fatal(err)
		}
		ts, err := s.Tableros(ctx)
		if err != nil {
			t.Fatal(err)
		}
		sort.Strings(ts)
		if !reflect.DeepEqual(ts, []string{"a", "b"}) {
			t.Fatalf("tableros = %v", ts)
		}
		a, _ := s.Desde(ctx, "a", 0, 0)
		b, _ := s.Desde(ctx, "b", 0, 0)
		if len(a) != 2 || len(b) != 3 {
			t.Fatalf("a=%d b=%d", len(a), len(b))
		}
		for _, e := range a {
			if e.Tablero != "a" {
				t.Fatalf("evento de otro tablero: %+v", e)
			}
		}
	})

	t.Run("ronda_completa_de_campos", func(t *testing.T) {
		s := nuevo(t)
		payload := json.RawMessage(`{"texto":"hola ñandú","n":[1,2,3]}`)
		e := domain.Evento{
			ID: "id-unico-1", Seq: 1, Tablero: "ls", Tipo: domain.EvDecision, Tarjeta: "LS-007",
			Autor:      domain.Autor{Tipo: domain.AutorAgente, ID: "sesion-xyz", Persona: "luis"},
			Ts:         time.Date(2026, 10, 10, 8, 30, 15, 987654321, time.FixedZone("VET", -4*3600)),
			HostOrigen: "ubuntu-24.04", Payload: payload,
		}
		sin := domain.Evento{ID: "id-unico-2", Seq: 2, Tablero: "ls", Tipo: domain.EvTableroCreado,
			Autor: domain.Autor{Tipo: domain.AutorSistema, ID: "hub"}, Ts: time.Now().UTC()}
		if err := s.Append(ctx, "ls", []domain.Evento{e, sin}); err != nil {
			t.Fatal(err)
		}
		got, err := s.Desde(ctx, "ls", 0, 0)
		if err != nil || len(got) != 2 {
			t.Fatalf("got=%v err=%v", got, err)
		}
		g := got[0]
		if g.ID != e.ID || g.Seq != e.Seq || g.Tablero != e.Tablero || g.Tipo != e.Tipo ||
			g.Tarjeta != e.Tarjeta || g.Autor != e.Autor || g.HostOrigen != e.HostOrigen {
			t.Errorf("campos distintos:\n got %+v\nwant %+v", g, e)
		}
		if !g.Ts.Equal(e.Ts) {
			t.Errorf("ts %v != %v", g.Ts, e.Ts)
		}
		if string(g.Payload) != string(payload) {
			t.Errorf("payload %s != %s", g.Payload, payload)
		}
		if !got[1].Ts.Equal(sin.Ts) || len(got[1].Payload) != 0 || got[1].Tarjeta != "" {
			t.Errorf("evento mínimo mal leído: %+v", got[1])
		}
	})

	t.Run("seq_no_contiguo", func(t *testing.T) {
		s := nuevo(t)
		v, ok := s.(ValidadorSecuencia)
		if !ok || !v.ValidaSecuencia() {
			t.Skip("el store no valida contigüidad de seq")
		}
		if err := s.Append(ctx, "a", []domain.Evento{evento("a", 2)}); err == nil {
			t.Error("el primer seq debe ser 1")
		}
		if err := s.Append(ctx, "a", lote("a", 1, 2)); err != nil {
			t.Fatal(err)
		}
		if err := s.Append(ctx, "a", lote("a", 2, 3)); err == nil {
			t.Error("seq repetido debe fallar")
		}
		if err := s.Append(ctx, "a", lote("a", 4, 4)); err == nil {
			t.Error("hueco de seq debe fallar")
		}
		got, _ := s.Desde(ctx, "a", 0, 0)
		if !reflect.DeepEqual(seqs(got), []uint64{1, 2}) {
			t.Errorf("tras rechazos el log debe quedar intacto: %v", seqs(got))
		}
	})
}
