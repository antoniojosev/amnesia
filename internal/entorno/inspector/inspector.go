// Package inspector guarda las peticiones y respuestas que pasan por el proxy
// del daemon hacia el entorno de una tarjeta (E2.2) y recibe webhooks.
//
// Qué guarda. Por cada petición de un entorno con el inspector activo: método,
// host, ruta con consulta, cabeceras y cuerpo de la petición y de la respuesta
// (cada cuerpo hasta MaxCuerpo; lo que pasa de ahí se descarta y se marca como
// truncado), estado, tiempos y una huella del cuerpo completo de la respuesta.
// Los webhooks que llegan a /_amnesia/webhooks/<nombre> se guardan siempre,
// aunque el inspector esté apagado: son peticiones dirigidas a amnesia.
//
// Costo. El camino de la petición solo copia lo que ya lee (un tope de bytes por
// cuerpo) y deja el registro en una cola acotada; un único escritor lo lleva a
// SQLite por lotes. Si la cola se llena, el registro se pierde (se cuenta en
// Estado.Perdidas) y la petición nunca espera. El inspector inactivo cuesta una
// consulta a un mapa inmutable.
//
// Repetir envía de nuevo una petición guardada a través del propio proxy, con el
// destino que el proxy resuelve por el slug: nada de lo guardado ni de lo que
// llega por la API elige a qué puerto se llama.
//
// Datos sensibles. Los valores de las cabeceras sensibles de la petición
// (Authorization, Cookie, tokens, firmas…) nunca llegan al disco: en inspector.db
// se guardan enmascarados y los valores reales viven solo en memoria, acotados,
// hasta que el daemon se reinicie (ver secretos.go). Repetir usa los de memoria o
// los que la persona aporte; sin ellos envía la petición sin esa cabecera y lo
// dice. Los cuerpos y los valores de la consulta se guardan tal cual (no hay forma
// fiable de saber qué es secreto ahí). Ninguna parte de este paquete escribe
// cabeceras, rutas ni cuerpos en los logs.
package inspector

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	_ "modernc.org/sqlite" // driver
)

// Límites por defecto.
const (
	// MaxCuerpo es lo más que se guarda de cada cuerpo (petición y respuesta).
	MaxCuerpo = 256 << 10
	// MaxFilasPorEntorno y MaxBytesPorEntorno acotan lo que se conserva de cada
	// entorno: lo más viejo se poda.
	MaxFilasPorEntorno = 1000
	MaxBytesPorEntorno = 64 << 20
	// tamCola es cuántos registros caben esperando al escritor, y maxBytesCola
	// cuántos bytes de cuerpos pueden esperar a la vez (acota la memoria cuando
	// el escritor no da abasto: lo que no cabe se pierde y se cuenta).
	tamCola      = 2048
	maxBytesCola = 32 << 20
	// maxLote es cuántos registros se escriben en una transacción.
	maxLote = 256
	// EntrePodasPorDefecto es el mínimo entre dos podas del mismo entorno. Lo que
	// llega en ese lapso se poda al vencer (nunca se queda sin podar).
	EntrePodasPorDefecto = 2 * time.Second
)

// Origen de un registro.
const (
	OrigenProxy    = "proxy"    // petición que pasó por el proxy hacia la app
	OrigenWebhook  = "webhook"  // llegó al receptor /_amnesia/webhooks/<nombre>
	OrigenRepetida = "repetida" // reenvío de una petición guardada
)

// Errores que la capa HTTP traduce a códigos.
var (
	// ErrNoExiste: no hay un registro con ese número en ese entorno.
	ErrNoExiste = errors.New("no hay una petición guardada con ese número")
	// ErrNoRepetible: la petición no se puede repetir tal cual (cuerpo truncado).
	ErrNoRepetible = errors.New("la petición no se puede repetir")
	// ErrPeticion: parámetros que no sirven (ruta de reenvío inválida, nombre de webhook…).
	ErrPeticion = errors.New("petición del inspector inválida")
	// ErrSinEntorno: el entorno no tiene un puerto al que repetir.
	ErrSinEntorno = errors.New("el entorno no tiene una app a la que enviar la petición")
	// ErrNoDisponible: el inspector está cerrado o no tiene proxy para repetir.
	ErrNoDisponible = errors.New("el inspector no está disponible")
)

