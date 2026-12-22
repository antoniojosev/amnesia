//go:build windows

package diagnostico

import "golang.org/x/sys/windows"

// EspacioLibre son los bytes disponibles para este usuario en el disco de ruta.
func EspacioLibre(ruta string) (uint64, bool) {
	p, err := windows.UTF16PtrFromString(ruta)
	if err != nil {
		return 0, false
	}
	var libres, total, totalLibres uint64
	if windows.GetDiskFreeSpaceEx(p, &libres, &total, &totalLibres) != nil {
		return 0, false
	}
	return libres, true
}
