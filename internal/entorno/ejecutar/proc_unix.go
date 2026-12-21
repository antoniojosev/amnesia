//go:build unix

package ejecutar

import (
	"errors"
	"os/exec"
	"syscall"
)

// aislar pone el hijo en su propia sesión (y por tanto en su propio grupo de
// procesos, con pgid = pid): una señal al grupo alcanza a todo su árbol, y ni
// Ctrl+C ni la muerte del daemon le llegan por la terminal.
func aislar(c *exec.Cmd) {
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}

// senalar manda sig al proceso pid. Que ya no exista no es un error.
func senalar(pid int, sig syscall.Signal) {
	if pid > 0 {
		_ = syscall.Kill(pid, sig)
	}
}

// senalarGrupo manda sig a todo el grupo de procesos pgid.
func senalarGrupo(pgid int, sig syscall.Signal) {
	if pgid > 1 {
		_ = syscall.Kill(-pgid, sig)
	}
}

// grupoDe devuelve el grupo de procesos de pid, o 0 si no se puede saber.
func grupoDe(pid int) int {
	g, err := syscall.Getpgid(pid)
	if err != nil {
		return 0
	}
	return g
}

// existe dice si el proceso pid existe (aunque sea de otro usuario).
func existe(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}
