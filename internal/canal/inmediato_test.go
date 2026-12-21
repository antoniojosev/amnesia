package canal

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/domain"
)

// caeElEntorno publica que el entorno de la tarjeta cayó: con la sesión
// trabajando es un aviso alta.
func (m *mundo) caeElEntorno(tarjeta, motivo string) {
	m.t.Helper()
	m.publicar("acme", domain.EvEntornoCambiado, tarjeta, sistema, domain.PayloadEntorno{Entorno: domain.Entorno{Slug: "e-" + tarjeta, Estado: domain.EntornoCaido, Motivo: motivo}})
}

func (m *mundo) altaTrabajando(sesion, tarjeta string) {
	m.t.Helper()
	m.alta(sesion, "acme-ws", "acme", tarjeta, func(a *Alcance) { a.Trabajando = func() bool { return true } })
}

func esperarSenal(t *testing.T, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(5 * time.Second):
		t.Fatal("no llegó la señal de aviso alta")
	}
}

// Un aviso alta despierta a quien escucha; uno normal, no.
func TestSuscribirAltasSoloDespiertaConAvisosAlta(t *testing.T) {
	m := nuevoMundo(t)
	m.altaTrabajando("s1", "ACME-001")
	senales, soltar := m.c.SuscribirAltas("s1")
	defer soltar()

	m.spec("ACME-001", "v2")
	m.pendientes("s1", 1)
	select {
	case <-senales:
		t.Fatal("un aviso normal no es de la entrega inmediata")
	case <-time.After(50 * time.Millisecond):
	}

	m.caeElEntorno("ACME-001", "no responde")
	esperarSenal(t, senales)
}

// Otra sesión no despierta a quien escucha a la primera.
func TestSuscribirAltasEsPorSesion(t *testing.T) {
	m := nuevoMundo(t)
	m.altaTrabajando("s1", "ACME-001")
	m.altaTrabajando("s2", "ACME-002")
	senales, soltar := m.c.SuscribirAltas("s1")
	defer soltar()
	m.caeElEntorno("ACME-002", "no responde")
	m.pendientes("s2", 1)
	select {
	case <-senales:
		t.Fatal("s1 no sigue la tarjeta de s2")
	case <-time.After(50 * time.Millisecond):
	}
}

func TestSoltarLaSuscripcionDejaDeDespertar(t *testing.T) {
	m := nuevoMundo(t)
	m.altaTrabajando("s1", "ACME-001")
	senales, soltar := m.c.SuscribirAltas("s1")
	soltar()
	soltar() // idempotente
	m.caeElEntorno("ACME-001", "no responde")
	m.pendientes("s1", 1)
	select {
	case <-senales:
		t.Fatal("soltada la suscripción no llega nada")
	case <-time.After(50 * time.Millisecond):
	}
	m.c.muAltas.Lock()
	n := len(m.c.altas)
	m.c.muAltas.Unlock()
	if n != 0 {
		t.Fatalf("no queda registro de la sesión: %d", n)
	}
}

// EntregarAltas manda solo lo alta, con su texto, y lo da por entregado: el
// siguiente mensaje ya no lo trae pero sí lo normal que esperaba.
func TestEntregarAltasEnviaLoAltaYDejaLoDemasParaElSiguienteMensaje(t *testing.T) {
	m := nuevoMundo(t)
	m.altaTrabajando("s1", "ACME-001")
	m.spec("ACME-001", "v2")
	m.caeElEntorno("ACME-001", "no responde")
	m.pendientes("s1", 2)

	var recibido Entrega
	e, err := m.c.EntregarAltas(m.ctx, "s1", func(e Entrega) error { recibido = e; return nil })
	if err != nil || len(e.Completos) != 1 || len(recibido.Completos) != 1 {
		t.Fatalf("%+v %v", e, err)
	}
	if a := recibido.Completos[0]; a.Prioridad != domain.PrioridadAlta || !strings.Contains(a.Resumen, "no responde") {
		t.Fatalf("lo enviado es lo alta: %+v", a)
	}
	if txt := recibido.TextoInmediato("pista"); !strings.HasPrefix(txt, cabeceraInmediata) || !strings.Contains(txt, "[alta]") || strings.Contains(txt, "[normal]") {
		t.Fatalf("texto inmediato:\n%s", txt)
	}

	// Lo alta ya no se repite; lo normal sigue esperando al siguiente mensaje.
	e2, err := m.c.Entregar(m.ctx, "s1", Opciones{})
	if err != nil || len(e2.Completos) != 1 || e2.Completos[0].Prioridad != domain.PrioridadNormal || len(e2.Resumidos) != 0 {
		t.Fatalf("el siguiente mensaje trae solo lo que quedaba: %+v %v", e2, err)
	}
	// Y a la inversa: lo que ya se dio en el mensaje no se empuja después.
	m.altaTrabajando("s2", "ACME-002")
	m.caeElEntorno("ACME-002", "otra vez")
	m.pendientes("s2", 1)
	if _, err := m.c.Entregar(m.ctx, "s2", Opciones{}); err != nil {
		t.Fatal(err)
	}
	llamado := false
	if e3, err := m.c.EntregarAltas(m.ctx, "s2", func(Entrega) error { llamado = true; return nil }); err != nil || !e3.Vacia() || llamado {
		t.Fatalf("lo ya entregado por el mensaje no se empuja: %+v %v %v", e3, err, llamado)
	}
}

