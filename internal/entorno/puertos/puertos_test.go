package puertos

import (
	"context"
	"errors"
	"net"
	"strconv"
	"sync"
	"testing"
	"time"
)

// rangoLibre busca n puertos consecutivos libres y devuelve el rango.
func rangoLibre(t *testing.T, n int) (int, int) {
	t.Helper()
	for intento := 0; intento < 50; intento++ {
		p, err := efimero()
		if err != nil {
			t.Fatal(err)
		}
		ok := p+n < 65000
		for i := 0; i < n && ok; i++ {
			ok = libre(p + i)
		}
		if ok {
			return p, p + n - 1
		}
	}
	t.Skip("no hay un rango libre en este host")
	return 0, 0
}

func escuchar(t *testing.T, puerto int) net.Listener {
	t.Helper()
	l, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(puerto)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	return l
}

func TestReservarUsaElRangoDelWorkspace(t *testing.T) {
	desde, hasta := rangoLibre(t, 10)
	rangos := map[string][2]int{"nub": {desde, hasta}}
	p := Nuevo(Config{Rangos: func(ws string) (int, int, bool) {
		r, ok := rangos[ws]
		return r[0], r[1], ok
	}})
	ps, err := p.Reservar(context.Background(), Dueño("nub", "NUB-1"), 3, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(ps) != 3 || ps[0] != desde || ps[1] != desde+1 || ps[2] != desde+2 {
		t.Fatalf("quería los primeros del rango %d-%d, got %v", desde, hasta, ps)
	}
	// Otro dueño del mismo workspace sigue donde quedó el anterior.
	ps2, err := p.Reservar(context.Background(), Dueño("nub", "NUB-2"), 1, 0)
	if err != nil || ps2[0] != desde+3 {
		t.Fatalf("got %v %v", ps2, err)
	}
}

func TestReservarPreferidoPrimeroYSaltaOcupados(t *testing.T) {
	desde, hasta := rangoLibre(t, 10)
	p := Nuevo(Config{Rangos: func(string) (int, int, bool) { return desde, hasta, true }})
	ctx := context.Background()

	pref := hasta - 1
	ps, err := p.Reservar(ctx, Dueño("w", "A"), 2, pref)
	if err != nil || ps[0] != pref || ps[1] != desde {
		t.Fatalf("el preferido va primero y luego el rango: %v %v", ps, err)
	}

	// Un puerto que otro programa tiene abierto se salta (comprobación por bind).
	escuchar(t, desde+1)
	ps, err = p.Reservar(ctx, Dueño("w", "B"), 1, 0)
	if err != nil || ps[0] != desde+2 {
		t.Fatalf("debía saltar el ocupado %d: %v %v", desde+1, ps, err)
	}

	// Un preferido ocupado no se entrega.
	l := escuchar(t, 0)
	ocupado := l.Addr().(*net.TCPAddr).Port
	ps, err = p.Reservar(ctx, Dueño("w", "C"), 1, ocupado)
	if err != nil || ps[0] == ocupado {
		t.Fatalf("entregó un puerto ocupado: %v %v", ps, err)
	}
}

func TestReservarCaeAlPuertoCeroSiElRangoSeAgota(t *testing.T) {
	desde, hasta := rangoLibre(t, 2)
	p := Nuevo(Config{Rangos: func(string) (int, int, bool) { return desde, hasta, true }})
	ps, err := p.Reservar(context.Background(), Dueño("w", "A"), 4, 0)
	if err != nil || len(ps) != 4 {
		t.Fatalf("%v %v", ps, err)
	}
	vistos := map[int]bool{}
	for _, x := range ps {
		if vistos[x] {
			t.Fatalf("puerto repetido en %v", ps)
		}
		vistos[x] = true
	}
	if ps[0] != desde || ps[1] != hasta {
		t.Fatalf("primero el rango: %v", ps)
	}
	for _, x := range ps[2:] {
		if x >= desde && x <= hasta {
			t.Fatalf("los dos últimos debían venir del sistema: %v", ps)
		}
	}
}

func TestReservarSinRangoUsaElSistema(t *testing.T) {
	p := Nuevo(Config{})
	ps, err := p.Reservar(context.Background(), "sin-formato", 1, 0)
	if err != nil || len(ps) != 1 || ps[0] < 1 {
		t.Fatalf("%v %v", ps, err)
	}
}

func TestReservarSinPuertosNoReservaNada(t *testing.T) {
	p := Nuevo(Config{Libre: func(int) bool { return false }, Efimero: func() (int, error) { return 0, errors.New("no") }})
	if _, err := p.Reservar(context.Background(), "d", 2, 4000); !errors.Is(err, ErrSinPuertos) {
		t.Fatalf("got %v", err)
	}
	if len(p.Todos()) != 0 {
		t.Fatal("un fallo no debe dejar reservas")
	}
}

func TestReservarRespetaArrendados(t *testing.T) {
	desde, hasta := rangoLibre(t, 5)
	p := Nuevo(Config{
		Rangos:     func(string) (int, int, bool) { return desde, hasta, true },
		Arrendados: func(context.Context) []int { return []int{desde, desde + 1} },
	})
	ps, err := p.Reservar(context.Background(), Dueño("w", "A"), 1, desde)
	if err != nil || ps[0] != desde+2 {
		t.Fatalf("lo arrendado a una tarjeta no se entrega (ni como preferido): %v %v", ps, err)
	}
}

func TestReservarValidaEntrada(t *testing.T) {
	p := Nuevo(Config{})
	if _, err := p.Reservar(context.Background(), "", 1, 0); err == nil {
		t.Fatal("sin dueño debía fallar")
	}
	for _, n := range []int{0, -1, maxPorReserva + 1} {
		if _, err := p.Reservar(context.Background(), "d", n, 0); err == nil {
			t.Fatalf("n=%d debía fallar", n)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := p.Reservar(ctx, "d", 1, 0); err == nil {
		t.Fatal("con el contexto cancelado debía fallar")
	}
}

// Dos entornos (y muchos más) piden a la vez y nunca reciben el mismo puerto,
// aunque ninguno haya abierto el suyo todavía.
func TestReservarConcurrenteNuncaRepite(t *testing.T) {
	desde, hasta := rangoLibre(t, 40)
	p := Nuevo(Config{Rangos: func(string) (int, int, bool) { return desde, hasta, true }})
	const dueños, porDueño = 16, 3 // 48 > 40: parte sale del sistema
	var wg sync.WaitGroup
	var mu sync.Mutex
	vistos := map[int]string{}
	for i := 0; i < dueños; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			d := Dueño("w", "T-"+strconv.Itoa(i))
			ps, err := p.Reservar(context.Background(), d, porDueño, 0)
			if err != nil {
				t.Error(err)
				return
			}
			mu.Lock()
			defer mu.Unlock()
			for _, x := range ps {
				if otro, ya := vistos[x]; ya {
					t.Errorf("el puerto %d lo recibieron %s y %s", x, otro, d)
				}
				vistos[x] = d
			}
		}(i)
	}
	wg.Wait()
	if len(vistos) != dueños*porDueño {
		t.Fatalf("esperaba %d puertos distintos, hay %d", dueños*porDueño, len(vistos))
	}
}

func TestLiberarDevuelveLosPuertos(t *testing.T) {
	desde, hasta := rangoLibre(t, 3)
	p := Nuevo(Config{Rangos: func(string) (int, int, bool) { return desde, hasta, true }})
	ctx := context.Background()
	a, _ := p.Reservar(ctx, Dueño("w", "A"), 1, 0)
	if err := p.Liberar(ctx, Dueño("w", "A")); err != nil {
		t.Fatal(err)
	}
	if err := p.Liberar(ctx, Dueño("w", "A")); err != nil { // idempotente
		t.Fatal(err)
	}
	b, _ := p.Reservar(ctx, Dueño("w", "B"), 1, 0)
	if a[0] != b[0] {
		t.Fatalf("liberado %d debía poder reutilizarse, got %d", a[0], b[0])
	}
}

func TestPublicarYDestino(t *testing.T) {
	desde, hasta := rangoLibre(t, 5)
	p := Nuevo(Config{Rangos: func(string) (int, int, bool) { return desde, hasta, true }})
	ctx := context.Background()
	ps, _ := p.Reservar(ctx, Dueño("nub", "NUB-144"), 1, 0)

	if err := p.Publicar(ctx, "nub-144.localhost", ps[0]); err != nil {
		t.Fatal(err)
	}
	if got, ok := p.Destino("nub-144"); !ok || got != ps[0] {
		t.Fatalf("destino: %d %v", got, ok)
	}
	// Un puerto que no es de ese entorno no se publica: ni uno ajeno ni el de otro entorno.
	otro, _ := p.Reservar(ctx, Dueño("nub", "NUB-145"), 1, 0)
	if err := p.Publicar(ctx, "nub-144.localhost", otro[0]); !errors.Is(err, ErrNoPertenece) {
		t.Fatalf("puerto de otro entorno: %v", err)
	}
	if err := p.Publicar(ctx, "nub-144.localhost", 22); !errors.Is(err, ErrNoPertenece) {
		t.Fatalf("puerto ajeno: %v", err)
	}
	if got, _ := p.Destino("nub-144"); got != ps[0] {
		t.Fatal("un intento fallido no debe cambiar la ruta")
	}
	// Al liberar, la ruta desaparece.
	_ = p.Liberar(ctx, Dueño("nub", "NUB-144"))
	if _, ok := p.Destino("nub-144"); ok {
		t.Fatal("la ruta sobrevivió a Liberar")
	}
}

func TestPublicarValidaElHost(t *testing.T) {
	p := Nuevo(Config{Pertenece: func(string, int) bool { return true }})
	malos := []string{"", "localhost", ".localhost", "amnesia.localhost", "a.b.localhost", "x.example.com", "x_y.localhost", "-x.localhost", "x y.localhost", "ejemplo.org"}
	for _, h := range malos {
		if err := p.Publicar(context.Background(), h, 4000); !errors.Is(err, ErrHostInvalido) {
			t.Errorf("%q debía ser inválido, got %v", h, err)
		}
	}
	for _, h := range []string{"x.localhost", "NUB-144.localhost", "x.localhost:9810", "a1-b2.localhost."} {
		if err := p.Publicar(context.Background(), h, 4000); err != nil {
			t.Errorf("%q debía valer: %v", h, err)
		}
	}
	if err := p.Publicar(context.Background(), "x.localhost", 70000); err == nil {
		t.Error("puerto fuera de rango debía fallar")
	}
}

func TestPerteneceExtraAmpliaLoQueSePuedePublicar(t *testing.T) {
	p := Nuevo(Config{Pertenece: func(slug string, puerto int) bool { return slug == "x" && puerto == 5173 }})
	if err := p.Publicar(context.Background(), "x.localhost", 5173); err != nil {
		t.Fatal(err)
	}
	if err := p.Publicar(context.Background(), "x.localhost", 5174); !errors.Is(err, ErrNoPertenece) {
		t.Fatal(err)
	}
	if _, ok := p.Destino("x"); !ok {
		t.Fatal("sin destino")
	}
}

func TestSlugDeYWorkspaceDe(t *testing.T) {
	if SlugDe("amnesia/nub/NUB-144") != "nub-144" || WorkspaceDe("amnesia/nub/NUB-144") != "nub" {
		t.Fatal("dueño estándar")
	}
	if WorkspaceDe("otro") != "" || WorkspaceDe("x/y/z") != "" || WorkspaceDe("amnesia/a/b/c") != "" {
		t.Fatal("un dueño sin la forma amnesia/<ws>/<tarjeta> no tiene workspace")
	}
	if SlugDe("solo") != "solo" {
		t.Fatal("sin barras")
	}
}

func TestLibreVeIPv4(t *testing.T) {
	l := escuchar(t, 0)
	puerto := l.Addr().(*net.TCPAddr).Port
	if libre(puerto) {
		t.Fatal("un puerto en escucha no está libre")
	}
	l.Close()
	if !libre(puerto) {
		t.Fatal("cerrado, el puerto vuelve a estar libre")
	}
}

func TestLibreVeIPv6(t *testing.T) {
	l, err := net.Listen("tcp6", "[::1]:0")
	if err != nil {
		t.Skip("sin IPv6 de loopback")
	}
	defer l.Close()
	if libre(l.Addr().(*net.TCPAddr).Port) {
		t.Fatal("un puerto en escucha solo en ::1 no está libre")
	}
}

// Dos dueños con el mismo slug compartirían <slug>.localhost y uno podría
// publicarse hacia el puerto del otro: la segunda reserva se rechaza.
func TestReservarRechazaSlugDeOtroDueño(t *testing.T) {
	desde, hasta := rangoLibre(t, 10)
	p := Nuevo(Config{Rangos: func(string) (int, int, bool) { return desde, hasta, true }})
	ctx := context.Background()

	if _, err := p.Reservar(ctx, "amnesia/a/T-1", 1, 0); err != nil {
		t.Fatal(err)
	}
	for _, otro := range []string{"amnesia/b/T-1", "amnesia/a/t-1"} {
		if _, err := p.Reservar(ctx, otro, 1, 0); !errors.Is(err, ErrSlugEnUso) {
			t.Fatalf("%s: quería ErrSlugEnUso, got %v", otro, err)
		}
	}
	if len(p.Todos()) != 1 {
		t.Fatalf("la reserva rechazada no debe dejar puertos: %v", p.Todos())
	}
	// El mismo dueño puede pedir más puertos, y tras Liberar el nombre vuelve a estar libre.
	if _, err := p.Reservar(ctx, "amnesia/a/T-1", 1, 0); err != nil {
		t.Fatalf("el mismo dueño: %v", err)
	}
	if err := p.Liberar(ctx, "amnesia/a/T-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Reservar(ctx, "amnesia/b/T-1", 1, 0); err != nil {
		t.Fatalf("tras liberar: %v", err)
	}
	// Y el otro ya no puede publicar hacia ese puerto.
	pa := p.Reservados("amnesia/b/T-1")
	if err := p.Publicar(ctx, "t-1.localhost", pa[0]); err != nil {
		t.Fatal(err)
	}
}

// libre no se fía solo del bind: en macOS/BSD (SO_REUSEADDR) abrir 127.0.0.1:p
// funciona aunque otro proceso escuche en 0.0.0.0:p o [::]:p.
func TestLibreConectaAdemasDelBind(t *testing.T) {
	desde, _ := rangoLibre(t, 1)
	siempre := func(int) bool { return true }

	if !libreCon(desde, siempre, escucha) {
		t.Fatal("un puerto sin nadie debía estar libre")
	}
	// Escucha en todas las interfaces: en Linux el bind a 127.0.0.1 ya falla, así
	// que se simula que el bind no lo ve (lo que pasa en macOS).
	l, err := net.Listen("tcp", net.JoinHostPort("", strconv.Itoa(desde)))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if !escucha(desde) {
		t.Fatal("escucha debía ver el puerto abierto en 0.0.0.0")
	}
	if libreCon(desde, siempre, escucha) {
		t.Fatal("un puerto con un servidor en 0.0.0.0 no está libre aunque el bind pase")
	}
	if libre(desde) {
		t.Fatal("libre real")
	}
	l.Close()
	if !libre(desde) {
		t.Fatal("al cerrarlo vuelve a estar libre")
	}
}

// Reservar toma la exclusión compartida durante toda la reserva.
func TestReservarTomaLaExclusionCompartida(t *testing.T) {
	desde, hasta := rangoLibre(t, 5)
	var mu sync.Mutex
	p := Nuevo(Config{Exclusion: &mu, Rangos: func(string) (int, int, bool) { return desde, hasta, true }})

	mu.Lock() // el otro reservador está a mitad de elegir
	hecho := make(chan error, 1)
	go func() { _, err := p.Reservar(context.Background(), Dueño("nub", "A"), 1, 0); hecho <- err }()
	select {
	case <-hecho:
		t.Fatal("Reservar no debía avanzar con la exclusión tomada")
	case <-time.After(100 * time.Millisecond):
	}
	mu.Unlock()
	if err := <-hecho; err != nil {
		t.Fatal(err)
	}
}

func TestSoltarDevuelveSoloLosPuertosPedidosYSusRutas(t *testing.T) {
	desde, hasta := rangoLibre(t, 10)
	p := Nuevo(Config{Rangos: func(string) (int, int, bool) { return desde, hasta, true }})
	ctx := context.Background()
	dueño := Dueño("nub", "NUB-1")
	ps, err := p.Reservar(ctx, dueño, 3, 0)
	if err != nil || len(ps) != 3 {
		t.Fatalf("Reservar: %v %v", ps, err)
	}
	if err := p.Publicar(ctx, "nub-1.localhost", ps[1]); err != nil {
		t.Fatal(err)
	}
	p.Soltar(dueño, ps[1], 1) // el 1 no es del dueño: se ignora
	got := p.Reservados(dueño)
	if len(got) != 2 || got[0] != ps[0] || got[1] != ps[2] {
		t.Fatalf("debían quedar %d y %d, quedó %v", ps[0], ps[2], got)
	}
	if _, ok := p.Destino("nub-1"); ok {
		t.Fatal("la ruta que dependía del puerto soltado debe caer")
	}
	// Un puerto soltado vuelve a estar disponible para el mismo dueño.
	otra, err := p.Reservar(ctx, dueño, 1, ps[1])
	if err != nil || otra[0] != ps[1] {
		t.Fatalf("el puerto soltado debía poder pedirse de nuevo: %v %v", otra, err)
	}
	p.Soltar(dueño, ps[0], ps[2], otra[0])
	if len(p.Reservados(dueño)) != 0 || len(p.Todos()) != 0 {
		t.Fatalf("sin puertos el dueño desaparece: %v", p.Todos())
	}
}

// Un entorno no puede quedarse con el slug de la reserva por tarjeta de otro
// workspace: el proxy consulta primero a Propio y taparía el puerto de esa tarjeta.
func TestReservarRechazaElSlugDeLaTarjetaDeOtroWorkspace(t *testing.T) {
	arriendos := map[string]string{"t-1": "ws1", "t-2": ""} // t-2: slug ambiguo, de ningún workspace concreto
	p := Nuevo(Config{
		Arrendatario: func(_ context.Context, slug string) (string, bool) {
			ws, ok := arriendos[slug]
			return ws, ok
		},
	})
	ctx := context.Background()
	for _, d := range []string{Dueño("ws2", "T-1"), Dueño("ws2", "t-1"), Dueño("ws1", "T-2")} {
		if _, err := p.Reservar(ctx, d, 1, 0); !errors.Is(err, ErrSlugEnUso) {
			t.Errorf("%s: quería ErrSlugEnUso, got %v", d, err)
		}
		if len(p.Reservados(d)) != 0 {
			t.Errorf("%s: no debía quedar reservado nada", d)
		}
	}
	// La tarjeta del mismo workspace, o una sin arriendo, sí puede.
	for _, d := range []string{Dueño("ws1", "T-1"), Dueño("ws2", "T-3")} {
		if _, err := p.Reservar(ctx, d, 1, 0); err != nil {
			t.Errorf("%s: %v", d, err)
		}
	}
}
