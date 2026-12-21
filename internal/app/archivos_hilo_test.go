package app

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/antoniojosev/amnesia/internal/archivos"
)

// Archivos y Git de un hilo: la raíz del repo donde trabaja, solo si es un repo
// del workspace; sin carpeta o fuera de los repos, no hay nada que enseñar.
func TestUbicacionHilo(t *testing.T) {
	e := nuevoEntornoSesiones(t)
	mem, _ := e.tr.Memoria.De("personal")
	a := Archivos{Trabajo: e.tr}
	h, err := e.tr.ServicioMemoria().CrearHilo(e.ctx, "personal", "Notas sueltas", []string{"catalogo"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.UbicacionHilo(e.ctx, "personal", h.ID); !errors.Is(err, ErrHiloSinCarpeta) {
		t.Fatalf("sin carpeta: %v", err)
	}
	h.Carpeta = filepath.Join(e.repo, "web") // una subcarpeta del checkout: la raíz es el repo
	if err := mem.GuardarHilo(e.ctx, h); err != nil {
		t.Fatal(err)
	}
	u, err := a.UbicacionHilo(e.ctx, "personal", h.ID)
	if err != nil {
		t.Fatal(err)
	}
	if u.Raiz.Dir != e.repo || u.Repo != "catalogo" || u.Raiz.Tipo != archivos.TipoRepo || u.Raiz.SoloLectura || u.Rama != "main" {
		t.Fatalf("%+v", u)
	}
	h2, _ := e.tr.ServicioMemoria().CrearHilo(e.ctx, "personal", "Fuera", nil)
	h2.Carpeta = filepath.Join(e.ws.Raiz, "notas") // existe, pero no es un repo del workspace
	if err := mem.GuardarHilo(e.ctx, h2); err != nil {
		t.Fatal(err)
	}
	if _, err := a.UbicacionHilo(e.ctx, "personal", h2.ID); !errors.Is(err, ErrHiloSinCarpeta) {
		t.Fatalf("fuera de los repos: %v", err)
	}
}