// Config ajusta al Inspector. Solo Ruta es obligatoria.
type Config struct {
	// Ruta es el archivo SQLite (se crea con permisos 0600).
	Ruta string
	// MaxFilas y MaxBytes acotan lo que se conserva por entorno (0 = por defecto).
	MaxFilas int
	MaxBytes int64
	// Cola es el tamaño de la cola hacia el escritor (0 = por defecto).
	Cola int
	// EntrePodas es el mínimo entre dos podas del mismo entorno (0 = por defecto).
	EntrePodas time.Duration
	// Ahora da la hora de las peticiones guardadas y la que usa la poda (nil =
	// time.Now). Es para pruebas; las duraciones se miden siempre con el reloj real.
	Ahora func() time.Time
	// Log recibe los fallos de escritura (nil = slog.Default). Nunca lleva datos de las peticiones.
	Log *slog.Logger
}

// Inspector es el almacén de peticiones y el receptor de webhooks. Se crea con
// Abrir y se cierra con Cerrar.
type Inspector struct {
	cfg Config
	db  *sql.DB

	// Proxy es el proxy del daemon: Repetir envía por él. Se asigna tras crear
	// ambos (el proxy necesita al inspector y el inspector al proxy).
	Proxy http.Handler

	activos atomic.Pointer[map[string]struct{}] // copia inmutable; se reemplaza al cambiar
	mu      sync.Mutex                          // serializa los cambios de activos
	sig     atomic.Int64                        // último id asignado
	perdido atomic.Uint64
	enCola  atomic.Int64 // bytes de los registros que esperan al escritor

	cola    chan item
	parar   chan struct{}
	fin     chan struct{}
	cerrado atomic.Bool
	unaVez  sync.Once

	secretos *secretos // valores sensibles de las cabeceras, solo en memoria

	// Lo siguiente solo lo toca el escritor.
	podado     map[string]time.Time // última poda de cada entorno
	porPodar   map[string]struct{}  // entornos escritos que aún no se podaron
	temporizar *time.Timer          // avisa cuando vence la espera de una poda pendiente
}

// item es lo que viaja por la cola: un registro o una marca de vaciado.
type item struct {
	reg    *registro
	vaciar chan struct{}
}

