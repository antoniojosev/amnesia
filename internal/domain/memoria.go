package domain

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

// Entidades de la memoria del workspace: sesiones, turnos, observaciones e
// hilos. Viven en la memoria (una base por workspace), no en el log de un
// tablero. Todo aquí es dominio puro: sin almacenamiento ni red.

// Errores de validación de la memoria.
var (
	ErrMemoriaInvalida = errors.New("dato de memoria inválido")
)

func invalido(formato string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrMemoriaInvalida, fmt.Sprintf(formato, a...))
}

// ---- Sesión ----

// Herramientas de agente conocidas.
const (
	HerramientaClaude   = "claude"
	HerramientaCodex    = "codex"
	HerramientaOpenCode = "opencode"
	HerramientaOtra     = "otra"
)

// Origen de una sesión: cómo llegó a la memoria.
const (
	OrigenAmnesia = "amnesia" // la lanzó amnesia
	OrigenExterna = "externa" // la abrió la persona fuera de amnesia; las traía el escáner, ya eliminado (quedan en memorias viejas)
	OrigenImport  = "import"  // viene de un import (p. ej. engram)
)

// Sesion es una conversación con una herramienta de agente. Es entidad propia
// del workspace: la tarjeta, el tablero y el hilo son opcionales.
//
// ID es el de la herramienta (el session id de Claude); las externas usan el id
// de su archivo y las importadas «engram:<id>».
type Sesion struct {
	ID        string `json:"id"`
	Workspace string `json:"workspace"`
	Host      string `json:"host,omitempty"`

	Repo string `json:"repo,omitempty"`
	Dir  string `json:"dir,omitempty"`  // worktree o raíz del repo
	Rama string `json:"rama,omitempty"` // rama del worktree, si hay

	Herramienta string `json:"herramienta"` // claude | codex | opencode | otra
	Origen      string `json:"origen"`      // amnesia | externa | import

	Hilo     string `json:"hilo,omitempty"`
	Tablero  string `json:"tablero,omitempty"`
	Tarjeta  string `json:"tarjeta,omitempty"`
	Terminal string `json:"terminal,omitempty"`

	ConfigDir  string `json:"config_dir,omitempty"`
	Transcript string `json:"transcript,omitempty"` // ruta de la copia del transcript

	Inicio time.Time `json:"inicio"`
	Fin    time.Time `json:"fin,omitzero"`
	// Resultado es cómo terminó (terminada | falló), tal como lo dice el evento
	// sesion.terminada del hub. Vacío mientras la sesión sigue viva.
	Resultado string `json:"resultado,omitempty"`

	// Cierre es el estado del cierre narrativo; vacío = sin cierre. Reutiliza
	// los valores de EstadoCierre de las tarjetas.
	Cierre  EstadoCierre `json:"cierre,omitempty"`
	Resumen string       `json:"resumen,omitempty"`
}

// Viva indica si la sesión no ha terminado.
func (s Sesion) Viva() bool { return s.Fin.IsZero() }

// Validar comprueba lo mínimo para guardar una sesión.
func (s Sesion) Validar() error {
	if strings.TrimSpace(s.ID) == "" {
		return invalido("la sesión necesita id")
	}
	if strings.TrimSpace(s.Workspace) == "" {
		return invalido("la sesión %s necesita workspace", s.ID)
	}
	switch s.Herramienta {
	case HerramientaClaude, HerramientaCodex, HerramientaOpenCode, HerramientaOtra:
	default:
		return invalido("herramienta %q desconocida en la sesión %s", s.Herramienta, s.ID)
	}
	switch s.Origen {
	case OrigenAmnesia, OrigenExterna, OrigenImport:
	default:
		return invalido("origen %q desconocido en la sesión %s", s.Origen, s.ID)
	}
	switch s.Cierre {
	case CierreNinguno, CierrePendiente, CierreHecho, CierreFallido:
	default:
		return invalido("estado de cierre %q desconocido en la sesión %s", s.Cierre, s.ID)
	}
	if s.Tarjeta != "" && s.Tablero == "" {
		return invalido("la sesión %s tiene tarjeta %s pero no tablero", s.ID, s.Tarjeta)
	}
	if !s.Fin.IsZero() && s.Fin.Before(s.Inicio) {
		return invalido("la sesión %s termina antes de empezar", s.ID)
	}
	return nil
}

