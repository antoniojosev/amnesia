package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/adapters/puertos"
	puertosentorno "github.com/antoniojosev/amnesia/internal/entorno/puertos"
)

func TestArriendosTarjetas(t *testing.T) {
	llamadas := 0
	ls := []puertos.Lease{{Puerto: 4701, Workspace: "nub", Tarjeta: "NUB-144"}, {Puerto: 4702, Workspace: "nub", Tarjeta: "NUB-145"}}
	a := &arriendosTarjetas{listar: func(context.Context) ([]puertos.Lease, error) { llamadas++; return ls, nil }}

	if p, ok := a.Destino("nub-144"); !ok || p != 4701 {
		t.Fatalf("destino: %d %v", p, ok)
	}
	if _, ok := a.Destino("nub-999"); ok {
		t.Fatal("una tarjeta sin reserva no tiene destino")
	}
	if !a.Pertenece("nub-145", 4702) || a.Pertenece("nub-145", 4701) {
		t.Fatal("Pertenece compara el slug con su propio puerto")
	}
	if llamadas != 1 {
		t.Fatalf("las consultas del proxy comparten la lectura: %d", llamadas)
	}
	// Reservar lee siempre de la base para no repetir un puerto recién prometido.
	ls = append(ls, puertos.Lease{Puerto: 4703, Tarjeta: "NUB-146"})
	if ps := a.Puertos(context.Background()); len(ps) != 3 || llamadas != 2 {
		t.Fatalf("%v %d", ps, llamadas)
	}
}

// Dos tarjetas cuyo id solo difiere en mayúsculas comparten slug: sin destino
// (404) antes que mandar a la persona a la app de otra tarjeta.
func TestArriendosSlugAmbiguoNoTieneDestino(t *testing.T) {
	ls := []puertos.Lease{{Puerto: 4701, Tarjeta: "T-1"}, {Puerto: 4702, Tarjeta: "t-1"}, {Puerto: 4703, Tarjeta: "T-2"}}
	a := &arriendosTarjetas{listar: func(context.Context) ([]puertos.Lease, error) { return ls, nil }}
	if _, ok := a.Destino("t-1"); ok {
		t.Fatal("un slug de dos tarjetas no debe tener destino")
	}
	if a.Pertenece("t-1", 4701) || a.Pertenece("t-1", 4702) {
		t.Fatal("ni pertenece")
	}
	if p, ok := a.Destino("t-2"); !ok || p != 4703 {
		t.Fatalf("t-2: %d %v", p, ok)
	}
	if ps := a.Puertos(context.Background()); len(ps) != 3 {
		t.Fatalf("los puertos de ambas siguen reservados: %v", ps)
	}
}

func reservasDePrueba(t *testing.T) *puertos.Reservas {
	t.Helper()
	r, err := puertos.Abrir(filepath.Join(t.TempDir(), "puertos.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Cerrar() })
	return r
}

// rangoDePrueba busca n puertos consecutivos que se puedan abrir ahora.
func rangoDePrueba(t *testing.T, n int) (int, int) {
	t.Helper()
	for intento := 0; intento < 50; intento++ {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		base := l.Addr().(*net.TCPAddr).Port
		l.Close()
		ok := base+n < 65000
		for i := 0; i < n && ok; i++ {
			c, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(base+i)))
			if err != nil {
				ok = false
				break
			}
			c.Close()
		}
		if ok {
			return base, base + n - 1
		}
	}
	t.Skip("no hay un rango libre")
	return 0, 0
}

// La carrera que enlazarReservadores cierra: Reservas elige un puerto y aún no
// lo confirma cuando entra el reservador de los entornos; sin la exclusión
// compartida, éste no lo veía y se lo entregaba a un entorno.
func TestReservadoresNoEntreganElMismoPuertoEnLaCarrera(t *testing.T) {
	desde, hasta := rangoDePrueba(t, 8)
	reservas := reservasDePrueba(t)
	arriendos := &arriendosTarjetas{listar: reservas.Listar}
	propios := enlazarReservadores(reservas, puertosentorno.Config{
		Rangos:     func(string) (int, int, bool) { return desde, hasta, true },
		Arrendados: arriendos.Puertos,
		Pertenece:  arriendos.Pertenece,
		Libre:      func(int) bool { return true }, // lo que escucha lo ve el bind real; aquí solo importa la exclusión
	})

	// Congela a Reservas en el hueco: ya miró los excluidos y aún no inserta.
	dentro, seguir := make(chan struct{}), make(chan struct{})
	excluidos := reservas.Excluidos
	reservas.Excluidos = func() []int {
		ps := excluidos()
		close(dentro)
		<-seguir
		return ps
	}
	ctx := context.Background()
	tarjeta := make(chan int, 1)
	go func() {
		p, err := reservas.Reservar(ctx, "nub", "NUB-1", desde, hasta)
		if err != nil {
			t.Error(err)
		}
		tarjeta <- p
	}()
	<-dentro

	entorno := make(chan []int, 1)
	go func() {
		ps, err := propios.Reservar(ctx, puertosentorno.Dueño("nub", "NUB-2"), 1, 0)
		if err != nil {
			t.Error(err)
		}
		entorno <- ps
	}()
	select {
	case ps := <-entorno:
		t.Fatalf("el entorno reservó %v con la reserva de la tarjeta a medias", ps)
	case <-time.After(150 * time.Millisecond):
	}
	close(seguir)
	pt, pe := <-tarjeta, <-entorno
	if len(pe) != 1 || pt == 0 || pe[0] == pt {
		t.Fatalf("tarjeta %d y entorno %v no deben coincidir", pt, pe)
	}
}

