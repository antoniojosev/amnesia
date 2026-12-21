package nivel

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/adapters/docker"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/entorno/descubrir"
	"github.com/antoniojosev/amnesia/internal/entorno/manifiesto"
	"github.com/antoniojosev/amnesia/internal/entorno/readiness"
	"github.com/antoniojosev/amnesia/internal/testsys"
)

// recetaFixture es una receta de verdad: un script de shell que guarda su estado
// en archivos de una carpeta de pruebas (D). up deja un demonio vivo, separado
// del árbol del verbo, que hereda el entorno (AMNESIA_ENV incluido).
const recetaFixture = `#!/bin/sh
D="$FIXTURE_DIR"
case "$1" in
  up)
    echo "up: arrancando"
    echo up >> "$D/verbos"
    if [ -f "$D/up-falla" ]; then echo "Fatal error: no hay base de datos"; exit 1; fi
    [ -f "$D/up-tarda" ] && sleep "$(cat "$D/up-tarda")"
    nohup sleep 300 >/dev/null 2>&1 &
    echo $! > "$D/demonio.pid"
    if [ -f "$D/arriba-tarda" ]; then ( sleep "$(cat "$D/arriba-tarda")"; touch "$D/arriba" ) >/dev/null 2>&1 &
    elif [ ! -f "$D/nunca-arriba" ]; then touch "$D/arriba"; fi
    echo "up: listo"
    ;;
  down)
    echo down >> "$D/verbos"
    echo down >> "$D/orden"
    [ -f "$D/demonio.pid" ] && kill "$(cat "$D/demonio.pid")" 2>/dev/null
    rm -f "$D/arriba" "$D/demonio.pid"
    echo "down: hecho"
    ;;
  status)
    [ -f "$D/status-con-hijo" ] && sleep 1 &
    if [ -f "$D/arrancando" ]; then echo "arrancando: migrando datos"; exit 0; fi
    if [ -f "$D/arriba" ]; then echo "listo"; exit 0; fi
    echo "caido: falta el demonio"
    exit 3
    ;;
  logs)
    echo "linea de log uno"
    echo "token=$SECRETO_PRUEBA"
    ;;
  entorno)
    echo "ENTORNO=$AMNESIA_ENV TARJETA=$AMNESIA_CARD WS=$AMNESIA_WORKSPACE WT=$AMNESIA_WORKTREE P0=$AMNESIA_PORT_0 P1=$AMNESIA_PORT_1 P5=$AMNESIA_PORT_5 PORT=$PORT URL=$AMNESIA_URL" >> "$D/entorno.txt"
    echo "AJENA=$VARIABLE_DEL_DAEMON" >> "$D/entorno.txt"
    ;;
  sembrar)
    echo sembrar >> "$D/acciones"
    echo "sembrado"
    ;;
  romper)
    echo "algo salió mal"
    exit 5
    ;;
  lento)
    sleep 30
    ;;
  medio)
    echo medio-ini >> "$D/orden"
    sleep 0.4
    echo medio-fin >> "$D/orden"
    ;;

  *)
    echo "verbo desconocido: $1" >&2
    exit 64
    ;;
esac
`

type fixtureReceta struct {
	raiz   string // el worktree
	dir    string // FIXTURE_DIR
	estado string
	ruta   string // la receta
}

func requiereSistemaReceta(t *testing.T) {
	t.Helper()
	requiereSh(t)
	for _, p := range []string{"nohup", "sleep", "kill"} {
		if _, err := exec.LookPath(p); err != nil {
			t.Skip("falta " + p)
		}
	}
}

func nuevoFixture(t *testing.T) fixtureReceta {
	t.Helper()
	requiereSistemaReceta(t)
	// Recetas rápidas: la vigilancia no debe tardar segundos en las pruebas.
	ra, rl, g := intervaloRecetaArranque, intervaloRecetaListo, graciaStatus
	intervaloRecetaArranque, intervaloRecetaListo, graciaStatus = 20*time.Millisecond, 30*time.Millisecond, 250*time.Millisecond
	t.Cleanup(func() { intervaloRecetaArranque, intervaloRecetaListo, graciaStatus = ra, rl, g })

	f := fixtureReceta{raiz: t.TempDir(), dir: t.TempDir(), estado: t.TempDir()}
	f.ruta = filepath.Join(t.TempDir(), "receta.sh") // fuera del repo, como las recetas reales
	if err := os.WriteFile(f.ruta, []byte(recetaFixture), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { // por si una prueba deja el demonio vivo
		if b, err := os.ReadFile(filepath.Join(f.dir, "demonio.pid")); err == nil {
			if pid, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil {
				testsys.Matar(pid)
			}
		}
	})
	return f
}

