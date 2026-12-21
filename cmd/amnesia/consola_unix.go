//go:build !windows

package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
)

// modoRaw pone la consola en modo raw y sin eco (con stty) y devuelve la función
// que la deja como estaba. Falla si la entrada no es una terminal.
func modoRaw() (restaurar func(), err error) {
	estado, err := sttyLeer()
	if err != nil {
		return nil, err
	}
	_ = sttyAplicar("raw", "-echo")
	return func() { _ = sttyAplicar(estado) }, nil
}

// avisosDeTam entrega un valor cada vez que cambia el tamaño de la consola
// (SIGWINCH) hasta que ctx se cancela.
func avisosDeTam(ctx context.Context) <-chan struct{} {
	winch := make(chan os.Signal, 1)
	signal.Notify(winch, syscall.SIGWINCH)
	out := make(chan struct{}, 1)
	go func() {
		defer signal.Stop(winch)
		for {
			select {
			case <-ctx.Done():
				return
			case <-winch:
				select {
				case out <- struct{}{}:
				default:
				}
			}
		}
	}()
	return out
}

func sttyLeer() (string, error) {
	cmd := exec.Command("stty", "-g")
	cmd.Stdin = os.Stdin
	b, err := cmd.Output()
	return strings.TrimSpace(string(b)), err
}

func sttyAplicar(args ...string) error {
	cmd := exec.Command("stty", args...)
	cmd.Stdin = os.Stdin
	return cmd.Run()
}

func tamConsola() (int, int, error) {
	cmd := exec.Command("stty", "size")
	cmd.Stdin = os.Stdin
	b, err := cmd.Output()
	if err != nil {
		return 0, 0, err
	}
	var rows, cols int
	if _, err := fmt.Sscan(string(b), &rows, &cols); err != nil {
		return 0, 0, err
	}
	return cols, rows, nil
}
