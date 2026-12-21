package logs

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/antoniojosev/amnesia/internal/adapters/docker"
)

// Tipos de fuente.
const (
	FuenteArchivo = "archivo"
	FuenteDocker  = "docker"
)

// Fuente es de dónde sale el log de un miembro del entorno.
type Fuente struct {
	// Nombre es el del miembro: lo que se filtra y lo que lleva cada línea.
	Nombre string `json:"nombre"`
	// Tipo del miembro del entorno: proceso | compose | receta | contenedor.
	Tipo string `json:"tipo"`
	// Archivo es la ruta absoluta del log. Vacío en las fuentes de Docker.
	Archivo string `json:"-"`
	// Contenedor es el id del contenedor de una fuente de Docker.
	Contenedor string `json:"-"`
}

func (f Fuente) origen() string {
	if f.Contenedor != "" {
		return FuenteDocker
	}
	return FuenteArchivo
}

func (f Fuente) clave() string { return f.Nombre + "\x00" + f.Archivo + "\x00" + f.Contenedor }

// Miembro es una fuente con lo que lleva contado en el anillo.
type Miembro struct {
	Nombre  string `json:"nombre"`
	Tipo    string `json:"tipo"`
	Origen  string `json:"origen"` // archivo | docker
	Lineas  int    `json:"lineas"`
	Errores int    `json:"errores"`
	Avisos  int    `json:"avisos"`
}

// Docker es lo que la colección necesita de Docker para seguir un contenedor;
// *docker.Cliente lo cumple.
type Docker interface {
	Logs(ctx context.Context, id string, o docker.OpcionesLogs) (io.ReadCloser, error)
}

// Config configura una colección. Los ceros valen lo razonable.
type Config struct {
	// Lineas y Bytes acotan el anillo (por defecto 5000 y 8 MB).
	Lineas, Bytes int
	// Precarga son los bytes del final de cada archivo que se leen al agregarlo (256 KB).
	Precarga int
	// Sondeo es cada cuánto se mira si un archivo creció (250 ms).
	Sondeo time.Duration
	// Reposo es cuánto sin uso (ni lectores ni suscriptores) tarda la colección en
	// cerrarse sola (2 min; negativo = nunca). Al volver a pedirla se reconstruye
	// desde los archivos.
	Reposo time.Duration
	// Reconexion es la espera antes de volver a pedir el log de un contenedor
	// cuyo flujo terminó (1,5 s).
	Reconexion time.Duration
	// Docker sigue los contenedores (nil = las fuentes de Docker no se siguen).
	Docker Docker
	// AlCerrar se llama una vez cuando la colección se cierra por reposo.
	AlCerrar func()
	// Log es el registro (nil = slog.Default()).
	Log *slog.Logger
}

func (c Config) precarga() int {
	if c.Precarga <= 0 {
		return 256 << 10
	}
	return c.Precarga
}

func (c Config) sondeo() time.Duration {
	if c.Sondeo <= 0 {
		return 250 * time.Millisecond
	}
	return c.Sondeo
}

func (c Config) reconexion() time.Duration {
	if c.Reconexion <= 0 {
		return 1500 * time.Millisecond
	}
	return c.Reconexion
}

func (c Config) reposo() time.Duration {
	if c.Reposo == 0 {
		return 2 * time.Minute
	}
	return c.Reposo
}

// colaBuzon es el búfer de cada suscriptor; si se llena se descartan líneas y se cuentan.
const colaBuzon = 2048

// Suscripcion entrega las líneas nuevas que pasan su filtro.
type Suscripcion struct {
	// C trae las líneas en orden. Se cierra al cancelar o al cerrarse la colección.
	C        <-chan Linea
	ch       chan Linea
	filtro   Filtro
	perdidas atomic.Int64
}

// Perdidas devuelve (y pone a cero) cuántas líneas se descartaron porque quien
// lee no daba abasto.
func (s *Suscripcion) Perdidas() int { return int(s.perdidas.Swap(0)) }

