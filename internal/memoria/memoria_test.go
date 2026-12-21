package memoria

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/adapters/memstore"
)

func nuevoServicio(t *testing.T) *Servicio {
	t.Helper()
	a := &memstore.Almacenes{Dir: t.TempDir()}
	t.Cleanup(func() { _ = a.Cerrar() })
	reloj := time.Date(2026, 10, 12, 9, 0, 0, 0, time.UTC)
	return &Servicio{Almacenes: a, Reloj: func() time.Time { reloj = reloj.Add(time.Minute); return reloj }}
}

func TestTurnoSePideYSeCompleta(t *testing.T) {
	s, ctx := nuevoServicio(t), context.Background()
	for i, p := range []string{"primero", "segundo", "tercero"} {
		t1, ok, err := s.RegistrarTurno(ctx, "personal", "s1", p)
		if err != nil || !ok || t1.N != i+1 {
			t.Fatalf("registrar %q: %+v ok=%v err=%v", p, t1, ok, err)
		}
		if i == 1 {
			s.AnotarArchivo("s1", "a.go")
			s.AnotarArchivo("s1", "a.go") // repetido
			s.AnotarArchivo("s1", "")     // vacío
			s.AnotarArchivo("s1", "b/c.go")
		}
		t2, ok, err := s.CompletarTurno(ctx, "personal", "s1", "respuesta a "+p)
		if err != nil || !ok || t2.N != i+1 || t2.Respuesta != "respuesta a "+p || t2.Prompt != p {
			t.Fatalf("completar %q: %+v ok=%v err=%v", p, t2, ok, err)
		}
	}
	ts, err := s.Turnos(ctx, "personal", "s1")
	if err != nil || len(ts) != 3 {
		t.Fatalf("turnos: %v %v", ts, err)
	}
	if len(ts[0].Archivos) != 0 || len(ts[1].Archivos) != 2 || ts[1].Archivos[0] != "a.go" || ts[1].Archivos[1] != "b/c.go" || len(ts[2].Archivos) != 0 {
		t.Fatalf("los archivos son del turno en que se tocaron: %+v", ts)
	}
	if !ts[1].TS.After(ts[0].TS) {
		t.Fatalf("ts crece: %v %v", ts[0].TS, ts[1].TS)
	}
}

func TestSesionesNoSeMezclanNiEntreWorkspaces(t *testing.T) {
	s, ctx := nuevoServicio(t), context.Background()
	_, _, _ = s.RegistrarTurno(ctx, "personal", "s1", "hola")
	_, _, _ = s.RegistrarTurno(ctx, "personal", "s2", "hola")
	_, _, _ = s.RegistrarTurno(ctx, "personal", "s2", "otra vez")
	_, _, _ = s.RegistrarTurno(ctx, "empresa", "s1", "hola empresa")
	if ts, _ := s.Turnos(ctx, "personal", "s1"); len(ts) != 1 || ts[0].N != 1 {
		t.Fatalf("s1 personal: %+v", ts)
	}
	if ts, _ := s.Turnos(ctx, "personal", "s2"); len(ts) != 2 || ts[1].N != 2 {
		t.Fatalf("s2: %+v", ts)
	}
	if ts, _ := s.Turnos(ctx, "empresa", "s1"); len(ts) != 1 || ts[0].Prompt != "hola empresa" {
		t.Fatalf("empresa: %+v", ts)
	}
}

func TestPromptVacioNoAbreTurno(t *testing.T) {
	s, ctx := nuevoServicio(t), context.Background()
	if _, ok, err := s.RegistrarTurno(ctx, "personal", "s1", "  \n"); err != nil || ok {
		t.Fatalf("ok=%v err=%v", ok, err)
	}
	if ts, _ := s.Turnos(ctx, "personal", "s1"); len(ts) != 0 {
		t.Fatalf("no debía haber turnos: %+v", ts)
	}
}

func TestCompletarNoPisaNiInventa(t *testing.T) {
	s, ctx := nuevoServicio(t), context.Background()
	if _, ok, err := s.CompletarTurno(ctx, "personal", "s1", "sin turno previo"); err != nil || ok {
		t.Fatalf("sin turno no completa: ok=%v err=%v", ok, err)
	}
	_, _, _ = s.RegistrarTurno(ctx, "personal", "s1", "uno")
	_, _, _ = s.CompletarTurno(ctx, "personal", "s1", "primera")
	if _, ok, _ := s.CompletarTurno(ctx, "personal", "s1", "segunda (un Stop sin prompt nuevo)"); ok {
		t.Fatal("no debe pisar la respuesta ya guardada")
	}
	if ts, _ := s.Turnos(ctx, "personal", "s1"); ts[0].Respuesta != "primera" || len(ts) != 1 {
		t.Fatalf("%+v", ts)
	}
	// Un turno interrumpido (sin Stop) queda sin respuesta y el siguiente sigue la cuenta.
	_, _, _ = s.RegistrarTurno(ctx, "personal", "s1", "dos, interrumpido")
	_, _, _ = s.RegistrarTurno(ctx, "personal", "s1", "tres")
	_, _, _ = s.CompletarTurno(ctx, "personal", "s1", "r3")
	ts, _ := s.Turnos(ctx, "personal", "s1")
	if len(ts) != 3 || ts[1].Respuesta != "" || ts[2].Respuesta != "r3" || ts[2].N != 3 {
		t.Fatalf("%+v", ts)
	}
}

func TestRecortes(t *testing.T) {
	s, ctx := nuevoServicio(t), context.Background()
	largo := strings.Repeat("ñ", MaxPrompt) // 2 bytes por carácter: el corte no parte uno
	tp, _, _ := s.RegistrarTurno(ctx, "personal", "s1", largo)
	if len(tp.Prompt) > MaxPrompt+len("…") || !strings.HasSuffix(tp.Prompt, "…") || strings.ContainsRune(strings.TrimSuffix(tp.Prompt, "…"), '�') {
		t.Fatalf("prompt recortado mal: %d bytes", len(tp.Prompt))
	}
	tr, _, _ := s.CompletarTurno(ctx, "personal", "s1", strings.Repeat("x", MaxRespuesta*2))
	if len(tr.Respuesta) > MaxRespuesta+len("…") || !strings.HasSuffix(tr.Respuesta, "…") {
		t.Fatalf("respuesta recortada mal: %d bytes", len(tr.Respuesta))
	}
}

func TestArchivoRelativo(t *testing.T) {
	casos := []struct{ dir, ruta, quiere string }{
		{"/w/repo", "/w/repo/a/b.go", "a/b.go"},
		{"/w/repo", "/w/otro/b.go", "/w/otro/b.go"},
		{"/w/repo", "/w/repo/../x.go", "/w/x.go"},
		{"/w/repo", "rel.go", "rel.go"},
		{"", "/a/b.go", "/a/b.go"},
	}
	for _, c := range casos {
		if got := ArchivoRelativo(c.dir, c.ruta); got != c.quiere {
			t.Errorf("ArchivoRelativo(%q,%q)=%q, quiere %q", c.dir, c.ruta, got, c.quiere)
		}
	}
}
