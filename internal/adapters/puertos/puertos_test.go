package puertos

import (
	"context"
	"fmt"
	"net"
	"path/filepath"
	"sync"
	"testing"
)

func abrir(t *testing.T) *Reservas {
	t.Helper()
	r, err := Abrir(filepath.Join(t.TempDir(), "puertos.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Cerrar() })
	return r
}

// rangoLibre busca n puertos consecutivos libres para no depender de la máquina.
func rangoLibre(t *testing.T, n int) int {
	t.Helper()
	for base := 42000; base < 60000; base += 100 {
		ok := true
		for p := base; p < base+n; p++ {
			if ocupado(p) {
				ok = false
				break
			}
		}
		if ok {
			return base
		}
	}
	t.Skip("sin rango libre")
	return 0
}

func TestReservarIdempotenteYLiberar(t *testing.T) {
	r := abrir(t)
	ctx := context.Background()
	b := rangoLibre(t, 5)
	p1, err := r.Reservar(ctx, "personal", "PER-1", b, b+4)
	if err != nil || p1 != b {
		t.Fatalf("p1=%d err=%v", p1, err)
	}
	if p, _ := r.Reservar(ctx, "personal", "PER-1", b, b+4); p != p1 {
		t.Fatalf("no idempotente: %d", p)
	}
	p2, _ := r.Reservar(ctx, "personal", "PER-2", b, b+4)
	if p2 != b+1 {
		t.Fatalf("p2=%d", p2)
	}
	l, _ := r.Listar(ctx)
	if len(l) != 2 {
		t.Fatalf("lista=%v", l)
	}
	if err := r.Liberar(ctx, "PER-1"); err != nil {
		t.Fatal(err)
	}
	if p, _ := r.Reservar(ctx, "personal", "PER-3", b, b+4); p != b {
		t.Fatalf("debería reutilizar el liberado: %d", p)
	}
}

func TestSaltaPuertoOcupado(t *testing.T) {
	r := abrir(t)
	b := rangoLibre(t, 3)
	l, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", b))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	p, err := r.Reservar(context.Background(), "w", "T-1", b, b+2)
	if err != nil || p != b+1 {
		t.Fatalf("p=%d err=%v", p, err)
	}
}

func TestRangoAgotado(t *testing.T) {
	r := abrir(t)
	b := rangoLibre(t, 1)
	ctx := context.Background()
	if _, err := r.Reservar(ctx, "w", "A", b, b); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reservar(ctx, "w", "B", b, b); err != ErrSinPuertos {
		t.Fatalf("err=%v", err)
	}
}

func TestRangoInvalido(t *testing.T) {
	if _, err := abrir(t).Reservar(context.Background(), "w", "A", 10, 5); err == nil {
		t.Fatal("esperaba error")
	}
}

func TestConcurrenciaSinDuplicados(t *testing.T) {
	r := abrir(t)
	b := rangoLibre(t, 20)
	const n = 20
	var wg sync.WaitGroup
	res := make([]int, n)
	errs := make([]error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res[i], errs[i] = r.Reservar(context.Background(), "w", fmt.Sprintf("T-%d", i), b, b+n-1)
		}()
	}
	wg.Wait()
	vistos := map[int]bool{}
	for i := range res {
		if errs[i] != nil {
			t.Fatalf("%d: %v", i, errs[i])
		}
		if vistos[res[i]] {
			t.Fatalf("puerto duplicado %d", res[i])
		}
		vistos[res[i]] = true
	}
}

func TestReservarRespetaExcluidos(t *testing.T) {
	r, err := Abrir(filepath.Join(t.TempDir(), "p.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer r.Cerrar()
	r.escuchando = func(int) bool { return false }
	r.Excluidos = func() []int { return []int{4700, 4701} }
	p, err := r.Reservar(context.Background(), "ws", "T-1", 4700, 4710)
	if err != nil || p != 4702 {
		t.Fatalf("lo que un entorno ya reservó no se da a una tarjeta: %d %v", p, err)
	}
}

// En macOS/BSD el bind a 127.0.0.1 funciona aunque otro proceso escuche en
// 0.0.0.0 (SO_REUSEADDR): sin la comprobación por conexión, un servidor en «*»
// no se detectaba y la tarjeta recibía su puerto. El caso de bind se simula
// (en Linux el bind sí lo delata); la conexión se prueba con un servidor real.
func TestOcupadoDetectaPorConexionLoQueElBindNoVe(t *testing.T) {
	for _, c := range []struct {
		nombre         string
		noAbre, conect bool
		quiero         bool
	}{
		{"libre", false, false, false},
		{"el bind falla", true, false, true},
		{"el bind pasa pero algo contesta (macOS con 0.0.0.0)", false, true, true},
	} {
		got := ocupadoCon(1234, func(int) bool { return c.noAbre }, func(int) bool { return c.conect })
		if got != c.quiero {
			t.Errorf("%s: %v, quiero %v", c.nombre, got, c.quiero)
		}
	}

	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	puerto := l.Addr().(*net.TCPAddr).Port
	if !contesta(puerto) {
		t.Error("contesta no ve al servidor que escucha")
	}
	l.Close()
	if contesta(puerto) {
		t.Error("contesta ve un servidor que ya cerró")
	}
}

// Un servidor en todas las interfaces cuenta como puerto ocupado de la tarjeta.
func TestSaltaPuertoOcupadoEnTodasLasInterfaces(t *testing.T) {
	r := abrir(t)
	b := rangoLibre(t, 3)
	l, err := net.Listen("tcp", fmt.Sprintf("0.0.0.0:%d", b))
	if err != nil {
		t.Skip("no se puede escuchar en 0.0.0.0")
	}
	defer l.Close()
	p, err := r.Reservar(context.Background(), "w", "T-1", b, b+2)
	if err != nil || p != b+1 {
		t.Fatalf("p=%d err=%v", p, err)
	}
}
