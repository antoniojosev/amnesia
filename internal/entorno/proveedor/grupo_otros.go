//go:build !unix

package proveedor

import "os/exec"

// aislar en sistemas sin grupos de procesos POSIX: al vencer el plazo solo se
// mata el proceso del proveedor.
func aislar(*exec.Cmd) {}

// matarGrupo no hace nada sin grupos de procesos POSIX.
func matarGrupo(*exec.Cmd) {}
