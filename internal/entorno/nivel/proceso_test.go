package nivel

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/entorno/contratos"
	"github.com/antoniojosev/amnesia/internal/entorno/ejecutar"
	"github.com/antoniojosev/amnesia/internal/entorno/manifiesto"
	"github.com/antoniojosev/amnesia/internal/entorno/readiness"
)

// TestMain deja que el binario de pruebas haga de «app» real: un servidor HTTP
// que tarda en estar sano. El nivel lo lanza como proceso de verdad.
func TestMain(m *testing.M) {
	if modo := os.Getenv("NIVEL_TEST_APP"); modo != "" {
		app(modo)
		return
	}
	os.Exit(m.Run())
}

func app(modo string) {
	puerto := os.Getenv("PORT")
	demora := 400 * time.Millisecond
	ini := time.Now()
	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, _ *http.Request) {
		if time.Since(ini) < demora {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	ln, err := net.Listen("tcp", "127.0.0.1:"+puerto)
	if err != nil {
		fmt.Fprintln(os.Stderr, "Fatal error:", err)
		os.Exit(1)
	}
	fmt.Println("app lista en", puerto)
	_ = http.Serve(ln, mux)
}

func requiereSh(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("las pruebas lanzan procesos con sh")
	}
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no hay sh")
	}
}

func ejecutor(t *testing.T) *ejecutar.Ejecutor {
	t.Helper()
	e, err := ejecutar.Nuevo(ejecutar.Config{
		Dir: t.TempDir(), Gracia: 300 * time.Millisecond,
		Capacidades: &ejecutar.Capacidades{Motivo: "prueba sin systemd"},
	})
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func puertoLibre(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

func manif(comando string, app *manifiesto.App) manifiesto.Manifiesto {
	return manifiesto.Manifiesto{Nivel: manifiesto.NivelProceso, Comando: comando, App: app}
}

// arrancar lanza el pedido y se asegura de apagar todo al terminar la prueba.
func arrancar(t *testing.T, p *Proceso, ped Pedido) *Corrida {
	t.Helper()
	if ped.Raiz == "" {
		ped.Raiz = t.TempDir()
	}
	if ped.Nombre == "" {
		ped.Nombre = "web"
	}
	c, err := p.Arrancar(context.Background(), ped)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Parar(context.Background()) })
	return c
}

func esperar(t *testing.T, c *Corrida, tope time.Duration) readiness.Resultado {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), tope)
	defer cancel()
	r, err := c.Esperar(ctx)
	if err != nil {
		t.Fatalf("seguía arrancando tras %v: %+v", tope, r)
	}
	return r
}

