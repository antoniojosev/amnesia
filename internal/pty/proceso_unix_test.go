//go:build !windows

package pty

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

// LineaCmd es solo de Windows: en Unix se ignora y manda Cmd.
func TestLineaCmdSeIgnoraFueraDeWindows(t *testing.T) {
	g := NuevoGestor(nil)
	term, err := g.Crear(Opciones{ID: "l", Cmd: []string{"bash", "--norc", "--noprofile", "-c", "echo desde-cmd"}, LineaCmd: `cmd.exe /C "echo desde-linea"`, Dir: t.TempDir(), Env: entorno()})
	if err != nil {
		t.Fatal(err)
	}
	var v bytes.Buffer
	esperar(t, term.Enganchar(), "desde-cmd", &v)
	if bytes.Contains(v.Bytes(), []byte("desde-linea")) {
		t.Fatalf("la línea de Windows no debe usarse en Unix: %q", v.String())
	}
}

// El PTY debe quedar con el proceso como líder de sesión con la terminal de
// control puesta (lo que hacía creack/pty.StartWithSize y ahora hay que pedir a
// xpty): sin eso no hay control de trabajos ni Ctrl+C en la shell. Se lee del
// /proc/self/stat de un proceso que no abre ninguna terminal (cat), no de bash,
// que puede adquirir la terminal de control por su cuenta.
func TestElProcesoEsLiderDeSesionConTerminalDeControl(t *testing.T) {
	g := NuevoGestor(nil)
	term, err := g.Crear(Opciones{ID: "s", Cmd: []string{"cat", "/proc/self/stat"}, Dir: t.TempDir(), Env: entorno()})
	if err != nil {
		t.Fatal(err)
	}
	var v bytes.Buffer
	cl := term.Enganchar()
	fin := time.After(5 * time.Second)
	for !bytes.Contains(v.Bytes(), []byte("\n")) {
		select {
		case b, ok := <-cl.Salida:
			if !ok {
				t.Fatalf("sin salida: %q", v.String())
			}
			v.Write(b)
		case <-fin:
			t.Fatal("sin salida")
		}
	}
	linea := v.String()
	pid, _, _ := strings.Cut(linea, " ")
	// Tras el nombre «(cat)»: estado, ppid, pgrp, sesión, tty_nr, tpgid.
	campos := strings.Fields(linea[strings.LastIndexByte(linea, ')')+1:])
	if len(campos) < 6 {
		t.Fatalf("stat inesperado: %q", linea)
	}
	pgrp, sesion, ttyNr, tpgid := campos[2], campos[3], campos[4], campos[5]
	if sesion != pid || pgrp != pid {
		t.Errorf("el proceso debe ser líder de su sesión y su grupo: pid %s grupo %s sesión %s", pid, pgrp, sesion)
	}
	if ttyNr == "0" {
		t.Errorf("el proceso debe tener terminal de control (tty_nr = 0)")
	}
	if tpgid != pid {
		t.Errorf("la terminal debe tener al proceso en primer plano: pid %s tpgid %s", pid, tpgid)
	}
}
