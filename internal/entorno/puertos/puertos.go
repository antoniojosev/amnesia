// Package puertos es la implementación propia del contrato Puertos: reserva
// puertos de loopback para los entornos y publica sus nombres en el proxy del
// daemon (proxy.go).
//
// Reservar prueba cada candidato abriéndolo de verdad (bind en 127.0.0.1 y en
// ::1) y conectando a él (por si algo escucha en 0.0.0.0/[::], que en macOS el
// bind no delata): lo que esté escuchando, aunque sea de otro programa, no se entrega. El
// orden es: el puerto preferido que pida quien llama, el rango del workspace
// del dueño y, como última opción, el que el sistema asigne con el puerto 0.
// Una sola exclusión mutua recorre candidatos y los anota como reservados antes
// de soltarla, así dos entornos que piden a la vez nunca reciben el mismo puerto
// aunque ninguno haya abierto todavía el suyo.
//
// Las reservas viven en memoria: al reiniciar el daemon lo que importa es lo que
// ya escucha, y eso lo ve el bind. Lo que otro componente ya prometió (las
// reservas por tarjeta de adapters/puertos) entra por Config.Arrendados para no
// pisarlo; ambos reservadores comparten una exclusión mutua (Config.Exclusion).
package puertos

import (
	"context"
	"errors"
	"fmt"
	"net"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/antoniojosev/amnesia/internal/entorno/contratos"
)

var _ contratos.Puertos = (*Propio)(nil)

// Errores de este paquete.
var (
	// ErrSinPuertos: ni el preferido, ni el rango, ni el sistema dieron puertos libres.
	ErrSinPuertos = errors.New("no hay puertos libres para el entorno")
	// ErrHostInvalido: el nombre a publicar no es <slug>.localhost con un slug válido.
	ErrHostInvalido = errors.New("host inválido: se espera <slug>.localhost")
	// ErrSlugEnUso: otro dueño ya tiene entorno con el mismo slug (p. ej. dos
	// workspaces con la misma tarjeta, o ids que solo difieren en mayúsculas):
	// compartirían <slug>.localhost y uno podría publicarse hacia el puerto del otro.
	ErrSlugEnUso = errors.New("otro entorno ya usa ese nombre")
	// ErrNoPertenece: el puerto no es de ningún entorno con ese slug, así que
	// el proxy no lo alcanzará.
	ErrNoPertenece = errors.New("el puerto no pertenece al entorno")
)

// maxPorReserva acota cuántos puertos se piden de una vez.
const maxPorReserva = 256

// Slug válido: una etiqueta DNS en minúsculas (kebab). Es lo que va antes de
// «.localhost» y entre «/e/» y la siguiente barra.
var slugRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// slugsReservados nunca son de un entorno: amnesia.localhost es el origen de
// confianza de la interfaz (proteger lo acepta en escrituras) y una app ajena
// ahí heredaría esa confianza.
var slugsReservados = []string{"amnesia", "localhost"}

// SlugValido dice si s sirve de nombre de entorno en el proxy.
func SlugValido(s string) bool {
	return slugRe.MatchString(s) && !slices.Contains(slugsReservados, s)
}

// Dueño arma el dueño de una reserva: amnesia/<workspace>/<tarjeta>.
func Dueño(workspace, tarjeta string) string {
	return "amnesia/" + workspace + "/" + tarjeta
}

// WorkspaceDe devuelve el workspace de un dueño con la forma
// amnesia/<workspace>/<tarjeta>; cualquier otro dueño no tiene workspace.
func WorkspaceDe(dueño string) string {
	p := strings.Split(dueño, "/")
	if len(p) == 3 && p[0] == "amnesia" {
		return p[1]
	}
	return ""
}

// SlugDe devuelve el slug del entorno de un dueño: el último segmento
// (la tarjeta) en minúsculas, p. ej. amnesia/nub/NUB-144 → nub-144.
func SlugDe(dueño string) string {
	i := strings.LastIndex(dueño, "/")
	return strings.ToLower(dueño[i+1:])
}

// Config ajusta a Propio. Todo es opcional.
type Config struct {
	// Rangos da el rango preferido (ambos inclusive) de un workspace.
	Rangos func(workspace string) (desde, hasta int, ok bool)
	// Arrendados lista los puertos que otro componente ya prometió y que no
	// hay que entregar aunque aún no escuchen.
	Arrendados func(ctx context.Context) []int
	// Arrendatario dice de qué workspace es la reserva por tarjeta cuyo slug es
	// el dado (ok=false si ninguna lo tiene; workspace "" si no se sabe de uno
	// solo). Reservar rechaza (ErrSlugEnUso) un entorno cuyo slug es el de la
	// tarjeta de otro workspace: compartirían <slug>.localhost y, como el proxy
	// consulta primero a Propio, el entorno taparía el puerto de esa tarjeta.
	Arrendatario func(ctx context.Context, slug string) (workspace string, ok bool)
	// Pertenece amplía qué puertos son de un entorno al publicar y al enrutar
	// (p. ej. los que el descubrimiento observó en él). Además cuentan siempre
	// los reservados por un dueño con ese slug.
	Pertenece func(slug string, puerto int) bool
	// Exclusion, si no es nil, se toma durante todo Reservar. Es la exclusión
	// mutua que Propio comparte con el otro reservador de puertos (las reservas
	// por tarjeta): sin ella, el otro puede haber elegido un puerto que aún no
	// confirma y Propio, que no lo ve, se lo entregaría a un entorno.
	Exclusion sync.Locker
	// Libre decide si un puerto se puede abrir ahora (nil = bind real). Es para pruebas.
	Libre func(puerto int) bool
	// Efimero pide un puerto al sistema (nil = bind en el puerto 0). Es para pruebas.
	Efimero func() (int, error)
}

