//go:build windows

package app

import (
	"os"
	"os/exec"
)

// perfilesSO busca las shells de Windows con where.exe; defecto es la ruta de la
// shell predeterminada.
func perfilesSO(defecto string) []PerfilShell {
	return perfilesWindows(dondeWindows, existeArchivo, defecto)
}

// shellPorDefecto es la shell que se abre cuando nadie elige otra: pwsh si está
// instalado, si no Windows PowerShell y, en último caso, cmd.
func shellPorDefecto() string {
	if s := entornoShell(); s != "" {
		return s
	}
	for _, n := range []string{"pwsh", "powershell"} {
		if r := dondeWindows(n); len(r) > 0 {
			return r[0]
		}
	}
	if c := os.Getenv("COMSPEC"); c != "" {
		return c
	}
	if p, err := exec.LookPath("cmd.exe"); err == nil {
		return p
	}
	return "cmd.exe"
}
