//go:build windows

package config

import (
	"os"
	"path/filepath"
)

// homeEstandarSO es %LOCALAPPDATA%\amnesia. Si la variable falta (un servicio
// sin perfil cargado) se usa <perfil>\AppData\Local\amnesia, y en último caso un
// .amnesia relativo.
func homeEstandarSO() string {
	if l := os.Getenv("LOCALAPPDATA"); l != "" {
		return filepath.Join(l, "amnesia")
	}
	if u, err := os.UserHomeDir(); err == nil {
		return filepath.Join(u, "AppData", "Local", "amnesia")
	}
	return ".amnesia"
}
