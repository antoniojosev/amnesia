// Package contratos define lo que el entorno de una tarjeta necesita del
// sistema: descubrir qué corre, ejecutar procesos, reservar puertos, saber de
// errores y manejar secretos. Cada contrato tiene una implementación propia que
// funciona sola; adaptadores opcionales (pm, trapline, kip) o proveedores por
// comando pueden sustituirla sin tocar el núcleo.
//
// El paquete solo declara interfaces y tipos. Los dobles para pruebas están en
// el subpaquete fakes.
package contratos

import (
	"context"
	"errors"
	"io"
	"time"

	"github.com/antoniojosev/amnesia/internal/domain"
)

// ErrNoSoportado lo devuelve un adaptador que no sabe hacer algo (por ejemplo,
// un proveedor de secretos que no puede compartir). Quien llama degrada.
var ErrNoSoportado = errors.New("operación no soportada por este proveedor")

// ErrNoEncontrado lo devuelve una unidad, proyecto o link que no existe.
var ErrNoEncontrado = errors.New("no encontrado")

// ---------------------------------------------------------------- Descubrir

// Busqueda dice qué cuenta como parte del entorno de una tarjeta.
type Busqueda struct {
	// Raices son los PIDs de las terminales de la tarjeta: cuentan ellos y todos sus descendientes.
	Raices []int
	// Worktrees son las carpetas de la tarjeta (una por repo): cuenta todo proceso cuyo cwd esté dentro.
	Worktrees []string
	// Etiqueta es el valor de la etiqueta amnesia.tarjeta de los contenedores de la tarjeta.
	Etiqueta string
	// Entorno es el slug del entorno de la tarjeta (nub-144): cuenta todo proceso
	// que lleve AMNESIA_ENV=<slug> en su entorno, aunque no descienda de una
	// terminal ni esté en el worktree (lo que una receta deja vivo con setsid).
	// Solo se puede leer el entorno de los procesos propios y, fuera de Linux, a
	// veces ni eso: Observar lo declara en Avisos y queda la pertenencia por carpeta.
	Entorno string
	// Workspace es el workspace de la tarjeta. Con Entorno puesto, un proceso
	// marcado con AMNESIA_ENV=<slug> solo cuenta si además lleva
	// AMNESIA_WORKSPACE=<workspace>: dos workspaces pueden tener el mismo slug
	// (nub-144) y no deben adoptarse los procesos entre sí. Vacío: no se comprueba.
	Workspace string
	// Puertos son los puertos reservados para la tarjeta: cuenta lo que escuche ahí.
	Puertos []int
	// Dueño es el dueño de la tarjeta (amnesia/<workspace>/<tarjeta>). Lo usa un
	// gestor de procesos que atribuye lo que lanzó (pm) para reconocer lo suyo
	// aunque no descienda de la terminal ni esté en el worktree.
	Dueño string
	// Excluir son PIDs que nunca cuentan (el propio daemon).
	Excluir []int
	// Espera es el tope de cada sondeo HTTP para saber si un puerto sirve HTML (0 = 800 ms).
	Espera time.Duration
}

// Descubrir observa lo que la tarjeta tiene corriendo, sin importar quién lo lanzó.
type Descubrir interface {
	// Miembros devuelve los procesos y contenedores de la búsqueda con sus
	// puertos en escucha. Lo que el host no permite observar (sin /proc, sin
	// Docker) no es un error: simplemente no aparece.
	Miembros(ctx context.Context, b Busqueda) ([]domain.Miembro, error)
}

// Observacion es el resultado de Observar: los miembros y lo que este host no
// permitió observar (sin /proc, sin Docker, sin lsof…), en frases para la persona.
type Observacion struct {
	Miembros []domain.Miembro
	Avisos   []string
}

// Observador es un Descubrir que además declara qué no pudo ver. Es opcional:
// quien consume un Descubrir lo usa si la implementación lo ofrece.
type Observador interface {
	Descubrir
	Observar(ctx context.Context, b Busqueda) (Observacion, error)
}

// ----------------------------------------------------------------- Ejecutar

// Compose describe un entorno de varios servicios sobre Docker Compose.
type Compose struct {
	Archivos  []string // compose.yaml y overrides, en orden
	Proyecto  string   // -p amnesia-<ws>-<slug>
	Servicios []string // vacío = todos
}

// Spec es lo que hay que arrancar.
type Spec struct {
	Nombre  string
	Dir     string
	Cmd     []string // programa y argumentos; nunca texto armado con entrada de la persona
	Env     map[string]string
	Limites domain.Limites
	Log     string // archivo donde van stdout y stderr
	Dueño   string // quien lo pidió, p. ej. amnesia/<ws>/<tarjeta>
	Compose *Compose
}

