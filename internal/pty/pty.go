// Package pty gestiona las terminales del daemon: un proceso por terminal en un
// pseudo-terminal, un anillo con la salida reciente y varios clientes enganchados.
// Reglas: la lectura del PTY nunca se bloquea por un cliente; un cliente lento se
// corta y se reengancha recibiendo el anillo; una terminal sobrevive a que no haya
// ningún cliente (es "la terminal de la tarjeta que nunca se cierra").
package pty

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/charmbracelet/x/xpty"

	"github.com/antoniojosev/amnesia/internal/sensor"
)

const (
	TamAnilloPorDefecto = 2 << 20 // 2 MiB
	TamLectura          = 32 << 10
	TamColaCliente      = 256 // frames pendientes antes de cortar a un cliente

	esperaAviso = 10 * time.Second // tope para que TerminarTodas espere un alSalir

	// IntervaloPrimerPlano es cada cuánto se sondea el proceso en primer plano.
	IntervaloPrimerPlano = 500 * time.Millisecond
	// colaRespuestas acota lo que el daemon contesta a las consultas 7501 y 7600: un
	// programa que las repite sin parar no debe acumular escrituras pendientes.
	colaRespuestas = 8
	// vigenciaPregunta es cuánto puede tardar el daemon en tener lista la respuesta a una
	// pregunta de OSC 7600: quien pregunta (el hook) se rinde a los 300 ms y, con el eco
	// apagado, una respuesta que llegue tarde se la leería como teclado. Pasado esto la
	// respuesta se descarta.
	vigenciaPregunta = 250 * time.Millisecond
)

var (
	ErrNoExiste     = errors.New("la terminal no existe")
	ErrExiste       = errors.New("ya existe una terminal con ese id")
	ErrTerminada    = errors.New("el proceso de la terminal terminó")
	ErrClienteLento = errors.New("cliente lento: reengánchate")
)

// Opciones para crear una terminal.
type Opciones struct {
	ID      string
	Tarjeta string
	// Workspace y Persona dicen de quién es la terminal: qué workspace la abrió y por
	// qué persona actúa el daemon. Sirven para decidir qué terminales puede ver un
	// agente (solo las de su workspace y su persona). Vacíos = terminal suelta, que
	// ningún agente ve.
	Workspace string
	Persona   string
	Cmd       []string // programa y argumentos
	// LineaCmd es, solo en Windows, la línea de comandos completa tal cual se le
	// pasa a CreateProcess (empieza por el nombre del programa). Hace falta cuando
	// el programa es cmd.exe, que entiende las comillas de otra manera que el resto
	// y no sirve la que Go compondría a partir de Cmd. Vacía = la de Cmd. En el resto
	// de sistemas se ignora.
	LineaCmd  string
	Dir       string
	Env       []string // entorno COMPLETO del proceso; el daemon no hereda el suyo
	Cols      uint16
	Rows      uint16
	TamAnillo int
	// Largo es desde cuándo un comando cuenta como largo (sensor.largo_s); 0 = el de por defecto.
	Largo time.Duration
	// AlPreguntar atiende la pregunta de OSC 7600 y devuelve lo que se escribe como
	// respuesta (nil = no se contesta). Se llama en otra goroutine, de a una por terminal.
	// Nil = esta terminal no contesta preguntas. Solo se llama en sistemas donde se sabe
	// averiguar el proceso en primer plano (Linux): sin él no se distingue lo local de lo remoto.
	AlPreguntar func(Pregunta) []byte
}

// Pregunta es una pregunta de OSC 7600 («¿qué contexto tiene esta terminal?») de un
// programa que corre en la terminal, con lo que el daemon sabe de ella en ese momento.
type Pregunta struct {
	Terminal Info
	// Comando es el proceso en primer plano de la PTY (su nombre, de /proc/<pid>/comm),
	// o, si el líder del grupo no es remoto pero otro miembro sí (un script que lanza
	// ssh), ese miembro; Linea, su línea de comando (puede llevar secretos: quien la use no la registra);
	// Carpeta, su carpeta actual. Vacíos si no se pudieron leer.
	Comando string
	Linea   string
	Carpeta string
}

