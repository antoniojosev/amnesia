package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/antoniojosev/amnesia/internal/adapters/docker"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/entorno/contratos"
	"github.com/antoniojosev/amnesia/internal/entorno/manifiesto"
	"github.com/antoniojosev/amnesia/internal/entorno/nivel"
	puertosentorno "github.com/antoniojosev/amnesia/internal/entorno/puertos"
	"github.com/antoniojosev/amnesia/internal/entorno/readiness"
	"github.com/antoniojosev/amnesia/internal/workspace"
)

// Errores del ciclo de vida del entorno. La capa HTTP los traduce a códigos.
var (
	// ErrEntornosNoDisponibles: este daemon no está montado para lanzar entornos
	// (sin gestor de puertos, por ejemplo).
	ErrEntornosNoDisponibles = errors.New("este daemon no puede lanzar entornos")
	// ErrEntornoPeticion: la petición no dice qué entorno (repo ambiguo, tarjeta
	// con un id que no sirve de nombre). Es un error de quien pide.
	ErrEntornoPeticion = errors.New("petición de entorno inválida")
	// ErrEntornoSinWorktree: la tarjeta no tiene dónde correr: no se ha trabajado
	// aquí o su worktree es de otro host.
	ErrEntornoSinWorktree = errors.New("la tarjeta no tiene worktree en este host")
	// ErrEntornoSinManifiesto: el manifiesto del repo es de nivel 0 (solo
	// observar): amnesia no sabe cómo arrancar nada.
	ErrEntornoSinManifiesto = errors.New("no hay nada que arrancar")
	// ErrEntornoNoCorre: se pide algo que solo tiene sentido con el entorno en
	// marcha (una acción) y amnesia no lo está supervisando.
	ErrEntornoNoCorre = errors.New("el entorno no está en marcha")
	// ErrEntornoOtroRepo: la tarjeta ya tiene en marcha el entorno de otro repo y
	// se pide el de este: hay que apagar uno antes de arrancar el otro.
	ErrEntornoOtroRepo = errors.New("la tarjeta ya tiene en marcha el entorno de otro repo")
)

// PeticionEntorno identifica el entorno de una tarjeta al arrancarlo.
type PeticionEntorno struct {
	Tablero string
	Tarjeta string
	// Repo es el repo del workspace cuyo entorno se arranca. Vacío: el único de
	// la tarjeta; si tiene varios, hay que decirlo.
	Repo string
	// Esperar bloquea Up hasta que el entorno deja de estar arrancando (listo,
	// caído o no disponible) o se vence el tope.
	Esperar bool
}

// ManifiestosEntorno da el manifiesto con el que se arranca el entorno de un
// repo; lo implementa *manifiesto.Servicio.
type ManifiestosEntorno interface {
	EfectivoEn(workspace, repo, dir string) (manifiesto.Manifiesto, error)
}

// corridaEntorno es lo que los tres niveles (proceso, compose, receta) ofrecen
// por igual: el estado vivo, esperar a que salga de «arrancando» y parar.
type corridaEntorno interface {
	Estado() readiness.Resultado
	Esperar(ctx context.Context) (readiness.Resultado, error)
	Parar(ctx context.Context) error
}

// Entornos es el ciclo de vida de los entornos que amnesia lanza por tarjeta
// (E1.5): arrancar, apagar, destruir y pedir acciones del manifiesto, con el
// estado reflejado en la tarjeta (evento entorno.cambiado) y difundido a quien
// escucha el WebSocket del entorno.
//
// El nivel se elige por el manifiesto efectivo del repo: un comando (proceso),
// un compose o devcontainer (compose) o una receta. El estado vive en la
// corrida de cada nivel; aquí solo se traduce a Entorno y se publica cuando
// cambia.
//
// Seguridad: el programa y los verbos salen siempre del manifiesto, que se
// guarda en el workspace y nunca en el repo; ninguna petición aporta texto a un
// comando (solo elige el nombre de una acción declarada). Los motivos que se
// publican vienen de los niveles, que no citan el log ni los valores del
// entorno. Nada de lo que se publica lleva variables de entorno.
type Entornos struct {
	// Trabajo da workspaces, tarjetas, la hora y el reservador de puertos.
	Trabajo *Trabajo
	// Manifiestos da el manifiesto efectivo de cada repo.
	Manifiestos ManifiestosEntorno
	// Proceso, Compose y Receta arrancan cada nivel. Uno nil deja ese nivel sin
	// soporte en este daemon (el arranque dice cuál falta).
	Proceso *nivel.Proceso
	Compose *nivel.Compose
	Receta  *nivel.Receta
	// Ejecutar y Docker detienen lo que un daemon anterior lanzó y este ya no
	// supervisa (nil = ese caso no se puede resolver y se dice).
	Ejecutar contratos.Ejecutar
	Docker   docker.Motor
	// Git crea el worktree de la base con la que se compara una tarjeta (E3.6).
	// Nil = este daemon no puede levantar bases (comparar lo dice).
	Git ArbolesBase
	// Dir es la carpeta donde amnesia guarda lo que genera por entorno (logs,
	// override de compose): <Dir>/<workspace>/<slug>. Se crea con permisos 0700
	// y es lo único que destroy borra.
	Dir string
	// Sondas sustituye las comprobaciones de red del readiness (pruebas).
	Sondas *readiness.Sondas
	// Tope es lo que se espera a que un entorno esté listo (0 = el de readiness).
	Tope time.Duration
	// Log es el registro (nil = slog.Default()).
	Log *slog.Logger
	// Webhooks activa el receptor de webhooks del inspector (E2.2): lo que amnesia
	// lanza recibe AMNESIA_WEBHOOKS_URL con la dirección base del receptor. Solo
	// debe estar activo si el proxy del daemon lleva el inspector.
	Webhooks bool
	// Errores, si está, da a cada entorno que amnesia lanza su proyecto en la
	// herramienta de errores configurada e inyecta su DSN como SENTRY_DSN. Nil =
	// los entornos arrancan sin él. Un fallo suyo nunca impide el arranque.
	Errores *ErroresEntorno
	// Secretos, si está, da a cada entorno que amnesia lanza las variables del
	// .env del workspace (o las de su comando de cargar), sin pisar las que
	// amnesia fija. Nil = el entorno no recibe secretos.
	Secretos *SecretosEntorno
	// Correo, si está, da a cada entorno que amnesia lanza su atrapa-correos
	// (Mailpit en Docker) cuando la configuración lo pide, e inyecta SMTP_HOST y
	// SMTP_PORT. Nil = los entornos arrancan sin él. Un fallo suyo nunca impide el
	// arranque.
	Correo *CorreoEntorno
	// AlDestruir se llama (si no es nil) cuando destroy borró lo que amnesia
	// guardaba del entorno de una tarjeta: quien guarda copias en memoria de lo
	// borrado (los logs) las suelta.
	AlDestruir func(tablero, tarjeta string)
	// AlApagar se llama (si no es nil) cuando down o destroy terminó bien, haya
	// habido algo que detener o no: quien depende de que el entorno esté en marcha
	// lo retira (la exposición en la red local se cierra con el entorno).
	AlApagar func(tablero, tarjeta string)
	// TopeTests es el tiempo máximo de una corrida de tests (0 = 15 minutos);
	// MaxLogTests, el máximo de bytes de su salida (0 = 64 MB); PasoTests, cada
	// cuánto se mira si terminó (0 = 200 ms). Ver Tests.
	TopeTests   time.Duration
	MaxLogTests int64
	PasoTests   time.Duration

	mu       sync.Mutex
	tests    map[string]bool        // tarjetas con una corrida de tests en marcha
	vistos   map[string]TestsVistos // último resultado de tests de cada tarjeta
	entradas map[string]*entrada
	cerrojos map[string]*sync.Mutex
	subs     map[string]map[*suscriptor]struct{}
	cerrado  bool
}

