//go:build linux

package app

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/pty"
	"github.com/antoniojosev/amnesia/internal/sensor"
)

// TestAyudantePreguntaApp no es una prueba: es el programa que pregunta a la
// terminal (lo lanzan las de abajo dentro de una PTY del daemon, con el nombre de
// proceso que toque). Imprime la respuesta como JSON o SINRESP.
func TestAyudantePreguntaApp(t *testing.T) {
	if os.Getenv("AMNESIA_HELPER") != "pregunta" {
		t.Skip("ayudante: solo lo lanzan las pruebas de la pregunta a la terminal")
	}
	tty, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
	if err != nil {
		fmt.Println("SINTTY")
		os.Exit(0)
	}
	defer tty.Close()
	tope := 2 * time.Second // termina en cuanto llega la respuesta; holgado para un CI cargado
	if os.Getenv("AMNESIA_HELPER_SHORT") != "" {
		tope = 400 * time.Millisecond
	}
	ctx, ok := sensor.Preguntar(tty, tope)
	if !ok {
		fmt.Println("SINRESP")
		os.Exit(0)
	}
	b, _ := json.Marshal(ctx)
	fmt.Println("RESP " + string(b))
	os.Exit(0)
}

type mundoPregunta struct {
	e      *entornoSesiones
	p      *Permisos
	shells map[string]*pty.Terminal
	n      int
}

func nuevoMundoPregunta(t *testing.T) *mundoPregunta {
	t.Helper()
	e := nuevoEntornoSesiones(t)
	e.tr.Host = "equipo-acme"
	e.tr.URLDaemon = "http://127.0.0.1:9810"
	p := NuevoPermisos(e.tr, time.Minute, nil)
	e.tr.Terminales.AlPreguntar = e.tr.ResponderPregunta
	return &mundoPregunta{e: e, p: p, shells: map[string]*pty.Terminal{}}
}

// pregunta corre el ayudante, con el nombre de proceso dado, en la shell de la terminal id
// (la crea la primera vez: una terminal que sigue viva entre preguntas, como la de una
// persona) y devuelve la respuesta que recibió, o nil si nadie contestó. Espera poco: es
// para cuando no debe haber respuesta. Si debe llegar, preguntaConRespuesta.
func (m *mundoPregunta) pregunta(t *testing.T, nombre, id string, args ...string) *sensor.ContextoPregunta {
	t.Helper()
	return m.preguntar(t, "AMNESIA_HELPER_SHORT=1 ", nombre, id, args...)
}

// preguntaConRespuesta pregunta cuando la respuesta debe llegar. Repite hasta tres veces: con
// el equipo muy cargado el daemon descarta, a propósito, una respuesta que ya llega tarde
// (vigenciaPregunta en internal/pty).
func (m *mundoPregunta) preguntaConRespuesta(t *testing.T, nombre, id string, args ...string) *sensor.ContextoPregunta {
	t.Helper()
	for i := 0; i < 3; i++ {
		if ctx := m.preguntar(t, "", nombre, id, args...); ctx != nil {
			return ctx
		}
	}
	return nil
}

