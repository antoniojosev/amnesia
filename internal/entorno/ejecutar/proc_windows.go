//go:build windows

package ejecutar

import (
	"os"
	"os/exec"
	"syscall"

	"github.com/shirou/gopsutil/v4/process"
)

// aislar pone el hijo en su propio grupo de procesos de consola: el Ctrl+C de la
// consola del daemon no le llega. Windows no tiene sesiones ni pgid; el árbol de
// un proceso se recorre por parentesco (ver arbol).
func aislar(c *exec.Cmd) {
	c.SysProcAttr = &syscall.SysProcAttr{CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP}
}

// senalar termina el proceso pid, sea cual sea la señal: Windows no tiene
// SIGTERM, solo se puede pedir el cierre a una ventana o terminar el proceso. Que
// ya no exista no es un error.
func senalar(pid int, _ syscall.Signal) {
	if pid <= 0 {
		return
	}
	if p, err := os.FindProcess(pid); err == nil {
		_ = p.Kill()
	}
}

// senalarGrupo termina a pgid y a todos sus descendientes (no hay grupos de
// procesos que señalar: se recorre el árbol por parentesco).
func senalarGrupo(pgid int, sig syscall.Signal) {
	if pgid <= 1 {
		return
	}
	if raiz, err := process.NewProcess(int32(pgid)); err == nil {
		matarDescendientes(raiz, sig)
	}
	senalar(pgid, sig)
}

func matarDescendientes(p *process.Process, sig syscall.Signal) {
	hijos, _ := p.Children() // sin hijos gopsutil devuelve un error: no es un fallo
	for _, h := range hijos {
		matarDescendientes(h, sig)
		senalar(int(h.Pid), sig)
	}
}

// grupoDe no existe en Windows: devuelve 0 («no se puede saber») y quien lo usa
// cae al parentesco y a la marca de entorno.
func grupoDe(int) int { return 0 }

// existe dice si el proceso pid existe.
func existe(pid int) bool {
	ok, err := process.PidExists(int32(pid))
	return err == nil && ok
}