// Info es la vista pública de una terminal.
type Info struct {
	ID           string    `json:"id"`
	Tarjeta      string    `json:"tarjeta,omitempty"`
	Workspace    string    `json:"workspace,omitempty"`
	Persona      string    `json:"persona,omitempty"`
	Cmd          []string  `json:"cmd"`
	Dir          string    `json:"dir"`
	PID          int       `json:"pid"`
	Inicio       time.Time `json:"inicio"`
	UltimaSalida time.Time `json:"ultima_salida"`
	Clientes     int       `json:"clientes"`
	Viva         bool      `json:"viva"`
	Codigo       int       `json:"codigo"` // válido si !Viva; -1 si murió por señal
	Cols         uint16    `json:"cols"`
	Rows         uint16    `json:"rows"`
	// Estado es lo que el sensor sabe: agente (OSC 7501), proceso en primer plano, título.
	Estado sensor.EstadoTerminal `json:"estado"`
}

// Terminal es un proceso en un PTY.
type Terminal struct {
	opts Opciones
	cmd  *exec.Cmd
	// f es el PTY (xpty): un PTY de Unix en Linux y macOS, un ConPTY en Windows. Lo
	// que depende del sistema (cómo se arranca, cómo se espera, cómo se cierra y qué
	// proceso tiene el primer plano) vive en proceso_*.go.
	f xpty.Pty
	// esperar bloquea hasta que el proceso terminó y devuelve el error de Wait.
	esperar func() error

	mu         sync.Mutex
	anillo     *anillo
	clientes   map[*Cliente]struct{}
	ultima     time.Time
	inicio     time.Time
	viva       bool
	codigo     int
	cols, rows uint16
	hecho      chan struct{}
	avisado    chan struct{} // se cierra cuando alSalir ya volvió (o no había)

	sensor      *sensor.Sensor
	respuestas  chan []byte // lo que el daemon contesta (las consultas 7501 y 7600)
	preguntando atomic.Bool // hay una pregunta de OSC 7600 en curso

	// Segmentación por comando (ver segmentos.go); todo bajo mu.
	comandos   []*Comando
	abierto    *Comando // el comando en curso, si lo hay
	nComandos  int
	entrada    uint64 // cursor donde terminó el último prompt (OSC 133 B)
	hayEntrada bool
	totalLibre uint64 // cursor del último sondeo en que la shell tenía la terminal
	baseTrozo  uint64 // cursor donde empieza el último trozo leído (lo usan las marcas con Pos)
}

// Cliente recibe la salida de una terminal. Salida se cierra cuando el cliente
// se suelta, la terminal termina (Err = ErrTerminada) o se corta por lento.
type Cliente struct {
	Salida <-chan []byte
	ch     chan []byte
	t      *Terminal
	once   sync.Once
	err    error
}

// Err dice por qué se cerró Salida.
func (c *Cliente) Err() error {
	c.t.mu.Lock()
	defer c.t.mu.Unlock()
	return c.err
}

// Soltar desengancha al cliente; la terminal sigue viva.
func (c *Cliente) Soltar() {
	c.t.mu.Lock()
	defer c.t.mu.Unlock()
	c.cerrar(nil)
}

func (c *Cliente) cerrar(err error) { // requiere t.mu
	c.once.Do(func() {
		c.err = err
		delete(c.t.clientes, c)
		close(c.ch)
	})
}

// Escribir manda entrada al proceso.
func (c *Cliente) Escribir(p []byte) error { return c.t.Escribir(p) }

// Redimensionar cambia el tamaño del PTY.
func (c *Cliente) Redimensionar(cols, rows uint16) error { return c.t.Redimensionar(cols, rows) }

