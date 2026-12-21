package app

import (
	"context"
	"encoding/json"
	"time"

	"github.com/antoniojosev/amnesia/internal/agente"
	"github.com/antoniojosev/amnesia/internal/canal"
	"github.com/antoniojosev/amnesia/internal/domain"
)

// Registro de uso del contexto: qué bloques (entorno, terminales, relevo,
// memoria) se le entregaron a cada sesión y cuáles usó. Este archivo conecta los
// puntos donde el daemon entrega contexto y donde el agente lo usa con
// canal.Registro; no cambia lo que recibe el agente, solo lo anota.

// registro devuelve el registro de uso del contexto, o nil si este daemon no
// tiene memoria (un *canal.Registro nil no hace nada).
func (t *Trabajo) registro() *canal.Registro {
	if t == nil {
		return nil
	}
	t.onceUso.Do(func() {
		if t.Uso == nil && t.Memoria != nil {
			t.Uso = &canal.Registro{Memoria: t.Memoria, Reloj: t.Reloj}
		}
	})
	return t.Uso
}

// workspaceDeSesion es el workspace de una sesión que lanzó amnesia ("" si no se
// sabe).
func (t *Trabajo) workspaceDeSesion(s agente.Sesion) string {
	if s.Workspace != "" {
		return s.Workspace
	}
	if s.Tablero != "" {
		if ws, ok := t.Workspace(s.Tablero); ok {
			return ws.Nombre
		}
	}
	return ""
}

// registrarEntrega anota que a la sesión se le entregó ese bloque. Nunca falla.
func (t *Trabajo) registrarEntrega(s agente.Sesion, b canal.Bloque, tokens int) {
	if r := t.registro(); r != nil {
		r.Entrega(t.workspaceDeSesion(s), s.ID, b, tokens)
	}
}

// registrarUso anota que la sesión usó ese bloque de esa forma. Nunca falla.
func (t *Trabajo) registrarUso(s agente.Sesion, b canal.Bloque, por domain.UsoBloque) {
	if r := t.registro(); r != nil {
		r.Uso(t.workspaceDeSesion(s), s.ID, b, por)
	}
}

// AlUsarHerramienta anota el uso de un bloque cuando el agente llama a la
// herramienta de su detalle (env_status, mem_search…) o abre su archivo (el
// anexo de un relevo con Read). Es el PreToolUse de la sesión. Implementa
// agente.UsoContexto.
func (t *Trabajo) AlUsarHerramienta(s agente.Sesion, herramienta string, entrada json.RawMessage) {
	if b, ok := canal.BloqueDeHerramienta(herramienta); ok {
		t.registrarUso(s, b, domain.UsoHerramienta)
		return
	}
	if herramienta != "Read" {
		return
	}
	var e struct {
		FilePath string `json:"file_path"`
	}
	if json.Unmarshal(entrada, &e) != nil {
		return
	}
	if b, ok := canal.BloqueDeArchivo(e.FilePath); ok {
		t.registrarUso(s, b, domain.UsoArchivo)
	}
}

var _ agente.UsoContexto = (*Trabajo)(nil)

// UsoDeContexto cuenta, por bloque, lo que se entregó y lo que se usó en un
// workspace desde ese instante (cero = desde siempre, hasta donde llega la
// retención del registro).
func (t *Trabajo) UsoDeContexto(ctx context.Context, workspaceNombre string, desde time.Time) (canal.ResumenUso, error) {
	ws, ok := t.WorkspacePorNombre(workspaceNombre)
	if !ok {
		return canal.ResumenUso{}, ErrWorkspaceDesconocido
	}
	r := t.registro()
	if r == nil {
		return canal.ResumenUso{}, ErrSinMemoria
	}
	return r.Resumen(ctx, ws.Nombre, desde)
}
