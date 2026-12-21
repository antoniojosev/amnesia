package descubrir

import (
	"bufio"
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/adapters/docker"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/entorno/contratos"
)

func servidor(t *testing.T, tipo, cuerpo string) int {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", tipo)
		w.Write([]byte(cuerpo))
	}))
	t.Cleanup(s.Close)
	return s.Listener.Addr().(*net.TCPAddr).Port
}

// paginas indexa por puerto las páginas HTML de los miembros.
func paginas(ms []domain.Miembro) map[int]domain.Pagina {
	m := map[int]domain.Pagina{}
	for _, mi := range ms {
		for _, p := range mi.Paginas {
			m[p.Puerto] = p
		}
	}
	return m
}

func origenDe(ms []domain.Miembro, puerto int) string {
	for _, m := range ms {
		if slices.Contains(m.Puertos, puerto) {
			return m.Origen
		}
	}
	return ""
}

func miembros(t *testing.T, p *Propio, b contratos.Busqueda) []domain.Miembro {
	t.Helper()
	ms, err := p.Miembros(context.Background(), b)
	if err != nil {
		t.Fatal(err)
	}
	return ms
}

// Estos tests usan el sistema real (los servidores son de este mismo proceso),
// como los del antiguo paquete interfaces, que absorbe este.

func TestMiembrosSoloHTMLDeLaTarjeta(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("depende de leer el dueño de los sockets del propio proceso")
	}
	web := servidor(t, "text/html; charset=utf-8", "<html><head><title> Mi  app &amp; co </title></head></html>")
	api := servidor(t, "application/json", `{"ok":true}`)
	p := &Propio{Docker: sinDocker{}}

	// El proceso de test es la «terminal» de la tarjeta.
	ms := miembros(t, p, contratos.Busqueda{Raices: []int{os.Getpid()}})
	pg, ok := paginas(ms)[web]
	if !ok || pg.Titulo != "Mi app & co" || origenDe(ms, web) != "terminal" {
		t.Fatalf("debió encontrar la web: %+v", ms)
	}
	if _, ok := paginas(ms)[api]; ok {
		t.Fatalf("una API JSON no es interfaz: %+v", ms)
	}
	if origenDe(ms, api) != "terminal" {
		t.Fatalf("pero sí es parte del entorno, con su puerto: %+v", ms)
	}
	if ms[0].PID != os.Getpid() || ms[0].Tipo != domain.MiembroProceso || !ms[0].HTML || ms[0].Memoria == 0 {
		t.Fatalf("el miembro debe traer pid, tipo, html y memoria: %+v", ms[0])
	}

	// Por carpeta: el cwd del proceso está dentro del worktree.
	cwd, _ := os.Getwd()
	ms = miembros(t, p, contratos.Busqueda{Worktrees: []string{cwd}})
	if _, ok := paginas(ms)[web]; !ok || origenDe(ms, web) != "worktree" {
		t.Fatalf("debió encontrarla por carpeta: %+v", ms)
	}
	// Por puerto reservado.
	if o := origenDe(miembros(t, p, contratos.Busqueda{Puertos: []int{web}}), web); o != "puerto" {
		t.Fatalf("por puerto: %q", o)
	}
	// Sin nada que la una a la tarjeta, o excluida, no aparece.
	if ms := miembros(t, p, contratos.Busqueda{Raices: []int{1 << 30}, Worktrees: []string{"/no/existe"}}); len(ms) != 0 {
		t.Fatalf("no es de la tarjeta: %+v", ms)
	}
	if ms := miembros(t, p, contratos.Busqueda{Raices: []int{os.Getpid()}, Excluir: []int{os.Getpid()}}); len(ms) != 0 {
		t.Fatalf("excluida: %+v", ms)
	}
}