// Turno es un intercambio de la conversación: lo que escribió la persona y la
// respuesta final del agente (recortada). N empieza en 1.
type Turno struct {
	Sesion    string    `json:"sesion"`
	N         int       `json:"n"`
	TS        time.Time `json:"ts"`
	Prompt    string    `json:"prompt"`
	Respuesta string    `json:"respuesta,omitempty"`
	Archivos  []string  `json:"archivos,omitempty"`
}

// Validar comprueba lo mínimo para guardar un turno.
func (t Turno) Validar() error {
	if strings.TrimSpace(t.Sesion) == "" {
		return invalido("el turno necesita sesión")
	}
	if t.N < 1 {
		return invalido("el turno de %s necesita un número ≥ 1 (recibí %d)", t.Sesion, t.N)
	}
	return nil
}

// ---- Observación ----

// TipoObs clasifica una observación.
type TipoObs string

const (
	ObsNota          TipoObs = "nota"
	ObsDecision      TipoObs = "decision"
	ObsProblema      TipoObs = "problema"
	ObsConvencion    TipoObs = "convencion"
	ObsHecho         TipoObs = "hecho"
	ObsResumenSesion TipoObs = "resumen-sesion"
)

// TiposObs son los tipos válidos, en el orden en que se documentan.
func TiposObs() []TipoObs {
	return []TipoObs{ObsNota, ObsDecision, ObsProblema, ObsConvencion, ObsHecho, ObsResumenSesion}
}

// Valido indica si el tipo es uno de los conocidos.
func (t TipoObs) Valido() bool {
	for _, x := range TiposObs() {
		if t == x {
			return true
		}
	}
	return false
}

// EstadoObs es el ciclo de vida de una observación.
type EstadoObs string

const (
	ObsVigente     EstadoObs = "vigente"
	ObsReemplazada EstadoObs = "reemplazada"
	ObsArchivada   EstadoObs = "archivada"
)

// Valido indica si el estado es uno de los conocidos.
func (e EstadoObs) Valido() bool {
	return e == ObsVigente || e == ObsReemplazada || e == ObsArchivada
}

// Autores de observaciones escritas por procesos automáticos. Los que escribe un
// agente llevan «agente:<sesión>» (ver AutorObsAgente). Permite borrar o archivar en
// bloque lo que dejó un proceso sin tocar lo escrito a mano.
const (
	AutorObsPersona = "persona"
	AutorObsCierre  = "cierre"
	AutorObsCommit  = "commit"
	AutorObsImport  = "import"
	// AutorObsTests es el de los resultados de las pruebas de una tarjeta que
	// amnesia corre desde el manifiesto del repo.
	AutorObsTests = "tests"
)

const prefijoAutorAgente = "agente:"

// AutorObsAgente es el autor de lo que escribe un agente desde una sesión.
func AutorObsAgente(sesion string) string { return prefijoAutorAgente + sesion }

// AutorObsValido indica si a es un autor aceptado para una observación.
func AutorObsValido(a string) bool {
	switch a {
	case AutorObsPersona, AutorObsCierre, AutorObsCommit, AutorObsImport, AutorObsTests:
		return true
	}
	return strings.HasPrefix(a, prefijoAutorAgente) && len(a) > len(prefijoAutorAgente)
}

// Observacion es una entrada de la bitácora del workspace. Los vínculos
// (repo, tarjeta, hilo, sesión) son opcionales: la bitácora de una tarjeta, de un
// repo o de un hilo es un filtro, no otro lugar.
type Observacion struct {
	ID        string    `json:"id"`
	Workspace string    `json:"workspace"`
	TS        time.Time `json:"ts"`
	Autor     string    `json:"autor"` // persona | agente:<sesión> | cierre | commit | import | tests
	Tipo      TipoObs   `json:"tipo"`
	// Tema es una clave estable y opcional («pagos/webhook»): una decisión
	// nueva con el mismo tema y repo reemplaza a la anterior.
	Tema    string    `json:"tema,omitempty"`
	Estado  EstadoObs `json:"estado"`
	Repo    string    `json:"repo,omitempty"`
	Tarjeta string    `json:"tarjeta,omitempty"`
	Hilo    string    `json:"hilo,omitempty"`
	Sesion  string    `json:"sesion,omitempty"`
	Titulo  string    `json:"titulo"`
	Texto   string    `json:"texto,omitempty"`

	Archivos  []string `json:"archivos,omitempty"`
	Reemplaza string   `json:"reemplaza,omitempty"` // id de la anterior con el mismo tema
}