func iniciar(o Opciones, alSalir func(Info)) (*Terminal, error) {
	if len(o.Cmd) == 0 {
		return nil, fmt.Errorf("terminal %s sin comando", o.ID)
	}
	if o.Cols == 0 {
		o.Cols, o.Rows = 120, 32
	}
	if o.TamAnillo <= 0 {
		o.TamAnillo = TamAnilloPorDefecto
	}
	// Sin esto, un Dir inexistente llega como "fork/exec <cmd>: no such file or directory".
	if o.Dir != "" {
		if st, err := os.Stat(o.Dir); err != nil || !st.IsDir() {
			return nil, fmt.Errorf("arrancar %s: el directorio %s no existe", o.Cmd[0], o.Dir)
		}
	}
	cmd := exec.Command(o.Cmd[0], o.Cmd[1:]...)
	cmd.Dir = o.Dir
	cmd.Env = conTerminal(o.Env)
	f, esperar, err := lanzar(cmd, o.LineaCmd, o.Cols, o.Rows)
	if err != nil {
		return nil, fmt.Errorf("arrancar %s: %w", o.Cmd[0], err)
	}
	ahora := time.Now()
	t := &Terminal{
		opts: o, cmd: cmd, f: f, esperar: esperar, anillo: nuevoAnillo(o.TamAnillo),
		clientes: map[*Cliente]struct{}{}, inicio: ahora, ultima: ahora,
		viva: true, cols: o.Cols, rows: o.Rows, hecho: make(chan struct{}), avisado: make(chan struct{}),
		sensor: sensor.Nuevo(o.Largo), respuestas: make(chan []byte, colaRespuestas),
	}
	t.sensor.Responder = t.encolarRespuesta
	t.sensor.AlTransicion = t.alTransicion
	if o.AlPreguntar != nil && sensor.SoportaPrimerPlano {
		t.sensor.AlPreguntar = t.preguntar
	}
	go t.leer(alSalir)
	go t.responder()
	if sensor.SoportaPrimerPlano {
		go t.sondearPrimerPlano()
	}
	return t, nil
}

// preguntar atiende la pregunta de OSC 7600 sin frenar el bucle de lectura: averigua
// qué tiene la terminal en primer plano, se lo pasa a opts.AlPreguntar y escribe lo
// que devuelva por la misma vía de las respuestas (que exige el eco apagado). Si ya
// hay una pregunta en curso, esta se descarta: quien pregunta lo hace una vez.
func (t *Terminal) preguntar() {
	if !t.preguntando.CompareAndSwap(false, true) {
		return
	}
	inicio := time.Now()
	go func() {
		defer t.preguntando.Store(false)
		pgid, nombre, ok := primerPlano(t.f, t.cmd.Process.Pid)
		if !ok || nombre == "" {
			return // sin saber qué hay delante no se distingue lo local de lo remoto
		}
		linea := sensor.LineaDeComando(pgid)
		if !sensor.EsRemoto(nombre) {
			// El líder puede ser un envoltorio (un script, «gcloud compute ssh»,
			// «vagrant ssh») que lanza el ssh dentro del mismo grupo en primer plano:
			// si cualquier miembro lo es, la pregunta viene de otra máquina.
			if m, remoto := sensor.RemotoDelGrupo(sensor.MiembrosDelGrupo(pgid)); remoto {
				nombre, linea = m.Nombre, sensor.LineaDeComando(m.PID)
			}
		}
		resp := t.opts.AlPreguntar(Pregunta{
			Terminal: t.Info(), Comando: nombre, Linea: linea, Carpeta: sensor.CarpetaDeProceso(pgid),
		})
		if len(resp) > 0 && time.Since(inicio) <= vigenciaPregunta {
			t.encolarRespuesta(resp)
		}
	}()
}

// encolarRespuesta no bloquea (se llama desde el bucle de lectura): si la cola
// está llena la respuesta se descarta.
func (t *Terminal) encolarRespuesta(b []byte) {
	select {
	case t.respuestas <- b:
	default:
	}
}

// responder escribe al proceso lo que el sensor y el daemon contestan. Va aparte del bucle de
// lectura: escribir en la PTY puede bloquear si el proceso no lee su entrada, y
// mientras tanto nadie estaría leyendo su salida.
func (t *Terminal) responder() {
	for {
		select {
		case b := <-t.respuestas:
			if !t.puedeResponder() {
				continue
			}
			_ = t.Escribir(b)
		case <-t.hecho:
			return
		}
	}
}

// puedeResponder dice si es seguro contestar a un programa de la terminal: solo
// con el eco apagado (un agente pregunta en modo raw). Con el eco encendido la
// respuesta, idéntica a la consulta, volvería a la salida como eco de la línea y
// el sensor la tomaría por una consulta nueva: un bucle sin fin. Si no se sabe
// averiguar (otro SO), no se contesta.
func (t *Terminal) puedeResponder() bool {
	eco, ok := ecoActivo(t.f)
	return ok && !eco
}

