package binario

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func crear(t *testing.T, dir, nombre string) string {
	t.Helper()
	p := filepath.Join(dir, nombre)
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

// El caso típico: el daemon (systemd) no tiene claude en su PATH, la shell de la persona sí.
func TestBuscaPrimeroEnElPathDelEntorno(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("permisos de ejecución de Unix")
	}
	shell, home := t.TempDir(), t.TempDir()
	quiero := crear(t, shell, "herramienta-x")
	t.Setenv("PATH", t.TempDir())
	if got := Buscar("herramienta-x", []string{"HOME=" + home, "PATH=/no/existe:" + shell}); got != quiero {
		t.Errorf("got %q, quiero %q", got, quiero)
	}
}

func TestSinPathRecurreAFnmDelHome(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("permisos de ejecución de Unix")
	}
	home := t.TempDir()
	fnm := filepath.Join(home, ".local", "share", "fnm", "aliases", "default", "bin")
	if err := os.MkdirAll(fnm, 0o755); err != nil {
		t.Fatal(err)
	}
	quiero := crear(t, fnm, "herramienta-x")
	crear(t, filepath.Join(home), "no-ejecutar") // ruido
	t.Setenv("PATH", t.TempDir())
	if got := Buscar("herramienta-x", []string{"HOME=" + home}); got != quiero {
		t.Errorf("got %q, quiero %q", got, quiero)
	}
}

func TestNoEncontradoOConRutaDevuelveElNombre(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	if got := Buscar("no-existe-xyz", []string{"HOME=" + t.TempDir()}); got != "no-existe-xyz" {
		t.Errorf("got %q", got)
	}
	if got := Buscar("/opt/claude", nil); got != "/opt/claude" {
		t.Errorf("con ruta: %q", got)
	}
}