// Propio reserva puertos y guarda las rutas host → puerto del proxy. Su valor
// cero no sirve: se crea con Nuevo.
type Propio struct {
	cfg Config

	mu       sync.Mutex
	reservas map[string][]int // dueño → puertos
	rutas    map[string]int   // slug → puerto principal
}

// Nuevo crea el reservador.
func Nuevo(cfg Config) *Propio {
	if cfg.Libre == nil {
		cfg.Libre = libre
	}
	if cfg.Efimero == nil {
		cfg.Efimero = efimero
	}
	return &Propio{cfg: cfg, reservas: map[string][]int{}, rutas: map[string]int{}}
}

// Reservar da n puertos libres al dueño: primero el preferido (0 = ninguno),
// luego el rango de su workspace y, si ahí no queda, los que asigne el sistema.
// Si no se consiguen los n, no se reserva ninguno.
func (p *Propio) Reservar(ctx context.Context, dueño string, n, preferido int) ([]int, error) {
	if dueño == "" {
		return nil, errors.New("reservar puertos: falta el dueño")
	}
	if n < 1 || n > maxPorReserva {
		return nil, fmt.Errorf("reservar puertos: n debe estar entre 1 y %d, no %d", maxPorReserva, n)
	}
	if p.cfg.Exclusion != nil {
		p.cfg.Exclusion.Lock()
		defer p.cfg.Exclusion.Unlock()
	}
	p.mu.Lock()
	defer p.mu.Unlock()

	// El slug del dueño es el nombre público del entorno: no puede ser de otro.
	slug := SlugDe(dueño)
	for d := range p.reservas {
		if d != dueño && SlugDe(d) == slug {
			return nil, fmt.Errorf("%w: %q ya es de %q", ErrSlugEnUso, slug, d)
		}
	}
	if p.cfg.Arrendatario != nil {
		if ws, ok := p.cfg.Arrendatario(ctx, slug); ok && ws != WorkspaceDe(dueño) {
			return nil, fmt.Errorf("%w: %q ya es la tarjeta reservada de otro workspace", ErrSlugEnUso, slug)
		}
	}

	tomados := map[int]bool{}
	for _, ps := range p.reservas {
		for _, x := range ps {
			tomados[x] = true
		}
	}
	if p.cfg.Arrendados != nil {
		for _, x := range p.cfg.Arrendados(ctx) {
			tomados[x] = true
		}
	}
	out := make([]int, 0, n)
	tomar := func(c int) bool {
		if c < 1 || c > 65535 || tomados[c] || !p.cfg.Libre(c) {
			return false
		}
		tomados[c] = true
		out = append(out, c)
		return true
	}

	if preferido > 0 {
		tomar(preferido)
	}
	if p.cfg.Rangos != nil {
		if desde, hasta, ok := p.cfg.Rangos(WorkspaceDe(dueño)); ok && desde >= 1 && hasta <= 65535 {
			for c := desde; c <= hasta && len(out) < n; c++ {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				tomar(c)
			}
		}
	}
	// Última opción: lo que el sistema asigne. Un puerto efímero puede repetirse
	// o estar tomado, así que se reintenta un número acotado de veces.
	for intentos := 0; len(out) < n && intentos < 20+4*n; intentos++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if c, err := p.cfg.Efimero(); err == nil {
			tomar(c)
		}
	}
	if len(out) < n {
		return nil, ErrSinPuertos
	}
	p.reservas[dueño] = append(p.reservas[dueño], out...)
	return slices.Clone(out), nil
}

// Liberar suelta los puertos del dueño y las rutas que dependían de ellos
// (idempotente).
func (p *Propio) Liberar(_ context.Context, dueño string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.reservas, dueño)
	for slug, puerto := range p.rutas {
		if !p.perteneceLocked(slug, puerto) {
			delete(p.rutas, slug)
		}
	}
	return nil
}

