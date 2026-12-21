//go:build !windows

package config

import (
	"os"
	"path/filepath"
)

// homeEstandarSO es ~/.amnesia.
func homeEstandarSO() string {
	u, err := os.UserHomeDir()
	if err != nil {
		return ".amnesia"
	}
	return filepath.Join(u, ".amnesia")
}