func (m *mundoPregunta) preguntar(t *testing.T, entorno, nombre, id string, args ...string) *sensor.ContextoPregunta {
	t.Helper()
	enlace := filepath.Join(t.TempDir(), nombre)
	if err := os.Symlink(os.Args[0], enlace); err != nil {
		t.Fatal(err)
	}
	term := m.shells[id]
	if term == nil {
		var err error
		term, err = m.e.tr.Terminales.Crear(pty.Opciones{
			ID: id, Workspace: "personal", Persona: "ana", Cmd: []string{"bash", "--norc", "--noprofile"},
			Dir: filepath.Join(m.e.repo, "web"), Env: append(filtrarEntorno(), "AMNESIA_HELPER=pregunta"),
		})
		if err != nil {
			t.Fatal(err)
		}
		m.shells[id] = term
	}
	c := term.Enganchar()
	defer c.Soltar()
	select { // lo que ya había en el anillo (las preguntas anteriores) no cuenta
	case <-c.Salida:
	default:
	}
	time.Sleep(40 * time.Millisecond) // más que el tope del sensor entre dos preguntas
	m.n++
	fin := fmt.Sprintf("FIN-%d", 1000+m.n)
	cmd := fmt.Sprintf("%s'%s' -test.run='^TestAyudantePreguntaApp$' %s; echo FIN-$((1000+%d))\n", entorno, enlace, strings.Join(args, " "), m.n)
	if err := term.Escribir([]byte(cmd)); err != nil {
		t.Fatal(err)
	}
	var acum bytes.Buffer
	tope := time.After(10 * time.Second)
	for !strings.Contains(strings.ReplaceAll(acum.String(), "\r", ""), "\n"+fin) {
		select {
		case b, ok := <-c.Salida:
			if !ok {
				t.Fatalf("la terminal terminó; salida: %q", acum.String())
			}
			acum.Write(b)
		case <-tope:
			t.Fatalf("timeout; salida: %q", acum.String())
		}
	}
	_, resto, hay := strings.Cut(acum.String(), "RESP {")
	if !hay {
		if !strings.Contains(acum.String(), "SINRESP") {
			t.Fatalf("el ayudante no imprimió nada reconocible: %q", acum.String())
		}
		return nil
	}
	var ctx sensor.ContextoPregunta
	linea := "{" + strings.TrimSpace(strings.SplitN(resto, "\n", 2)[0])
	if err := json.Unmarshal([]byte(linea), &ctx); err != nil {
		t.Fatalf("respuesta ilegible %q: %v", linea, err)
	}
	return &ctx
}

func filtrarEntorno() []string {
	return []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME"), "TERM=xterm-256color", "LANG=C.UTF-8"}
}

func (m *mundoPregunta) pendientesContexto() []Permiso {
	var out []Permiso
	for _, p := range m.p.Estado(FiltroPermisos{}).Pendientes {
		if p.Tipo == TipoContexto {
			out = append(out, p)
		}
	}
	return out
}

// En una terminal local la respuesta lleva el mismo texto que el contexto de un
// agente abierto a mano, la dirección del MCP y el alcance completo.
func TestLaTerminalLocalResponde(t *testing.T) {
	m := nuevoMundoPregunta(t)
	ctx := m.preguntaConRespuesta(t, "ayudante", "t-local")
	if ctx == nil {
		t.Fatal("la terminal local no respondió")
	}
	carpeta := filepath.Join(m.e.repo, "web")
	quiere := m.e.tr.textoContextoTerminal(PeticionContextoTerminal{Terminal: "t-local", Cwd: carpeta, Fuente: "terminal"})
	if ctx.Texto != quiere || !strings.Contains(ctx.Texto, "Está dentro del workspace personal (tablero ls), en el repo catalogo.") {
		t.Fatalf("texto:\n%s\nquería:\n%s", ctx.Texto, quiere)
	}
	if ctx.Host != "equipo-acme" || ctx.Terminal != "t-local" || ctx.MCP != "http://127.0.0.1:9810/mcp-admin" || ctx.Permiso != sensor.AlcanceCompleto {
		t.Fatalf("%+v", ctx)
	}
	if len(m.pendientesContexto()) != 0 {
		t.Fatal("una terminal local no pide confirmación")
	}
}

