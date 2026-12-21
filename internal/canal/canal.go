package canal

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/antoniojosev/amnesia/internal/adapters/memstore"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/hub"
	"github.com/antoniojosev/amnesia/internal/pty"
)

// Errores del canal.
var (
	ErrSesionDesconocida = errors.New("el canal no sigue esa sesión")
	ErrSinMemoria        = errors.New("este daemon no tiene memoria: el canal no puede guardar avisos")
	ErrAlcanceInvalido   = errors.New("alcance de sesión inválido")
	ErrCerrado           = errors.New("el canal está cerrado")
)

// Eventos es la parte del hub que usa el canal.
type Eventos interface {
	Suscribir(ctx context.Context, tablero string, cursor uint64) (*hub.Suscripcion, error)
	Tablero(id string) (domain.Tablero, uint64, error)
	Tarjeta(tablero, id string) (domain.Tarjeta, error)
}

// Estados entrega los cambios de estado de las terminales (el sensor).
type Estados interface {
	SuscribirEstados() (<-chan pty.CambioEstado, func())
}

// Alcance es lo que una sesión sigue: de dónde le llegan avisos.
type Alcance struct {
	// Sesion es el id con que se guardan sus avisos: el de la sesión del agente o,
	// en un agente abierto a mano, el de su terminal.
	Sesion    string
	Workspace string
	// Tablero y Tarjeta: los eventos de esa tarjeta y los cambios de su entorno.
	Tablero string
	Tarjeta string
	// Hilo: lo que otras sesiones anotan en ese hilo. Terminal es la terminal de la
	// sesión: sus propios cambios no son aviso para ella.
	Hilo     string
	Terminal string
	// HiloActual, si no es nil, da el hilo de ahora: una sesión puede cambiar de
	// hilo mientras corre.
	HiloActual func() string
	// Trabajando dice si el agente está trabajando ahora (nil = no se sabe): un
	// entorno que cae mientras trabaja es un aviso de prioridad alta.
	Trabajando func() bool
}

// mismoQue dice si b sigue lo mismo que a a efectos de lo pendiente: el
// workspace, el tablero y la tarjeta. El hilo y la terminal no cuentan: una sesión
// cambia de hilo mientras corre (HiloActual lo refleja) y eso no vuelve ajeno lo
// que ya tenía pendiente de su tarjeta, su entorno o el sensor.
func (a Alcance) mismoQue(b Alcance) bool {
	return a.Sesion == b.Sesion && a.Workspace == b.Workspace && a.Tablero == b.Tablero &&
		a.Tarjeta == b.Tarjeta
}

func (a Alcance) hiloAhora() string {
	if a.HiloActual != nil {
		return a.HiloActual()
	}
	return a.Hilo
}

func (a Alcance) trabajando() bool { return a.Trabajando != nil && a.Trabajando() }

// Canal es el servicio de avisos del daemon. Es seguro para uso concurrente.
type Canal struct {
	// Memoria guarda los avisos en la base del workspace de cada sesión.
	Memoria *memstore.Almacenes
	// Hub da los eventos de las tarjetas (nil = sin eventos de tablero).
	Hub Eventos
	// Terminales da el sensor (nil = sin avisos de otras terminales). WorkspaceDe
	// dice a qué workspace pertenece una terminal ("" = a ninguno).
	Terminales  Estados
	WorkspaceDe func(pty.Info) string
	// Presupuesto de las entregas (ver Presupuesto); los ceros son los de por defecto.
	Presupuesto Presupuesto
	// Reloj da la hora actual (nil = time.Now).
	Reloj func() time.Time
	Log   *slog.Logger // nil = slog.Default()

	inicio sync.Once
	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	mu       sync.Mutex // subs, visto
	subs     map[string]*suscriptor
	terminal map[string]sensorVisto // último estado visto de cada terminal

	muAvisos sync.Mutex // serializa leer-fusionar-guardar y entregar

	// muAltas guarda los que esperan un aviso alta (ver inmediato.go). Es un cerrojo
	// aparte de mu: se toma con muAvisos ya tomado (registrar) y el orden mu ->
	// muAvisos no admite tomar mu ahí.
	muAltas sync.Mutex
	altas   map[string]map[chan struct{}]struct{}
}