// Unidad identifica lo que arrancó Ejecutar.
type Unidad struct {
	ID      string
	PIDs    []int
	Puertos []int
	Log     string
	// Avisos son frases para la persona sobre lo que no se pudo aplicar, p. ej.
	// un límite de recursos que este host no soporta. La unidad arrancó igual.
	Avisos []string
}

// Estado de una unidad.
type Estado struct {
	Vivo   bool
	PIDs   []int
	Salida *int // código de salida si ya terminó
	Desde  time.Time
}

// Ejecutar arranca y supervisa procesos.
type Ejecutar interface {
	Arrancar(ctx context.Context, s Spec) (Unidad, error)
	Parar(ctx context.Context, unidad string) error
	Estado(ctx context.Context, unidad string) (Estado, error)
	// Logs devuelve el log de la unidad desde el desplazamiento dado.
	Logs(ctx context.Context, unidad string, desde int64) (io.ReadCloser, error)
	// PararDueño para todo lo que pidió ese dueño.
	PararDueño(ctx context.Context, dueño string) error
}

// ------------------------------------------------------------------ Puertos

// Puertos reserva y publica puertos para los entornos.
type Puertos interface {
	// Reservar da n puertos libres al dueño, intentando el preferido primero (0 = sin preferencia).
	Reservar(ctx context.Context, dueño string, n int, preferido int) ([]int, error)
	Liberar(ctx context.Context, dueño string) error
	// Publicar hace que host (p. ej. app-144.localhost) llegue al puerto de loopback.
	Publicar(ctx context.Context, host string, puerto int) error
}

// ------------------------------------------------------------------ Errores

// ProyectoErrores es el proyecto de la herramienta de errores de un entorno.
type ProyectoErrores struct {
	ID    string `json:"id"`
	DSN   string `json:"dsn"`
	Panel string `json:"panel"`
}

// ErrorVisto es un error agrupado, resumido.
type ErrorVisto struct {
	Titulo    string    `json:"titulo"`
	Veces     int       `json:"veces"`
	UltimaVez time.Time `json:"ultima_vez"`
	URL       string    `json:"url,omitempty"`
}

// ResumenErrores es lo mínimo común entre herramientas de errores.
type ResumenErrores struct {
	SinResolver int          `json:"sin_resolver"`
	Ultimos     []ErrorVisto `json:"ultimos"`
	// Proyecto es, si el adaptador lo sabe sin otra llamada, el proyecto tal como
	// la herramienta lo da AHORA (id, DSN y panel). Sirve para refrescar un enlace
	// guardado cuando la herramienta cambió de dirección (trapline relanzado en
	// otro puerto). No viaja en la API ni lo rellena un proveedor por comando.
	Proyecto ProyectoErrores `json:"-"`
}

// Errores integra una herramienta de errores (trapline, Sentry, GlitchTip…).
type Errores interface {
	Proyecto(ctx context.Context, e domain.Entorno) (ProyectoErrores, error)
	Resumen(ctx context.Context, id string) (ResumenErrores, error)
	Borrar(ctx context.Context, id string) error
}

// DetalleErrores es opcional: si el adaptador la implementa, la UI muestra la
// traza completa; si no, enlaza al panel.
type DetalleErrores interface {
	Detalle(ctx context.Context, id, error string) (string, error)
}

// ResolverErrores es opcional: permite marcar un error como resuelto desde amnesia.
type ResolverErrores interface {
	Resolver(ctx context.Context, id, error string) error
}

// ----------------------------------------------------------------- Secretos

// Workspace identifica de qué workspace se cargan secretos.
type Workspace struct {
	Nombre string
	Raiz   string
}

// OpcionesCompartir acota un link para compartir variables.
type OpcionesCompartir struct {
	TTL         time.Duration
	MaxLecturas int
}

// Link es lo que devuelve compartir. El fragmento con la clave nunca se guarda
// ni se registra: quien lo recibe lo entrega a la persona y lo olvida.
type Link struct {
	URL    string
	Caduca time.Time
}

// Secretos carga variables sensibles y, si el proveedor sabe, las comparte.
// Los valores nunca se registran en logs, bitácora, memoria ni respuestas de API
// más allá de su carga al proceso.
type Secretos interface {
	Cargar(ctx context.Context, w Workspace) (map[string]string, error)
	// Compartir devuelve ErrNoSoportado si el proveedor no sabe.
	Compartir(ctx context.Context, vars map[string]string, o OpcionesCompartir) (Link, error)
	Traer(ctx context.Context, link string) (map[string]string, error)
}