// entrada es un entorno que este daemon supervisa.
type entrada struct {
	clave            string
	tablero, tarjeta string
	slug, dueño      string
	tipo             string // proceso | compose | receta
	repo             string
	manifiesto       domain.Manifiesto
	acciones         []string
	corrida          corridaEntorno
	puertos          []int            // los que reservó el entorno (proceso y receta; compose los reserva su nivel)
	unidad           contratos.Unidad // nivel proceso: la unidad del ejecutor
	proyecto         string           // nivel compose: el proyecto de Compose
	app              *domain.App
	url              string
	log              string
	estadoDir        string
	creado           time.Time
	base             bool   // es el entorno de la base de comparación, no el de la tarjeta
	baseRef          string // base: la rama o ref de la que sale
	baseCommit       string // base: el commit en el que está
	avisos           []string

	señal  chan struct{}
	cancel context.CancelFunc

	pub       sync.Mutex // serializa la publicación del estado
	ultimo    readiness.Resultado
	publicado bool
	callada   bool // se está apagando: no se publican estados intermedios
	cerrada   bool // ya se apagó: el estado final lo publicó quien apagó
}

type suscriptor struct{ ch chan domain.Entorno }

func (e *Entornos) log() *slog.Logger {
	if e.Log != nil {
		return e.Log
	}
	return slog.Default()
}

func claveEntorno(tablero, tarjeta string) string { return tablero + "/" + tarjeta }

// bloquear serializa el arranque, el apagado y la destrucción de una tarjeta.
func (e *Entornos) bloquear(clave string) func() {
	e.mu.Lock()
	if e.cerrojos == nil {
		e.cerrojos = map[string]*sync.Mutex{}
	}
	l := e.cerrojos[clave]
	if l == nil {
		l = &sync.Mutex{}
		e.cerrojos[clave] = l
	}
	e.mu.Unlock()
	l.Lock()
	return l.Unlock
}

// intentarBloquear toma el cerrojo de la tarjeta solo si está libre. Es para
// quien no debe esperar a un up o un down en curso (el barrido de exposiciones).
func (e *Entornos) intentarBloquear(clave string) (func(), bool) {
	e.mu.Lock()
	if e.cerrojos == nil {
		e.cerrojos = map[string]*sync.Mutex{}
	}
	l := e.cerrojos[clave]
	if l == nil {
		l = &sync.Mutex{}
		e.cerrojos[clave] = l
	}
	e.mu.Unlock()
	if !l.TryLock() {
		return nil, false
	}
	return l.Unlock, true
}

func (e *Entornos) entrada(clave string) *entrada {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.entradas[clave]
}

func (e *Entornos) poner(ent *entrada) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.entradas == nil {
		e.entradas = map[string]*entrada{}
	}
	e.entradas[ent.clave] = ent
}

func (e *Entornos) quitar(ent *entrada) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.entradas[ent.clave] == ent {
		delete(e.entradas, ent.clave)
	}
}

// Cerrar detiene la vigilancia de los entornos y no admite más. No apaga los
// entornos: lo que amnesia lanzó sigue vivo y un daemon nuevo lo reencuentra.
func (e *Entornos) Cerrar() {
	e.mu.Lock()
	e.cerrado = true
	ents := make([]*entrada, 0, len(e.entradas))
	for _, ent := range e.entradas {
		ents = append(ents, ent)
	}
	e.mu.Unlock()
	for _, ent := range ents {
		ent.cancel()
	}
}

func (e *Entornos) abierto() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.cerrado {
		return fmt.Errorf("%w: el daemon se está apagando", ErrEntornosNoDisponibles)
	}
	return nil
}

// ---------------------------------------------------------------- arrancar

// plan es lo que se resuelve de una tarjeta antes de arrancarle el entorno.
type plan struct {
	ws        workspace.Workspace
	tj        domain.Tarjeta
	repo      string
	worktree  string
	slug      string
	dueño     string
	estadoDir string
	m         manifiesto.Manifiesto
	// base: es el entorno de la base con la que se compara la tarjeta (E3.6), no
	// el de la tarjeta. Tiene su propio slug, dueño y carpeta, y no se refleja en
	// la tarjeta: no publica eventos ni lleva errores, correo ni webhooks.
	base       bool
	refBase    string   // base: la rama o ref de la que sale
	commitBase string   // base: el commit en el que está
	avisosBase []string // base: cosas que la persona debe saber (el bootstrap falló…)
}

// clave es la clave de la entrada del entorno: la de la tarjeta, o la de su base.
func (pl plan) clave(tablero string) string {
	if pl.base {
		return claveBase(tablero, pl.tj.ID)
	}
	return claveEntorno(tablero, pl.tj.ID)
}

// etiquetaTarjeta es el valor de la etiqueta amnesia.tarjeta de los contenedores
// del entorno. La base lleva otra, para que sus contenedores no se cuenten entre
// los observados ni en los logs de la tarjeta.
func (pl plan) etiquetaTarjeta() string {
	if pl.base {
		return pl.tj.ID + SufijoBase
	}
	return pl.tj.ID
}

// Up arranca el entorno de la tarjeta según el manifiesto de su repo. Es
// idempotente: con el entorno arrancando o listo no hace nada y devuelve su
// estado. Si cayó o se apagó solo, lo detiene del todo y lo arranca de nuevo.
//
// Devuelve en cuanto el entorno arrancó (estado «arrancando»); con Esperar
// bloquea hasta que sale de ahí. Sin Docker, un entorno compose queda en
// «no_disponible» con su motivo: no es un error.
func (e *Entornos) Up(ctx context.Context, p PeticionEntorno) (domain.Entorno, error) {
	if err := e.abierto(); err != nil {
		return domain.Entorno{}, err
	}
	tj, err := e.Trabajo.Svc.Tarjeta(p.Tablero, p.Tarjeta)
	if err != nil {
		return domain.Entorno{}, err
	}
	clave := claveEntorno(p.Tablero, tj.ID)
	ent, err := e.arrancar(ctx, clave, p, tj)
	if err != nil {
		return domain.Entorno{}, err
	}
	if ent == nil { // quedó en un estado sin corrida (no disponible): ya se publicó
		return e.Trabajo.EntornoTarjeta(ctx, p.Tablero, tj.ID)
	}
	return e.tras(ctx, ent, p)
}

