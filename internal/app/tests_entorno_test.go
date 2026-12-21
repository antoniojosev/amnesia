package app

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/adapters/docker"
	"github.com/antoniojosev/amnesia/internal/adapters/memstore"
	"github.com/antoniojosev/amnesia/internal/agente"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/entorno/contratos"
	"github.com/antoniojosev/amnesia/internal/entorno/contratos/fakes"
	"github.com/antoniojosev/amnesia/internal/entorno/ejecutar"
	"github.com/antoniojosev/amnesia/internal/entorno/logs"
	"github.com/antoniojosev/amnesia/internal/entorno/manifiesto"
	"github.com/antoniojosev/amnesia/internal/entorno/pruebas"
	"github.com/antoniojosev/amnesia/internal/workspace"
)

// manifiestoFijo da siempre el mismo manifiesto efectivo.
type manifiestoFijo struct {
	mu sync.Mutex
	m  manifiesto.Manifiesto
}

func (f *manifiestoFijo) EfectivoEn(string, string, string) (manifiesto.Manifiesto, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.m, nil
}

// mundoTests es un Trabajo con memoria, una tarjeta con worktree y un Entornos
// sobre el ejecutor propio.
type mundoTests struct {
	t   *testing.T
	ctx context.Context
	tr  *Trabajo
	en  *Entornos
	man *manifiestoFijo
	wt  string
	tj  domain.Tarjeta
}

func montarMundoTests(t *testing.T, ej contratos.Ejecutar, conMemoria bool) *mundoTests {
	t.Helper()
	svc, ctx := servicio(t)
	tj, err := svc.CrearTarjeta(ctx, "ls", olga, NuevaTarjeta{Titulo: "Mapa", Responsable: "olga"})
	if err != nil {
		t.Fatal(err)
	}
	wt := t.TempDir()
	if err := svc.Campo(ctx, "ls", tj.ID, olga, "repos", []domain.RepoTrabajo{{Repo: "api", Rama: "x", Worktree: "h:" + wt}}); err != nil {
		t.Fatal(err)
	}
	tr := &Trabajo{Svc: svc, Sesiones: agente.NuevoRegistro()}
	if conMemoria {
		tr.Memoria = &memstore.Almacenes{Dir: t.TempDir()}
		t.Cleanup(func() { _ = tr.Memoria.Cerrar() })
	}
	tr.UsarWorkspaces([]workspace.Workspace{{
		Nombre: "personal", Host: "h", Raiz: t.TempDir(),
		Repos:   workspace.Repos{Gestionados: []string{"api"}},
		Tablero: workspace.Tablero{ID: "ls", Prefijo: "LS"},
	}})
	man := &manifiestoFijo{}
	en := &Entornos{
		Trabajo: tr, Manifiestos: man, Ejecutar: ej, Dir: t.TempDir(),
		PasoTests: 10 * time.Millisecond,
	}
	tr.Entornos = en
	t.Cleanup(en.Cerrar)
	tj, err = svc.Tarjeta("ls", tj.ID)
	if err != nil {
		t.Fatal(err)
	}
	return &mundoTests{t: t, ctx: ctx, tr: tr, en: en, man: man, wt: wt, tj: tj}
}

func ejecutorPropio(t *testing.T) *ejecutar.Ejecutor {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("las pruebas lanzan procesos con sh")
	}
	for _, p := range []string{"sh", "sleep"} {
		if _, err := exec.LookPath(p); err != nil {
			t.Skip("falta " + p)
		}
	}
	ej, err := ejecutar.Nuevo(ejecutar.Config{
		Dir: t.TempDir(), Gracia: 300 * time.Millisecond,
		Capacidades: &ejecutar.Capacidades{Motivo: "prueba sin systemd"},
	})
	if err != nil {
		t.Fatal(err)
	}
	return ej
}

func (m *mundoTests) tests(cmd string) manifiesto.Manifiesto {
	mf := manifiesto.Manifiesto{Nivel: manifiesto.NivelObservar, Tests: cmd}
	m.man.mu.Lock()
	m.man.m = mf
	m.man.mu.Unlock()
	return mf
}

func (m *mundoTests) correr() (ResultadoTests, error) {
	return m.en.Tests(m.ctx, PeticionTests{Tablero: "ls", Tarjeta: m.tj.ID})
}

