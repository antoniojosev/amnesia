package app

import (
	"github.com/antoniojosev/amnesia/internal/workspace"
)

// NivelGeneral es el general_access efectivo de un workspace: el suyo, si no el
// del host (AccesoGeneralHost, que se lee al momento), y si tampoco, full.
func (t *Trabajo) NivelGeneral(ws workspace.Workspace) string {
	if ws.AccesoGeneral != "" {
		return ws.AccesoGeneral
	}
	if t.AccesoGeneralHost != nil {
		if v := t.AccesoGeneralHost(); workspace.ValidarAccesoGeneral(v) == nil && v != "" {
			return v
		}
	}
	return workspace.AccesoTotal
}

// NivelDeWorkspace da el nivel del workspace nombre (ok=false si no existe aquí).
func (t *Trabajo) NivelDeWorkspace(nombre string) (string, bool) {
	ws, ok := t.WorkspacePorNombre(nombre)
	if !ok {
		return "", false
	}
	return t.NivelGeneral(ws), true
}

// NivelDeTablero da el nivel y el nombre del workspace dueño del tablero.
func (t *Trabajo) NivelDeTablero(tablero string) (nivel, ws string, ok bool) {
	w, ok := t.Workspace(tablero)
	if !ok {
		return "", "", false
	}
	return t.NivelGeneral(w), w.Nombre, true
}