// arrancar es la parte de Up que corre con el cerrojo de la tarjeta: la espera a
// que el entorno esté listo queda fuera, para que un down pueda llegar mientras
// tanto. Devuelve nil sin error si el entorno no llegó a arrancar por una razón
// que es un estado (sin Docker).
func (e *Entornos) arrancar(ctx context.Context, clave string, p PeticionEntorno, tj domain.Tarjeta) (*entrada, error) {
	defer e.bloquear(clave)()
	// La tarjeta que llega se leyó antes del cerrojo: mientras se esperaba,
	// otro down o destroy pudo cambiar su entorno. Lo que se decide aquí
	// (huérfano, plan) se decide con la de ahora.
	tj, err := e.Trabajo.Svc.Tarjeta(p.Tablero, tj.ID)
	if err != nil {
		return nil, err
	}
	ent := e.entrada(clave)
	if ent != nil {
		switch ent.corrida.Estado().Estado {
		case readiness.Arrancando, readiness.Listo:
			if p.Repo != "" && p.Repo != ent.repo {
				return nil, fmt.Errorf("%w: ya corre el de %q; apágalo (down) antes de arrancar el de %q", ErrEntornoOtroRepo, ent.repo, p.Repo)
			}
			return ent, nil
		}
	} else {
		// Lo que un daemon anterior dejó corriendo se detiene antes de arrancar
		// otro: dos entornos de la misma tarjeta se pisarían.
		if ent, err = e.huerfano(ctx, p.Tablero, tj, false); err != nil {
			return nil, err
		}
	}
	if ent != nil {
		// Cayó, se apagó solo o es un huérfano: se detiene del todo (procesos,
		// contenedores, puertos) antes de arrancar de nuevo.
		if err := e.detener(ctx, ent, false); err != nil {
			return nil, err
		}
	}
	pl, err := e.armar(p.Tablero, tj, p.Repo)
	if err != nil {
		return nil, err
	}
	if pl.m.Nivel == manifiesto.NivelObservar {
		return nil, fmt.Errorf("%w: el manifiesto de %q es de nivel 0 (solo observar); declara un comando, un compose o una receta en el manifiesto de entorno", ErrEntornoSinManifiesto, pl.repo)
	}
	ent, err = e.lanzar(ctx, p.Tablero, pl, false)
	if err != nil {
		if r, ok := nivel.EstadoDeError(err); ok {
			// Sin Docker no hay entorno compose, pero eso es un estado, no un fallo.
			e.publicarSinEntrada(p.Tablero, pl, "compose", r)
			return nil, nil
		}
		return nil, err
	}
	return ent, nil
}

// tras espera, si se pidió, a que el entorno salga de «arrancando» y devuelve su estado.
func (e *Entornos) tras(ctx context.Context, ent *entrada, p PeticionEntorno) (domain.Entorno, error) {
	e.sincronizar(ent)
	if p.Esperar {
		tope := e.Tope
		if tope <= 0 {
			tope = readiness.TopeArranque
		}
		wctx, cancel := context.WithTimeout(ctx, tope+30*time.Second)
		_, _ = ent.corrida.Esperar(wctx) // vence con el estado que haya: se devuelve tal cual
		cancel()
		e.sincronizar(ent)
	}
	return e.Trabajo.EntornoTarjeta(ctx, ent.tablero, ent.tarjeta)
}

// armar resuelve workspace, repo, worktree, nombre y manifiesto de la tarjeta.
func (e *Entornos) armar(tablero string, tj domain.Tarjeta, repoPedido string) (plan, error) {
	ws, ok := e.Trabajo.Workspace(tablero)
	if !ok {
		return plan{}, fmt.Errorf("%w: %s", ErrSinWorkspace, tablero)
	}
	if e.Manifiestos == nil {
		return plan{}, fmt.Errorf("%w: sin manifiestos de entorno", ErrEntornosNoDisponibles)
	}
	slug := strings.ToLower(tj.ID)
	if !puertosentorno.SlugValido(slug) {
		return plan{}, fmt.Errorf("%w: el id %q no sirve de nombre de entorno", ErrEntornoPeticion, tj.ID)
	}
	rt, err := repoDeEntorno(tj, repoPedido)
	if err != nil {
		return plan{}, err
	}
	wt, ok := strings.CutPrefix(rt.Worktree, ws.Host+":")
	if !ok || wt == "" {
		return plan{}, fmt.Errorf("%w: el worktree de %q es de otro host; trabaja la tarjeta aquí primero", ErrEntornoSinWorktree, rt.Repo)
	}
	if st, err := os.Stat(wt); err != nil || !st.IsDir() {
		return plan{}, fmt.Errorf("%w: la carpeta del worktree de %q ya no existe; vuelve a trabajar la tarjeta", ErrEntornoSinWorktree, rt.Repo)
	}
	m, err := e.Manifiestos.EfectivoEn(ws.Nombre, rt.Repo, wt)
	if err != nil {
		return plan{}, err
	}
	return plan{
		ws: ws, tj: tj, repo: rt.Repo, worktree: wt, slug: slug, m: m,
		dueño:     puertosentorno.Dueño(ws.Nombre, tj.ID),
		estadoDir: filepath.Join(e.Dir, carpetaSegura(ws.Nombre), slug),
	}, nil
}

// repoDeEntorno elige el repo de la tarjeta cuyo entorno se arranca.
func repoDeEntorno(tj domain.Tarjeta, pedido string) (domain.RepoTrabajo, error) {
	if pedido != "" {
		for _, r := range tj.Repos {
			if r.Repo == pedido {
				return r, nil
			}
		}
		return domain.RepoTrabajo{}, fmt.Errorf("%w: la tarjeta no tiene worktree del repo %q", ErrEntornoSinWorktree, pedido)
	}
	switch len(tj.Repos) {
	case 0:
		return domain.RepoTrabajo{}, fmt.Errorf("%w: trabájala primero (amnesia work) para crear su worktree", ErrEntornoSinWorktree)
	case 1:
		return tj.Repos[0], nil
	}
	if tj.Entorno.Repo != "" {
		for _, r := range tj.Repos {
			if r.Repo == tj.Entorno.Repo {
				return r, nil
			}
		}
	}
	nombres := make([]string, len(tj.Repos))
	for i, r := range tj.Repos {
		nombres[i] = r.Repo
	}
	return domain.RepoTrabajo{}, fmt.Errorf("%w: la tarjeta tiene worktree en %s; indica el repo", ErrEntornoPeticion, strings.Join(nombres, ", "))
}

var carpetaRe = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

// carpetaSegura da un nombre de carpeta a partir de un nombre libre (el del
// workspace): sin separadores ni «..». Si hubo que reescribirlo lleva una
// huella corta para que dos nombres distintos no compartan carpeta.
func carpetaSegura(s string) string {
	l := carpetaRe.ReplaceAllString(s, "_")
	l = strings.Trim(l, ".")
	if l == s && l != "" {
		return l
	}
	h := sha256.Sum256([]byte(s))
	if l == "" {
		l = "ws"
	}
	return l + "-" + hex.EncodeToString(h[:3])
}