func TestMiembrosDescendientes(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("depende de leer el dueño de los sockets")
	}
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("sin python3")
	}
	// Un shell (la terminal) que lanza un servidor HTML como nieto.
	dir := t.TempDir()
	os.WriteFile(dir+"/index.html", []byte("<title>nieto</title>"), 0o644)
	sh := exec.Command("sh", "-c", py+" -m http.server 0 --bind 127.0.0.1 >/dev/null 2>&1")
	sh.Dir = dir
	if err := sh.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { exec.Command("pkill", "-P", strconv.Itoa(sh.Process.Pid)).Run(); sh.Process.Kill(); sh.Wait() })
	p := &Propio{Docker: sinDocker{}}
	limite := time.Now().Add(10 * time.Second)
	for time.Now().Before(limite) {
		for _, m := range miembros(t, p, contratos.Busqueda{Raices: []int{sh.Process.Pid}}) {
			for _, pg := range m.Paginas {
				if pg.Titulo == "nieto" && m.Origen == domain.OrigenTerminal {
					return
				}
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("no encontró el servidor del nieto")
}

// El proceso hijo de este test: escucha en un puerto libre, dice cuál y espera
// a que se cierre su stdin. Solo hace algo cuando lo relanza TestListenerHijoEn2s.
func TestProcesoEscuchador(t *testing.T) {
	if os.Getenv("AMNESIA_TEST_ESCUCHADOR") != "1" {
		t.Skip("es el hijo de TestListenerHijoEn2s")
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go http.Serve(ln, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.Write([]byte("<title>hijo</title>"))
	}))
	os.Stdout.WriteString("PUERTO " + strconv.Itoa(ln.Addr().(*net.TCPAddr).Port) + "\n")
	bufio.NewReader(os.Stdin).ReadString('\n') // espera EOF
}

// Hecho cuando: un proceso lanzado en la terminal de una tarjeta aparece con su
// puerto en menos de 2 s. La «terminal» es un sh (PID raíz) y el listener real
// es su hijo, otro proceso del sistema.
func TestListenerHijoEn2s(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("depende de leer el dueño de los sockets")
	}
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("sin sh")
	}
	// El «; true» obliga a sh a bifurcar en vez de reemplazarse por el hijo.
	root := exec.Command("sh", "-c", `"$0" -test.run='^TestProcesoEscuchador$' ; true`, os.Args[0])
	root.Env = append(os.Environ(), "AMNESIA_TEST_ESCUCHADOR=1")
	entrada, _ := root.StdinPipe()
	salida, _ := root.StdoutPipe()
	if err := root.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { entrada.Close(); root.Process.Kill(); root.Wait() })

	puerto := make(chan int, 1)
	go func() {
		sc := bufio.NewScanner(salida)
		for sc.Scan() {
			if n, ok := strings.CutPrefix(sc.Text(), "PUERTO "); ok {
				v, _ := strconv.Atoi(n)
				puerto <- v
				return
			}
		}
	}()
	var esperado int
	select {
	case esperado = <-puerto:
	case <-time.After(15 * time.Second):
		t.Fatal("el hijo no abrió su puerto")
	}

	// El reloj corre desde que el listener existe.
	inicio := time.Now()
	p := &Propio{Docker: sinDocker{}}
	for time.Since(inicio) < 2*time.Second {
		for _, m := range miembros(t, p, contratos.Busqueda{Raices: []int{root.Process.Pid}}) {
			if slices.Contains(m.Puertos, esperado) {
				if m.Origen != domain.OrigenTerminal || m.PID == root.Process.Pid || !m.HTML || paginas([]domain.Miembro{m})[esperado].Titulo != "hijo" {
					t.Fatalf("miembro inesperado: %+v", m)
				}
				return
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("el listener hijo (puerto %d) no apareció en 2 s", esperado)
}

func TestEscuchasRealesDanElPIDDelDueño(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("depende de leer el dueño de los sockets")
	}
	puerto := servidor(t, "text/plain", "x")
	es, err := soReal{}.Escuchas(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range es {
		if e.puerto == puerto && e.pid == os.Getpid() {
			return
		}
	}
	t.Fatalf("no vio el socket del propio proceso en %d: %+v", puerto, es)
}

func TestSondeoUsaLaDireccionDeEscucha(t *testing.T) {
	for in, quiero := range map[string]string{"": "127.0.0.1", "0.0.0.0": "127.0.0.1", "::": "127.0.0.1", "127.0.0.1": "127.0.0.1", "::1": "::1", "192.168.1.5": "192.168.1.5"} {
		if got := hostSondeo(in); got != quiero {
			t.Errorf("hostSondeo(%q) = %q, quiero %q", in, got, quiero)
		}
	}
}

func TestParsearLsof(t *testing.T) {
	salida := "p101\nn*:3000\nn127.0.0.1:5173\np202\nn[::1]:8080\nn[::]:9000 (LISTEN)\nnsin-puerto\np\nn*:1\n"
	got := parsearLsof(salida)
	want := []escucha{{3000, "", 101}, {5173, "127.0.0.1", 101}, {8080, "::1", 202}, {9000, "::", 202}}
	if !slices.Equal(got, want) {
		t.Fatalf("%+v quería %+v", got, want)
	}
}

// ---------------------------------------------------------- lógica con una fuente falsa

type fuenteFalsa struct {
	procs    []proceso
	escuchas []escucha
	errEsc   error
	// entornos es AMNESIA_ENV por pid; un pid ausente tiene el entorno
	// ilegible, salvo con todoLegible (entonces es legible y sin la variable).
	entornos map[int]string
	// entornosAntiguos es AMNESIA_ENTORNO (el nombre viejo) por pid.
	entornosAntiguos map[int]string
	todoLegible      bool
	// workspaces es AMNESIA_WORKSPACE por pid (ausente = la variable no existe).
	workspaces map[int]string
	// lecturas cuenta las veces que se leyó el entorno de cada pid (nil = no se cuenta).
	lecturas map[int]int
}

func (f fuenteFalsa) Variables(_ context.Context, pid int, nombres ...string) ([]string, bool) {
	if f.lecturas != nil {
		f.lecturas[pid]++
	}
	v, ok := f.entornos[pid]
	if !ok && !f.todoLegible {
		return nil, false
	}
	vs := make([]string, len(nombres))
	for i, n := range nombres {
		switch n {
		case VariableEntorno:
			vs[i] = v
		case VariableWorkspace:
			vs[i] = f.workspaces[pid]
		case variableEntornoAntigua:
			vs[i] = f.entornosAntiguos[pid]
		}
	}
	return vs, true
}

func (f fuenteFalsa) Procesos(context.Context, bool, bool) ([]proceso, error) { return f.procs, nil }
func (f fuenteFalsa) Escuchas(context.Context) ([]escucha, error)             { return f.escuchas, f.errEsc }
func (f fuenteFalsa) Detalle(_ context.Context, pid int) detalle {
	return detalle{nombre: "p" + strconv.Itoa(pid), comando: "cmd " + strconv.Itoa(pid), memoria: 1}
}

type sinDocker struct{}

func (sinDocker) Contenedores(context.Context, ...string) ([]docker.Contenedor, error) {
	return nil, nil
}

type dockerFalso struct {
	cs   []docker.Contenedor
	err  error
	pide []string
}

func (d *dockerFalso) Contenedores(_ context.Context, et ...string) ([]docker.Contenedor, error) {
	d.pide = et
	return d.cs, d.err
}

func TestPertenenciaYPrioridad(t *testing.T) {
	web1, web2, web3 := servidor(t, "text/html", "<title>a</title>"), servidor(t, "text/html", "<title>b</title>"), servidor(t, "text/html", "<title>c</title>")
	f := fuenteFalsa{
		procs: []proceso{
			{pid: 10, ppid: 1, cwd: "/wt/nub"},      // shell raíz: solo cuenta si escucha
			{pid: 11, ppid: 10, cwd: "/wt/nub/web"}, // hijo de la terminal sin puerto: miembro
			{pid: 12, ppid: 11, cwd: "/wt/nub/web"}, // nieto con puerto
			{pid: 20, ppid: 1, cwd: "/wt/nub/api"},  // ajeno a la terminal, cwd dentro del worktree
			{pid: 21, ppid: 1, cwd: "/wt/nub-otra"}, // prefijo parecido: NO es del worktree
			{pid: 30, ppid: 1, cwd: "/otro"},        // solo por puerto reservado
			{pid: 40, ppid: 1, cwd: "/wt/nub"},      // el propio daemon: excluido
			{pid: 50, ppid: 1, cwd: "/lejos"},       // sin relación
		},
		escuchas: []escucha{
			{puerto: web1, local: "127.0.0.1", pid: 12},
			{puerto: web2, local: "127.0.0.1", pid: 20},
			{puerto: web3, local: "127.0.0.1", pid: 30},
			{puerto: 1, pid: 40}, {puerto: 2, pid: 50}, {puerto: 3, pid: 21},
			{puerto: 4444, local: "::", pid: 0}, // de otro usuario, pero reservado
			{puerto: 5555, local: "::", pid: 0}, // de otro usuario y no reservado
		},
	}
	p := &Propio{Docker: sinDocker{}, so: f}
	ms := miembros(t, p, contratos.Busqueda{Raices: []int{10}, Worktrees: []string{"/wt/nub"}, Puertos: []int{web3, 4444}, Excluir: []int{40}})

	por := map[int]domain.Miembro{}
	var sinPID []domain.Miembro
	for _, m := range ms {
		if m.PID == 0 {
			sinPID = append(sinPID, m)
			continue
		}
		por[m.PID] = m
	}
	quiero := map[int]string{11: "terminal", 12: "terminal", 20: "worktree", 30: "puerto"}
	if len(por) != len(quiero) {
		t.Fatalf("miembros %v, quería %v", por, quiero)
	}
	for pid, o := range quiero {
		if por[pid].Origen != o {
			t.Errorf("pid %d: origen %q, quería %q", pid, por[pid].Origen, o)
		}
	}
	if m := por[12]; m.Nombre != "p12" || m.Comando != "cmd 12" || !slices.Equal(m.Puertos, []int{web1}) || paginas(ms)[web1].Titulo != "a" {
		t.Errorf("detalle del nieto: %+v", m)
	}
	if len(sinPID) != 1 || sinPID[0].Origen != domain.OrigenPuerto || !slices.Equal(sinPID[0].Puertos, []int{4444}) {
		t.Errorf("el puerto reservado de dueño ilegible debe aparecer solo: %+v", sinPID)
	}
	// Orden estable: terminal, worktree, puerto.
	if ms[0].Origen != "terminal" || ms[len(ms)-1].Origen != "puerto" {
		t.Errorf("sin orden: %+v", ms)
	}
}

func TestAdopcionPorEtiquetaDeEntorno(t *testing.T) {
	web := servidor(t, "text/html", "<title>receta</title>")
	f := fuenteFalsa{
		procs: []proceso{
			{pid: 10, ppid: 1, cwd: "/lejos"},     // daemon de la receta: separado del árbol y fuera del worktree
			{pid: 11, ppid: 1, cwd: "/wt/nub/db"}, // sin etiqueta pero con cwd en el worktree
			{pid: 12, ppid: 1, cwd: "/lejos"},     // etiqueta de OTRO entorno: no es nuestro
			{pid: 13, ppid: 1, cwd: "/lejos"},     // sin la variable
			{pid: 14, ppid: 1, cwd: "/wt/nub"},    // etiqueta propia y cwd dentro: gana la etiqueta
		},
		escuchas:    []escucha{{puerto: web, local: "127.0.0.1", pid: 10}},
		entornos:    map[int]string{10: "nub-144", 12: "nub-999", 14: "nub-144"},
		todoLegible: true,
	}
	p := &Propio{Docker: sinDocker{}, so: f}
	o, err := p.Observar(context.Background(), contratos.Busqueda{Entorno: "nub-144", Worktrees: []string{"/wt/nub"}})
	if err != nil {
		t.Fatal(err)
	}
	quiero := map[int]string{10: domain.OrigenEtiqueta, 14: domain.OrigenEtiqueta, 11: domain.OrigenWorktree}
	if len(o.Miembros) != len(quiero) {
		t.Fatalf("miembros %+v, quería %v", o.Miembros, quiero)
	}
	for _, m := range o.Miembros {
		if quiero[m.PID] != m.Origen {
			t.Errorf("pid %d: origen %q, quería %q", m.PID, m.Origen, quiero[m.PID])
		}
	}
	if len(o.Avisos) != 0 {
		t.Errorf("no debía haber avisos: %v", o.Avisos)
	}
	// Sin el slug, la etiqueta no cuenta para nada.
	if ms := miembros(t, p, contratos.Busqueda{}); len(ms) != 0 {
		t.Fatalf("sin Entorno ni carpetas no hay miembros: %+v", ms)
	}
}

// Un proceso marcado por un daemon anterior con AMNESIA_ENTORNO (el nombre en
// español) se sigue adoptando una versión más.
func TestAdopcionPorEtiquetaAceptaElNombreAntiguo(t *testing.T) {
	f := fuenteFalsa{
		procs:            []proceso{{pid: 10, ppid: 1, cwd: "/lejos"}, {pid: 11, ppid: 1, cwd: "/lejos"}},
		entornosAntiguos: map[int]string{10: "nub-144", 11: "nub-999"},
		todoLegible:      true,
	}
	p := &Propio{Docker: sinDocker{}, so: f}
	ms := miembros(t, p, contratos.Busqueda{Entorno: "nub-144"})
	if len(ms) != 1 || ms[0].PID != 10 || ms[0].Origen != domain.OrigenEtiqueta {
		t.Fatalf("miembros %+v, quería solo el pid 10 por etiqueta", ms)
	}
}

func TestAdopcionPorEtiquetaDeclaraQueNoSePuedeLeer(t *testing.T) {
	f := fuenteFalsa{procs: []proceso{{pid: 10, ppid: 1, cwd: "/wt/nub"}, {pid: 11, ppid: 1, cwd: "/lejos"}}}
	p := &Propio{Docker: sinDocker{}, so: f}
	o, err := p.Observar(context.Background(), contratos.Busqueda{Entorno: "nub-144", Worktrees: []string{"/wt/nub"}})
	if err != nil {
		t.Fatal(err)
	}
	// Sigue por carpeta, y lo dice.
	if len(o.Miembros) != 1 || o.Miembros[0].PID != 10 || o.Miembros[0].Origen != domain.OrigenWorktree {
		t.Fatalf("debía quedar la pertenencia por carpeta: %+v", o.Miembros)
	}
	if len(o.Avisos) != 1 || !strings.Contains(o.Avisos[0], "entorno de los procesos") {
		t.Fatalf("debía avisar que no se lee el entorno: %v", o.Avisos)
	}
}

func TestAdopcionPorEtiquetaConProcesoReal(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("depende de leer el entorno de otros procesos (/proc)")
	}
	// Un proceso fuera de todo árbol y carpeta, con la etiqueta en su entorno.
	cmd := exec.Command("sleep", "30")
	cmd.Dir = t.TempDir()
	cmd.Env = append(os.Environ(), VariableEntorno+"=nub-real")
	if err := cmd.Start(); err != nil {
		t.Skip("sin sleep: " + err.Error())
	}
	t.Cleanup(func() { cmd.Process.Kill(); cmd.Wait() })
	p := &Propio{Docker: sinDocker{}}
	var visto bool
	for _, m := range miembros(t, p, contratos.Busqueda{Entorno: "nub-real", Excluir: []int{os.Getpid()}}) {
		if m.PID == cmd.Process.Pid && m.Origen == domain.OrigenEtiqueta {
			visto = true
		}
	}
	if !visto {
		t.Fatal("el proceso etiquetado debía adoptarse por su entorno")
	}
	for _, m := range miembros(t, p, contratos.Busqueda{Entorno: "otro", Excluir: []int{os.Getpid()}}) {
		if m.PID == cmd.Process.Pid {
			t.Fatalf("otro slug no debe adoptarlo: %+v", m)
		}
	}
}

func TestRaizConPuertoEsMiembroYSinPuertoNo(t *testing.T) {
	web := servidor(t, "text/html", "<title>raiz</title>")
	f := fuenteFalsa{
		procs:    []proceso{{pid: 10, ppid: 1}, {pid: 11, ppid: 1}},
		escuchas: []escucha{{puerto: web, local: "127.0.0.1", pid: 11}},
	}
	p := &Propio{Docker: sinDocker{}, so: f}
	if ms := miembros(t, p, contratos.Busqueda{Raices: []int{10}}); len(ms) != 0 {
		t.Fatalf("un shell sin puertos no es parte del entorno: %+v", ms)
	}
	if ms := miembros(t, p, contratos.Busqueda{Raices: []int{11}}); len(ms) != 1 || ms[0].Origen != "terminal" || !ms[0].HTML {
		t.Fatalf("una raíz que escucha sí: %+v", ms)
	}
}

func TestContenedoresPorEtiqueta(t *testing.T) {
	web := servidor(t, "text/html", "<title>en docker</title>")
	d := &dockerFalso{cs: []docker.Contenedor{{
		ID: "0123456789abcdef", Names: []string{"/nub-144-web-1"}, Image: "nginx", Command: "nginx -g",
		Ports: []docker.Puerto{{PublicPort: web, PrivatePort: 80, Type: "tcp"}, {PrivatePort: 81, Type: "tcp"}, {PublicPort: 9999, Type: "udp"}},
	}}}
	p := &Propio{Docker: d, so: fuenteFalsa{}}
	ms := miembros(t, p, contratos.Busqueda{Etiqueta: "nub-144"})
	if !slices.Equal(d.pide, []string{"amnesia.tarjeta=nub-144"}) {
		t.Fatalf("filtro: %v", d.pide)
	}
	if len(ms) != 1 {
		t.Fatalf("%+v", ms)
	}
	m := ms[0]
	if m.Tipo != domain.MiembroContenedor || m.Contenedor != "0123456789ab" || m.Nombre != "nub-144-web-1" || m.Origen != domain.OrigenEtiqueta ||
		!slices.Equal(m.Puertos, []int{web}) || !m.HTML || paginas(ms)[web].Titulo != "en docker" {
		t.Fatalf("contenedor: %+v", m)
	}
	// Sin etiqueta no se le pregunta a Docker.
	d.pide = nil
	miembros(t, p, contratos.Busqueda{})
	if d.pide != nil {
		t.Fatal("sin etiqueta no debe consultar Docker")
	}
}

func TestSinDockerNoEsErrorPeroSeDeclara(t *testing.T) {
	d := &dockerFalso{err: docker.ErrNoDisponible}
	p := &Propio{Docker: d, so: fuenteFalsa{errEsc: os_ErrFalla}}
	o, err := p.Observar(context.Background(), contratos.Busqueda{Etiqueta: "x"})
	if err != nil || len(o.Miembros) != 0 {
		t.Fatalf("no debe fallar: %+v %v", o, err)
	}
	if len(o.Avisos) != 2 || !strings.Contains(o.Avisos[0], "puertos en escucha") || !strings.Contains(o.Avisos[1], "Docker") {
		t.Fatalf("avisos: %q", o.Avisos)
	}
}

var os_ErrFalla = errString("sin permiso")

type errString string

func (e errString) Error() string { return string(e) }

func TestContextoCancelado(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	p := &Propio{Docker: sinDocker{}, so: fuenteFalsa{}}
	if _, err := p.Miembros(ctx, contratos.Busqueda{}); err == nil {
		t.Fatal("con el contexto cancelado debe devolver su error")
	}
}

// Dos workspaces pueden tener el mismo slug (nub-144): un proceso marcado con el
// slug pero con el AMNESIA_WORKSPACE de otro workspace no es de esta tarjeta.
func TestAdopcionPorEtiquetaDistingueElWorkspace(t *testing.T) {
	f := fuenteFalsa{
		procs: []proceso{
			{pid: 10, ppid: 1}, // mismo slug, mismo workspace
			{pid: 11, ppid: 1}, // mismo slug, OTRO workspace
			{pid: 12, ppid: 1}, // mismo slug, sin AMNESIA_WORKSPACE
		},
		entornos:    map[int]string{10: "nub-144", 11: "nub-144", 12: "nub-144"},
		workspaces:  map[int]string{10: "empresa", 11: "personal"},
		todoLegible: true,
	}
	p := &Propio{Docker: sinDocker{}, so: f}
	pids := func(b contratos.Busqueda) []int {
		var out []int
		for _, m := range miembros(t, p, b) {
			out = append(out, m.PID)
		}
		slices.Sort(out)
		return out
	}
	if got := pids(contratos.Busqueda{Entorno: "nub-144", Workspace: "empresa"}); !slices.Equal(got, []int{10}) {
		t.Fatalf("solo el del workspace empresa es de la tarjeta, salió %v", got)
	}
	if got := pids(contratos.Busqueda{Entorno: "nub-144", Workspace: "personal"}); !slices.Equal(got, []int{11}) {
		t.Fatalf("solo el del workspace personal es de la tarjeta, salió %v", got)
	}
	// Sin workspace en la búsqueda no se comprueba (quien no lo sabe sigue como antes).
	if got := pids(contratos.Busqueda{Entorno: "nub-144"}); !slices.Equal(got, []int{10, 11, 12}) {
		t.Fatalf("sin workspace cuenta todo lo marcado con el slug, salió %v", got)
	}
}

func TestAdopcionPorEtiquetaConWorkspaceConProcesoReal(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("depende de leer el entorno de otros procesos (/proc)")
	}
	lanzar := func(workspace string) *exec.Cmd {
		cmd := exec.Command("sleep", "30")
		cmd.Dir = t.TempDir()
		cmd.Env = append(os.Environ(), VariableEntorno+"=nub-real", VariableWorkspace+"="+workspace)
		if err := cmd.Start(); err != nil {
			t.Skip("sin sleep: " + err.Error())
		}
		t.Cleanup(func() { cmd.Process.Kill(); cmd.Wait() })
		return cmd
	}
	suyo, ajeno := lanzar("empresa"), lanzar("personal")
	p := &Propio{Docker: sinDocker{}}
	var vioSuyo, vioAjeno bool
	for _, m := range miembros(t, p, contratos.Busqueda{Entorno: "nub-real", Workspace: "empresa", Excluir: []int{os.Getpid()}}) {
		vioSuyo = vioSuyo || m.PID == suyo.Process.Pid
		vioAjeno = vioAjeno || m.PID == ajeno.Process.Pid
	}
	if !vioSuyo || vioAjeno {
		t.Fatalf("debía adoptar solo el de su workspace (suyo=%v ajeno=%v)", vioSuyo, vioAjeno)
	}
}

