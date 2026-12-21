package procesos

import (
	"context"
	"io"
	"sync/atomic"
	"testing"

	"github.com/antoniojosev/pm/client"

	adaptadorpm "github.com/antoniojosev/amnesia/internal/adapters/pm"
	"github.com/antoniojosev/amnesia/internal/adapters/pm/pmfake"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/entorno/contratos"
	"github.com/antoniojosev/amnesia/internal/entorno/contratos/fakes"
	puertosentorno "github.com/antoniojosev/amnesia/internal/entorno/puertos"
	"github.com/antoniojosev/amnesia/internal/integraciones"
)

const dueño = "amnesia/ws/T-1"

// escenario arma un selector de procesos con el pm falso y lo propio en memoria.
type escenario struct {
	pm       *pmfake.Servidor
	vivo     atomic.Bool
	modo     atomic.Value // string
	propio   *fakes.Ejecutar
	ejecutar *Ejecutar
}

func nuevo(t *testing.T, pmVivo bool, modo string, o ...pmfake.Opciones) *escenario {
	t.Helper()
	e := &escenario{pm: pmfake.Nuevo(t, o...), propio: &fakes.Ejecutar{}}
	e.vivo.Store(pmVivo)
	e.modo.Store(modo)
	cfg := Config{
		Modo: func(string) string { return e.modo.Load().(string) },
		EstadoPM: func(context.Context) integraciones.Estado {
			return integraciones.Estado{Disponible: e.vivo.Load()}
		},
	}
	e.ejecutar = &Ejecutar{
		Config: cfg, Propio: e.propio,
		PM: &adaptadorpm.Ejecutor{Cliente: e.pm.Cliente(), DirLogs: t.TempDir()},
	}
	return e
}

func spec(t *testing.T) contratos.Spec {
	return contratos.Spec{Nombre: "api", Dir: t.TempDir(), Cmd: []string{"x"}, Dueño: dueño}
}

func TestAutoUsaPmSiEstaYLoPropioSiNo(t *testing.T) {
	ctx := context.Background()
	e := nuevo(t, true, "auto")
	u, err := e.ejecutar.Arrancar(ctx, spec(t))
	if err != nil || !adaptadorpm.EsUnidadPM(u.ID) {
		t.Fatalf("con pm presente auto debe usar pm: %+v %v", u, err)
	}
	if n := len(e.pm.Runs()); n != 1 {
		t.Fatalf("pm debía tener el run: %d", n)
	}

	e.vivo.Store(false)
	u2, err := e.ejecutar.Arrancar(ctx, spec(t))
	if err != nil || adaptadorpm.EsUnidadPM(u2.ID) {
		t.Fatalf("con pm apagado auto usa lo propio: %+v %v", u2, err)
	}
	// Cada unidad se gobierna donde nació, aunque pm ya no esté «disponible».
	if st, err := e.ejecutar.Estado(ctx, u2.ID); err != nil || !st.Vivo {
		t.Fatalf("Estado propio: %+v %v", st, err)
	}
	if err := e.ejecutar.Parar(ctx, u.ID); err != nil {
		t.Fatalf("Parar de una unidad de pm: %v", err)
	}
	if n := len(e.pm.Runs()); n != 0 {
		t.Fatalf("pm debía haber parado el run: %d", n)
	}
}

func TestModoPropioIgnoraPmYModoPmSinPmCaeEnLoPropio(t *testing.T) {
	ctx := context.Background()
	e := nuevo(t, true, "propio")
	u, err := e.ejecutar.Arrancar(ctx, spec(t))
	if err != nil || adaptadorpm.EsUnidadPM(u.ID) || len(e.pm.Runs()) != 0 {
		t.Fatalf("propio no toca pm: %+v %v", u, err)
	}

	e = nuevo(t, false, "pm")
	u, err = e.ejecutar.Arrancar(ctx, spec(t))
	if err != nil || adaptadorpm.EsUnidadPM(u.ID) {
		t.Fatalf("se pidió pm pero no está: debe usar lo propio sin fallar: %+v %v", u, err)
	}
}

func TestSiPmCaeJustoAlArrancarSeUsaLoPropio(t *testing.T) {
	ctx := context.Background()
	e := nuevo(t, true, "auto") // la detección aún dice que pm vive...
	e.pm.Close()                // ...pero ya no responde
	u, err := e.ejecutar.Arrancar(ctx, spec(t))
	if err != nil || adaptadorpm.EsUnidadPM(u.ID) {
		t.Fatalf("debe caer en lo propio: %+v %v", u, err)
	}
}

