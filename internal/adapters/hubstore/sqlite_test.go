package hubstore

import (
	"context"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/hub"
	"github.com/antoniojosev/amnesia/internal/hub/hubtest"
)

func abrirTmp(t testing.TB, ruta string) *SQLite {
	t.Helper()
	s, err := Abrir(ruta)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func TestSQLiteConformidad(t *testing.T) {
	hubtest.Store(t, func(t *testing.T) hub.Store {
		return abrirTmp(t, filepath.Join(t.TempDir(), "sub", "hub.db"))
	})
}

func evs(tablero string, desde, hasta uint64) []domain.Evento {
	var out []domain.Evento
	for s := desde; s <= hasta; s++ {
		e, _ := domain.NuevoEvento(tablero, domain.EvBitacora, "X-001",
			domain.Autor{Tipo: domain.AutorPersona, ID: "olga"}, domain.PayloadTexto{Texto: "t"})
		e.Seq = s
		e.Ts = time.Date(2026, 10, 10, 0, 0, int(s), 5, time.UTC)
		out = append(out, e)
	}
	return out
}

func TestReabrirLeeLoMismo(t *testing.T) {
	ctx := context.Background()
	ruta := filepath.Join(t.TempDir(), "hub.db")
	s, err := Abrir(ruta)
	if err != nil {
		t.Fatal(err)
	}
	in := evs("a", 1, 5)
	if err := s.Append(ctx, "a", in); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s2 := abrirTmp(t, ruta)
	got, err := s2.Desde(ctx, "a", 0, 0)
	if err != nil || len(got) != 5 {
		t.Fatalf("got=%d err=%v", len(got), err)
	}
	for i := range in {
		if got[i].ID != in[i].ID || string(got[i].Payload) != string(in[i].Payload) || !got[i].Ts.Equal(in[i].Ts) {
			t.Errorf("evento %d distinto", i)
		}
	}
	// Se puede seguir añadiendo donde se quedó.
	if err := s2.Append(ctx, "a", evs("a", 6, 6)); err != nil {
		t.Fatal(err)
	}
}

func TestSeqNoContiguoRechazado(t *testing.T) {
	ctx := context.Background()
	s := abrirTmp(t, filepath.Join(t.TempDir(), "hub.db"))
	if err := s.Append(ctx, "a", evs("a", 1, 2)); err != nil {
		t.Fatal(err)
	}
	if err := s.Append(ctx, "a", evs("a", 4, 4)); err == nil {
		t.Fatal("hueco aceptado")
	}
	if err := s.Append(ctx, "a", evs("a", 2, 2)); err == nil {
		t.Fatal("repetido aceptado")
	}
}

func TestHubSobreSQLiteReconstruye(t *testing.T) {
	ctx := context.Background()
	ruta := filepath.Join(t.TempDir(), "hub.db")
	olga := domain.Autor{Tipo: domain.AutorPersona, ID: "olga"}
	mateo := domain.Autor{Tipo: domain.AutorPersona, ID: "mateo"}

	s := abrirTmp(t, ruta)
	h, err := hub.Abrir(ctx, s, hub.ConHost("ubuntu"))
	if err != nil {
		t.Fatal(err)
	}
	def := domain.Tablero{ID: "ls", Prefijo: "LS", Nombre: "Estudio",
		Columnas: domain.ColumnasBase(), Personas: []string{"olga", "mateo"}}
	if _, err := h.CrearTablero(ctx, def, olga); err != nil {
		t.Fatal(err)
	}
	pub := func(tipo domain.TipoEvento, tarjeta string, autor domain.Autor, p any) {
		t.Helper()
		ev, err := domain.NuevoEvento("ls", tipo, tarjeta, autor, p)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := h.Publicar(ctx, ev); err != nil {
			t.Fatalf("%s: %v", tipo, err)
		}
	}
	for _, titulo := range []string{"Mapa", "Login", "Audio"} {
		pub(domain.EvTarjetaCreada, "", olga, domain.PayloadTarjetaCreada{Titulo: titulo, Responsable: "olga"})
	}
	pub(domain.EvEstadoCambiado, "LS-001", olga, domain.PayloadEstado{De: "backlog", A: "por-hacer"})
	pub(domain.EvEstadoCambiado, "LS-002", mateo, domain.PayloadEstado{De: "backlog", A: "por-hacer"})
	pub(domain.EvEstadoCambiado, "LS-002", mateo, domain.PayloadEstado{De: "por-hacer", A: "en-curso"})

	antes, err := h.Tarjetas("ls")
	if err != nil {
		t.Fatal(err)
	}
	_, cursorAntes, _ := h.Tablero("ls")
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	s2 := abrirTmp(t, ruta)
	h2, err := hub.Abrir(ctx, s2)
	if err != nil {
		t.Fatal(err)
	}
	despues, err := h2.Tarjetas("ls")
	if err != nil {
		t.Fatal(err)
	}
	_, cursorDespues, _ := h2.Tablero("ls")
	if cursorAntes != 7 || cursorAntes != cursorDespues {
		t.Errorf("cursor antes=%d después=%d", cursorAntes, cursorDespues)
	}
	if len(despues) != 3 || !reflect.DeepEqual(antes, despues) {
		t.Errorf("tarjetas distintas:\nantes   %+v\ndespués %+v", antes, despues)
	}
	if despues[1].ID != "LS-002" || despues[1].Estado != "en-curso" {
		t.Errorf("estado inesperado: %+v", despues[1])
	}
}

func BenchmarkAppend(b *testing.B) {
	ctx := context.Background()
	s := abrirTmp(b, filepath.Join(b.TempDir(), "hub.db"))
	e := evs("a", 1, 1)[0]
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		e.Seq = uint64(i + 1)
		e.ID = domain.NuevoID()
		if err := s.Append(ctx, "a", []domain.Evento{e}); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkDesde(b *testing.B) {
	ctx := context.Background()
	s := abrirTmp(b, filepath.Join(b.TempDir(), "hub.db"))
	if err := s.Append(ctx, "a", evs("a", 1, 10000)); err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		got, err := s.Desde(ctx, "a", 0, 0)
		if err != nil || len(got) != 10000 {
			b.Fatalf("got=%d err=%v", len(got), err)
		}
	}
}