// Si el envío falla, el aviso sigue pendiente y llega con el siguiente mensaje.
func TestEntregarAltasQueFallaDejaElAvisoParaElSiguienteMensaje(t *testing.T) {
	m := nuevoMundo(t)
	m.altaTrabajando("s1", "ACME-001")
	m.caeElEntorno("ACME-001", "no responde")
	m.pendientes("s1", 1)

	boom := errors.New("el canal se cerró")
	if _, err := m.c.EntregarAltas(m.ctx, "s1", func(Entrega) error { return boom }); !errors.Is(err, boom) {
		t.Fatalf("el error de enviar sube: %v", err)
	}
	m.pendientes("s1", 1)
	e, err := m.c.Entregar(m.ctx, "s1", Opciones{})
	if err != nil || len(e.Completos) != 1 || e.Completos[0].Prioridad != domain.PrioridadAlta {
		t.Fatalf("con el siguiente mensaje llega: %+v %v", e, err)
	}
}

// Agotada la cuota de la hora no se empuja nada (nunca resumido): queda pendiente
// para que el siguiente mensaje lo cuente en su línea de resumen.
func TestEntregarAltasSinCuotaNoEmpujaNada(t *testing.T) {
	m := nuevoMundo(t)
	m.c.Presupuesto = Presupuesto{MaxPorHora: 1}
	m.altaTrabajando("s1", "ACME-001")
	m.caeElEntorno("ACME-001", "no responde")
	m.pendientes("s1", 1)
	if e, err := m.c.EntregarAltas(m.ctx, "s1", func(Entrega) error { return nil }); err != nil || len(e.Completos) != 1 {
		t.Fatalf("la primera cabe: %+v %v", e, err)
	}
	// Vuelve el entorno y cae otra vez: otra alta, ya sin cuota.
	m.publicar("acme", domain.EvEntornoCambiado, "ACME-001", sistema, domain.PayloadEntorno{Entorno: domain.Entorno{Slug: "e-ACME-001", Estado: domain.EntornoListo}})
	m.caeElEntorno("ACME-001", "de nuevo")
	limite := time.Now().Add(5 * time.Second)
	for {
		ps, _ := m.c.Pendientes(m.ctx, "s1", Opciones{})
		if len(ps.Completos)+len(ps.Resumidos) > 0 || time.Now().After(limite) {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	llamado := false
	if e, err := m.c.EntregarAltas(m.ctx, "s1", func(Entrega) error { llamado = true; return nil }); err != nil || !e.Vacia() || llamado {
		t.Fatalf("sin cuota no se empuja: %+v %v", e, err)
	}
	e, _ := m.c.Entregar(m.ctx, "s1", Opciones{})
	if len(e.Completos)+len(e.Resumidos) == 0 {
		t.Fatalf("el siguiente mensaje sí lo cuenta: %+v", e)
	}
}

func TestEntregarAltasDeSesionDesconocida(t *testing.T) {
	m := nuevoMundo(t)
	if _, err := m.c.EntregarAltas(m.ctx, "nadie", func(Entrega) error { return nil }); !errors.Is(err, ErrSesionDesconocida) {
		t.Fatalf("%v", err)
	}
}

// Dos entregas a la vez (un mensaje y el empuje) nunca dan el mismo aviso dos veces.
// El mensaje llega justo mientras se empuja: enviar lanza Entregar y le da tiempo a
// terminar antes de volver. Con el cerrojo, Entregar espera y ya no encuentra nada.
func TestEntregarAltasYEntregarConcurrentesNoDuplican(t *testing.T) {
	m := nuevoMundo(t)
	m.altaTrabajando("s1", "ACME-001")
	for i := 0; i < 5; i++ {
		m.publicar("acme", domain.EvEntornoCambiado, "ACME-001", sistema, domain.PayloadEntorno{Entorno: domain.Entorno{Slug: fmt.Sprint("e", i), Estado: domain.EntornoCaido, Motivo: "no responde"}})
	}
	m.pendientes("s1", 1) // la clave «entorno» agrupa
	porMensaje := make(chan int, 1)
	e, err := m.c.EntregarAltas(m.ctx, "s1", func(Entrega) error {
		go func() {
			e, _ := m.c.Entregar(m.ctx, "s1", Opciones{})
			porMensaje <- len(e.Completos)
		}()
		time.Sleep(100 * time.Millisecond)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if suma := len(e.Completos) + <-porMensaje; suma != 1 {
		t.Fatalf("el aviso se entregó %d veces", suma)
	}
}

// Con cuota para uno solo de dos avisos alta, se empuja ese sin línea de resumen
// (nunca se empuja resumido) y el otro sigue pendiente para el siguiente mensaje.
func TestEntregarAltasConCuotaParcialNoEmpujaResumidos(t *testing.T) {
	m := nuevoMundo(t)
	m.c.Presupuesto = Presupuesto{MaxPorHora: 1}
	m.altaTrabajando("s1", "ACME-001")
	m.caeElEntorno("ACME-001", "no responde")
	m.c.AlResultadoDeTests("acme", "ACME-001", "otra", fallo("TestPagos"))
	m.pendientes("s1", 2)
	var enviada Entrega
	e, err := m.c.EntregarAltas(m.ctx, "s1", func(e Entrega) error { enviada = e; return nil })
	if err != nil || len(e.Completos) != 1 || len(enviada.Resumidos) != 0 {
		t.Fatalf("uno entero y nada resumido: %+v %v", enviada, err)
	}
	if txt := enviada.TextoInmediato("pista"); strings.Contains(txt, "pista") || strings.Count(txt, "\n") != 1 {
		t.Fatalf("sin línea de resumen:\n%s", txt)
	}
	if ps := m.pendientes("s1", 1); ps[0].ID == e.Completos[0].ID {
		t.Fatalf("queda pendiente el otro: %+v", ps)
	}
}