// Normalizar rellena los valores por omisión: id, estado vigente y fecha. No
// cambia lo que ya viene fijado. Recorta espacios de los textos y del tema.
func (o *Observacion) Normalizar(ahora time.Time) {
	if o.ID == "" {
		o.ID = NuevoID()
	}
	if o.Estado == "" {
		o.Estado = ObsVigente
	}
	if o.TS.IsZero() {
		o.TS = ahora
	}
	o.Titulo = strings.TrimSpace(o.Titulo)
	o.Texto = strings.TrimSpace(o.Texto)
	o.Tema = NormalizarTema(o.Tema)
}

// Validar comprueba una observación ya normalizada.
func (o Observacion) Validar() error {
	if o.ID == "" {
		return invalido("la observación necesita id")
	}
	if strings.TrimSpace(o.Workspace) == "" {
		return invalido("la observación necesita workspace")
	}
	if !AutorObsValido(o.Autor) {
		return invalido("autor %q no válido (persona, agente:<sesión>, cierre, commit, import o tests)", o.Autor)
	}
	if !o.Tipo.Valido() {
		return invalido("tipo %q no válido", o.Tipo)
	}
	if !o.Estado.Valido() {
		return invalido("estado %q no válido", o.Estado)
	}
	if o.Titulo == "" {
		return invalido("la observación necesita título")
	}
	if o.Reemplaza != "" && o.Reemplaza == o.ID {
		return invalido("una observación no se reemplaza a sí misma")
	}
	return nil
}

// NormalizarTema deja un tema en su forma canónica: minúsculas, sin espacios
// en los extremos y con «/» sin espacios alrededor («Pagos / Webhook» →
// «pagos/webhook»). Un tema vacío sigue vacío.
func NormalizarTema(t string) string {
	partes := strings.Split(strings.ToLower(strings.TrimSpace(t)), "/")
	for i := range partes {
		partes[i] = strings.TrimSpace(partes[i])
	}
	return strings.Trim(strings.Join(partes, "/"), "/")
}

// ---- Hilo ----

// Estados de un hilo. Abierto: se trabaja. Terminado: el agente dice que ya está
// (thread_finish) y espera que la persona lo confirme o lo reabra. Confirmado: la
// persona lo da por cerrado (antes se llamaba «cerrado»; la memoria vieja se migra
// y HiloCerrado se queda como alias). El archivado por falta de actividad no es un
// estado: es Archivado, sobre uno abierto.
const (
	HiloAbierto    = "abierto"
	HiloTerminado  = "terminado"
	HiloConfirmado = "confirmado"
	// HiloCerrado es el nombre viejo de HiloConfirmado. Se acepta al leer (una
	// petición o un dato viejos) y se normaliza con NormalizarEstadoHilo.
	HiloCerrado = HiloConfirmado
	// hiloCerradoViejo es como se guardaba el confirmado antes del esquema v6.
	hiloCerradoViejo = "cerrado"
)

// NormalizarEstadoHilo traduce el nombre viejo («cerrado») al vigente.
func NormalizarEstadoHilo(e string) string {
	if e == hiloCerradoViejo {
		return HiloConfirmado
	}
	return e
}

