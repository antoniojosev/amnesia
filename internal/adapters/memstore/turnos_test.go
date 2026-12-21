package memstore

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/domain"
)

func TestUltimoTurno(t *testing.T) {
	s := nuevo(t)
	ctx := context.Background()
	if _, ok, err := s.UltimoTurno(ctx, "s1"); err != nil || ok {
		t.Fatalf("sin turnos: ok=%v err=%v", ok, err)
	}
	_ = s.GuardarTurno(ctx, domain.Turno{Sesion: "s1", N: 1, TS: t0, Prompt: "uno", Respuesta: "r1"})
	_ = s.GuardarTurno(ctx, domain.Turno{Sesion: "s1", N: 2, TS: t0.Add(time.Minute), Prompt: "dos", Archivos: []string{"a.go"}})
	_ = s.GuardarTurno(ctx, domain.Turno{Sesion: "otra", N: 9, TS: t0, Prompt: "de otra"})
	u, ok, err := s.UltimoTurno(ctx, "s1")
	if err != nil || !ok {
		t.Fatalf("ok=%v err=%v", ok, err)
	}
	if u.N != 2 || u.Prompt != "dos" || u.Respuesta != "" || len(u.Archivos) != 1 || !u.TS.Equal(t0.Add(time.Minute)) {
		t.Fatalf("último turno: %+v", u)
	}
}

func TestFijarTranscriptSoloTocaEseCampo(t *testing.T) {
	s := nuevo(t)
	ctx := context.Background()
	fin := t0.Add(time.Hour)
	if err := s.GuardarSesion(ctx, ses("s1", func(x *domain.Sesion) { x.Fin, x.Resultado, x.Resumen = fin, "terminada", "hecho" })); err != nil {
		t.Fatal(err)
	}
	if err := s.FijarTranscript(ctx, "s1", "/x/s1.jsonl.gz"); err != nil {
		t.Fatal(err)
	}
	g, _ := s.Sesion(ctx, "s1")
	if g.Transcript != "/x/s1.jsonl.gz" || g.Resultado != "terminada" || g.Resumen != "hecho" || !g.Fin.Equal(fin) {
		t.Fatalf("solo cambia el transcript: %+v", g)
	}
	if err := s.FijarTranscript(ctx, "nadie", "x"); !errors.Is(err, ErrNoEncontrado) {
		t.Fatalf("sesión inexistente: %v", err)
	}
}

func TestDirTranscripts(t *testing.T) {
	a := &Almacenes{Dir: "/h/workspaces"}
	d, err := a.DirTranscripts("personal")
	if err != nil || d != filepath.Join("/h/workspaces", "personal", "transcripts") {
		t.Fatalf("dir %q err %v", d, err)
	}
	for _, malo := range []string{"", "..", "../x", "a/b", ".oculto"} {
		if _, err := a.DirTranscripts(malo); !errors.Is(err, ErrWorkspaceInvalido) {
			t.Errorf("%q debería ser inválido: %v", malo, err)
		}
	}
}

func TestFijarCierre(t *testing.T) {
	ctx := context.Background()
	s := nuevo(t)
	if err := s.GuardarSesion(ctx, ses("s1")); err != nil {
		t.Fatal(err)
	}
	if err := s.FijarCierre(ctx, "s1", domain.CierrePendiente, ""); err != nil {
		t.Fatal(err)
	}
	if x, _ := s.Sesion(ctx, "s1"); x.Cierre != domain.CierrePendiente || x.Resumen != "" {
		t.Fatalf("pendiente: %+v", x)
	}
	if err := s.FijarCierre(ctx, "s1", domain.CierreHecho, "Se hizo X."); err != nil {
		t.Fatal(err)
	}
	// Un resumen vacío no borra el que había; el fin de la sesión no se toca.
	if err := s.FijarCierre(ctx, "s1", domain.CierreFallido, ""); err != nil {
		t.Fatal(err)
	}
	if x, _ := s.Sesion(ctx, "s1"); x.Cierre != domain.CierreFallido || x.Resumen != "Se hizo X." {
		t.Fatalf("fallido conserva el resumen: %+v", x)
	}
	if err := s.FijarCierre(ctx, "nada", domain.CierreHecho, ""); !errors.Is(err, ErrNoEncontrado) {
		t.Fatalf("sesión inexistente: %v", err)
	}
	if err := s.FijarCierre(ctx, "s1", "raro", ""); !errors.Is(err, domain.ErrMemoriaInvalida) {
		t.Fatalf("estado inválido: %v", err)
	}
}
