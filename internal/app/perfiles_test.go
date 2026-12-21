package app

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPerfilesDe(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{"bash", "zsh", "rbash"} {
		if err := os.WriteFile(filepath.Join(dir, n), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	shells := filepath.Join(dir, "shells")
	contenido := "# comentario\n" + filepath.Join(dir, "bash") + "\n" + filepath.Join(dir, "rbash") + "\n" +
		filepath.Join(dir, "zsh") + "\n" + filepath.Join(dir, "zsh") + "\n/no/existe/fish\n"
	if err := os.WriteFile(shells, []byte(contenido), 0o644); err != nil {
		t.Fatal(err)
	}
	ps := perfilesDe(shells, "zsh")
	if len(ps) != 2 || ps[0].Nombre != "zsh" || !ps[0].Defecto || ps[1].Nombre != "bash" || ps[1].Defecto {
		t.Fatalf("%+v", ps)
	}
}