func (c *Canal) ahora() time.Time {
	if c.Reloj != nil {
		return c.Reloj()
	}
	return time.Now()
}

func (c *Canal) log() *slog.Logger {
	if c.Log != nil {
		return c.Log
	}
	return slog.Default()
}

// arrancar crea el contexto del canal y, si hay sensor, empieza a escucharlo.
func (c *Canal) arrancar() {
	c.inicio.Do(func() {
		c.ctx, c.cancel = context.WithCancel(context.Background())
		c.subs = map[string]*suscriptor{}
		c.terminal = map[string]sensorVisto{}
		if c.Terminales != nil && c.WorkspaceDe != nil {
			cambios, soltar := c.Terminales.SuscribirEstados()
			c.wg.Add(1)
			go func() {
				defer c.wg.Done()
				defer soltar()
				c.escucharSensor(c.ctx, cambios)
			}()
		}
	})
}

// Cerrar deja de escuchar y espera a que terminen las goroutines del canal. Debe
// llamarse antes de cerrar la memoria.
func (c *Canal) Cerrar() {
	c.arrancar()
	c.cancel()
	c.wg.Wait()
}

// Alta empieza a seguir una sesión: desde ahora recibe los avisos de su tarjeta,
// su entorno, su hilo y las terminales de su workspace. Repetirla con el mismo
// alcance no hace nada (solo actualiza lo que la sesión sabe de sí misma); con
// otro, reemplaza lo que seguía.
func (c *Canal) Alta(a Alcance) error {
	if strings.TrimSpace(a.Sesion) == "" || strings.TrimSpace(a.Workspace) == "" {
		return fmt.Errorf("%w: hacen falta la sesión y el workspace", ErrAlcanceInvalido)
	}
	if a.Tarjeta != "" && a.Tablero == "" {
		return fmt.Errorf("%w: la tarjeta %s no dice su tablero", ErrAlcanceInvalido, a.Tarjeta)
	}
	if c.Memoria == nil {
		return ErrSinMemoria
	}
	c.arrancar()
	if c.ctx.Err() != nil {
		return ErrCerrado
	}
	c.mu.Lock()
	if s, ok := c.subs[a.Sesion]; ok && s.alcance.mismoQue(a) {
		s.alcance = a // las funciones pueden ser nuevas y el hilo, otro
		c.mu.Unlock()
		return nil
	}
	c.mu.Unlock()

	mem, err := c.Memoria.De(a.Workspace)
	if err != nil {
		return err
	}
	_, _ = mem.PurgarAvisos(context.Background(), c.ahora().Add(-7*24*time.Hour)) // limpieza oportunista

	ctx, cancel := context.WithCancel(c.ctx)
	s := &suscriptor{c: c, alcance: a, cancelar: cancel}
	var desde uint64
	escuchaHub := a.Tarjeta != "" && c.Hub != nil
	if escuchaHub {
		// El estado del entorno con el que empieza es el de ahora: solo sus cambios son novedad.
		if tj, err := c.Hub.Tarjeta(a.Tablero, a.Tarjeta); err == nil {
			s.entorno, s.columna = tj.Entorno.Estado, tj.Estado
		}
		_, desde, err = c.Hub.Tablero(a.Tablero)
		if err != nil {
			cancel()
			return fmt.Errorf("seguir el tablero %s: %w", a.Tablero, err)
		}
		s.visto.Store(desde)
	}

	// Se decide bajo el cerrojo y con lo que haya ahora: otra Alta de la misma sesión
	// (el hook y la herramienta MCP, o dos hooks) pudo insertar su suscriptor mientras
	// se preparaba este. Así nunca hay dos escuchando el hub: el huérfano registraría
	// cada evento dos veces. El orden de cerrojos es siempre mu -> muAvisos.
	c.mu.Lock()
	defer c.mu.Unlock()
	previo, hay := c.subs[a.Sesion]
	if hay && previo.alcance.mismoQue(a) {
		previo.alcance = a
		cancel()
		return nil
	}
	if hay {
		previo.cancelar()
		c.descartarPendientes(previo.alcance) // lo de la tarjeta anterior ya no es de esta sesión
	}
	c.subs[a.Sesion] = s
	if escuchaHub {
		c.wg.Add(1)
		go func() {
			defer c.wg.Done()
			s.escucharHub(ctx, desde)
		}()
	}
	return nil
}

