// Package nivel arranca el entorno de un repo según el nivel de su manifiesto.
// Este archivo es el nivel 1: un comando, sobre el contrato Ejecutar, con
// readiness (internal/entorno/readiness) para saber cuándo está listo o cayó.
//
// El comando sale del manifiesto tal como está escrito, partido en argumentos
// sin intérprete (manifiesto.Comando): nada de lo que llegue en una petición se
// vuelve parte de la línea de comandos. El puerto que la app debe escuchar lo
// reserva quien llama (contrato Puertos) y entra por Pedido.Puerto; aquí solo se
// pasa al proceso como PORT y se sondea.
package nivel

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/antoniojosev/amnesia/internal/archivos"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/entorno/contratos"
	"github.com/antoniojosev/amnesia/internal/entorno/manifiesto"
	"github.com/antoniojosev/amnesia/internal/entorno/readiness"
	"github.com/antoniojosev/amnesia/internal/integraciones"
)

// Ritmo de la vigilancia: rápido mientras arranca (un fallo se ve en menos de
// 2 s) y más lento una vez listo, donde solo se espera la salida del proceso.
const (
	intervaloArranque = 150 * time.Millisecond
	intervaloListo    = time.Second
	// maxLecturaLog acota cuánto log se lee por paso; el resto se lee en los pasos siguientes.
	maxLecturaLog = 256 << 10
)

// maxFallosEstado son los pasos seguidos en que el ejecutor no sabe decir si el
// proceso vive (error pasajero) antes de darlo por caído. Variable para que las
// pruebas no esperen segundos.
var maxFallosEstado = 20

// ErrNivel lo devuelve Arrancar cuando el manifiesto no es de nivel 1.
var ErrNivel = errors.New("el manifiesto no es de nivel proceso")

// Pedido es lo que hace falta para arrancar un entorno de nivel proceso.
type Pedido struct {
	// Nombre de la unidad (p. ej. «nub-144 web»).
	Nombre string
	// Dueño es quien lo pide: amnesia/<workspace>/<tarjeta>.
	Dueño string
	// Raiz es la carpeta del repo (el worktree de la tarjeta); el manifiesto
	// puede apuntar a una subcarpeta con Dir.
	Raiz string
	// Manifiesto es el efectivo del repo; debe ser de nivel proceso.
	Manifiesto manifiesto.Manifiesto
	// Env es el entorno extra del proceso (variables de la tarjeta, secretos
	// ya cargados). Nunca se loguea.
	Env map[string]string
	// Puerto es el puerto de loopback que la app debe escuchar y que se sondea
	// (0 = el App.Puerto del manifiesto, y si tampoco hay, no se sondea). Si
	// es mayor que 0 se pasa al proceso como PORT, salvo que Env ya lo traiga.
	Puerto int
	// Log es el archivo de log ("" = el que elija el ejecutor).
	Log string
	// AlCambiar se llama en cada cambio de estado (arrancando → listo | caído,
	// listo → caído, y apagado al parar). No se llama con el estado inicial.
	// Corre en la goroutine de vigilancia: no debe bloquear.
	AlCambiar func(readiness.Resultado)
	// Sondas sustituye las comprobaciones de red (pruebas).
	Sondas *readiness.Sondas
}

// Proceso arranca entornos de nivel proceso sobre un Ejecutar.
type Proceso struct {
	ej contratos.Ejecutar
}

// NuevoProceso crea el nivel proceso sobre un ejecutor.
func NuevoProceso(ej contratos.Ejecutar) *Proceso { return &Proceso{ej: ej} }

