//go:build windows

package sensor

import (
	"os"
	"strings"

	"github.com/shirou/gopsutil/v4/process"
)

// GrupoPrimerPlano no existe en Windows (ConPTY no tiene grupo de procesos en
// primer plano): quien la llame recibe ok=false. El primer plano de una terminal
// de Windows sale de PrimerPlanoPorArbol.
func GrupoPrimerPlano(*os.File) (pgid int, nombre string, ok bool) { return 0, "", false }

// SoportaPrimerPlano dice si este sistema sabe averiguar el proceso en primer plano.
const SoportaPrimerPlano = true

// maxLineaComando acota la línea de comando que se devuelve.
const maxLineaComando = 512

// LineaDeComando devuelve la línea de comando del proceso pid (API de Windows vía
// gopsutil). Vacía si no se puede leer. Puede llevar secretos: quien la expone la
// pasa por Tachar.
func LineaDeComando(pid int) string {
	if pid <= 0 {
		return ""
	}
	p, err := process.NewProcess(int32(pid))
	if err != nil {
		return ""
	}
	l, err := p.Cmdline()
	if err != nil {
		return ""
	}
	if len(l) > maxLineaComando {
		l = l[:maxLineaComando]
	}
	return strings.TrimSpace(l)
}

// CarpetaDeProceso no se resuelve en Windows todavía:
// devuelve vacío.
func CarpetaDeProceso(int) string { return "" }

// Proceso es un miembro de un grupo de procesos (ver la versión de Linux).
type Proceso struct {
	PID    int
	Nombre string
}

// MiembrosDelGrupo no existe en Windows (no hay grupos de procesos): devuelve vacío.
func MiembrosDelGrupo(int) []Proceso { return nil }
