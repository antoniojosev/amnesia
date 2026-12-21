//go:build windows

package main

import (
	"os"
	"os/exec"
)

// reejecutar arranca el mismo binario con los mismos argumentos y deja que este
// proceso termine: Windows no tiene exec. El daemon viejo ya cerró su puerto y
// su base antes de llegar aquí, así que el nuevo no choca con él.
func reejecutar() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.Command(exe, os.Args[1:]...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	cmd.Env = os.Environ()
	return cmd.Start()
}