// lanzar arranca el nivel que toca. retomar arranca la vigilancia de una receta
// ya arriba (sin up) y no reserva puertos nuevos.
func (e *Entornos) lanzar(ctx context.Context, tablero string, pl plan, retomar bool) (*entrada, error) {
	if err := os.MkdirAll(pl.estadoDir, 0o700); err != nil {
		return nil, fmt.Errorf("carpeta de estado del entorno: %w", err)
	}
	ent := &entrada{
		clave: pl.clave(tablero), tablero: tablero, tarjeta: pl.tj.ID,
		slug: pl.slug, dueño: pl.dueño, repo: pl.repo, estadoDir: pl.estadoDir,
		manifiesto: domain.Manifiesto{Origen: pl.m.Origen, Nivel: pl.m.Nivel},
		creado:     e.Trabajo.ahora(),
		base:       pl.base, baseRef: pl.refBase, baseCommit: pl.commitBase, avisos: pl.avisosBase,
		señal: make(chan struct{}, 1),
	}
	if retomar && !pl.tj.Entorno.Creado.IsZero() {
		ent.creado = pl.tj.Entorno.Creado
	}
	alCambiar := func(readiness.Resultado) {
		select {
		case ent.señal <- struct{}{}:
		default: // ya hay un aviso pendiente: el que lo atienda leerá el estado más reciente
		}
	}
	var err error
	switch pl.m.Nivel {
	case manifiesto.NivelProceso:
		err = e.lanzarProceso(ctx, ent, pl, alCambiar)
	case manifiesto.NivelCompose:
		err = e.lanzarCompose(ctx, ent, pl, alCambiar)
	case manifiesto.NivelReceta:
		err = e.lanzarReceta(ctx, ent, pl, alCambiar, retomar)
	default:
		err = fmt.Errorf("%w: nivel %d", ErrEntornoSinManifiesto, pl.m.Nivel)
	}
	if err != nil {
		return nil, err
	}
	ent.url = e.urlProxy(pl.slug, ent.app)
	if ent.app != nil && e.Trabajo.Puertos != nil {
		// El proxy del daemon: <slug>.localhost. Si no se puede publicar, el entorno
		// sigue valiendo por su puerto directo. Al retomar tras un reinicio los
		// puertos ya no están reservados y el proxy no los alcanza.
		if err := e.Trabajo.Puertos.Publicar(ctx, pl.slug+".localhost", ent.app.Puerto); err != nil {
			nivelLog := slog.LevelWarn
			if retomar {
				nivelLog = slog.LevelDebug
			}
			e.log().Log(ctx, nivelLog, "publicar el entorno en el proxy", "slug", pl.slug, "err", err)
		}
	}
	vctx, cancel := context.WithCancel(context.Background())
	ent.cancel = cancel
	e.poner(ent)
	go e.vigilar(vctx, ent)
	return ent, nil
}

// reservar pide n puertos al reservador del daemon a nombre del dueño.
func (e *Entornos) reservar(ctx context.Context, pl plan, n, preferido int) ([]int, error) {
	if e.Trabajo.Puertos == nil {
		return nil, fmt.Errorf("%w: sin reservador de puertos", ErrEntornosNoDisponibles)
	}
	ps, err := e.Trabajo.Puertos.Reservar(ctx, pl.dueño, n, preferido)
	if err != nil {
		return nil, fmt.Errorf("reservar puertos del entorno: %w", err)
	}
	if len(ps) != n {
		_ = e.Trabajo.Puertos.Liberar(ctx, pl.dueño)
		return nil, fmt.Errorf("reservar puertos del entorno: se pidieron %d y llegaron %d", n, len(ps))
	}
	return ps, nil
}

// conWebhooks añade a env (puede ser nil) la dirección del receptor de webhooks
// del entorno, si está activo y el daemon sabe su puerto.
func (e *Entornos) conWebhooks(slug string, env map[string]string) map[string]string {
	if !e.Webhooks {
		return env
	}
	u := urlWebhooks(e.Trabajo.URLDaemon, slug)
	if u == "" {
		return env
	}
	if env == nil {
		env = map[string]string{}
	}
	env[VariableWebhooks] = u
	return env
}

// conExtras suma a env lo que el entorno de una tarjeta recibe además de lo que
// amnesia fija: el proyecto de errores (SENTRY_DSN), los secretos del workspace y
// el atrapa-correos (SMTP_*). La base de comparación solo recibe los secretos:
// lo demás está atado a la tarjeta y la base no debe tocarlo (otro proyecto de
// errores, otro Mailpit).
func (e *Entornos) conExtras(ctx context.Context, tablero string, pl plan, env map[string]string) map[string]string {
	if pl.base {
		return e.conSecretos(ctx, tablero, pl, env)
	}
	return e.conErrores(ctx, tablero, pl, e.conSecretos(ctx, tablero, pl, e.conCorreo(ctx, tablero, pl, env)))
}

func (e *Entornos) liberar(ctx context.Context, dueño string) {
	if e.Trabajo.Puertos != nil {
		_ = e.Trabajo.Puertos.Liberar(ctx, dueño)
	}
}

func preferidoDe(m manifiesto.Manifiesto) int {
	if m.App != nil {
		return m.App.Puerto
	}
	return 0
}

func urlLocalDe(puerto int) *domain.App {
	return &domain.App{Puerto: puerto, URL: urlLocal(puerto)}
}

func (e *Entornos) lanzarProceso(ctx context.Context, ent *entrada, pl plan, alCambiar func(readiness.Resultado)) error {
	if e.Proceso == nil {
		return fmt.Errorf("%w: sin nivel proceso", ErrEntornosNoDisponibles)
	}
	ps, err := e.reservar(ctx, pl, 1, preferidoDe(pl.m))
	if err != nil {
		return err
	}
	ent.log = filepath.Join(pl.estadoDir, "proceso.log")
	c, err := e.Proceso.Arrancar(ctx, nivel.Pedido{
		Nombre: pl.slug, Dueño: pl.dueño, Raiz: pl.worktree, Manifiesto: pl.m,
		Env: e.conExtras(ctx, ent.tablero, pl, e.conWebhooks(pl.slug, map[string]string{
			// Marca el proceso (y a sus hijos) como del entorno: así se encuentra aunque
			// el daemon se reinicie.
			"AMNESIA_ENV": pl.slug, "AMNESIA_CARD": pl.tj.ID, "AMNESIA_WORKSPACE": pl.ws.Nombre,
			"AMNESIA_WORKTREE": pl.worktree, "AMNESIA_PORT_0": strconv.Itoa(ps[0]),
		})),
		Puerto: ps[0], Log: ent.log, AlCambiar: alCambiar, Sondas: e.Sondas,
	})
	if err != nil {
		e.liberar(ctx, pl.dueño)
		return err
	}
	ent.tipo, ent.corrida, ent.puertos, ent.app = "proceso", c, ps, urlLocalDe(ps[0])
	ent.unidad = c.Unidad
	return nil
}

