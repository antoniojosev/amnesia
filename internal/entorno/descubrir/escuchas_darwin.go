//go:build darwin

package descubrir

import (
	"context"
	"fmt"
	"os/exec"
)

// Escuchas lee los sockets TCP en LISTEN con lsof. gopsutil sin cgo no da las
// conexiones en macOS; lsof, sin privilegios, lista los de los procesos del
// propio usuario, que son los que le interesan a una tarjeta.
func (soReal) Escuchas(ctx context.Context) ([]escucha, error) {
	lsof, err := exec.LookPath("lsof")
	if err != nil {
		return nil, fmt.Errorf("lsof no está instalado: sin él no se ven los puertos en escucha")
	}
	// Argumentos fijos: nada de lo que entra aquí viene de la persona.
	salida, err := exec.CommandContext(ctx, lsof, "-nP", "-iTCP", "-sTCP:LISTEN", "-F", "pn").Output()
	if err != nil && len(salida) == 0 {
		// lsof sale con 1 cuando no encuentra nada: eso no es un fallo.
		if ee, ok := err.(*exec.ExitError); ok && ee.ExitCode() == 1 {
			return nil, nil
		}
		return nil, fmt.Errorf("lsof: %w", err)
	}
	return parsearLsof(string(salida)), nil
}
