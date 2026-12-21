package main

import (
	"context"
	"sync"
)

// reinicioDaemon es la petición de reiniciar el daemon desde la interfaz: cancela
// el contexto de serve y, cuando servir termina limpio, serve vuelve a arrancar
// el mismo binario con los mismos argumentos (reejecutar, por plataforma).
type reinicioDaemon struct {
	mu     sync.Mutex
	pedido bool
	cancel context.CancelFunc
}

var reinicio = &reinicioDaemon{}

// Armar fija qué cancelar al pedir el reinicio (el contexto de serve).
func (r *reinicioDaemon) Armar(cancel context.CancelFunc) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.cancel = cancel
}

// Pedir marca el reinicio y para el daemon.
func (r *reinicioDaemon) Pedir() {
	r.mu.Lock()
	r.pedido = true
	c := r.cancel
	r.mu.Unlock()
	if c != nil {
		c()
	}
}

// Pedido dice si el daemon se paró para reiniciarse.
func (r *reinicioDaemon) Pedido() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.pedido
}
