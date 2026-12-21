package datos

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"slices"
	"sort"
	"sync"
	"time"
)

// Gestor lleva las conexiones, la escritura activada y las fotos de cada
// entorno. La clave de entorno es opaca para este paquete (la pone quien lo usa:
// workspace o tablero y tarjeta). Todo vive en memoria y nada de ello se
// persiste: ver la documentación del paquete.
type Gestor struct {
	// Ahora da la hora (nil: time.Now); se fija en las pruebas.
	Ahora func() time.Time
	// PlazoEscritura es lo que dura la escritura activada de un entorno (0: PlazoEscrituraPorDefecto).
	PlazoEscritura time.Duration
	// PlazoSentencia es lo que puede tardar una sentencia de escritura (0: PlazoPorDefecto).
	PlazoSentencia time.Duration

	mu       sync.Mutex
	entornos map[string]*entorno
	pend     map[string]confirmacion // por código
	cerrado  bool
}

type entorno struct {
	conexiones map[string]*Conexion
	escritura  time.Time // hasta cuándo está activada la escritura (cero: apagada)
	fotos      []Foto
}

// confirmacion es una sentencia que espera su código.
type confirmacion struct {
	clave, conexion string
	// c es la conexión a la que se pidió: una con el mismo nombre que la
	// reemplace no hereda el código.
	c      *Conexion
	huella [sha256.Size]byte
	caduca time.Time
}

const maxPendientes = 256

func (g *Gestor) ahora() time.Time {
	if g.Ahora != nil {
		return g.Ahora()
	}
	return time.Now()
}

func (g *Gestor) plazoEscritura() time.Duration {
	if g.PlazoEscritura > 0 {
		return g.PlazoEscritura
	}
	return PlazoEscrituraPorDefecto
}

func (g *Gestor) plazoSentencia() time.Duration {
	if g.PlazoSentencia > 0 {
		return g.PlazoSentencia
	}
	return PlazoPorDefecto
}

// entornoDe devuelve el entorno de la clave. Con crear, lo crea. Llamar con g.mu tomado.
func (g *Gestor) entornoDe(clave string, crear bool) *entorno {
	e := g.entornos[clave]
	if e == nil && crear {
		if g.entornos == nil {
			g.entornos = map[string]*entorno{}
		}
		e = &entorno{conexiones: map[string]*Conexion{}}
		g.entornos[clave] = e
	}
	return e
}

func (e *entorno) escribiendo(ahora time.Time) bool {
	return !e.escritura.IsZero() && ahora.Before(e.escritura)
}

// Registrar abre una conexión y la deja en el entorno con su nombre (si ya había
// una con ese nombre, la cierra y la reemplaza). Devuelve lo que se puede decir de ella.
func (g *Gestor) Registrar(ctx context.Context, clave string, s Spec) (Info, error) {
	g.mu.Lock()
	if g.cerrado {
		g.mu.Unlock()
		return Info{}, ErrCerrado
	}
	if e := g.entornoDe(clave, false); e != nil && e.conexiones[s.Nombre] == nil && len(e.conexiones) >= MaxConexiones {
		g.mu.Unlock()
		return Info{}, fmt.Errorf("%w (máximo %d)", ErrMuchas, MaxConexiones)
	}
	g.mu.Unlock()

	c, err := Abrir(ctx, s) // sin el cerrojo: conectar puede tardar
	if err != nil {
		return Info{}, err
	}
	g.mu.Lock()
	if g.cerrado {
		g.mu.Unlock()
		c.Cerrar()
		return Info{}, ErrCerrado
	}
	e := g.entornoDe(clave, true)
	viejo := e.conexiones[s.Nombre]
	if viejo == nil && len(e.conexiones) >= MaxConexiones {
		g.mu.Unlock()
		c.Cerrar()
		return Info{}, fmt.Errorf("%w (máximo %d)", ErrMuchas, MaxConexiones)
	}
	e.conexiones[s.Nombre] = c
	if viejo != nil {
		// Lo ligado a la conexión reemplazada no vale para la nueva (puede ser otra
		// base): sus confirmaciones pendientes, como al quitarla.
		g.soltarPendientesDe(clave, s.Nombre)
	}
	g.mu.Unlock()
	if viejo != nil {
		viejo.Cerrar()
	}
	return c.Info(), nil
}

// Quitar cierra y olvida una conexión.
func (g *Gestor) Quitar(clave, nombre string) error {
	g.mu.Lock()
	e := g.entornoDe(clave, false)
	var c *Conexion
	if e != nil {
		c = e.conexiones[nombre]
		delete(e.conexiones, nombre)
	}
	if c != nil { // sus confirmaciones pendientes ya no valen
		g.soltarPendientesDe(clave, nombre)
	}
	g.mu.Unlock()
	if c == nil {
		return fmt.Errorf("%w: no hay una conexión %q", ErrNoExiste, nombre)
	}
	c.Cerrar()
	return nil
}