// Baja deja de seguir una sesión y descarta lo que le quedaba pendiente: ya no
// hay nadie a quien avisar.
func (c *Canal) Baja(sesion string) {
	c.arrancar()
	c.mu.Lock()
	s, ok := c.subs[sesion]
	delete(c.subs, sesion)
	c.mu.Unlock()
	if !ok {
		return
	}
	s.cancelar()
	c.descartarPendientes(s.alcance)
}

func (c *Canal) descartarPendientes(a Alcance) {
	c.muAvisos.Lock()
	defer c.muAvisos.Unlock()
	mem, err := c.Memoria.De(a.Workspace)
	if err != nil {
		return
	}
	ctx := context.Background()
	ps, err := mem.AvisosPendientes(ctx, a.Sesion)
	if err != nil || len(ps) == 0 {
		return
	}
	ids := make([]string, len(ps))
	for i, p := range ps {
		ids[i] = p.ID
	}
	_, _ = mem.DescartarAvisos(ctx, a.Sesion, ids)
}

// Alcance devuelve lo que sigue una sesión (ok=false si el canal no la sigue).
func (c *Canal) Alcance(sesion string) (Alcance, bool) {
	c.arrancar()
	c.mu.Lock()
	defer c.mu.Unlock()
	s, ok := c.subs[sesion]
	if !ok {
		return Alcance{}, false
	}
	return s.alcance, true
}