// Soltar devuelve al sistema algunos de los puertos del dueño sin tocar el
// resto de sus reservas ni sus rutas, salvo las que dependían de ellos. Lo usa
// quien reservó de más o se arrepintió de uno (p. ej. el adaptador de pm cuando
// pm tiene ya ese puerto en otro arriendo). Un puerto que no es del dueño se ignora.
func (p *Propio) Soltar(dueño string, puertos ...int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	actuales := p.reservas[dueño]
	restantes := actuales[:0:0]
	for _, x := range actuales {
		if !slices.Contains(puertos, x) {
			restantes = append(restantes, x)
		}
	}
	if len(restantes) == 0 {
		delete(p.reservas, dueño)
	} else {
		p.reservas[dueño] = restantes
	}
	for slug, puerto := range p.rutas {
		if !p.perteneceLocked(slug, puerto) {
			delete(p.rutas, slug)
		}
	}
}

// Publicar hace que <slug>.localhost (y /e/<slug>/) llegue a puerto en
// loopback. Solo se publica un puerto que pertenece al entorno del slug.
func (p *Propio) Publicar(_ context.Context, host string, puerto int) error {
	slug, ok := SlugDeHost(host)
	if !ok {
		return fmt.Errorf("%w: %q", ErrHostInvalido, host)
	}
	if puerto < 1 || puerto > 65535 {
		return fmt.Errorf("puerto %d fuera de rango", puerto)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.perteneceLocked(slug, puerto) {
		return fmt.Errorf("%w: %d en %q", ErrNoPertenece, puerto, slug)
	}
	p.rutas[slug] = puerto
	return nil
}

// Destino devuelve el puerto publicado de un slug. Si el puerto dejó de ser del
// entorno (se liberó), la ruta se descarta. Implementa Destinos.
func (p *Propio) Destino(slug string) (int, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	puerto, ok := p.rutas[slug]
	if !ok {
		return 0, false
	}
	if !p.perteneceLocked(slug, puerto) {
		delete(p.rutas, slug)
		return 0, false
	}
	return puerto, true
}

// Reservados devuelve los puertos que tiene el dueño.
func (p *Propio) Reservados(dueño string) []int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.reservas[dueño])
}

// Todos devuelve todos los puertos reservados, de cualquier dueño.
func (p *Propio) Todos() []int {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []int
	for _, ps := range p.reservas {
		out = append(out, ps...)
	}
	return out
}

func (p *Propio) perteneceLocked(slug string, puerto int) bool {
	for d, ps := range p.reservas {
		if SlugDe(d) == slug && slices.Contains(ps, puerto) {
			return true
		}
	}
	return p.cfg.Pertenece != nil && p.cfg.Pertenece(slug, puerto)
}

// SlugDeHost extrae el slug de «<slug>.localhost» (con o sin puerto, sin
// distinguir mayúsculas). ok=false si no es un nombre de entorno válido.
func SlugDeHost(host string) (string, bool) {
	host = strings.ToLower(strings.TrimSuffix(soloHost(host), "."))
	slug, ok := strings.CutSuffix(host, ".localhost")
	if !ok || !SlugValido(slug) {
		return "", false
	}
	return slug, true
}

func soloHost(hostport string) string {
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		return h
	}
	return hostport
}

// timeoutConexion es lo que espera libre a que un puerto de loopback conteste.
// En loopback responder o rechazar es inmediato; si no, no cuenta como ocupado.
const timeoutConexion = 250 * time.Millisecond

// libre dice si nadie usa el puerto en loopback: se puede abrir (bind) y nadie
// contesta en él (conexión).
func libre(puerto int) bool { return libreCon(puerto, libreBind, escucha) }

// libreCon separa las dos comprobaciones para poder probarlas por separado.
func libreCon(puerto int, bind, conecta func(int) bool) bool {
	return bind(puerto) && !conecta(puerto)
}

// libreBind comprueba por bind que se puede abrir el puerto en 127.0.0.1 y ::1.
// Abre y cierra de inmediato, así que solo es válido en ese instante: Reservar
// lo compensa llevando la cuenta de lo que ya entregó.
func libreBind(puerto int) bool {
	l, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(puerto)))
	if err != nil {
		return false
	}
	l.Close()
	// Apps que escuchan solo en ::1 (Node resuelve «localhost» así). Si el host
	// no tiene IPv6 el bind falla por otra causa y no cuenta como ocupado.
	l6, err := net.Listen("tcp6", net.JoinHostPort("::1", strconv.Itoa(puerto)))
	if err != nil {
		return !errors.Is(err, syscall.EADDRINUSE)
	}
	l6.Close()
	return true
}

// escucha dice si algo contesta en 127.0.0.1:puerto o [::1]:puerto. El bind no
// basta en macOS/BSD: Go activa SO_REUSEADDR y ahí abrir una dirección concreta
// funciona aunque otro proceso escuche en 0.0.0.0:<p> o [::]:<p> (Docker
// Desktop, un servidor de desarrollo en «*»). Conectar sí lo delata.
func escucha(puerto int) bool {
	d := net.Dialer{Timeout: timeoutConexion}
	for _, h := range []string{"127.0.0.1", "::1"} {
		c, err := d.Dial("tcp", net.JoinHostPort(h, strconv.Itoa(puerto)))
		if err == nil {
			c.Close()
			return true
		}
	}
	return false
}

// efimero pide al sistema un puerto libre de loopback.
func efimero() (int, error) {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}
