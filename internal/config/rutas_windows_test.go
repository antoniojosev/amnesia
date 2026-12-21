//go:build windows

package config

import (
	"path/filepath"
	"testing"
)

// En Windows el home estándar es %LOCALAPPDATA%\amnesia. No necesita ConPTY.
func TestHomeEstandarEnWindows(t *testing.T) {
	t.Setenv("LOCALAPPDATA", `C:\Users\ana\AppData\Local`)
	if got, want := HomeEstandar(), filepath.Join(`C:\Users\ana\AppData\Local`, "amnesia"); got != want {
		t.Fatalf("HomeEstandar() = %q, quiero %q", got, want)
	}
	t.Setenv("AMNESIA_HOME", `D:\datos\amnesia`)
	if got := HomePorDefecto(); got != `D:\datos\amnesia` {
		t.Fatalf("AMNESIA_HOME manda: %q", got)
	}
}

// Sin LOCALAPPDATA (un servicio sin perfil cargado) se deduce del perfil de la persona.
func TestHomeEstandarEnWindowsSinLocalAppData(t *testing.T) {
	t.Setenv("LOCALAPPDATA", "")
	t.Setenv("USERPROFILE", `C:\Users\ana`)
	if got, want := HomeEstandar(), filepath.Join(`C:\Users\ana`, "AppData", "Local", "amnesia"); got != want {
		t.Fatalf("HomeEstandar() = %q, quiero %q", got, want)
	}
}