func TestUnRechazoDePmNoSeDisimula(t *testing.T) {
	e := nuevo(t, true, "auto")
	sp := spec(t)
	sp.Env = map[string]string{"PM_OWNER": "x"} // reservada: pm responde 400
	if _, err := e.ejecutar.Arrancar(context.Background(), sp); err == nil {
		t.Fatal("un 400 de pm es un error real, no un motivo para usar lo propio")
	}
	if n := len(e.propio.Specs()); n != 0 {
		t.Fatalf("no debía arrancar nada propio: %d", n)
	}
}

func TestPararDueñoParaEnLasDosImplementaciones(t *testing.T) {
	ctx := context.Background()
	e := nuevo(t, true, "auto")
	up, _ := e.ejecutar.Arrancar(ctx, spec(t))
	e.vivo.Store(false)
	uo, _ := e.ejecutar.Arrancar(ctx, spec(t))
	e.vivo.Store(true)
	if err := e.ejecutar.PararDueño(ctx, dueño); err != nil {
		t.Fatal(err)
	}
	if st, _ := e.ejecutar.Estado(ctx, up.ID); st.Vivo {
		t.Error("la unidad de pm debía pararse")
	}
	if st, _ := e.ejecutar.Estado(ctx, uo.ID); st.Vivo {
		t.Error("la unidad propia debía pararse")
	}
}

func TestPararDueñoConPmApagadoParaLoPropioSinFallar(t *testing.T) {
	ctx := context.Background()
	e := nuevo(t, false, "auto")
	u, _ := e.ejecutar.Arrancar(ctx, spec(t))
	e.pm.Close()
	if err := e.ejecutar.PararDueño(ctx, dueño); err != nil {
		t.Fatalf("sin pm no debe fallar: %v", err)
	}
	if st, _ := e.ejecutar.Estado(ctx, u.ID); st.Vivo {
		t.Error("lo propio debía pararse")
	}
}

func TestModoPorWorkspace(t *testing.T) {
	ctx := context.Background()
	e := nuevo(t, true, "auto")
	e.ejecutar.Modo = func(ws string) string {
		if ws == "ws" {
			return "propio"
		}
		return "auto"
	}
	u, _ := e.ejecutar.Arrancar(ctx, spec(t))
	if adaptadorpm.EsUnidadPM(u.ID) {
		t.Error("el workspace ws pide lo propio")
	}
	sp := spec(t)
	sp.Dueño = "amnesia/otro/T-9"
	u, _ = e.ejecutar.Arrancar(ctx, sp)
	if !adaptadorpm.EsUnidadPM(u.ID) {
		t.Error("el otro workspace usa auto y pm está")
	}
}

