//go:build darwin

package sensor

import (
	"os"
	"syscall"
	"unsafe"
)

// EcoActivo dice si la PTY tiene el eco (ECHO) encendido, leyendo los atributos
// de terminal desde el lado maestro. ok=false si no se pudo averiguar.
func EcoActivo(f *os.File) (activo, ok bool) {
	rc, err := f.SyscallConn()
	if err != nil {
		return false, false
	}
	var t syscall.Termios
	var errno syscall.Errno
	if err := rc.Control(func(fd uintptr) {
		_, _, errno = syscall.Syscall(syscall.SYS_IOCTL, fd, syscall.TIOCGETA, uintptr(unsafe.Pointer(&t)))
	}); err != nil || errno != 0 {
		return false, false
	}
	return t.Lflag&syscall.ECHO != 0, true
}