// Abrir abre (o crea) el almacén y arranca su escritor.
func Abrir(cfg Config) (*Inspector, error) {
	if cfg.Ruta == "" {
		return nil, errors.New("inspector: falta la ruta del archivo")
	}
	if cfg.MaxFilas <= 0 {
		cfg.MaxFilas = MaxFilasPorEntorno
	}
	if cfg.MaxBytes <= 0 {
		cfg.MaxBytes = MaxBytesPorEntorno
	}
	if cfg.Cola <= 0 {
		cfg.Cola = tamCola
	}
	if cfg.EntrePodas <= 0 {
		cfg.EntrePodas = EntrePodasPorDefecto
	}
	if cfg.Ahora == nil {
		cfg.Ahora = time.Now
	}
	if err := os.MkdirAll(filepath.Dir(cfg.Ruta), 0o700); err != nil {
		return nil, err
	}
	// El archivo se crea 0600 antes que SQLite: guarda cabeceras y cuerpos reales.
	f, err := os.OpenFile(cfg.Ruta, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	f.Close()
	db, err := sql.Open("sqlite", "file:"+cfg.Ruta+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=synchronous(NORMAL)")
	if err != nil {
		return nil, err
	}
	i := &Inspector{
		cfg: cfg, db: db,
		cola:   make(chan item, cfg.Cola),
		parar:  make(chan struct{}),
		fin:    make(chan struct{}),
		podado: map[string]time.Time{}, porPodar: map[string]struct{}{},
		secretos:   nuevosSecretos(),
		temporizar: time.NewTimer(time.Hour),
	}
	i.temporizar.Stop()
	if err := i.migrar(); err != nil {
		db.Close()
		return nil, err
	}
	activos, err := i.cargarActivos()
	if err != nil {
		db.Close()
		return nil, err
	}
	i.activos.Store(&activos)
	// Los números ya entregados no se reutilizan: tras Limpiar o Olvidar y un
	// reinicio, un número viejo (en la interfaz o en un enlace) no puede pasar a
	// señalar otra petición.
	ultimo, err := i.ultimoID()
	if err != nil {
		db.Close()
		return nil, err
	}
	i.sig.Store(ultimo)
	go i.escribir()
	return i, nil
}

func (i *Inspector) log() *slog.Logger {
	if i.cfg.Log != nil {
		return i.cfg.Log
	}
	return slog.Default()
}

// Cerrar escribe lo que quede en la cola y cierra el archivo. Es idempotente.
func (i *Inspector) Cerrar() error {
	var err error
	i.unaVez.Do(func() {
		i.cerrado.Store(true)
		close(i.parar)
		<-i.fin
		err = i.db.Close()
	})
	return err
}

// encolar deja un registro para el escritor sin esperar: con la cola llena, o
// cerrado el inspector, el registro se pierde.
func (i *Inspector) encolar(r *registro) {
	if i.cerrado.Load() {
		return
	}
	n := r.bytes()
	if i.enCola.Add(n) > maxBytesCola {
		i.enCola.Add(-n)
		i.perdido.Add(1)
		return
	}
	select {
	case i.cola <- item{reg: r}:
	default:
		i.enCola.Add(-n)
		i.perdido.Add(1)
	}
}

// Vaciar espera a que todo lo que ya se encoló esté escrito (las lecturas lo
// llaman para ver lo último). Devuelve antes si ctx vence.
func (i *Inspector) Vaciar(ctx context.Context) error {
	if i.cerrado.Load() {
		return ErrNoDisponible
	}
	marca := make(chan struct{})
	select {
	case i.cola <- item{vaciar: marca}:
	case <-ctx.Done():
		return ctx.Err()
	case <-i.fin:
		return ErrNoDisponible
	}
	select {
	case <-marca:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-i.fin:
		return ErrNoDisponible
	}
}

// escribir es el único escritor: toma lo que haya en la cola, lo escribe en una
// transacción y avisa a quien esperaba un vaciado.
func (i *Inspector) escribir() {
	defer close(i.fin)
	for {
		var primero item
		select {
		case primero = <-i.cola:
		case <-i.temporizar.C:
			i.podarPendientes(false)
			continue
		case <-i.parar:
			i.drenar()
			i.podarPendientes(true)
			return
		}
		i.lote(primero)
	}
}

// drenar escribe todo lo que quedó en la cola al cerrar.
func (i *Inspector) drenar() {
	for {
		select {
		case it := <-i.cola:
			i.lote(it)
		default:
			return
		}
	}
}

// lote escribe primero y, sin esperar más, lo que ya haya en la cola.
func (i *Inspector) lote(primero item) {
	regs := make([]*registro, 0, 16)
	var marcas []chan struct{}
	tomar := func(it item) {
		if it.reg != nil {
			regs = append(regs, it.reg)
		}
		if it.vaciar != nil {
			marcas = append(marcas, it.vaciar)
		}
	}
	tomar(primero)
	for len(regs) < maxLote {
		select {
		case it := <-i.cola:
			tomar(it)
			continue
		default:
		}
		break
	}
	if len(regs) > 0 {
		for _, r := range regs {
			// Los secretos no van al disco: los reales (cabeceras y valores
			// sensibles de la consulta) quedan en memoria.
			var sens http.Header
			var rutaReal string
			r.ReqCab, sens = separar(r.ReqCab)
			r.Ruta, rutaReal = separarRuta(r.Ruta)
			if sens != nil || rutaReal != "" {
				i.secretos.guardar(r.ID, r.Slug, sens, rutaReal)
			}
			r.RespCab = enmascararCabeceras(r.RespCab)
		}
		err := i.insertar(regs)
		for _, r := range regs {
			i.enCola.Add(-r.bytes())
		}
		if err != nil {
			// Solo se cita el error del almacén: nunca el contenido de las peticiones.
			i.log().Warn("inspector: no se pudieron guardar peticiones", "n", len(regs), "err", err.Error())
		} else {
			i.podar(regs)
		}
	}
	for _, m := range marcas {
		close(m)
	}
}

// ahora es la hora según Config.Ahora.
func (i *Inspector) ahora() time.Time { return i.cfg.Ahora() }

func (i *Inspector) siguienteID() int64 { return i.sig.Add(1) }

// Estado es el estado del inspector de un entorno.
type Estado struct {
	// Activo: las peticiones que pasan por el proxy se guardan.
	Activo bool `json:"activo"`
	// Total son las peticiones guardadas del entorno.
	Total int `json:"total"`
	// Perdidas son los registros que no se guardaron porque la cola del escritor
	// estaba llena (de todos los entornos, desde que arrancó el daemon).
	Perdidas uint64 `json:"perdidas"`
	// MaxCuerpo es lo más que se guarda de cada cuerpo.
	MaxCuerpo int `json:"max_cuerpo"`
}

// Estado devuelve el estado del inspector de un entorno.
func (i *Inspector) Estado(ctx context.Context, slug string) (Estado, error) {
	if err := i.Vaciar(ctx); err != nil {
		return Estado{}, err
	}
	var n int
	if err := i.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM peticiones WHERE slug=?`, slug).Scan(&n); err != nil {
		return Estado{}, fmt.Errorf("inspector: %w", err)
	}
	return Estado{Activo: i.Activo(slug), Total: n, Perdidas: i.perdido.Load(), MaxCuerpo: MaxCuerpo}, nil
}

// Activo dice si el inspector está activo para el entorno. Es lo que consulta
// cada petición del proxy: no toma cerrojos.
func (i *Inspector) Activo(slug string) bool {
	m := i.activos.Load()
	if m == nil {
		return false
	}
	_, ok := (*m)[slug]
	return ok
}

// Activar enciende o apaga el inspector de un entorno (se recuerda al reiniciar).
// Apagarlo no borra lo guardado.
func (i *Inspector) Activar(ctx context.Context, slug string, activo bool) error {
	if i.cerrado.Load() {
		return ErrNoDisponible
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	if activo {
		if _, err := i.db.ExecContext(ctx, `INSERT INTO entornos(slug, activo) VALUES(?, 1) ON CONFLICT(slug) DO UPDATE SET activo=1`, slug); err != nil {
			return fmt.Errorf("inspector: %w", err)
		}
	} else if _, err := i.db.ExecContext(ctx, `DELETE FROM entornos WHERE slug=?`, slug); err != nil {
		return fmt.Errorf("inspector: %w", err)
	}
	i.fijarActivo(slug, activo)
	return nil
}

// fijarActivo reemplaza la copia inmutable de activos. Lo llama quien tiene i.mu.
func (i *Inspector) fijarActivo(slug string, activo bool) {
	viejo := map[string]struct{}{}
	if m := i.activos.Load(); m != nil {
		viejo = *m
	}
	nuevo := make(map[string]struct{}, len(viejo)+1)
	for k := range viejo {
		nuevo[k] = struct{}{}
	}
	if activo {
		nuevo[slug] = struct{}{}
	} else {
		delete(nuevo, slug)
	}
	i.activos.Store(&nuevo)
}
