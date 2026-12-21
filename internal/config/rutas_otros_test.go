//go:build !windows

package config

import (
	"path/filepath"
	"testing"
)

// En Linux y macOS el home estándar sigue siendo ~/.amnesia.
func TestHomeEstandarEnLinux(t *testing.T) {
	t.Setenv("HOME", "/home/ana")
	if got, want := HomeEstandar(), filepath.Join("/home/ana", ".amnesia"); got != want {
		t.Fatalf("HomeEstandar() = %q, quiero %q", got, want)
	}
	t.Setenv("AMNESIA_HOME", "/datos/amnesia")
	if got := HomePorDefecto(); got != "/datos/amnesia" {
		t.Fatalf("AMNESIA_HOME manda: %q", got)
	}
}
