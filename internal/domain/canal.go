package domain

import (
	"strings"
	"time"
)

// Avisos del canal: lo que le pasó a lo que una sesión sigue (su tarjeta, su
// entorno, su hilo, las terminales de su workspace) mientras ella trabajaba y
// conviene que sepa en su siguiente mensaje. Un aviso es un hecho guardado en
// la memoria del workspace; decidir cuál, cuándo y cuánto entregar es lo que
// hace internal/canal. Dominio puro: sin almacenamiento ni red.

// PrioridadAviso ordena los avisos al entregarlos.
type PrioridadAviso string

const (
	// PrioridadAlta es lo que cambia lo que la sesión debe hacer ahora: la
	// tarjeta se descartó o pasó a revisión, el entorno cayó mientras trabajaba.
	PrioridadAlta PrioridadAviso = "alta"
	// PrioridadNormal es lo que conviene saber: la spec, la columna, una
	// decisión, el comentario de una persona.
	PrioridadNormal PrioridadAviso = "normal"
	// PrioridadInfo es el resto: el comentario de un agente, otras terminales.
	PrioridadInfo PrioridadAviso = "info"
)

// Peso es el orden de entrega: la prioridad más alta tiene el menor.
func (p PrioridadAviso) Peso() int {
	switch p {
	case PrioridadAlta:
		return 0
	case PrioridadNormal:
		return 1
	}
	return 2
}

// Valida dice si la prioridad es una de las tres conocidas.
func (p PrioridadAviso) Valida() bool {
	return p == PrioridadAlta || p == PrioridadNormal || p == PrioridadInfo
}

// Tipos de aviso.
const (
	AvisoTipoSpec       = "spec"       // la spec de la tarjeta tiene una versión nueva
	AvisoTipoColumna    = "columna"    // la tarjeta cambió de columna
	AvisoTipoDecision   = "decision"   // se registró una decisión
	AvisoTipoComentario = "comentario" // una nota o problema de otra persona u otro agente
	AvisoTipoEntorno    = "entorno"    // el entorno de la tarjeta cayó o volvió
	AvisoTipoTerminal   = "terminal"   // algo pasó en otra terminal del workspace
	AvisoTipoMandado    = "mandado"    // una persona mandó la salida de una terminal a esta sesión («Mandar a…»)
	AvisoTipoOtro       = "otro"       // casillas, bloqueos y el resto
)

// AvisoCanal es un aviso para una sesión. Mientras Entregado y Descartado estén
// vacíos, está pendiente.
type AvisoCanal struct {
	ID     string `json:"id"`
	Sesion string `json:"sesion"` // la sesión a la que va (o la terminal, en un agente abierto a mano)
	Tipo   string `json:"tipo"`
	// Clave agrupa los avisos del mismo asunto: mientras uno siga pendiente, otro
	// con su clave lo reemplaza y suma a Cuenta («spec», «columna», «entorno»,
	// «terminal:<id>»).
	Clave     string         `json:"clave"`
	Prioridad PrioridadAviso `json:"prioridad"`
	Resumen   string         `json:"resumen"`
	// Ref es lo que el aviso señala: la tarjeta, el hilo o la terminal.
	Ref   string    `json:"ref,omitempty"`
	Fecha time.Time `json:"fecha"`
	// Entregado es cuándo se le dio a la sesión (cero = pendiente).
	Entregado time.Time `json:"entregado,omitzero"`
	// Resumido: se entregó dentro de la línea de resumen, sin su texto, porque
	// el presupuesto de la hora o de tokens no alcanzaba. No gasta la cuota.
	Resumido bool `json:"resumido,omitempty"`
	// Descartado: dejó de aplicar antes de entregarse (el entorno volvió, la
	// sesión ya vio esa versión de la spec…).
	Descartado bool `json:"descartado,omitempty"`
	// Cuenta es cuántos cambios agrupa (1 = uno solo).
	Cuenta int `json:"cuenta"`
	// Datos son el estado que las reglas necesitan para fusionar y descartar
	// (la versión de la spec, la columna de origen…). No es para mostrar.
	Datos string `json:"datos,omitempty"`
}

// Pendiente dice si el aviso aún no se entregó ni se descartó.
func (a AvisoCanal) Pendiente() bool { return a.Entregado.IsZero() && !a.Descartado }

// Validar comprueba lo mínimo para guardar un aviso.
func (a AvisoCanal) Validar() error {
	switch {
	case strings.TrimSpace(a.ID) == "":
		return invalido("el aviso necesita id")
	case strings.TrimSpace(a.Sesion) == "":
		return invalido("el aviso %s necesita sesión", a.ID)
	case strings.TrimSpace(a.Clave) == "":
		return invalido("el aviso %s necesita clave", a.ID)
	case strings.TrimSpace(a.Resumen) == "":
		return invalido("el aviso %s necesita resumen", a.ID)
	case !a.Prioridad.Valida():
		return invalido("prioridad %q desconocida en el aviso %s", a.Prioridad, a.ID)
	}
	return nil
}

