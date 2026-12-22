//go:build !windows

package diagnostico

import "syscall"

// EspacioLibre son los bytes disponibles para este usuario en el disco de ruta.
func EspacioLibre(ruta string) (uint64, bool) {
	var st syscall.Statfs_t
	if syscall.Statfs(ruta, &st) != nil {
		return 0, false
	}
	return st.Bavail * uint64(st.Bsize), true
}