// Con ssh en primer plano la primera pregunta espera la confirmación de la persona; tras
// «siempre» la siguiente se contesta sin volver a preguntar, solo con tarjeta y carpeta y sin MCP.
func TestConSshLaPrimeraPreguntaEsperaLaConfirmacionYTrasSiempreResponde(t *testing.T) {
	m := nuevoMundoPregunta(t)
	if ctx := m.pregunta(t, "ssh", "t-ssh-1", "ana@Qa-Server"); ctx != nil {
		t.Fatalf("respondió sin confirmación: %+v", ctx)
	}
	pend := m.pendientesContexto()
	if len(pend) != 1 || pend[0].Destino != "qa-server" || pend[0].Terminal != "t-ssh-1" || pend[0].Workspace != "personal" ||
		!strings.Contains(pend[0].Herramienta, "dar contexto a qa-server") || !strings.Contains(pend[0].Detalle, "No recibe el hilo") {
		t.Fatalf("pedido de confirmación: %+v", pend)
	}
	// Preguntar otra vez mientras nadie decide no crea otro pedido.
	if ctx := m.pregunta(t, "ssh", "t-ssh-1", "ana@Qa-Server"); ctx != nil || len(m.pendientesContexto()) != 1 {
		t.Fatalf("la repetición cambió algo: %+v / %d pedidos", ctx, len(m.pendientesContexto()))
	}

	regla, err := m.p.Decidir(pend[0].ID, DecisionSiempre)
	if err != nil || !regla {
		t.Fatalf("decidir: regla=%v err=%v", regla, err)
	}
	ctx := m.preguntaConRespuesta(t, "ssh", "t-ssh-2", "root@qa-server", "-p", "2222") // otra terminal, mismo host
	if ctx == nil {
		t.Fatal("tras «siempre» debía responder")
	}
	if ctx.Permiso != sensor.AlcanceMinimo || ctx.MCP != "" || ctx.Hilo != nil || ctx.Terminal != "t-ssh-2" {
		t.Fatalf("respuesta remota: %+v", ctx)
	}
	for _, debe := range []string{"qa-server", "Carpeta de la terminal en el host de amnesia: " + filepath.Join(m.e.repo, "web")} {
		if !strings.Contains(ctx.Texto, debe) {
			t.Fatalf("falta %q en %q", debe, ctx.Texto)
		}
	}
	for _, noDebe := range []string{"ui_focus", "MCP", "herramientas del servidor"} {
		if strings.Contains(ctx.Texto, noDebe) {
			t.Fatalf("el texto remoto no debía llevar %q: %q", noDebe, ctx.Texto)
		}
	}
	if len(m.pendientesContexto()) != 0 {
		t.Fatal("tras «siempre» no se vuelve a preguntar")
	}
	// Otro destino sí pide confirmación.
	if ctx := m.pregunta(t, "ssh", "t-ssh-3", "otro-host"); ctx != nil || len(m.pendientesContexto()) != 1 {
		t.Fatalf("otro host debía pedir confirmación: %+v / %d", ctx, len(m.pendientesContexto()))
	}
}

// «Aprobar» vale para la siguiente pregunta de esa terminal y no más; «rechazar» no vuelve a preguntar por un rato.
func TestAprobarVaUnaVezYRechazarNoInsiste(t *testing.T) {
	m := nuevoMundoPregunta(t)
	if ctx := m.pregunta(t, "docker", "t-d", "exec", "-it", "web-1", "sh"); ctx != nil {
		t.Fatalf("respondió sin confirmación: %+v", ctx)
	}
	pend := m.pendientesContexto()
	if len(pend) != 1 || pend[0].Destino != "web-1" {
		t.Fatalf("%+v", pend)
	}
	if regla, err := m.p.Decidir(pend[0].ID, DecisionAprobar); err != nil || regla {
		t.Fatalf("aprobar: regla=%v err=%v", regla, err)
	}
	if ctx := m.preguntaConRespuesta(t, "docker", "t-d", "exec", "-it", "web-1", "sh"); ctx == nil || ctx.Permiso != sensor.AlcanceMinimo {
		t.Fatalf("tras aprobar debía responder: %+v", ctx)
	}
	// Se consumió: la siguiente vuelve a pedir confirmación.
	if ctx := m.pregunta(t, "docker", "t-d", "exec", "-it", "web-1", "sh"); ctx != nil {
		t.Fatalf("el «aprobar» valió dos veces: %+v", ctx)
	}
	pend = m.pendientesContexto()
	if len(pend) != 1 {
		t.Fatalf("%+v", pend)
	}
	if _, err := m.p.Decidir(pend[0].ID, DecisionRechazar); err != nil {
		t.Fatal(err)
	}
	if ctx := m.pregunta(t, "docker", "t-d", "exec", "-it", "web-1", "sh"); ctx != nil || len(m.pendientesContexto()) != 0 {
		t.Fatalf("tras rechazar no debía responder ni volver a pedir: %+v / %d pedidos", ctx, len(m.pendientesContexto()))
	}
}

