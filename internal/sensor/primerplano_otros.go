//go:build !linux && !windows

package sensor

import "os"

// GrupoPrimerPlano no está disponible fuera de Linux y Windows (depende de /proc): falla en
// silencio y el estado queda sin comando en primer plano.
func GrupoPrimerPlano(*os.File) (pgid int, nombre string, ok bool) { return 0, "", false }

// SoportaPrimerPlano dice si este sistema sabe averiguar el proceso en primer plano.
const SoportaPrimerPlano = false

// LineaDeComando no está disponible fuera de Linux y Windows (depende de /proc): devuelve
// vacío y quien la usa se queda con el nombre del proceso.
func LineaDeComando(int) string { return "" }

// CarpetaDeProceso no está disponible fuera de Linux (depende de /proc): devuelve vacío.
func CarpetaDeProceso(int) string { return "" }

// Proceso es un miembro de un grupo de procesos (ver la versión de Linux).
type Proceso struct {
	PID    int
	Nombre string
}

// MiembrosDelGrupo no está disponible fuera de Linux (depende de /proc): devuelve vacío.
func MiembrosDelGrupo(int) []Proceso { return nil }