func log(t *testing.T, e *ejecutar.Ejecutor, c *Corrida) string {
	t.Helper()
	rc, err := e.Logs(context.Background(), c.Unidad.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer rc.Close()
	b, _ := io.ReadAll(rc)
	return string(b)
}

func vivo(t *testing.T, e *ejecutar.Ejecutor, c *Corrida) bool {
	t.Helper()
	st, err := e.Estado(context.Background(), c.Unidad.ID)
	return err == nil && st.Vivo
}

// El criterio del hito: un proceso que imprime «Fatal error» pasa a caído en menos de 2 s.
func TestFatalErrorPasaACaidoEnMenosDeDosSegundos(t *testing.T) {
	requiereSh(t)
	e := ejecutor(t)
	// El proceso sigue vivo después de imprimir: lo delata el log, no su salida.
	ini := time.Now()
	c := arrancar(t, NuevoProceso(e), Pedido{Manifiesto: manif(`sh -c 'echo Fatal error: no hay base de datos; sleep 30'`, nil)})
	r := esperar(t, c, 5*time.Second)
	if d := time.Since(ini); d >= 2*time.Second {
		t.Errorf("tardó %v en caer", d)
	}
	if r.Estado != domain.EntornoCaido || !strings.Contains(r.Motivo, "Fatal error") {
		t.Fatalf("r = %+v", r)
	}
	if got := c.Estado(); got != r {
		t.Errorf("Estado() = %+v", got)
	}
}

func TestProcesoQueSaleCaeConSuCodigo(t *testing.T) {
	requiereSh(t)
	c := arrancar(t, NuevoProceso(ejecutor(t)), Pedido{Manifiesto: manif(`sh -c 'echo boom; exit 7'`, nil)})
	r := esperar(t, c, 5*time.Second)
	if r.Estado != domain.EntornoCaido || !strings.Contains(r.Motivo, "7") {
		t.Fatalf("r = %+v", r)
	}
}

// El criterio del hito: un proceso con /health pasa a listo.
func TestSaludHTTPPasaAListo(t *testing.T) {
	requiereSh(t)
	e := ejecutor(t)
	puerto := puertoLibre(t)
	var mu sync.Mutex
	var estados []string
	c := arrancar(t, NuevoProceso(e), Pedido{
		Manifiesto: manif(strconv.Quote(os.Args[0]), &manifiesto.App{Listo: "/health"}),
		Env:        map[string]string{"NIVEL_TEST_APP": "salud"},
		Puerto:     puerto,
		AlCambiar: func(r readiness.Resultado) {
			mu.Lock()
			estados = append(estados, r.Estado)
			mu.Unlock()
		},
	})
	if r := c.Estado(); r.Estado != domain.EntornoArrancando {
		t.Fatalf("recién arrancado = %+v", r)
	}
	r := esperar(t, c, 10*time.Second)
	if r.Estado != domain.EntornoListo || !strings.Contains(r.Motivo, "/health") {
		t.Fatalf("r = %+v\n%s", r, log(t, e, c))
	}
	if !strings.Contains(log(t, e, c), "app lista en "+strconv.Itoa(puerto)) {
		t.Errorf("PORT no llegó al proceso:\n%s", log(t, e, c))
	}

	if err := c.Parar(context.Background()); err != nil {
		t.Fatal(err)
	}
	if vivo(t, e, c) {
		t.Fatal("Parar dejó el proceso vivo")
	}
	if got := c.Estado().Estado; got != domain.EntornoApagado {
		t.Fatalf("tras parar = %q", got)
	}
	mu.Lock()
	defer mu.Unlock()
	if want := "listo,apagado"; strings.Join(estados, ",") != want {
		t.Fatalf("cambios = %v, quería %s", estados, want)
	}
}

func TestPuertoAbiertoPasaAListo(t *testing.T) {
	requiereSh(t)
	puerto := puertoLibre(t)
	c := arrancar(t, NuevoProceso(ejecutor(t)), Pedido{
		Manifiesto: manif(strconv.Quote(os.Args[0]), nil),
		Env:        map[string]string{"NIVEL_TEST_APP": "puerto"},
		Puerto:     puerto,
	})
	r := esperar(t, c, 10*time.Second)
	if r.Estado != domain.EntornoListo || !strings.Contains(r.Motivo, strconv.Itoa(puerto)) {
		t.Fatalf("r = %+v", r)
	}
}

func TestPuertoDelManifiestoSiElPedidoNoLoTrae(t *testing.T) {
	requiereSh(t)
	puerto := puertoLibre(t)
	// El stack escucha en el puerto de su manifiesto sin que nadie le pase PORT.
	c := arrancar(t, NuevoProceso(ejecutor(t)), Pedido{
		Manifiesto: manif(strconv.Quote(os.Args[0]), &manifiesto.App{Puerto: puerto}),
		Env:        map[string]string{"NIVEL_TEST_APP": "puerto", "PORT": strconv.Itoa(puerto)},
	})
	if r := esperar(t, c, 10*time.Second); r.Estado != domain.EntornoListo {
		t.Fatalf("r = %+v", r)
	}
}

func TestPatronDeLogPasaAListo(t *testing.T) {
	requiereSh(t)
	c := arrancar(t, NuevoProceso(ejecutor(t)), Pedido{
		Manifiesto: manif(`sh -c 'sleep 0.3; echo "Listening on :8080"; sleep 30'`, &manifiesto.App{ListoLog: `Listening on :\d+`}),
	})
	r := esperar(t, c, 5*time.Second)
	if r.Estado != domain.EntornoListo {
		t.Fatalf("r = %+v", r)
	}
}

func TestPatronDeFallaDelManifiesto(t *testing.T) {
	requiereSh(t)
	c := arrancar(t, NuevoProceso(ejecutor(t)), Pedido{
		Manifiesto: manif(`sh -c 'echo Se acabó el queso; sleep 30'`, &manifiesto.App{Falla: `acabó el queso`}),
	})
	r := esperar(t, c, 5*time.Second)
	if r.Estado != domain.EntornoCaido || !strings.Contains(r.Motivo, "manifiesto") {
		t.Fatalf("r = %+v", r)
	}
}

func TestSinSenalesBastaQueViva(t *testing.T) {
	requiereSh(t)
	raiz := t.TempDir()
	if err := os.MkdirAll(filepath.Join(raiz, "api"), 0o755); err != nil {
		t.Fatal(err)
	}
	e := ejecutor(t)
	m := manif(`sh -c 'pwd; echo PORT=$PORT; sleep 30'`, nil)
	m.Dir = "api"
	c := arrancar(t, NuevoProceso(e), Pedido{Raiz: raiz, Manifiesto: m, Puerto: 0})
	if r := esperar(t, c, 5*time.Second); r.Estado != domain.EntornoListo {
		t.Fatalf("r = %+v", r)
	}
	real, _ := filepath.EvalSymlinks(filepath.Join(raiz, "api"))
	l := log(t, e, c)
	if !strings.Contains(l, real) {
		t.Errorf("el proceso no corrió en la subcarpeta Dir:\n%s", l)
	}
	if !strings.Contains(l, "PORT=\n") {
		t.Errorf("sin puerto no se debe inventar PORT:\n%s", l)
	}
}

func TestPortDelEntornoDeLaPersonaNoSePisa(t *testing.T) {
	requiereSh(t)
	e := ejecutor(t)
	c := arrancar(t, NuevoProceso(e), Pedido{
		Manifiesto: manif(`sh -c 'echo PORT=$PORT; sleep 30'`, nil),
		Env:        map[string]string{"PORT": "1234"}, Puerto: 4321,
		Sondas: &readiness.Sondas{Puerto: func(context.Context, int) bool { return true }},
	})
	esperar(t, c, 5*time.Second)
	if l := log(t, e, c); !strings.Contains(l, "PORT=1234") {
		t.Fatalf("log = %q", l)
	}
}

func TestParaYNoDejaHuerfanos(t *testing.T) {
	requiereSh(t)
	e := ejecutor(t)
	c := arrancar(t, NuevoProceso(e), Pedido{Manifiesto: manif(`sh -c 'sleep 300 & sleep 300 & wait'`, nil)})
	esperar(t, c, 5*time.Second)
	st, _ := e.Estado(context.Background(), c.Unidad.ID)
	if len(st.PIDs) < 3 {
		t.Fatalf("pids = %v", st.PIDs)
	}
	if err := c.Parar(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := c.Parar(context.Background()); err != nil { // idempotente
		t.Fatal(err)
	}
	if vivo(t, e, c) {
		t.Fatal("quedó vivo")
	}
}

func TestEsperarRespetaElContexto(t *testing.T) {
	requiereSh(t)
	c := arrancar(t, NuevoProceso(ejecutor(t)), Pedido{
		Manifiesto: manif(`sh -c 'sleep 30'`, &manifiesto.App{ListoLog: "nunca"}),
	})
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	r, err := c.Esperar(ctx)
	if !errors.Is(err, context.DeadlineExceeded) || r.Estado != domain.EntornoArrancando {
		t.Fatalf("r = %+v err = %v", r, err)
	}
}

func TestArrancarRechaza(t *testing.T) {
	p := NuevoProceso(ejecutor(t))
	raiz := t.TempDir()
	casos := map[string]struct {
		m   manifiesto.Manifiesto
		err error
	}{
		"nivel":            {manifiesto.Manifiesto{Nivel: manifiesto.NivelObservar}, ErrNivel},
		"sin comando":      {manifiesto.Manifiesto{Nivel: manifiesto.NivelProceso}, manifiesto.ErrInvalido},
		"comillas":         {manif(`sh -c 'sin cerrar`, nil), manifiesto.ErrInvalido},
		"dir fuera":        {manifiesto.Manifiesto{Nivel: manifiesto.NivelProceso, Comando: "true", Dir: "../otro"}, manifiesto.ErrInvalido},
		"regex":            {manif("true", &manifiesto.App{Falla: "("}), manifiesto.ErrInvalido},
		"salud sin puerto": {manif("true", &manifiesto.App{Listo: "/health"}), manifiesto.ErrInvalido},
		"memoria": {func() manifiesto.Manifiesto {
			m := manif("true", nil)
			m.Limites = &manifiesto.Limites{Memoria: "x"}
			return m
		}(), manifiesto.ErrInvalido},
	}
	for nombre, c := range casos {
		_, err := p.Arrancar(context.Background(), Pedido{Raiz: raiz, Nombre: "x", Manifiesto: c.m})
		if !errors.Is(err, c.err) {
			t.Errorf("%s: err = %v, quería %v", nombre, err, c.err)
		}
	}
	if _, err := p.Arrancar(context.Background(), Pedido{Manifiesto: manif("true", nil)}); err == nil {
		t.Error("sin Raiz debería fallar")
	}
	// Un programa que no existe es un error de Arrancar, no una corrida caída.
	if _, err := p.Arrancar(context.Background(), Pedido{Raiz: raiz, Nombre: "x", Manifiesto: manif("no-existe-este-programa-xyz", nil)}); err == nil {
		t.Error("un programa inexistente debería fallar al arrancar")
	}
}

func TestDirNoSaleDeLaRaizPorEnlaceSimbolico(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip()
	}
	raiz, fuera := t.TempDir(), t.TempDir()
	if err := os.Symlink(fuera, filepath.Join(raiz, "escape")); err != nil {
		t.Fatal(err)
	}
	m := manif("true", nil)
	m.Dir = "escape"
	_, err := NuevoProceso(ejecutor(t)).Arrancar(context.Background(), Pedido{Raiz: raiz, Nombre: "x", Manifiesto: m})
	if !errors.Is(err, manifiesto.ErrInvalido) {
		t.Fatalf("err = %v", err)
	}
}

func TestLimites(t *testing.T) {
	casos := []struct {
		in   *manifiesto.Limites
		want domain.Limites
		err  bool
	}{
		{nil, domain.Limites{}, false},
		{&manifiesto.Limites{CPUs: 1.5}, domain.Limites{CPUs: 1.5}, false},
		{&manifiesto.Limites{Memoria: "512M"}, domain.Limites{MemoriaMB: 512}, false},
		{&manifiesto.Limites{Memoria: "2g", CPUs: 2}, domain.Limites{MemoriaMB: 2048, CPUs: 2}, false},
		{&manifiesto.Limites{Memoria: "1500K"}, domain.Limites{MemoriaMB: 2}, false}, // redondea hacia arriba
		{&manifiesto.Limites{Memoria: "1048576"}, domain.Limites{MemoriaMB: 1}, false},
		{&manifiesto.Limites{Memoria: "0M"}, domain.Limites{}, true},
		{&manifiesto.Limites{Memoria: "abc"}, domain.Limites{}, true},
		{&manifiesto.Limites{Memoria: "99999999999999999999G"}, domain.Limites{}, true},
	}
	for _, c := range casos {
		got, err := Limites(c.in)
		if (err != nil) != c.err || got != c.want {
			t.Errorf("%+v → %+v, %v", c.in, got, err)
		}
	}
}

// ejFalso envuelve un ejecutor real y deja fallar Estado y Parar a voluntad, como
// lo haría un adaptador remoto (pm) ante un fallo de red.
type ejFalso struct {
	contratos.Ejecutar
	mu          sync.Mutex
	errEstado   func(llamada int) error // nil = delega
	llamadas    int
	fallosParar int
}

func (f *ejFalso) Estado(ctx context.Context, u string) (contratos.Estado, error) {
	f.mu.Lock()
	f.llamadas++
	n, fn := f.llamadas, f.errEstado
	f.mu.Unlock()
	if fn != nil {
		if err := fn(n); err != nil {
			return contratos.Estado{}, err
		}
	}
	return f.Ejecutar.Estado(ctx, u)
}

func (f *ejFalso) Parar(ctx context.Context, u string) error {
	f.mu.Lock()
	if f.fallosParar > 0 {
		f.fallosParar--
		f.mu.Unlock()
		return errors.New("parar: fallo de prueba")
	}
	f.mu.Unlock()
	return f.Ejecutar.Parar(ctx, u)
}

func (f *ejFalso) estadoLlamado() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.llamadas
}