// El entorno de un proceso no cambia mientras viva: Observar no lo vuelve a leer
// en cada pasada, pero sí si el pid pasa a ser otro proceso (otro arranque), y
// olvida los procesos que ya no existen.
func TestAdopcionPorEtiquetaNoReleeElEntornoDeLosMismosProcesos(t *testing.T) {
	lecturas := map[int]int{}
	nueva := func(procs ...proceso) fuenteFalsa {
		return fuenteFalsa{procs: procs, entornos: map[int]string{10: "nub-144"}, todoLegible: true, lecturas: lecturas}
	}
	b := contratos.Busqueda{Entorno: "nub-144"}
	p := &Propio{Docker: sinDocker{}}
	pasar := func(f fuenteFalsa) []domain.Miembro {
		p.so = f
		return miembros(t, p, b)
	}

	a, otro := proceso{pid: 10, ppid: 1, inicio: 100}, proceso{pid: 20, ppid: 1, inicio: 200}
	for i := 0; i < 3; i++ {
		if ms := pasar(nueva(a, otro)); len(ms) != 1 || ms[0].PID != 10 {
			t.Fatalf("pasada %d: %+v", i, ms)
		}
	}
	if lecturas[10] != 1 || lecturas[20] != 1 {
		t.Fatalf("tres pasadas con los mismos procesos debían leer su entorno una vez cada uno: %v", lecturas)
	}

	// El pid 10 pasa a ser otro proceso (otro arranque): se vuelve a leer.
	reusado := proceso{pid: 10, ppid: 1, inicio: 999}
	if ms := pasar(nueva(reusado, otro)); len(ms) != 1 || ms[0].PID != 10 {
		t.Fatalf("pid reutilizado: %+v", ms)
	}
	if lecturas[10] != 2 || lecturas[20] != 1 {
		t.Fatalf("el pid reutilizado debía releerse y el otro no: %v", lecturas)
	}

	// Un proceso que desaparece se olvida: si vuelve, se lee otra vez.
	pasar(nueva(otro))
	pasar(nueva(reusado, otro))
	if lecturas[10] != 3 || lecturas[20] != 1 {
		t.Fatalf("un proceso ausente de una pasada debía releerse al volver: %v", lecturas)
	}

	// Sin arranque conocido no hay caché que valga: se lee siempre.
	sinInicio := proceso{pid: 10, ppid: 1}
	pasar(nueva(sinInicio))
	pasar(nueva(sinInicio))
	if lecturas[10] != 5 {
		t.Fatalf("sin arranque conocido debía leerse en cada pasada: %v", lecturas)
	}
}