// Hilo agrupa sesiones de un mismo tema que no llegan a ser tarjeta.
type Hilo struct {
	ID        string `json:"id"`
	Workspace string `json:"workspace"`
	// Numero es el correlativo del hilo en su workspace (1, 2, 3…), asignado al
	// guardarlo por primera vez; con el prefijo del tablero forma su clave («NUB-H12»).
	Numero  int       `json:"numero"`
	Nombre  string    `json:"nombre"`
	Repos   []string  `json:"repos,omitempty"`
	Estado  string    `json:"estado"` // abierto | terminado | confirmado
	Creado  time.Time `json:"creado"`
	Cerrado time.Time `json:"cerrado,omitzero"` // cuándo se confirmó
	// Actualizado es la última actividad del hilo: su alta, un cambio de estado,
	// una sesión que empezó o terminó, una asignada o una observación. Lo calcula el
	// almacén al leer; no se guarda.
	Actualizado time.Time `json:"actualizado,omitzero"`
	// Carpeta es donde se trabaja el hilo: la carpeta de la sesión que lo originó
	// (vacía en un hilo creado a mano). Sirve para proponer unir a él las sesiones
	// que luego se abran en la misma.
	Carpeta string `json:"carpeta,omitempty"`
	// Resumen es lo último que se dijo del hilo: el resumen de su sesión más
	// reciente (por inicio) que tenga uno.
	Resumen string `json:"resumen,omitempty"`
	// UltimoAgente es la herramienta (claude | codex | opencode | otra) de la sesión más
	// reciente del hilo; sirve para saber con quién se siguió por última vez.
	UltimoAgente string `json:"ultimo_agente,omitempty"`
	// Archivado dice desde cuándo el hilo está guardado por falta de actividad
	// (cero = a la vista). Un hilo archivado sigue abierto: vuelve a la vista solo
	// con la primera actividad (retomar una sesión suya o asignarle una).
	Archivado time.Time `json:"archivado,omitzero"`
}

// Validar comprueba lo mínimo para guardar un hilo.
func (h Hilo) Validar() error {
	if strings.TrimSpace(h.ID) == "" {
		return invalido("el hilo necesita id")
	}
	if strings.TrimSpace(h.Workspace) == "" {
		return invalido("el hilo %s necesita workspace", h.ID)
	}
	if strings.TrimSpace(h.Nombre) == "" {
		return invalido("el hilo %s necesita nombre", h.ID)
	}
	switch h.Estado {
	case HiloAbierto, HiloTerminado:
		if !h.Cerrado.IsZero() {
			return invalido("el hilo %s está %s pero tiene fecha de cierre", h.ID, h.Estado)
		}
	case HiloConfirmado:
		if !h.Archivado.IsZero() {
			return invalido("el hilo %s está confirmado: no se archiva", h.ID)
		}
	default:
		return invalido("estado %q desconocido en el hilo %s", h.Estado, h.ID)
	}
	return nil
}

// ---- Puente con las tarjetas ----

// SesionDesdeTarjeta convierte la vista de una sesión de tarjeta en la entidad
// Sesion del workspace. Es la migración de la proyección: las sesiones que hoy
// viven dentro de las tarjetas (sesion.iniciada / sesion.terminada del hub) se
// siembran en la memoria sin que esos eventos cambien de forma.
//
// El hub no guarda herramienta (solo «agente»), así que se toma de ahí; si está
// vacío o no se conoce, queda «otra». La sesión resultante es de origen amnesia:
// solo amnesia publica esos eventos.
func SesionDesdeTarjeta(workspace string, t Tarjeta, s SesionTarjeta) Sesion {
	herr := s.Agente
	switch herr {
	case HerramientaClaude, HerramientaCodex, HerramientaOpenCode:
	default:
		herr = HerramientaOtra
	}
	return Sesion{
		ID: s.ID, Workspace: workspace, Host: s.Host,
		Herramienta: herr, Origen: OrigenAmnesia,
		Tablero: t.Tablero, Tarjeta: t.ID, Terminal: s.Terminal,
		Inicio: s.Inicio, Fin: s.Fin, Resultado: s.Resultado,
	}
}

// SesionesDeTarjeta devuelve las entidades Sesion de todas las sesiones de una
// tarjeta, en el orden de sus ids.
func SesionesDeTarjeta(workspace string, t Tarjeta) []Sesion {
	out := make([]Sesion, 0, len(t.Sesiones))
	for _, s := range t.Sesiones {
		out = append(out, SesionDesdeTarjeta(workspace, t, s))
	}
	return out
}

// Siembra es el resultado de SembrarSesiones.
type Siembra struct {
	// Nuevas son las sesiones que la memoria no tenía.
	Nuevas int
	// Omitidas son las sesiones heredadas que no pasan la validación y no se
	// sembraron.
	Omitidas []SesionOmitida
}

// SesionOmitida es una sesión heredada que la siembra descartó y por qué.
type SesionOmitida struct {
	ID  string // puede venir vacío: es justo lo que la hace inválida
	Err error
}