// Un fallo pasajero de Estado no es una caída: el proceso sigue vivo y, cuando
// el ejecutor responde de nuevo, llega a listo.
func TestFalloPasajeroDeEstadoNoCae(t *testing.T) {
	requiereSh(t)
	ej := &ejFalso{Ejecutar: ejecutor(t), errEstado: func(n int) error {
		if n <= 8 { // más de un segundo de errores
			return errors.New("pm: connection refused")
		}
		return nil
	}}
	c := arrancar(t, NuevoProceso(ej), Pedido{Manifiesto: manif(`sh -c 'sleep 30'`, nil)})
	// Durante los fallos nunca puede aparecer caído.
	hasta := time.Now().Add(1100 * time.Millisecond)
	for time.Now().Before(hasta) {
		if r := c.Estado(); r.Estado == readiness.Caido {
			t.Fatalf("cayó por un fallo pasajero: %+v", r)
		}
		time.Sleep(20 * time.Millisecond)
	}
	r := esperar(t, c, 5*time.Second)
	if r.Estado != domain.EntornoListo {
		t.Fatalf("r = %+v", r)
	}
	if ej.estadoLlamado() <= 8 {
		t.Fatal("no se volvió a preguntar el estado")
	}
}

// Si Estado falla sin parar, tras varios pasos se da por caído, sin citar el error.
func TestFalloPersistenteDeEstadoCaeSinCitarElError(t *testing.T) {
	requiereSh(t)
	old := maxFallosEstado
	maxFallosEstado = 3
	t.Cleanup(func() { maxFallosEstado = old })
	ej := &ejFalso{Ejecutar: ejecutor(t), errEstado: func(int) error {
		return errors.New("pm: token=SECRETO")
	}}
	c := arrancar(t, NuevoProceso(ej), Pedido{Manifiesto: manif(`sh -c 'sleep 30'`, nil)})
	r := esperar(t, c, 5*time.Second)
	if r.Estado != domain.EntornoCaido || strings.Contains(r.Motivo, "SECRETO") || r.Motivo == "" {
		t.Fatalf("r = %+v", r)
	}
}

