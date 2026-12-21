// Package memoria reúne los casos de uso de la memoria de un workspace que no
// son almacenamiento: registrar los turnos de una conversación a partir de los
// hooks y guardar la copia del transcript de la herramienta. Habla con
// memstore (una base por workspace) y no conoce HTTP ni terminales.
package memoria

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/antoniojosev/amnesia/internal/adapters/memstore"
	"github.com/antoniojosev/amnesia/internal/domain"
)

// Topes de lo que se guarda por turno. La conversación completa queda en el
// transcript; el turno es el resumen buscable.
const (
	MaxPrompt    = 16000 // caracteres (bytes, cortados en límite de carácter) del mensaje de la persona
	MaxRespuesta = 8000  // ídem de la respuesta final del agente
	MaxArchivos  = 50    // archivos tocados que se anotan en un turno
)

// Servicio registra turnos, transcripts y observaciones. Es seguro para uso concurrente.
type Servicio struct {
	Almacenes *memstore.Almacenes
	Reloj     func() time.Time // nil = time.Now
	// Reflejo copia al hub las observaciones que cuelgan de una tarjeta (nil = no se refleja).
	Reflejo Reflejo
	// Defectos da los valores por defecto de la configuración de memoria de un
	// workspace (los de su yaml); nil = solo los defectos de amnesia. Lo guardado
	// con GuardarConfig manda sobre ellos.
	Defectos func(workspace string) domain.ConfigMemoria
	// AlObservar se llama con cada observación ya guardada (nil = nada): el canal
	// de avisos lleva así lo que se anota en un hilo a las demás sesiones del hilo.
	// Debe ser rápido y no puede fallar.
	AlObservar func(domain.Observacion)
	// PlazoSugerencia acota la sugerencia por mensaje (0 = PlazoSugerencia, 50 ms).
	PlazoSugerencia time.Duration
	// ArchivarHilosDias son los días sin actividad desde los que un hilo abierto
	// se archiva (0 = domain.ArchivarHiloDias, 14).
	ArchivarHilosDias int

	// trasAnotarEnviadas es un punto de enganche solo para pruebas: se llama justo
	// después de anotar lo enviado, para provocar un plazo vencido en ese instante.
	trasAnotarEnviadas func()

	muHilos   sync.Mutex // serializa el alta de hilos (el nombre no se repite entre los abiertos)
	muImport  sync.Mutex // un import de engram a la vez
	mu        sync.Mutex
	bloqueos  map[string]*sync.Mutex // por sesión: serializa turnos y copias de transcript
	pendiente map[string][]string    // sesión → archivos tocados en el turno en curso
}

func (s *Servicio) ahora() time.Time {
	if s.Reloj != nil {
		return s.Reloj()
	}
	return time.Now()
}

// bloquear toma el candado de la sesión y devuelve la función que lo suelta.
func (s *Servicio) bloquear(sesion string) func() {
	s.mu.Lock()
	if s.bloqueos == nil {
		s.bloqueos = map[string]*sync.Mutex{}
	}
	m, ok := s.bloqueos[sesion]
	if !ok {
		m = &sync.Mutex{}
		s.bloqueos[sesion] = m
	}
	s.mu.Unlock()
	m.Lock()
	return m.Unlock
}

// RegistrarTurno abre el turno siguiente de la sesión con lo que escribió la
// persona (hook UserPromptSubmit). Un mensaje vacío no abre turno: devuelve ok
// false. Los archivos anotados del turno anterior se descartan.
func (s *Servicio) RegistrarTurno(ctx context.Context, workspace, sesion, prompt string) (t domain.Turno, ok bool, err error) {
	prompt = strings.TrimSpace(prompt)
	if prompt == "" {
		return domain.Turno{}, false, nil
	}
	mem, err := s.Almacenes.De(workspace)
	if err != nil {
		return domain.Turno{}, false, err
	}
	defer s.bloquear(sesion)()
	ultimo, hay, err := mem.UltimoTurno(ctx, sesion)
	if err != nil {
		return domain.Turno{}, false, err
	}
	n := 1
	if hay {
		n = ultimo.N + 1
	}
	t = domain.Turno{Sesion: sesion, N: n, TS: s.ahora(), Prompt: recortar(prompt, MaxPrompt)}
	if err := mem.GuardarTurno(ctx, t); err != nil {
		return domain.Turno{}, false, err
	}
	s.mu.Lock()
	delete(s.pendiente, sesion)
	s.mu.Unlock()
	if n == 1 {
		s.alPrimerMensaje(ctx, mem, workspace, sesion, prompt)
	}
	return t, true, nil
}

// AnotarArchivo recuerda que el agente tocó ruta durante el turno en curso; se
// guarda al completar el turno. Repetidos y vacíos se ignoran.
func (s *Servicio) AnotarArchivo(sesion, ruta string) {
	ruta = strings.TrimSpace(ruta)
	if ruta == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pendiente == nil {
		s.pendiente = map[string][]string{}
	}
	l := s.pendiente[sesion]
	if len(l) >= MaxArchivos {
		return
	}
	for _, x := range l {
		if x == ruta {
			return
		}
	}
	s.pendiente[sesion] = append(l, ruta)
}

// CompletarTurno añade la respuesta final del agente (hook Stop) al último turno
// de la sesión, con los archivos que tocó. Solo completa un turno que aún no
// tiene respuesta: un Stop sin mensaje nuevo (o repetido) no pisa lo guardado.
// ok es false si no había turno que completar.
func (s *Servicio) CompletarTurno(ctx context.Context, workspace, sesion, respuesta string) (t domain.Turno, ok bool, err error) {
	mem, err := s.Almacenes.De(workspace)
	if err != nil {
		return domain.Turno{}, false, err
	}
	defer s.bloquear(sesion)()
	t, hay, err := mem.UltimoTurno(ctx, sesion)
	if err != nil || !hay || t.Respuesta != "" {
		return domain.Turno{}, false, err
	}
	t.Respuesta = recortar(respuesta, MaxRespuesta)
	s.mu.Lock()
	t.Archivos = s.pendiente[sesion]
	delete(s.pendiente, sesion)
	s.mu.Unlock()
	if t.Respuesta == "" && len(t.Archivos) == 0 {
		return domain.Turno{}, false, nil
	}
	if err := mem.GuardarTurno(ctx, t); err != nil {
		return domain.Turno{}, false, err
	}
	return t, true, nil
}

// Turnos devuelve la conversación de una sesión, en orden.
func (s *Servicio) Turnos(ctx context.Context, workspace, sesion string) ([]domain.Turno, error) {
	mem, err := s.Almacenes.De(workspace)
	if err != nil {
		return nil, fmt.Errorf("turnos de %s: %w", sesion, err)
	}
	return mem.Turnos(ctx, sesion)
}

// ArchivoRelativo deja ruta relativa a dir si cae dentro de ella; si no, la
// devuelve tal cual. Sirve para anotar archivos tocados sin la ruta de la máquina.
func ArchivoRelativo(dir, ruta string) string {
	if dir == "" || !filepath.IsAbs(ruta) {
		return ruta
	}
	ruta = filepath.Clean(ruta)
	rel, err := filepath.Rel(dir, ruta)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return ruta
	}
	return rel
}

// recortar corta s a n bytes sin partir un carácter y marca el corte con «…».
func recortar(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "…"
}

// ErrSinTranscript indica que no hay transcript (ni copia ni fuente) de la sesión.
var ErrSinTranscript = errors.New("la sesión no tiene transcript guardado")
