//go:build !linux && !darwin

package sensor

import "os"

// EcoActivo no se sabe averiguar en este sistema: el daemon no contesta la
// consulta 7501 (falla en silencio).
func EcoActivo(*os.File) (activo, ok bool) { return false, false }