// ErrNoSoportado (pm sin ruta de listado) no es un proceso muerto: deciden las señales.
func TestEstadoNoSoportadoNoCaeYDecidenLasSenales(t *testing.T) {
	requiereSh(t)
	ej := &ejFalso{Ejecutar: ejecutor(t), errEstado: func(int) error { return contratos.ErrNoSoportado }}
	c := arrancar(t, NuevoProceso(ej), Pedido{
		Manifiesto: manif(`sh -c 'sleep 30'`, nil), Puerto: 4321,
		Sondas: &readiness.Sondas{Puerto: func(context.Context, int) bool { return true }},
	})
	if r := esperar(t, c, 5*time.Second); r.Estado != domain.EntornoListo {
		t.Fatalf("r = %+v", r)
	}
}

// ErrNoEncontrado sí es «ya no existe»: cae.
func TestEstadoNoEncontradoCae(t *testing.T) {
	requiereSh(t)
	ej := &ejFalso{Ejecutar: ejecutor(t), errEstado: func(int) error { return fmt.Errorf("pm: %w", contratos.ErrNoEncontrado) }}
	c := arrancar(t, NuevoProceso(ej), Pedido{Manifiesto: manif(`sh -c 'sleep 30'`, nil)})
	if r := esperar(t, c, 5*time.Second); r.Estado != domain.EntornoCaido {
		t.Fatalf("r = %+v", r)
	}
}