type seguida struct {
	fuente Fuente
	cancel context.CancelFunc
}

// Coleccion junta los logs de un entorno.
type Coleccion struct {
	cfg Config
	ctx context.Context
	fin context.CancelFunc
	wg  sync.WaitGroup

	mu       sync.Mutex
	anillo   *Anillo
	fuentes  []*seguida // en el orden en que se agregaron
	subs     map[*Suscripcion]struct{}
	cerrada  bool
	ultimoUs time.Time
}

// Nueva crea una colección vacía. Cerrar libera sus goroutines.
func Nueva(cfg Config) *Coleccion {
	ctx, fin := context.WithCancel(context.Background())
	c := &Coleccion{
		cfg: cfg, ctx: ctx, fin: fin,
		anillo:   NuevoAnillo(cfg.Lineas, cfg.Bytes),
		subs:     map[*Suscripcion]struct{}{},
		ultimoUs: time.Now(),
	}
	if cfg.reposo() > 0 {
		c.wg.Add(1)
		go c.vigilarReposo()
	}
	return c
}

func (c *Coleccion) log() *slog.Logger {
	if c.cfg.Log != nil {
		return c.cfg.Log
	}
	return slog.Default()
}

// Cerrar detiene el seguimiento y cierra las suscripciones. Es idempotente.
func (c *Coleccion) Cerrar() {
	c.mu.Lock()
	if c.cerrada {
		c.mu.Unlock()
		return
	}
	c.cerrada = true
	for s := range c.subs {
		close(s.ch)
		delete(c.subs, s)
	}
	c.mu.Unlock()
	c.fin()
	c.wg.Wait()
}

// Cerrada dice si ya se cerró.
func (c *Coleccion) Cerrada() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cerrada
}

func (c *Coleccion) tocar() {
	c.mu.Lock()
	c.ultimoUs = time.Now()
	c.mu.Unlock()
}

// vigilarReposo cierra la colección si nadie la usa durante el reposo.
func (c *Coleccion) vigilarReposo() {
	defer c.wg.Done()
	reposo := c.cfg.reposo()
	paso := min(max(reposo/4, 5*time.Millisecond), 30*time.Second)
	t := time.NewTicker(paso)
	defer t.Stop()
	for {
		select {
		case <-c.ctx.Done():
			return
		case <-t.C:
			c.mu.Lock()
			ocioso := len(c.subs) == 0 && time.Since(c.ultimoUs) > reposo
			c.mu.Unlock()
			if ocioso {
				// Cerrar espera a esta goroutine: se lanza aparte.
				go func() {
					c.Cerrar()
					if c.cfg.AlCerrar != nil {
						c.cfg.AlCerrar()
					}
				}()
				return
			}
		}
	}
}

// Actualizar pone al día las fuentes: sigue las nuevas y deja de seguir las que
// ya no están. Lo ya leído de una fuente que se va queda en el anillo hasta que
// lo desplacen las líneas nuevas.
func (c *Coleccion) Actualizar(fuentes []Fuente) {
	c.tocar()
	c.mu.Lock()
	if c.cerrada {
		c.mu.Unlock()
		return
	}
	quiero := map[string]Fuente{}
	for _, f := range fuentes {
		quiero[f.clave()] = f
	}
	var vivas []*seguida
	tengo := map[string]bool{}
	for _, s := range c.fuentes {
		if _, ok := quiero[s.fuente.clave()]; ok {
			vivas = append(vivas, s)
			tengo[s.fuente.clave()] = true
		} else {
			s.cancel()
		}
	}
	var nuevas []*seguida
	for _, f := range fuentes {
		if tengo[f.clave()] || (f.Archivo == "" && f.Contenedor == "") {
			continue
		}
		if f.Contenedor != "" && c.cfg.Docker == nil {
			continue
		}
		tengo[f.clave()] = true
		ctx, cancel := context.WithCancel(c.ctx)
		s := &seguida{fuente: f, cancel: cancel}
		nuevas = append(nuevas, s)
		vivas = append(vivas, s)
		// Precarga y alta se hacen con el cerrojo tomado para que las líneas de
		// una fuente nueva queden en el anillo antes que cualquier lectura posterior.
		c.wg.Add(1)
		if f.Archivo != "" {
			go c.seguirArchivo(ctx, f, c.precargarLocked(f))
		} else {
			go c.seguirDocker(ctx, f)
		}
	}
	c.fuentes = vivas
	c.mu.Unlock()
}

