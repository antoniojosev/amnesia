//go:build windows

package shellenv

import (
	"os/exec"
	"time"
)

// En Windows no se lee la shell (Nuevo devuelve nil sin $SHELL); esto solo
// mantiene la compilación.
func prepararGrupo(cmd *exec.Cmd) { cmd.WaitDelay = 2 * time.Second }
