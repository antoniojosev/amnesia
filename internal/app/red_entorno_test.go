package app

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/entorno/contratos"
	"github.com/antoniojosev/amnesia/internal/entorno/contratos/fakes"
	"github.com/antoniojosev/amnesia/internal/entorno/lan"
)

// redDePrueba monta la exposición en la red local sobre la tarjeta de prueba;
// escucha en loopback porque en la máquina de pruebas no hay por qué haber red local.
func redDePrueba(t *testing.T, e *entornoPaquete) (*RedEntorno, *Entornos, int) {
	t.Helper()
	ents := &Entornos{Trabajo: e.tr}
	e.tr.Entornos = ents
	g := &lan.Gestor{IP: func() (string, error) { return "127.0.0.1", nil }}
	red := &RedEntorno{Trabajo: e.tr, Gestor: g, Permitida: true}
	ents.AlApagar = red.Apagar
	t.Cleanup(red.Cerrar)
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok")) }))
	t.Cleanup(app.Close)
	return red, ents, app.Listener.Addr().(*net.TCPAddr).Port
}

func escucha(t *testing.T, st lan.Estado) bool {
	t.Helper()
	c, err := net.DialTimeout("tcp", net.JoinHostPort(st.IP, strconv.Itoa(st.Puerto)), time.Second)
	if err != nil {
		return false
	}
	_ = c.Close()
	return true
}