// Miembros lista las fuentes que se siguen, con lo que llevan en el anillo.
func (c *Coleccion) Miembros() []Miembro {
	c.tocar()
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]Miembro, 0, len(c.fuentes))
	idx := map[string]int{}
	for _, s := range c.fuentes {
		if _, dup := idx[s.fuente.Nombre]; dup {
			continue
		}
		idx[s.fuente.Nombre] = len(out)
		out = append(out, Miembro{Nombre: s.fuente.Nombre, Tipo: s.fuente.Tipo, Origen: s.fuente.origen()})
	}
	for i := 0; i < c.anillo.Len(); i++ {
		l := c.anillo.en(i)
		j, ok := idx[l.Miembro]
		if !ok {
			continue
		}
		out[j].Lineas++
		switch l.Nivel {
		case NivelError:
			out[j].Errores++
		case NivelAviso:
			out[j].Avisos++
		}
	}
	return out
}

// Lectura es lo que devuelve LeerTanda.
type Lectura struct {
	Lineas []Linea
	// Ultimo es el Seq de la última línea del anillo en este momento.
	Ultimo uint64
	// Primero es el Seq de la línea más vieja que queda en el anillo (0 si no hay ninguna).
	Primero uint64
	// Hueco dice que se pidió «desde» un Seq y el anillo ya descartó líneas
	// posteriores a él: entre lo que el cliente ya tenía y la primera línea que se
	// devuelve faltan líneas que no se pueden recuperar (las que cayeron del anillo).
	Hueco bool
}

// LeerTanda devuelve líneas del anillo que pasan el filtro. Con desde == 0 son las
// últimas limite; con desde > 0, las posteriores a ese Seq (hasta limite), y si el
// anillo ya descartó parte de ellas lo dice en Hueco (y en Primero, desde dónde
// hay líneas) para que quien lee sepa que perdió líneas, en vez de creer que la
// tanda es continua.
func (c *Coleccion) LeerTanda(f Filtro, desde uint64, limite int) Lectura {
	c.tocar()
	c.mu.Lock()
	defer c.mu.Unlock()
	if limite <= 0 {
		limite = 500
	}
	r := Lectura{Ultimo: c.anillo.Ultimo(), Primero: c.anillo.Primero()}
	if desde == 0 {
		r.Lineas = c.anillo.Cola(f, limite)
		return r
	}
	r.Lineas = c.anillo.Despues(desde, f, limite)
	// Los Seq del anillo son consecutivos: faltan líneas si la más vieja que queda
	// no es la siguiente a la que el cliente ya vio (y las hubo: desde < Ultimo).
	r.Hueco = r.Primero > 0 && desde < r.Ultimo && r.Primero > desde+1
	return r
}

// Leer es LeerTanda sin el aviso de hueco: las líneas y el Seq de la última.
func (c *Coleccion) Leer(f Filtro, desde uint64, limite int) (lineas []Linea, ultimo uint64) {
	r := c.LeerTanda(f, desde, limite)
	return r.Lineas, r.Ultimo
}

// Suscribir entrega cada línea nueva que pase el filtro. Cancelar la libera.
func (c *Coleccion) Suscribir(f Filtro) (*Suscripcion, func()) {
	c.tocar()
	ch := make(chan Linea, colaBuzon)
	s := &Suscripcion{C: ch, ch: ch, filtro: f}
	c.mu.Lock()
	if c.cerrada {
		close(ch)
		c.mu.Unlock()
		return s, func() {}
	}
	c.subs[s] = struct{}{}
	c.mu.Unlock()
	return s, func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		if _, ok := c.subs[s]; ok {
			delete(c.subs, s)
			close(ch)
		}
		c.ultimoUs = time.Now()
	}
}

