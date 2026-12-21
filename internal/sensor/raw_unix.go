//go:build linux || darwin

package sensor

import (
	"os"
	"syscall"
	"unsafe"
)

// ponerRaw pasa la terminal f a modo crudo sin eco (para leer la respuesta byte a
// byte sin que la línea se imprima ni espere un salto) y devuelve la función que
// deja los atributos como estaban. ok=false si f no es una terminal.
func ponerRaw(f *os.File) (restaurar func(), ok bool) {
	rc, err := f.SyscallConn()
	if err != nil {
		return nil, false
	}
	var previo syscall.Termios
	var errno syscall.Errno
	if err := rc.Control(func(fd uintptr) {
		_, _, errno = syscall.Syscall(syscall.SYS_IOCTL, fd, ioctlLeerTermios, uintptr(unsafe.Pointer(&previo)))
	}); err != nil || errno != 0 {
		return nil, false
	}
	t := previo
	t.Iflag &^= syscall.IGNBRK | syscall.BRKINT | syscall.PARMRK | syscall.ISTRIP | syscall.INLCR | syscall.IGNCR | syscall.ICRNL | syscall.IXON
	t.Lflag &^= syscall.ECHO | syscall.ECHONL | syscall.ICANON | syscall.ISIG | syscall.IEXTEN
	t.Cc[syscall.VMIN], t.Cc[syscall.VTIME] = 1, 0
	aplicar := func(a *syscall.Termios) bool {
		var e syscall.Errno
		if err := rc.Control(func(fd uintptr) {
			_, _, e = syscall.Syscall(syscall.SYS_IOCTL, fd, ioctlAplicarTermios, uintptr(unsafe.Pointer(a)))
		}); err != nil {
			return false
		}
		return e == 0
	}
	if !aplicar(&t) {
		return nil, false
	}
	return func() { aplicar(&previo) }, true
}
