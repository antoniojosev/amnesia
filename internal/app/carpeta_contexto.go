package app

import (
	"github.com/antoniojosev/amnesia/internal/agente"
	"github.com/antoniojosev/amnesia/internal/workspace"
)

// contextoDe resuelve lo que una sesión hereda de la carpeta de contexto del
// workspace: la carpeta (vacía si no hay, ya no existe o la tarjeta la apagó) y
// la carpeta de memoria compartida (vacía si no se comparte).
func contextoDe(ws workspace.Workspace, sinContexto bool) (carpeta, memoria string) {
	if sinContexto {
		return "", ""
	}
	return ws.CarpetaContexto(), ws.MemoriaContexto()
}

// conContexto añade a extra las variables de la carpeta de contexto.
func conContexto(extra map[string]string, carpeta string) map[string]string {
	for k, v := range agente.EnvContexto(carpeta) {
		extra[k] = v
	}
	return extra
}
