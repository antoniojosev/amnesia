//go:build !windows

package shellenv

import (
	"os/exec"
	"syscall"
	"time"
)

// prepararGrupo lanza la shell en su propio grupo de procesos y, si vence el
// plazo, mata el grupo entero: un archivo de inicio que deja algo corriendo
// (un agente ssh, un tmux) no se queda colgado.
func prepararGrupo(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	cmd.WaitDelay = 2 * time.Second
}
