//go:build darwin

package sensor

import "syscall"

const (
	ioctlLeerTermios    = syscall.TIOCGETA
	ioctlAplicarTermios = syscall.TIOCSETA
)