// SuscribirYLeer es Suscribir más la cola actual, tomadas bajo el mismo cerrojo:
// ninguna línea cae entre la cola y la suscripción ni se repite (la primera de
// la suscripción tiene Seq mayor que ultimo).
func (c *Coleccion) SuscribirYLeer(f Filtro, cola int) (s *Suscripcion, cancelar func(), lineas []Linea, ultimo uint64) {
	c.tocar()
	ch := make(chan Linea, colaBuzon)
	s = &Suscripcion{C: ch, ch: ch, filtro: f}
	c.mu.Lock()
	if c.cerrada {
		close(ch)
		c.mu.Unlock()
		return s, func() {}, nil, 0
	}
	c.subs[s] = struct{}{}
	lineas, ultimo = c.anillo.Cola(f, cola), c.anillo.Ultimo()
	c.mu.Unlock()
	return s, func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		if _, ok := c.subs[s]; ok {
			delete(c.subs, s)
			close(ch)
		}
		c.ultimoUs = time.Now()
	}, lineas, ultimo
}

// agregar clasifica la línea, la mete al anillo y la reparte a los suscriptores.
func (c *Coleccion) agregar(miembro, texto string, hora time.Time) {
	c.agregarLinea(Linea{Miembro: miembro, Hora: hora, Nivel: Clasificar(texto), Texto: recortar(texto)})
}

func (c *Coleccion) agregarLinea(l Linea) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.agregarLocked(l)
}

func (c *Coleccion) agregarLocked(l Linea) {
	if c.cerrada {
		return
	}
	l = c.anillo.Poner(l)
	for s := range c.subs {
		if !s.filtro.Coincide(l) {
			continue
		}
		select {
		case s.ch <- l:
		default:
			s.perdidas.Add(1)
		}
	}
}

// ------------------------------------------------------------------ archivos

// precargarLocked lee el final del archivo (hasta Precarga bytes), mete sus
// líneas completas al anillo y devuelve desde dónde seguir (una línea a medio
// escribir se deja para la siguiente lectura). Con el cerrojo tomado.
func (c *Coleccion) precargarLocked(f Fuente) (offset int64) {
	fh, err := os.Open(f.Archivo)
	if err != nil {
		return 0 // aún no existe: se lee entero cuando aparezca
	}
	defer fh.Close()
	fi, err := fh.Stat()
	if err != nil {
		return 0
	}
	size := fi.Size()
	ini := max(0, size-int64(c.cfg.precarga()))
	datos := make([]byte, size-ini)
	n, _ := fh.ReadAt(datos, ini)
	datos = datos[:n]
	if ini > 0 { // empezó a mitad de línea: esa primera no está entera
		if i := bytes.IndexByte(datos, '\n'); i >= 0 {
			ini += int64(i) + 1
			datos = datos[i+1:]
		} else {
			return size
		}
	}
	fin := bytes.LastIndexByte(datos, '\n') + 1 // lo que sigue es una línea a medio escribir
	for _, t := range partirLineas(datos[:fin]) {
		c.agregarLocked(Linea{Miembro: f.Nombre, Nivel: Clasificar(t), Texto: recortar(t)})
	}
	return ini + int64(fin)
}

// partirLineas separa texto terminado en salto de línea en líneas, sin el salto
// ni el retorno de carro. Las líneas vacías se conservan.
func partirLineas(b []byte) []string {
	if len(b) == 0 {
		return nil
	}
	s := strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
	for i := range s {
		s[i] = strings.TrimSuffix(s[i], "\r")
	}
	return s
}

// topeLecturaSeguir es lo que se lee de un archivo por sondeo.
const topeLecturaSeguir = 1 << 20

