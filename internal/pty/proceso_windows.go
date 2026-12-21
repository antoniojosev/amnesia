//go:build windows

package pty

import (
	"context"
	"os/exec"
	"syscall"
	"time"

	"github.com/charmbracelet/x/xpty"
	"github.com/shirou/gopsutil/v4/process"

	"github.com/antoniojosev/amnesia/internal/sensor"
)

// vaciadoFinal es lo que se deja pasar entre que el proceso termina y se cierra
// el ConPTY: el ConPTY no da EOF por sí solo (la lectura termina al cerrarlo), y
// cerrarlo de golpe cortaría la última salida del proceso.
const vaciadoFinal = 200 * time.Millisecond

// lanzar abre un ConPTY y arranca cmd en él. En Windows cmd.Wait no sirve con un
// ConPTY (el runtime de Go no lo soporta), así que se espera con xpty.WaitProcess y,
// al terminar el proceso, se cierra el ConPTY para que la lectura acabe. Devuelve
// el PTY y la función que espera al proceso.
func lanzar(cmd *exec.Cmd, linea string, cols, rows uint16) (xpty.Pty, func() error, error) {
	if cmd.Err != nil { // xpty no mira cmd.Err: un programa que no se encuentra falla aquí
		return nil, nil, cmd.Err
	}
	if linea != "" {
		if cmd.SysProcAttr == nil {
			cmd.SysProcAttr = &syscall.SysProcAttr{}
		}
		cmd.SysProcAttr.CmdLine = linea
	}
	p, err := xpty.NewPty(int(cols), int(rows))
	if err != nil {
		return nil, nil, err
	}
	if err := p.Start(cmd); err != nil {
		_ = p.Close()
		return nil, nil, err
	}
	fin := make(chan struct{})
	var resultado error
	go func() {
		resultado = xpty.WaitProcess(context.Background(), cmd)
		close(fin)
		time.Sleep(vaciadoFinal)
		_ = p.Close()
	}()
	return p, func() error { <-fin; return resultado }, nil
}

// ecoActivo no existe en un ConPTY: el daemon no contesta la consulta 7501 (falla
// en silencio).
func ecoActivo(xpty.Pty) (activo, ok bool) { return false, false }

// primerPlano no tiene grupo de procesos en Windows: el comando en primer plano es
// el último hijo de la shell (base es su pid).
func primerPlano(_ xpty.Pty, base int) (pid int, nombre string, ok bool) {
	return sensor.PrimerPlanoPorArbol(base)
}

// cerrarSuave cierra el ConPTY, que es lo más parecido a cerrar la ventana: la
// consola avisa a los procesos que cuelgan de ella.
func cerrarSuave(_ *exec.Cmd, p xpty.Pty) { _ = p.Close() }

// matarArbol mata la shell y todo lo que descienda de ella (Windows no tiene grupos
// de procesos): primero los descendientes, de las hojas hacia arriba, y al final la shell.
func matarArbol(cmd *exec.Cmd) {
	if cmd.Process == nil {
		return
	}
	if raiz, err := process.NewProcess(int32(cmd.Process.Pid)); err == nil {
		for _, d := range descendientes(raiz) {
			_ = d.Kill()
		}
	}
	_ = cmd.Process.Kill() // puede haber terminado ya: no es un fallo
}

// descendientes devuelve los descendientes de p con los más profundos primero.
func descendientes(p *process.Process) []*process.Process {
	hijos, _ := p.Children() // sin hijos gopsutil devuelve un error: no es un fallo
	var out []*process.Process
	for _, h := range hijos {
		out = append(out, descendientes(h)...)
		out = append(out, h)
	}
	return out
}