func (m *mundoTests) bitacora() []string {
	m.t.Helper()
	tj, err := m.tr.Svc.Tarjeta("ls", m.tj.ID)
	if err != nil {
		m.t.Fatal(err)
	}
	var out []string
	for _, e := range tj.Bitacora {
		out = append(out, e.Texto)
	}
	return out
}

func (m *mundoTests) observaciones() []domain.Observacion {
	m.t.Helper()
	rs, err := m.tr.BuscarMemoria(m.ctx, "personal", ConsultaMemoria{Tarjeta: m.tj.ID})
	if err != nil {
		m.t.Fatal(err)
	}
	var out []domain.Observacion
	for _, r := range rs {
		if r.Observacion.Autor == domain.AutorObsTests {
			out = append(out, r.Observacion)
		}
	}
	return out
}

// El criterio del hito de punta a punta: los tests del manifiesto corren por
// Ejecutar, su salida queda en los logs del entorno y el resultado es una
// observación «hecho» en la memoria y una línea en la bitácora de la tarjeta.
func TestTestsDeLaTarjetaDejanResultadoEnMemoriaYBitacora(t *testing.T) {
	m := montarMundoTests(t, ejecutorPropio(t), true)
	m.tests(`sh -c 'echo "compilando"; echo "Tests:       1 failed, 42 passed, 43 total"; exit 1'`)

	res, err := m.correr()
	if err != nil {
		t.Fatal(err)
	}
	if res.Estado != pruebas.EstadoFallo || res.Ok != 42 || res.Fallo != 1 || res.Linea != "tests: 42 ok, 1 falló" {
		t.Fatalf("resultado: %+v", res)
	}
	if res.Tarjeta != m.tj.ID || res.Repo != "api" || res.Log != "tests" || res.Observacion == "" {
		t.Errorf("datos del resultado: %+v", res)
	}

	// Memoria: una observación «hecho» de la tarjeta, de autor tests.
	obs := m.observaciones()
	if len(obs) != 1 {
		t.Fatalf("observaciones de tests: %+v", obs)
	}
	o := obs[0]
	if o.Tipo != domain.ObsHecho || o.Titulo != "tests: 42 ok, 1 falló" || o.Repo != "api" || o.Tarjeta != m.tj.ID || o.ID != res.Observacion || o.Workspace != "personal" {
		t.Errorf("observación: %+v", o)
	}
	if !strings.HasPrefix(o.Texto, "tests: 42 ok, 1 falló en ") {
		t.Errorf("el texto empieza con el resumen: %q", o.Texto)
	}

	// Bitácora de la tarjeta: la línea reflejada, con el resumen.
	bit := m.bitacora()
	if len(bit) != 1 || !strings.HasPrefix(bit[0], "tests: 42 ok, 1 falló") {
		t.Errorf("bitácora: %q", bit)
	}

	// Logs: la salida está entre los logs del entorno, como miembro «tests».
	l := &LogsEntorno{Trabajo: m.tr, Entornos: m.en, Docker: dockerCaidoLogs{err: docker.ErrNoDisponible}}
	defer l.Cerrar()
	var visto bool
	fin := time.Now().Add(10 * time.Second)
	for !visto && time.Now().Before(fin) {
		r, err := l.Leer(m.ctx, "ls", m.tj.ID, logs.Filtro{Miembro: "tests"}, 0, 100)
		if err != nil {
			t.Fatal(err)
		}
		for _, ln := range r.Lineas {
			if strings.Contains(ln.Texto, "42 passed") {
				visto = true
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !visto {
		t.Error("la salida de los tests debe aparecer en los logs del entorno")
	}
}

func TestTestsQuePasanYUnaSegundaCorridaAgregaSuObservacion(t *testing.T) {
	m := montarMundoTests(t, ejecutorPropio(t), true)
	m.tests(`sh -c 'echo "Tests:       3 passed, 3 total"'`)
	res, err := m.correr()
	if err != nil || !res.Paso() || res.Linea != "tests: 3 ok, 0 falló" {
		t.Fatalf("%+v %v", res, err)
	}
	m.tests(`sh -c 'echo "Tests:       4 passed, 4 total"'`)
	if res, err = m.correr(); err != nil || res.Ok != 4 {
		t.Fatalf("la segunda corrida cuenta lo suyo: %+v %v", res, err)
	}
	if obs := m.observaciones(); len(obs) != 2 {
		t.Errorf("cada corrida deja su observación: %d", len(obs))
	}
	if bit := m.bitacora(); len(bit) != 2 {
		t.Errorf("y su línea en la bitácora: %q", bit)
	}
}

func TestTestsSinComandoEnElManifiesto(t *testing.T) {
	m := montarMundoTests(t, ejecutorPropio(t), true)
	m.tests("")
	if _, err := m.correr(); !errors.Is(err, ErrTestsSinComando) {
		t.Fatalf("sin tests: es ErrTestsSinComando: %v", err)
	}
	if len(m.observaciones()) != 0 || len(m.bitacora()) != 0 {
		t.Error("no corrió nada, no se registra nada")
	}
}

func TestTestsComandoInvalidoYCarpetaQueSale(t *testing.T) {
	m := montarMundoTests(t, ejecutorPropio(t), true)
	m.tests(`sh -c 'sin cerrar`)
	if _, err := m.correr(); !errors.Is(err, manifiesto.ErrInvalido) {
		t.Fatalf("comillas sin cerrar: %v", err)
	}
	mf := m.tests("true")
	mf.Dir = "../fuera"
	m.man.mu.Lock()
	m.man.m = mf
	m.man.mu.Unlock()
	if _, err := m.correr(); !errors.Is(err, manifiesto.ErrInvalido) {
		t.Fatalf("la carpeta no puede salir del worktree: %v", err)
	}
}

func TestTestsQueNoArrancanNoSeRegistran(t *testing.T) {
	m := montarMundoTests(t, ejecutorPropio(t), true)
	m.tests("un-programa-que-no-existe-amnesia --x")
	if _, err := m.correr(); !errors.Is(err, pruebas.ErrNoArranco) {
		t.Fatalf("debe ser ErrNoArranco: %v", err)
	}
	if len(m.observaciones()) != 0 || len(m.bitacora()) != 0 {
		t.Error("lo que no arrancó no es un resultado de tests")
	}
}

// Una segunda petición mientras corre es un conflicto, y vuelve a poder pedirse al terminar.
func TestTestsUnaCorridaPorTarjeta(t *testing.T) {
	m := montarMundoTests(t, ejecutorPropio(t), true)
	m.tests(`sh -c 'sleep 1; echo "Tests: 1 passed, 1 total"'`)
	hecho := make(chan error, 1)
	go func() { _, err := m.correr(); hecho <- err }()
	clave := claveEntorno("ls", m.tj.ID)
	fin := time.Now().Add(5 * time.Second)
	for {
		m.en.mu.Lock()
		corre := m.en.tests[clave]
		m.en.mu.Unlock()
		if corre {
			break
		}
		if time.Now().After(fin) {
			t.Fatal("la primera corrida no arrancó")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if _, err := m.correr(); !errors.Is(err, ErrTestsEnCurso) {
		t.Fatalf("la segunda debe ser ErrTestsEnCurso: %v", err)
	}
	if err := <-hecho; err != nil {
		t.Fatal(err)
	}
	if res, err := m.correr(); err != nil || res.Ok != 1 {
		t.Fatalf("terminada la primera se puede volver a pedir: %+v %v", res, err)
	}
}

// Al cancelar la petición se detienen los tests y no queda resultado a medias.
func TestTestsCanceladosNoRegistran(t *testing.T) {
	m := montarMundoTests(t, ejecutorPropio(t), true)
	m.tests("sleep 60")
	ctx, cancel := context.WithCancel(m.ctx)
	go func() { time.Sleep(200 * time.Millisecond); cancel() }()
	if _, err := m.en.Tests(ctx, PeticionTests{Tablero: "ls", Tarjeta: m.tj.ID}); !errors.Is(err, context.Canceled) {
		t.Fatalf("%v", err)
	}
	if len(m.observaciones()) != 0 || len(m.bitacora()) != 0 {
		t.Error("cancelados: sin resultado")
	}
	// Y la tarjeta queda libre para otra corrida.
	m.en.mu.Lock()
	defer m.en.mu.Unlock()
	if m.en.tests[claveEntorno("ls", m.tj.ID)] {
		t.Error("la corrida cancelada debe soltar la tarjeta")
	}
}

// Pasado el tope de tiempo del daemon los tests se cortan y el resultado lo dice.
func TestTestsCortadosPorElTope(t *testing.T) {
	m := montarMundoTests(t, ejecutorPropio(t), true)
	m.en.TopeTests = 500 * time.Millisecond
	m.tests(`sh -c 'echo "Tests: 2 passed, 2 total"; sleep 60'`)
	res, err := m.correr()
	if err != nil {
		t.Fatal(err)
	}
	if res.Estado != pruebas.EstadoTope || res.Paso() || !strings.HasPrefix(res.Linea, "tests: 2 ok, 0 falló (cortados a los") {
		t.Fatalf("%+v", res)
	}
	if bit := m.bitacora(); len(bit) != 1 || !strings.Contains(bit[0], "cortados") {
		t.Errorf("la bitácora cuenta que se cortaron: %q", bit)
	}
}

// Sin memoria el resultado va directo a la bitácora, con un aviso.
func TestTestsSinMemoriaVanALaBitacora(t *testing.T) {
	m := montarMundoTests(t, ejecutorPropio(t), false)
	m.tests(`sh -c 'echo "Tests: 5 passed, 5 total"'`)
	res, err := m.correr()
	if err != nil {
		t.Fatal(err)
	}
	if res.Observacion != "" || len(res.Avisos) != 1 || !strings.Contains(res.Avisos[0], "sin memoria") && !strings.Contains(res.Avisos[0], "no tiene memoria") {
		t.Fatalf("avisa que no hay memoria: %+v", res)
	}
	if bit := m.bitacora(); len(bit) != 1 || !strings.HasPrefix(bit[0], "tests: 5 ok, 0 falló") {
		t.Errorf("bitácora: %q", bit)
	}
}

// ejecutorTerminado es un ejecutor falso cuyas unidades ya terminaron con una salida.
type ejecutorTerminado struct {
	*fakes.Ejecutar
	texto string
}

func (e *ejecutorTerminado) Arrancar(ctx context.Context, s contratos.Spec) (contratos.Unidad, error) {
	u, err := e.Ejecutar.Arrancar(ctx, s)
	if err == nil {
		e.EscribirLog(u.ID, e.texto)
	}
	return u, err
}

func (e *ejecutorTerminado) Estado(context.Context, string) (contratos.Estado, error) {
	cero := 0
	return contratos.Estado{Salida: &cero}, nil
}

// El comando se parte sin intérprete, corre en la carpeta del manifiesto dentro
// del worktree, con los límites del manifiesto y a nombre del dueño de la tarjeta.
func TestTestsPasanLimitesCarpetaYDueñoAlEjecutor(t *testing.T) {
	fake := &ejecutorTerminado{Ejecutar: &fakes.Ejecutar{}, texto: "Tests: 1 passed, 1 total\n"}
	m := montarMundoTests(t, fake, true)
	if err := os.MkdirAll(filepath.Join(m.wt, "web"), 0o755); err != nil {
		t.Fatal(err)
	}
	mf := m.tests(`npm test -- --reporter "dot spec"`)
	mf.Dir = "web"
	mf.Limites = &manifiesto.Limites{CPUs: 1.5, Memoria: "512M"}
	m.man.mu.Lock()
	m.man.m = mf
	m.man.mu.Unlock()

	if _, err := m.correr(); err != nil {
		t.Fatal(err)
	}
	specs := fake.Specs()
	if len(specs) != 1 {
		t.Fatalf("una unidad: %d", len(specs))
	}
	s := specs[0]
	if got := strings.Join(s.Cmd, "|"); got != "npm|test|--|--reporter|dot spec" {
		t.Errorf("comando partido: %q", got)
	}
	if s.Dir != filepath.Join(m.wt, "web") {
		t.Errorf("carpeta: %q", s.Dir)
	}
	if s.Limites.CPUs != 1.5 || s.Limites.MemoriaMB != 512 {
		t.Errorf("límites del manifiesto: %+v", s.Limites)
	}
	if s.Dueño != "amnesia/personal/"+m.tj.ID {
		t.Errorf("dueño: %q", s.Dueño)
	}
	if s.Nombre != "ls-001-tests" || !strings.HasSuffix(s.Log, filepath.Join("ls-001", "tests.log")) {
		t.Errorf("nombre y log: %q %q", s.Nombre, s.Log)
	}
	for k, v := range map[string]string{"AMNESIA_CARD": m.tj.ID, "AMNESIA_ENV": "ls-001", "AMNESIA_WORKSPACE": "personal", "AMNESIA_WORKTREE": m.wt, "CI": "true"} {
		if s.Env[k] != v {
			t.Errorf("env %s = %q; quería %q", k, s.Env[k], v)
		}
	}
}

func TestTestsSinEjecutor(t *testing.T) {
	m := montarMundoTests(t, nil, true)
	m.en.Ejecutar = nil
	m.tests("true")
	if _, err := m.correr(); !errors.Is(err, ErrEntornosNoDisponibles) {
		t.Fatalf("%v", err)
	}
}

// El tope de salida de los tests es el efectivo (Entornos.MaxLogTests), no el de
// por defecto, y el archivo no puede llegar al doble: lo previo cuenta contra él.
func TestPrepararLogTestsUsaElTopeEfectivoYNoDejaCrecerAlDoble(t *testing.T) {
	escribir := func(ruta string, n int) {
		t.Helper()
		if err := os.WriteFile(ruta, make([]byte, n), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	existe := func(ruta string) bool { _, err := os.Stat(ruta); return err == nil }
	dir := t.TempDir()
	ruta := filepath.Join(dir, "tests.log")

	if got := prepararLogTests(ruta, 1000); got != 1000 {
		t.Fatalf("sin archivo previo la corrida tiene todo el tope: %d", got)
	}
	escribir(ruta, 300)
	if got := prepararLogTests(ruta, 1000); got != 700 || !existe(ruta) {
		t.Fatalf("hasta la mitad se conserva y descuenta del tope: presupuesto %d, existe %v", got, existe(ruta))
	}
	escribir(ruta, 500)
	if got := prepararLogTests(ruta, 1000); got != 500 || !existe(ruta) {
		t.Fatalf("justo en la mitad todavía se conserva: %d", got)
	}
	// Con 600 de 1000 el archivo se rota: lo previo más una corrida llena pasaría del tope.
	escribir(ruta, 600)
	if got := prepararLogTests(ruta, 1000); got != 1000 || existe(ruta) {
		t.Fatalf("más de la mitad se descarta y la corrida vuelve a tener todo el tope: %d, existe %v", got, existe(ruta))
	}
	// Con un tope pequeño el mismo archivo ya es «grande»: el de por defecto (64 MB) no se usa.
	escribir(ruta, 40)
	if got := prepararLogTests(ruta, 64); got != 64 || existe(ruta) {
		t.Fatalf("el tope efectivo manda: %d", got)
	}
}

// De punta a punta: con un tope de salida propio, la segunda corrida rota el log
// que dejó la primera (que ya pasaba de la mitad) y el archivo queda con lo suyo.
func TestTestsRotanElLogConElTopeConfigurado(t *testing.T) {
	m := montarMundoTests(t, ejecutorPropio(t), true)
	m.en.MaxLogTests = 4000
	m.tests(`sh -c 'echo PRIMERA; head -c 2500 /dev/zero | tr "\000" x; echo; echo "Tests:       1 passed, 1 total"'`)
	if res, err := m.correr(); err != nil || !res.Paso() {
		t.Fatalf("primera: %+v %v", res, err)
	}
	m.tests(`sh -c 'echo SEGUNDA; echo "Tests:       2 passed, 2 total"'`)
	res, err := m.correr()
	if err != nil || res.Ok != 2 {
		t.Fatalf("segunda: %+v %v", res, err)
	}
	pl, err := m.en.armar("ls", m.tj, "")
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(pl.estadoDir, archivoLogTests))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "PRIMERA") || !strings.Contains(string(b), "SEGUNDA") {
		t.Fatalf("el log debía rotarse y tener solo la segunda corrida: %q", b)
	}
}