// Muchas reservas simultáneas de los dos lados sobre el mismo rango: ningún
// puerto se entrega dos veces.
func TestReservadoresConcurrentesNuncaRepiten(t *testing.T) {
	const n = 12
	desde, hasta := rangoDePrueba(t, 2*n+4)
	reservas := reservasDePrueba(t)
	arriendos := &arriendosTarjetas{listar: reservas.Listar}
	propios := enlazarReservadores(reservas, puertosentorno.Config{
		Rangos:     func(string) (int, int, bool) { return desde, hasta, true },
		Arrendados: arriendos.Puertos,
		Pertenece:  arriendos.Pertenece,
	})
	ctx := context.Background()

	var mu sync.Mutex
	vistos := map[int]string{}
	anotar := func(p int, quien string) {
		mu.Lock()
		defer mu.Unlock()
		if otro, hay := vistos[p]; hay {
			t.Errorf("el puerto %d lo recibieron %s y %s", p, otro, quien)
		}
		vistos[p] = quien
	}
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			p, err := reservas.Reservar(ctx, "nub", fmt.Sprintf("NUB-%d", i), desde, hasta)
			if err != nil {
				t.Error(err)
				return
			}
			anotar(p, fmt.Sprintf("tarjeta %d", i))
		}()
		go func() {
			defer wg.Done()
			ps, err := propios.Reservar(ctx, puertosentorno.Dueño("nub", fmt.Sprintf("E-%d", i)), 1, 0)
			if err != nil {
				t.Error(err)
				return
			}
			anotar(ps[0], fmt.Sprintf("entorno %d", i))
		}()
	}
	wg.Wait()
	if len(vistos) != 2*n {
		t.Fatalf("se esperaban %d puertos distintos, hay %d", 2*n, len(vistos))
	}
}

// Arrendatario dice de qué workspace es la reserva de un slug y lee siempre de
// la base; un slug de dos tarjetas es ok pero sin workspace.
func TestArriendosArrendatario(t *testing.T) {
	llamadas := 0
	ls := []puertos.Lease{
		{Puerto: 4701, Workspace: "ws1", Tarjeta: "T-1"},
		{Puerto: 4702, Workspace: "ws1", Tarjeta: "A-1"},
		{Puerto: 4703, Workspace: "ws2", Tarjeta: "a-1"},
	}
	a := &arriendosTarjetas{listar: func(context.Context) ([]puertos.Lease, error) { llamadas++; return ls, nil }}
	ctx := context.Background()
	if ws, ok := a.Arrendatario(ctx, "t-1"); !ok || ws != "ws1" {
		t.Fatalf("t-1: %q %v", ws, ok)
	}
	if _, ok := a.Arrendatario(ctx, "t-9"); ok {
		t.Fatal("una tarjeta sin reserva no tiene arrendatario")
	}
	if ws, ok := a.Arrendatario(ctx, "a-1"); !ok || ws != "" {
		t.Fatalf("a-1 es ambiguo: %q %v", ws, ok)
	}
	if llamadas != 3 {
		t.Fatalf("cada consulta lee de la base: %d", llamadas)
	}
}

// El cableado real: un entorno de ws2 con el mismo slug que la tarjeta de ws1 es
// rechazado; el del propio ws1 entra.
func TestEnlazarReservadoresRechazaElSlugDeOtroWorkspace(t *testing.T) {
	reservas := reservasDePrueba(t)
	desde, hasta := rangoDePrueba(t, 10)
	ctx := context.Background()
	if _, err := reservas.Reservar(ctx, "ws1", "T-1", desde, hasta); err != nil {
		t.Fatal(err)
	}
	arriendos := &arriendosTarjetas{listar: reservas.Listar}
	propios := enlazarReservadores(reservas, puertosentorno.Config{
		Rangos:       func(string) (int, int, bool) { return desde, hasta, true },
		Arrendados:   arriendos.Puertos,
		Arrendatario: arriendos.Arrendatario,
	})
	if _, err := propios.Reservar(ctx, puertosentorno.Dueño("ws2", "T-1"), 1, 0); !errors.Is(err, puertosentorno.ErrSlugEnUso) {
		t.Fatalf("quería ErrSlugEnUso, got %v", err)
	}
	if _, err := propios.Reservar(ctx, puertosentorno.Dueño("ws1", "T-1"), 1, 0); err != nil {
		t.Fatalf("el entorno del mismo workspace debía entrar: %v", err)
	}
}
