//go:build linux

package sensor

import (
	"os"
	"strconv"
	"strings"
	"syscall"
	"unsafe"
)

// GrupoPrimerPlano devuelve el grupo de procesos en primer plano de la PTY (TIOCGPGRP
// sobre el lado maestro) y el nombre del proceso líder de ese grupo (/proc/<pgid>/comm).
// ok=false si no se pudo averiguar.
func GrupoPrimerPlano(f *os.File) (pgid int, nombre string, ok bool) {
	rc, err := f.SyscallConn()
	if err != nil {
		return 0, "", false
	}
	var g int32
	var errno syscall.Errno
	// Control no cambia el modo bloqueante del descriptor (Fd sí lo haría).
	if err := rc.Control(func(fd uintptr) {
		_, _, errno = syscall.Syscall(syscall.SYS_IOCTL, fd, syscall.TIOCGPGRP, uintptr(unsafe.Pointer(&g)))
	}); err != nil || errno != 0 || g <= 0 {
		return 0, "", false
	}
	b, err := os.ReadFile("/proc/" + strconv.Itoa(int(g)) + "/comm")
	if err != nil {
		return int(g), "", true
	}
	return int(g), strings.TrimSpace(string(b)), true
}

// Proceso es un miembro de un grupo de procesos: su pid y su nombre (/proc/<pid>/comm).
type Proceso struct {
	PID    int
	Nombre string
}

// maxProcesosGrupo acota cuántos miembros de un grupo se devuelven.
const maxProcesosGrupo = 256

// MiembrosDelGrupo devuelve los procesos del grupo pgid. Recorre /proc una vez y solo
// mira el campo «grupo» de /proc/<pid>/stat, sin seguir el árbol de padres: así no
// alcanza a un servidor de tmux ni a nada que viva en otra sesión. Vacío si /proc no se
// puede leer.
func MiembrosDelGrupo(pgid int) []Proceso {
	if pgid <= 0 {
		return nil
	}
	ents, err := os.ReadDir("/proc")
	if err != nil {
		return nil
	}
	var out []Proceso
	for _, e := range ents {
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid <= 0 {
			continue
		}
		b, err := os.ReadFile("/proc/" + e.Name() + "/stat")
		if err != nil {
			continue
		}
		// pid (comm) estado ppid pgrp …; comm puede llevar espacios y paréntesis.
		s := string(b)
		i, j := strings.IndexByte(s, '('), strings.LastIndexByte(s, ')')
		if i < 0 || j < i {
			continue
		}
		resto := strings.Fields(s[j+1:])
		if len(resto) < 3 {
			continue
		}
		if g, err := strconv.Atoi(resto[2]); err != nil || g != pgid {
			continue
		}
		out = append(out, Proceso{PID: pid, Nombre: s[i+1 : j]})
		if len(out) >= maxProcesosGrupo {
			break
		}
	}
	return out
}

// SoportaPrimerPlano dice si este sistema sabe averiguar el proceso en primer plano.
const SoportaPrimerPlano = true

// maxLineaComando acota la línea de comando que se lee de /proc.
const maxLineaComando = 512

// LineaDeComando devuelve la línea de comando del proceso pid (/proc/<pid>/cmdline,
// con los argumentos separados por espacios), que para el líder de un grupo en
// primer plano es lo que la persona escribió: «make test». Vacía si no se puede
// leer. Puede llevar secretos (un token en un argumento): quien la expone la pasa
// por Tachar.
func LineaDeComando(pid int) string {
	if pid <= 0 {
		return ""
	}
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/cmdline")
	if err != nil || len(b) == 0 {
		return ""
	}
	if len(b) > maxLineaComando {
		b = b[:maxLineaComando]
	}
	return strings.TrimSpace(strings.ReplaceAll(strings.TrimRight(string(b), "\x00"), "\x00", " "))
}

// CarpetaDeProceso devuelve la carpeta actual del proceso pid (/proc/<pid>/cwd), o
// vacío si no se puede leer.
func CarpetaDeProceso(pid int) string {
	if pid <= 0 {
		return ""
	}
	d, err := os.Readlink("/proc/" + strconv.Itoa(pid) + "/cwd")
	if err != nil {
		return ""
	}
	return d
}