// Soltar cierra los archivos de una conexión sin olvidarla: sigue registrada,
// pero no responde (ErrCerrado) hasta que se vuelva a Registrar con el mismo
// nombre. Es para cambiar por debajo el archivo de una base (volver a una copia):
// una conexión de solo lectura no puede hacer el checkpoint de un -wal, y con
// el archivo abierto el -wal rancio seguiría ahí. Soltar una que no existe no
// es un error.
func (g *Gestor) Soltar(clave, nombre string) {
	g.mu.Lock()
	var c *Conexion
	if e := g.entornoDe(clave, false); e != nil {
		c = e.conexiones[nombre]
	}
	if c != nil { // sus confirmaciones pendientes ya no valen
		g.soltarPendientesDe(clave, nombre)
	}
	g.mu.Unlock()
	if c != nil {
		c.Cerrar()
	}
}

// Estado devuelve las conexiones del entorno y si la escritura está activada.
func (g *Gestor) Estado(clave string) Estado {
	g.mu.Lock()
	defer g.mu.Unlock()
	st := Estado{Conexiones: []Info{}}
	e := g.entornoDe(clave, false)
	if e == nil {
		return st
	}
	if ahora := g.ahora(); e.escribiendo(ahora) {
		hasta := e.escritura
		st.Escritura, st.EscrituraHasta = true, &hasta
	}
	for _, c := range e.conexiones {
		st.Conexiones = append(st.Conexiones, c.Info())
	}
	sort.Slice(st.Conexiones, func(i, j int) bool { return st.Conexiones[i].Nombre < st.Conexiones[j].Nombre })
	return st
}

// ActivarEscritura activa o apaga la escritura del entorno. Activada, se apaga
// sola pasado PlazoEscritura. Apagarla anula los códigos de confirmación pendientes.
func (g *Gestor) ActivarEscritura(clave string, activa bool) (Estado, error) {
	g.mu.Lock()
	if g.cerrado {
		g.mu.Unlock()
		return Estado{}, ErrCerrado
	}
	e := g.entornoDe(clave, true)
	if activa {
		e.escritura = g.ahora().Add(g.plazoEscritura())
	} else {
		e.escritura = time.Time{}
		g.soltarPendientes(clave)
	}
	g.mu.Unlock()
	return g.Estado(clave), nil
}

// soltarPendientes borra los códigos de confirmación del entorno. Con g.mu tomado.
func (g *Gestor) soltarPendientes(clave string) {
	for k, p := range g.pend {
		if p.clave == clave {
			delete(g.pend, k)
		}
	}
}

// soltarPendientesDe borra los códigos de una conexión del entorno. Con g.mu tomado.
func (g *Gestor) soltarPendientesDe(clave, nombre string) {
	for k, p := range g.pend {
		if p.clave == clave && p.conexion == nombre {
			delete(g.pend, k)
		}
	}
}

func (g *Gestor) conexion(clave, nombre string) (*Conexion, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.cerrado {
		return nil, ErrCerrado
	}
	if e := g.entornoDe(clave, false); e != nil {
		if c := e.conexiones[nombre]; c != nil {
			return c, nil
		}
	}
	return nil, fmt.Errorf("%w: no hay una conexión %q en este entorno", ErrNoExiste, nombre)
}

// Consultar ejecuta una sentencia de solo lectura.
func (g *Gestor) Consultar(ctx context.Context, clave, nombre, sentencia string, o OpcionesConsulta) (Resultado, error) {
	c, err := g.conexion(clave, nombre)
	if err != nil {
		return Resultado{}, err
	}
	return c.Consultar(ctx, sentencia, o)
}

// Tablas lista las tablas y vistas de la conexión.
func (g *Gestor) Tablas(ctx context.Context, clave, nombre string) ([]Tabla, error) {
	c, err := g.conexion(clave, nombre)
	if err != nil {
		return nil, err
	}
	return c.Tablas(ctx)
}

// Muestra devuelve las primeras filas de una tabla.
func (g *Gestor) Muestra(ctx context.Context, clave, nombre, esquema, tabla string, limite int) (Resultado, error) {
	c, err := g.conexion(clave, nombre)
	if err != nil {
		return Resultado{}, err
	}
	return c.Muestra(ctx, esquema, tabla, limite)
}

func huella(sentencia string) [sha256.Size]byte { return sha256.Sum256([]byte(sentencia)) }

