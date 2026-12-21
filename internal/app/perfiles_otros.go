//go:build !windows

package app

import "path/filepath"

// perfilesSO lee /etc/shells; defecto es la ruta de la shell predeterminada.
func perfilesSO(defecto string) []PerfilShell {
	return perfilesDe("/etc/shells", filepath.Base(defecto))
}

// shellPorDefecto es $SHELL, o bash si no hay.
func shellPorDefecto() string {
	if s := entornoShell(); s != "" {
		return s
	}
	return "bash"
}