// sondearPrimerPlano averigua cada IntervaloPrimerPlano qué proceso tiene la
// terminal. La shell es el líder del grupo base: si el primer plano es otro
// grupo, hay un comando corriendo.
func (t *Terminal) sondearPrimerPlano() {
	base := t.cmd.Process.Pid
	tic := time.NewTicker(IntervaloPrimerPlano)
	defer tic.Stop()
	for {
		select {
		case <-t.hecho:
			return
		case <-tic.C:
			pgid, nombre, ok := primerPlano(t.f, base)
			if ok && pgid == base {
				// Un comando que se detecte después empezó tras este punto del flujo.
				t.mu.Lock()
				t.totalLibre = t.anillo.total
				t.mu.Unlock()
			}
			t.sensor.PrimerPlano(pgid, nombre, base, ok)
			if ok && pgid != base {
				t.nombrarAbierto(sensor.LineaDeComando(pgid))
			}
		}
	}
}

// Estado devuelve lo que el sensor sabe de la terminal.
func (t *Terminal) Estado() sensor.EstadoTerminal { return t.sensor.Estado() }

// SuscribirEstado entrega los cambios de estado (solo el último si no se drena).
// La función devuelta suelta la suscripción.
func (t *Terminal) SuscribirEstado() (<-chan sensor.EstadoTerminal, func()) {
	return t.sensor.Suscribir()
}

func (t *Terminal) leer(alSalir func(Info)) {
	buf := make([]byte, TamLectura)
	for {
		n, err := t.f.Read(buf)
		if n > 0 {
			// Primero al anillo y a los clientes; después el sensor, que solo mira (ESC y
			// BEL) y necesita el trozo ya en el anillo para localizar las marcas de comando.
			t.repartir(buf[:n])
			t.sensor.Alimentar(buf[:n])
		}
		if err != nil {
			break // EIO al cerrar el lado esclavo: el proceso terminó
		}
	}
	codigo := 0
	if err := t.esperar(); err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			codigo = ee.ExitCode()
		} else {
			codigo = -1
		}
	}
	_ = t.f.Close()
	t.sensor.Cerrar()
	t.mu.Lock()
	t.viva, t.codigo = false, codigo
	for c := range t.clientes {
		c.cerrar(ErrTerminada)
	}
	info := t.infoLocked()
	t.mu.Unlock()
	close(t.hecho)
	defer close(t.avisado)
	if alSalir != nil {
		alSalir(info)
	}
}

func (t *Terminal) repartir(p []byte) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.baseTrozo = t.anillo.total
	t.anillo.escribir(p)
	t.ultima = time.Now()
	if len(t.clientes) == 0 {
		return
	}
	frame := append([]byte(nil), p...) // buf se reutiliza en la siguiente lectura
	for c := range t.clientes {
		select {
		case c.ch <- frame:
		default:
			c.cerrar(ErrClienteLento)
		}
	}
}

// Enganchar devuelve un cliente cuya primera entrega es el contenido del anillo
// y después la salida en vivo, sin huecos ni duplicados (se toma bajo el mismo lock).
// Sobre una terminal terminada devuelve el anillo y Salida cerrada con ErrTerminada.
func (t *Terminal) Enganchar() *Cliente {
	t.mu.Lock()
	defer t.mu.Unlock()
	c := &Cliente{ch: make(chan []byte, TamColaCliente+1), t: t}
	c.Salida = c.ch
	if snap := t.anillo.copia(); len(snap) > 0 {
		c.ch <- snap
	}
	if !t.viva {
		c.err = ErrTerminada
		c.once.Do(func() { close(c.ch) })
		return c
	}
	t.clientes[c] = struct{}{}
	return c
}

// Escribir manda bytes al proceso.
func (t *Terminal) Escribir(p []byte) error {
	t.mu.Lock()
	viva := t.viva
	t.mu.Unlock()
	if !viva {
		return ErrTerminada
	}
	_, err := t.f.Write(p)
	return err
}

