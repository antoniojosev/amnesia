package pruebas

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/entorno/contratos"
	"github.com/antoniojosev/amnesia/internal/entorno/contratos/fakes"
	"github.com/antoniojosev/amnesia/internal/entorno/ejecutar"
)

func requiereShell(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("las pruebas lanzan procesos con sh")
	}
	for _, p := range []string{"sh", "sleep", "yes"} {
		if _, err := exec.LookPath(p); err != nil {
			t.Skip("falta " + p)
		}
	}
}

// ejecutorReal es el ejecutor propio sobre una carpeta temporal.
func ejecutorReal(t *testing.T) *ejecutar.Ejecutor {
	t.Helper()
	requiereShell(t)
	ej, err := ejecutar.Nuevo(ejecutar.Config{
		Dir: t.TempDir(), Gracia: 300 * time.Millisecond,
		Capacidades: &ejecutar.Capacidades{Motivo: "prueba sin systemd"},
	})
	if err != nil {
		t.Fatal(err)
	}
	return ej
}

func sh(guion string) []string { return []string{"sh", "-c", guion} }

func TestCorrerPasa(t *testing.T) {
	ej := ejecutorReal(t)
	log := filepath.Join(t.TempDir(), "tests.log")
	res, err := Correr(context.Background(), ej, Pedido{
		Nombre: "nub-1 tests", Dir: t.TempDir(), Log: log,
		Cmd: sh(`echo "Tests:       42 passed, 42 total"`), Paso: 10 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Paso() || res.Ok != 42 || res.Fallo != 0 || res.Salida == nil || *res.Salida != 0 {
		t.Fatalf("resultado: %+v", res)
	}
	if got := res.Linea(); got != "tests: 42 ok, 0 falló" {
		t.Errorf("línea: %q", got)
	}
	// La salida queda en el log de la corrida.
	b, _ := os.ReadFile(log)
	if !strings.Contains(string(b), "42 passed") {
		t.Errorf("la salida debe quedar en el log: %q", b)
	}
}

func TestCorrerFalla(t *testing.T) {
	ej := ejecutorReal(t)
	res, err := Correr(context.Background(), ej, Pedido{
		Nombre: "nub-1 tests", Dir: t.TempDir(), Log: filepath.Join(t.TempDir(), "tests.log"),
		Cmd: sh(`echo "Tests:       1 failed, 42 passed, 43 total"; exit 1`), Paso: 10 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Estado != EstadoFallo || res.Paso() || res.Ok != 42 || res.Fallo != 1 || res.Salida == nil || *res.Salida != 1 {
		t.Fatalf("resultado: %+v", res)
	}
	if got := res.Linea(); got != "tests: 42 ok, 1 falló" {
		t.Errorf("línea: %q", got)
	}
}

// Un fallo del proceso que el conteo no ve (no compiló) no se disfraza de «0 falló» a secas.
func TestCorrerFallaSinConteoDeFallos(t *testing.T) {
	ej := ejecutorReal(t)
	res, err := Correr(context.Background(), ej, Pedido{
		Nombre: "t", Dir: t.TempDir(), Log: filepath.Join(t.TempDir(), "tests.log"),
		Cmd: sh(`printf 'ok  \tgithub.com/x/a\t0.1s\n'; exit 2`), Paso: 10 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Estado != EstadoFallo || !strings.Contains(res.Linea(), "salió con error 2") {
		t.Fatalf("%+v %q", res, res.Linea())
	}
	res2, err := Correr(context.Background(), ej, Pedido{
		Nombre: "t", Dir: t.TempDir(), Log: filepath.Join(t.TempDir(), "tests.log"),
		Cmd: sh(`echo roto >&2; exit 3`), Paso: 10 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := res2.Linea(); got != "tests: falló (sin conteo, salida 3)" {
		t.Errorf("sin conteo: %q", got)
	}
}

// Dos corridas sobre el mismo log: cada una cuenta solo lo suyo.
func TestCorrerAgregaAlLogSinMezclarConteos(t *testing.T) {
	ej := ejecutorReal(t)
	log := filepath.Join(t.TempDir(), "tests.log")
	pedido := func(guion string) Pedido {
		return Pedido{Nombre: "t", Dir: t.TempDir(), Log: log, Cmd: sh(guion), Paso: 10 * time.Millisecond}
	}
	if _, err := Correr(context.Background(), ej, pedido(`echo "Tests: 10 passed, 10 total"`)); err != nil {
		t.Fatal(err)
	}
	res, err := Correr(context.Background(), ej, pedido(`echo "Tests: 3 passed, 3 total"`))
	if err != nil {
		t.Fatal(err)
	}
	if res.Ok != 3 {
		t.Fatalf("la segunda corrida no debe contar la primera: %+v", res)
	}
	b, _ := os.ReadFile(log)
	if !strings.Contains(string(b), "10 passed") || !strings.Contains(string(b), "3 passed") {
		t.Errorf("el log conserva las dos corridas: %q", b)
	}
}

// Pasado el tope se corta el árbol de procesos entero y el resultado lo dice.
func TestCorrerCortaAlPasarElTope(t *testing.T) {
	ej := ejecutorReal(t)
	dir := t.TempDir()
	marca := filepath.Join(dir, "nieto.pid")
	ini := time.Now()
	res, err := Correr(context.Background(), ej, Pedido{
		Nombre: "t", Dir: dir, Log: filepath.Join(t.TempDir(), "tests.log"),
		// Un hijo que tarda mucho, con su pid anotado para comprobar que muere.
		Cmd:  sh(`echo "Tests: 2 passed, 2 total"; sleep 60 & echo $! > nieto.pid; wait`),
		Tope: 600 * time.Millisecond, Paso: 20 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	if time.Since(ini) > 20*time.Second {
		t.Fatal("no se cortó a tiempo")
	}
	if res.Estado != EstadoTope || res.Paso() || res.Ok != 2 {
		t.Fatalf("resultado: %+v", res)
	}
	if got := res.Linea(); !strings.HasPrefix(got, "tests: 2 ok, 0 falló (cortados a los") {
		t.Errorf("línea: %q", got)
	}
	b, err := os.ReadFile(marca)
	if err != nil {
		t.Fatal(err)
	}
	pid := strings.TrimSpace(string(b))
	// El nieto murió con el grupo: kill -0 falla.
	fin := time.Now().Add(5 * time.Second)
	for {
		if exec.Command("kill", "-0", pid).Run() != nil {
			break
		}
		if time.Now().After(fin) {
			t.Fatalf("el proceso %s sigue vivo tras el tope", pid)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// Una salida desbordada corta las pruebas: el disco no es de ellas.
func TestCorrerCortaAlExcederLaSalida(t *testing.T) {
	ej := ejecutorReal(t)
	log := filepath.Join(t.TempDir(), "tests.log")
	res, err := Correr(context.Background(), ej, Pedido{
		Nombre: "t", Dir: t.TempDir(), Log: log, Cmd: []string{"yes", "ruido"},
		MaxLog: 256 << 10, Tope: 30 * time.Second, Paso: 10 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Estado != EstadoExcedido || !strings.Contains(res.Linea(), "exceso de salida") {
		t.Fatalf("resultado: %+v %q", res, res.Linea())
	}
	// El tope es blando, pero se detectó: el log lo pasó y por eso se cortó.
	if fi, err := os.Stat(log); err != nil || fi.Size() <= 256<<10 {
		t.Errorf("el log debería haber pasado el tope: %v %v", fi, err)
	}
}

func TestCorrerNoArranca(t *testing.T) {
	ej := ejecutorReal(t)
	_, err := Correr(context.Background(), ej, Pedido{
		Nombre: "t", Dir: t.TempDir(), Log: filepath.Join(t.TempDir(), "tests.log"),
		Cmd: []string{"un-programa-que-no-existe-amnesia"},
	})
	if !errors.Is(err, ErrNoArranco) {
		t.Fatalf("debe ser ErrNoArranco: %v", err)
	}
}

func TestCorrerCancelado(t *testing.T) {
	ej := ejecutorReal(t)
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(200 * time.Millisecond); cancel() }()
	_, err := Correr(ctx, ej, Pedido{
		Nombre: "t", Dir: t.TempDir(), Log: filepath.Join(t.TempDir(), "tests.log"),
		Cmd: sh("sleep 60"), Paso: 10 * time.Millisecond,
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelar corta las pruebas: %v", err)
	}
}

// terminaSola es un ejecutor falso cuyas unidades ya terminaron al primer Estado.
type terminaSola struct {
	*fakes.Ejecutar
	salida *int
	texto  string
	// sinSalida hace que el estado no traiga código de salida (como pm).
}

func (e *terminaSola) Arrancar(ctx context.Context, s contratos.Spec) (contratos.Unidad, error) {
	u, err := e.Ejecutar.Arrancar(ctx, s)
	if err == nil {
		e.EscribirLog(u.ID, e.texto)
		u.Avisos = []string{"sin límite de CPU"}
	}
	return u, err
}

func (e *terminaSola) Estado(context.Context, string) (contratos.Estado, error) {
	return contratos.Estado{Vivo: false, Salida: e.salida}, nil
}

// La Spec lleva el comando partido, el dueño, la carpeta, el entorno y los
// límites tal cual: es lo que garantiza que las pruebas corren acotadas.
func TestCorrerPasaLaSpecAlEjecutor(t *testing.T) {
	cero := 0
	fake := &terminaSola{Ejecutar: &fakes.Ejecutar{}, salida: &cero, texto: "Tests: 1 passed, 1 total\n"}
	lim := domain.Limites{CPUs: 1.5, MemoriaMB: 512}
	res, err := Correr(context.Background(), fake, Pedido{
		Nombre: "nub-1 tests", Dueño: "amnesia/ws/NUB-1", Dir: "/w/t", Log: filepath.Join(t.TempDir(), "x.log"),
		Cmd: []string{"go", "test", "./..."}, Env: map[string]string{"CI": "true"}, Limites: lim, Paso: time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	specs := fake.Specs()
	if len(specs) != 1 {
		t.Fatalf("una sola unidad: %d", len(specs))
	}
	s := specs[0]
	if s.Nombre != "nub-1 tests" || s.Dueño != "amnesia/ws/NUB-1" || s.Dir != "/w/t" || s.Limites != lim ||
		strings.Join(s.Cmd, " ") != "go test ./..." || s.Env["CI"] != "true" {
		t.Errorf("spec: %+v", s)
	}
	if len(res.Avisos) != 1 || res.Avisos[0] != "sin límite de CPU" {
		t.Errorf("los avisos del ejecutor llegan al resultado: %v", res.Avisos)
	}
	// Al terminar la unidad se para (en pm, así se olvida el run).
	if st, _ := fake.Ejecutar.Estado(context.Background(), "u1"); st.Vivo {
		t.Error("la unidad debe quedar parada")
	}
}

// Sin código de salida (pm no lo guarda) manda el conteo; sin conteo, es desconocido.
func TestCorrerSinCodigoDeSalida(t *testing.T) {
	casos := []struct {
		texto string
		want  string
	}{
		{"Tests: 5 passed, 5 total\n", EstadoPaso},
		{"Tests: 1 failed, 4 passed, 5 total\n", EstadoFallo},
		{"nada que contar\n", EstadoDesconocido},
	}
	for _, c := range casos {
		fake := &terminaSola{Ejecutar: &fakes.Ejecutar{}, texto: c.texto}
		res, err := Correr(context.Background(), fake, Pedido{Nombre: "t", Dir: "/w", Cmd: []string{"x"}, Paso: time.Millisecond})
		if err != nil {
			t.Fatal(err)
		}
		if res.Estado != c.want {
			t.Errorf("%q: estado %q; quería %q", c.texto, res.Estado, c.want)
		}
	}
}

func TestCorrerSinEjecutor(t *testing.T) {
	if _, err := Correr(context.Background(), nil, Pedido{}); err == nil {
		t.Fatal("sin ejecutor es un error")
	}
}
