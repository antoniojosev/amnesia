//go:build !unix

package nivel

import "os/exec"

// aislar en sistemas sin grupos de procesos POSIX: al vencer el plazo solo se
// mata el proceso del verbo.
func aislar(*exec.Cmd) {}
