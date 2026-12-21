package hub

import (
	"context"
	"encoding/json"
	"sync"

	"github.com/antoniojosev/amnesia/internal/domain"
)

// TamBufferSuscripcion es cuántos eventos puede tener pendientes un suscriptor
// antes de que el hub lo corte. Cortar es mejor que bloquear: el cliente
// reconecta desde su cursor y el log le da lo que falta.
const TamBufferSuscripcion = 256

// Suscripcion entrega eventos en orden. Eventos se cierra al cancelar o al
// cortar por lento; Err dice por qué.
type Suscripcion struct {
	Eventos <-chan domain.Evento
	ch      chan domain.Evento
	et      *estadoTablero
	once    sync.Once
	err     error
}

// Err devuelve el motivo de cierre (nil si lo cerró el propio cliente).
func (s *Suscripcion) Err() error { return s.err }

// Cancelar deja de recibir eventos.
func (s *Suscripcion) Cancelar() {
	s.et.mu.Lock()
	defer s.et.mu.Unlock()
	s.cerrar(nil)
}

// cerrar requiere et.mu tomado.
func (s *Suscripcion) cerrar(err error) {
	s.once.Do(func() {
		s.err = err
		delete(s.et.subs, s)
		close(s.ch)
	})
}

// Suscribir devuelve los eventos con Seq > cursor y luego los nuevos, sin huecos
// ni duplicados: el backlog se lee y la suscripción se registra bajo el mismo lock.
func (h *Hub) Suscribir(ctx context.Context, tablero string, cursor uint64) (*Suscripcion, error) {
	et, err := h.tablero(tablero)
	if err != nil {
		return nil, err
	}
	et.mu.Lock()
	defer et.mu.Unlock()

	backlog, err := h.store.Desde(ctx, tablero, cursor, 0)
	if err != nil {
		return nil, err
	}
	tam := TamBufferSuscripcion
	if len(backlog) >= tam {
		tam = len(backlog) + TamBufferSuscripcion
	}
	s := &Suscripcion{ch: make(chan domain.Evento, tam), et: et}
	s.Eventos = s.ch
	for _, ev := range backlog {
		s.ch <- ev
	}
	et.subs[s] = struct{}{}
	return s, nil
}

// repartir requiere et.mu tomado. Nunca bloquea.
func (et *estadoTablero) repartir(ev domain.Evento) {
	for s := range et.subs {
		select {
		case s.ch <- ev:
		default:
			s.cerrar(ErrSuscriptorLento)
		}
	}
}

// copiar hace una copia profunda vía JSON: la proyección es pequeña y así ningún
// lector comparte slices con el estado interno.
func copiar(t *domain.Tarjeta) domain.Tarjeta {
	b, _ := json.Marshal(t)
	var out domain.Tarjeta
	_ = json.Unmarshal(b, &out)
	return out
}