// Escribir ejecuta una sentencia que puede escribir, con confirmación por sentencia.
//
// Con la escritura apagada devuelve ErrEscrituraInactiva sin tocar la base. Con
// ella activada y sin código de confirmación, no ejecuta nada: devuelve un
// Pendiente con el código de un solo uso, ligado a esta conexión y a este texto
// exacto, que dura PlazoConfirmacion. Con el código, ejecuta la misma sentencia
// y lo gasta. Un código de otra sentencia, ya gastado o caducado es
// ErrConfirmacion.
func (g *Gestor) Escribir(ctx context.Context, clave, nombre, sentencia, codigo string) (*Escritura, *Pendiente, error) {
	if err := sentenciaValida(sentencia); err != nil {
		return nil, nil, err
	}
	c, err := g.conexion(clave, nombre)
	if err != nil {
		return nil, nil, err
	}
	if c.Info().SoloLectura {
		return nil, nil, ErrSoloLectura
	}
	ahora := g.ahora()
	h := huella(sentencia)

	g.mu.Lock()
	e := g.entornoDe(clave, false)
	if e == nil || !e.escribiendo(ahora) {
		g.mu.Unlock()
		return nil, nil, ErrEscrituraInactiva
	}
	if e.conexiones[nombre] != c { // la quitaron o la reemplazaron tras elegirla
		g.mu.Unlock()
		return nil, nil, fmt.Errorf("%w: la conexión %q cambió; vuelve a pedir la sentencia", ErrNoExiste, nombre)
	}
	if codigo == "" {
		p, err := g.pendiente(clave, nombre, c, sentencia, h, ahora)
		g.mu.Unlock()
		return nil, p, err
	}
	p, ok := g.pend[codigo]
	delete(g.pend, codigo) // de un solo uso, salga bien o mal
	g.mu.Unlock()
	if !ok || p.clave != clave || p.conexion != nombre || p.c != c || !ahora.Before(p.caduca) ||
		subtle.ConstantTimeCompare(p.huella[:], h[:]) != 1 {
		return nil, nil, fmt.Errorf("%w: pide otra para esta sentencia", ErrConfirmacion)
	}
	res, err := c.escribir(ctx, sentencia, g.plazoSentencia())
	if err != nil {
		return nil, nil, err
	}
	return &res, nil, nil
}

// pendiente crea el código de confirmación de una sentencia. Con g.mu tomado.
func (g *Gestor) pendiente(clave, nombre string, c *Conexion, sentencia string, h [sha256.Size]byte, ahora time.Time) (*Pendiente, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return nil, err
	}
	codigo := hex.EncodeToString(b[:])
	if g.pend == nil {
		g.pend = map[string]confirmacion{}
	}
	for k, p := range g.pend { // fuera lo caducado
		if !ahora.Before(p.caduca) {
			delete(g.pend, k)
		}
	}
	for len(g.pend) >= maxPendientes { // lleno: se suelta el que caduca antes
		var viejo string
		for k, p := range g.pend {
			if viejo == "" || p.caduca.Before(g.pend[viejo].caduca) {
				viejo = k
			}
		}
		delete(g.pend, viejo)
	}
	caduca := ahora.Add(PlazoConfirmacion)
	g.pend[codigo] = confirmacion{clave: clave, conexion: nombre, c: c, huella: h, caduca: caduca}
	return &Pendiente{Confirmacion: codigo, Conexion: nombre, Sentencia: sentencia, Caduca: caduca.UTC()}, nil
}

// Foto saca una foto de la base y la guarda (las MaxFotos últimas) con un id.
func (g *Gestor) Foto(ctx context.Context, clave, nombre string, consultas []string) (Foto, error) {
	c, err := g.conexion(clave, nombre)
	if err != nil {
		return Foto{}, err
	}
	f, err := c.Tomar(ctx, consultas)
	if err != nil {
		return Foto{}, err
	}
	var b [6]byte
	if _, err := rand.Read(b[:]); err != nil {
		return Foto{}, err
	}
	f.ID = hex.EncodeToString(b[:])
	f.origen = c
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.cerrado {
		return Foto{}, ErrCerrado
	}
	e := g.entornoDe(clave, true)
	if e.conexiones[nombre] != c { // la quitaron o la reemplazaron mientras se tomaba
		return Foto{}, fmt.Errorf("%w: la conexión %q cambió mientras se tomaba la foto", ErrNoExiste, nombre)
	}
	e.fotos = append(e.fotos, f)
	if len(e.fotos) > MaxFotos {
		e.fotos = slices.Clone(e.fotos[len(e.fotos)-MaxFotos:])
	}
	return f, nil
}

// Fotos lista las fotos guardadas del entorno, la más reciente primero.
func (g *Gestor) Fotos(clave string) []Foto {
	g.mu.Lock()
	defer g.mu.Unlock()
	e := g.entornoDe(clave, false)
	if e == nil {
		return []Foto{}
	}
	out := slices.Clone(e.fotos)
	slices.Reverse(out)
	if out == nil {
		out = []Foto{}
	}
	return out
}

