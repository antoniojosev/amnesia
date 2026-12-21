package sensor

import (
	"strings"

	"github.com/shirou/gopsutil/v4/process"
)

// hijosDeConsola son los procesos que Windows cuelga de la shell para sostener la
// consola (conhost, OpenConsole): no son comandos de la persona.
var hijosDeConsola = map[string]bool{"conhost.exe": true, "openconsole.exe": true}

// shellsConocidas son las shells que, colgadas de otra shell, no cuentan como el
// comando en primer plano sino como el sitio donde la persona escribe: el
// envoltorio del agente deja `cmd /C "agente & pwsh"`, y la pwsh final es hija de cmd.
var shellsConocidas = map[string]bool{
	"cmd": true, "pwsh": true, "powershell": true, "bash": true, "sh": true, "zsh": true, "fish": true,
}

// maxProfundidadShells acota cuántas shells anidadas se atraviesan.
const maxProfundidadShells = 4

// esShell dice si el nombre de un proceso (con o sin .exe) es una shell conocida.
func esShell(nombre string) bool {
	n := strings.ToLower(nombre)
	n = strings.TrimSuffix(n, ".exe")
	return shellsConocidas[n]
}

// PrimerPlanoPorArbol averigua el comando en primer plano de una terminal sin
// grupos de procesos (ConPTY, Windows): es el hijo directo de la shell, el último
// que arrancó, sin contar los de la consola. Si ese hijo es a su vez una shell
// (cmd lanza pwsh al terminar el agente), se baja a ella y se mira lo que cuelga de
// la suya: así el comando que la persona escribe en la pwsh final, nieto de cmd, se
// ve. Si la shell no tiene hijos (o solo una shell anidada sin comandos), el primer
// plano es la propia shell: devuelve pid == base. Es la contraparte de
// GrupoPrimerPlano donde no hay TIOCGPGRP; usa gopsutil, así que corre igual en
// cualquier SO. ok=false si no se pudo leer la shell; si falla al leer un hijo se ignora.
func PrimerPlanoPorArbol(base int) (pid int, nombre string, ok bool) {
	if base <= 0 {
		return 0, "", false
	}
	sh, err := process.NewProcess(int32(base))
	if err != nil {
		return 0, "", false
	}
	nombreSh, err := sh.Name()
	if err != nil {
		return 0, "", false
	}
	pid, nombre = primerPlanoDesde(base, nombreSh, hijosDe)
	return pid, nombre, true
}

// hijosDe lee los hijos directos de pid; vacío si no se pueden leer.
func hijosDe(pid int) []hijoProc {
	p, err := process.NewProcess(int32(pid))
	if err != nil {
		return nil
	}
	procs, _ := p.Children() // sin hijos gopsutil devuelve un error: no es un fallo
	var hijos []hijoProc
	for _, h := range procs {
		n, err := h.Name()
		if err != nil {
			continue
		}
		t, err := h.CreateTime()
		if err != nil {
			continue
		}
		hijos = append(hijos, hijoProc{pid: int(h.Pid), nombre: n, inicio: t})
	}
	return hijos
}

// primerPlanoDesde elige el comando en primer plano bajo la shell base, atravesando
// las shells anidadas. leer da los hijos de un pid (en las pruebas, un árbol de mentira).
func primerPlanoDesde(base int, nombreBase string, leer func(pid int) []hijoProc) (int, string) {
	pid, nombre := base, nombreBase
	for prof := 0; prof < maxProfundidadShells; prof++ {
		p, n := elegirPrimerPlano(pid, nombre, leer(pid))
		if p == pid {
			break // sin comandos bajo esta shell
		}
		if !esShell(n) {
			return p, n
		}
		pid, nombre = p, n
	}
	// Ninguna shell tenía un comando: la persona está en la shell, que es la base.
	return base, nombreBase
}

// hijoProc es un hijo directo de la shell.
type hijoProc struct {
	pid    int
	nombre string
	inicio int64 // CreateTime en milisegundos
}

// elegirPrimerPlano escoge entre los hijos de la shell el que cuenta como
// comando en primer plano: el que arrancó último, sin contar los de la consola. Sin
// ninguno, la propia shell.
func elegirPrimerPlano(base int, nombreBase string, hijos []hijoProc) (int, string) {
	var mejor *hijoProc
	for i := range hijos {
		h := &hijos[i]
		if hijosDeConsola[strings.ToLower(h.nombre)] {
			continue
		}
		if mejor == nil || h.inicio >= mejor.inicio {
			mejor = h
		}
	}
	if mejor == nil {
		return base, nombreBase
	}
	return mejor.pid, mejor.nombre
}
