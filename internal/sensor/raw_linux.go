//go:build linux

package sensor

import "syscall"

const (
	ioctlLeerTermios    = syscall.TCGETS
	ioctlAplicarTermios = syscall.TCSETS
)
