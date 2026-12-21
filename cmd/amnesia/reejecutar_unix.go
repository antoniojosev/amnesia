//go:build !windows

package main

import (
	"os"
	"syscall"
)

// reejecutar sustituye este proceso por el mismo binario con los mismos
// argumentos: conserva el PID, así que systemd o quien lo vigile no nota nada.
func reejecutar() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	return syscall.Exec(exe, os.Args, os.Environ())
}
