package ejecutar

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/entorno/contratos"
	"github.com/antoniojosev/amnesia/internal/testsys"
	"github.com/antoniojosev/amnesia/internal/workspace"
)

// TestMain permite que el binario de pruebas actúe como un "daemon" real que se
// puede matar con SIGKILL (ver TestReadopcionTrasMatarAlDaemon).
func TestMain(m *testing.M) {
	if dir := os.Getenv("EJECUTAR_TEST_DEMONIO"); dir != "" {
		demonio(dir)
		return
	}
	os.Exit(m.Run())
}

func demonio(dir string) {
	e, err := Nuevo(Config{Dir: dir})
	if err != nil {
		panic(err)
	}
	u, err := e.Arrancar(context.Background(), Spec{
		Nombre: "arbol", Dueño: "demonio",
		Cmd: []string{"sh", "-c", "sleep 300 & sleep 300 & wait"},
	})
	if err != nil {
		panic(err)
	}
	println := func(s string) { os.Stdout.WriteString(s + "\n") }
	println(u.ID)
	println(strconv.Itoa(u.PIDs[0]))
	select {} // vive hasta que lo maten
}

func nuevo(t *testing.T, mod func(*Config)) *Ejecutor {
	t.Helper()
	cfg := Config{Dir: t.TempDir(), Gracia: 300 * time.Millisecond, Capacidades: &Capacidades{Motivo: "prueba sin systemd"}}
	if mod != nil {
		mod(&cfg)
	}
	e, err := Nuevo(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { // que un fallo no deje procesos sueltos
		e.mu.Lock()
		var ids []string
		for id := range e.unidades {
			ids = append(ids, id)
		}
		e.mu.Unlock()
		for _, id := range ids {
			e.Parar(context.Background(), id)
		}
	})
	return e
}

// plazoCondicion es el plazo de las esperas por una condición (no de las que
// miden un tiempo): las condiciones salen en cuanto se cumplen, así que un plazo
// largo no alarga las pruebas que pasan y sí aguanta una máquina cargada.
const plazoCondicion = 20 * time.Second

