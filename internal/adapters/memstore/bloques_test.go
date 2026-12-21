package memstore

import (
	"context"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/domain"
)

func fila(id, sesion string, b domain.BloqueContexto, tokens int, cuando time.Time, uso domain.UsoBloque) domain.RegistroBloque {
	return domain.RegistroBloque{ID: id, Sesion: sesion, Bloque: b, Tokens: tokens, Fecha: cuando, UsadoPor: uso}
}

func TestBloquesContextoGuardarYLeer(t *testing.T) {
	s, ctx := nuevo(t), context.Background()
	for _, r := range []domain.RegistroBloque{
		fila("1", "s1", domain.BloqueEntorno, 30, t0, domain.UsoNinguno),
		fila("2", "s1", domain.BloqueEntorno, 0, t0.Add(time.Minute), domain.UsoHerramienta),
		fila("3", "s2", domain.BloqueMemoria, 80, t0, domain.UsoNinguno),
	} {
		if err := s.GuardarBloqueContexto(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.BloquesContextoDe(ctx, "s1")
	if err != nil || len(got) != 2 || got[0].ID != "1" || got[1].UsadoPor != domain.UsoHerramienta || got[0].Tokens != 30 || !got[0].Fecha.Equal(t0) {
		t.Fatalf("filas de s1: %+v err=%v", got, err)
	}
	if got, _ := s.BloquesContextoDe(ctx, "s3"); len(got) != 0 {
		t.Fatalf("s3 no tiene filas: %+v", got)
	}
}

func TestBloquesContextoValidaAlGuardar(t *testing.T) {
	s, ctx := nuevo(t), context.Background()
	for nombre, r := range map[string]domain.RegistroBloque{
		"sin id":         fila("", "s1", domain.BloqueEntorno, 1, t0, ""),
		"sin sesión":     fila("a", "", domain.BloqueEntorno, 1, t0, ""),
		"bloque raro":    fila("a", "s1", "otro", 1, t0, ""),
		"uso raro":       fila("a", "s1", domain.BloqueEntorno, 1, t0, "telepatia"),
		"tokens menores": fila("a", "s1", domain.BloqueEntorno, -1, t0, ""),
	} {
		if err := s.GuardarBloqueContexto(ctx, r); err == nil {
			t.Errorf("%s: debe rechazarse", nombre)
		}
	}
}

func TestResumenBloquesContextoCuentaEntregasYUsos(t *testing.T) {
	s, ctx := nuevo(t), context.Background()
	min := func(n int) time.Time { return t0.Add(time.Duration(n) * time.Minute) }
	for _, r := range []domain.RegistroBloque{
		fila("1", "s1", domain.BloqueEntorno, 30, min(0), ""),
		fila("2", "s1", domain.BloqueEntorno, 20, min(5), ""),
		fila("3", "s2", domain.BloqueEntorno, 10, min(1), ""),
		fila("4", "s1", domain.BloqueEntorno, 0, min(6), domain.UsoHerramienta),
		fila("5", "s1", domain.BloqueEntorno, 0, min(7), domain.UsoAviso),
		fila("6", "s3", domain.BloqueEntorno, 0, min(8), domain.UsoHerramienta), // s3 nunca lo recibió
		fila("7", "s2", domain.BloqueMemoria, 0, min(2), domain.UsoHerramienta), // sin entrega: pidió por su cuenta
		fila("8", "s2", domain.BloqueRelevo, 50, min(2), ""),
		fila("9", "s2", domain.BloqueRelevo, 0, min(3), domain.UsoArchivo),
		fila("10", "s2", domain.BloqueTerminales, 12, min(-120), ""), // anterior al período
	} {
		if err := s.GuardarBloqueContexto(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	rs, err := s.ResumenBloquesContexto(ctx, min(-60))
	if err != nil {
		t.Fatal(err)
	}
	if len(rs) != 4 {
		t.Fatalf("una fila por bloque: %+v", rs)
	}
	por := map[domain.BloqueContexto]domain.ResumenBloque{}
	for i, r := range rs {
		if r.Bloque != domain.BloquesContexto()[i] {
			t.Fatalf("orden fijo de los bloques: %+v", rs)
		}
		por[r.Bloque] = r
	}
	e := por[domain.BloqueEntorno]
	if e.Entregas != 3 || e.Sesiones != 2 || e.Tokens != 60 || e.UsosHerramienta != 2 || e.UsosAviso != 1 || e.UsosArchivo != 0 || e.UsosTotal != 3 ||
		e.SesionesQueLoUsaron != 1 || e.UsosSinEntrega != 1 {
		t.Fatalf("entorno: %+v", e)
	}
	if m := por[domain.BloqueMemoria]; m.Entregas != 0 || m.UsosTotal != 1 || m.UsosSinEntrega != 1 || m.SesionesQueLoUsaron != 0 {
		t.Fatalf("memoria: %+v", m)
	}
	if r := por[domain.BloqueRelevo]; r.Entregas != 1 || r.Tokens != 50 || r.UsosArchivo != 1 || r.SesionesQueLoUsaron != 1 || r.UsosSinEntrega != 0 {
		t.Fatalf("relevo: %+v", r)
	}
	if tm := por[domain.BloqueTerminales]; tm.Entregas != 0 || tm.Tokens != 0 {
		t.Fatalf("lo anterior al período no cuenta: %+v", tm)
	}
}

func TestPurgarBloquesContexto(t *testing.T) {
	s, ctx := nuevo(t), context.Background()
	_ = s.GuardarBloqueContexto(ctx, fila("v", "s1", domain.BloqueEntorno, 1, t0.Add(-48*time.Hour), ""))
	_ = s.GuardarBloqueContexto(ctx, fila("n", "s1", domain.BloqueEntorno, 1, t0, ""))
	if n, err := s.PurgarBloquesContexto(ctx, t0.Add(-24*time.Hour)); err != nil || n != 1 {
		t.Fatalf("purgar: %d %v", n, err)
	}
	if got, _ := s.BloquesContextoDe(ctx, "s1"); len(got) != 1 || got[0].ID != "n" {
		t.Fatalf("queda lo nuevo: %+v", got)
	}
}
