// Package agente sigue el estado vivo de las sesiones de agente que lanza el
// daemon y recibe sus hooks. El estado del agente es local al host: cambia cada
// pocos segundos y no viaja por el hub (allí solo van sesion.iniciada/terminada).
package agente

import (
	"crypto/rand"
	"fmt"
	"sort"
	"sync"
	"time"
)

// Estado del agente dentro de una tarjeta.
type Estado string

const (
	Preparando Estado = "preparando"
	Trabajando Estado = "trabajando"
	TeNecesita Estado = "te-necesita"
	Idle       Estado = "idle"
	Fallo      Estado = "falló"
	Terminada  Estado = "terminada"
)

// Qué pide el agente cuando el estado es TeNecesita (Sesion.Necesita).
const (
	NecesitaPregunta    = "pregunta"
	NecesitaPermiso     = "permiso"
	NecesitaAprobacion  = "aprobacion"
	NecesitaCierreFallo = "cierre-fallo"
)

// Sesion es lo que el daemon sabe de una sesión lanzada por él.
type Sesion struct {
	ID       string `json:"id"`
	Agente   string `json:"agente"`
	Tablero  string `json:"tablero"`
	Tarjeta  string `json:"tarjeta"`
	Terminal string `json:"terminal"`
	Worktree string `json:"worktree"`
	// Workspace, Repo e Hilo ubican la sesión cuando no cuelga de una tarjeta
	// (Tablero y Tarjeta vacíos): la Mesa lista sesiones, con o sin tarjeta.
	Workspace string `json:"workspace,omitempty"`
	// Persona es por quién actúa el daemon que lanzó la sesión; junto con el workspace
	// decide qué terminales puede ver el agente.
	Persona string `json:"persona,omitempty"`
	Repo    string `json:"repo,omitempty"`
	Hilo    string `json:"hilo,omitempty"`
	// HiloClave es la clave legible del hilo («NUB-H12»), para las alertas de la
	// interfaz (permiso, pregunta). Vacía sin hilo o si no se pudo saber.
	HiloClave string    `json:"hilo_clave,omitempty"`
	Estado    Estado    `json:"estado"`
	Desde     time.Time `json:"desde"`
	Motivo    string    `json:"motivo,omitempty"`   // qué pide cuando te necesita
	Necesita  string    `json:"necesita,omitempty"` // pregunta | permiso | aprobacion | cierre-fallo, solo en te-necesita
	SpecVista int       `json:"spec_vista"`         // versión de spec que el agente ya recibió
	UltimoMsg string    `json:"ultimo_mensaje,omitempty"`
	Tocado    bool      `json:"tocado"` // usó herramientas de escritura (para encolar cierre en F1)
}

// Cambio se emite a los suscriptores en cada transición.
type Cambio struct {
	Sesion Sesion `json:"sesion"`
	Antes  Estado `json:"antes"`
}

// Registro guarda las sesiones del host en memoria.
type Registro struct {
	// ClaveHilo da la clave legible del hilo de una sesión (nil = sin claves). Se
	// llama sin el candado del registro tomado: puede leer la memoria.
	ClaveHilo func(workspace, hilo string) string

	mu       sync.Mutex
	sesiones map[string]*Sesion
	subs     map[chan Cambio]struct{}
	reloj    func() time.Time
}

func NuevoRegistro() *Registro {
	return &Registro{sesiones: map[string]*Sesion{}, subs: map[chan Cambio]struct{}{}, reloj: time.Now}
}

// NuevoID genera un UUID v4 para --session-id.
func NuevoID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// Registrar da de alta una sesión en estado preparando (o la reemplaza al retomar).
func (r *Registro) Registrar(s Sesion) {
	s.HiloClave = r.claveHilo(s.Workspace, s.Hilo)
	r.mu.Lock()
	defer r.mu.Unlock()
	s.Estado, s.Desde = Preparando, r.reloj()
	r.sesiones[s.ID] = &s
	r.emitir(Cambio{Sesion: s})
}