func (g *Gestor) foto(clave, id string) (Foto, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if e := g.entornoDe(clave, false); e != nil {
		for _, f := range e.fotos {
			if f.ID == id {
				return f, nil
			}
		}
	}
	return Foto{}, fmt.Errorf("%w: no hay una foto %q (se conservan las últimas %d)", ErrNoExiste, id, MaxFotos)
}

// Detalle devuelve una foto guardada.
func (g *Gestor) Detalle(clave, id string) (Foto, error) { return g.foto(clave, id) }

// Comparada es el resultado de comparar una foto con el estado de ahora.
type Comparada struct {
	Antes      Foto       `json:"antes"`
	Despues    Foto       `json:"despues"`
	Diferencia Diferencia `json:"diferencia"`
}

// Comparar toma una foto nueva con las mismas consultas de una guardada y las compara.
// La nueva no se guarda.
func (g *Gestor) Comparar(ctx context.Context, clave, nombre, id string) (Comparada, error) {
	antes, err := g.foto(clave, id)
	if err != nil {
		return Comparada{}, err
	}
	if antes.Conexion != nombre {
		return Comparada{}, fmt.Errorf("%w: la foto %q es de la conexión %q", ErrNoExiste, id, antes.Conexion)
	}
	c, err := g.conexion(clave, nombre)
	if err != nil {
		return Comparada{}, err
	}
	if antes.origen != c { // el nombre se reutilizó para otra conexión: otra base, quizá
		return Comparada{}, fmt.Errorf("%w: la conexión %q se registró de nuevo después de la foto %q; saca otra foto", ErrNoExiste, nombre, id)
	}
	consultas := make([]string, len(antes.Consultas))
	for i, q := range antes.Consultas {
		consultas[i] = q.SQL
	}
	despues, err := c.Tomar(ctx, consultas)
	if err != nil {
		return Comparada{}, err
	}
	return Comparada{Antes: antes, Despues: despues, Diferencia: Diferir(antes, despues)}, nil
}

// MaxEspera es lo más que Alrededor espera tras la petición antes de la foto de después.
const MaxEspera = 10 * time.Second

// Alrededor saca una foto, ejecuta peticion (lo que sea que toque la base: una
// petición a la app por el proxy, una repetición del inspector) y saca otra con
// las mismas consultas; devuelve las dos y lo que cambió. Si peticion falla, la
// foto de después se toma igual (pudo cambiar algo antes de fallar) y el
// fallo va en ErrPeticion. espera es el tiempo que se deja pasar entre la
// respuesta y la foto de después, por si la app escribe en segundo plano.
func (g *Gestor) Alrededor(ctx context.Context, clave, nombre string, consultas []string, espera time.Duration, peticion func(context.Context) error) (*Alrededor, error) {
	if espera < 0 || espera > MaxEspera {
		return nil, fmt.Errorf("%w: espera fuera de rango (hasta %s)", ErrSentencia, MaxEspera)
	}
	c, err := g.conexion(clave, nombre)
	if err != nil {
		return nil, err
	}
	antes, err := c.Tomar(ctx, consultas)
	if err != nil {
		return nil, err
	}
	var errPeticion error
	if peticion != nil {
		errPeticion = peticion(ctx)
	}
	if espera > 0 {
		select {
		case <-time.After(espera):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	despues, err := c.Tomar(ctx, consultas)
	if err != nil {
		return nil, err
	}
	r := &Alrededor{Antes: antes, Despues: despues, Diferencia: Diferir(antes, despues)}
	if errPeticion != nil {
		r.ErrPeticion = errPeticion.Error()
	}
	return r, nil
}

// Alrededor es el antes y el después de una petición.
type Alrededor struct {
	Antes      Foto       `json:"antes"`
	Despues    Foto       `json:"despues"`
	Diferencia Diferencia `json:"diferencia"`
	// ErrPeticion dice por qué falló la petición, si falló.
	ErrPeticion string `json:"error_peticion,omitempty"`
}

// Olvidar cierra todo lo del entorno: conexiones, fotos, escritura y confirmaciones.
func (g *Gestor) Olvidar(clave string) {
	g.mu.Lock()
	e := g.entornos[clave]
	delete(g.entornos, clave)
	g.soltarPendientes(clave)
	g.mu.Unlock()
	if e == nil {
		return
	}
	for _, c := range e.conexiones {
		c.Cerrar()
	}
}

// Cerrar cierra todas las conexiones; después nada se puede registrar ni consultar.
func (g *Gestor) Cerrar() {
	g.mu.Lock()
	g.cerrado = true
	es := g.entornos
	g.entornos, g.pend = nil, nil
	g.mu.Unlock()
	for _, e := range es {
		for _, c := range e.conexiones {
			c.Cerrar()
		}
	}
}
