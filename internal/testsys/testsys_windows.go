//go:build windows

// Package testsys reúne lo que los tests necesitan del sistema operativo y que
// cambia entre Unix y Windows (señalar un pid, saber si vive, abrir una sesión
// nueva), para que los tests de los demás paquetes compilen en los dos.
package testsys

import (
	"os"
	"os/exec"
	"syscall"

	"github.com/shirou/gopsutil/v4/process"
)

// Vivo dice si el proceso pid existe.
func Vivo(pid int) bool {
	ok, err := process.PidExists(int32(pid))
	return err == nil && ok
}

// Matar termina el proceso pid; que ya no exista no es un error.
func Matar(pid int) {
	if p, err := os.FindProcess(pid); err == nil {
		_ = p.Kill()
	}
}

// NuevaSesion pone c en su propio grupo de procesos de consola (Windows no tiene
// sesiones) antes de arrancarlo.
func NuevaSesion(c *exec.Cmd) {
	c.SysProcAttr = &syscall.SysProcAttr{CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP}
}