// Arrancar lanza el comando del manifiesto y empieza a vigilarlo. Devuelve en
// cuanto el proceso arrancó: el estado es Arrancando y cambia solo (Esperar
// bloquea hasta que deje de serlo). La vigilancia no depende de ctx, que suele
// ser el de una petición ya terminada: dura hasta que el proceso cae o se llama
// a Parar.
func (p *Proceso) Arrancar(ctx context.Context, ped Pedido) (*Corrida, error) {
	m := ped.Manifiesto
	if m.Nivel != manifiesto.NivelProceso {
		return nil, ErrNivel
	}
	if err := m.Validar(); err != nil {
		return nil, err
	}
	args, err := integraciones.Dividir(m.Comando)
	if err != nil {
		return nil, fmt.Errorf("%w: comando: %w", manifiesto.ErrInvalido, err)
	}
	if len(args) == 0 {
		return nil, fmt.Errorf("%w: comando: está vacío", manifiesto.ErrInvalido)
	}
	dir, err := carpeta(ped.Raiz, m.Dir)
	if err != nil {
		return nil, err
	}
	lim, err := Limites(m.Limites)
	if err != nil {
		return nil, err
	}

	cfg := readiness.Config{Puerto: ped.Puerto}
	if a := m.App; a != nil {
		if cfg.Puerto == 0 {
			cfg.Puerto = a.Puerto
		}
		cfg.Salud, cfg.ListoLog, cfg.Falla = a.Listo, a.ListoLog, a.Falla
	}
	sondas := readiness.SondasReales
	if ped.Sondas != nil {
		sondas = *ped.Sondas
	}
	vig, err := readiness.NuevoVigilante(cfg, sondas)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", manifiesto.ErrInvalido, err)
	}

	env := maps.Clone(ped.Env)
	if env == nil {
		env = map[string]string{}
	}
	if _, hay := env["PORT"]; !hay && ped.Puerto > 0 {
		env["PORT"] = strconv.Itoa(ped.Puerto)
	}
	u, err := p.ej.Arrancar(ctx, contratos.Spec{
		Nombre: ped.Nombre, Dir: dir, Cmd: args, Env: env,
		Limites: lim, Log: ped.Log, Dueño: ped.Dueño,
	})
	if err != nil {
		return nil, err
	}

	vctx, cancel := context.WithCancel(context.Background())
	c := &Corrida{
		Unidad: u, ej: p.ej, vig: vig, seguimiento: nuevoSeguimiento(ped.AlCambiar),
		cancel: cancel, fin: make(chan struct{}),
		ritmo: ritmoVigilancia{intervalo: intervaloArranque},
	}
	go c.vigilar(vctx, c.fin)
	return c, nil
}

// Carpeta resuelve la carpeta donde corre algo del repo (el comando de pruebas,
// por ejemplo): la raíz más dir, sin salir de ella. Es la misma comprobación que
// usa el arranque del entorno.
func Carpeta(raiz, dir string) (string, error) { return carpeta(raiz, dir) }

// carpeta resuelve la carpeta de trabajo: la raíz del repo más Dir, sin salir de
// ella ni por «..» ni por enlaces simbólicos.
func carpeta(raiz, dir string) (string, error) {
	if raiz == "" {
		return "", errors.New("nivel proceso: falta la carpeta del repo")
	}
	abs, _, err := archivos.Raiz{Dir: raiz, Tipo: archivos.TipoRepo, SoloLectura: true}.RutaSegura(filepath.ToSlash(dir))
	if err != nil {
		return "", fmt.Errorf("%w: dir: %w", manifiesto.ErrInvalido, err)
	}
	return abs, nil
}