// Sesiones lista los ids que el canal sigue, ordenados.
func (c *Canal) Sesiones() []string {
	c.arrancar()
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]string, 0, len(c.subs))
	for id := range c.subs {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

// Opciones de una consulta de avisos pendientes.
type Opciones struct {
	// Vista es lo que la sesión ya sabe; deja sin efecto los avisos que hablan de eso.
	Vista Vista
}

// Pendientes calcula lo que se le entregaría ahora a la sesión, sin darlo por
// entregado: descarta los avisos que ya no aplican y reparte el presupuesto. El
// llamador debe confirmar con MarcarEntregados lo que de verdad entregó.
func (c *Canal) Pendientes(ctx context.Context, sesion string, o Opciones) (Entrega, error) {
	return c.preparar(ctx, sesion, o, false)
}

// Entregar es Pendientes y darlo por entregado, de una vez: dos llamadas
// seguidas nunca entregan el mismo aviso dos veces.
func (c *Canal) Entregar(ctx context.Context, sesion string, o Opciones) (Entrega, error) {
	return c.preparar(ctx, sesion, o, true)
}

func (c *Canal) preparar(ctx context.Context, sesion string, o Opciones, entregar bool) (Entrega, error) {
	al, ok := c.Alcance(sesion)
	if !ok {
		return Entrega{}, fmt.Errorf("%w: %s", ErrSesionDesconocida, sesion)
	}
	mem, err := c.Memoria.De(al.Workspace)
	if err != nil {
		return Entrega{}, err
	}
	c.muAvisos.Lock()
	defer c.muAvisos.Unlock()
	ahora := c.ahora()
	vigentes, err := c.vigentes(ctx, mem, sesion, o, ahora, entregar)
	if err != nil {
		return Entrega{}, err
	}
	if len(vigentes) == 0 {
		return Entrega{}, nil
	}
	ya, err := mem.ContarAvisosEntregados(ctx, sesion, ahora.Add(-time.Hour))
	if err != nil {
		return Entrega{}, err
	}
	e := Seleccionar(vigentes, ya, c.Presupuesto)
	if entregar {
		if err := c.marcar(ctx, mem, sesion, e, ahora); err != nil {
			return Entrega{}, err
		}
	}
	return e, nil
}

// vigentes lee los avisos pendientes de la sesión y deja solo los que siguen
// valiendo: descarta los caducos y, si entregar, da por entregados (sin cuota) los
// que la sesión ya supo por otro camino. Debe llamarse con c.muAvisos tomado.
func (c *Canal) vigentes(ctx context.Context, mem *memstore.Store, sesion string, o Opciones, ahora time.Time, entregar bool) ([]Aviso, error) {
	pend, err := mem.AvisosPendientes(ctx, sesion)
	if err != nil {
		return nil, err
	}
	var vigentes []Aviso
	var caducos, yaVistos []string
	for _, a := range pend {
		switch Evaluar(a, o.Vista, ahora) {
		case Vigente:
			vigentes = append(vigentes, a)
		case YaVisto:
			yaVistos = append(yaVistos, a.ID)
		case Caduco:
			caducos = append(caducos, a.ID)
		}
	}
	if len(caducos) > 0 {
		if _, err := mem.DescartarAvisos(ctx, sesion, caducos); err != nil {
			return nil, err
		}
	}
	if len(yaVistos) > 0 && entregar { // lo que ya vio por otro camino queda como entregado, sin cuota
		if _, err := mem.MarcarAvisosEntregados(ctx, sesion, yaVistos, ahora, true); err != nil {
			return nil, err
		}
	}
	return vigentes, nil
}

func ids(as []Aviso) []string {
	out := make([]string, len(as))
	for i, a := range as {
		out[i] = a.ID
	}
	return out
}

func (c *Canal) marcar(ctx context.Context, mem *memstore.Store, sesion string, e Entrega, ahora time.Time) error {
	if _, err := mem.MarcarAvisosEntregados(ctx, sesion, ids(e.Completos), ahora, false); err != nil {
		return err
	}
	_, err := mem.MarcarAvisosEntregados(ctx, sesion, ids(e.Resumidos), ahora, true)
	return err
}

// MarcarEntregados da por entregados estos avisos de la sesión (los completos
// con su texto y los resumidos en la línea de resumen). Devuelve cuántos cambió.
func (c *Canal) MarcarEntregados(ctx context.Context, sesion string, completos, resumidos []string) (int, error) {
	al, ok := c.Alcance(sesion)
	if !ok {
		return 0, fmt.Errorf("%w: %s", ErrSesionDesconocida, sesion)
	}
	mem, err := c.Memoria.De(al.Workspace)
	if err != nil {
		return 0, err
	}
	c.muAvisos.Lock()
	defer c.muAvisos.Unlock()
	ahora := c.ahora()
	n, err := mem.MarcarAvisosEntregados(ctx, sesion, completos, ahora, false)
	if err != nil {
		return n, err
	}
	m, err := mem.MarcarAvisosEntregados(ctx, sesion, resumidos, ahora, true)
	return n + m, err
}

// Cambios devuelve los avisos de la sesión desde ese instante, entregados o no
// (menos los descartados): el detalle de lo que pasó, también de lo que solo
// llegó resumido. limite 0 = todos.
func (c *Canal) Cambios(ctx context.Context, sesion string, desde time.Time, limite int) ([]Aviso, error) {
	al, ok := c.Alcance(sesion)
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrSesionDesconocida, sesion)
	}
	mem, err := c.Memoria.De(al.Workspace)
	if err != nil {
		return nil, err
	}
	c.muAvisos.Lock()
	defer c.muAvisos.Unlock()
	return mem.AvisosDesde(ctx, sesion, desde, limite)
}