// Un Parar que falla no se queda grabado: se puede reintentar y el proceso se apaga.
func TestPararFallidoSePuedeReintentar(t *testing.T) {
	requiereSh(t)
	real := ejecutor(t)
	ej := &ejFalso{Ejecutar: real, fallosParar: 1}
	c := arrancar(t, NuevoProceso(ej), Pedido{Manifiesto: manif(`sh -c 'sleep 300'`, nil)})
	esperar(t, c, 5*time.Second)
	if err := c.Parar(context.Background()); err == nil {
		t.Fatal("el primer Parar debía fallar")
	}
	if !vivo(t, real, c) {
		t.Fatal("el proceso debía seguir vivo tras el Parar fallido")
	}
	if err := c.Parar(context.Background()); err != nil {
		t.Fatalf("el reintento falló: %v", err)
	}
	if vivo(t, real, c) {
		t.Fatal("quedó vivo tras el reintento")
	}
	if r := c.Estado(); r.Estado != domain.EntornoApagado {
		t.Fatalf("r = %+v", r)
	}
	if err := c.Parar(context.Background()); err != nil {
		t.Fatalf("Parar apagado debe ser idempotente: %v", err)
	}
}

// Si Parar falla, la corrida no se queda sin vigilancia: si el proceso muere
// después, el estado lo refleja (E1.2).
func TestPararFallidoNoDejaLaCorridaSinVigilancia(t *testing.T) {
	requiereSh(t)
	real := ejecutor(t)
	ej := &ejFalso{Ejecutar: real, fallosParar: 1}
	c := arrancar(t, NuevoProceso(ej), Pedido{Manifiesto: manif(`sh -c 'sleep 300'`, nil)})
	if r := esperar(t, c, 5*time.Second); r.Estado != domain.EntornoListo {
		t.Fatalf("r = %+v", r)
	}
	if err := c.Parar(context.Background()); err == nil {
		t.Fatal("el primer Parar debía fallar")
	}
	if r := c.Estado(); r.Estado != domain.EntornoListo {
		t.Fatalf("un Parar fallido no cambia el estado: %+v", r)
	}
	// El proceso muere por su cuenta (o lo mata otro): la vigilancia sigue viva.
	if err := real.Parar(context.Background(), c.Unidad.ID); err != nil {
		t.Fatal(err)
	}
	hasta := time.Now().Add(5 * time.Second)
	for c.Estado().Estado != domain.EntornoCaido {
		if time.Now().After(hasta) {
			t.Fatalf("el proceso murió y el estado sigue en %+v", c.Estado())
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// Con ErrNoSoportado (pm sin listado) y la app lista, el puerto se vuelve a
// sondear: si deja de responder, la corrida cae (E1.2).
func TestEstadoNoSoportadoYListoCaeSiElPuertoDejaDeResponder(t *testing.T) {
	requiereSh(t)
	var responde atomic.Bool
	responde.Store(true)
	ej := &ejFalso{Ejecutar: ejecutor(t), errEstado: func(int) error { return contratos.ErrNoSoportado }}
	c := arrancar(t, NuevoProceso(ej), Pedido{
		Manifiesto: manif(`sh -c 'sleep 30'`, nil), Puerto: 4321,
		Sondas: &readiness.Sondas{Puerto: func(context.Context, int) bool { return responde.Load() }},
	})
	if r := esperar(t, c, 5*time.Second); r.Estado != domain.EntornoListo {
		t.Fatalf("r = %+v", r)
	}
	responde.Store(false)
	hasta := time.Now().Add(15 * time.Second)
	for c.Estado().Estado != domain.EntornoCaido {
		if time.Now().After(hasta) {
			t.Fatalf("el puerto dejó de responder y el estado sigue en %+v", c.Estado())
		}
		time.Sleep(50 * time.Millisecond)
	}
}
