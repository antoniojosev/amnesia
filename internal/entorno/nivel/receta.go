package nivel

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/antoniojosev/amnesia/internal/archivos"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/entorno/contratos"
	"github.com/antoniojosev/amnesia/internal/entorno/descubrir"
	"github.com/antoniojosev/amnesia/internal/entorno/manifiesto"
	"github.com/antoniojosev/amnesia/internal/entorno/readiness"
	"github.com/antoniojosev/amnesia/internal/integraciones"
	"github.com/antoniojosev/amnesia/internal/workspace"
)

// Nivel receta (E1.4): el entorno de un repo que no se deja describir con un
// comando ni con un compose y trae su propio script (la receta del manifiesto).
//
// La receta es un programa ejecutable al que amnesia llama con un verbo:
//
//	<receta> up       levanta el entorno y vuelve cuando terminó (código 0 = arrancó)
//	<receta> down     lo apaga (código 0 = apagó)
//	<receta> status   dice cómo está; ver abajo
//	<receta> logs     imprime los logs del entorno por la salida estándar
//	<receta> <verbo>  una acción del manifiesto (acciones: { "Recargar datos": seed })
//
// status responde con el código de salida (0 = está arriba, otro = no) y, si
// quiere, con una primera línea que empieza por una de estas palabras: listo,
// arrancando, caido o apagado, seguida de una frase para la persona («caido:
// falta postgres»). Sin palabra, el código decide. Esa frase se muestra tal
// cual (sin los valores de los secretos del entorno), así que no debe llevar
// secretos.
//
// up, down y las acciones escriben en el log del entorno; status y logs se
// leen por su salida estándar. Cada verbo corre con un tope de tiempo y, si
// vence, se mata su grupo de procesos.
//
// Lo que la receta deja vivo después de up (demonios, contenedores) no cuelga
// de amnesia: se adopta por su entorno (AMNESIA_ENV=<slug>, que heredan sus
// hijos aunque se separen con setsid) o por su carpeta de trabajo dentro del
// worktree (Adoptados). amnesia no los mata: apagarlos es cosa de down.
//
// Seguridad: el programa y los verbos salen siempre del manifiesto, que se
// guarda en el workspace y nunca en el repo; el cuerpo de una petición solo
// elige el nombre de una acción declarada, jamás aporta texto al comando. No se
// pasa por un shell. El proceso recibe el entorno mínimo del workspace más lo
// que pide el Pedido, nunca el entorno completo del daemon.

// Ritmo y topes. Variables para que las pruebas no esperen segundos.
var (
	// Vigilancia: rápida mientras arranca y más lenta una vez listo.
	intervaloRecetaArranque = 500 * time.Millisecond
	intervaloRecetaListo    = 3 * time.Second

	// graciaStatus es lo que se tolera que status diga «no está arriba» justo
	// después de up, antes de darlo por caído: algunas recetas registran sus
	// servicios un instante después de volver.
	graciaStatus = 5 * time.Second

	// esperaSalida es lo que se espera, tras terminar un verbo, a que se cierre
	// su salida: un demonio que la heredó no retiene a quien espera.
	esperaSalida = time.Second

	topeUp      = 10 * time.Minute
	topeDown    = 3 * time.Minute
	topeAccion  = 10 * time.Minute
	topeStatus  = 20 * time.Second
	topeLogsVer = 20 * time.Second
)

const (
	nombreLogReceta = "receta.log"
	// maxSalidaVerbo acota lo que se lee de la salida de status y de logs (se
	// conserva el final).
	maxSalidaVerbo = 256 << 10
	// maxMotivoStatus acota la frase que status dice a la persona.
	maxMotivoStatus = 200
	// minSecreto es el largo mínimo de un valor de Env para ocultarlo de lo que
	// se cita: uno más corto taparía texto cualquiera.
	minSecreto = 8
)

// prefijoAmnesia es el de las variables de entorno que solo amnesia fija.
const prefijoAmnesia = "AMNESIA_"

// Los verbos fijos de la receta.
const (
	verboUp     = "up"
	verboDown   = "down"
	verboStatus = "status"
	verboLogs   = "logs"
)

