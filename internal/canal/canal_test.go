package canal

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/antoniojosev/amnesia/internal/adapters/memstore"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/hub"
	"github.com/antoniojosev/amnesia/internal/pty"
	"github.com/antoniojosev/amnesia/internal/sensor"
)

var (
	persona = domain.Autor{Tipo: domain.AutorPersona, ID: "ana"}
	sistema = domain.Autor{Tipo: domain.AutorSistema, ID: "amnesia"}
)

type mundo struct {
	t   *testing.T
	h   *hub.Hub
	c   *Canal
	mem *memstore.Almacenes
	ctx context.Context
	// reloj controlado
	mu  sync.Mutex
	hoy time.Time
}

func (m *mundo) ahora() time.Time { m.mu.Lock(); defer m.mu.Unlock(); return m.hoy }
func (m *mundo) avanzar(d time.Duration) {
	m.mu.Lock()
	m.hoy = m.hoy.Add(d)
	m.mu.Unlock()
}

// nuevoMundo arma un hub con dos tableros (acme y beta), dos tarjetas en acme
// (ACME-001, ACME-002) y una en beta (BETA-001), y un canal sobre ellos.
func nuevoMundo(t *testing.T) *mundo {
	t.Helper()
	ctx := context.Background()
	h, err := hub.Abrir(ctx, hub.NewMemStore())
	if err != nil {
		t.Fatal(err)
	}
	m := &mundo{t: t, h: h, ctx: ctx, hoy: t0, mem: &memstore.Almacenes{Dir: t.TempDir()}}
	for _, tab := range []domain.Tablero{
		{ID: "acme", Prefijo: "ACME", Nombre: "Acme", Columnas: domain.ColumnasBase(), Personas: []string{"ana"}},
		{ID: "beta", Prefijo: "BETA", Nombre: "Beta", Columnas: domain.ColumnasBase(), Personas: []string{"ana"}},
	} {
		if _, err := h.CrearTablero(ctx, tab, persona); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range []struct{ tab, titulo string }{{"acme", "Pagos"}, {"acme", "Login"}, {"beta", "Mapa"}} {
		m.publicar(p.tab, domain.EvTarjetaCreada, "", persona, domain.PayloadTarjetaCreada{
			Titulo: p.titulo, Spec: &domain.SpecEntrada{Que: "v1", HechoCuando: "- [ ] a"}})
	}
	m.c = &Canal{Memoria: m.mem, Hub: h, Reloj: m.ahora}
	t.Cleanup(func() {
		m.c.Cerrar()
		_ = m.mem.Cerrar()
	})
	return m
}

func (m *mundo) publicar(tablero string, tipo domain.TipoEvento, tarjeta string, autor domain.Autor, p any) {
	m.t.Helper()
	ev, err := domain.NuevoEvento(tablero, tipo, tarjeta, autor, p)
	if err != nil {
		m.t.Fatal(err)
	}
	if _, err := m.h.Publicar(m.ctx, ev); err != nil {
		m.t.Fatalf("publicar %s: %v", tipo, err)
	}
}

func (m *mundo) spec(tarjeta, que string) {
	m.t.Helper()
	m.publicar("acme", domain.EvSpecActualizada, tarjeta, persona, domain.SpecEntrada{Que: que, HechoCuando: "- [ ] a"})
}

func (m *mundo) alta(sesion, ws, tablero, tarjeta string, mutar ...func(*Alcance)) {
	m.t.Helper()
	a := Alcance{Sesion: sesion, Workspace: ws, Tablero: tablero, Tarjeta: tarjeta, Terminal: "term-" + sesion}
	for _, f := range mutar {
		f(&a)
	}
	if err := m.c.Alta(a); err != nil {
		m.t.Fatal(err)
	}
}

// pendientes espera a que haya n avisos pendientes (los eventos llegan por una
// goroutine) y los devuelve.
func (m *mundo) pendientes(sesion string, n int) []Aviso {
	m.t.Helper()
	al, ok := m.c.Alcance(sesion)
	if !ok {
		m.t.Fatalf("el canal no sigue %s", sesion)
	}
	mem, _ := m.mem.De(al.Workspace)
	var ps []Aviso
	limite := time.Now().Add(5 * time.Second)
	for {
		ps, _ = mem.AvisosPendientes(m.ctx, sesion)
		if len(ps) == n || time.Now().After(limite) {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if len(ps) != n {
		m.t.Fatalf("pendientes de %s: %d, quiero %d: %+v", sesion, len(ps), n, ps)
	}
	return ps
}

// nada comprueba, tras dejar pasar los eventos, que la sesión no tiene avisos.
func (m *mundo) nada(sesion string) {
	m.t.Helper()
	m.sincronizar(sesion)
	al, _ := m.c.Alcance(sesion)
	mem, _ := m.mem.De(al.Workspace)
	time.Sleep(10 * time.Millisecond)
	if as, _ := mem.AvisosDesde(m.ctx, sesion, time.Time{}, 0); len(as) != 0 {
		m.t.Fatalf("%s no debía recibir avisos: %+v", sesion, as)
	}
}

// sincronizar espera a que la goroutine de la sesión haya procesado todo lo que
// el hub tiene publicado de su tablero.
func (m *mundo) sincronizar(sesion string) {
	m.t.Helper()
	m.c.mu.Lock()
	s := m.c.subs[sesion]
	m.c.mu.Unlock()
	if s == nil || s.alcance.Tablero == "" {
		return
	}
	_, seq, _ := m.h.Tablero(s.alcance.Tablero)
	limite := time.Now().Add(5 * time.Second)
	for s.visto.Load() < seq {
		if time.Now().After(limite) {
			m.t.Fatalf("la sesión %s no llegó al evento %d (va por el %d)", sesion, seq, s.visto.Load())
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// Dos cambios de spec seguidos son un solo aviso agrupado.
func TestDosCambiosDeSpecUnAvisoAgrupado(t *testing.T) {
	m := nuevoMundo(t)
	m.alta("s1", "acme-ws", "acme", "ACME-001")
	m.spec("ACME-001", "v2")
	m.spec("ACME-001", "v3")
	m.sincronizar("s1") // el aviso aparece con el primer evento: se espera al segundo para ver la cuenta
	ps := m.pendientes("s1", 1)
	a := ps[0]
	if a.Tipo != domain.AvisoTipoSpec || a.Clave != "spec" || a.Cuenta != 2 || a.Datos != "3" || a.Prioridad != domain.PrioridadNormal || a.Ref != "ACME-001" {
		t.Fatalf("aviso agrupado: %+v", a)
	}
	if !strings.Contains(a.Resumen, "ahora v3") {
		t.Fatalf("el texto es el del último cambio: %s", a.Resumen)
	}
	e, err := m.c.Entregar(m.ctx, "s1", Opciones{})
	if err != nil || len(e.Completos) != 1 || !strings.Contains(e.Texto(""), "(2 cambios seguidos)") {
		t.Fatalf("%+v %v", e, err)
	}
}

// El entorno cae y vuelve antes de entregar: el aviso se descarta y no queda nada.
func TestEntornoCaeYVuelveAntesDeEntregarSeDescarta(t *testing.T) {
	m := nuevoMundo(t)
	m.alta("s1", "acme-ws", "acme", "ACME-001")
	entorno := func(estado string) {
		m.publicar("acme", domain.EvEntornoCambiado, "ACME-001", sistema, domain.PayloadEntorno{Entorno: domain.Entorno{Slug: "acme-001", Estado: estado}})
	}
	entorno(domain.EntornoListo)
	entorno(domain.EntornoCaido)
	ps := m.pendientes("s1", 1)
	if ps[0].Tipo != domain.AvisoTipoEntorno || ps[0].Datos != domain.EntornoCaido {
		t.Fatalf("%+v", ps[0])
	}
	entorno(domain.EntornoListo)
	m.pendientes("s1", 0)
	e, err := m.c.Entregar(m.ctx, "s1", Opciones{})
	if err != nil || !e.Vacia() {
		t.Fatalf("no queda nada que entregar: %+v %v", e, err)
	}
	// El aviso quedó descartado, no borrado: el historial no lo trae.
	if hist, _ := m.c.Cambios(m.ctx, "s1", t0, 0); len(hist) != 0 {
		t.Fatalf("lo descartado no sale en los cambios: %+v", hist)
	}
}

// Si la caída ya se entregó, el regreso sí es noticia.
func TestEntornoQueVuelveTrasEntregarLaCaidaAvisa(t *testing.T) {
	m := nuevoMundo(t)
	m.alta("s1", "acme-ws", "acme", "ACME-001")
	entorno := func(estado string) {
		m.publicar("acme", domain.EvEntornoCambiado, "ACME-001", sistema, domain.PayloadEntorno{Entorno: domain.Entorno{Slug: "acme-001", Estado: estado}})
	}
	entorno(domain.EntornoCaido)
	m.pendientes("s1", 1)
	if e, _ := m.c.Entregar(m.ctx, "s1", Opciones{}); len(e.Completos) != 1 {
		t.Fatalf("%+v", e)
	}
	entorno(domain.EntornoListo)
	ps := m.pendientes("s1", 1)
	if !strings.Contains(ps[0].Resumen, "volvió a estar listo") || ps[0].Prioridad != domain.PrioridadNormal {
		t.Fatalf("%+v", ps[0])
	}
}

// Si la caída se entregó, el entorno vuelve, cae otra vez antes de entregar lo de
// «volvió» y vuelve de nuevo: la sesión se quedó con «cayó», así que tiene que
// recibir que el entorno está listo (no puede quedar el aviso vacío).
func TestEntornoCaidoEntregadoQueParpadeaAvisaQueVolvio(t *testing.T) {
	m := nuevoMundo(t)
	m.alta("s1", "acme-ws", "acme", "ACME-001")
	entorno := func(estado string) {
		m.publicar("acme", domain.EvEntornoCambiado, "ACME-001", sistema, domain.PayloadEntorno{Entorno: domain.Entorno{Slug: "acme-001", Estado: estado}})
	}
	entorno(domain.EntornoCaido)
	m.pendientes("s1", 1)
	if e, _ := m.c.Entregar(m.ctx, "s1", Opciones{}); len(e.Completos) != 1 || e.Completos[0].Datos != domain.EntornoCaido {
		t.Fatalf("se entrega la caída: %+v", e)
	}
	entorno(domain.EntornoListo)
	if ps := m.pendientes("s1", 1); ps[0].Datos != domain.EntornoListo {
		t.Fatalf("queda pendiente que volvió: %+v", ps[0])
	}
	entorno(domain.EntornoCaido) // se funde con el «volvió» pendiente
	m.sincronizar("s1")
	if ps := m.pendientes("s1", 1); ps[0].Datos != domain.EntornoCaido {
		t.Fatalf("queda pendiente que cayó: %+v", ps[0])
	}
	entorno(domain.EntornoListo) // la caída pendiente se descarta, pero la sesión sigue con «cayó»
	m.sincronizar("s1")
	ps := m.pendientes("s1", 1)
	if ps[0].Datos != domain.EntornoListo || !strings.Contains(ps[0].Resumen, "volvió a estar listo") {
		t.Fatalf("la sesión tiene que enterarse de que volvió: %+v", ps[0])
	}
	if e, _ := m.c.Entregar(m.ctx, "s1", Opciones{}); len(e.Completos) != 1 {
		t.Fatalf("se entrega que volvió: %+v", e)
	}
}

// Si el entorno se apaga con la caída pendiente, la caída se descarta y no se avisa de nada.
func TestEntornoApagadoConCaidaPendienteDescarta(t *testing.T) {
	m := nuevoMundo(t)
	m.alta("s1", "acme-ws", "acme", "ACME-001")
	m.publicar("acme", domain.EvEntornoCambiado, "ACME-001", sistema, domain.PayloadEntorno{Entorno: domain.Entorno{Slug: "e", Estado: domain.EntornoCaido}})
	m.pendientes("s1", 1)
	m.publicar("acme", domain.EvEntornoCambiado, "ACME-001", sistema, domain.PayloadEntorno{Entorno: domain.Entorno{Slug: "e", Estado: domain.EntornoApagado}})
	m.sincronizar("s1")
	m.pendientes("s1", 0)
}

// Un entorno que cae mientras el agente trabaja es de prioridad alta; si espera, normal.
func TestEntornoCaidoMientrasTrabajaEsAlta(t *testing.T) {
	m := nuevoMundo(t)
	trabajando := true
	m.alta("s1", "acme-ws", "acme", "ACME-001", func(a *Alcance) { a.Trabajando = func() bool { return trabajando } })
	m.publicar("acme", domain.EvEntornoCambiado, "ACME-001", sistema, domain.PayloadEntorno{Entorno: domain.Entorno{Slug: "e", Estado: domain.EntornoCaido, Motivo: "no responde"}})
	ps := m.pendientes("s1", 1)
	if ps[0].Prioridad != domain.PrioridadAlta || !strings.Contains(ps[0].Resumen, "no responde") {
		t.Fatalf("%+v", ps[0])
	}

	m.alta("s2", "acme-ws", "acme", "ACME-002")
	m.publicar("acme", domain.EvEntornoCambiado, "ACME-002", sistema, domain.PayloadEntorno{Entorno: domain.Entorno{Slug: "e2", Estado: domain.EntornoCaido}})
	if ps := m.pendientes("s2", 1); ps[0].Prioridad != domain.PrioridadNormal {
		t.Fatalf("sin trabajar es normal: %+v", ps[0])
	}
}

func TestPrioridadesDeLosEventosDeLaTarjeta(t *testing.T) {
	m := nuevoMundo(t)
	m.alta("s1", "acme-ws", "acme", "ACME-001")
	agente := domain.Autor{Tipo: domain.AutorAgente, ID: "otro-agente"}

	m.publicar("acme", domain.EvDecision, "ACME-001", persona, domain.PayloadDecision{Que: "usar cola", PorQue: "picos de carga"})
	m.publicar("acme", domain.EvBitacora, "ACME-001", persona, domain.PayloadTexto{Texto: "revisa el límite"})
	m.publicar("acme", domain.EvBitacora, "ACME-001", agente, domain.PayloadTexto{Texto: "terminé el esquema"})
	m.publicar("acme", domain.EvBitacora, "ACME-001", sistema, domain.PayloadTexto{Texto: "bootstrap falló"}) // ruido: no avisa
	m.publicar("acme", domain.EvEstadoCambiado, "ACME-001", persona, domain.PayloadEstado{De: "por-hacer", A: "revision"})
	ps := m.pendientes("s1", 4)
	porClave := map[string]Aviso{}
	for _, a := range ps {
		porClave[strings.SplitN(a.Clave, ":", 2)[0]] = a
	}
	if a := porClave["decision"]; a.Prioridad != domain.PrioridadNormal || !strings.Contains(a.Resumen, "usar cola") {
		t.Errorf("decisión: %+v", a)
	}
	if a := porClave["columna"]; a.Prioridad != domain.PrioridadAlta || !strings.Contains(a.Resumen, "«Revisión»") {
		t.Errorf("columna a revisión es alta: %+v", a)
	}
	var dePersona, agenteInfo int
	for _, a := range ps {
		if a.Tipo == domain.AvisoTipoComentario && a.Prioridad == domain.PrioridadNormal && strings.Contains(a.Resumen, "revisa el límite") {
			dePersona++
		}
		if a.Tipo == domain.AvisoTipoComentario && a.Prioridad == domain.PrioridadInfo && strings.Contains(a.Resumen, "terminé el esquema") {
			agenteInfo++
		}
	}
	if dePersona != 1 || agenteInfo != 1 {
		t.Errorf("el comentario de una persona es normal y el de un agente, info: %+v", ps)
	}
	// Descartada también es alta.
	m.publicar("acme", domain.EvEstadoCambiado, "ACME-001", persona, domain.PayloadEstado{De: "revision", A: "descartada"})
	m.sincronizar("s1")
	ps = m.pendientes("s1", 4)
	for _, a := range ps {
		if a.Clave == "columna" && (a.Prioridad != domain.PrioridadAlta || a.Cuenta != 2 || !strings.Contains(a.Resumen, "de «Por hacer» a «Descartada»")) {
			t.Errorf("las dos columnas se agrupan y manda la última: %+v", a)
		}
	}
}

// Lo que la propia sesión hace no es aviso para ella.
func TestLosEventosPropiosNoSonAviso(t *testing.T) {
	m := nuevoMundo(t)
	m.alta("s1", "acme-ws", "acme", "ACME-001")
	m.publicar("acme", domain.EvBitacora, "ACME-001", domain.Autor{Tipo: domain.AutorAgente, ID: "s1"}, domain.PayloadTexto{Texto: "yo lo anoté"})
	m.publicar("acme", domain.EvDecision, "ACME-001", domain.Autor{Tipo: domain.AutorAgente, ID: "s1"}, domain.PayloadDecision{Que: "x", PorQue: "y"})
	m.nada("s1")
}

// Una sesión no recibe avisos de otra tarjeta, ni de otro tablero, ni de otro workspace.
func TestUnaSesionSoloRecibeLoDeSuTarjeta(t *testing.T) {
	m := nuevoMundo(t)
	m.alta("s1", "acme-ws", "acme", "ACME-001")
	m.alta("s2", "acme-ws", "acme", "ACME-002")
	m.alta("s3", "beta-ws", "beta", "BETA-001")
	m.spec("ACME-001", "cambio de spec")
	m.pendientes("s1", 1)
	m.nada("s2")
	m.nada("s3")

	// Y al revés: lo de BETA-001 no llega a las de acme.
	m.publicar("beta", domain.EvSpecActualizada, "BETA-001", persona, domain.SpecEntrada{Que: "otra"})
	m.pendientes("s3", 1)
	m.pendientes("s1", 1)
	m.nada("s2")
	m.sincronizar("s1")

	// Dos sesiones sobre la misma tarjeta reciben cada una el suyo, en su propia cuenta.
	m.alta("s4", "acme-ws", "acme", "ACME-001")
	m.spec("ACME-001", "otro cambio")
	m.pendientes("s4", 1)
	m.sincronizar("s1") // la cuenta se ve cuando la sesión procesó el segundo evento
	if ps := m.pendientes("s1", 1); ps[0].Cuenta != 2 {
		t.Fatalf("s1 acumula: %+v", ps[0])
	}
}

// Entregar da lo pendiente una sola vez; la memoria queda marcada.
func TestEntregarUnaSolaVez(t *testing.T) {
	m := nuevoMundo(t)
	m.alta("s1", "acme-ws", "acme", "ACME-001")
	m.spec("ACME-001", "v2")
	m.pendientes("s1", 1)
	e, err := m.c.Entregar(m.ctx, "s1", Opciones{})
	if err != nil || len(e.Completos) != 1 {
		t.Fatalf("%+v %v", e, err)
	}
	if e2, _ := m.c.Entregar(m.ctx, "s1", Opciones{}); !e2.Vacia() {
		t.Fatalf("lo entregado no vuelve: %+v", e2)
	}
	if _, err := m.c.Entregar(m.ctx, "no-la-sigo", Opciones{}); err == nil {
		t.Fatal("una sesión desconocida es un error")
	}
	// Un aviso nuevo con la misma clave, ya entregado el anterior, es otro aviso.
	m.spec("ACME-001", "v3")
	ps := m.pendientes("s1", 1)
	if ps[0].Cuenta != 1 {
		t.Fatalf("lo entregado no se fusiona con lo nuevo: %+v", ps[0])
	}
}

// Pendientes no da por entregado; MarcarEntregados sí.
func TestPendientesNoEntregaHastaConfirmar(t *testing.T) {
	m := nuevoMundo(t)
	m.alta("s1", "acme-ws", "acme", "ACME-001")
	m.spec("ACME-001", "v2")
	m.pendientes("s1", 1)
	for i := 0; i < 2; i++ {
		e, err := m.c.Pendientes(m.ctx, "s1", Opciones{})
		if err != nil || len(e.Completos) != 1 {
			t.Fatalf("consultar no consume (vuelta %d): %+v %v", i, e, err)
		}
	}
	e, _ := m.c.Pendientes(m.ctx, "s1", Opciones{})
	if n, err := m.c.MarcarEntregados(m.ctx, "s1", ids(e.Completos), nil); err != nil || n != 1 {
		t.Fatalf("%d %v", n, err)
	}
	if e2, _ := m.c.Pendientes(m.ctx, "s1", Opciones{}); !e2.Vacia() {
		t.Fatalf("%+v", e2)
	}
	if n, _ := m.c.MarcarEntregados(m.ctx, "s1", ids(e.Completos), nil); n != 0 {
		t.Fatalf("confirmar dos veces no cuenta: %d", n)
	}
}

// El aviso de spec que la sesión ya recibió por otro camino no se repite: queda
// como entregado (sin gastar cuota) y sigue en los cambios.
func TestSpecYaVistaPorLaSesionNoSeRepite(t *testing.T) {
	m := nuevoMundo(t)
	m.alta("s1", "acme-ws", "acme", "ACME-001")
	m.spec("ACME-001", "v2")
	m.pendientes("s1", 1)
	e, err := m.c.Entregar(m.ctx, "s1", Opciones{Vista: Vista{SpecVista: 2}})
	if err != nil || !e.Vacia() {
		t.Fatalf("la sesión ya está en la v2: %+v %v", e, err)
	}
	m.pendientes("s1", 0)
	hist, _ := m.c.Cambios(m.ctx, "s1", t0, 0)
	if len(hist) != 1 || hist[0].Entregado.IsZero() || !hist[0].Resumido {
		t.Fatalf("queda como entregado por otro camino: %+v", hist)
	}
	mem, _ := m.mem.De("acme-ws")
	if n, _ := mem.ContarAvisosEntregados(m.ctx, "s1", t0); n != 0 {
		t.Fatalf("no gasta la cuota de la hora: %d", n)
	}
}

// 8 avisos en una hora: 6 enteros y 2 resumidos; el detalle sigue en los cambios.
func TestOchoAvisosEnUnaHoraEnElServicio(t *testing.T) {
	m := nuevoMundo(t)
	m.alta("s1", "acme-ws", "acme", "ACME-001")
	for i := 1; i <= 8; i++ {
		m.publicar("acme", domain.EvDecision, "ACME-001", persona, domain.PayloadDecision{Que: fmt.Sprint("decisión ", i), PorQue: "porque sí"})
		m.avanzar(time.Minute)
	}
	m.pendientes("s1", 8)
	e, err := m.c.Entregar(m.ctx, "s1", Opciones{})
	if err != nil || len(e.Completos) != 6 || len(e.Resumidos) != 2 {
		t.Fatalf("completos %d, resumidos %d (%v)", len(e.Completos), len(e.Resumidos), err)
	}
	if hist, _ := m.c.Cambios(m.ctx, "s1", t0, 0); len(hist) != 8 {
		t.Fatalf("los cambios traen los 8, también los resumidos: %d", len(hist))
	}
	// Nada más queda pendiente: lo resumido se dio por entregado en su línea.
	m.pendientes("s1", 0)

	// Otros 3 en la misma hora: la cuota (6) ya está gastada, todo va resumido.
	for i := 9; i <= 11; i++ {
		m.publicar("acme", domain.EvDecision, "ACME-001", persona, domain.PayloadDecision{Que: fmt.Sprint("decisión ", i), PorQue: "x"})
	}
	m.pendientes("s1", 3)
	e, _ = m.c.Entregar(m.ctx, "s1", Opciones{})
	if len(e.Completos) != 0 || len(e.Resumidos) != 3 {
		t.Fatalf("sin cuota: %d/%d", len(e.Completos), len(e.Resumidos))
	}
	// Pasada la hora, la cuota se renueva.
	m.avanzar(2 * time.Hour)
	m.publicar("acme", domain.EvDecision, "ACME-001", persona, domain.PayloadDecision{Que: "decisión 12", PorQue: "x"})
	m.pendientes("s1", 1)
	if e, _ := m.c.Entregar(m.ctx, "s1", Opciones{}); len(e.Completos) != 1 || len(e.Resumidos) != 0 {
		t.Fatalf("cuota renovada: %d/%d", len(e.Completos), len(e.Resumidos))
	}
}

func TestBajaDescartaLoPendienteYDejaDeEscuchar(t *testing.T) {
	m := nuevoMundo(t)
	m.alta("s1", "acme-ws", "acme", "ACME-001")
	m.spec("ACME-001", "v2")
	m.pendientes("s1", 1)
	m.c.Baja("s1")
	if _, ok := m.c.Alcance("s1"); ok {
		t.Fatal("ya no la sigue")
	}
	mem, _ := m.mem.De("acme-ws")
	if ps, _ := mem.AvisosPendientes(m.ctx, "s1"); len(ps) != 0 {
		t.Fatalf("lo pendiente se descarta: %+v", ps)
	}
	m.spec("ACME-001", "v3")
	time.Sleep(50 * time.Millisecond)
	if as, _ := mem.AvisosDesde(m.ctx, "s1", time.Time{}, 0); len(as) != 0 {
		t.Fatalf("tras la baja no llegan avisos: %+v", as)
	}
}

func TestAltaConOtroAlcanceReemplazaYElMismoNoDuplica(t *testing.T) {
	m := nuevoMundo(t)
	m.alta("s1", "acme-ws", "acme", "ACME-001")
	m.alta("s1", "acme-ws", "acme", "ACME-001") // idempotente
	m.spec("ACME-001", "v2")
	if ps := m.pendientes("s1", 1); ps[0].Cuenta != 1 {
		t.Fatalf("un cambio, un aviso (con dos suscriptores sería 2): %+v", ps[0])
	}
	m.alta("s1", "acme-ws", "acme", "ACME-002") // cambia de tarjeta: lo de la anterior ya no vale
	m.pendientes("s1", 0)
	m.spec("ACME-001", "v3")
	m.spec("ACME-002", "v2")
	m.sincronizar("s1")
	ps := m.pendientes("s1", 1)
	if ps[0].Ref != "ACME-002" || ps[0].Cuenta != 1 {
		t.Fatalf("solo cuenta la tarjeta nueva: %+v", ps)
	}
}

func TestAltaInvalida(t *testing.T) {
	m := nuevoMundo(t)
	for nombre, a := range map[string]Alcance{
		"sin sesión":             {Workspace: "w"},
		"sin workspace":          {Sesion: "s"},
		"tarjeta sin tablero":    {Sesion: "s", Workspace: "w", Tarjeta: "ACME-001"},
		"workspace que no sirve": {Sesion: "s", Workspace: "../x"},
	} {
		if err := m.c.Alta(a); err == nil {
			t.Errorf("%s debe rechazarse", nombre)
		}
	}
	sin := &Canal{}
	if err := sin.Alta(Alcance{Sesion: "s", Workspace: "w"}); err != ErrSinMemoria {
		t.Fatalf("sin memoria: %v", err)
	}
	sin.Cerrar()
}

// ---- Hilo ----

func TestUnaSesionDeUnHiloRecibeLoQueAnotanLasOtras(t *testing.T) {
	m := nuevoMundo(t)
	m.alta("s1", "acme-ws", "", "", func(a *Alcance) { a.Hilo = "checkout-1" })
	m.alta("s2", "acme-ws", "", "", func(a *Alcance) { a.Hilo = "checkout-1" })
	m.alta("s3", "acme-ws", "", "", func(a *Alcance) { a.Hilo = "otro-hilo" })
	m.alta("s4", "beta-ws", "", "", func(a *Alcance) { a.Hilo = "checkout-1" })
	o := domain.Observacion{ID: "o1", Workspace: "acme-ws", TS: t0, Autor: domain.AutorObsAgente("s1"), Tipo: domain.ObsDecision,
		Titulo: "usar cola", Hilo: "checkout-1", Sesion: "s1"}
	m.c.AlObservar(o)
	ps := m.pendientes("s2", 1)
	if ps[0].Tipo != domain.AvisoTipoDecision || !strings.Contains(ps[0].Resumen, "usar cola") || ps[0].Prioridad != domain.PrioridadNormal {
		t.Fatalf("%+v", ps[0])
	}
	m.nada("s1") // la autora no se avisa a sí misma
	// Tampoco lo que se anota a nombre de su sesión (una persona desde la interfaz, el cierre…).
	m.c.AlObservar(domain.Observacion{ID: "o1b", Workspace: "acme-ws", TS: t0, Autor: domain.AutorObsPersona, Tipo: domain.ObsNota, Titulo: "desde la sesión", Hilo: "checkout-1", Sesion: "s1"})
	m.pendientes("s2", 2)
	m.nada("s1")
	m.nada("s3") // otro hilo
	m.nada("s4") // otro workspace
	// Una nota de un agente es info; el cierre y los commits no son comentarios.
	m.c.AlObservar(domain.Observacion{ID: "o2", Workspace: "acme-ws", TS: t0, Autor: domain.AutorObsAgente("s1"), Tipo: domain.ObsNota, Titulo: "probé X", Hilo: "checkout-1", Sesion: "s1"})
	m.c.AlObservar(domain.Observacion{ID: "o3", Workspace: "acme-ws", TS: t0, Autor: domain.AutorObsCierre, Tipo: domain.ObsNota, Titulo: "cierre", Hilo: "checkout-1"})
	ps = m.pendientes("s2", 3)
	for _, a := range ps {
		if a.Tipo == domain.AvisoTipoComentario && a.Prioridad == domain.PrioridadNormal && !strings.Contains(a.Resumen, "desde la sesión") {
			t.Fatalf("la nota de un agente es info: %+v", a)
		}
	}
}

func TestElHiloActualPuedeCambiarDuranteLaSesion(t *testing.T) {
	m := nuevoMundo(t)
	hilo := "a"
	m.alta("s1", "acme-ws", "", "", func(a *Alcance) { a.HiloActual = func() string { return hilo } })
	obs := func(id string) domain.Observacion {
		return domain.Observacion{ID: id, Workspace: "acme-ws", TS: t0, Autor: domain.AutorObsPersona, Tipo: domain.ObsDecision, Titulo: "x", Hilo: "b"}
	}
	m.c.AlObservar(obs("o1"))
	m.nada("s1")
	hilo = "b"
	m.c.AlObservar(obs("o2"))
	m.pendientes("s1", 1)
}

// ---- Sensor ----

type estadosFalsos struct {
	mu  sync.Mutex
	chs []chan pty.CambioEstado
}

func (e *estadosFalsos) SuscribirEstados() (<-chan pty.CambioEstado, func()) {
	ch := make(chan pty.CambioEstado, 16)
	e.mu.Lock()
	e.chs = append(e.chs, ch)
	e.mu.Unlock()
	return ch, func() {}
}

func (e *estadosFalsos) emitir(c pty.CambioEstado) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, ch := range e.chs {
		ch <- c
	}
}

func codigo(n int) *int { return &n }

func TestElSensorLlevaLoDeLasOtrasTerminalesDelWorkspace(t *testing.T) {
	m := nuevoMundo(t)
	es := &estadosFalsos{}
	m.c.Terminales = es
	m.c.WorkspaceDe = func(i pty.Info) string {
		if strings.HasPrefix(i.ID, "b-") {
			return "beta-ws"
		}
		return "acme-ws"
	}
	m.alta("s1", "acme-ws", "acme", "ACME-001", func(a *Alcance) { a.Terminal = "a-propia" })
	m.alta("s2", "beta-ws", "beta", "BETA-001")

	corriendo := sensor.EstadoTerminal{Comando: "make", Fase: sensor.FaseCorriendo}
	fallo := sensor.EstadoTerminal{Comando: "make", Fase: sensor.FaseTermino, Codigo: codigo(2)}
	es.emitir(pty.CambioEstado{Terminal: pty.Info{ID: "a-otra", Viva: true}, Estado: corriendo})
	es.emitir(pty.CambioEstado{Terminal: pty.Info{ID: "a-otra", Viva: true}, Estado: fallo})
	ps := m.pendientes("s1", 1)
	if ps[0].Tipo != domain.AvisoTipoTerminal || ps[0].Prioridad != domain.PrioridadInfo || ps[0].Clave != "terminal:a-otra" ||
		!strings.Contains(ps[0].Resumen, "«make» terminó con error (código 2)") {
		t.Fatalf("%+v", ps[0])
	}
	// La terminal de otro workspace no le llega a s1, y la de s1 no le avisa a s1.
	es.emitir(pty.CambioEstado{Terminal: pty.Info{ID: "b-x", Viva: true}, Estado: corriendo})
	es.emitir(pty.CambioEstado{Terminal: pty.Info{ID: "b-x", Viva: true}, Estado: fallo})
	es.emitir(pty.CambioEstado{Terminal: pty.Info{ID: "a-propia", Viva: true}, Estado: corriendo})
	es.emitir(pty.CambioEstado{Terminal: pty.Info{ID: "a-propia", Viva: true}, Estado: fallo})
	m.pendientes("s2", 1) // la de su workspace sí
	time.Sleep(50 * time.Millisecond)
	m.pendientes("s1", 1)

	// Un agente bloqueado en otra terminal; un comando que sale bien y corto no avisa.
	es.emitir(pty.CambioEstado{Terminal: pty.Info{ID: "a-agente", Viva: true}, Estado: sensor.EstadoTerminal{Agente: sensor.AgenteBloqueo, Motivo: "permission", Detalle: "rm -rf build"}})
	es.emitir(pty.CambioEstado{Terminal: pty.Info{ID: "a-otra", Viva: true}, Estado: corriendo})
	es.emitir(pty.CambioEstado{Terminal: pty.Info{ID: "a-otra", Viva: true}, Estado: sensor.EstadoTerminal{Comando: "ls", Fase: sensor.FaseTermino, Codigo: codigo(0)}})
	ps = m.pendientes("s1", 2)
	if !strings.Contains(ps[1].Resumen, "bloqueado esperando: rm -rf build") {
		t.Fatalf("%+v", ps)
	}
	// Un comando largo que termina bien también se cuenta.
	es.emitir(pty.CambioEstado{Terminal: pty.Info{ID: "a-larga", Viva: true}, Estado: corriendo})
	es.emitir(pty.CambioEstado{Terminal: pty.Info{ID: "a-larga", Viva: true}, Estado: sensor.EstadoTerminal{Comando: "make", Fase: sensor.FaseTermino, Largo: true}})
	ps = m.pendientes("s1", 3)
	if !strings.Contains(ps[2].Resumen, "un comando largo") {
		t.Fatalf("%+v", ps)
	}
}

func TestTrasCerrarNoSeSigueNada(t *testing.T) {
	m := nuevoMundo(t)
	m.alta("s1", "acme-ws", "acme", "ACME-001")
	m.c.Cerrar()
	if err := m.c.Alta(Alcance{Sesion: "s2", Workspace: "acme-ws"}); err != ErrCerrado {
		t.Fatalf("un canal cerrado no admite altas: %v", err)
	}
}

// Cambiar de hilo a mitad de la sesión no es cambiar de alcance: lo pendiente de
// la tarjeta (aquí, la revisión) sigue ahí aunque el siguiente mensaje repita el
// Alta con el hilo nuevo.
func TestCambiarDeHiloNoDescartaLoPendiente(t *testing.T) {
	m := nuevoMundo(t)
	conHilo := func(h string) func(*Alcance) { return func(a *Alcance) { a.Hilo = h } }
	m.alta("s1", "acme-ws", "acme", "ACME-001", conHilo("h1"))
	m.publicar("acme", domain.EvEstadoCambiado, "ACME-001", persona, domain.PayloadEstado{De: "por-hacer", A: "revision"})
	m.pendientes("s1", 1)

	m.alta("s1", "acme-ws", "acme", "ACME-001", conHilo("h2")) // el siguiente UserPromptSubmit
	if al, _ := m.c.Alcance("s1"); al.Hilo != "h2" {
		t.Fatalf("el alcance se refresca con el hilo nuevo: %+v", al)
	}
	m.pendientes("s1", 1)
	e, err := m.c.Entregar(m.ctx, "s1", Opciones{})
	if err != nil || len(e.Completos) != 1 {
		t.Fatalf("el aviso sigue entregable tras cambiar de hilo: %+v %v", e, err)
	}
}

// hubLento hace esperar a Tablero hasta que dos llamadas coincidan: así dos Alta
// de la misma sesión preparan su suscriptor a la vez, sin carrera de tiempos.
type hubLento struct {
	Eventos
	mu     sync.Mutex
	llegan int
	listos chan struct{}
}

func (h *hubLento) Tablero(id string) (domain.Tablero, uint64, error) {
	h.mu.Lock()
	h.llegan++
	if h.llegan == 2 {
		close(h.listos)
	}
	h.mu.Unlock()
	select {
	case <-h.listos:
	case <-time.After(5 * time.Second):
	}
	return h.Eventos.Tablero(id)
}

// Dos Alta simultáneas de una misma sesión (el hook y la herramienta MCP) dejan
// un solo suscriptor: si quedara uno huérfano, cada evento contaría dos veces.
func TestAltasConcurrentesDeUnaSesionDejanUnSoloSuscriptor(t *testing.T) {
	m := nuevoMundo(t)
	m.c.Hub = &hubLento{Eventos: m.h, listos: make(chan struct{})}
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := m.c.Alta(Alcance{Sesion: "s1", Workspace: "acme-ws", Tablero: "acme", Tarjeta: "ACME-001"}); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	m.spec("ACME-001", "v2")
	if ps := m.pendientes("s1", 1); ps[0].Cuenta != 1 {
		t.Fatalf("un cambio, un aviso (con dos suscriptores sería 2): %+v", ps[0])
	}
}

// Una decisión con el qué y el porqué largos cabe en el resumen con las dos citas
// cerradas: el porqué usa solo lo que queda.
func TestDecisionLargaCierraLasCitas(t *testing.T) {
	m := nuevoMundo(t)
	m.alta("s1", "acme-ws", "acme", "ACME-001")
	m.publicar("acme", domain.EvDecision, "ACME-001", persona, domain.PayloadDecision{Que: strings.Repeat("q", 200), PorQue: strings.Repeat("p", 200)})
	r := m.pendientes("s1", 1)[0].Resumen
	if !strings.HasSuffix(r, "…»") || !strings.Contains(r, ". Porque «p") || strings.Count(r, "«") != 2 || strings.Count(r, "»") != 2 {
		t.Fatalf("resumen: %q", r)
	}
	if n := utf8.RuneCountInString(r); n > maxResumen {
		t.Fatalf("%d runas", n)
	}
}

// Si dos Alta del mismo alcance se cruzan, la segunda ve bajo el cerrojo que ya
// hay un suscriptor igual y no lo reemplaza: reemplazarlo descartaría lo que la
// sesión tenía pendiente (p. ej. de antes de reiniciar el daemon).
func TestAltasConcurrentesDelMismoAlcanceNoDescartanLoPendiente(t *testing.T) {
	m := nuevoMundo(t)
	mem, _ := m.mem.De("acme-ws")
	previo := Aviso{ID: "previo", Sesion: "s1", Tipo: domain.AvisoTipoOtro, Clave: "previo", Prioridad: domain.PrioridadNormal, Resumen: "de antes", Fecha: t0, Cuenta: 1}
	if err := mem.GuardarAvisoCanal(m.ctx, previo); err != nil {
		t.Fatal(err)
	}
	m.c.Hub = &hubLento{Eventos: m.h, listos: make(chan struct{})}
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := m.c.Alta(Alcance{Sesion: "s1", Workspace: "acme-ws", Tablero: "acme", Tarjeta: "ACME-001"}); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if ps := m.pendientes("s1", 1); ps[0].ID != "previo" {
		t.Fatalf("sigue pendiente lo de antes: %+v", ps)
	}
}

// Un «listo» repetido cuando lo último entregado ya fue «volvió a estar listo» no
// vuelve a avisar.
func TestEntornoListoRepetidoNoVuelveAAvisar(t *testing.T) {
	m := nuevoMundo(t)
	m.alta("s1", "acme-ws", "acme", "ACME-001")
	entorno := func(estado string) {
		m.publicar("acme", domain.EvEntornoCambiado, "ACME-001", sistema, domain.PayloadEntorno{Entorno: domain.Entorno{Slug: "acme-001", Estado: estado}})
	}
	entorno(domain.EntornoCaido)
	m.pendientes("s1", 1)
	if e, _ := m.c.Entregar(m.ctx, "s1", Opciones{}); len(e.Completos) != 1 {
		t.Fatalf("se entrega la caída: %+v", e)
	}
	entorno(domain.EntornoListo)
	m.pendientes("s1", 1)
	if e, _ := m.c.Entregar(m.ctx, "s1", Opciones{}); len(e.Completos) != 1 {
		t.Fatalf("se entrega que volvió: %+v", e)
	}
	entorno(domain.EntornoArrancando)
	entorno(domain.EntornoListo)
	m.sincronizar("s1")
	m.pendientes("s1", 0)
}

// Si la caída solo se entregó resumida (en la línea de resumen o vista con
// context_changes), la sesión igual se quedó con «cayó»: la vuelta se avisa.
func TestEntornoQueVuelveTrasEntregarLaCaidaResumidaAvisa(t *testing.T) {
	m := nuevoMundo(t)
	m.alta("s1", "acme-ws", "acme", "ACME-001")
	entorno := func(estado string) {
		m.publicar("acme", domain.EvEntornoCambiado, "ACME-001", sistema, domain.PayloadEntorno{Entorno: domain.Entorno{Slug: "acme-001", Estado: estado}})
	}
	entorno(domain.EntornoCaido)
	caida := m.pendientes("s1", 1)[0]
	if n, err := m.c.MarcarEntregados(m.ctx, "s1", nil, []string{caida.ID}); err != nil || n != 1 {
		t.Fatalf("marcar resumida: %d %v", n, err)
	}
	entorno(domain.EntornoListo)
	if ps := m.pendientes("s1", 1); ps[0].Datos != domain.EntornoListo {
		t.Fatalf("queda pendiente que volvió: %+v", ps[0])
	}
}