func (e *Entornos) lanzarCompose(ctx context.Context, ent *entrada, pl plan, alCambiar func(readiness.Resultado)) error {
	if e.Compose == nil {
		return fmt.Errorf("%w: sin nivel compose", ErrEntornosNoDisponibles)
	}
	if e.Trabajo.Puertos == nil {
		return fmt.Errorf("%w: sin reservador de puertos", ErrEntornosNoDisponibles)
	}
	c, err := e.Compose.Arrancar(ctx, nivel.PedidoCompose{
		Workspace: pl.ws.Nombre, Tarjeta: pl.etiquetaTarjeta(), Slug: pl.slug, Dueño: pl.dueño,
		Repo: pl.repo, Raiz: pl.worktree, Manifiesto: pl.m, Puertos: e.Trabajo.Puertos,
		Estado: pl.estadoDir, AlCambiar: alCambiar, Sondas: e.Sondas, Tope: e.Tope,
		Env: e.conExtras(ctx, ent.tablero, pl, e.conWebhooks(pl.slug, nil)),
	})
	if err != nil {
		return err
	}
	ent.tipo, ent.corrida, ent.app, ent.log = "compose", c, c.App, c.Log
	ent.proyecto = c.Proyecto
	for _, p := range c.Puertos {
		ent.puertos = append(ent.puertos, p.Publicado)
	}
	return nil
}

func (e *Entornos) lanzarReceta(ctx context.Context, ent *entrada, pl plan, alCambiar func(readiness.Resultado), retomar bool) error {
	if e.Receta == nil {
		return fmt.Errorf("%w: sin nivel receta", ErrEntornosNoDisponibles)
	}
	n := max(1, len(pl.m.Puertos))
	var ps []int
	if retomar {
		// Lo que ya está arriba ya tiene sus puertos: se vigila con los que se
		// registraron. No se reservan otros (la receta no los recibiría de nuevo).
		ps = slices.Clone(pl.tj.Entorno.PuertosAsignados())
	} else {
		var err error
		if ps, err = e.reservar(ctx, pl, n, preferidoDe(pl.m)); err != nil {
			return err
		}
	}
	ped := nivel.PedidoReceta{
		Workspace: pl.ws.Nombre, Tarjeta: pl.tj.ID, Slug: pl.slug, Dueño: pl.dueño,
		Raiz: pl.worktree, Manifiesto: pl.m, Puertos: ps, Estado: pl.estadoDir,
		AlCambiar: alCambiar, Sondas: e.Sondas, Tope: e.Tope,
	}
	if e.Webhooks {
		ped.Webhooks = urlWebhooks(e.Trabajo.URLDaemon, pl.slug)
	}
	if !retomar { // retomar vigila lo que ya está arriba: no lanza nada con variables nuevas
		ped.Env = e.conExtras(ctx, ent.tablero, pl, nil)
	}
	var c *nivel.CorridaReceta
	var err error
	if retomar {
		c, err = e.Receta.Retomar(ctx, ped)
	} else {
		c, err = e.Receta.Arrancar(ctx, ped)
	}
	if err != nil {
		if !retomar {
			e.liberar(ctx, pl.dueño)
		}
		return err
	}
	ent.tipo, ent.corrida, ent.puertos, ent.log = "receta", c, ps, c.Log
	ent.acciones = c.Acciones()
	ent.app = c.App
	if ent.app == nil && retomar {
		ent.app = pl.tj.Entorno.App
	}
	return nil
}

// urlProxy es la dirección del entorno por el proxy del daemon
// (<slug>.localhost:<puerto del daemon>); sin URL del daemon, o sin app, la
// directa a la app.
func (e *Entornos) urlProxy(slug string, app *domain.App) string {
	if app == nil {
		return ""
	}
	if u, err := url.Parse(e.Trabajo.URLDaemon); err == nil && u.Port() != "" {
		return "http://" + slug + ".localhost:" + u.Port()
	}
	return app.URL
}

// ---------------------------------------------------------------- apagar

// Down apaga el entorno de la tarjeta: detiene lo que amnesia lanzó y suelta
// sus puertos. Los datos (volúmenes) y los archivos del entorno se conservan.
// Es idempotente: sin nada lanzado devuelve el estado tal cual.
func (e *Entornos) Down(ctx context.Context, tablero, tarjeta string) (domain.Entorno, error) {
	return e.apagar(ctx, tablero, tarjeta, false)
}

// Destroy es Down y además borra los datos del entorno (los volúmenes del
// compose) y lo que amnesia guardó de él. Es lo único que borra, y solo lo que
// amnesia creó para ese entorno.
func (e *Entornos) Destroy(ctx context.Context, tablero, tarjeta string) (domain.Entorno, error) {
	return e.apagar(ctx, tablero, tarjeta, true)
}

func (e *Entornos) apagar(ctx context.Context, tablero, tarjeta string, destruir bool) (domain.Entorno, error) {
	// La base de comparación no tiene sentido sin el entorno de la tarjeta: se
	// apaga primero (y, al destruir, antes de que se borre la carpeta donde vive).
	e.apagarBaseCon(ctx, tablero, tarjeta, destruir)
	en, err := e.apagarEntorno(ctx, tablero, tarjeta, destruir)
	if e.AlApagar != nil && tarjetaDesaparecida(err) {
		// La tarjeta ya no existe: lo que dependa de su entorno no puede
		// quedarse abierto esperando a un down que ya no tiene tarjeta. (Con
		// tarjeta, AlApagar corre dentro de apagarEntorno, con el cerrojo.)
		e.AlApagar(tablero, tarjeta)
	}
	return en, err
}

func (e *Entornos) apagarEntorno(ctx context.Context, tablero, tarjeta string, destruir bool) (en domain.Entorno, err error) {
	if err := e.abierto(); err != nil {
		return domain.Entorno{}, err
	}
	tj, err := e.Trabajo.Svc.Tarjeta(tablero, tarjeta)
	if err != nil {
		return domain.Entorno{}, err
	}
	clave := claveEntorno(tablero, tj.ID)
	defer e.bloquear(clave)()
	// La tarjeta se leyó antes del cerrojo: un down o un destroy que llegó antes
	// pudo cambiar su entorno mientras se esperaba. huerfano y sinCorrida deciden
	// con la de ahora.
	if tj, err = e.Trabajo.Svc.Tarjeta(tablero, tj.ID); err != nil {
		return domain.Entorno{}, err
	}
	// AlApagar (lo que depende del entorno, como la exposición en la red local)
	// corre con el cerrojo aún tomado: un Exponer que esperaba el cerrojo no
	// puede abrir una exposición en el hueco entre el down y el cierre y
	// responder 200 con una URL que se cierra al instante. Los defer corren en
	// orden inverso: este va antes de soltar el cerrojo.
	defer func() {
		if err == nil && e.AlApagar != nil {
			e.AlApagar(tablero, tj.ID)
		}
	}()

	ent := e.entrada(clave)
	if ent == nil {
		ent, err = e.huerfano(ctx, tablero, tj, destruir)
		if err != nil {
			return domain.Entorno{}, err
		}
		if ent == nil { // nada que detener: solo queda limpiar lo que dejó apagado
			return e.sinCorrida(ctx, tablero, tj, destruir)
		}
	}
	if err := e.detener(ctx, ent, destruir); err != nil {
		return domain.Entorno{}, err
	}
	ahora := e.Trabajo.ahora()
	var fin domain.Entorno
	if destruir {
		fin = domain.Entorno{Slug: ent.slug, Estado: domain.EntornoVacio, Workspace: puertosentorno.WorkspaceDe(ent.dueño), Repo: ent.repo, UltimaActiv: ahora}
		e.borrarEstado(ent)
		e.alDestruir(tablero, tj.ID)
	} else {
		fin = e.estadoDe(ent, readiness.Resultado{Estado: domain.EntornoApagado})
		fin.ApagadoEn = ahora
		// Apagado no tiene dirección ni puertos: la URL registrada no debe seguir
		// apareciendo como una página del navegador de la tarjeta.
		fin.Lanzados, fin.Acciones, fin.URL, fin.App, fin.Puertos = nil, nil, "", nil, nil
	}
	e.publicar(tablero, tj.ID, fin)
	e.difundir(ent.clave, fin)
	return e.Trabajo.EntornoTarjeta(ctx, tablero, tj.ID)
}