// Obtener devuelve una copia de la sesión.
func (r *Registro) Obtener(id string) (Sesion, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s, ok := r.sesiones[id]
	if !ok {
		return Sesion{}, false
	}
	return *s, true
}

// PorTarjeta devuelve la última sesión registrada de una tarjeta.
func (r *Registro) PorTarjeta(tablero, tarjeta string) (Sesion, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var mejor *Sesion
	for _, s := range r.sesiones {
		if s.Tablero == tablero && s.Tarjeta == tarjeta && (mejor == nil || s.Desde.After(mejor.Desde)) {
			mejor = s
		}
	}
	if mejor == nil {
		return Sesion{}, false
	}
	return *mejor, true
}

// Listar devuelve todas las sesiones, las que te necesitan primero.
func (r *Registro) Listar() []Sesion {
	r.mu.Lock()
	out := make([]Sesion, 0, len(r.sesiones))
	for _, s := range r.sesiones {
		out = append(out, *s)
	}
	r.mu.Unlock()
	orden := map[Estado]int{TeNecesita: 0, Fallo: 1, Trabajando: 2, Preparando: 3, Idle: 4, Terminada: 5}
	sort.Slice(out, func(i, j int) bool {
		if orden[out[i].Estado] != orden[out[j].Estado] {
			return orden[out[i].Estado] < orden[out[j].Estado]
		}
		return out[i].Desde.Before(out[j].Desde)
	})
	return out
}

// Actualizar aplica f a la sesión y emite el cambio si el estado varió.
func (r *Registro) Actualizar(id string, f func(*Sesion)) (Sesion, bool) {
	r.mu.Lock()
	s, ok := r.sesiones[id]
	if !ok {
		r.mu.Unlock()
		return Sesion{}, false
	}
	antes, hiloAntes := s.Estado, s.Hilo
	f(s)
	cambioHilo := s.Hilo != hiloAntes
	if cambioHilo {
		s.HiloClave = ""
	}
	if s.Estado != antes {
		s.Desde = r.reloj()
		if s.Estado != TeNecesita {
			s.Motivo, s.Necesita = "", ""
		}
		r.emitir(Cambio{Sesion: *s, Antes: antes})
	} else if cambioHilo && s.Hilo == "" {
		r.emitir(Cambio{Sesion: *s, Antes: antes})
	}
	copia := *s
	r.mu.Unlock()
	if !cambioHilo || copia.Hilo == "" {
		return copia, true
	}
	// La clave del hilo nuevo se busca sin el candado (lee la memoria) y se pone si
	// el hilo no volvió a cambiar entre tanto.
	clave := r.claveHilo(copia.Workspace, copia.Hilo)
	r.mu.Lock()
	defer r.mu.Unlock()
	if cur, ok := r.sesiones[id]; ok && cur.Hilo == copia.Hilo {
		cur.HiloClave = clave
		copia = *cur
		r.emitir(Cambio{Sesion: copia, Antes: copia.Estado})
	}
	return copia, true
}

func (r *Registro) claveHilo(workspace, hilo string) string {
	if hilo == "" || r.ClaveHilo == nil {
		return ""
	}
	return r.ClaveHilo(workspace, hilo)
}

// Suscribir recibe los cambios. Un suscriptor que no lee pierde cambios (no
// bloquea los hooks); la UI se resincroniza con Listar al reconectar.
func (r *Registro) Suscribir() (<-chan Cambio, func()) {
	ch := make(chan Cambio, 64)
	r.mu.Lock()
	r.subs[ch] = struct{}{}
	r.mu.Unlock()
	return ch, func() {
		r.mu.Lock()
		if _, ok := r.subs[ch]; ok {
			delete(r.subs, ch)
			close(ch)
		}
		r.mu.Unlock()
	}
}

func (r *Registro) emitir(c Cambio) { // requiere r.mu
	for ch := range r.subs {
		select {
		case ch <- c:
		default:
		}
	}
}
