package memstore

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/domain"
)

func TestAlmacenesUnaBasePorWorkspace(t *testing.T) {
	dir := t.TempDir()
	a := &Almacenes{Dir: dir}
	defer a.Cerrar()
	ctx := context.Background()

	if a.Existe("personal") {
		t.Fatal("no debe existir antes de abrirla")
	}
	if _, err := os.Stat(filepath.Join(dir, "personal")); err == nil {
		t.Fatal("Existe no debe crear nada")
	}
	p, err := a.De("personal")
	if err != nil {
		t.Fatal(err)
	}
	if again, _ := a.De("personal"); again != p {
		t.Error("De debe devolver la misma base abierta")
	}
	if !a.Existe("personal") {
		t.Error("tras abrirla debe existir")
	}
	if _, err := os.Stat(filepath.Join(dir, "personal", ArchivoMemoria)); err != nil {
		t.Errorf("memoria.db no está en <ws>/memoria.db: %v", err)
	}

	se := domain.Sesion{ID: "s1", Workspace: "personal", Herramienta: domain.HerramientaClaude, Origen: domain.OrigenAmnesia, Inicio: time.Now()}
	if err := p.GuardarSesion(ctx, se); err != nil {
		t.Fatal(err)
	}
	nimbo, err := a.De("nimbo")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := nimbo.Sesion(ctx, "s1"); !errors.Is(err, ErrNoEncontrado) {
		t.Errorf("la sesión de personal no debe verse en nimbo: %v", err)
	}
}

func TestAlmacenesRechazaNombresPeligrosos(t *testing.T) {
	a := &Almacenes{Dir: t.TempDir()}
	for _, n := range []string{"", "..", "../x", "a/b", ".oculto", "a..b", `a\b`} {
		if _, err := a.De(n); !errors.Is(err, ErrWorkspaceInvalido) {
			t.Errorf("De(%q) = %v, quiero ErrWorkspaceInvalido", n, err)
		}
		if a.Existe(n) {
			t.Errorf("Existe(%q) no debe ser true", n)
		}
	}
}