// detener para la corrida, suelta los puertos y deja de vigilar. No publica el
// estado: quien llama sabe qué estado final corresponde. Si parar falla no se
// toca nada más y se puede reintentar.
func (e *Entornos) detener(ctx context.Context, ent *entrada, destruir bool) error {
	// Mientras se apaga no se publican los estados intermedios (el «apagado» que
	// la corrida avisa antes de que se suelten los puertos): quien llama publica
	// el estado final.
	ent.pub.Lock()
	ent.callada = true
	ent.pub.Unlock()
	var err error
	if c, ok := ent.corrida.(*nivel.CorridaCompose); ok && destruir {
		err = c.Destruir(ctx)
	} else {
		err = ent.corrida.Parar(ctx)
	}
	if err != nil {
		ent.pub.Lock()
		ent.callada = false
		ent.pub.Unlock()
		e.sincronizar(ent) // si algo cambió mientras tanto, que se sepa
		return fmt.Errorf("no se pudo apagar el entorno: %w", err)
	}
	ent.pub.Lock()
	ent.cerrada = true
	ent.pub.Unlock()
	ent.cancel()
	e.liberar(ctx, ent.dueño)
	e.quitar(ent)
	return nil
}

func (e *Entornos) alDestruir(tablero, tarjeta string) {
	e.olvidarTests(claveEntorno(tablero, tarjeta))
	if e.AlDestruir != nil {
		e.AlDestruir(tablero, tarjeta)
	}
}

// borrarEstado borra la carpeta de estado del entorno, solo si está dentro de Dir.
func (e *Entornos) borrarEstado(ent *entrada) { e.borrarCarpeta(ent.estadoDir, ent.slug) }

func (e *Entornos) borrarCarpeta(dir, slug string) {
	if dir == "" || e.Dir == "" {
		return
	}
	rel, err := filepath.Rel(e.Dir, dir)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return
	}
	if err := os.RemoveAll(dir); err != nil {
		e.log().Warn("borrar el estado del entorno", "slug", slug, "err", err)
	}
}

// sinCorrida resuelve down y destroy cuando no hay nada que detener: el entorno
// está apagado (down ya quitó su entrada) o no estaba disponible (sin Docker).
// down solo deja el estado en «apagado»; destroy además borra lo que sigue ahí:
// los volúmenes del compose y la carpeta de estado, y termina en «vacio».
// Con el estado vacío, o sin entorno registrado, no hace nada.
func (e *Entornos) sinCorrida(ctx context.Context, tablero string, tj domain.Tarjeta, destruir bool) (domain.Entorno, error) {
	st := tj.Entorno.Estado
	// Un down de lo ya apagado no cambia nada; un destroy todavía tiene qué borrar.
	if st != domain.EntornoNoDisponible && !(destruir && st == domain.EntornoApagado) {
		return e.Trabajo.EntornoTarjeta(ctx, tablero, tj.ID)
	}
	ahora := e.Trabajo.ahora()
	var fin domain.Entorno
	if destruir {
		ws, ok := e.Trabajo.Workspace(tablero)
		if !ok {
			return domain.Entorno{}, fmt.Errorf("%w: %s", ErrSinWorkspace, tablero)
		}
		slug := strings.ToLower(tj.ID)
		if !puertosentorno.SlugValido(slug) { // como armar: no se borra <Dir>/<ws>/<slug> con un nombre que no lo es
			return domain.Entorno{}, fmt.Errorf("%w: el id %q no sirve de nombre de entorno", ErrEntornoPeticion, tj.ID)
		}
		if tj.Entorno.Tipo == "compose" {
			if err := e.bajarProyecto(ctx, ws.Nombre, slug, st == domain.EntornoNoDisponible, true); err != nil {
				return domain.Entorno{}, err
			}
		}
		e.borrarCarpeta(filepath.Join(e.Dir, carpetaSegura(ws.Nombre), slug), slug)
		e.alDestruir(tablero, tj.ID)
		fin = domain.Entorno{Slug: slug, Estado: domain.EntornoVacio, Workspace: ws.Nombre, Repo: tj.Entorno.Repo, UltimaActiv: ahora}
	} else {
		// no_disponible: no había nada levantado, solo se limpia el estado.
		fin = tj.Entorno
		fin.Estado, fin.Motivo, fin.ApagadoEn, fin.UltimaActiv = domain.EntornoApagado, "", ahora, ahora
	}
	e.publicar(tablero, tj.ID, fin)
	e.difundir(claveEntorno(tablero, tj.ID), fin)
	return e.Trabajo.EntornoTarjeta(ctx, tablero, tj.ID)
}

// bajarProyecto baja los contenedores de un proyecto compose por su nombre (no
// hace falta el worktree ni los archivos: Compose encuentra lo suyo por
// etiquetas). Con volumenes borra además sus volúmenes (los datos): solo al
// destruir. Con tolerante, la falta de Docker no es un error: el entorno no
// llegó a levantarse porque Docker no estaba.
func (e *Entornos) bajarProyecto(ctx context.Context, workspace, slug string, tolerante, volumenes bool) error {
	if e.Docker == nil {
		if tolerante {
			return nil
		}
		return fmt.Errorf("%w: sin Docker", ErrEntornosNoDisponibles)
	}
	if tolerante {
		if err := e.Docker.Disponible(ctx); err != nil {
			return nil
		}
	}
	if err := e.Docker.Down(ctx, docker.Orden{Proyecto: nivel.NombreProyecto(workspace, slug)}, volumenes); err != nil {
		if !volumenes {
			return fmt.Errorf("no se pudo bajar el entorno: %w", err)
		}
		return fmt.Errorf("no se pudo destruir el entorno: %w", err)
	}
	return nil
}

