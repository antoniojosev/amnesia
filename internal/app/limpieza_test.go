package app

import (
	"os"
	"path/filepath"
	"testing"
)

// borrarCarpetaDeEstado solo borra <Dir>/<workspace>/<slug> de verdad: nada
// fuera de Dir, nada de otro nivel, nada a través de un enlace.
func TestBorrarCarpetaDeEstadoSoloBorraLoSuyo(t *testing.T) {
	dir := t.TempDir()
	e := &Entornos{Dir: dir}
	crear := func(rel string) string {
		d := filepath.Join(dir, rel)
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "x"), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		return d
	}

	ok := crear("nimbo/nub-1")
	if err := e.borrarCarpetaDeEstado(ok); err != nil || existe(ok) {
		t.Fatalf("una carpeta de estado se borra: %v", err)
	}
	if err := e.borrarCarpetaDeEstado(ok); err != nil { // ya no está: no es un error
		t.Fatalf("borrar lo que ya no existe: %v", err)
	}

	// Nada de lo que no tiene exactamente la forma <ws>/<slug> bajo Dir.
	ws := crear("nimbo/nub-2")
	otro := t.TempDir()
	for nombre, ruta := range map[string]string{
		"el propio Dir":     dir,
		"el workspace":      filepath.Join(dir, "nimbo"),
		"más profundo":      filepath.Join(ws, "sub"),
		"fuera de Dir":      otro,
		"con ..":            filepath.Join(dir, "nimbo", "..", ".."),
		"interna":           crear(".pm-logs/x"),
		"workspace interno": filepath.Join(dir, ".pm-logs", "x"),
		"vacía":             "",
	} {
		if err := e.borrarCarpetaDeEstado(ruta); err == nil {
			t.Errorf("%s: debía fallar", nombre)
		}
	}
	if !existe(ws) || !existe(otro) || !existe(filepath.Join(dir, ".pm-logs", "x", "x")) {
		t.Fatal("se borró algo que no era una carpeta de estado")
	}

	// A través de un enlace, ni la carpeta del entorno ni la del workspace.
	fuera := t.TempDir()
	if err := os.WriteFile(filepath.Join(fuera, "mio"), []byte("mío"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(fuera, filepath.Join(dir, "nimbo", "nub-3")); err != nil {
		t.Skip("sin enlaces simbólicos")
	}
	if err := e.borrarCarpetaDeEstado(filepath.Join(dir, "nimbo", "nub-3")); err == nil {
		t.Error("un enlace como carpeta de entorno debía fallar")
	}
	if err := os.Symlink(fuera, filepath.Join(dir, "enlazado")); err != nil {
		t.Fatal(err)
	}
	if err := e.borrarCarpetaDeEstado(filepath.Join(dir, "enlazado", "mio")); err == nil {
		t.Error("un enlace como carpeta del workspace debía fallar")
	}
	if !existe(filepath.Join(fuera, "mio")) {
		t.Fatal("se borró lo que hay al otro lado de un enlace")
	}

	if err := (&Entornos{}).borrarCarpetaDeEstado(ok); err == nil {
		t.Error("sin Dir no hay nada que borrar")
	}
}

func existe(p string) bool { _, err := os.Stat(p); return err == nil }