// Si la terminal es de una tarjeta, la respuesta (remota o local) dice cuál; el hilo y el MCP solo en local.
func TestLaRespuestaDiceLaTarjetaDeLaCarpeta(t *testing.T) {
	m := nuevoMundoPregunta(t)
	wt := filepath.Join(m.e.ws.Raiz, "catalogo-ls-001")
	if err := os.MkdirAll(wt, 0o755); err != nil {
		t.Fatal(err)
	}
	m.e.tr.Preparador = preparadorFalso{dir: wt}
	tj, err := m.e.tr.Svc.CrearTarjeta(m.e.ctx, "ls", olga, NuevaTarjeta{Titulo: "Roles para fotos"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.e.tr.Trabajar(m.e.ctx, PeticionTrabajo{Tablero: "ls", Tarjeta: tj.ID, Repo: "catalogo", Autor: olga}); err != nil {
		t.Fatal(err)
	}
	leerLanzamiento(t, wt)
	resp := m.e.tr.ResponderPregunta(pty.Pregunta{
		Terminal: pty.Info{ID: "t-9", Viva: true, Dir: t.TempDir()}, Comando: "ayudante", Carpeta: filepath.Join(wt, "src"),
	})
	ctx, ok, _ := sensor.Respuesta7600(resp)
	if !ok || ctx.Tarjeta == nil || ctx.Tarjeta.ID != tj.ID || ctx.Tarjeta.Titulo != "Roles para fotos" || ctx.Tarjeta.Tablero != "ls" {
		t.Fatalf("local: ok=%v %+v", ok, ctx)
	}
	if !strings.Contains(ctx.Texto, "worktree de la tarjeta "+tj.ID) {
		t.Fatalf("texto local: %s", ctx.Texto)
	}
	// El mismo lugar visto desde un kubectl: tras «siempre» responde con la tarjeta y la carpeta, nada más.
	pr := pty.Pregunta{Terminal: pty.Info{ID: "t-9", Viva: true}, Comando: "kubectl", Linea: "kubectl exec -it api-1 -- sh", Carpeta: filepath.Join(wt, "src")}
	if r := m.e.tr.ResponderPregunta(pr); r != nil {
		t.Fatal("respondió sin confirmación")
	}
	pend := m.pendientesContexto()
	if len(pend) != 1 || pend[0].Tarjeta != tj.ID || !strings.Contains(pend[0].Detalle, "Roles para fotos") {
		t.Fatalf("%+v", pend)
	}
	if _, err := m.p.Decidir(pend[0].ID, DecisionSiempre); err != nil {
		t.Fatal(err)
	}
	ctx, ok, _ = sensor.Respuesta7600(m.e.tr.ResponderPregunta(pr))
	if !ok || ctx.Permiso != sensor.AlcanceMinimo || ctx.Tarjeta == nil || ctx.Tarjeta.ID != tj.ID || ctx.MCP != "" || ctx.Hilo != nil ||
		!strings.Contains(ctx.Texto, "api-1") || !strings.Contains(ctx.Texto, filepath.Join(wt, "src")) {
		t.Fatalf("remota: ok=%v %+v", ok, ctx)
	}
}

// Sin saber qué hay en primer plano, o con la terminal muerta, no se contesta.
func TestSinProcesoOTerminalMuertaNoSeResponde(t *testing.T) {
	m := nuevoMundoPregunta(t)
	if r := m.e.tr.ResponderPregunta(pty.Pregunta{Terminal: pty.Info{ID: "t", Viva: true}}); r != nil {
		t.Fatal("sin proceso en primer plano no se distingue lo local de lo remoto")
	}
	if r := m.e.tr.ResponderPregunta(pty.Pregunta{Terminal: pty.Info{ID: "t"}, Comando: "bash"}); r != nil {
		t.Fatal("una terminal muerta no recibe respuesta")
	}
	// Sin permisos (no hay ventana donde confirmar), lo remoto no se contesta nunca.
	m.e.tr.Permisos = nil
	if r := m.e.tr.ResponderPregunta(pty.Pregunta{Terminal: pty.Info{ID: "t", Viva: true}, Comando: "ssh", Linea: "ssh x"}); r != nil {
		t.Fatal("sin dónde confirmar no se contesta a un host remoto")
	}
}

// Un secreto de la línea de comando (--env TOKEN=…) no sale por ningún lado: ni en el
// destino, ni en la herramienta, ni en el detalle del pedido, ni en las reglas, ni en el
// archivo de hosts de «siempre»; y «siempre» queda atado al contenedor, no a un valor.
func TestUnSecretoDeLaLineaDeComandoNoLlegaAlPedidoNiAlDisco(t *testing.T) {
	m := nuevoMundoPregunta(t)
	archivo := filepath.Join(t.TempDir(), "contexto-hosts.json")
	if err := m.p.UsarArchivoHosts(archivo); err != nil {
		t.Fatal(err)
	}
	casos := []struct {
		args    []string
		destino string
	}{
		{[]string{"exec", "--env", "API_TOKEN=s3cr3t-valor", "web-1", "sh"}, "web-1"},
		{[]string{"exec", "--user", "root", "web-2", "sh"}, "web-2"},
		{[]string{"exec", "PASSWORD=hunter2-valor", "sh"}, "docker"}, // sin destino usable: el programa
	}
	for i, c := range casos {
		id := fmt.Sprintf("t-sec-%d", i)
		if ctx := m.pregunta(t, "docker", id, c.args...); ctx != nil {
			t.Fatalf("respondió sin confirmación: %+v", ctx)
		}
		pend := m.pendientesContexto()
		if len(pend) == 0 {
			t.Fatalf("caso %d: no hay pedido", i)
		}
		p := pend[len(pend)-1]
		if p.Destino != c.destino {
			t.Errorf("caso %d: destino %q, quería %q", i, p.Destino, c.destino)
		}
		if _, err := m.p.Decidir(p.ID, DecisionSiempre); err != nil {
			t.Fatal(err)
		}
	}
	// Todo lo que ve la persona y todo lo que se guarda, sin los valores.
	visto, _ := json.Marshal(m.p.Estado(FiltroPermisos{}))
	disco, err := os.ReadFile(archivo)
	if err != nil {
		t.Fatal(err)
	}
	for _, salida := range []string{string(visto), string(disco)} {
		for _, secreto := range []string{"s3cr3t-valor", "hunter2-valor", "API_TOKEN", "PASSWORD", "root"} {
			if strings.Contains(salida, secreto) {
				t.Errorf("«%s» salió por la ventana, la API o el disco: %s", secreto, salida)
			}
		}
	}
	// Y con «siempre» un contenedor con otro destino sigue pidiendo confirmación.
	if ctx := m.pregunta(t, "docker", "t-sec-otro", "exec", "--user", "root", "web-9", "sh"); ctx != nil {
		t.Fatalf("«siempre» de web-2 no autoriza web-9: %+v", ctx)
	}
}

// Una autorización con un destino que no es una etiqueta limpia nunca crea un pedido.
func TestUnDestinoConSecretoNoCreaPedido(t *testing.T) {
	p := NuevoPermisos(nuevoEntornoSesiones(t).tr, time.Minute, nil)
	for _, d := range []string{"password=hunter2", "api_token=x", "ho\x1bst", "con espacio", "sk-abcdefgh12345678"} {
		if p.AutorizarContextoRemoto(ContextoRemoto{Terminal: "t", Destino: d, Detalle: "x"}) {
			t.Errorf("%q autorizó", d)
		}
		if n := len(p.Estado(FiltroPermisos{}).Pendientes); n != 0 {
			t.Fatalf("%q creó un pedido (%d)", d, n)
		}
	}
}