// huerfano resuelve un entorno que la tarjeta registra como en marcha pero que
// este daemon no supervisa (el daemon se reinició). Una receta se vuelve a
// vigilar para que su propio down lo apague; un proceso o un compose se detienen
// por su dueño o su proyecto. Devuelve la entrada ya vigilada (receta) o nil si
// no había nada que detener. Si el huérfano no es de una receta lo detiene aquí
// mismo y devuelve una entrada con una corrida ya apagada, para que quien llama
// publique el estado final igual que con una receta.
func (e *Entornos) huerfano(ctx context.Context, tablero string, tj domain.Tarjeta, destruir bool) (*entrada, error) {
	st := tj.Entorno.Estado
	// Apagado, vacío o no disponible (sin Docker) no tienen nada levantado: de lo
	// que dejaron se encarga sinCorrida.
	if tj.Entorno.Tipo == "" || st == "" || st == domain.EntornoVacio || st == domain.EntornoApagado || st == domain.EntornoNoDisponible {
		return nil, nil
	}
	pl, err := e.armar(tablero, tj, tj.Entorno.Repo)
	if err != nil {
		return nil, err
	}
	switch tj.Entorno.Tipo {
	case "receta":
		return e.lanzar(ctx, tablero, pl, true)
	case "proceso":
		if e.Ejecutar == nil {
			return nil, fmt.Errorf("%w: sin ejecutor de procesos", ErrEntornosNoDisponibles)
		}
		if err := e.Ejecutar.PararDueño(ctx, pl.dueño); err != nil {
			return nil, fmt.Errorf("no se pudo apagar el entorno: %w", err)
		}
	case "compose":
		if e.Docker == nil {
			return nil, fmt.Errorf("%w: sin Docker", ErrEntornosNoDisponibles)
		}
		o := docker.Orden{Dir: pl.worktree, Proyecto: nivel.NombreProyecto(pl.ws.Nombre, pl.slug)}
		if err := e.Docker.Down(ctx, o, destruir); err != nil {
			return nil, fmt.Errorf("no se pudo apagar el entorno: %w", err)
		}
	default:
		return nil, nil
	}
	e.liberar(ctx, pl.dueño)
	// Ya está detenido: se publica el estado final como si lo hubiera hecho una corrida.
	ent := &entrada{
		clave: claveEntorno(tablero, tj.ID), tablero: tablero, tarjeta: tj.ID, slug: pl.slug, dueño: pl.dueño,
		tipo: tj.Entorno.Tipo, repo: pl.repo, estadoDir: pl.estadoDir, creado: tj.Entorno.Creado,
		manifiesto: domain.Manifiesto{Origen: pl.m.Origen, Nivel: pl.m.Nivel},
		corrida:    yaApagada{}, cancel: func() {},
	}
	return ent, nil
}

// yaApagada es la corrida de un huérfano que ya se detuvo por su dueño.
type yaApagada struct{}

func (yaApagada) Estado() readiness.Resultado {
	return readiness.Resultado{Estado: domain.EntornoApagado}
}
func (yaApagada) Esperar(context.Context) (readiness.Resultado, error) {
	return yaApagada{}.Estado(), nil
}
func (yaApagada) Parar(context.Context) error { return nil }

// ---------------------------------------------------------------- acciones

// Accion ejecuta una acción del manifiesto en el entorno de la tarjeta. El
// nombre solo elige entre las que el manifiesto declara: un nombre que no está
// es un error de quien pide (manifiesto.ErrInvalido) y nunca se vuelve parte
// de un comando. Solo las recetas tienen acciones.
func (e *Entornos) Accion(ctx context.Context, tablero, tarjeta, nombre string) (domain.Entorno, error) {
	if err := e.abierto(); err != nil {
		return domain.Entorno{}, err
	}
	tj, err := e.Trabajo.Svc.Tarjeta(tablero, tarjeta)
	if err != nil {
		return domain.Entorno{}, err
	}
	clave := claveEntorno(tablero, tj.ID)
	ent := e.entrada(clave)
	if ent == nil {
		// El daemon se reinició con una receta en marcha: se vuelve a vigilar.
		if tj.Entorno.Tipo == "receta" && domain.EstadoEnMarcha(tj.Entorno.Estado) {
			func() {
				defer e.bloquear(clave)()
				if ent = e.entrada(clave); ent == nil {
					var pl plan
					if pl, err = e.armar(tablero, tj, tj.Entorno.Repo); err == nil {
						ent, err = e.lanzar(ctx, tablero, pl, true)
					}
				}
			}()
			if err != nil {
				return domain.Entorno{}, err
			}
		}
		if ent == nil {
			return domain.Entorno{}, fmt.Errorf("%w: arráncalo primero con up", ErrEntornoNoCorre)
		}
	}
	rc, ok := ent.corrida.(*nivel.CorridaReceta)
	if !ok {
		return domain.Entorno{}, fmt.Errorf("%w: acciones: este entorno es de nivel %s y solo las recetas tienen acciones", manifiesto.ErrInvalido, ent.tipo)
	}
	if err := rc.Accion(ctx, nombre); err != nil {
		return domain.Entorno{}, err
	}
	return e.Trabajo.EntornoTarjeta(ctx, tablero, tj.ID)
}

// ---------------------------------------------------------------- estado

// vigilar publica el estado de la entrada cada vez que su corrida avisa de un
// cambio, hasta que se cancela.
func (e *Entornos) vigilar(ctx context.Context, ent *entrada) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-ent.señal:
			e.sincronizar(ent)
		}
	}
}

// sincronizar lee el estado vivo de la corrida y, si cambió desde lo último
// publicado, lo publica en el hub (evento entorno.cambiado) y lo difunde. Leer
// el estado aquí y no en el aviso hace que siempre se publique el más reciente.
func (e *Entornos) sincronizar(ent *entrada) {
	ent.pub.Lock()
	defer ent.pub.Unlock()
	if ent.cerrada || ent.callada {
		return
	}
	r := ent.corrida.Estado()
	if ent.publicado && r == ent.ultimo {
		return
	}
	ent.ultimo, ent.publicado = r, true
	if ent.base {
		return // la base no es el entorno de la tarjeta: su estado no se publica en ella
	}
	en := e.estadoDe(ent, r)
	e.publicar(ent.tablero, ent.tarjeta, en)
	e.difundir(ent.clave, en)
}

// estadoDe arma el Entorno de una entrada con el estado dado. No observa
// procesos: Observados y Avisos son de la consulta en vivo.
func (e *Entornos) estadoDe(ent *entrada, r readiness.Resultado) domain.Entorno {
	en := domain.Entorno{
		Tipo: ent.tipo, Slug: ent.slug, URL: ent.url, Estado: r.Estado, Motivo: r.Motivo,
		Workspace: puertosentorno.WorkspaceDe(ent.dueño), Repo: ent.repo,
		Acciones: slices.Clone(ent.acciones), App: ent.app, Manifiesto: &ent.manifiesto,
		Creado: ent.creado, UltimaActiv: e.Trabajo.ahora(),
	}
	if len(ent.puertos) > 0 {
		en.Puertos = &domain.PuertosEntorno{Asignados: slices.Clone(ent.puertos)}
	}
	if r.Estado != domain.EntornoApagado {
		en.Lanzados = []domain.Lanzado{ent.lanzado()}
	}
	return en
}

