package workspace

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func homeReal(t *testing.T) string {
	t.Helper()
	h, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func TestListarCarpetasOrdenOcultasYRepo(t *testing.T) {
	home := homeReal(t)
	for _, d := range []string{"beta", "Alfa", "zeta/.git", ".config", ".Abc"} {
		os.MkdirAll(filepath.Join(home, d), 0o755)
	}
	os.WriteFile(filepath.Join(home, "archivo.txt"), nil, 0o644)
	l, err := ListarCarpetas("", home)
	if err != nil {
		t.Fatal(err)
	}
	if l.Ruta != home || l.Padre != "" || l.Home != home {
		t.Fatalf("cabecera: %+v", l)
	}
	var got []string
	for _, c := range l.Carpetas {
		got = append(got, c.Nombre)
	}
	want := []string{"Alfa", "beta", "zeta", ".Abc", ".config"}
	if len(got) != len(want) {
		t.Fatalf("got %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v want %v", got, want)
		}
	}
	if !l.Carpetas[2].Repo || l.Carpetas[0].Repo || !l.Carpetas[3].Oculta || l.Carpetas[0].Oculta {
		t.Fatalf("banderas: %+v", l.Carpetas)
	}
	sub, err := ListarCarpetas(filepath.Join(home, "zeta"), home)
	if err != nil || sub.Padre != home {
		t.Fatalf("sub: %+v %v", sub, err)
	}
}

func TestListarCarpetasRechazaFueraDelHome(t *testing.T) {
	home, fuera := homeReal(t), homeReal(t)
	if _, err := ListarCarpetas(fuera, home); !errors.Is(err, ErrInvalido) {
		t.Fatalf("fuera: %v", err)
	}
	if _, err := ListarCarpetas(filepath.Join(home, "no-existe"), home); !errors.Is(err, ErrInvalido) {
		t.Fatalf("no existe: %v", err)
	}
	if _, err := ListarCarpetas("relativa", home); !errors.Is(err, ErrInvalido) {
		t.Fatalf("relativa: %v", err)
	}
}

func TestListarCarpetasEnlaces(t *testing.T) {
	home, fuera := homeReal(t), homeReal(t)
	os.MkdirAll(filepath.Join(home, "real"), 0o755)
	os.Symlink(fuera, filepath.Join(home, "escape"))
	os.Symlink(filepath.Join(home, "real"), filepath.Join(home, "interno"))
	if _, err := ListarCarpetas(filepath.Join(home, "escape"), home); !errors.Is(err, ErrInvalido) {
		t.Fatalf("escape debe rechazarse: %v", err)
	}
	l, err := ListarCarpetas("", home)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range l.Carpetas {
		if c.Nombre == "escape" {
			t.Fatal("el enlace que escapa no debe listarse")
		}
	}
	if len(l.Carpetas) != 2 {
		t.Fatalf("esperaba real e interno: %+v", l.Carpetas)
	}
}

func TestListarCarpetasTruncaA500(t *testing.T) {
	home := homeReal(t)
	for i := 0; i < MaxCarpetas+3; i++ {
		os.Mkdir(filepath.Join(home, "d"+string(rune('a'+i%26))+string(rune('a'+i/26%26))+string(rune('a'+i/676))), 0o755)
	}
	l, err := ListarCarpetas("", home)
	if err != nil || !l.Truncado || len(l.Carpetas) != MaxCarpetas {
		t.Fatalf("truncado: %v %v %d", err, l.Truncado, len(l.Carpetas))
	}
}

func TestCrearCarpeta(t *testing.T) {
	home, fuera := homeReal(t), homeReal(t)
	p, err := CrearCarpeta(filepath.Join(home, "nueva"), home)
	if err != nil || p != filepath.Join(home, "nueva") {
		t.Fatalf("crear: %q %v", p, err)
	}
	if st, err := os.Stat(p); err != nil || !st.IsDir() {
		t.Fatal("no creó el directorio")
	}
	if _, err := CrearCarpeta(p, home); !errors.Is(err, ErrDuplicado) {
		t.Fatalf("duplicada: %v", err)
	}
	for _, mala := range []string{
		filepath.Join(fuera, "x"),           // fuera del home
		filepath.Join(home, "sin", "padre"), // padre inexistente
		"relativa",                          // no absoluta
		home + "/..",                        // nombre ..
		"/",                                 // raíz del sistema
	} {
		if _, err := CrearCarpeta(mala, home); !errors.Is(err, ErrInvalido) {
			t.Fatalf("%q debía ser inválida: %v", mala, err)
		}
	}
	os.Symlink(fuera, filepath.Join(home, "escape"))
	if _, err := CrearCarpeta(filepath.Join(home, "escape", "x"), home); !errors.Is(err, ErrInvalido) {
		t.Fatalf("escape: %v", err)
	}
}
