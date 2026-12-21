package limpieza

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestIDEsEstableYDistingueTodoLoQueImporta(t *testing.T) {
	a := ID(TipoEstado, "nimbo", "nub-1")
	if a != ID(TipoEstado, "nimbo", "nub-1") || len(a) != 16 {
		t.Fatalf("el id debe ser estable y corto: %q", a)
	}
	for _, otro := range []string{ID(TipoCompose, "nimbo", "nub-1"), ID(TipoEstado, "otro", "nub-1"), ID(TipoEstado, "nimbo", "nub-2")} {
		if otro == a {
			t.Fatalf("ids repetidos: %q", otro)
		}
	}
	// El id no puede aparecer como parte de una ruta ajena: solo hex.
	for _, c := range a {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			t.Fatalf("el id debe ser hexadecimal: %q", a)
		}
	}
}

func TestEsArena(t *testing.T) {
	for _, c := range []struct {
		rama, ruta string
		quiero     bool
	}{
		{"arena/nub-12", "/x/vitrina", true},
		{"main", "/x/vitrina-arena-3", true},
		{"main", "/x/Vitrina-Arena-17", true},
		{"feat/x", "/x/arena-qa", true},
		{"feat/arena-x", "/x/vitrina/.claude/worktrees/nub-1", false}, // la rama no cuelga de arena/
		{"main", "/x/arenado", false},
		{"main", "/x/vitrina", false},
		{"", "/x/mi-arenal", false},
	} {
		if got := EsArena(c.rama, c.ruta); got != c.quiero {
			t.Errorf("EsArena(%q, %q) = %v", c.rama, c.ruta, got)
		}
	}
}

func TestCarpetasSinTarjetaSaltaLoQueNoEsSuyo(t *testing.T) {
	dir := t.TempDir()
	for _, d := range []string{"nub-1", "nub-2", "nub-3", ".pm-logs"} {
		if err := os.Mkdir(filepath.Join(dir, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "suelto.txt"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	fuera := t.TempDir()
	if err := os.Symlink(fuera, filepath.Join(dir, "enlace")); err != nil {
		t.Skip("sin enlaces simbólicos")
	}
	got, err := CarpetasSinTarjeta(dir, func(n string) bool { return n == "nub-1" })
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(got)
	if !slices.Equal(got, []string{"nub-2", "nub-3"}) {
		t.Fatalf("sobran %v: sin el .pm-logs, el archivo suelto ni el enlace", got)
	}
	// Una carpeta que no existe no es un error: no hay nada.
	if got, err := CarpetasSinTarjeta(filepath.Join(dir, "nada"), func(string) bool { return false }); err != nil || got != nil {
		t.Fatalf("sin carpeta: %v %v", got, err)
	}
}

func TestCarpetasDeArena(t *testing.T) {
	raiz := t.TempDir()
	for _, d := range []string{"vitrina", "vitrina-arena-1", "vitrina-arena-2", "arena-qa", "notas"} {
		if err := os.Mkdir(filepath.Join(raiz, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(raiz, "vitrina-arena-9"), nil, 0o644); err != nil { // un archivo no es una carpeta
		t.Fatal(err)
	}
	got, err := CarpetasDeArena(raiz)
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(got)
	quiero := []string{filepath.Join(raiz, "arena-qa"), filepath.Join(raiz, "vitrina-arena-1"), filepath.Join(raiz, "vitrina-arena-2")}
	if !slices.Equal(got, quiero) {
		t.Fatalf("arenas: %v", got)
	}
	if got, err := CarpetasDeArena(filepath.Join(raiz, "no-existe")); err != nil || got != nil {
		t.Fatalf("sin raíz: %v %v", got, err)
	}
}

func TestOrdenar(t *testing.T) {
	hs := []Huerfano{
		{Tipo: TipoEstado, Workspace: "b", Nombre: "x"},
		{Tipo: TipoArena, Workspace: "a", Nombre: "z"},
		{Tipo: TipoEstado, Workspace: "a", Nombre: "y"},
		{Tipo: TipoArena, Workspace: "a", Nombre: "w"},
	}
	Ordenar(hs)
	var orden []string
	for _, h := range hs {
		orden = append(orden, h.Tipo+"/"+h.Workspace+"/"+h.Nombre)
	}
	if !slices.Equal(orden, []string{"arena/a/w", "arena/a/z", "estado/a/y", "estado/b/x"}) {
		t.Fatalf("orden: %v", orden)
	}
}