// Exponer comprueba que hay app y abre el listener con el cerrojo del ciclo de
// vida del entorno: mientras un down (o un up) lo tiene, espera. Así un down no
// puede terminar entre la lectura y la apertura y dejar la exposición abierta
// sobre un puerto muerto.
func TestExponerEsperaAlCicloDeVida(t *testing.T) {
	e := nuevoEntornoPaquete(t)
	red, ents, _ := redDePrueba(t, e)
	suelta := ents.bloquear(claveEntorno("ls", e.tj.ID))
	hecho := make(chan error, 1)
	go func() {
		_, err := red.Exponer(e.ctx, "ls", e.tj.ID)
		hecho <- err
	}()
	select {
	case err := <-hecho:
		t.Fatalf("Exponer no esperó al cerrojo del ciclo de vida: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	suelta()
	select {
	case err := <-hecho:
		if !errors.Is(err, ErrRedSinApp) { // la tarjeta de prueba no tiene app en marcha
			t.Errorf("tras soltar el cerrojo: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("tras soltar el cerrojo, Exponer debe seguir")
	}
}

// Una exposición cuya tarjeta desapareció se puede cerrar por clave: DELETE no
// responde 404 mientras el listener sigue abierto.
func TestRetirarExposicionHuerfana(t *testing.T) {
	e := nuevoEntornoPaquete(t)
	red, _, puerto := redDePrueba(t, e)
	st, err := red.Gestor.Exponer("ls/GONE-1", puerto)
	if err != nil || !escucha(t, st) {
		t.Fatalf("preparación: %v", err)
	}
	r, err := red.Retirar(e.ctx, "ls", "GONE-1")
	if err != nil || r.Activa {
		t.Fatalf("Retirar huérfana: %+v %v", r, err)
	}
	if escucha(t, st) {
		t.Error("el listener sigue abierto")
	}
	// Sin exposición, una tarjeta que no existe sigue siendo un error (404).
	if _, err := red.Retirar(e.ctx, "ls", "GONE-2"); !errors.Is(err, domain.ErrTarjetaNoExiste) {
		t.Errorf("tarjeta inexistente sin exposición: %v", err)
	}
	if _, err := red.Retirar(e.ctx, "nada", "X-1"); err == nil {
		t.Error("tablero inexistente sin exposición debe fallar")
	}
}

// conApp hace que el descubrimiento vea una página HTML en el puerto: la app
// que la persona arrancó a mano en una terminal de la tarjeta.
func conApp(e *entornoPaquete, puerto int) {
	e.tr.Descubrir = &fakes.Descubrir{Resultado: []domain.Miembro{{
		Tipo: domain.MiembroProceso, PID: 4242, Puertos: []int{puerto}, HTML: true,
		Paginas: []domain.Pagina{{Puerto: puerto}}, Origen: domain.OrigenTerminal,
	}}}
}

// El barrido cierra lo que quedó sin entorno (tarjeta o tablero desaparecidos,
// o sin app) y deja lo demás.
func TestBarrerHuerfanas(t *testing.T) {
	e := nuevoEntornoPaquete(t)
	red, _, puerto := redDePrueba(t, e)
	conApp(e, puerto)
	vivo, _ := red.Gestor.Exponer("ls/"+e.tj.ID, puerto)
	sinTarjeta, _ := red.Gestor.Exponer("ls/GONE-1", puerto)
	sinTablero, _ := red.Gestor.Exponer("nada/X-1", puerto)
	if n := red.BarrerHuerfanas(); n != 2 {
		t.Fatalf("barrió %d, quería 2", n)
	}
	if escucha(t, sinTarjeta) || escucha(t, sinTablero) {
		t.Errorf("las exposiciones huérfanas siguen abiertas: %v %v %v", escucha(t, sinTarjeta), escucha(t, sinTablero), sinTarjeta.Puerto)
	}
	if !escucha(t, vivo) || !red.Gestor.Estado("ls/"+e.tj.ID).Activa {
		t.Error("la exposición de una tarjeta que existe no se toca")
	}
	if n := red.BarrerHuerfanas(); n != 0 {
		t.Errorf("segundo barrido: %d", n)
	}
	// Una tarjeta que existe pero se quedó sin app (lo observado desapareció)
	// ya no tiene qué exponer: se retira.
	e.tr.Descubrir = &fakes.Descubrir{}
	if n := red.BarrerHuerfanas(); n != 1 || escucha(t, vivo) {
		t.Errorf("sin app: barrió %d, escucha=%v", n, escucha(t, vivo))
	}
	// Un daemon que no expone nada no falla.
	if n := (&RedEntorno{}).BarrerHuerfanas(); n != 0 {
		t.Errorf("sin gestor: %d", n)
	}
}

// El barrido decide con el entorno vivo, igual que Exponer: una app observada
// que la persona arrancó a mano tras un down (estado guardado «apagado») o un
// destroy («vacio») se puede exponer y el barrido no la retira. Si decidiera
// con el estado guardado, la exposición desaparecería al minuto con un 200 ya
// devuelto.
func TestBarrerHuerfanasUsaElEntornoVivoNoElGuardado(t *testing.T) {
	for _, guardado := range []string{domain.EntornoApagado, domain.EntornoVacio, ""} {
		t.Run("guardado_"+guardado, func(t *testing.T) {
			e := nuevoEntornoPaquete(t)
			red, ents, puerto := redDePrueba(t, e)
			if guardado != "" {
				ents.publicar("ls", e.tj.ID, domain.Entorno{Slug: "mapa", Estado: guardado})
			}
			conApp(e, puerto)
			r, err := red.Exponer(e.ctx, "ls", e.tj.ID)
			if err != nil || !r.Activa {
				t.Fatalf("Exponer con una app observada: %+v %v", r, err)
			}
			if n := red.BarrerHuerfanas(); n != 0 {
				t.Fatalf("el barrido retiró %d exposiciones de una app que sigue en marcha", n)
			}
			st := red.Gestor.Estado("ls/" + e.tj.ID)
			if !st.Activa || !escucha(t, st) {
				t.Fatal("la exposición debía seguir abierta")
			}
			// Cuando la app se va, el barrido sí la retira.
			e.tr.Descubrir = &fakes.Descubrir{}
			if n := red.BarrerHuerfanas(); n != 1 || escucha(t, st) {
				t.Errorf("sin app: barrió %d, escucha=%v", n, escucha(t, st))
			}
		})
	}
}

// Un fallo pasajero del descubrimiento (pm no responde un instante) no es «ya no
// hay app»: Trabajo.observar lo deja en los avisos y no devuelve error, y el
// barrido cerraba la exposición de una app observada que seguía viva.
func TestBarrerHuerfanasNoCierraSiElDescubrimientoFalla(t *testing.T) {
	e := nuevoEntornoPaquete(t)
	red, _, puerto := redDePrueba(t, e)
	conApp(e, puerto)
	st, err := red.Gestor.Exponer("ls/"+e.tj.ID, puerto)
	if err != nil {
		t.Fatal(err)
	}
	e.tr.Descubrir = &fakes.Descubrir{Err: errors.New("pm: connection refused")}
	if n := red.BarrerHuerfanas(); n != 0 || !escucha(t, st) {
		t.Fatalf("un fallo del descubrimiento cerró la exposición: barrió %d, escucha=%v", n, escucha(t, st))
	}
	// Recuperado el descubrimiento sin app, ahora sí se retira.
	e.tr.Descubrir = &fakes.Descubrir{}
	if n := red.BarrerHuerfanas(); n != 1 || escucha(t, st) {
		t.Errorf("sin app: barrió %d, escucha=%v", n, escucha(t, st))
	}
}

// Con el cerrojo del ciclo de vida tomado (un up, un down o un Exponer en curso)
// el barrido no decide: ni cierra con una lectura que el Exponer está a punto de
// dejar vieja ni espera a un up largo con el cerrojo del barrido de Limpieza
// tomado. Lo retoma en la ronda siguiente.
func TestBarrerHuerfanasSaltaLoQueTieneElCerrojoDelCicloDeVida(t *testing.T) {
	e := nuevoEntornoPaquete(t)
	red, ents, puerto := redDePrueba(t, e)
	st, err := red.Gestor.Exponer("ls/"+e.tj.ID, puerto) // sin app observada: huérfana
	if err != nil {
		t.Fatal(err)
	}
	suelta := ents.bloquear(claveEntorno("ls", e.tj.ID))
	hecho := make(chan int, 1)
	go func() { hecho <- red.BarrerHuerfanas() }()
	select {
	case n := <-hecho:
		if n != 0 || !escucha(t, st) {
			t.Fatalf("con el cerrojo tomado el barrido no debía cerrar: %d, escucha=%v", n, escucha(t, st))
		}
	case <-time.After(2 * time.Second):
		t.Fatal("el barrido se quedó esperando el cerrojo del ciclo de vida")
	}
	suelta()
	if n := red.BarrerHuerfanas(); n != 1 || escucha(t, st) {
		t.Errorf("con el cerrojo suelto: barrió %d, escucha=%v", n, escucha(t, st))
	}
}

// descubrirColgado no responde hasta que se cancela el contexto.
type descubrirColgado struct{}

func (descubrirColgado) Miembros(ctx context.Context, _ contratos.Busqueda) ([]domain.Miembro, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

// Un descubrimiento que se cuelga no bloquea el barrido: cada clave tiene su plazo.
func TestBarrerHuerfanasAcotaElDescubrimiento(t *testing.T) {
	e := nuevoEntornoPaquete(t)
	red, _, puerto := redDePrueba(t, e)
	red.PlazoBarrido = 50 * time.Millisecond
	st, err := red.Gestor.Exponer("ls/"+e.tj.ID, puerto)
	if err != nil {
		t.Fatal(err)
	}
	e.tr.Descubrir = descubrirColgado{}
	hecho := make(chan int, 1)
	go func() { hecho <- red.BarrerHuerfanas() }()
	select {
	case n := <-hecho:
		// El plazo agotado es un fallo al observar, no «sin app»: no se cierra.
		if n != 0 || !escucha(t, st) {
			t.Errorf("barrió %d, escucha=%v", n, escucha(t, st))
		}
	case <-time.After(3 * time.Second):
		t.Fatal("el barrido no tiene plazo: se colgó con el descubrimiento")
	}
}

// AlApagar corre con el cerrojo del ciclo de vida del entorno tomado: un
// Exponer que esperaba el cerrojo no puede colarse entre el down y el cierre.
func TestAlApagarCorreConElCerrojoTomado(t *testing.T) {
	e := nuevoEntornoPaquete(t)
	_, ents, _ := redDePrueba(t, e)
	var llamado, libre bool
	ents.AlApagar = func(tablero, tarjeta string) {
		llamado = true
		hecho := make(chan struct{})
		go func() {
			ents.bloquear(claveEntorno(tablero, tarjeta))()
			close(hecho)
		}()
		select {
		case <-hecho:
			libre = true
		case <-time.After(300 * time.Millisecond):
		}
	}
	if _, err := ents.Down(e.ctx, "ls", e.tj.ID); err != nil {
		t.Fatalf("down: %v", err)
	}
	if !llamado {
		t.Fatal("AlApagar no se llamó")
	}
	if libre {
		t.Error("AlApagar corrió con el cerrojo suelto: un Exponer pudo colarse")
	}
	// El cerrojo se suelta al terminar.
	hecho := make(chan struct{})
	go func() { ents.bloquear(claveEntorno("ls", e.tj.ID))(); close(hecho) }()
	select {
	case <-hecho:
	case <-time.After(2 * time.Second):
		t.Fatal("el cerrojo quedó tomado tras el down")
	}
}

// Un down de una tarjeta que ya no existe falla (no hay entorno que apagar),
// pero igual avisa a AlApagar para que lo que dependa de él se cierre.
func TestApagarTarjetaInexistenteAvisaAlApagar(t *testing.T) {
	e := nuevoEntornoPaquete(t)
	red, ents, puerto := redDePrueba(t, e)
	st, _ := red.Gestor.Exponer("ls/GONE-1", puerto)
	if _, err := ents.Down(e.ctx, "ls", "GONE-1"); !errors.Is(err, domain.ErrTarjetaNoExiste) {
		t.Fatalf("down: %v", err)
	}
	if escucha(t, st) || red.Gestor.Estado("ls/GONE-1").Activa {
		t.Error("el down de una tarjeta inexistente debía retirar su exposición")
	}
}
