package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"time"

	"github.com/antoniojosev/amnesia/internal/agente"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/memoria"
)

// La conversación de cada sesión se guarda a partir de los hooks: el mensaje de
// la persona abre un turno (UserPromptSubmit), la respuesta final lo completa
// (Stop) y el transcript crudo se copia en cada Stop y se comprime al terminar.
// Trabajo implementa agente.Conversacion.
//
// Es secundario al trabajo del agente: un fallo se registra (sin el contenido
// de la conversación) y el hook responde igual.

var _ agente.Conversacion = (*Trabajo)(nil)

// defectosMemoria son los valores por defecto de la memoria de un workspace: los
// del bloque `memoria:` de su yaml, si está cargado.
func (t *Trabajo) defectosMemoria(nombre string) domain.ConfigMemoria {
	if ws, ok := t.WorkspacePorNombre(nombre); ok {
		return ws.ConfigMemoria()
	}
	return domain.ConfigMemoria{}
}

// memoriaConversacion devuelve el servicio de la memoria (turnos, transcripts y observaciones), o nil si
// este daemon no tiene memoria.
func (t *Trabajo) memoriaConversacion() *memoria.Servicio {
	if t.Memoria == nil {
		return nil
	}
	t.onceConv.Do(func() {
		t.conv = &memoria.Servicio{Almacenes: t.Memoria, Reloj: t.Reloj, Defectos: t.defectosMemoria, AlObservar: t.alObservar, ArchivarHilosDias: t.ArchivarHilosDias}
		if t.Svc != nil {
			t.conv.Reflejo = ReflejoHub{Svc: t.Svc}
		}
	})
	return t.conv
}

// fuenteTranscript dice dónde busca Claude Code los transcripts de la sesión.
func (t *Trabajo) fuenteTranscript(workspace, sugerida string) memoria.FuenteTranscript {
	f := memoria.FuenteTranscript{Sugerida: sugerida}
	if ws, ok := t.WorkspacePorNombre(workspace); ok {
		f.ConfigDir = ws.Identidad.ClaudeConfigDir
	}
	return f
}

func avisoMemoria(msg string, s agente.Sesion, err error) {
	slog.Default().Warn(msg, "sesion", s.ID, "workspace", s.Workspace, "err", err)
}

// AlPrompt abre el turno con el mensaje de la persona.
func (t *Trabajo) AlPrompt(s agente.Sesion, prompt string) {
	m := t.memoriaConversacion()
	if m == nil || s.Workspace == "" {
		return
	}
	if _, _, err := m.RegistrarTurno(context.Background(), s.Workspace, s.ID, prompt); err != nil {
		avisoMemoria("registrar el turno", s, err)
	}
}

// AlTocarArchivo anota el archivo que el agente va a escribir en el turno en curso
// y en los de su tarjeta (lo que la madre ve de sus hijas).
func (t *Trabajo) AlTocarArchivo(s agente.Sesion, ruta string) {
	// Para «quién toca qué» de la madre: no depende de que haya memoria.
	t.AnotarArchivoTocado(s.Tablero, s.Tarjeta, s.Worktree, ruta)
	m := t.memoriaConversacion()
	if m == nil || s.Workspace == "" {
		return
	}
	m.AnotarArchivo(s.ID, memoria.ArchivoRelativo(s.Worktree, ruta))
}

// AlResponder completa el turno y copia lo nuevo del transcript.
func (t *Trabajo) AlResponder(s agente.Sesion, respuesta, transcript string) {
	m := t.memoriaConversacion()
	if m == nil || s.Workspace == "" {
		return
	}
	ctx := context.Background()
	if _, _, err := m.CompletarTurno(ctx, s.Workspace, s.ID, respuesta); err != nil {
		avisoMemoria("completar el turno", s, err)
	}
	if _, err := m.CopiarTranscript(ctx, s.Workspace, s.ID, t.fuenteTranscript(s.Workspace, transcript)); err != nil && !errors.Is(err, memoria.ErrSinTranscript) {
		avisoMemoria("copiar el transcript", s, err)
	}
}

// AlTerminar hace la copia final del transcript y la comprime.
func (t *Trabajo) AlTerminar(s agente.Sesion, transcript string) {
	t.olvidarInicio(s.ID) // el punto de partida de los errores nuevos muere con la sesión
	t.cerrarTranscript(s, transcript)
}

// cerrarTranscript comprime el transcript en segundo plano (una sesión larga
// pesa megas y el hook de fin tiene poco tiempo). Es idempotente: llegan dos
// avisos de fin (SessionEnd y la salida del proceso) y el segundo no hace nada.
func (t *Trabajo) cerrarTranscript(s agente.Sesion, transcript string) {
	m := t.memoriaConversacion()
	if m == nil || s.Workspace == "" {
		return
	}
	t.segundoPlano.Add(1)
	go func() {
		defer t.segundoPlano.Done()
		if _, err := m.CerrarTranscript(context.Background(), s.Workspace, s.ID, t.fuenteTranscript(s.Workspace, transcript)); err != nil && !errors.Is(err, memoria.ErrSinTranscript) {
			avisoMemoria("comprimir el transcript", s, err)
		}
	}()
}

// EsperarSegundoPlano espera a que terminen las compresiones de transcripts en
// curso. El daemon lo llama al apagarse, antes de cerrar la memoria.
func (t *Trabajo) EsperarSegundoPlano() { t.segundoPlano.Wait() }

// Apagar para el trabajo del daemon en el orden que no pierde nada: termina las
// terminales y espera el aviso de salida de cada una (AlCerrarTerminal anota el
// fin de su sesión en la memoria y lanza la compresión del transcript), espera
// esas compresiones y solo entonces cierra la memoria. Cerrarla antes pierde el
// cierre de las sesiones que seguían vivas al apagar.
func (t *Trabajo) Apagar(espera time.Duration) {
	if t.Terminales != nil {
		t.Terminales.TerminarTodas(espera)
	}
	t.EsperarSegundoPlano()
	if t.Memoria != nil {
		if err := t.Memoria.Cerrar(); err != nil {
			slog.Default().Warn("cerrar la memoria", "err", err)
		}
	}
}

// ---- Lectura ----

// TurnosDeSesion devuelve la conversación guardada de una sesión.
func (t *Trabajo) TurnosDeSesion(ctx context.Context, id string) ([]domain.Turno, error) {
	if t.Memoria == nil {
		return nil, ErrSinMemoria
	}
	ws, _, err := t.buscarSesion(ctx, id)
	if err != nil {
		return nil, err
	}
	return t.memoriaConversacion().Turnos(ctx, ws.Nombre, id)
}

// TranscriptDeSesion abre la copia del transcript de una sesión, siempre como
// .jsonl (descomprimida al vuelo si ya terminó). memoria.ErrSinTranscript si
// la sesión no tiene copia.
func (t *Trabajo) TranscriptDeSesion(ctx context.Context, id string) (io.ReadCloser, error) {
	if t.Memoria == nil {
		return nil, ErrSinMemoria
	}
	ws, _, err := t.buscarSesion(ctx, id)
	if err != nil {
		return nil, err
	}
	r, err := t.memoriaConversacion().AbrirTranscript(ws.Nombre, id)
	if err != nil {
		return nil, fmt.Errorf("sesión %s: %w", id, err)
	}
	return r, nil
}

// alObservar lleva al canal de avisos lo que se anota en un hilo.
func (t *Trabajo) alObservar(o domain.Observacion) {
	if t.Avisos.activo() {
		t.Avisos.Canal.AlObservar(o)
	}
}