// Limites convierte los límites del manifiesto (memoria «512M», «2G») a los del
// ejecutor. Sin memoria ni CPUs devuelve el valor cero. Un número sin sufijo son
// bytes, como en Docker; la memoria se redondea hacia arriba a MB.
func Limites(l *manifiesto.Limites) (domain.Limites, error) {
	if l == nil {
		return domain.Limites{}, nil
	}
	out := domain.Limites{CPUs: l.CPUs}
	if l.Memoria == "" {
		return out, nil
	}
	s := strings.ToLower(l.Memoria)
	mult := int64(1)
	switch s[len(s)-1] {
	case 'k':
		mult, s = 1<<10, s[:len(s)-1]
	case 'm':
		mult, s = 1<<20, s[:len(s)-1]
	case 'g':
		mult, s = 1<<30, s[:len(s)-1]
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n <= 0 || n > (1<<62)/mult {
		return domain.Limites{}, fmt.Errorf("%w: limites.memoria: formato inválido (512M, 2G)", manifiesto.ErrInvalido)
	}
	b := n * mult
	out.MemoriaMB = int((b + (1 << 20) - 1) >> 20)
	return out, nil
}

// Corrida es un entorno de nivel proceso en marcha.
type Corrida struct {
	// Unidad es la unidad del ejecutor (id, pids, log).
	Unidad contratos.Unidad

	// El estado vivo: Estado, Esperar y el aviso de cada cambio.
	*seguimiento

	ej  contratos.Ejecutar
	vig *readiness.Vigilante
	// cancel y fin son de la vigilancia en curso: los cambia Parar, con mpar, solo
	// cuando la anterior ya terminó.
	cancel context.CancelFunc
	fin    chan struct{} // se cierra cuando termina la vigilancia

	// mpar serializa Parar; apagada solo se marca cuando el ejecutor confirmó el
	// apagado, así un Parar fallido se puede reintentar.
	mpar    sync.Mutex
	apagada bool

	// ritmo es lo que la vigilancia recuerda entre pasos. Lo toca una sola
	// goroutine a la vez: si Parar falla y la vigilancia se relanza, la anterior
	// ya terminó (<-fin) y la nueva sigue donde esta se quedó, sin releer el log.
	ritmo ritmoVigilancia
}

// ritmoVigilancia es el estado de la vigilancia que sobrevive a un relanzamiento.
type ritmoVigilancia struct {
	desde     int64 // bytes del log ya leídos
	fallos    int   // pasos seguidos sin saber si el proceso vive
	intervalo time.Duration
}

// Parar detiene la vigilancia y apaga el árbol de procesos. Es idempotente una
// vez apagado, pero si el ejecutor falla no se da por parado: la vigilancia se
// retoma (el proceso sigue ahí y puede caer) y la siguiente llamada lo vuelve a
// intentar.
func (c *Corrida) Parar(ctx context.Context) error {
	c.mpar.Lock()
	defer c.mpar.Unlock()
	if c.apagada {
		return nil
	}
	c.cancel()
	<-c.fin
	if err := c.ej.Parar(ctx, c.Unidad.ID); err != nil {
		c.retomarVigilancia()
		return err
	}
	c.apagada = true
	c.cambiar(readiness.Resultado{Estado: domain.EntornoApagado})
	return nil
}

// retomarVigilancia vuelve a vigilar tras un Parar fallido, salvo que la
// vigilancia ya hubiera terminado porque la app cayó. Se llama con mpar tomado y
// con la vigilancia anterior terminada.
func (c *Corrida) retomarVigilancia() {
	if c.vig.Terminal() {
		return
	}
	vctx, cancel := context.WithCancel(context.Background())
	c.cancel, c.fin = cancel, make(chan struct{})
	go c.vigilar(vctx, c.fin)
}

// vigilar sondea el proceso hasta que cae o se cancela; cierra fin al terminar.
func (c *Corrida) vigilar(ctx context.Context, fin chan struct{}) {
	defer close(fin)
	r := &c.ritmo
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(r.intervalo):
		}
		// El estado antes que el log: si el proceso ya no vive, el log que se
		// lea a continuación está completo.
		obs := readiness.Observacion{}
		st, err := c.ej.Estado(ctx, c.Unidad.ID)
		switch {
		case err == nil:
			r.fallos = 0
			obs.Vivo, obs.Salida = st.Vivo, st.Salida
		case errors.Is(err, contratos.ErrNoEncontrado):
			// La unidad ya no existe: es lo mismo que un proceso que terminó.
			r.fallos = 0
		case errors.Is(err, contratos.ErrNoSoportado):
			// El ejecutor no sabe decir si vive (pm sin listado): no hay
			// información, no un proceso muerto. Se da por vivo y deciden las
			// señales de readiness y el tope de arranque; una vez listo, se vuelve
			// a sondear el puerto (readiness.Observacion.VivoPresunto).
			obs.Vivo, obs.VivoPresunto = true, true
		default:
			// Fallo pasajero (red, pm ocupado): un paso sin dato no es una
			// caída. Se salta el paso y solo se cae tras varios seguidos; el
			// error no se cita en el motivo.
			if ctx.Err() != nil {
				return
			}
			r.fallos++
			if r.fallos >= maxFallosEstado {
				c.cambiar(c.vig.Abandonar("no se pudo comprobar si el proceso sigue vivo"))
				return
			}
			continue
		}
		texto, n := c.leerLog(ctx, r.desde)
		obs.Log = texto
		if ctx.Err() != nil {
			return // lo leído no se da por visto: la vigilancia retomada lo lee de nuevo
		}
		res := c.vig.Paso(ctx, obs)
		r.desde += n
		c.cambiar(res)
		if c.vig.Terminal() {
			return
		}
		if res.Estado == readiness.Listo {
			r.intervalo = intervaloListo
		}
	}
}

// leerLog lee el log nuevo desde el desplazamiento dado, con tope por paso.
// Devuelve el texto y los bytes leídos. Un error de lectura se trata como «nada nuevo».
func (c *Corrida) leerLog(ctx context.Context, desde int64) (string, int64) {
	rc, err := c.ej.Logs(ctx, c.Unidad.ID, desde)
	if err != nil {
		return "", 0
	}
	defer rc.Close()
	b, _ := io.ReadAll(io.LimitReader(rc, maxLecturaLog))
	return string(b), int64(len(b))
}
