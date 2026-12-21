//go:build !windows

package workspace

import (
	"strings"
	"testing"
)

// En Linux y macOS el entorno mínimo no cambia: no hereda nada de Windows.
func TestEntornoMinimoEnLinuxNoHeredaVariablesDeWindows(t *testing.T) {
	t.Setenv("USERPROFILE", `C:\Users\ana`)
	t.Setenv("HOME", "/home/ana")
	env := strings.Join(EntornoMinimo(nil), "\n")
	if !strings.Contains(env, "HOME=/home/ana") {
		t.Errorf("falta HOME:\n%s", env)
	}
	if strings.Contains(env, "USERPROFILE") {
		t.Errorf("no debe heredar USERPROFILE en Linux:\n%s", env)
	}
}