// Redimensionar cambia el tamaño del PTY (el proceso recibe SIGWINCH).
func (t *Terminal) Redimensionar(cols, rows uint16) error {
	if cols == 0 || rows == 0 {
		return fmt.Errorf("tamaño inválido %dx%d", cols, rows)
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.viva {
		return ErrTerminada
	}
	if err := t.f.Resize(int(cols), int(rows)); err != nil {
		return err
	}
	t.cols, t.rows = cols, rows
	return nil
}

// Info devuelve el estado actual.
func (t *Terminal) Info() Info {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.infoLocked()
}

func (t *Terminal) infoLocked() Info {
	return Info{
		ID: t.opts.ID, Tarjeta: t.opts.Tarjeta, Workspace: t.opts.Workspace, Persona: t.opts.Persona, Cmd: t.opts.Cmd, Dir: t.opts.Dir,
		PID: t.cmd.Process.Pid, Inicio: t.inicio, UltimaSalida: t.ultima,
		Clientes: len(t.clientes), Viva: t.viva, Codigo: t.codigo, Cols: t.cols, Rows: t.rows,
		Estado: t.sensor.Estado(),
	}
}

// Terminar cierra la terminal como se cierra una ventana: en Unix manda SIGHUP al
// grupo de procesos, en Windows cierra la consola; y mata lo que quede si no ha
// salido tras espera.
func (t *Terminal) Terminar(espera time.Duration) {
	cerrarSuave(t.cmd, t.f)
	select {
	case <-t.hecho:
	case <-time.After(espera):
		matarArbol(t.cmd)
		<-t.hecho
	}
}

// Hecho se cierra cuando el proceso ha terminado y se ha recogido.
func (t *Terminal) Hecho() <-chan struct{} { return t.hecho }

// Avisada se cierra cuando, además, el aviso de salida del gestor (alSalir) ya
// terminó. Hecho llega antes: quien debe esperar los efectos del aviso (por
// ejemplo, anotar el fin de la sesión antes de cerrar una base) espera esta.
func (t *Terminal) Avisada() <-chan struct{} { return t.avisado }

// ---- Gestor ----

// Gestor es el registro de terminales del daemon.
type Gestor struct {
	mu         sync.Mutex
	terminales map[string]*Terminal
	alSalir    func(Info)
	// Largo es el umbral de «comando largo» de las terminales nuevas (sensor.largo_s); 0 = por defecto.
	Largo time.Duration
	// AlPreguntar es lo que atiende la pregunta de OSC 7600 de las terminales nuevas
	// (ver Opciones.AlPreguntar); nil = no se contesta.
	AlPreguntar func(Pregunta) []byte

	subsEstado map[chan CambioEstado]struct{}
}

// CambioEstado es un cambio de estado del sensor de una terminal: quién es y
// el estado al que pasó.
type CambioEstado struct {
	Terminal Info
	Estado   sensor.EstadoTerminal
}

// tamColaEstados es cuántos cambios puede tener pendientes un suscriptor de
// SuscribirEstados antes de que se le pierdan los nuevos.
const tamColaEstados = 128

// SuscribirEstados entrega los cambios de estado de todas las terminales (las
// que ya existen y las que se creen después) y la función que suelta la
// suscripción. Quien no lee pierde cambios: no frena a las terminales. El canal
// no se cierra; quien lo usa sale por su propio contexto.
func (g *Gestor) SuscribirEstados() (<-chan CambioEstado, func()) {
	ch := make(chan CambioEstado, tamColaEstados)
	g.mu.Lock()
	if g.subsEstado == nil {
		g.subsEstado = map[chan CambioEstado]struct{}{}
	}
	g.subsEstado[ch] = struct{}{}
	g.mu.Unlock()
	return ch, func() {
		g.mu.Lock()
		delete(g.subsEstado, ch)
		g.mu.Unlock()
	}
}

// reenviarEstados lleva los cambios del sensor de t a los suscriptores del
// gestor hasta que la terminal termina.
func (g *Gestor) reenviarEstados(t *Terminal) {
	cambios, soltar := t.SuscribirEstado()
	defer soltar()
	emitir := func(e sensor.EstadoTerminal) {
		c := CambioEstado{Terminal: t.Info(), Estado: e}
		g.mu.Lock()
		defer g.mu.Unlock()
		for ch := range g.subsEstado {
			select {
			case ch <- c:
			default:
			}
		}
	}
	for {
		select {
		case e := <-cambios:
			emitir(e)
		case <-t.Hecho():
			select { // lo último que dijo el sensor al cerrarse
			case e := <-cambios:
				emitir(e)
			default:
			}
			return
		}
	}
}

// NuevoGestor crea un gestor. alSalir se llama (en otra goroutine) cuando un
// proceso termina; el daemon lo usa para marcar el estado del agente.
func NuevoGestor(alSalir func(Info)) *Gestor {
	return &Gestor{terminales: map[string]*Terminal{}, alSalir: alSalir}
}

// Crear arranca una terminal. Un id de una terminal ya terminada se puede reutilizar.
func (g *Gestor) Crear(o Opciones) (*Terminal, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if t, ok := g.terminales[o.ID]; ok && t.Info().Viva {
		return nil, ErrExiste
	}
	if o.Largo == 0 {
		o.Largo = g.Largo
	}
	if o.AlPreguntar == nil {
		o.AlPreguntar = g.AlPreguntar
	}
	t, err := iniciar(o, g.alSalir)
	if err != nil {
		return nil, err
	}
	g.terminales[o.ID] = t
	go g.reenviarEstados(t)
	return t, nil
}

// Obtener devuelve una terminal por id (viva o terminada, para leer su anillo).
func (g *Gestor) Obtener(id string) (*Terminal, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	t, ok := g.terminales[id]
	if !ok {
		return nil, ErrNoExiste
	}
	return t, nil
}

// Listar devuelve la info de todas las terminales.
func (g *Gestor) Listar() []Info {
	g.mu.Lock()
	ts := make([]*Terminal, 0, len(g.terminales))
	for _, t := range g.terminales {
		ts = append(ts, t)
	}
	g.mu.Unlock()
	out := make([]Info, 0, len(ts))
	for _, t := range ts {
		out = append(out, t.Info())
	}
	return out
}

// Olvidar quita del registro una terminal terminada.
func (g *Gestor) Olvidar(id string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	t, ok := g.terminales[id]
	if !ok {
		return ErrNoExiste
	}
	if t.Info().Viva {
		return fmt.Errorf("la terminal %s sigue viva", id)
	}
	delete(g.terminales, id)
	return nil
}

// TerminarTodas cierra todas las terminales vivas (apagado del daemon) y
// espera a que el aviso de salida de cada una (alSalir) haya terminado, también
// el de las que ya habían muerto y cuyo aviso seguía en curso. Al volver, nadie
// más va a notificar una salida: el llamador puede cerrar lo que ese aviso usa.
//
// Límite: la espera por cada aviso está acotada por esperaAviso. Si un alSalir
// se cuelga más que eso, TerminarTodas vuelve sin esperarlo y ese aviso puede
// seguir tocando lo que el llamador ya cerró (el WaitGroup de segundo plano o la
// memoria). Un alSalir debe terminar pronto y no bloquearse; el tope solo evita
// que un aviso colgado impida apagar el daemon.
func (g *Gestor) TerminarTodas(espera time.Duration) {
	g.mu.Lock()
	ts := make([]*Terminal, 0, len(g.terminales))
	for _, t := range g.terminales {
		ts = append(ts, t)
	}
	g.mu.Unlock()
	var wg sync.WaitGroup
	for _, t := range ts {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if t.Info().Viva {
				t.Terminar(espera)
			}
			select {
			case <-t.avisado:
			case <-time.After(esperaAviso): // un aviso colgado no debe impedir apagar el daemon
			}
		}()
	}
	wg.Wait()
}