// ticksParaLineaSuelta son los sondeos sin crecimiento tras los que una línea
// sin salto de línea al final se da por completa (un proceso que sale sin
// terminar la última línea).
const ticksParaLineaSuelta = 4

// seguirArchivo lee lo que se agrega al archivo desde off. Soporta que el
// archivo no exista aún y que se trunque.
func (c *Coleccion) seguirArchivo(ctx context.Context, f Fuente, off int64) {
	defer c.wg.Done()
	t := time.NewTicker(c.cfg.sondeo())
	defer t.Stop()
	quietos := 0
	var tamAnterior int64 = -1
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		fi, err := os.Stat(f.Archivo)
		if err != nil {
			continue
		}
		tam := fi.Size()
		if tam < off { // truncado o recreado
			off = 0
		}
		if tam == off {
			quietos = 0
			tamAnterior = tam
			continue
		}
		avance, suelta := c.leerNuevo(f, off, tam-off, quietos >= ticksParaLineaSuelta)
		off += avance
		// Solo cuenta como quieto el sondeo que no leyó nada y en el que el archivo
		// no creció: un archivo grande que se lee por tandas, o un proceso que vuelca
		// por bloques y corta a media línea, siguen avanzando y su cola aún se completa.
		if suelta && avance == 0 && tam == tamAnterior {
			quietos++
		} else {
			quietos = 0
		}
		tamAnterior = tam
	}
}

// leerNuevo lee de off lo disponible (hasta el tope) y agrega las líneas completas. Devuelve
// cuántos bytes consumió y si quedó una línea sin terminar. Con vaciar, la línea
// sin terminar también se consume.
func (c *Coleccion) leerNuevo(f Fuente, off, disponible int64, vaciar bool) (consumido int64, suelta bool) {
	fh, err := os.Open(f.Archivo)
	if err != nil {
		return 0, false
	}
	defer fh.Close()
	buf := make([]byte, min(disponible, topeLecturaSeguir))
	n, _ := fh.ReadAt(buf, off)
	buf = buf[:n]
	if n == 0 {
		return 0, false
	}
	fin := bytes.LastIndexByte(buf, '\n') + 1
	if fin < len(buf) && (vaciar || len(buf)-fin >= maxLinea) {
		fin = len(buf) // la cola suelta se da por línea: terminó de escribirse o es enorme (un corte del tope de lectura no basta: la línea seguiría en el próximo sondeo)
	}
	suelta = fin < len(buf)
	if fin == 0 {
		return 0, suelta
	}
	ahora := time.Now()
	for _, t := range partirLineas(buf[:fin]) {
		c.agregar(f.Nombre, t, ahora)
	}
	return int64(fin), suelta
}

// -------------------------------------------------------------------- docker

