//go:build unix

package nivel

import (
	"os/exec"
	"syscall"
)

// aislar pone el verbo de la receta en su propio grupo de procesos y hace que,
// al vencer el plazo o cancelarse, se mate el grupo entero: un script que
// lanzó hijos no los deja huérfanos. Lo que termina por su cuenta no se toca:
// los demonios que up deja vivos son del entorno, no del verbo.
func aislar(c *exec.Cmd) {
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	c.Cancel = func() error {
		if c.Process == nil {
			return nil
		}
		if err := syscall.Kill(-c.Process.Pid, syscall.SIGKILL); err != nil {
			return c.Process.Kill()
		}
		return nil
	}
}