// registrar guarda un aviso para la sesión: si ya hay uno pendiente con su
// clave lo fusiona (o lo descarta si se anulan), y si no lo crea.
func (c *Canal) registrar(a Alcance, nuevo Aviso) {
	mem, err := c.Memoria.De(a.Workspace)
	if err != nil {
		c.log().Warn("canal: abrir la memoria", "workspace", a.Workspace, "err", err)
		return
	}
	c.muAvisos.Lock()
	defer c.muAvisos.Unlock()
	_ = c.registrarBajoCerrojo(mem, a, nuevo) // el fallo ya quedó en el log
}

// registrarBajoCerrojo es registrar con c.muAvisos ya tomado. Devuelve el error de
// leer o guardar (que también deja en el log) para quien espera una respuesta.
func (c *Canal) registrarBajoCerrojo(mem *memstore.Store, a Alcance, nuevo Aviso) error {
	nuevo.Sesion = a.Sesion
	nuevo.Resumen = recortar(nuevo.Resumen, maxResumen)
	if nuevo.ID == "" {
		nuevo.ID = domain.NuevoID()
	}
	if nuevo.Fecha.IsZero() {
		nuevo.Fecha = c.ahora()
	}
	if nuevo.Cuenta < 1 {
		nuevo.Cuenta = 1
	}
	ctx := context.Background()
	previo, hay, err := mem.AvisoPendientePorClave(ctx, a.Sesion, nuevo.Clave)
	if err != nil {
		c.log().Warn("canal: leer el aviso pendiente", "sesion", a.Sesion, "err", err)
		return err
	}
	if hay {
		f, ok := Fusionar(previo, nuevo)
		if !ok {
			_, _ = mem.DescartarAvisos(ctx, a.Sesion, []string{previo.ID})
			return nil
		}
		nuevo = f
	}
	if err := mem.GuardarAvisoCanal(ctx, nuevo); err != nil {
		c.log().Warn("canal: guardar el aviso", "sesion", a.Sesion, "tipo", nuevo.Tipo, "err", err)
		return err
	}
	if nuevo.Prioridad == domain.PrioridadAlta {
		c.despertarAltas(a.Sesion)
	}
	return nil
}

// resolverCaidaDeEntorno aplica que el entorno de la sesión dejó de estar caído
// (volvió a listo, se apagó o se vació): ver resolverMalDeEntorno.
func (c *Canal) resolverCaidaDeEntorno(a Alcance, volvio *Aviso) {
	c.resolverMalDeEntorno(a, "entorno", domain.EntornoCaido, volvio)
}

// resolverMalDeEntorno aplica que algo del entorno que estaba mal (la caída, los
// tests fallidos: el aviso de esa clave con esos Datos) dejó de estarlo, todo bajo
// un solo cerrojo para que una entrega no se cuele entre medias:
//   - si el aviso de lo malo sigue pendiente, se descarta: quien lee no necesita saberlo;
//   - si lo último que la sesión recibió de eso fue lo malo (ya sea porque se
//     entregó ahora mismo o antes), registra volvio, para que sepa que se arregló.
//
// volvio nil = solo descartar (el entorno se apagó: quien lo apagó ya sabe cómo está).
func (c *Canal) resolverMalDeEntorno(a Alcance, clave, malo string, volvio *Aviso) {
	mem, err := c.Memoria.De(a.Workspace)
	if err != nil {
		return
	}
	c.muAvisos.Lock()
	defer c.muAvisos.Unlock()
	ctx := context.Background()
	if prev, hay, err := mem.AvisoPendientePorClave(ctx, a.Sesion, clave); err == nil && hay && prev.Datos == malo {
		_, _ = mem.DescartarAvisos(ctx, a.Sesion, []string{prev.ID})
	}
	if volvio == nil {
		return
	}
	if ult, hay, err := mem.UltimoAvisoEntregadoPorClave(ctx, a.Sesion, clave); err == nil && hay && ult.Datos == malo {
		c.registrarBajoCerrojo(mem, a, *volvio)
	}
}