func esperarQue(t *testing.T, que string, tope time.Duration, cond func() bool) {
	t.Helper()
	fin := time.Now().Add(tope)
	for !cond() {
		if time.Now().After(fin) {
			t.Fatalf("no ocurrió a tiempo: %s", que)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func leerTodo(t *testing.T, e *Ejecutor, id string, desde int64) string {
	t.Helper()
	r, err := e.Logs(context.Background(), id, desde)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	b, _ := io.ReadAll(r)
	return string(b)
}

func estado(t *testing.T, e *Ejecutor, id string) contratos.Estado {
	t.Helper()
	st, err := e.Estado(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func vivosDe(pids []int) []int {
	var v []int
	for _, p := range pids {
		if existe(p) && len(arbol(0, []int{p})) > 0 {
			v = append(v, p)
		}
	}
	return v
}

func requiereSh(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("solo unix")
	}
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("sin sh")
	}
}

func TestArrancarLogYEntorno(t *testing.T) {
	requiereSh(t)
	t.Setenv("SECRETO_DEL_DAEMON", "no-debe-heredarse")
	e := nuevo(t, nil)
	u, err := e.Arrancar(context.Background(), Spec{
		Nombre: "Mi App!", Dir: t.TempDir(), Dueño: "amnesia/ws/nub-1",
		Cmd: []string{"sh", "-c", "echo hola; echo oops >&2; env"},
		Env: map[string]string{"FOO": "bar", "AMNESIA_ENV": "nub-1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(u.ID, "mi-app-") || len(u.PIDs) != 1 || u.Log == "" {
		t.Fatalf("unidad rara: %+v", u)
	}
	esperarQue(t, "termina", 5*time.Second, func() bool { return !estado(t, e, u.ID).Vivo })
	st := estado(t, e, u.ID)
	if st.Salida == nil || *st.Salida != 0 {
		t.Fatalf("salida = %v", st.Salida)
	}
	log := leerTodo(t, e, u.ID, 0)
	for _, quiero := range []string{"hola", "oops", "FOO=bar", "AMNESIA_ENV=nub-1", "AMNESIA_UNIT=" + u.ID} {
		if !strings.Contains(log, quiero) {
			t.Errorf("el log no tiene %q:\n%s", quiero, log)
		}
	}
	if strings.Contains(log, "SECRETO_DEL_DAEMON") {
		t.Error("el hijo heredó el entorno del daemon")
	}
	if fi, err := os.Stat(u.Log); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("el log debe ser 0600: %v %v", fi, err)
	}
}

func TestEntornoInyectado(t *testing.T) {
	requiereSh(t)
	e := nuevo(t, func(c *Config) {
		c.Entorno = func(s Spec) []string {
			return []string{"PATH=" + os.Getenv("PATH"), "DEL_WORKSPACE=" + s.Env["X"]}
		}
	})
	u, err := e.Arrancar(context.Background(), Spec{Nombre: "x", Cmd: []string{"sh", "-c", "echo $DEL_WORKSPACE"}, Env: map[string]string{"X": "ok"}})
	if err != nil {
		t.Fatal(err)
	}
	esperarQue(t, "termina", 5*time.Second, func() bool { return !estado(t, e, u.ID).Vivo })
	if got := strings.TrimSpace(leerTodo(t, e, u.ID, 0)); got != "ok" {
		t.Fatalf("log = %q", got)
	}
}

func TestLogsDesdeDesplazamiento(t *testing.T) {
	requiereSh(t)
	e := nuevo(t, nil)
	u, _ := e.Arrancar(context.Background(), Spec{Nombre: "l", Cmd: []string{"sh", "-c", "printf 0123456789"}})
	esperarQue(t, "termina", 5*time.Second, func() bool { return !estado(t, e, u.ID).Vivo })
	if got := leerTodo(t, e, u.ID, 4); got != "456789" {
		t.Fatalf("desde 4 = %q", got)
	}
	if _, err := e.Logs(context.Background(), u.ID, -1); err == nil {
		t.Error("desplazamiento negativo debe fallar")
	}
	if _, err := e.Logs(context.Background(), "no-existe", 0); err != contratos.ErrNoEncontrado {
		t.Errorf("err = %v", err)
	}
}

func TestLogEnRutaPedida(t *testing.T) {
	requiereSh(t)
	e := nuevo(t, nil)
	ruta := filepath.Join(t.TempDir(), "sub", "mi.log")
	u, err := e.Arrancar(context.Background(), Spec{Nombre: "l", Log: ruta, Cmd: []string{"sh", "-c", "echo aqui"}})
	if err != nil {
		t.Fatal(err)
	}
	esperarQue(t, "termina", 5*time.Second, func() bool { return !estado(t, e, u.ID).Vivo })
	if b, _ := os.ReadFile(ruta); strings.TrimSpace(string(b)) != "aqui" {
		t.Fatalf("log = %q", b)
	}
}

func TestArrancarErrores(t *testing.T) {
	e := nuevo(t, nil)
	ctx := context.Background()
	casos := map[string]Spec{
		"sin comando":      {Nombre: "a"},
		"carpeta ausente":  {Nombre: "a", Dir: "/no/existe/jamas", Cmd: []string{"true"}},
		"programa ausente": {Nombre: "a", Cmd: []string{"programa-que-no-existe-xyz"}},
		"compose":          {Nombre: "a", Cmd: []string{"true"}, Compose: &contratos.Compose{}},
	}
	for nombre, s := range casos {
		if _, err := e.Arrancar(ctx, s); err == nil {
			t.Errorf("%s: debía fallar", nombre)
		}
	}
	cancelado, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := e.Arrancar(cancelado, Spec{Nombre: "a", Cmd: []string{"true"}}); err == nil {
		t.Error("contexto cancelado debía fallar")
	}
	if _, err := Nuevo(Config{}); err == nil {
		t.Error("sin carpeta debía fallar")
	}
}

func TestEstadoDeUnidadInexistente(t *testing.T) {
	e := nuevo(t, nil)
	if _, err := e.Estado(context.Background(), "nada"); err != contratos.ErrNoEncontrado {
		t.Errorf("err = %v", err)
	}
	if err := e.Parar(context.Background(), "nada"); err != contratos.ErrNoEncontrado {
		t.Errorf("err = %v", err)
	}
}

func esperarArbol(t *testing.T, e *Ejecutor, id string, n int) []int {
	t.Helper()
	var pids []int
	esperarQue(t, "el árbol llega a "+strconv.Itoa(n)+" procesos", 5*time.Second, func() bool {
		pids = estado(t, e, id).PIDs
		return len(pids) >= n
	})
	return pids
}

func TestPararNoDejaHuerfanos(t *testing.T) {
	requiereSh(t)
	casos := map[string]string{
		// raíz → sh hijo → sleep; más un sleep directo: 4 procesos en el mismo grupo
		"mismo grupo": `sh -c 'sleep 300 & wait' & sleep 300 & wait`,
		// con control de trabajos cada fondo va a su propio grupo: solo el parentesco los une
		"otros grupos": `set -m; sleep 300 & sh -c 'set -m; sleep 300 & wait' & wait`,
	}
	for nombre, guion := range casos {
		t.Run(nombre, func(t *testing.T) {
			e := nuevo(t, nil)
			u, err := e.Arrancar(context.Background(), Spec{Nombre: "arbol", Cmd: []string{"sh", "-c", guion}})
			if err != nil {
				t.Fatal(err)
			}
			pids := esperarArbol(t, e, u.ID, 4)
			if err := e.Parar(context.Background(), u.ID); err != nil {
				t.Fatal(err)
			}
			if v := vivosDe(pids); len(v) > 0 {
				t.Fatalf("quedaron vivos tras Parar: %v (de %v)", v, pids)
			}
			if estado(t, e, u.ID).Vivo {
				t.Error("el estado sigue vivo")
			}
		})
	}
}

// Un proceso que hace doble fork con setsid sale de la sesión y del grupo y lo
// reparenta init: ni el grupo ni el parentesco lo encuentran, solo la marca
// AMNESIA_UNIT de su entorno. Parar tiene que apagarlo también, y Estado
// listarlo, aunque la raíz siga viva (sin scope de systemd de por medio).
func TestPararNoDejaElDobleForkConSetsid(t *testing.T) {
	requiereSh(t)
	if _, err := exec.LookPath("setsid"); err != nil {
		t.Skip("sin setsid")
	}
	if runtime.GOOS != "linux" {
		t.Skip("la marca en el entorno solo se lee en Linux")
	}
	const escapado = "sleep 345"
	t.Cleanup(func() {
		for _, p := range marcadosPorNombre(t, escapado) {
			senalar(p, syscall.SIGKILL)
		}
	})
	// Sin caché de marcados: con la de un segundo, un Estado anterior al nacimiento
	// del escapado lo escondía ese segundo más, y bajo carga el plazo no alcanzaba.
	e := nuevo(t, func(c *Config) { c.IntervaloBarrido = -1 })
	u, err := e.Arrancar(context.Background(), Spec{Nombre: "escapa", Cmd: []string{"sh", "-c", "(setsid sleep 345 &); sleep 300"}})
	if err != nil {
		t.Fatal(err)
	}
	var fuga []int
	esperarQue(t, "Estado lista al escapado", plazoCondicion, func() bool {
		fuga = fuga[:0]
		for _, p := range estado(t, e, u.ID).PIDs {
			for _, q := range marcadosPorNombre(t, escapado) {
				if p == q {
					fuga = append(fuga, p)
				}
			}
		}
		return len(fuga) == 1
	})
	if g := grupoDe(fuga[0]); g == u.PIDs[0] {
		t.Fatalf("el escapado sigue en el grupo de la raíz (%d): el caso no prueba nada", g)
	}
	if err := e.Parar(context.Background(), u.ID); err != nil {
		t.Fatal(err)
	}
	if v := marcadosPorNombre(t, escapado); len(v) > 0 {
		t.Fatalf("FUGA: quedó vivo el doble fork %v", v)
	}
	if estado(t, e, u.ID).Vivo {
		t.Error("el estado sigue vivo")
	}
}

func TestPararRematConSIGKILL(t *testing.T) {
	requiereSh(t)
	e := nuevo(t, nil)
	u, err := e.Arrancar(context.Background(), Spec{
		Nombre: "terco",
		Cmd:    []string{"sh", "-c", `trap '' TERM; while :; do sleep 1; done`},
	})
	if err != nil {
		t.Fatal(err)
	}
	pids := esperarArbol(t, e, u.ID, 2)
	ini := time.Now()
	if err := e.Parar(context.Background(), u.ID); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(ini); d < 250*time.Millisecond {
		t.Errorf("no esperó la gracia (%v): ¿cayó con SIGTERM ignorado?", d)
	}
	if v := vivosDe(pids); len(v) > 0 {
		t.Fatalf("quedaron vivos: %v", v)
	}
}

func TestPararDosVecesYTrasTerminar(t *testing.T) {
	requiereSh(t)
	e := nuevo(t, nil)
	u, _ := e.Arrancar(context.Background(), Spec{Nombre: "x", Cmd: []string{"sh", "-c", "exit 3"}})
	esperarQue(t, "termina", 5*time.Second, func() bool { return !estado(t, e, u.ID).Vivo })
	if st := estado(t, e, u.ID); st.Salida == nil || *st.Salida != 3 {
		t.Fatalf("salida = %v", st.Salida)
	}
	for range 2 {
		if err := e.Parar(context.Background(), u.ID); err != nil {
			t.Fatal(err)
		}
	}
}

func TestPararDueno(t *testing.T) {
	requiereSh(t)
	e := nuevo(t, nil)
	ctx := context.Background()
	largo := []string{"sh", "-c", "sleep 300"}
	a1, _ := e.Arrancar(ctx, Spec{Nombre: "a1", Dueño: "amnesia/ws/a", Cmd: largo})
	a2, _ := e.Arrancar(ctx, Spec{Nombre: "a2", Dueño: "amnesia/ws/a", Cmd: largo})
	b, _ := e.Arrancar(ctx, Spec{Nombre: "b", Dueño: "amnesia/ws/b", Cmd: largo})
	defer e.Parar(ctx, b.ID)
	esperarArbol(t, e, a1.ID, 1)
	if err := e.PararDueño(ctx, "amnesia/ws/a"); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{a1.ID, a2.ID} {
		if estado(t, e, id).Vivo {
			t.Errorf("%s sigue vivo", id)
		}
	}
	if !estado(t, e, b.ID).Vivo {
		t.Error("PararDueño paró a otro dueño")
	}
	if err := e.PararDueño(ctx, ""); err == nil {
		t.Error("dueño vacío debe fallar")
	}
}

func TestRegistroSinSecretos(t *testing.T) {
	requiereSh(t)
	e := nuevo(t, nil)
	u, _ := e.Arrancar(context.Background(), Spec{Nombre: "s", Cmd: []string{"sh", "-c", "sleep 300"}, Env: map[string]string{"TOKEN": "valor-secretisimo"}})
	defer e.Parar(context.Background(), u.ID)
	b, err := os.ReadFile(e.rutaRegistro(u.ID))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "valor-secretisimo") || strings.Contains(string(b), "TOKEN") {
		t.Fatalf("el registro lleva el entorno:\n%s", b)
	}
	if fi, _ := os.Stat(e.rutaRegistro(u.ID)); fi.Mode().Perm() != 0o600 {
		t.Errorf("registro con permisos %v", fi.Mode().Perm())
	}
}

// Simula un reinicio del daemon dentro del proceso: un segundo Ejecutor sobre el
// mismo registro readopta lo que vive.
func TestReadopcionEnElMismoProceso(t *testing.T) {
	requiereSh(t)
	dir := t.TempDir()
	a := nuevo(t, func(c *Config) { c.Dir = dir })
	u, _ := a.Arrancar(context.Background(), Spec{Nombre: "r", Dueño: "d", Cmd: []string{"sh", "-c", "sleep 300 & wait"}})
	pids := esperarArbol(t, a, u.ID, 2)

	b := nuevo(t, func(c *Config) { c.Dir = dir })
	st := estado(t, b, u.ID)
	if !st.Vivo || len(st.PIDs) < 2 {
		t.Fatalf("no se readoptó: %+v", st)
	}
	if err := b.Parar(context.Background(), u.ID); err != nil {
		t.Fatal(err)
	}
	if v := vivosDe(pids); len(v) > 0 {
		t.Fatalf("quedaron vivos: %v", v)
	}
	// el log de la unidad readoptada sigue accesible
	if _, err := b.Logs(context.Background(), u.ID, 0); err != nil {
		t.Fatal(err)
	}
}

func TestReadopcionTrasMatarAlDaemon(t *testing.T) {
	requiereSh(t)
	dir := t.TempDir()
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	cmd.Env = append(os.Environ(), "EJECUTAR_TEST_DEMONIO="+dir)
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	linea, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		cmd.Process.Kill()
		t.Fatalf("el daemon de prueba no dio la unidad: %v", err)
	}
	id := strings.TrimSpace(linea)

	// Quien arrancó la unidad (el daemon) muere de golpe.
	cmd.Process.Kill()
	cmd.Wait()

	// El daemon "nuevo" levanta y readopta.
	e := nuevo(t, func(c *Config) { c.Dir = dir })
	var pids []int
	esperarQue(t, "readoptada con su árbol", 5*time.Second, func() bool {
		st, err := e.Estado(context.Background(), id)
		pids = st.PIDs
		return err == nil && st.Vivo && len(pids) >= 3
	})
	if err := e.Parar(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	if v := vivosDe(pids); len(v) > 0 {
		t.Fatalf("Parar dejó huérfanos tras la readopción: %v (de %v)", v, pids)
	}
}

func TestReadopcionNoConfundePIDReutilizado(t *testing.T) {
	requiereSh(t)
	dir := t.TempDir()
	// Un proceso ajeno vivo...
	ajeno := exec.Command("sleep", "300")
	if err := ajeno.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { ajeno.Process.Kill(); ajeno.Wait() }()
	ini, err := horaInicio(ajeno.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	// ...cuyo PID figura en un registro con otra hora de inicio (PID reutilizado).
	reg := registro{ID: "viejo-1", Nombre: "viejo", PID: ajeno.Process.Pid, Inicio: ini - 3_600_000, Arranque: idArranque(), Creado: time.Now(), Cmd: []string{"x"}}
	os.MkdirAll(filepath.Join(dir, "unidades"), 0o700)
	b, _ := json.Marshal(reg)
	os.WriteFile(filepath.Join(dir, "unidades", "viejo-1.json"), b, 0o600)

	e := nuevo(t, func(c *Config) { c.Dir = dir })
	if estado(t, e, "viejo-1").Vivo {
		t.Fatal("tomó por suyo un proceso que reutilizó el PID")
	}
	if err := e.Parar(context.Background(), "viejo-1"); err != nil {
		t.Fatal(err)
	}
	if !existe(ajeno.Process.Pid) {
		t.Fatal("Parar mató a un proceso ajeno")
	}
	// y el registro quedó marcado como terminado en disco
	var leido registro
	raw, _ := os.ReadFile(filepath.Join(dir, "unidades", "viejo-1.json"))
	json.Unmarshal(raw, &leido)
	if !leido.Terminado {
		t.Error("el registro no quedó terminado")
	}
}

func TestReadopcionIgnoraRegistrosAjenos(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "unidades"), 0o700)
	os.WriteFile(filepath.Join(dir, "unidades", "roto.json"), []byte("{no es json"), 0o600)
	os.WriteFile(filepath.Join(dir, "unidades", "raro.json"), []byte(`{"id":"../../etc/passwd","pid":1}`), 0o600)
	e := nuevo(t, func(c *Config) { c.Dir = dir })
	if len(e.unidades) != 0 {
		t.Fatalf("adoptó registros inválidos: %v", e.unidades)
	}
}

func TestLimitesSinSystemdAvisaYArranca(t *testing.T) {
	requiereSh(t)
	e := nuevo(t, nil) // Capacidades sin scope
	u, err := e.Arrancar(context.Background(), Spec{
		Nombre: "l", Cmd: []string{"sh", "-c", "echo vivo"},
		Limites: domain.Limites{CPUs: 1, MemoriaMB: 64},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(u.Avisos) != 2 || !strings.Contains(u.Avisos[0], "prueba sin systemd") {
		t.Fatalf("avisos = %v", u.Avisos)
	}
	esperarQue(t, "termina", 5*time.Second, func() bool { return !estado(t, e, u.ID).Vivo })
	if !strings.Contains(leerTodo(t, e, u.ID, 0), "vivo") {
		t.Error("no corrió")
	}
}

func TestEnvoltorio(t *testing.T) {
	cmd := []string{"npm", "run", "dev"}
	caps := Capacidades{Scope: true, Memoria: true, CPU: true}

	if argv, un, av := envoltorio(caps, "x-1", domain.Limites{}, cmd); un != "" || len(av) != 0 || len(argv) != 3 {
		t.Errorf("sin límites no debe envolver: %v %q %v", argv, un, av)
	}
	argv, un, av := envoltorio(caps, "x-1", domain.Limites{CPUs: 1.5, MemoriaMB: 512}, cmd)
	if un != "amnesia-x-1.scope" || len(av) != 0 {
		t.Fatalf("unidad=%q avisos=%v", un, av)
	}
	juntos := strings.Join(argv, " ")
	for _, quiero := range []string{"systemd-run --user --scope", "--unit=amnesia-x-1.scope", "-p MemoryMax=512M", "-p CPUQuota=150%", "-- npm run dev"} {
		if !strings.Contains(juntos, quiero) {
			t.Errorf("falta %q en %s", quiero, juntos)
		}
	}
	// solo memoria disponible: CPU se avisa, memoria se aplica
	argv, un, av = envoltorio(Capacidades{Scope: true, Memoria: true, Motivo: "no delega CPU"}, "x-2", domain.Limites{CPUs: 2, MemoriaMB: 100}, cmd)
	if un == "" || len(av) != 1 || strings.Contains(strings.Join(argv, " "), "CPUQuota") {
		t.Errorf("argv=%v av=%v", argv, av)
	}
	// ninguno disponible: no envuelve
	if argv, un, av := envoltorio(Capacidades{Motivo: "sin systemd"}, "x-3", domain.Limites{MemoriaMB: 1}, cmd); un != "" || len(av) != 1 || len(argv) != 3 {
		t.Errorf("argv=%v un=%q av=%v", argv, un, av)
	}
}

// Con systemd de usuario real el proceso queda dentro de su scope con límite.
func TestLimitesConSystemdReal(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("solo Linux")
	}
	caps := Detectar(context.Background())
	if !caps.Scope || !caps.Memoria {
		t.Skipf("este host no aplica límites de memoria por systemd: %s", caps.Motivo)
	}
	e := nuevo(t, func(c *Config) { c.Capacidades = &caps })
	u, err := e.Arrancar(context.Background(), Spec{
		Nombre: "lim", Cmd: []string{"sh", "-c", "sleep 300 & wait"},
		Limites: domain.Limites{MemoriaMB: 256},
	})
	if err != nil {
		t.Fatal(err)
	}
	pids := esperarArbol(t, e, u.ID, 2)
	esperarQue(t, "el proceso entra al scope", 5*time.Second, func() bool {
		b, _ := os.ReadFile("/proc/" + strconv.Itoa(u.PIDs[0]) + "/cgroup")
		return strings.Contains(string(b), "amnesia-"+u.ID+".scope")
	})
	if err := e.Parar(context.Background(), u.ID); err != nil {
		t.Fatal(err)
	}
	if v := vivosDe(pids); len(v) > 0 {
		t.Fatalf("quedaron vivos: %v", v)
	}
}

func TestDetectarNoFalla(t *testing.T) {
	c := Detectar(context.Background())
	if !c.Scope && c.Motivo == "" {
		t.Error("sin scope debe explicar por qué")
	}
	t.Logf("capacidades: %+v", c)
}

// lanzaDemonio levanta el binario de pruebas como un daemon real que arranca una
// unidad, y devuelve su proceso, el ID de la unidad y el PID de su raíz.
func lanzaDemonio(t *testing.T, dir string) (*exec.Cmd, string, int) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	cmd.Env = append(os.Environ(), "EJECUTAR_TEST_DEMONIO="+dir)
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	rd := bufio.NewReader(out)
	id, err := rd.ReadString('\n')
	if err != nil {
		cmd.Process.Kill()
		t.Fatalf("el daemon de prueba no dio la unidad: %v", err)
	}
	pidTxt, err := rd.ReadString('\n')
	if err != nil {
		cmd.Process.Kill()
		t.Fatalf("el daemon de prueba no dio el PID: %v", err)
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(pidTxt))
	return cmd, strings.TrimSpace(id), pid
}

// Hallazgo de la revisión: con la raíz ya salida y su grupo aún vivo, tras
// reiniciar el daemon Parar y PararDueño dejaban huérfanos (el camino por
// defecto, sin scope de systemd).
func TestPararTrasSalirLaRaizYReiniciarElDaemon(t *testing.T) {
	requiereSh(t)
	for _, via := range []string{"Parar", "PararDueño"} {
		t.Run(via, func(t *testing.T) {
			dir := t.TempDir()
			a := nuevo(t, func(c *Config) { c.Dir = dir })
			u, err := a.Arrancar(context.Background(), Spec{Nombre: "raiz-sale", Dueño: "d", Cmd: []string{"sh", "-c", "sleep 300 & sleep 300 & exit 0"}})
			if err != nil {
				t.Fatal(err)
			}
			// mismo daemon: la raíz salió pero la unidad sigue viva con sus 2 sleep
			var pids []int
			esperarQue(t, "la raíz sale y quedan los sleep", 5*time.Second, func() bool {
				st := estado(t, a, u.ID)
				pids = st.PIDs
				return st.Vivo && len(pids) == 2 && !existeRaiz(u.PIDs[0], pids)
			})

			b := nuevo(t, func(c *Config) { c.Dir = dir })
			st := estado(t, b, u.ID)
			if !st.Vivo || len(st.PIDs) != 2 {
				t.Fatalf("tras reiniciar la unidad debía seguir viva con 2 procesos: %+v", st)
			}
			if via == "Parar" {
				err = b.Parar(context.Background(), u.ID)
			} else {
				err = b.PararDueño(context.Background(), "d")
			}
			if err != nil {
				t.Fatal(err)
			}
			if v := vivosDe(pids); len(v) > 0 {
				t.Fatalf("FUGA: tras reiniciar, %s dejó vivos %v", via, v)
			}
			if estado(t, b, u.ID).Vivo {
				t.Error("el estado sigue vivo")
			}
		})
	}
}

func existeRaiz(raiz int, pids []int) bool {
	for _, p := range pids {
		if p == raiz {
			return true
		}
	}
	return false
}

// La raíz muere mientras el daemon está caído: al levantar, la unidad se
// readopta por lo que queda de su árbol y Parar lo apaga todo.
func TestRaizMuereConElDaemonCaido(t *testing.T) {
	requiereSh(t)
	dir := t.TempDir()
	cmd, id, raiz := lanzaDemonio(t, dir)
	// El daemon avisa al lanzar: el sh aún puede estar creando sus dos sleep.
	var pids []miembroProc
	esperarQue(t, "el árbol inicial (sh y dos sleep)", 5*time.Second, func() bool {
		pids = arbol(0, []int{raiz})
		return len(pids) >= 3
	})
	cmd.Process.Kill()
	cmd.Wait()
	testsys.Matar(raiz) // solo la raíz; sus sleep siguen
	esperarQue(t, "la raíz desaparece", 5*time.Second, func() bool {
		for _, m := range arbol(0, []int{raiz}) {
			if m.pid == raiz {
				return false
			}
		}
		return true
	})

	e := nuevo(t, func(c *Config) { c.Dir = dir })
	st := estado(t, e, id)
	if !st.Vivo || len(st.PIDs) != 2 || existeRaiz(raiz, st.PIDs) {
		t.Fatalf("debía estar viva solo por los sleep: %+v", st)
	}
	if err := e.Parar(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	var todos []int
	for _, m := range pids {
		todos = append(todos, m.pid)
	}
	if v := vivosDe(todos); len(v) > 0 {
		t.Fatalf("FUGA: quedaron vivos %v", v)
	}
	if estado(t, e, id).Vivo {
		t.Error("sigue viva tras Parar")
	}
}

// La unidad deja de estar viva cuando sale el último de su árbol, no la raíz.
func TestEstadoVivoMientrasQuedeAlguien(t *testing.T) {
	requiereSh(t)
	e := nuevo(t, nil)
	u, err := e.Arrancar(context.Background(), Spec{Nombre: "cola", Cmd: []string{"sh", "-c", "sleep 1 & exit 0"}})
	if err != nil {
		t.Fatal(err)
	}
	esperarQue(t, "la raíz salió con un hijo vivo", 3*time.Second, func() bool {
		st := estado(t, e, u.ID)
		return st.Vivo && len(st.PIDs) == 1 && st.PIDs[0] != u.PIDs[0]
	})
	esperarQue(t, "termina al salir el último", 6*time.Second, func() bool { return !estado(t, e, u.ID).Vivo })
	if st := estado(t, e, u.ID); st.Salida == nil || *st.Salida != 0 {
		t.Fatalf("salida = %v", st.Salida)
	}
	var r registro
	raw, _ := os.ReadFile(e.rutaRegistro(u.ID))
	json.Unmarshal(raw, &r)
	if !r.Terminado || r.Fin.IsZero() {
		t.Errorf("el registro debía quedar terminado: %+v", r)
	}
}

// Al readoptar, un grupo de procesos ajeno cuyo líder tiene el PID del registro
// (PID reutilizado por un grupo nuevo, nacido después que la unidad) no se toma
// por suyo: sin la marca de la unidad no es de ella. Aquí la unidad queda
// terminada ya al readoptar; Parar con árbol vivo lo cubre el test siguiente.
func TestReadopcionNoTomaGrupoAjenoConElPIDReutilizado(t *testing.T) {
	requiereSh(t)
	dir := t.TempDir()
	ajeno := exec.Command("sleep", "300")
	testsys.NuevaSesion(ajeno)
	ajeno.Env = []string{"PATH=" + os.Getenv("PATH")}
	if err := ajeno.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { ajeno.Process.Kill(); ajeno.Wait() }()
	ini, err := horaInicio(ajeno.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	// La unidad "nació" una hora antes: el ajeno es posterior y lidera el grupo
	// con ese PID, justo lo que un barrido por grupo confundiría con suyo.
	reg := registro{ID: "viejo-2", Nombre: "viejo", PID: ajeno.Process.Pid, Inicio: ini - 3_600_000, Arranque: idArranque(), Creado: time.Now(), Cmd: []string{"x"}}
	os.MkdirAll(filepath.Join(dir, "unidades"), 0o700)
	b, _ := json.Marshal(reg)
	os.WriteFile(filepath.Join(dir, "unidades", "viejo-2.json"), b, 0o600)

	e := nuevo(t, func(c *Config) { c.Dir = dir })
	if estado(t, e, "viejo-2").Vivo {
		t.Fatal("tomó por suya a un grupo ajeno")
	}
	if err := e.Parar(context.Background(), "viejo-2"); err != nil {
		t.Fatal(err)
	}
	if !existe(ajeno.Process.Pid) || len(arbol(0, []int{ajeno.Process.Pid})) == 0 {
		t.Fatal("Parar mató a un proceso ajeno")
	}
}

// Parar entra de verdad en apagarArbol (queda un miembro marcado vivo) mientras
// un grupo ajeno tiene como líder el PID del registro: el SIGTERM/SIGKILL al
// grupo no se manda, porque nadie marcado está en él.
func TestPararNoTocaGrupoAjenoConElPIDReutilizado(t *testing.T) {
	requiereSh(t)
	if runtime.GOOS != "linux" {
		t.Skip("la marca en el entorno solo se lee en Linux")
	}
	dir := t.TempDir()
	lanza := func(env []string, args ...string) *exec.Cmd {
		c := exec.Command(args[0], args[1:]...)
		testsys.NuevaSesion(c)
		c.Env = env
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
		go c.Wait()
		t.Cleanup(func() { c.Process.Kill() })
		return c
	}
	path := "PATH=" + os.Getenv("PATH")
	ajeno := lanza([]string{path}, "sleep", "302")
	propio := lanza([]string{path, "AMNESIA_UNIT=viejo-3"}, "sleep", "301")
	iniAjeno, err := horaInicio(ajeno.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	// La unidad "nació" una hora antes que ambos y su raíz (el PID del ajeno)
	// no es ese proceso: la raíz no está viva, pero queda un marcado.
	reg := registro{ID: "viejo-3", Nombre: "viejo", PID: ajeno.Process.Pid, Inicio: iniAjeno - 3_600_000, Arranque: idArranque(), Creado: time.Now(), Cmd: []string{"x"}}
	os.MkdirAll(filepath.Join(dir, "unidades"), 0o700)
	b, _ := json.Marshal(reg)
	os.WriteFile(filepath.Join(dir, "unidades", "viejo-3.json"), b, 0o600)

	e := nuevo(t, func(c *Config) { c.Dir = dir })
	// Se espera a que el sistema muestre al marcado en vez de exigirlo en la primera
	// lectura: bajo carga, recorrer /proc puede tardar o ver el proceso a medio
	// nacer, y una sola lectura fallaba aunque el caso estuviera bien armado.
	var st contratos.Estado
	esperarQue(t, fmt.Sprintf("se ve solo al marcado %d", propio.Process.Pid), plazoCondicion, func() bool {
		st = estado(t, e, "viejo-3")
		return st.Vivo && len(st.PIDs) == 1 && st.PIDs[0] == propio.Process.Pid
	})
	if grupoDe(propio.Process.Pid) == ajeno.Process.Pid {
		t.Fatal("el marcado está en el grupo ajeno: el caso no prueba nada")
	}
	if err := e.Parar(context.Background(), "viejo-3"); err != nil {
		t.Fatal(err)
	}
	if estado(t, e, "viejo-3").Vivo {
		t.Error("el marcado sigue vivo")
	}
	if !procesoVivo(ajeno.Process.Pid, iniAjeno) {
		t.Fatal("Parar mató al grupo ajeno que reutilizó el PID")
	}
}

// En Linux la hora de inicio no depende del reloj de pared (un salto del reloj,
// como la resincronización de WSL2, movía el CreateTime de gopsutil segundos y
// un proceso vivo dejaba de reconocerse): es ms desde el arranque del sistema.
func TestInicioNoDependeDelRelojDePared(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("solo Linux")
	}
	ini, err := horaInicio(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	up, err := os.ReadFile("/proc/uptime")
	if err != nil {
		t.Skip("sin /proc/uptime")
	}
	seg, _ := strconv.ParseFloat(strings.Fields(string(up))[0], 64)
	if ini < 0 || float64(ini) > seg*1000+2000 {
		t.Errorf("inicio = %d ms, debía caer dentro del uptime (%.0f s): sigue siendo hora de epoch", ini, seg)
	}
}

// raicesDe no cuenta una raíz cuyo PID fue reutilizado por otro proceso, aunque
// quien llama crea que la raíz sigue viva.
func TestRaicesDeIgnoraPIDReutilizado(t *testing.T) {
	requiereSh(t)
	c := exec.Command("sleep", "303")
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { c.Process.Kill(); c.Wait() }()
	ini, err := horaInicio(c.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	pid := c.Process.Pid
	if rs := raicesDe(registro{PID: pid, Inicio: ini}, true, nil); len(rs) != 1 || rs[0] != pid {
		t.Errorf("la raíz auténtica debía contarse: %v", rs)
	}
	if rs := raicesDe(registro{PID: pid, Inicio: ini - 3_600_000}, true, nil); len(rs) != 0 {
		t.Errorf("un PID reutilizado no debe contarse como raíz: %v", rs)
	}
	if rs := raicesDe(registro{PID: pid, Inicio: ini}, false, nil); len(rs) != 0 {
		t.Errorf("sin raíz viva no se cuenta: %v", rs)
	}
}

// Parar no lanza systemctl para unidades ya terminadas (PararDueño recorre
// también las que se guardan días).
func TestPararTerminadaNoDetieneScope(t *testing.T) {
	requiereSh(t)
	dir := t.TempDir()
	bin := t.TempDir()
	marca := filepath.Join(t.TempDir(), "llamado")
	os.WriteFile(filepath.Join(bin, "systemctl"), []byte("#!/bin/sh\ntouch "+marca+"\n"), 0o700)
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	reg := registro{ID: "fin-1", Nombre: "fin", Dueno: "d", PID: 1 << 22, Inicio: 1, Creado: time.Now(), Cmd: []string{"x"},
		Scope: "amnesia-fin-1.scope", Terminado: true, Fin: time.Now()}
	os.MkdirAll(filepath.Join(dir, "unidades"), 0o700)
	b, _ := json.Marshal(reg)
	os.WriteFile(filepath.Join(dir, "unidades", "fin-1.json"), b, 0o600)
	e := nuevo(t, func(c *Config) { c.Dir = dir })
	if err := e.PararDueño(context.Background(), "d"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(marca); err == nil {
		t.Fatal("Parar llamó a systemctl para una unidad terminada")
	}
}

func TestArrancarFallaSiNoSePuedeGuardarElRegistro(t *testing.T) {
	requiereSh(t)
	dir := t.TempDir()
	e := nuevo(t, func(c *Config) { c.Dir = dir })
	// La carpeta de registros pasa a ser un archivo: guardar falla también como root.
	os.RemoveAll(filepath.Join(dir, "unidades"))
	os.WriteFile(filepath.Join(dir, "unidades"), []byte("x"), 0o600)
	// Un comando propio de esta prueba: contar «sleep 300» a secas incluía los de
	// otras pruebas (de este paquete o de otros que corren a la vez) y fallaba bajo carga.
	suyo := "sleep 301.4172"
	_, err := e.Arrancar(context.Background(), Spec{Nombre: "sin-registro", Cmd: []string{"sh", "-c", suyo}})
	if err == nil {
		t.Fatal("debía devolver el error del registro")
	}
	if !strings.Contains(err.Error(), "registro") {
		t.Errorf("error poco claro: %v", err)
	}
	if len(e.unidades) != 0 {
		t.Errorf("quedó la unidad en memoria: %v", e.unidades)
	}
	// Arrancar lo mató y lo esperó antes de devolver el error; el sondeo solo
	// espera a que el sistema deje de listarlo (sin un plazo fijo que la carga rompa).
	esperarQue(t, "el proceso sin registro no queda corriendo", 10*time.Second, func() bool {
		return len(marcadosPorNombre(t, suyo)) == 0
	})
}

// marcadosPorNombre lista los procesos cuyo comando es exactamente cmd.
func marcadosPorNombre(t *testing.T, cmd string) []int {
	t.Helper()
	out, _ := exec.Command("pgrep", "-fx", cmd).Output()
	var pids []int
	for _, l := range strings.Fields(string(out)) {
		if n, err := strconv.Atoi(l); err == nil {
			pids = append(pids, n)
		}
	}
	return pids
}

func TestSoloSondeaSystemdSiPidenLimites(t *testing.T) {
	requiereSh(t)
	e := nuevo(t, func(c *Config) { c.Capacidades = nil })
	u, err := e.Arrancar(context.Background(), Spec{Nombre: "sin-limites", Cmd: []string{"sh", "-c", "exit 0"}})
	if err != nil {
		t.Fatal(err)
	}
	esperarQue(t, "termina", 5*time.Second, func() bool { return !estado(t, e, u.ID).Vivo })
	if n := e.detecciones.Load(); n != 0 {
		t.Fatalf("sondeó systemd %d veces sin que nadie pidiera límites", n)
	}
	if _, err := e.Arrancar(context.Background(), Spec{Nombre: "con-limites", Cmd: []string{"sh", "-c", "exit 0"}, Limites: domain.Limites{MemoriaMB: 64}}); err != nil {
		t.Fatal(err)
	}
	if n := e.detecciones.Load(); n != 1 {
		t.Fatalf("debía sondear una vez al pedir límites, fueron %d", n)
	}
}

func TestPodaDeUnidadesTerminadas(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "unidades"), 0o700)
	os.MkdirAll(filepath.Join(dir, "logs"), 0o700)
	escribe := func(r registro) {
		b, _ := json.Marshal(r)
		os.WriteFile(filepath.Join(dir, "unidades", r.ID+".json"), b, 0o600)
	}
	logViejo := filepath.Join(dir, "logs", "viejo-1.log")
	logAjeno := filepath.Join(t.TempDir(), "mio.log") // ruta pedida por quien llama: no se borra
	for _, l := range []string{logViejo, logAjeno} {
		os.WriteFile(l, []byte("x"), 0o600)
	}
	hace := func(d time.Duration) time.Time { return time.Now().Add(-d) }
	escribe(registro{ID: "viejo-1", PID: 1, Terminado: true, Fin: hace(10 * 24 * time.Hour), Log: logViejo})
	escribe(registro{ID: "viejo-2", PID: 1, Terminado: true, Fin: hace(10 * 24 * time.Hour), Log: logAjeno})
	escribe(registro{ID: "reciente", PID: 1, Terminado: true, Fin: hace(time.Hour)})

	e := nuevo(t, func(c *Config) { c.Dir = dir })
	if len(e.unidades) != 1 || e.unidades["reciente"] == nil {
		t.Fatalf("unidades = %v", e.unidades)
	}
	for _, id := range []string{"viejo-1", "viejo-2"} {
		if _, err := os.Stat(e.rutaRegistro(id)); !os.IsNotExist(err) {
			t.Errorf("el registro %s debía podarse", id)
		}
	}
	if _, err := os.Stat(logViejo); !os.IsNotExist(err) {
		t.Error("el log por defecto debía podarse")
	}
	if _, err := os.Stat(logAjeno); err != nil {
		t.Error("no debe borrar un log fuera de su carpeta")
	}
	if _, err := os.Stat(e.rutaRegistro("reciente")); err != nil {
		t.Error("el reciente debe conservarse")
	}

	// Retención negativa = nunca podar.
	escribe(registro{ID: "viejo-3", PID: 1, Terminado: true, Fin: hace(100 * 24 * time.Hour)})
	e2 := nuevo(t, func(c *Config) { c.Dir = dir; c.Retencion = -1 })
	if e2.unidades["viejo-3"] == nil {
		t.Error("con retención negativa no se poda")
	}
}

func TestBuscarSinPATHNoUsaElDelDaemon(t *testing.T) {
	requiereSh(t)
	dirDaemon := t.TempDir()
	prog := filepath.Join(dirDaemon, "solo-en-el-path-del-daemon")
	os.WriteFile(prog, []byte("#!/bin/sh\n"), 0o755)
	t.Setenv("PATH", dirDaemon+":"+os.Getenv("PATH"))
	if _, err := buscar("solo-en-el-path-del-daemon", []string{"HOME=/x"}); err == nil {
		t.Fatal("resolvió con el PATH del daemon")
	}
	if p, err := buscar("sh", []string{"HOME=/x"}); err != nil {
		t.Fatalf("el PATH por defecto debía encontrar sh: %v", err)
	} else if !strings.HasPrefix(p, "/") {
		t.Errorf("ruta rara: %s", p)
	}
}

// El entorno real de un workspace (el que cablea el daemon en E1.2) llega al
// proceso, y lo que no es del workspace no.
func TestEntornoDeWorkspaceReal(t *testing.T) {
	requiereSh(t)
	t.Setenv("SECRETO_DEL_DAEMON", "no-debe-heredarse")
	ws := workspace.Workspace{Nombre: "nub", Raiz: "/srv/nub"}
	ws.Identidad.ClaudeConfigDir = "/cfg/claude-nub"
	ws.Identidad.GhConfigDir = "/cfg/gh-nub"
	e := nuevo(t, func(c *Config) {
		c.Entorno = func(s Spec) []string { return workspace.EntornoProceso(ws, s.Env) }
	})
	u, err := e.Arrancar(context.Background(), Spec{
		Nombre: "ws", Dueño: "amnesia/ws/nub", Cmd: []string{"sh", "-c", "env"},
		Env: map[string]string{"AMNESIA_ENV": "nub-7"},
	})
	if err != nil {
		t.Fatal(err)
	}
	esperarQue(t, "termina", 5*time.Second, func() bool { return !estado(t, e, u.ID).Vivo })
	log := leerTodo(t, e, u.ID, 0)
	for _, quiero := range []string{"CLAUDE_CONFIG_DIR=/cfg/claude-nub", "GH_CONFIG_DIR=/cfg/gh-nub", "AMNESIA_WORKSPACE=nub", "AMNESIA_ENV=nub-7", "AMNESIA_UNIT=" + u.ID} {
		if !strings.Contains(log, quiero) {
			t.Errorf("falta %q en el entorno del proceso:\n%s", quiero, log)
		}
	}
	if strings.Contains(log, "SECRETO_DEL_DAEMON") {
		t.Error("heredó el entorno del daemon")
	}
}

// Tras un reinicio del sistema la pareja (PID, inicio) no identifica a nadie:
// un arranque determinista (WSL2, un servicio de usuario) reparte los mismos
// PID a las mismas horas de uptime. Un registro de otro arranque nunca se da
// por vivo ni se señala, aunque haya hoy un proceso con ese PID e inicio.
func TestReadopcionDeOtroArranqueNoTomaProcesoVivo(t *testing.T) {
	requiereSh(t)
	dir := t.TempDir()
	ajeno := exec.Command("sleep", "304")
	if err := ajeno.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { ajeno.Process.Kill(); ajeno.Wait() }()
	ini, err := horaInicio(ajeno.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	// Mismo PID y misma hora de inicio que el proceso vivo, pero de otro arranque.
	reg := registro{ID: "previo-1", Nombre: "previo", PID: ajeno.Process.Pid, Inicio: ini,
		Arranque: "arranque-de-otra-vida", Creado: time.Now(), Cmd: []string{"sleep", "304"}}
	os.MkdirAll(filepath.Join(dir, "unidades"), 0o700)
	b, _ := json.Marshal(reg)
	os.WriteFile(filepath.Join(dir, "unidades", "previo-1.json"), b, 0o600)

	e := nuevo(t, func(c *Config) { c.Dir = dir })
	if estado(t, e, "previo-1").Vivo {
		t.Fatal("dio por viva una unidad de otro arranque porque un proceso comparte PID e inicio")
	}
	if err := e.Parar(context.Background(), "previo-1"); err != nil {
		t.Fatal(err)
	}
	if !procesoVivo(ajeno.Process.Pid, ini) {
		t.Fatal("Parar señaló a un proceso ajeno por una unidad de otro arranque")
	}
	var leido registro
	raw, _ := os.ReadFile(filepath.Join(dir, "unidades", "previo-1.json"))
	json.Unmarshal(raw, &leido)
	if !leido.Terminado {
		t.Error("el registro de otro arranque no quedó terminado en disco")
	}
}

// Un registro sin identidad de arranque (anterior a este campo) no se puede
// verificar: en Linux, donde la hay, se trata como de otro arranque.
func TestReadopcionSinArranqueNoSeFia(t *testing.T) {
	if idArranque() == "" {
		t.Skip("este sistema no expone identidad de arranque")
	}
	if (registro{}).deOtroArranque() != true {
		t.Error("un registro sin arranque debía considerarse de otro arranque")
	}
	if (registro{Arranque: idArranque()}).deOtroArranque() {
		t.Error("el arranque actual no es otro arranque")
	}
}

// Una unidad lanzada en este arranque guarda su identidad de arranque.
func TestArrancarGuardaIdentidadDeArranque(t *testing.T) {
	requiereSh(t)
	dir := t.TempDir()
	e := nuevo(t, func(c *Config) { c.Dir = dir })
	u, err := e.Arrancar(context.Background(), Spec{Nombre: "ia", Cmd: []string{"sleep", "305"}})
	if err != nil {
		t.Fatal(err)
	}
	var leido registro
	raw, _ := os.ReadFile(filepath.Join(dir, "unidades", u.ID+".json"))
	json.Unmarshal(raw, &leido)
	if leido.Arranque != idArranque() {
		t.Errorf("arranque guardado = %q, esperaba %q", leido.Arranque, idArranque())
	}
}

// El inicio sale de una sola fuente (los ticks de /proc/<pid>/stat): se lee el
// campo 22 aunque el nombre del proceso lleve espacios y paréntesis.
func TestInicioDeStat(t *testing.T) {
	stat := "1234 (a b) (c) S 1 1234 1234 0 -1 4194560 100 0 0 0 1 2 0 0 20 0 1 0 98765 1000 100 18446744073709551615"
	ms, err := inicioDeStat(stat)
	if err != nil {
		t.Fatal(err)
	}
	if ms != 98765*1000/ticksPorSegundo() {
		t.Errorf("inicio = %d", ms)
	}
	if _, err := inicioDeStat("basura"); err == nil {
		t.Error("debía fallar con un stat inválido")
	}
	if _, err := inicioDeStat("1 (x) S 1 2"); err == nil {
		t.Error("debía fallar con un stat corto")
	}
}

// Detectar halla systemd-run con el PATH del daemon; Arrancar debe usar esa
// misma ruta aunque el PATH del entorno del hijo no la traiga.
func TestArrancarUsaLaRutaDeSystemdRunDetectada(t *testing.T) {
	requiereSh(t)
	falso := filepath.Join(t.TempDir(), "systemd-run")
	script := "#!/bin/sh\nwhile [ \"$1\" != \"--\" ]; do shift; done\nshift\nexec \"$@\"\n"
	if err := os.WriteFile(falso, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	// PATH del hijo con solo sh: no trae ni el falso ni el systemd-run real.
	soloSh := t.TempDir()
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(sh, filepath.Join(soloSh, "sh")); err != nil {
		t.Fatal(err)
	}
	e := nuevo(t, func(c *Config) {
		c.Capacidades = &Capacidades{Scope: true, Memoria: true, CPU: true, Ruta: falso}
		c.Entorno = func(Spec) []string { return []string{"PATH=" + soloSh} }
	})
	u, err := e.Arrancar(context.Background(), Spec{
		Nombre: "ruta", Cmd: []string{"sh", "-c", "echo envuelto"},
		Limites: domain.Limites{MemoriaMB: 64},
	})
	if err != nil {
		t.Fatalf("el límite no debía romper el arranque: %v", err)
	}
	esperarQue(t, "termina", 5*time.Second, func() bool { return !estado(t, e, u.ID).Vivo })
	if !strings.Contains(leerTodo(t, e, u.ID, 0), "envuelto") {
		t.Error("no corrió el comando envuelto")
	}
}

func TestEnvoltorioUsaLaRutaAbsoluta(t *testing.T) {
	caps := Capacidades{Scope: true, Memoria: true, Ruta: "/opt/sd/systemd-run"}
	argv, _, _ := envoltorio(caps, "x", domain.Limites{MemoriaMB: 1}, []string{"p"})
	if argv[0] != "/opt/sd/systemd-run" {
		t.Errorf("argv[0] = %q", argv[0])
	}
}

// auxvDe arma un vector auxiliar con palabras nativas, como lo entrega el kernel.
func auxvDe(pares ...uint64) []byte {
	var b []byte
	for _, v := range pares {
		if strconv.IntSize == 32 {
			b = binary.NativeEndian.AppendUint32(b, uint32(v))
		} else {
			b = binary.NativeEndian.AppendUint64(b, v)
		}
	}
	return b
}

// USER_HZ sale del kernel (AT_CLKTCK) y no se supone 100.
func TestClkTckDeAuxv(t *testing.T) {
	casos := []struct {
		nombre string
		auxv   []byte
		quiero int64
	}{
		{"con AT_CLKTCK 250", auxvDe(6, 4096, 17, 250, 0, 0), 250},
		{"con AT_CLKTCK 100", auxvDe(17, 100, 0, 0), 100},
		{"sin AT_CLKTCK", auxvDe(6, 4096, 0, 0), 0},
		{"AT_CLKTCK tras AT_NULL no cuenta", auxvDe(0, 0, 17, 250), 0},
		{"valor absurdo", auxvDe(17, 0, 0, 0), 0},
		{"vacío", nil, 0},
		{"truncado", auxvDe(6, 4096, 17)[:strconv.IntSize/8*3], 0},
	}
	for _, c := range casos {
		if got := clkTckDeAuxv(c.auxv); got != c.quiero {
			t.Errorf("%s: %d, quiero %d", c.nombre, got, c.quiero)
		}
	}
}

func TestTicksPorSegundoCoincideConElSistema(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("solo Linux")
	}
	hz := ticksPorSegundo()
	if hz <= 0 {
		t.Fatalf("USER_HZ = %d", hz)
	}
	if b, err := os.ReadFile("/proc/self/auxv"); err == nil {
		if quiero := clkTckDeAuxv(b); quiero > 0 && quiero != hz {
			t.Errorf("USER_HZ = %d, el kernel dice %d", hz, quiero)
		}
	}
	if out, err := exec.Command("getconf", "CLK_TCK").Output(); err == nil {
		if quiero, err := strconv.ParseInt(strings.TrimSpace(string(out)), 10, 64); err == nil && quiero != hz {
			t.Errorf("USER_HZ = %d, getconf dice %d", hz, quiero)
		}
	}
}

// La identidad de un proceso readoptado ya no tolera 2 s en Linux: con los
// ticks exactos de /proc, otro proceso que reutilice el PID tendría que nacer en
// el mismo tick. Un inicio que difiere medio segundo no es el mismo proceso.
func TestProcesoVivoNoTolerasDosSegundosEnLinux(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("solo Linux")
	}
	pid := os.Getpid()
	ini, err := horaInicio(pid)
	if err != nil {
		t.Fatal(err)
	}
	if !procesoVivo(pid, ini) {
		t.Fatal("el propio proceso con su hora de inicio exacta debía ser el mismo")
	}
	for _, d := range []int64{-500, 500, -toleranciaInicio, toleranciaInicio} {
		if procesoVivo(pid, ini+d) {
			t.Errorf("un inicio desfasado %d ms se tomó por el mismo proceso", d)
		}
	}
}

// Estado no recorre todo /proc leyendo environ en cada consulta cuando la raíz
// sigue viva: la sonda de marcados se cachea IntervaloBarrido.
func TestEstadoNoBarreProcEnCadaConsulta(t *testing.T) {
	requiereSh(t)
	casos := []struct {
		nombre string
		iv     time.Duration
		maxIni int64 // barridos permitidos en 30 consultas seguidas
	}{
		{"con caché", time.Minute, 1},
		{"sin caché", -1, 30},
	}
	for _, c := range casos {
		t.Run(c.nombre, func(t *testing.T) {
			e := nuevo(t, func(cfg *Config) { cfg.IntervaloBarrido = c.iv })
			u, err := e.Arrancar(context.Background(), Spec{Nombre: "vivo", Cmd: []string{"sh", "-c", "sleep 300"}})
			if err != nil {
				t.Fatal(err)
			}
			esperarArbol(t, e, u.ID, 1)
			antes := barridosMarcados.Load()
			for range 30 {
				if !estado(t, e, u.ID).Vivo {
					t.Fatal("la unidad debía seguir viva")
				}
			}
			got := barridosMarcados.Load() - antes
			if c.maxIni == 1 && got > 1 {
				t.Errorf("%d barridos de /proc en 30 consultas con caché, quiero a lo sumo 1", got)
			}
			if c.maxIni == 30 && got < 30 {
				t.Errorf("sin caché debía barrer en cada consulta: %d de 30", got)
			}
		})
	}
}

// La caché de Estado no puede esconder un escapado a Parar: Parar barre siempre
// en fresco, aunque Estado acabe de cachear un barrido sin escapados.
func TestPararIgnoraLaCacheDeEstado(t *testing.T) {
	requiereSh(t)
	if _, err := exec.LookPath("setsid"); err != nil {
		t.Skip("sin setsid")
	}
	if runtime.GOOS != "linux" {
		t.Skip("la marca en el entorno solo se lee en Linux")
	}
	const escapado = "sleep 346"
	t.Cleanup(func() {
		for _, p := range marcadosPorNombre(t, escapado) {
			senalar(p, syscall.SIGKILL)
		}
	})
	e := nuevo(t, func(cfg *Config) { cfg.IntervaloBarrido = time.Hour })
	u, err := e.Arrancar(context.Background(), Spec{Nombre: "tarde", Cmd: []string{"sh", "-c", "sleep 1; (setsid sleep 346 &); sleep 300"}})
	if err != nil {
		t.Fatal(err)
	}
	estado(t, e, u.ID) // cachea un barrido sin escapado: aún no nace
	esperarQue(t, "nace el escapado", 5*time.Second, func() bool { return len(marcadosPorNombre(t, escapado)) == 1 })
	if err := e.Parar(context.Background(), u.ID); err != nil {
		t.Fatal(err)
	}
	if v := marcadosPorNombre(t, escapado); len(v) > 0 {
		t.Fatalf("FUGA: Parar usó el barrido cacheado y dejó vivo %v", v)
	}
}

// Mientras Parar espera a que el árbol caiga no relee el entorno de todos los
// procesos en cada vuelta de 40 ms.
func TestPararNoBarreProcEnCadaVueltaDeEspera(t *testing.T) {
	requiereSh(t)
	e := nuevo(t, func(cfg *Config) { cfg.Gracia = 1500 * time.Millisecond })
	u, err := e.Arrancar(context.Background(), Spec{
		Nombre: "terco",
		Cmd:    []string{"sh", "-c", `trap '' TERM; while :; do sleep 1; done`},
	})
	if err != nil {
		t.Fatal(err)
	}
	esperarArbol(t, e, u.ID, 2)
	antes := barridosMarcados.Load()
	ini := time.Now()
	if err := e.Parar(context.Background(), u.ID); err != nil {
		t.Fatal(err)
	}
	vueltas := int64(time.Since(ini) / (40 * time.Millisecond))
	got := barridosMarcados.Load() - antes
	if vueltas < 20 {
		t.Fatalf("la espera duró %d vueltas de 40 ms, el caso no prueba nada", vueltas)
	}
	if got > vueltas/3 {
		t.Errorf("%d barridos de /proc en %d vueltas de espera: se relee en cada vuelta", got, vueltas)
	}
}
