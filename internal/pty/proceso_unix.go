//go:build !windows

package pty

import (
	"os"
	"os/exec"
	"syscall"

	"github.com/charmbracelet/x/xpty"

	"github.com/antoniojosev/amnesia/internal/sensor"
)

// lanzar abre un PTY de Unix y arranca cmd en él como líder de sesión con la
// terminal de control puesta, igual que creack/pty.StartWithSize. Devuelve el PTY
// y la función que espera al proceso (Wait). La línea de comandos (solo Windows) se ignora.
func lanzar(cmd *exec.Cmd, _ string, cols, rows uint16) (xpty.Pty, func() error, error) {
	p, err := xpty.NewPty(int(cols), int(rows))
	if err != nil {
		return nil, nil, err
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setsid = true
	cmd.SysProcAttr.Setctty = true
	if err := p.Start(cmd); err != nil {
		_ = p.Close()
		return nil, nil, err
	}
	// El lado esclavo solo lo necesita el hijo: si el padre lo conserva, al morir el
	// proceso la lectura del maestro no termina nunca (no llega el EIO).
	if u, ok := p.(*xpty.UnixPty); ok {
		_ = u.Slave().Close()
	}
	return p, cmd.Wait, nil
}

// maestro devuelve el lado maestro del PTY (nil si no es un PTY de Unix).
func maestro(p xpty.Pty) *os.File {
	if u, ok := p.(*xpty.UnixPty); ok {
		return u.Master()
	}
	return nil
}

// ecoActivo dice si el PTY tiene el eco encendido; ok=false si no se sabe.
func ecoActivo(p xpty.Pty) (activo, ok bool) {
	f := maestro(p)
	if f == nil {
		return false, false
	}
	return sensor.EcoActivo(f)
}

// primerPlano dice qué grupo de procesos tiene la terminal (Linux: TIOCGPGRP) y
// cómo se llama su líder. base es el pid de la shell; no se usa en Unix.
func primerPlano(p xpty.Pty, _ int) (pgid int, nombre string, ok bool) {
	f := maestro(p)
	if f == nil {
		return 0, "", false
	}
	return sensor.GrupoPrimerPlano(f)
}

// cerrarSuave hace lo que hace cerrar una ventana de terminal: SIGHUP al grupo.
func cerrarSuave(cmd *exec.Cmd, _ xpty.Pty) {
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGHUP)
}

// matarArbol mata el grupo de procesos de la terminal.
func matarArbol(cmd *exec.Cmd) {
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
}