func (f fixtureReceta) manifiesto(acciones map[string]string) manifiesto.Manifiesto {
	return manifiesto.Manifiesto{Nivel: manifiesto.NivelReceta, Receta: f.ruta, Acciones: acciones}
}

func (f fixtureReceta) pedido(acciones map[string]string) PedidoReceta {
	puerto := 40123
	return PedidoReceta{
		Workspace: "nimbo", Tarjeta: "NUB-144", Slug: "nub-144", Dueño: "amnesia/nimbo/NUB-144",
		Raiz: f.raiz, Manifiesto: f.manifiesto(acciones),
		Env:     map[string]string{"FIXTURE_DIR": f.dir, "SECRETO_PRUEBA": "valor-muy-secreto-123"},
		Puertos: []int{puerto, puerto + 1},
		Estado:  f.estado,
		// El puerto de la app «responde» sin red: la prueba trata de la receta.
		Sondas: &readiness.Sondas{
			Puerto: func(context.Context, int) bool { return true },
			Salud:  func(context.Context, int, string) bool { return true },
		},
	}
}

func (f fixtureReceta) leer(t *testing.T, nombre string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(f.dir, nombre))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	return string(b)
}

func (f fixtureReceta) pidDemonio(t *testing.T) int {
	t.Helper()
	pid, err := strconv.Atoi(strings.TrimSpace(f.leer(t, "demonio.pid")))
	if err != nil {
		t.Fatalf("no hay demonio de la receta: %v", err)
	}
	return pid
}

func arrancarReceta(t *testing.T, r *Receta, ped PedidoReceta) *CorridaReceta {
	t.Helper()
	c, err := r.Arrancar(context.Background(), ped)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Parar(context.Background()) })
	return c
}

func esperarReceta(t *testing.T, c *CorridaReceta) readiness.Resultado {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	r, err := c.Esperar(ctx)
	if err != nil {
		t.Fatalf("seguía arrancando: %+v", r)
	}
	return r
}

