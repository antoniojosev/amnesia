//go:build windows

package workspace

import (
	"strings"
	"testing"
)

// En Windows una terminal hereda lo que las shells y los instaladores necesitan.
// No necesita ConPTY.
func TestEntornoMinimoEnWindows(t *testing.T) {
	t.Setenv("USERPROFILE", `C:\Users\ana`)
	t.Setenv("LOCALAPPDATA", `C:\Users\ana\AppData\Local`)
	t.Setenv("SECRETO_DEL_DAEMON", "x")
	env := strings.Join(EntornoMinimo(nil), "\n")
	for _, k := range []string{`USERPROFILE=C:\Users\ana`, `LOCALAPPDATA=C:\Users\ana\AppData\Local`} {
		if !strings.Contains(strings.ToLower(env), strings.ToLower(k)) {
			t.Errorf("falta %s en:\n%s", k, env)
		}
	}
	if strings.Contains(env, "SECRETO_DEL_DAEMON") {
		t.Error("no debe heredar el entorno completo del daemon")
	}
}