var _ io.Writer = (*writerTerminal)(nil)

// writerTerminal adapta una terminal a io.Writer (útil para inyectar texto).
type writerTerminal struct{ t *Terminal }

func (w *writerTerminal) Write(p []byte) (int, error) {
	if err := w.t.Escribir(p); err != nil {
		return 0, err
	}
	return len(p), nil
}

// Writer devuelve un io.Writer hacia la entrada del proceso.
func (t *Terminal) Writer() io.Writer { return &writerTerminal{t: t} }

// conTerminal asegura TERM y COLORTERM: lo que corre en la PTY habla con xterm.js.
// El daemon suele correr bajo systemd, sin TERM, y sin él zsh no sabe mover el
// cursor y duplica lo que se escribe al repintar la línea.
func conTerminal(env []string) []string {
	out := make([]string, 0, len(env)+2)
	term, color := false, false
	for _, kv := range env {
		switch {
		case kv == "TERM=" || kv == "TERM=dumb":
			continue
		case strings.HasPrefix(kv, "TERM="):
			term = true
		case strings.HasPrefix(kv, "COLORTERM="):
			color = true
		}
		out = append(out, kv)
	}
	if !term {
		out = append(out, "TERM=xterm-256color")
	}
	if !color {
		out = append(out, "COLORTERM=truecolor")
	}
	return out
}