// seguirDocker sigue el log de un contenedor. Si la conexión se corta (el
// contenedor se reinició o paró) reintenta con lo posterior a la última línea;
// deja de intentarlo cuando Actualizar retira la fuente.
func (c *Coleccion) seguirDocker(ctx context.Context, f Fuente) {
	defer c.wg.Done()
	var ultima time.Time
	for ctx.Err() == nil {
		o := docker.OpcionesLogs{Seguir: true, Marcas: true}
		if ultima.IsZero() {
			o.Cola = 200
		} else {
			o.Desde = ultima
		}
		rc, err := c.cfg.Docker.Logs(ctx, f.Contenedor, o)
		if err == nil {
			ultima = c.leerDocker(ctx, f, rc, ultima)
			rc.Close()
		} else if ctx.Err() == nil {
			c.log().Debug("seguir el log de un contenedor", "contenedor", f.Nombre, "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(c.cfg.reconexion()):
		}
	}
}

// leerDocker consume el flujo (líneas «<hora> texto») y devuelve la hora de la última línea.
func (c *Coleccion) leerDocker(ctx context.Context, f Fuente, r io.Reader, ultima time.Time) time.Time {
	br := bufio.NewReaderSize(r, 64<<10)
	for ctx.Err() == nil {
		linea, err := lineaLarga(br)
		if len(linea) > 0 || err == nil {
			hora, texto := separarHora(linea)
			if hora.IsZero() || ultima.IsZero() || hora.After(ultima) {
				c.agregar(f.Nombre, texto, hora)
				if !hora.IsZero() {
					ultima = hora
				}
			}
		}
		if err != nil {
			if !errors.Is(err, io.EOF) && ctx.Err() == nil {
				c.log().Debug("leer el log de un contenedor", "contenedor", f.Nombre, "err", err)
			}
			return ultima
		}
	}
	return ultima
}

// lineaLarga lee una línea entera, descartando lo que pase de 4*maxLinea para no
// crecer sin límite con una línea sin fin. Devuelve la línea sin salto de línea.
func lineaLarga(br *bufio.Reader) (string, error) {
	var sb []byte
	for {
		parte, esPrefijo, err := br.ReadLine()
		if len(sb) < 4*maxLinea {
			sb = append(sb, parte...)
		}
		if err != nil {
			return string(sb), err
		}
		if !esPrefijo {
			return string(sb), nil
		}
	}
}

// separarHora separa el prefijo «<RFC3339Nano> » que Docker antepone con timestamps=1.
func separarHora(l string) (time.Time, string) {
	i := strings.IndexByte(l, ' ')
	if i < 20 || i > 40 {
		return time.Time{}, l
	}
	t, err := time.Parse(time.RFC3339Nano, l[:i])
	if err != nil {
		return time.Time{}, l
	}
	return t, l[i+1:]
}

// ------------------------------------------------------------------- búsqueda

// Buscar busca texto literal en los logs del entorno. Los archivos se recorren
// completos (no solo lo que cabe en el anillo); lo que no tiene archivo
// (contenedores de Docker) se busca en el anillo. Las coincidencias salen por
// miembro, en el orden en que se agregaron, y dentro de cada uno en orden de
// aparición.
func (c *Coleccion) Buscar(ctx context.Context, q Consulta) (Resultado, error) {
	if err := q.validar(); err != nil {
		return Resultado{}, err
	}
	c.tocar()
	ini := time.Now()
	limite := q.limite()
	res := Resultado{Coincidencias: []Coincidencia{}}

	c.mu.Lock()
	fuentes := make([]Fuente, 0, len(c.fuentes))
	for _, s := range c.fuentes {
		fuentes = append(fuentes, s.fuente)
	}
	memoria := c.anillo.Todas()
	c.mu.Unlock()

	vistos := map[string]bool{}
	for _, f := range fuentes {
		if q.Miembro != "" && f.Nombre != q.Miembro {
			continue
		}
		if res.Truncado {
			break
		}
		if f.Archivo != "" {
			if vistos[f.Archivo] {
				continue
			}
			vistos[f.Archivo] = true
			if err := buscarEn(ctx, &res, f.Archivo, f.Nombre, q, limite); err != nil {
				return res, err
			}
			continue
		}
		if vistos["m:"+f.Nombre] {
			continue
		}
		vistos["m:"+f.Nombre] = true
		aguja := q.Texto
		if !q.Sensible {
			aguja = string(asciiMinusculas([]byte(q.Texto)))
		}
		for _, l := range memoria {
			if l.Miembro != f.Nombre || !nivelAlcanza(l.Nivel, q.Nivel) || !contieneASCII(l.Texto, aguja, q.Sensible) {
				continue
			}
			if len(res.Coincidencias) >= limite {
				res.Truncado = true
				break
			}
			res.Coincidencias = append(res.Coincidencias, Coincidencia{Miembro: l.Miembro, Seq: l.Seq, Nivel: l.Nivel, Texto: l.Texto})
		}
	}
	res.Ms = float64(time.Since(ini).Microseconds()) / 1000
	return res, nil
}

func asciiMinusculas(b []byte) []byte {
	out := slices.Clone(b)
	minusculasASCII(out, out)
	return out
}
