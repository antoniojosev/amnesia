//go:build windows

package main

import (
	"context"
	"os"
	"time"

	"github.com/charmbracelet/x/term"
	"golang.org/x/sys/windows"
)

// intervaloTam es cada cuánto se mira el tamaño de la consola: Windows no tiene
// SIGWINCH para un proceso de consola.
const intervaloTam = 500 * time.Millisecond

// modoRaw pone la consola en modo raw (entrada virtual de terminal, sin eco ni
// línea) y activa el procesamiento de secuencias ANSI en la salida; devuelve la
// función que la deja como estaba. Falla si la entrada no es una consola.
func modoRaw() (restaurar func(), err error) {
	entrada := os.Stdin.Fd()
	antes, err := term.MakeRaw(entrada)
	if err != nil {
		return nil, err
	}
	salida := windows.Handle(os.Stdout.Fd())
	var modoSalida uint32
	tieneSalida := windows.GetConsoleMode(salida, &modoSalida) == nil
	if tieneSalida {
		_ = windows.SetConsoleMode(salida, modoSalida|windows.ENABLE_VIRTUAL_TERMINAL_PROCESSING)
	}
	return func() {
		_ = term.Restore(entrada, antes)
		if tieneSalida {
			_ = windows.SetConsoleMode(salida, modoSalida)
		}
	}, nil
}

// avisosDeTam entrega un valor cada vez que cambia el tamaño de la consola
// (sondeándolo) hasta que ctx se cancela.
func avisosDeTam(ctx context.Context) <-chan struct{} {
	out := make(chan struct{}, 1)
	go func() {
		tic := time.NewTicker(intervaloTam)
		defer tic.Stop()
		c0, r0, _ := tamConsola()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tic.C:
				c, r, err := tamConsola()
				if err != nil || (c == c0 && r == r0) {
					continue
				}
				c0, r0 = c, r
				select {
				case out <- struct{}{}:
				default:
				}
			}
		}
	}()
	return out
}

func tamConsola() (int, int, error) {
	cols, rows, err := term.GetSize(os.Stdout.Fd())
	return cols, rows, err
}
