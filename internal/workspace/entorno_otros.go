//go:build !windows

package workspace

// envMinimoSO son las variables que, además de las comunes, hereda una terminal
// en este sistema: ninguna.
func envMinimoSO() []string { return nil }