// hasta espera a que se cumpla la condición.
func hasta(t *testing.T, que string, cond func() bool) {
	t.Helper()
	fin := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(fin) {
			t.Fatalf("no se cumplió: %s", que)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func vivoPID(pid int) bool { return testsys.Vivo(pid) }

type sinContenedores struct{}

func (sinContenedores) Contenedores(context.Context, ...string) ([]docker.Contenedor, error) {
	return nil, nil
}

// El criterio del hito, de punta a punta: la receta arranca, status se refleja,
// una acción del manifiesto se ejecuta, un nombre fuera del manifiesto es un 400,
// lo que la receta dejó vivo se adopta y down lo apaga.
func TestRecetaCicloCompleto(t *testing.T) {
	f := nuevoFixture(t)
	acciones := map[string]string{"Recargar datos": "sembrar", "Romper": "romper"}
	var cambios []string
	var mu sync.Mutex
	ped := f.pedido(acciones)
	ped.AlCambiar = func(r readiness.Resultado) { mu.Lock(); cambios = append(cambios, r.Estado); mu.Unlock() }
	r := NuevaReceta(&descubrir.Propio{Docker: sinContenedores{}})
	c := arrancarReceta(t, r, ped)

	if res := esperarReceta(t, c); res.Estado != readiness.Listo {
		t.Fatalf("la receta debía quedar lista: %+v", res)
	}
	if got := strings.Count(f.leer(t, "verbos"), "up"); got != 1 {
		t.Fatalf("up debía correr una vez, corrió %d", got)
	}
	if c.App == nil || c.App.Puerto != 40123 || c.App.URL != "http://localhost:40123" {
		t.Fatalf("app: %+v", c.App)
	}

	// Una acción del manifiesto se ejecuta (y el nombre elige el verbo).
	if got := c.Acciones(); !slices.Equal(got, []string{"Recargar datos", "Romper"}) {
		t.Fatalf("acciones: %v", got)
	}
	if err := c.Accion(context.Background(), "Recargar datos"); err != nil {
		t.Fatal(err)
	}
	if f.leer(t, "acciones") != "sembrar\n" {
		t.Fatalf("la acción no corrió: %q", f.leer(t, "acciones"))
	}
	// Una acción que termina con error lo dice, sin citar su salida, y no es un 400.
	err := c.Accion(context.Background(), "Romper")
	if !errors.Is(err, ErrAccionFallo) || errors.Is(err, manifiesto.ErrInvalido) || !strings.Contains(err.Error(), "código 5") {
		t.Fatalf("error de la acción: %v", err)
	}
	if strings.Contains(err.Error(), "salió mal") {
		t.Fatalf("el error no debe citar la salida de la receta: %v", err)
	}

	// Un nombre fuera del manifiesto es un error de quien pide (400) y no ejecuta nada.
	for _, nombre := range []string{"Borrar todo", "sembrar", "up", "down", "Recargar datos; touch pwned", "", "../../etc/passwd"} {
		err := c.Accion(context.Background(), nombre)
		if !errors.Is(err, ErrAccionDesconocida) || !errors.Is(err, manifiesto.ErrInvalido) {
			t.Errorf("%q: debía ser un nombre desconocido (400): %v", nombre, err)
		}
	}
	if f.leer(t, "acciones") != "sembrar\n" || strings.Count(f.leer(t, "verbos"), "down") != 0 {
		t.Fatalf("un nombre desconocido no debe ejecutar nada: acciones=%q verbos=%q", f.leer(t, "acciones"), f.leer(t, "verbos"))
	}
	if _, err := os.Stat(filepath.Join(f.raiz, "pwned")); err == nil {
		t.Fatal("se coló texto de la petición en el comando")
	}

	// Lo que up dejó vivo se adopta por su entorno aunque no cuelgue de amnesia.
	demonio := f.pidDemonio(t)
	if runtime.GOOS == "linux" {
		o, err := c.Adoptados(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		var adoptado bool
		for _, m := range o.Miembros {
			if m.PID == demonio {
				adoptado = true
				if m.Origen != domain.OrigenEtiqueta {
					t.Errorf("el demonio debía adoptarse por la etiqueta de entorno, no por %q", m.Origen)
				}
			}
		}
		if !adoptado {
			t.Fatalf("el demonio %d de la receta no se adoptó: %+v", demonio, o.Miembros)
		}
		l, err := c.Lanzado(context.Background())
		if err != nil || l.Tipo != "receta" || l.Nombre != "nub-144" || !slices.Contains(l.PIDs, demonio) {
			t.Fatalf("lanzado: %+v, %v", l, err)
		}
	}

	// Los logs salen de `logs` y no llevan el valor del secreto.
	txt, err := c.Logs(context.Background())
	if err != nil || !strings.Contains(txt, "linea de log uno") || strings.Contains(txt, "valor-muy-secreto-123") || !strings.Contains(txt, "token=***") {
		t.Fatalf("logs: %q, %v", txt, err)
	}
	if b, _ := os.ReadFile(c.Log); !strings.Contains(string(b), "up: listo") || !strings.Contains(string(b), "--- amnesia: up") {
		t.Fatalf("el log del entorno debe llevar la salida de up: %q", b)
	}

	// down apaga lo que up dejó y el estado lo refleja; es idempotente.
	if err := c.Parar(context.Background()); err != nil {
		t.Fatal(err)
	}
	if st := c.Estado(); st.Estado != domain.EntornoApagado {
		t.Fatalf("estado tras Parar: %+v", st)
	}
	hasta(t, "el demonio muere con down", func() bool { return !vivoPID(demonio) })
	if err := c.Parar(context.Background()); err != nil {
		t.Fatalf("Parar debe ser idempotente: %v", err)
	}
	if got := strings.Count(f.leer(t, "verbos"), "down"); got != 1 {
		t.Fatalf("down debía correr una vez, corrió %d", got)
	}
	if err := c.Accion(context.Background(), "Recargar datos"); !errors.Is(err, ErrRecetaApagada) {
		t.Fatalf("con el entorno apagado no hay acciones: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(cambios, []string{readiness.Listo, domain.EntornoApagado}) {
		t.Fatalf("cambios de estado: %v", cambios)
	}
}

// status se refleja mientras corre: si la receta dice que no hay nada arriba el
// entorno cae (con la frase de la receta) y, si se recupera, vuelve a estar listo.
func TestRecetaStatusSeRefleja(t *testing.T) {
	f := nuevoFixture(t)
	c := arrancarReceta(t, NuevaReceta(nil), f.pedido(nil))
	if res := esperarReceta(t, c); res.Estado != readiness.Listo {
		t.Fatalf("debía quedar lista: %+v", res)
	}

	if err := os.Remove(filepath.Join(f.dir, "arriba")); err != nil {
		t.Fatal(err)
	}
	hasta(t, "caído con la frase de status", func() bool {
		st := c.Estado()
		return st.Estado == readiness.Caido && st.Motivo == "falta el demonio"
	})

	if err := os.WriteFile(filepath.Join(f.dir, "arriba"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	hasta(t, "vuelve a estar listo", func() bool { return c.Estado().Estado == readiness.Listo })
}

// «arrancando» en status mantiene el estado hasta que la receta diga otra cosa.
func TestRecetaStatusArrancandoNoSeDaPorListo(t *testing.T) {
	f := nuevoFixture(t)
	if err := os.WriteFile(filepath.Join(f.dir, "arrancando"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	c := arrancarReceta(t, NuevaReceta(nil), f.pedido(nil))
	time.Sleep(400 * time.Millisecond) // más que la gracia: sigue arrancando
	if st := c.Estado(); st.Estado != readiness.Arrancando {
		t.Fatalf("status dice «arrancando»: %+v", st)
	}
	if err := os.Remove(filepath.Join(f.dir, "arrancando")); err != nil {
		t.Fatal(err)
	}
	if res := esperarReceta(t, c); res.Estado != readiness.Listo {
		t.Fatalf("debía quedar lista: %+v", res)
	}
}

func TestRecetaUpFallaDiceElMotivo(t *testing.T) {
	f := nuevoFixture(t)
	if err := os.WriteFile(filepath.Join(f.dir, "up-falla"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	c := arrancarReceta(t, NuevaReceta(nil), f.pedido(nil))
	res := esperarReceta(t, c)
	if res.Estado != readiness.Caido || !strings.Contains(res.Motivo, "up") || !strings.Contains(res.Motivo, "código 1") || !strings.Contains(res.Motivo, "Fatal error") {
		t.Fatalf("up falló: %+v", res)
	}
	if strings.Contains(res.Motivo, "base de datos") {
		t.Fatalf("el motivo no cita el log: %+v", res)
	}
}

func TestRecetaUpQueSePasaDelTiempoSeMata(t *testing.T) {
	f := nuevoFixture(t)
	viejo := topeUp
	topeUp = 300 * time.Millisecond
	t.Cleanup(func() { topeUp = viejo })
	// up = lento: un sleep de 30 s que hay que matar.
	m := f.manifiesto(nil)
	script := strings.Replace(recetaFixture, "up)\n", "up)\n    sleep 30\n", 1)
	if err := os.WriteFile(f.ruta, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	ped := f.pedido(nil)
	ped.Manifiesto = m
	ini := time.Now()
	c := arrancarReceta(t, NuevaReceta(nil), ped)
	res := esperarReceta(t, c)
	if res.Estado != readiness.Caido || !strings.Contains(res.Motivo, "tiempo") {
		t.Fatalf("up debía vencer: %+v", res)
	}
	if time.Since(ini) > 5*time.Second {
		t.Fatalf("no se mató a tiempo: %v", time.Since(ini))
	}
}

// Una receta recién apagada por Parar mientras up aún corre: se corta up y se llama a down.
func TestRecetaPararCortaUpYLlamaADown(t *testing.T) {
	f := nuevoFixture(t)
	script := strings.Replace(recetaFixture, "up)\n", "up)\n    sleep 30\n", 1)
	if err := os.WriteFile(f.ruta, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	c, err := NuevaReceta(nil).Arrancar(context.Background(), f.pedido(nil))
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	ini := time.Now()
	if err := c.Parar(context.Background()); err != nil {
		t.Fatal(err)
	}
	if time.Since(ini) > 5*time.Second {
		t.Fatalf("Parar tardó %v", time.Since(ini))
	}
	if !strings.Contains(f.leer(t, "verbos"), "down") {
		t.Fatalf("Parar debe llamar a down: %q", f.leer(t, "verbos"))
	}
	if st := c.Estado(); st.Estado != domain.EntornoApagado {
		t.Fatalf("estado: %+v", st)
	}
}

// Parar con un down que falla no da el entorno por apagado y se puede reintentar.
func TestRecetaPararFallidoSePuedeReintentar(t *testing.T) {
	f := nuevoFixture(t)
	c := arrancarReceta(t, NuevaReceta(nil), f.pedido(nil))
	esperarReceta(t, c)
	demonio := f.pidDemonio(t)

	// Sin permisos de ejecución la receta no corre: down falla.
	if err := os.Chmod(f.ruta, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := c.Parar(context.Background()); err == nil {
		t.Fatal("down no pudo correr y Parar debía fallar")
	}
	if st := c.Estado(); st.Estado == domain.EntornoApagado {
		t.Fatalf("no debe darse por apagado: %+v", st)
	}
	if err := os.Chmod(f.ruta, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := c.Parar(context.Background()); err != nil {
		t.Fatal(err)
	}
	hasta(t, "el demonio muere", func() bool { return !vivoPID(demonio) })
}

// Retomar vigila un entorno que ya estaba arriba sin volver a llamar a up.
func TestRecetaRetomar(t *testing.T) {
	f := nuevoFixture(t)
	// Sin nada arriba: apagado, y no se vigila.
	c, err := NuevaReceta(nil).Retomar(context.Background(), f.pedido(nil))
	if err != nil {
		t.Fatal(err)
	}
	if res := esperarReceta(t, c); res.Estado != domain.EntornoApagado {
		t.Fatalf("sin nada arriba: %+v", res)
	}
	if f.leer(t, "verbos") != "" {
		t.Fatalf("Retomar no debe llamar a up: %q", f.leer(t, "verbos"))
	}

	// Con la receta arriba, queda lista.
	if err := os.WriteFile(filepath.Join(f.dir, "arriba"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	c, err = NuevaReceta(nil).Retomar(context.Background(), f.pedido(nil))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Parar(context.Background()) })
	if res := esperarReceta(t, c); res.Estado != readiness.Listo {
		t.Fatalf("retomada: %+v", res)
	}
	if strings.Contains(f.leer(t, "verbos"), "up") {
		t.Fatalf("Retomar no debe llamar a up: %q", f.leer(t, "verbos"))
	}
}

// La receta recibe las variables AMNESIA_*, no hereda el entorno del daemon y
// las AMNESIA_* de amnesia no se pueden pisar con el Env del pedido.
func TestRecetaEntornoDelProceso(t *testing.T) {
	f := nuevoFixture(t)
	t.Setenv("VARIABLE_DEL_DAEMON", "no-debe-llegar")
	ped := f.pedido(map[string]string{"Ver entorno": "entorno"})
	ped.Env[descubrir.VariableEntorno] = "otro-entorno" // intento de pisar la marca
	ped.Env["AMNESIA_PORT_5"] = "1"                     // un puerto que amnesia no reservó
	ped.Env["amnesia_tarjeta"] = "minusculas"           // el prefijo no distingue mayúsculas
	ped.URL = "http://nub-144.localhost:7777"
	c := arrancarReceta(t, NuevaReceta(nil), ped)
	esperarReceta(t, c)
	if err := c.Accion(context.Background(), "Ver entorno"); err != nil {
		t.Fatal(err)
	}
	got := f.leer(t, "entorno.txt")
	for _, quiero := range []string{
		"ENTORNO=nub-144 ", "TARJETA=NUB-144", "WS=nimbo", "WT=" + f.raiz,
		"P0=40123 P1=40124 P5= PORT=40123", "URL=http://nub-144.localhost:7777", "AJENA=\n",
	} {
		if !strings.Contains(got, quiero) {
			t.Errorf("falta %q en:\n%s", quiero, got)
		}
	}
}

// Sin URL ni puertos, las AMNESIA_* del Env del pedido tampoco llegan a la receta:
// no se pueden pisar ni las que amnesia deja sin fijar.
func TestRecetaEntornoSinPuertosNoDejaPisarAMNESIA(t *testing.T) {
	f := nuevoFixture(t)
	ped := f.pedido(map[string]string{"Ver entorno": "entorno"})
	ped.Puertos = nil
	ped.URL = ""
	ped.Env["AMNESIA_URL"] = "http://evil.example"
	ped.Env["AMNESIA_PORT_0"] = "6666"
	ped.Env["AMNESIA_PORT_5"] = "7777"
	ped.Env["PORT"] = "8888" // PORT no es de amnesia: lo del pedido se respeta
	c := arrancarReceta(t, NuevaReceta(nil), ped)
	esperarReceta(t, c)
	if err := c.Accion(context.Background(), "Ver entorno"); err != nil {
		t.Fatal(err)
	}
	got := f.leer(t, "entorno.txt")
	if !strings.Contains(got, "P0= P1= P5= PORT=8888 URL=\n") {
		t.Fatalf("las AMNESIA_* del pedido no deben llegar:\n%s", got)
	}
	if strings.Contains(got, "evil") {
		t.Fatalf("se coló AMNESIA_URL:\n%s", got)
	}
}

func TestRecetaEntornoPersonalizado(t *testing.T) {
	f := nuevoFixture(t)
	r := NuevaReceta(nil)
	r.Entorno = func(extra map[string]string) []string {
		out := []string{"PATH=" + os.Getenv("PATH"), "DE_IDENTIDAD=si"}
		for k, v := range extra {
			out = append(out, k+"="+v)
		}
		return out
	}
	script := strings.Replace(recetaFixture, `echo "AJENA=$VARIABLE_DEL_DAEMON"`, `echo "ID=$DE_IDENTIDAD"`, 1)
	if err := os.WriteFile(f.ruta, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	c := arrancarReceta(t, r, f.pedido(map[string]string{"Ver entorno": "entorno"}))
	esperarReceta(t, c)
	if err := c.Accion(context.Background(), "Ver entorno"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(f.leer(t, "entorno.txt"), "ID=si") {
		t.Fatalf("el Entorno del nivel debía usarse:\n%s", f.leer(t, "entorno.txt"))
	}
}

func TestRecetaValidacionDelPedido(t *testing.T) {
	f := nuevoFixture(t)
	r := NuevaReceta(nil)
	ctx := context.Background()

	if _, err := r.Arrancar(ctx, PedidoReceta{Manifiesto: manif("sleep 1", nil), Raiz: f.raiz, Slug: "x", Estado: f.estado}); !errors.Is(err, ErrNivelReceta) {
		t.Errorf("nivel proceso: %v", err)
	}

	casos := map[string]func(*PedidoReceta){
		"slug vacío":            func(p *PedidoReceta) { p.Slug = "" },
		"slug con basura":       func(p *PedidoReceta) { p.Slug = "a b=c" },
		"receta inexistente":    func(p *PedidoReceta) { p.Manifiesto.Receta = filepath.Join(f.dir, "no-existe.sh") },
		"receta es carpeta":     func(p *PedidoReceta) { p.Manifiesto.Receta = f.dir },
		"receta relativa fuera": func(p *PedidoReceta) { p.Manifiesto.Receta = "../receta.sh" },
		"dir fuera del repo":    func(p *PedidoReceta) { p.Manifiesto.Dir = "../otro" },
		"acción vacía":          func(p *PedidoReceta) { p.Manifiesto.Acciones = map[string]string{"X": "  "} },
		"acción mal citada":     func(p *PedidoReceta) { p.Manifiesto.Acciones = map[string]string{"X": "sembrar 'sin cerrar"} },
		"regex inválida":        func(p *PedidoReceta) { p.Manifiesto.App = &manifiesto.App{Falla: "("} },
	}
	for nombre, mut := range casos {
		ped := f.pedido(nil)
		mut(&ped)
		_, err := r.Arrancar(ctx, ped)
		if !errors.Is(err, manifiesto.ErrInvalido) {
			t.Errorf("%s: debía ser un manifiesto inválido (400): %v", nombre, err)
		}
	}

	// Sin permiso de ejecución se explica.
	sinX := filepath.Join(t.TempDir(), "r.sh")
	if err := os.WriteFile(sinX, []byte("#!/bin/sh\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ped := f.pedido(nil)
	ped.Manifiesto.Receta = sinX
	if _, err := r.Arrancar(ctx, ped); !errors.Is(err, manifiesto.ErrInvalido) || !strings.Contains(err.Error(), "ejecutable") {
		t.Errorf("sin permiso de ejecución: %v", err)
	}

	// Sin dónde dejar el log.
	ped = f.pedido(nil)
	ped.Estado = ""
	if _, err := r.Arrancar(ctx, ped); err == nil {
		t.Error("sin Estado ni Log debía fallar")
	}
	// Un puerto imposible.
	ped = f.pedido(nil)
	ped.Puertos = []int{70000}
	if _, err := r.Arrancar(ctx, ped); err == nil {
		t.Error("un puerto fuera de rango debía fallar")
	}
}

// Una receta dentro del repo (ruta relativa) corre desde la subcarpeta que diga el manifiesto.
func TestRecetaRelativaAlRepoYDir(t *testing.T) {
	f := nuevoFixture(t)
	sub := filepath.Join(f.raiz, "scripts")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\ncase \"$1\" in\n status) pwd > \"$FIXTURE_DIR/cwd\"; echo listo;;\n up) ;;\n down) ;;\nesac\n"
	if err := os.WriteFile(filepath.Join(sub, "r.sh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	ped := f.pedido(nil)
	ped.Manifiesto = manifiesto.Manifiesto{Nivel: manifiesto.NivelReceta, Receta: "scripts/r.sh", Dir: "scripts"}
	c := arrancarReceta(t, NuevaReceta(nil), ped)
	esperarReceta(t, c)
	hasta(t, "status corrió desde Dir", func() bool {
		return strings.TrimSpace(f.leer(t, "cwd")) == mustEval(t, sub)
	})
}

func mustEval(t *testing.T, p string) string {
	t.Helper()
	r, err := filepath.EvalSymlinks(p)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// Una receta que se pasa de tiempo en una acción se corta y lo dice.
func TestRecetaAccionConTope(t *testing.T) {
	f := nuevoFixture(t)
	viejo := topeAccion
	topeAccion = 200 * time.Millisecond
	t.Cleanup(func() { topeAccion = viejo })
	c := arrancarReceta(t, NuevaReceta(nil), f.pedido(map[string]string{"Lenta": "lento"}))
	esperarReceta(t, c)
	ini := time.Now()
	err := c.Accion(context.Background(), "Lenta")
	if !errors.Is(err, ErrAccionFallo) || !strings.Contains(err.Error(), "tiempo") {
		t.Fatalf("acción lenta: %v", err)
	}
	if time.Since(ini) > 5*time.Second {
		t.Fatalf("no se cortó: %v", time.Since(ini))
	}
}

// observarCambios devuelve los estados que avisa la corrida, para comprobar que
// no pasó por uno que no debía.
type observadorCambios struct {
	mu sync.Mutex
	l  []readiness.Resultado
}

func (o *observadorCambios) alCambiar(r readiness.Resultado) {
	o.mu.Lock()
	o.l = append(o.l, r)
	o.mu.Unlock()
}

func (o *observadorCambios) estados() []string {
	o.mu.Lock()
	defer o.mu.Unlock()
	out := make([]string, 0, len(o.l))
	for _, r := range o.l {
		out = append(out, r.Estado)
	}
	return out
}

// La gracia de status absorbe que la receta registre sus servicios un instante
// después de que up vuelva: status dice «caido» justo tras up y luego «listo», y
// el entorno no pasa por Caido ni Esperar vuelve con Caido.
func TestRecetaGraciaTrasUp(t *testing.T) {
	// La gracia de esta prueba es de 1 s (la del resto, 250 ms): status dice
	// «caido» 300 ms tras up, con 700 ms de margen hasta que se agota, para que
	// una máquina cargada no la haga fallar por poco.
	const gracia = time.Second
	casos := []struct {
		nombre  string
		upTarda string // lo que tarda up (0 = nada)
	}{
		{"up rápido", ""},
		// Más que la gracia: la gracia cuenta desde que up termina, no desde que empieza.
		{"up más lento que la gracia", "1.2"},
	}
	for _, k := range casos {
		t.Run(k.nombre, func(t *testing.T) {
			f := nuevoFixture(t)
			previa := graciaStatus
			graciaStatus = gracia
			t.Cleanup(func() { graciaStatus = previa })
			if k.upTarda != "" {
				if err := os.WriteFile(filepath.Join(f.dir, "up-tarda"), []byte(k.upTarda), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			// status dice «caido» durante 300 ms tras up y luego «listo».
			if err := os.WriteFile(filepath.Join(f.dir, "arriba-tarda"), []byte("0.3"), 0o644); err != nil {
				t.Fatal(err)
			}
			var obs observadorCambios
			ped := f.pedido(nil)
			ped.AlCambiar = obs.alCambiar
			c := arrancarReceta(t, NuevaReceta(nil), ped)
			res := esperarReceta(t, c)
			if res.Estado != readiness.Listo {
				t.Fatalf("Esperar debía volver con listo, volvió con %+v", res)
			}
			for _, e := range obs.estados() {
				if e == readiness.Caido {
					t.Fatalf("pasó por caído dentro de la gracia: %v", obs.estados())
				}
			}
		})
	}
}

// Pasada la gracia, un status que sigue diciendo «caido» sí tira el entorno, con la
// frase de la receta.
func TestRecetaCaidoPasadaLaGracia(t *testing.T) {
	f := nuevoFixture(t)
	if err := os.WriteFile(filepath.Join(f.dir, "nunca-arriba"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	ini := time.Now()
	c := arrancarReceta(t, NuevaReceta(nil), f.pedido(nil))
	res := esperarReceta(t, c)
	if res.Estado != readiness.Caido || res.Motivo != "falta el demonio" {
		t.Fatalf("debía caer con la frase de status: %+v", res)
	}
	if d := time.Since(ini); d < graciaStatus {
		t.Fatalf("cayó antes de agotar la gracia (%v < %v)", d, graciaStatus)
	}
}

// Una acción en curso y down no corren a la vez: Parar espera a la acción, y una
// acción que llega después de Parar no corre.
func TestRecetaAccionYPararNoSeSolapan(t *testing.T) {
	f := nuevoFixture(t)
	c := arrancarReceta(t, NuevaReceta(nil), f.pedido(map[string]string{"Medio": "medio"}))
	esperarReceta(t, c)

	errAcc := make(chan error, 1)
	go func() { errAcc <- c.Accion(context.Background(), "Medio") }()
	hasta(t, "la acción empezó", func() bool { return strings.Contains(f.leer(t, "orden"), "medio-ini") })

	if err := c.Parar(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := <-errAcc; err != nil {
		t.Fatalf("la acción en curso debía terminar bien: %v", err)
	}
	if got := f.leer(t, "orden"); got != "medio-ini\nmedio-fin\ndown\n" {
		t.Fatalf("down corrió a la vez que la acción: %q", got)
	}
	if err := c.Accion(context.Background(), "Medio"); !errors.Is(err, ErrRecetaApagada) {
		t.Fatalf("tras Parar no hay acciones: %v", err)
	}
	if got := f.leer(t, "orden"); strings.Count(got, "medio-ini") != 1 {
		t.Fatalf("una acción corrió tras down: %q", got)
	}
}

// Parar que espera a una acción larga respeta el contexto de quien lo llama.
func TestRecetaPararEsperandoRespetaElContexto(t *testing.T) {
	f := nuevoFixture(t)
	c := arrancarReceta(t, NuevaReceta(nil), f.pedido(map[string]string{"Lenta": "lento"}))
	esperarReceta(t, c)
	viejo := topeAccion
	topeAccion = 2 * time.Second
	t.Cleanup(func() { topeAccion = viejo })
	fin := make(chan struct{})
	go func() { defer close(fin); _ = c.Accion(context.Background(), "Lenta") }()
	time.Sleep(100 * time.Millisecond)

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if err := c.Parar(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Parar debía rendirse con el contexto: %v", err)
	}
	if st := c.Estado(); st.Estado == domain.EntornoApagado {
		t.Fatalf("no debe darse por apagado: %+v", st)
	}
	<-fin
}

// Un status que deja un hijo con la salida abierta (un demonio que heredó stdout)
// y termina con 0 es un status que respondió: no cuenta como fallo ni abandona
// el entorno.
func TestRecetaStatusConHijoQueRetieneLaSalida(t *testing.T) {
	f := nuevoFixture(t)
	viejoEspera, viejoMax := esperaSalida, maxFallosEstado
	esperaSalida, maxFallosEstado = 50*time.Millisecond, 2
	t.Cleanup(func() { esperaSalida, maxFallosEstado = viejoEspera, viejoMax })
	if err := os.WriteFile(filepath.Join(f.dir, "status-con-hijo"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	c := arrancarReceta(t, NuevaReceta(nil), f.pedido(nil))
	if res := esperarReceta(t, c); res.Estado != readiness.Listo {
		t.Fatalf("debía quedar lista: %+v", res)
	}
	l, err := c.consultar(context.Background())
	if err != nil || !l.vivo {
		t.Fatalf("status con un hijo colgado: %+v, %v", l, err)
	}
	// Varias vueltas más que maxFallosEstado: si contaran como fallo, ya habría caído.
	time.Sleep(600 * time.Millisecond)
	if st := c.Estado(); st.Estado != readiness.Listo {
		t.Fatalf("el hijo con la salida abierta tiró el entorno: %+v", st)
	}
}

func TestLeerStatus(t *testing.T) {
	c := &CorridaReceta{env: map[string]string{"S": "contraseña-larga-1"}}
	casos := []struct {
		nombre       string
		cod          int
		salida       string
		vivo, arr, a bool
		motivo       string
	}{
		{"código 0 sin texto", 0, "", true, false, false, ""},
		{"código 0 con texto libre", 0, "todo en orden\n", true, false, false, ""},
		{"código 3 sin texto", 3, "", false, false, false, "la receta dice que no está arriba (status terminó con código 3)"},
		{"código 3 con texto libre", 3, "no pude conectar\n", false, false, false, "la receta dice que no está arriba (status terminó con código 3)"},
		{"listo", 0, "listo\n", true, false, false, ""},
		{"caido con frase", 0, "Caído: falta postgres\n", false, false, false, "falta postgres"},
		{"caido con código", 1, "caido - sin red", false, false, false, "sin red"},
		{"apagado", 0, "apagado\n", false, false, true, "la receta dice que no hay nada arriba"},
		{"arrancando", 0, "\n\narrancando: migrando", true, true, false, ""},
		{"arrancando con código distinto de 0 no es vivo", 2, "arrancando", false, false, false, "la receta dice que no está arriba (status terminó con código 2)"},
		{"listo con código distinto de 0 manda el código", 4, "listo: sí", false, false, false, "la receta dice que no está arriba (status terminó con código 4)"},
		{"oculta secretos", 1, "caido: falla con contraseña-larga-1 en la url", false, false, false, "falla con *** en la url"},
		{"control y largo", 1, "caido: a\x1b[31m" + strings.Repeat("b", 400), false, false, false, "a[31m" + strings.Repeat("b", maxMotivoStatus-5) + "…"},
	}
	for _, k := range casos {
		l := c.leerStatus(k.cod, k.salida)
		if l.vivo != k.vivo || l.arrancando != k.arr || l.apagado != k.a || l.motivo != k.motivo {
			t.Errorf("%s: %+v, quería vivo=%v arrancando=%v apagado=%v motivo=%q", k.nombre, l, k.vivo, k.arr, k.a, k.motivo)
		}
	}
}

func TestColaBytes(t *testing.T) {
	q := &colaBytes{max: 8}
	q.Write([]byte("abcd"))
	q.Write([]byte("efghij"))
	if string(q.bytes()) != "cdefghij" {
		t.Fatalf("cola: %q", q.bytes())
	}
	q.Write([]byte("0123456789"))
	if string(q.bytes()) != "23456789" {
		t.Fatalf("cola: %q", q.bytes())
	}
}
