package app

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"

	"github.com/antoniojosev/amnesia/internal/adapters/memstore"
	"github.com/antoniojosev/amnesia/internal/domain"
)

func TestSembrarSesionesDeTablero(t *testing.T) {
	s, ctx := servicio(t)
	tj, err := s.CrearTarjeta(ctx, "ls", olga, NuevaTarjeta{Titulo: "Mapa por estado"})
	if err != nil {
		t.Fatal(err)
	}
	vacia, err := s.CrearTarjeta(ctx, "ls", olga, NuevaTarjeta{Titulo: "Sin sesiones"})
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []struct {
		tipo domain.TipoEvento
		pl   domain.PayloadSesion
	}{
		{domain.EvSesionIniciada, domain.PayloadSesion{Agente: "claude", SesionID: "s1", Host: "ubuntu", Terminal: "t1"}},
		{domain.EvSesionIniciada, domain.PayloadSesion{Agente: "claude", SesionID: "s2"}},
		{domain.EvSesionTerminada, domain.PayloadSesion{SesionID: "s1", Resultado: "terminada"}},
	} {
		if _, err := s.publicar(ctx, "ls", p.tipo, tj.ID, agenteA, p.pl); err != nil {
			t.Fatal(err)
		}
	}

	// Las tarjetas siguen mostrando sus sesiones y ahora además guardan los ids.
	got, err := s.Tarjeta("ls", tj.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Sesiones) != 2 || got.Sesiones[0].ID != "s1" || got.Sesiones[0].Resultado != "terminada" || got.Sesiones[0].Host != "ubuntu" {
		t.Fatalf("la vista de sesiones de la tarjeta cambió: %+v", got.Sesiones)
	}
	if len(got.SesionIDs) != 2 || got.SesionIDs[0] != "s1" || got.SesionIDs[1] != "s2" {
		t.Fatalf("ids de sesión: %v", got.SesionIDs)
	}
	if v, _ := s.Tarjeta("ls", vacia.ID); len(v.SesionIDs) != 0 {
		t.Fatalf("tarjeta sin sesiones: %v", v.SesionIDs)
	}

	alm, err := memstore.Abrir(memstore.Memoria)
	if err != nil {
		t.Fatal(err)
	}
	defer alm.Close()

	n, err := s.SembrarSesionesDeTablero(ctx, "ls", "personal", alm)
	if err != nil || n != 2 {
		t.Fatalf("sembrar: n=%d err=%v", n, err)
	}
	// Cada id de la tarjeta resuelve a una entidad Sesion completa.
	res, err := alm.SesionesPorIDs(ctx, got.SesionIDs)
	if err != nil || len(res) != 2 {
		t.Fatalf("resolver ids: %v err=%v", res, err)
	}
	s1 := res[0]
	if s1.Workspace != "personal" || s1.Tablero != "ls" || s1.Tarjeta != tj.ID || s1.Herramienta != "claude" ||
		s1.Origen != domain.OrigenAmnesia || s1.Host != "ubuntu" || s1.Terminal != "t1" ||
		s1.Fin.IsZero() || s1.Resultado != "terminada" || s1.Inicio.IsZero() {
		t.Fatalf("sesión sembrada: %+v", s1)
	}
	if !res[1].Viva() {
		t.Fatalf("s2 sigue viva: %+v", res[1])
	}

	// Idempotente; y una sesión viva que termina después recibe su fin.
	if n, err := s.SembrarSesionesDeTablero(ctx, "ls", "personal", alm); err != nil || n != 0 {
		t.Fatalf("segunda siembra: n=%d err=%v", n, err)
	}
	if _, err := s.publicar(ctx, "ls", domain.EvSesionTerminada, tj.ID, agenteA, domain.PayloadSesion{SesionID: "s2", Resultado: "falló"}); err != nil {
		t.Fatal(err)
	}
	if n, err := s.SembrarSesionesDeTablero(ctx, "ls", "personal", alm); err != nil || n != 0 {
		t.Fatalf("tercera siembra: n=%d err=%v", n, err)
	}
	if s2, _ := alm.Sesion(ctx, "s2"); s2.Viva() || s2.Resultado != "falló" {
		t.Fatalf("s2 debería haber terminado: %+v", s2)
	}

	if _, err := s.SembrarSesionesDeTablero(context.Background(), "ls", " ", alm); err == nil {
		t.Fatal("sin workspace debe fallar")
	}
	if _, err := s.SembrarSesionesDeTablero(ctx, "no-existe", "personal", alm); err == nil {
		t.Fatal("tablero inexistente debe fallar")
	}
}

// Una sesión heredada inválida (un evento viejo con el id en blanco) se salta
// sin impedir sembrar las demás, y queda en Warn con cuántas fueron.
func TestSembrarSesionesDeTableroSaltaLasHeredadasInvalidas(t *testing.T) {
	var log bytes.Buffer
	previo := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(previo) })

	s, ctx := servicio(t)
	tj, err := s.CrearTarjeta(ctx, "ls", olga, NuevaTarjeta{Titulo: "Con sesiones viejas"})
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"buena-1", "   ", "buena-2"} {
		if _, err := s.publicar(ctx, "ls", domain.EvSesionIniciada, tj.ID, agenteA, domain.PayloadSesion{Agente: "claude", SesionID: id}); err != nil {
			t.Fatal(err)
		}
	}
	alm, err := memstore.Abrir(memstore.Memoria)
	if err != nil {
		t.Fatal(err)
	}
	defer alm.Close()

	n, err := s.SembrarSesionesDeTablero(ctx, "ls", "personal", alm)
	if err != nil || n != 2 {
		t.Fatalf("las dos válidas se siembran: n=%d err=%v", n, err)
	}
	for _, id := range []string{"buena-1", "buena-2"} {
		if _, err := alm.Sesion(ctx, id); err != nil {
			t.Errorf("%s debía estar sembrada: %v", id, err)
		}
	}
	salida := log.String()
	if !strings.Contains(salida, "level=WARN") || !strings.Contains(salida, "omitidas=1") ||
		!strings.Contains(salida, "workspace=personal") || !strings.Contains(salida, "tablero=ls") {
		t.Errorf("debía registrar en Warn la cuenta de omitidas:\n%s", salida)
	}
	// Idempotente: la inválida se vuelve a saltar sin error en cada arranque.
	if n, err := s.SembrarSesionesDeTablero(ctx, "ls", "personal", alm); err != nil || n != 0 {
		t.Fatalf("segunda siembra: n=%d err=%v", n, err)
	}
}
