//go:build !windows

// Package testsys reúne lo que los tests necesitan del sistema operativo y que
// cambia entre Unix y Windows (señalar un pid, saber si vive, abrir una sesión
// nueva), para que los tests de los demás paquetes compilen en los dos.
package testsys

import (
	"os/exec"
	"syscall"
)

// Vivo dice si el proceso pid existe (señal 0).
func Vivo(pid int) bool { return syscall.Kill(pid, 0) == nil }

// Matar manda SIGKILL al proceso pid; que ya no exista no es un error.
func Matar(pid int) { _ = syscall.Kill(pid, syscall.SIGKILL) }

// NuevaSesion pone c en su propia sesión (Setsid) antes de arrancarlo.
func NuevaSesion(c *exec.Cmd) { c.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }
