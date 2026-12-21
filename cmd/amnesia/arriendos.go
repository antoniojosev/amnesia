package main

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/antoniojosev/amnesia/internal/adapters/puertos"
	puertosentorno "github.com/antoniojosev/amnesia/internal/entorno/puertos"
)

// arriendosTarjetas expone las reservas por tarjeta (el puerto que Trabajar da
// a cada tarjeta) al reservador y al proxy de los entornos: ese puerto es del
// entorno de la tarjeta, y su slug es el id de la tarjeta en minúsculas
// (NUB-144 → nub-144.localhost). El proxy consulta en cada petición, así que
// la lectura de SQLite se guarda unos segundos.
type arriendosTarjetas struct {
	listar func(context.Context) ([]puertos.Lease, error)

	mu    sync.Mutex
	hasta time.Time
	porID map[string]int    // slug → puerto
	wsDe  map[string]string // slug → workspace de la reserva
	ambig map[string]bool   // slugs de más de una tarjeta (solo difieren en mayúsculas)
	todos map[int]bool
}

const vigenciaArriendos = 2 * time.Second

func (a *arriendosTarjetas) leer(ctx context.Context, forzar bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !forzar && time.Now().Before(a.hasta) {
		return
	}
	ls, err := a.listar(ctx)
	if err != nil {
		return // se queda con lo último que se leyó
	}
	a.porID = make(map[string]int, len(ls))
	a.wsDe = make(map[string]string, len(ls))
	a.ambig = map[string]bool{}
	a.todos = make(map[int]bool, len(ls))
	for _, l := range ls {
		slug := strings.ToLower(l.Tarjeta)
		if _, hay := a.porID[slug]; hay {
			a.ambig[slug] = true
		}
		a.porID[slug] = l.Puerto
		a.wsDe[slug] = l.Workspace
		a.todos[l.Puerto] = true
	}
	a.hasta = time.Now().Add(vigenciaArriendos)
}

// Destino da el puerto reservado de la tarjeta con ese slug. Si dos tarjetas
// comparten slug (ids que solo difieren en mayúsculas) no hay destino: es
// preferible un 404 a mandar a la persona a la app de otra tarjeta.
func (a *arriendosTarjetas) Destino(slug string) (int, bool) {
	a.leer(context.Background(), false)
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.ambig[slug] {
		return 0, false
	}
	p, ok := a.porID[slug]
	return p, ok
}

// Arrendatario dice de qué workspace es la reserva de la tarjeta con ese slug.
// Lee siempre de la base (lo usa Reservar, que no puede decidir con datos
// viejos). Si dos tarjetas comparten slug devuelve ok con workspace "": no es de
// un workspace concreto y ningún entorno puede quedarse con ese nombre.
func (a *arriendosTarjetas) Arrendatario(ctx context.Context, slug string) (string, bool) {
	a.leer(ctx, true)
	a.mu.Lock()
	defer a.mu.Unlock()
	if _, ok := a.porID[slug]; !ok {
		return "", false
	}
	if a.ambig[slug] {
		return "", true
	}
	return a.wsDe[slug], true
}

// Pertenece dice si puerto es el reservado de la tarjeta con ese slug.
func (a *arriendosTarjetas) Pertenece(slug string, puerto int) bool {
	p, ok := a.Destino(slug)
	return ok && p == puerto
}

// Puertos lista todos los puertos reservados por tarjeta. Lee siempre de la
// base: reservar con datos viejos podría repetir un puerto recién prometido.
func (a *arriendosTarjetas) Puertos(ctx context.Context) []int {
	a.leer(ctx, true)
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]int, 0, len(a.todos))
	for p := range a.todos {
		out = append(out, p)
	}
	return out
}

// enlazarReservadores une el reservador de los entornos con el de las tarjetas
// para que nunca entreguen el mismo puerto: cada uno excluye lo reservado por el
// otro y los dos comparten una exclusión mutua, de modo que ninguno elige
// mientras el otro tiene un puerto elegido y sin confirmar.
func enlazarReservadores(reservas *puertos.Reservas, cfg puertosentorno.Config) *puertosentorno.Propio {
	var mu sync.Mutex
	cfg.Exclusion = &mu
	reservas.Exclusion = &mu
	propios := puertosentorno.Nuevo(cfg)
	reservas.Excluidos = propios.Todos
	return propios
}
