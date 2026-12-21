//go:build unix

package proveedor

import (
	"os/exec"
	"syscall"
)

// aislar pone al proveedor en su propio grupo de procesos y hace que, al vencer
// el plazo o cancelarse, se mate el grupo entero: un script que lanzó hijos no
// los deja huérfanos.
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

// matarGrupo mata lo que quede en el grupo del proveedor una vez que este
// terminó: un hijo en segundo plano con stdout heredado, por ejemplo. Si el
// grupo ya no existe, el kill falla con ESRCH y no hace nada. Mientras quede un
// miembro vivo el kernel no reutiliza ese número; solo si no queda ninguno y el
// PID se reasignara como líder de otro grupo entre Wait y este kill (microsegundos)
// se tocaría algo ajeno.
func matarGrupo(c *exec.Cmd) {
	if c.Process == nil {
		return
	}
	_ = syscall.Kill(-c.Process.Pid, syscall.SIGKILL)
}
