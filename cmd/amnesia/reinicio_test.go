package main

import (
	"context"
	"testing"
)

// Pedir el reinicio cancela el contexto de serve y queda marcado para reejecutar.
func TestReinicioCancelaYQuedaPedido(t *testing.T) {
	r := &reinicioDaemon{}
	if r.Pedido() {
		t.Fatal("recién creado no hay reinicio pedido")
	}
	r.Pedir() // sin armar no rompe
	ctx, cancel := context.WithCancel(context.Background())
	r = &reinicioDaemon{}
	r.Armar(cancel)
	r.Pedir()
	if ctx.Err() == nil || !r.Pedido() {
		t.Fatalf("ctx=%v pedido=%v", ctx.Err(), r.Pedido())
	}
}