var (
	// ErrNivelReceta lo devuelve Arrancar cuando el manifiesto no es de nivel 3.
	ErrNivelReceta = errors.New("el manifiesto no es de nivel receta")

	// ErrAccionDesconocida: el nombre no es una acción del manifiesto. Envuelve
	// manifiesto.ErrInvalido, así que es un error de quien pide (400), no del servidor.
	ErrAccionDesconocida = fmt.Errorf("%w: acción desconocida", manifiesto.ErrInvalido)

	// ErrAccionFallo: la acción corrió y terminó con error.
	ErrAccionFallo = errors.New("la acción falló")

	// ErrRecetaApagada: el entorno ya se apagó y no admite acciones.
	ErrRecetaApagada = errors.New("el entorno está apagado")
)

var slugRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,99}$`)

// PedidoReceta es lo que hace falta para arrancar un entorno de nivel receta.
type PedidoReceta struct {
	Workspace string
	// Tarjeta es el id de la tarjeta (AMNESIA_CARD y etiqueta de contenedores).
	Tarjeta string
	// Slug es el nombre del entorno (nub-144): lo marca AMNESIA_ENV en todo
	// lo que lanza la receta y por él se adopta lo que deje vivo.
	Slug string
	// Dueño es quien lo pide: amnesia/<workspace>/<tarjeta>.
	Dueño string
	// Raiz es la carpeta del repo (el worktree de la tarjeta).
	Raiz string
	// Manifiesto es el efectivo del repo; debe ser de nivel receta.
	Manifiesto manifiesto.Manifiesto
	// Env es el entorno extra de la receta (variables de la tarjeta, secretos ya
	// cargados). Nunca se loguea ni se cita. Las variables AMNESIA_* que fija
	// amnesia mandan sobre las suyas.
	Env map[string]string
	// Puertos son los puertos de loopback que quien llama reservó para el
	// entorno. La receta los recibe como AMNESIA_PORT_0..N; el primero es el de
	// la app: se pasa también como PORT y se sondea. Sin puertos reservados se
	// sondea el App.Puerto del manifiesto, si lo hay.
	Puertos []int
	// URL es la dirección de la app (AMNESIA_URL); vacía = http://localhost:<puerto>.
	URL string
	// Webhooks es la dirección base del receptor de webhooks del inspector; la
	// receta la recibe como AMNESIA_WEBHOOKS_URL. Vacía = no se pasa.
	Webhooks string
	// Estado es la carpeta donde amnesia guarda el log del entorno (se crea con
	// permisos 0700). Obligatoria si no hay Log.
	Estado string
	// Log es el archivo del log ("" = Estado/receta.log).
	Log string
	// AlCambiar se llama en cada cambio de estado, como en el nivel proceso.
	AlCambiar func(readiness.Resultado)
	// Sondas sustituye las comprobaciones de red (pruebas).
	Sondas *readiness.Sondas
	// Tope es lo que se espera a que esté listo una vez levantado (0 = el de readiness).
	Tope time.Duration
}

// Receta arranca entornos de nivel receta.
type Receta struct {
	// Descubrir observa lo que la receta deja vivo; nil = no se adopta nada.
	Descubrir contratos.Descubrir
	// Entorno arma el entorno del proceso a partir del extra. Nil = el mínimo del
	// workspace (workspace.EntornoMinimo): el daemon puede sustituirlo por
	// workspace.EntornoProceso con la identidad del workspace del dueño.
	Entorno func(extra map[string]string) []string
}

// NuevaReceta crea el nivel receta. d puede ser nil.
func NuevaReceta(d contratos.Descubrir) *Receta { return &Receta{Descubrir: d} }

// Arrancar ejecuta `<receta> up` en segundo plano y vigila el entorno con
// `status`. Devuelve en cuanto la receta se resolvió y el log está listo: el
// estado es Arrancando y cambia solo (Esperar bloquea hasta que deje de
// serlo). La vigilancia no depende de ctx, que suele ser el de una petición ya
// terminada: dura hasta que el entorno cae por un fallo de up o de readiness,
// o hasta que se llama a Parar.
func (r *Receta) Arrancar(ctx context.Context, ped PedidoReceta) (*CorridaReceta, error) {
	return r.iniciar(ctx, ped, true)
}

// Retomar es Arrancar sin `up`: vigila un entorno que ya está arriba (por
// ejemplo tras reiniciar el daemon). Si status dice que no hay nada, el estado
// queda apagado y no se vigila.
func (r *Receta) Retomar(ctx context.Context, ped PedidoReceta) (*CorridaReceta, error) {
	return r.iniciar(ctx, ped, false)
}

func (r *Receta) iniciar(ctx context.Context, ped PedidoReceta, subir bool) (*CorridaReceta, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m := ped.Manifiesto
	if m.Nivel != manifiesto.NivelReceta {
		return nil, ErrNivelReceta
	}
	if err := m.Validar(); err != nil {
		return nil, err
	}
	if !slugRe.MatchString(ped.Slug) {
		return nil, fmt.Errorf("%w: el nombre del entorno no es válido", manifiesto.ErrInvalido)
	}
	if ped.Raiz == "" {
		return nil, errors.New("nivel receta: falta la carpeta del repo")
	}
	ruta, err := resolverReceta(ped.Raiz, m.Receta)
	if err != nil {
		return nil, err
	}
	dir, err := carpeta(ped.Raiz, m.Dir)
	if err != nil {
		return nil, err
	}
	log := ped.Log
	if log == "" {
		if ped.Estado == "" {
			return nil, errors.New("nivel receta: falta la carpeta de estado o el log")
		}
		log = filepath.Join(ped.Estado, nombreLogReceta)
	}
	if err := os.MkdirAll(filepath.Dir(log), 0o700); err != nil {
		return nil, fmt.Errorf("carpeta del log del entorno: %w", err)
	}
	for _, p := range ped.Puertos {
		if p < 1 || p > 65535 {
			return nil, fmt.Errorf("nivel receta: %d no es un puerto", p)
		}
	}

	cfg := readiness.Config{Tope: ped.Tope}
	if len(ped.Puertos) > 0 {
		cfg.Puerto = ped.Puertos[0]
	}
	if a := m.App; a != nil {
		if cfg.Puerto == 0 {
			cfg.Puerto = a.Puerto
		}
		cfg.Salud, cfg.ListoLog, cfg.Falla = a.Listo, a.ListoLog, a.Falla
	}
	if err := readiness.ValidarConfig(cfg); err != nil {
		return nil, fmt.Errorf("%w: %w", manifiesto.ErrInvalido, err)
	}
	sondas := readiness.SondasReales
	if ped.Sondas != nil {
		sondas = *ped.Sondas
	}

	acciones := make(map[string][]string, len(m.Acciones))
	for nombre, v := range m.Acciones {
		args, err := integraciones.Dividir(v)
		if err != nil {
			return nil, fmt.Errorf("%w: acciones: la acción %q: %w", manifiesto.ErrInvalido, nombre, err)
		}
		if len(args) == 0 {
			return nil, fmt.Errorf("%w: acciones: la acción %q está vacía", manifiesto.ErrInvalido, nombre)
		}
		acciones[nombre] = args
	}

	c := &CorridaReceta{
		seguimiento: nuevoSeguimiento(ped.AlCambiar),
		Nombre:      ped.Slug,
		Log:         log,
		ruta:        ruta, dir: dir, raiz: ped.Raiz,
		tarjeta: ped.Tarjeta, workspace: ped.Workspace, dueño: ped.Dueño,
		puertos: slices.Clone(ped.Puertos), url: ped.URL, webhooks: ped.Webhooks,
		env: maps.Clone(ped.Env), base: r.Entorno,
		acciones: acciones, cfg: cfg, sondas: sondas,
		descubrir: r.Descubrir,
		fin:       make(chan struct{}),
		op:        make(chan struct{}, 1),
	}
	if c.base == nil {
		c.base = workspace.EntornoMinimo
	}
	if cfg.Puerto > 0 {
		c.App = &domain.App{Puerto: cfg.Puerto, URL: c.urlApp()}
	}
	vctx, cancel := context.WithCancel(context.Background())
	c.cancel = cancel
	go c.vigilar(vctx, subir)
	return c, nil
}

// resolverReceta da la ruta absoluta del programa. Una ruta relativa es del repo
// y no puede salir de él (ni por «..» ni por enlaces simbólicos); una absoluta o
// «~/» vive fuera del repo, como las recetas del workspace. Debe existir y ser
// ejecutable.
func resolverReceta(raiz, receta string) (string, error) {
	var ruta string
	switch {
	case strings.HasPrefix(receta, "~/"):
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("%w: receta: no se pudo resolver «~»", manifiesto.ErrInvalido)
		}
		ruta = filepath.Join(home, filepath.FromSlash(receta[2:]))
	case filepath.IsAbs(receta) || strings.HasPrefix(receta, "/"):
		ruta = filepath.Clean(receta)
	default:
		abs, _, err := archivos.Raiz{Dir: raiz, Tipo: archivos.TipoRepo, SoloLectura: true}.RutaSegura(filepath.ToSlash(receta))
		if err != nil {
			return "", fmt.Errorf("%w: receta: %w", manifiesto.ErrInvalido, err)
		}
		ruta = abs
	}
	fi, err := os.Stat(ruta)
	switch {
	case err != nil:
		return "", fmt.Errorf("%w: receta: no existe o no se puede leer", manifiesto.ErrInvalido)
	case !fi.Mode().IsRegular():
		return "", fmt.Errorf("%w: receta: no es un archivo", manifiesto.ErrInvalido)
	case runtime.GOOS != "windows" && fi.Mode().Perm()&0o111 == 0:
		return "", fmt.Errorf("%w: receta: no es ejecutable (chmod +x)", manifiesto.ErrInvalido)
	}
	return ruta, nil
}

// CorridaReceta es un entorno de nivel receta en marcha.
type CorridaReceta struct {
	// El estado vivo: Estado, Esperar y el aviso de cada cambio.
	*seguimiento

	// Nombre es el slug del entorno.
	Nombre string
	// Log es el archivo donde van la salida de up, down y las acciones.
	Log string
	// App es el puerto principal (nil si no se conoce).
	App *domain.App

	ruta, dir, raiz           string
	tarjeta, workspace, dueño string
	puertos                   []int
	url                       string
	webhooks                  string
	env                       map[string]string
	base                      func(map[string]string) []string
	acciones                  map[string][]string
	cfg                       readiness.Config
	sondas                    readiness.Sondas
	descubrir                 contratos.Descubrir
	cancel                    context.CancelFunc
	fin                       chan struct{} // se cierra cuando termina la vigilancia
	op                        chan struct{} // semáforo (capacidad 1): serializa las acciones y Parar
	apagada                   bool          // solo se toca con op tomado
	desdeUp                   time.Time
	listoAlgunaVez            bool // solo la goroutine de vigilancia lo toca
}

func (c *CorridaReceta) urlApp() string {
	if c.url != "" {
		return c.url
	}
	if len(c.puertos) > 0 {
		return "http://localhost:" + strconv.Itoa(c.puertos[0])
	}
	return ""
}

// Acciones devuelve los nombres de las acciones del manifiesto, ordenados.
func (c *CorridaReceta) Acciones() []string {
	out := make([]string, 0, len(c.acciones))
	for n := range c.acciones {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// Accion ejecuta una acción del manifiesto: `<receta> <verbo>` con el verbo que
// el manifiesto asocia al nombre. Un nombre que el manifiesto no declara es
// ErrAccionDesconocida (envuelve manifiesto.ErrInvalido, un 400): el nombre solo
// elige, nunca se vuelve parte del comando. Si la acción termina con error,
// devuelve ErrAccionFallo; el detalle está en el log, no en el error.
func (c *CorridaReceta) Accion(ctx context.Context, nombre string) error {
	args, ok := c.acciones[nombre]
	if !ok {
		return fmt.Errorf("%w: %q no está en el manifiesto", ErrAccionDesconocida, citar(nombre))
	}
	if err := c.tomar(ctx); err != nil {
		return err
	}
	defer c.soltar()
	// Con op tomado, Parar no puede estar apagando ni haber apagado a medias:
	// o la acción corre entera antes de down, o no corre.
	if c.apagada {
		return ErrRecetaApagada
	}
	cod, err := c.correrALog(ctx, topeAccion, args)
	switch {
	case err != nil:
		return fmt.Errorf("%w: %q: %w", ErrAccionFallo, citar(nombre), err)
	case cod != 0:
		return fmt.Errorf("%w: %q terminó con código %d (el detalle está en el log del entorno)", ErrAccionFallo, citar(nombre), cod)
	}
	return nil
}

// tomar espera el turno para una acción o para Parar: nunca corren a la vez.
// Esperar el turno respeta ctx.
func (c *CorridaReceta) tomar(ctx context.Context) error {
	select {
	case c.op <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *CorridaReceta) soltar() { <-c.op }

// Parar detiene la vigilancia, mata el `up` si seguía corriendo y ejecuta
// `<receta> down`. Espera a que termine la acción en curso, si la hay: down no
// corre a la vez que una acción, y las que lleguen después reciben
// ErrRecetaApagada. Es idempotente una vez apagado; si down falla no se da por
// parado y se puede reintentar.
func (c *CorridaReceta) Parar(ctx context.Context) error {
	if err := c.tomar(ctx); err != nil {
		return err
	}
	defer c.soltar()
	if c.apagada {
		return nil
	}
	c.cancel()
	<-c.fin
	cod, err := c.correrALog(ctx, topeDown, []string{verboDown})
	switch {
	case err != nil:
		return fmt.Errorf("la receta no pudo apagar el entorno: %w", err)
	case cod != 0:
		return fmt.Errorf("la receta terminó down con código %d (el detalle está en el log del entorno)", cod)
	}
	c.apagada = true
	c.cambiar(readiness.Resultado{Estado: domain.EntornoApagado})
	return nil
}

// Logs ejecuta `<receta> logs` y devuelve lo que imprime (el final, hasta
// 256 KB), sin los valores de los secretos del entorno.
func (c *CorridaReceta) Logs(ctx context.Context) (string, error) {
	cod, salida, err := c.correr(ctx, topeLogsVer, []string{verboLogs}, true)
	if err != nil {
		return "", fmt.Errorf("la receta no pudo dar los logs: %w", err)
	}
	if cod != 0 {
		return "", fmt.Errorf("la receta terminó logs con código %d", cod)
	}
	return c.ocultar(string(salida)), nil
}

// Adoptados devuelve lo que la receta dejó vivo y es de este entorno: los
// procesos con AMNESIA_ENV=<slug> en su entorno o con su carpeta de trabajo
// dentro del worktree, y los contenedores etiquetados con la tarjeta. Sin
// descubrimiento configurado no hay nada que adoptar.
func (c *CorridaReceta) Adoptados(ctx context.Context) (contratos.Observacion, error) {
	if c.descubrir == nil {
		return contratos.Observacion{Avisos: []string{"Este daemon no tiene descubrimiento de procesos configurado."}}, nil
	}
	b := contratos.Busqueda{
		Excluir: []int{os.Getpid()}, Entorno: c.Nombre, Workspace: c.workspace, Etiqueta: c.tarjeta,
		Worktrees: []string{c.raiz}, Dueño: c.dueño,
	}
	if o, ok := c.descubrir.(contratos.Observador); ok {
		return o.Observar(ctx, b)
	}
	ms, err := c.descubrir.Miembros(ctx, b)
	return contratos.Observacion{Miembros: ms}, err
}

// Lanzado describe la receta como miembro lanzado del entorno, con los procesos
// y puertos que se le adoptaron.
func (c *CorridaReceta) Lanzado(ctx context.Context) (domain.Lanzado, error) {
	l := domain.Lanzado{Nombre: c.Nombre, Tipo: "receta", Log: c.Log}
	o, err := c.Adoptados(ctx)
	for _, m := range o.Miembros {
		if m.PID > 0 {
			l.PIDs = append(l.PIDs, m.PID)
		}
		for _, p := range m.Puertos {
			if !slices.Contains(l.Puertos, p) {
				l.Puertos = append(l.Puertos, p)
			}
		}
	}
	slices.Sort(l.PIDs)
	slices.Sort(l.Puertos)
	return l, err
}

// entornoVerbo arma el entorno del proceso: la base, lo que pidió el Pedido y,
// encima de todo, las AMNESIA_* que amnesia fija (AMNESIA_ENV es lo que
// permite adoptar lo que la receta deje vivo).
func (c *CorridaReceta) entornoVerbo() []string {
	extra := make(map[string]string, len(c.env)+8)
	for k, v := range c.env {
		// Las AMNESIA_* son de amnesia, las ponga o no en este momento: ni
		// AMNESIA_ENV (la marca de adopción), ni AMNESIA_URL, ni los
		// AMNESIA_PORT_N que no se reservaron se pueden fijar desde el pedido.
		if !strings.HasPrefix(strings.ToUpper(k), prefijoAmnesia) {
			extra[k] = v
		}
	}
	extra["AMNESIA_WORKSPACE"] = c.workspace
	extra["AMNESIA_CARD"] = c.tarjeta
	extra[descubrir.VariableEntorno] = c.Nombre
	extra["AMNESIA_WORKTREE"] = c.raiz
	if u := c.urlApp(); u != "" {
		extra["AMNESIA_URL"] = u
	}
	if c.webhooks != "" {
		extra["AMNESIA_WEBHOOKS_URL"] = c.webhooks
	}
	for i, p := range c.puertos {
		extra["AMNESIA_PORT_"+strconv.Itoa(i)] = strconv.Itoa(p)
	}
	if len(c.puertos) > 0 {
		if _, hay := c.env["PORT"]; !hay {
			extra["PORT"] = strconv.Itoa(c.puertos[0])
		}
	}
	return c.base(extra)
}

// correr ejecuta la receta con los argumentos y espera a que termine, con tope
// de tiempo; al vencer o cancelarse, mata el grupo de procesos del verbo. Si
// capturar, devuelve el final de su salida estándar (hasta maxSalidaVerbo); si
// no, la deja en el log del entorno. Un error es no haber podido ejecutarla o
// haberse pasado del tiempo; que termine con código distinto de 0 no lo es.
// El código es -1 si la mató una señal.
func (c *CorridaReceta) correr(ctx context.Context, tope time.Duration, args []string, capturar bool) (int, []byte, error) {
	ctx, cancel := context.WithTimeout(ctx, tope)
	defer cancel()
	cmd := exec.CommandContext(ctx, c.ruta, args...)
	cmd.Dir = c.dir
	cmd.Env = c.entornoVerbo()
	aislar(cmd)
	cmd.WaitDelay = esperaSalida // un demonio que hereda la salida no retiene a quien espera

	var cola *colaBytes
	if capturar {
		cola = &colaBytes{max: maxSalidaVerbo}
		cmd.Stdout = cola
		cmd.Stderr = io.Discard
	} else {
		f, err := os.OpenFile(c.Log, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			return 0, nil, fmt.Errorf("no se pudo abrir el log del entorno: %w", err)
		}
		defer f.Close()
		fmt.Fprintf(f, "--- amnesia: %s (%s) ---\n", strings.Join(args, " "), time.Now().Format(time.RFC3339))
		cmd.Stdout, cmd.Stderr = f, f
	}
	err := cmd.Run()
	var salida []byte
	if cola != nil {
		salida = cola.bytes()
	}
	var ee *exec.ExitError
	switch {
	case err == nil:
		return 0, salida, nil
	case ctx.Err() != nil:
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return 0, salida, fmt.Errorf("se pasó del tiempo (%s)", tope.Round(time.Second))
		}
		return 0, salida, ctx.Err()
	case errors.Is(err, exec.ErrWaitDelay) && cmd.ProcessState != nil:
		// El verbo terminó pero dejó un hijo con la salida abierta (un demonio
		// que heredó stdout): lo que cuenta es su código, no el aviso de os/exec.
		return cmd.ProcessState.ExitCode(), salida, nil
	case errors.As(err, &ee):
		return ee.ExitCode(), salida, nil
	default:
		// No arrancó. El error de os/exec cita la ruta de la receta, no secretos.
		return 0, salida, fmt.Errorf("no se pudo ejecutar la receta: %w", err)
	}
}

// correrALog es correr con la salida en el log del entorno.
func (c *CorridaReceta) correrALog(ctx context.Context, tope time.Duration, args []string) (int, error) {
	cod, _, err := c.correr(ctx, tope, args, false)
	return cod, err
}

// colaBytes guarda el final de lo que se le escribe, hasta max bytes.
type colaBytes struct {
	max int
	b   []byte
}

func (q *colaBytes) Write(p []byte) (int, error) {
	n := len(p)
	if len(p) >= q.max {
		q.b = append(q.b[:0], p[len(p)-q.max:]...)
		return n, nil
	}
	if over := len(q.b) + len(p) - q.max; over > 0 {
		q.b = q.b[over:]
	}
	q.b = append(q.b, p...)
	return n, nil
}

func (q *colaBytes) bytes() []byte { return q.b }

// lectura es lo que dijo status.
type lectura struct {
	vivo       bool
	arrancando bool
	apagado    bool
	motivo     string
}

// consultar ejecuta `status` y lo interpreta (ver la documentación del nivel).
func (c *CorridaReceta) consultar(ctx context.Context) (lectura, error) {
	cod, salida, err := c.correr(ctx, topeStatus, []string{verboStatus}, true)
	if err != nil {
		return lectura{}, err
	}
	return c.leerStatus(cod, string(salida)), nil
}

func (c *CorridaReceta) leerStatus(cod int, salida string) lectura {
	linea := ""
	for _, l := range strings.Split(salida, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			linea = l
			break
		}
	}
	palabra, resto := "", ""
	if i := strings.IndexFunc(linea, func(r rune) bool { return unicode.IsSpace(r) || r == ':' || r == ',' }); i >= 0 {
		palabra, resto = strings.ToLower(linea[:i]), strings.Trim(linea[i:], " \t:,-")
	} else {
		palabra = strings.ToLower(linea)
	}
	switch palabra {
	case "listo", "arrancando", "caido", "caído", "apagado":
	default:
		palabra, resto = "", "" // texto libre: manda el código
	}
	if palabra != "caido" && palabra != "caído" && palabra != "apagado" {
		resto = "" // la frase solo acompaña a una caída o a un apagado
	}
	frase := acotar(c.ocultar(limpiar(resto)), maxMotivoStatus)

	l := lectura{vivo: cod == 0}
	switch {
	case palabra == "apagado":
		l.vivo, l.apagado = false, true
	case palabra == "caido" || palabra == "caído":
		l.vivo = false
	case palabra == "arrancando" && cod == 0:
		l.arrancando = true
	}
	if !l.vivo {
		switch {
		case frase != "":
			l.motivo = frase
		case l.apagado:
			l.motivo = "la receta dice que no hay nada arriba"
		case cod != 0:
			l.motivo = fmt.Sprintf("la receta dice que no está arriba (status terminó con código %d)", cod)
		default:
			l.motivo = "la receta dice que cayó"
		}
	}
	return l
}

// limpiar deja el texto en una línea sin caracteres de control.
func limpiar(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '\t' {
			return ' '
		}
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
}

// citar deja un nombre que llegó en una petición listo para ir en un error.
func citar(s string) string { return acotar(limpiar(s), 80) }

// acotar recorta s a n caracteres.
func acotar(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

// ocultar tapa en el texto los valores de los secretos del entorno.
func (c *CorridaReceta) ocultar(s string) string {
	for _, v := range c.env {
		if len(v) >= minSecreto {
			s = strings.ReplaceAll(s, v, "***")
		}
	}
	return s
}

// vigilar levanta el entorno (si subir) y lo vigila con status hasta que cae
// por un fallo de up o de readiness, o se llama a Parar. Que status diga «no
// está arriba» después de haber estado listo no termina la vigilancia: el
// estado pasa a caído (o apagado) y vuelve solo si la receta se recupera.
func (c *CorridaReceta) vigilar(ctx context.Context, subir bool) {
	defer close(c.fin)
	desde := tamañoArchivo(c.Log)
	if subir {
		cod, err := c.correrALog(ctx, topeUp, []string{verboUp})
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			c.cambiar(readiness.Resultado{Estado: readiness.Caido, Motivo: "la receta no pudo ejecutar up: " + c.ocultar(err.Error())})
			return
		}
		if cod != 0 {
			c.cambiar(readiness.Resultado{Estado: readiness.Caido, Motivo: motivoUpReceta(c.Log, desde, cod, c.cfg.Falla)})
			return
		}
		// La gracia de status cuenta desde que up terminó, no desde que empezó:
		// un up lento (un `docker compose up` real) no la gasta.
		c.desdeUp = time.Now()
	}
	vig, err := readiness.NuevoVigilante(c.cfg, c.sondas)
	if err != nil { // la configuración ya se validó al arrancar
		c.cambiar(readiness.Resultado{Estado: readiness.Caido, Motivo: "configuración de readiness inválida"})
		return
	}
	inicio := time.Now() // desde cuándo se espera que esté listo (arrancando)
	enCaida := false     // status dijo que no hay nada arriba
	fallos := 0
	primera := true
	intervalo := intervaloRecetaArranque
	for {
		if !primera {
			select {
			case <-ctx.Done():
				return
			case <-time.After(intervalo):
			}
		}
		l, err := c.consultar(ctx)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			// Un status que no corre o no contesta a tiempo no es una respuesta:
			// se salta la vuelta y solo se cae tras varias seguidas. El error no
			// se cita en el motivo.
			fallos++
			if fallos >= maxFallosEstado {
				c.cambiar(vig.Abandonar("no se pudo comprobar el estado de la receta (status no responde)"))
				return
			}
			primera = false
			continue
		}
		fallos = 0

		if !l.vivo {
			switch {
			case primera && !subir:
				// Retomar y no hay nada: no se vigila.
				c.cambiar(readiness.Resultado{Estado: domain.EntornoApagado, Motivo: l.motivo})
				return
			case !c.listoAlgunaVez && !enCaida && time.Since(c.desdeUp) < graciaStatus && subir:
				// Recién vuelta de up: se le da un instante a status.
			case l.apagado:
				c.cambiar(readiness.Resultado{Estado: domain.EntornoApagado, Motivo: l.motivo})
				enCaida = true
			default:
				c.cambiar(readiness.Resultado{Estado: readiness.Caido, Motivo: l.motivo})
				enCaida = true
			}
			primera = false
			if enCaida {
				intervalo = intervaloRecetaListo
			}
			continue
		}
		if enCaida {
			// Se recuperó: se vuelve a esperar a que esté listo.
			if vig, err = readiness.NuevoVigilante(c.cfg, c.sondas); err != nil {
				c.cambiar(readiness.Resultado{Estado: readiness.Caido, Motivo: "configuración de readiness inválida"})
				return
			}
			enCaida, inicio = false, time.Now()
			desde = tamañoArchivo(c.Log)
			intervalo = intervaloRecetaArranque
			c.cambiar(readiness.Resultado{Estado: readiness.Arrancando})
		}
		primera = false

		if l.arrancando {
			// La receta dice que aún no termina: no se decide por gracia ni por
			// señales, pero tampoco se espera para siempre.
			tope := c.cfg.Tope
			if tope <= 0 {
				tope = readiness.TopeArranque
			}
			if time.Since(inicio) > tope {
				c.cambiar(vig.Abandonar("no estuvo listo en " + tope.Round(time.Second).String()))
				return
			}
			continue
		}
		texto, n := c.leerLogDesde(desde)
		desde += n
		res := vig.Paso(ctx, readiness.Observacion{Vivo: true, Log: texto})
		c.cambiar(res)
		if vig.Terminal() {
			return
		}
		if res.Estado == readiness.Listo {
			c.listoAlgunaVez = true
			intervalo = intervaloRecetaListo
		}
	}
}

// leerLogDesde lee el log del entorno desde el desplazamiento, con tope por
// paso. Devuelve el texto y los bytes leídos.
func (c *CorridaReceta) leerLogDesde(desde int64) (string, int64) {
	f, err := os.Open(c.Log)
	if err != nil {
		return "", 0
	}
	defer f.Close()
	if fi, err := f.Stat(); err != nil || fi.Size() < desde { // se truncó
		return "", 0
	}
	if _, err := f.Seek(desde, io.SeekStart); err != nil {
		return "", 0
	}
	var b bytes.Buffer
	_, _ = io.Copy(&b, io.LimitReader(f, maxLecturaLog))
	return b.String(), int64(b.Len())
}

// motivoUpReceta explica por qué falló up: el código y, si el log de este up
// coincide con un patrón de fallo conocido, cuál (sin citar la línea).
func motivoUpReceta(log string, desde int64, cod int, falla string) string {
	base := fmt.Sprintf("la receta falló en up (código %d)", cod)
	if m := motivoDeLog(colaDeArchivo(log, desde, colaLogUp), falla); m != "" {
		return base + ": " + m
	}
	return base + " (el detalle está en el log del entorno)"
}
