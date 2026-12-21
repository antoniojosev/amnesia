// Package hub es el servidor de tableros: guarda el log de eventos append-only
// de cada tablero, valida cada evento contra las reglas del dominio, mantiene la
// proyección de tarjetas en memoria y reparte los eventos a los suscriptores
// desde un cursor. Es la misma pieza embebida en el daemon (hub local) y servida
// sola (hub remoto); solo cambia el transporte que la envuelve.
package hub

import (
	"bytes"
	"context"
	"sort"
	"sync"

	"github.com/antoniojosev/amnesia/internal/domain"
)

// Store persiste el log. Append recibe eventos con Seq ya asignado y debe
// guardarlos en ese orden de forma atómica.
type Store interface {
	Tableros(ctx context.Context) ([]string, error)
	Append(ctx context.Context, tablero string, evs []domain.Evento) error
	// Desde devuelve los eventos con Seq > cursor, en orden, hasta limite (0 = todos).
	Desde(ctx context.Context, tablero string, cursor uint64, limite int) ([]domain.Evento, error)
}

// MemStore es un Store en memoria para tests y para el modo efímero.
type MemStore struct {
	mu  sync.RWMutex
	log map[string][]domain.Evento
}

func NewMemStore() *MemStore { return &MemStore{log: map[string][]domain.Evento{}} }

func (m *MemStore) Tableros(context.Context) ([]string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]string, 0, len(m.log))
	for k := range m.log {
		out = append(out, k)
	}
	sort.Strings(out)
	return out, nil
}

func (m *MemStore) Append(_ context.Context, tablero string, evs []domain.Evento) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, e := range evs {
		e.Payload = bytes.Clone(e.Payload) // el log no comparte memoria con quien llama
		m.log[tablero] = append(m.log[tablero], e)
	}
	return nil
}

func (m *MemStore) Desde(_ context.Context, tablero string, cursor uint64, limite int) ([]domain.Evento, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []domain.Evento
	for _, e := range m.log[tablero] {
		if e.Seq > cursor {
			e.Payload = bytes.Clone(e.Payload)
			out = append(out, e)
			if limite > 0 && len(out) == limite {
				break
			}
		}
	}
	return out, nil
}