// BloqueContexto es cada una de las piezas de contexto que amnesia le puede dar
// a un agente. Cada bloque se ofrece como una señal mínima (una línea, solo si
// aplica) y como un detalle a pedido (una herramienta o un archivo); qué bloques
// valen para una sesión lo decide internal/canal (selector) y cuáles se
// entregaron y cuáles se usaron lo anota su registro.
type BloqueContexto string

// Los bloques de contexto.
const (
	BloqueEntorno    BloqueContexto = "entorno"    // cómo está el entorno de la tarjeta
	BloqueTerminales BloqueContexto = "terminales" // lo que pasó en otras terminales del workspace
	BloqueRelevo     BloqueContexto = "relevo"     // la hoja de relevo de una sesión anterior
	BloqueMemoria    BloqueContexto = "memoria"    // lo que recuerda la memoria del workspace
)

// BloquesContexto son todos los bloques, en el orden en que se muestran.
func BloquesContexto() []BloqueContexto {
	return []BloqueContexto{BloqueEntorno, BloqueTerminales, BloqueRelevo, BloqueMemoria}
}

// Valido dice si es uno de los cuatro bloques.
func (b BloqueContexto) Valido() bool {
	switch b {
	case BloqueEntorno, BloqueTerminales, BloqueRelevo, BloqueMemoria:
		return true
	}
	return false
}

// UsoBloque es cómo usó el agente un bloque que se le había ofrecido.
type UsoBloque string

const (
	// UsoNinguno marca una entrega (todavía sin uso).
	UsoNinguno UsoBloque = ""
	// UsoHerramienta: llamó a la herramienta del detalle (env_status, mem_search…).
	UsoHerramienta UsoBloque = "herramienta"
	// UsoArchivo: abrió el archivo del detalle (el anexo de un relevo).
	UsoArchivo UsoBloque = "archivo"
	// UsoAviso: pidió el detalle de un aviso que le llegó resumido o corto
	// (context_changes).
	UsoAviso UsoBloque = "aviso"
)

// Valido dice si es una de las formas de uso conocidas (o la entrega, sin uso).
func (u UsoBloque) Valido() bool {
	switch u {
	case UsoNinguno, UsoHerramienta, UsoArchivo, UsoAviso:
		return true
	}
	return false
}

// RegistroBloque es una fila del registro de contexto: la entrega de un bloque a
// una sesión (UsadoPor vacío) o un uso posterior de ese bloque (UsadoPor dice
// cómo; Tokens es 0 porque no se entregó nada).
type RegistroBloque struct {
	ID       string         `json:"id"`
	Sesion   string         `json:"sesion"`
	Bloque   BloqueContexto `json:"bloque"`
	Tokens   int            `json:"tokens"`
	Fecha    time.Time      `json:"fecha"`
	UsadoPor UsoBloque      `json:"usado_por,omitempty"`
}

// Validar comprueba lo mínimo para guardar la fila.
func (r RegistroBloque) Validar() error {
	switch {
	case strings.TrimSpace(r.ID) == "":
		return invalido("el registro de contexto necesita id")
	case strings.TrimSpace(r.Sesion) == "":
		return invalido("el registro de contexto %s necesita sesión", r.ID)
	case !r.Bloque.Valido():
		return invalido("bloque de contexto %q desconocido en %s", r.Bloque, r.ID)
	case !r.UsadoPor.Valido():
		return invalido("uso %q desconocido en el registro de contexto %s", r.UsadoPor, r.ID)
	case r.Tokens < 0:
		return invalido("el registro de contexto %s tiene tokens negativos", r.ID)
	}
	return nil
}

// ResumenBloque cuenta, para un bloque y un período, lo que se entregó y lo que
// se usó.
type ResumenBloque struct {
	Bloque BloqueContexto `json:"bloque"`
	// Entregas son las veces que se ofreció; Sesiones, a cuántas sesiones; Tokens,
	// lo que costó en total.
	Entregas int `json:"entregas"`
	Sesiones int `json:"sesiones"`
	Tokens   int `json:"tokens"`
	// Usos cuenta cada uso por forma; UsosTotal es su suma.
	UsosHerramienta int `json:"usos_herramienta"`
	UsosArchivo     int `json:"usos_archivo"`
	UsosAviso       int `json:"usos_aviso"`
	UsosTotal       int `json:"usos"`
	// SesionesQueLoUsaron son las sesiones a las que se les entregó y después lo
	// usaron; UsosSinEntrega, los usos de una sesión a la que no se le había
	// ofrecido (lo pidió por su cuenta).
	SesionesQueLoUsaron int `json:"sesiones_que_lo_usaron"`
	UsosSinEntrega      int `json:"usos_sin_entrega"`
}