func TestPuertosYDescubrirSiguenElMismoCriterio(t *testing.T) {
	ctx := context.Background()
	s := pmfake.Nuevo(t)
	var vivo atomic.Bool
	vivo.Store(true)
	cfg := Config{EstadoPM: func(context.Context) integraciones.Estado { return integraciones.Estado{Disponible: vivo.Load()} }}
	propio := puertosentorno.Nuevo(puertosentorno.Config{})
	p := &Puertos{Config: cfg, Propio: propio, PM: &adaptadorpm.Puertos{Cliente: s.Cliente(), Propio: propio}}

	ps, err := p.Reservar(ctx, dueño, 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	if ls, _ := s.Cliente().Leases.List(ctx, adaptadorpm.DueñoPM(dueño)); len(ls) != 1 {
		t.Fatalf("con pm presente se refleja el arriendo: %+v", ls)
	}
	if err := p.Publicar(ctx, "t-1.localhost", ps[0]); err != nil {
		t.Fatal(err)
	}
	if rs, _ := s.Cliente().Routes.List(ctx); len(rs) != 1 {
		t.Fatalf("con pm presente se publica la ruta: %+v", rs)
	}
	if err := p.Liberar(ctx, dueño); err != nil {
		t.Fatal(err)
	}
	if ls, _ := s.Cliente().Leases.List(ctx, ""); len(ls) != 0 {
		t.Fatalf("Liberar suelta el arriendo: %+v", ls)
	}

	vivo.Store(false)
	ps, err = p.Reservar(ctx, dueño, 1, 0)
	if err != nil || len(ps) != 1 {
		t.Fatalf("sin pm Reservar usa lo propio: %v %v", ps, err)
	}
	if ls, _ := s.Cliente().Leases.List(ctx, ""); len(ls) != 0 {
		t.Fatalf("sin pm no se tocan sus arriendos: %+v", ls)
	}
	if err := p.Publicar(ctx, "t-1.localhost", ps[0]); err != nil {
		t.Fatal(err)
	}
	if d, ok := propio.Destino("t-1"); !ok || d != ps[0] {
		t.Fatal("el proxy del daemon enruta igual")
	}

	// Descubrir: con pm suma su atribución y los avisos; sin él, lo propio tal cual.
	s.AgregarFila(client.Row{Name: "?", Port: 7000, Status: "unclaimed", PID: 9, Owner: adaptadorpm.DueñoPM(dueño), Cmd: "x"})
	base := &fakes.Descubrir{Resultado: []domain.Miembro{{PID: 1, Origen: domain.OrigenTerminal}}}
	d := &Descubrir{Config: cfg, Propio: base, PM: &adaptadorpm.Descubrir{Cliente: s.Cliente(), Propio: base}}
	ms, err := d.Miembros(ctx, contratos.Busqueda{Dueño: dueño})
	if err != nil || len(ms) != 1 {
		t.Fatalf("sin pm solo lo propio: %+v %v", ms, err)
	}
	vivo.Store(true)
	o, err := d.Observar(ctx, contratos.Busqueda{Dueño: dueño})
	if err != nil || len(o.Miembros) != 2 {
		t.Fatalf("con pm suma lo que atribuye: %+v %v", o, err)
	}
}

// La reserva se hizo por pm (auto); si luego el workspace pasa a «propio», o
// pm cambia de estado, Liberar sigue soltando lo de pm: no quedan arriendos ni
// rutas huérfanos.
func TestLiberarSueltaLoDePmAunqueLaConfiguracionCambie(t *testing.T) {
	ctx := context.Background()
	s := pmfake.Nuevo(t)
	var modo atomic.Value
	modo.Store("auto")
	cfg := Config{
		Modo:     func(string) string { return modo.Load().(string) },
		EstadoPM: func(context.Context) integraciones.Estado { return integraciones.Estado{Disponible: true} },
	}
	propio := puertosentorno.Nuevo(puertosentorno.Config{})
	p := &Puertos{Config: cfg, Propio: propio, PM: &adaptadorpm.Puertos{Cliente: s.Cliente(), Propio: propio}}
	ps, err := p.Reservar(ctx, dueño, 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Publicar(ctx, "t-1.localhost", ps[0]); err != nil {
		t.Fatal(err)
	}
	modo.Store("propio")
	if err := p.Liberar(ctx, dueño); err != nil {
		t.Fatal(err)
	}
	if ls, _ := s.Cliente().Leases.List(ctx, ""); len(ls) != 0 {
		t.Fatalf("quedaron arriendos en pm: %+v", ls)
	}
	if rs, _ := s.Cliente().Routes.List(ctx); len(rs) != 0 {
		t.Fatalf("quedaron rutas en pm: %+v", rs)
	}
	if got := propio.Reservados(dueño); len(got) != 0 {
		t.Fatalf("quedó la reserva propia: %v", got)
	}
}

// Con pm apagado Liberar suelta lo propio sin error.
func TestLiberarSinPmSueltaLoPropio(t *testing.T) {
	ctx := context.Background()
	s := pmfake.Nuevo(t)
	cfg := Config{EstadoPM: func(context.Context) integraciones.Estado { return integraciones.Estado{} }}
	propio := puertosentorno.Nuevo(puertosentorno.Config{})
	p := &Puertos{Config: cfg, Propio: propio, PM: &adaptadorpm.Puertos{Cliente: s.Cliente(), Propio: propio}}
	if _, err := p.Reservar(ctx, dueño, 1, 0); err != nil {
		t.Fatal(err)
	}
	if err := p.Liberar(ctx, dueño); err != nil {
		t.Fatal(err)
	}
	if got := propio.Reservados(dueño); len(got) != 0 {
		t.Fatalf("quedó la reserva propia: %v", got)
	}
}

func TestSinAdaptadorNuncaSeUsaPm(t *testing.T) {
	ctx := context.Background()
	cfg := Config{EstadoPM: func(context.Context) integraciones.Estado { return integraciones.Estado{Disponible: true} }}
	e := &Ejecutar{Config: cfg, Propio: &fakes.Ejecutar{}}
	u, err := e.Arrancar(ctx, contratos.Spec{Dir: "/", Cmd: []string{"x"}, Dueño: dueño})
	if err != nil || adaptadorpm.EsUnidadPM(u.ID) {
		t.Fatalf("%+v %v", u, err)
	}
	rc, err := e.Logs(ctx, u.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.ReadAll(rc)
	// Un selector vacío decide «auto» sin pm.
	if (Config{}).UsaPM(ctx, "") {
		t.Error("sin estado de pm no se usa pm")
	}
}