// lanzado describe lo que amnesia arrancó. De una receta no se conocen los
// procesos (los deja vivos ella): se ven en los observados del entorno.
func (ent *entrada) lanzado() domain.Lanzado {
	l := domain.Lanzado{Nombre: ent.slug, Tipo: ent.tipo, Log: ent.log, Puertos: slices.Clone(ent.puertos)}
	switch ent.tipo {
	case "proceso":
		l.Unidad, l.PIDs = ent.unidad.ID, slices.Clone(ent.unidad.PIDs)
	case "compose":
		l.Unidad = ent.proyecto
	}
	return l
}

// superponer completa el entorno registrado de la tarjeta con el estado vivo de
// la entrada que este daemon supervisa, si la hay. Es lo que lee la consulta del
// entorno: el estado de la corrida es más reciente que el último evento.
func (e *Entornos) superponer(tablero, tarjeta string, reg domain.Entorno) domain.Entorno {
	ent := e.entrada(claveEntorno(tablero, tarjeta))
	if ent == nil {
		return reg
	}
	en := e.estadoDe(ent, ent.corrida.Estado())
	en.Workspace, en.Repo = cmpOr(en.Workspace, reg.Workspace), cmpOr(en.Repo, reg.Repo)
	return en
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func (e *Entornos) publicar(tablero, tarjeta string, en domain.Entorno) {
	en.Observados, en.Avisos = nil, nil // efímeros: solo los llena la consulta en vivo
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := e.Trabajo.Svc.publicar(ctx, tablero, domain.EvEntornoCambiado, tarjeta, sistema(), domain.PayloadEntorno{Entorno: en}); err != nil {
		e.log().Warn("publicar el estado del entorno", "tablero", tablero, "tarjeta", tarjeta, "err", err)
	}
}

// publicarSinEntrada registra un estado de un entorno que no llegó a arrancar
// (sin Docker, por ejemplo): no hay corrida que lo lleve.
func (e *Entornos) publicarSinEntrada(tablero string, pl plan, tipo string, r readiness.Resultado) {
	en := domain.Entorno{
		Tipo: tipo, Slug: pl.slug, Estado: r.Estado, Motivo: r.Motivo, Workspace: pl.ws.Nombre, Repo: pl.repo,
		Manifiesto: &domain.Manifiesto{Origen: pl.m.Origen, Nivel: pl.m.Nivel}, UltimaActiv: e.Trabajo.ahora(),
	}
	e.publicar(tablero, pl.tj.ID, en)
	e.difundir(claveEntorno(tablero, pl.tj.ID), en)
}

// ---------------------------------------------------------------- difusión

// Suscribir entrega cada cambio de estado del entorno de la tarjeta, en orden.
// El canal tiene un búfer corto: si quien lo lee se atrasa se descartan los
// cambios más viejos (lo que importa es el último). cancelar libera la
// suscripción y cierra el canal.
func (e *Entornos) Suscribir(tablero, tarjeta string) (<-chan domain.Entorno, func()) {
	s := &suscriptor{ch: make(chan domain.Entorno, 8)}
	clave := claveEntorno(tablero, tarjeta)
	e.mu.Lock()
	if e.subs == nil {
		e.subs = map[string]map[*suscriptor]struct{}{}
	}
	if e.subs[clave] == nil {
		e.subs[clave] = map[*suscriptor]struct{}{}
	}
	e.subs[clave][s] = struct{}{}
	e.mu.Unlock()
	return s.ch, func() {
		e.mu.Lock()
		defer e.mu.Unlock()
		if _, ok := e.subs[clave][s]; ok {
			delete(e.subs[clave], s)
			close(s.ch)
		}
	}
}

// Seguir es Suscribir con el estado completo de partida: se suscribe primero y
// lee después, así ningún cambio cae entre lo uno y lo otro. snapshot es la
// misma respuesta de EntornoTarjeta (con los observados); cambios trae solo el
// estado de lo que amnesia lanza, sin observar. cancelar debe llamarse siempre.
func (e *Entornos) Seguir(ctx context.Context, tablero, tarjeta string) (snapshot domain.Entorno, cambios <-chan domain.Entorno, cancelar func(), err error) {
	tj, err := e.Trabajo.Svc.Tarjeta(tablero, tarjeta)
	if err != nil {
		return domain.Entorno{}, nil, nil, err
	}
	cambios, cancelar = e.Suscribir(tablero, tj.ID)
	snapshot, err = e.Trabajo.EntornoTarjeta(ctx, tablero, tj.ID)
	if err != nil {
		cancelar()
		return domain.Entorno{}, nil, nil, err
	}
	return snapshot, cambios, cancelar, nil
}

func (e *Entornos) difundir(clave string, en domain.Entorno) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for s := range e.subs[clave] {
		for {
			select {
			case s.ch <- en:
			default:
				select { // lleno: se descarta el más viejo y se reintenta
				case <-s.ch:
					continue
				default:
				}
			}
			break
		}
	}
}

// ---------------------------------------------------------------- reinicio

// Reconciliar pone al día las tarjetas cuyo entorno se registró como en marcha
// antes de que el daemon se reiniciara: una receta se vuelve a vigilar (su
// status dice cómo está de verdad); lo demás deja de estar supervisado y se
// registra como observado, con el motivo, y lo que siga corriendo aparece en
// los observados. Sin esto la tarjeta diría «listo» de algo que ya nadie mira.
// Un fallo se registra y no impide arrancar.
func (e *Entornos) Reconciliar(ctx context.Context) {
	for _, ws := range e.Trabajo.Workspaces() {
		if ws.Tablero.ID == "" {
			continue
		}
		tjs, err := e.Trabajo.Svc.Tarjetas(ws.Tablero.ID)
		if err != nil {
			continue
		}
		for _, tj := range tjs {
			if !domain.EstadoEnMarcha(tj.Entorno.Estado) || e.entrada(claveEntorno(ws.Tablero.ID, tj.ID)) != nil {
				continue
			}
			e.reconciliar(ctx, ws.Tablero.ID, tj)
		}
	}
}

func (e *Entornos) reconciliar(ctx context.Context, tablero string, tj domain.Tarjeta) {
	defer e.bloquear(claveEntorno(tablero, tj.ID))()
	if tj.Entorno.Tipo == "receta" {
		pl, err := e.armar(tablero, tj, tj.Entorno.Repo)
		if err == nil {
			var ent *entrada
			if ent, err = e.lanzar(ctx, tablero, pl, true); err == nil {
				e.sincronizar(ent)
				return
			}
		}
		e.log().Warn("retomar la receta del entorno", "tablero", tablero, "tarjeta", tj.ID, "err", err)
	}
	en := tj.Entorno
	en.Estado = domain.EntornoObservado
	en.Motivo = "El daemon se reinició y amnesia dejó de supervisar este entorno. Lo que siga corriendo aparece en los observados; apágalo con down."
	en.Lanzados, en.Acciones, en.UltimaActiv = nil, nil, e.Trabajo.ahora()
	e.publicar(tablero, tj.ID, en)
}

// enMarcha dice si este daemon supervisa el entorno de la clave y está
// arrancando o listo (lo que up no relanza).
func (e *Entornos) enMarcha(clave string) bool {
	ent := e.entrada(clave)
	if ent == nil {
		return false
	}
	switch ent.corrida.Estado().Estado {
	case readiness.Arrancando, readiness.Listo:
		return true
	}
	return false
}
