//go:build !windows

package app

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// where.exe falso: imprime las rutas de siempre con fin de línea de Windows, y
// falla (código 1, sin salida) con lo que no conoce, como el de verdad.
func TestDondeWindowsLeeLaSalidaDeWhere(t *testing.T) {
	dir := t.TempDir()
	script := "#!/bin/sh\ncase \"$1\" in\n  pwsh) printf 'C:\\\\a\\\\pwsh.exe\\r\\nD:\\\\b\\\\pwsh.exe\\r\\n' ;;\n  *) exit 1 ;;\nesac\n"
	if err := os.WriteFile(filepath.Join(dir, "where.exe"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	if got := dondeWindows("pwsh"); !reflect.DeepEqual(got, []string{`C:\a\pwsh.exe`, `D:\b\pwsh.exe`}) {
		t.Fatalf("pwsh: %q", got)
	}
	if got := dondeWindows("nada"); got != nil {
		t.Fatalf("nada: %q", got)
	}
}

// Sin where.exe (Linux, macOS) no hay perfiles que inventar.
func TestDondeWindowsSinWhere(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	if got := dondeWindows("pwsh"); got != nil {
		t.Fatalf("%q", got)
	}
}
