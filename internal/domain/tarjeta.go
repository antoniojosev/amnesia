package domain

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"time"
	"unicode/utf8"
)

var modeloRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/@\[\]-]{0,63}$`)

// ModeloValido acepta un alias o id de modelo (opusplan, sonnet, opus[1m],
// claude-sonnet-4-5…): nada que empiece por "-" ni con espacios, para que no
// pueda pasar por opción de la línea de comandos.
func ModeloValido(m string) bool { return modeloRe.MatchString(m) }

// Origen de una tarjeta o de una versión de su spec.
type Origen struct {
	Tipo string `json:"tipo"` // manual | notion | pm-ia | hub | import
	URL  string `json:"url,omitempty"`
}

// Casilla de "Hecho cuando".
type Casilla struct {
	Texto   string `json:"texto"`
	Marcada bool   `json:"marcada"`
}

// SpecVersion es una versión de Qué + Hecho cuando.
type SpecVersion struct {
	Version     int       `json:"version"`
	Que         string    `json:"que"`
	HechoCuando []Casilla `json:"hecho_cuando"`
	Origen      Origen    `json:"origen"`
	Motivo      string    `json:"motivo,omitempty"` // vacío = pendiente de preguntar
	Ts          time.Time `json:"ts"`
	Autor       Autor     `json:"autor"`
}

// MotivoDesconocido es el valor que queda cuando nadie sabe por qué cambió la spec.
const MotivoDesconocido = "motivo desconocido"

// Entrada es una línea append-only (bitácora o problema).
type Entrada struct {
	Ts    time.Time `json:"ts"`
	Autor Autor     `json:"autor"`
	Texto string    `json:"texto"`
}

type Decision struct {
	Ts           time.Time `json:"ts"`
	Autor        Autor     `json:"autor"`
	Que          string    `json:"que"`
	PorQue       string    `json:"por_que"`
	Alternativas []string  `json:"alternativas,omitempty"`
}

// SesionTarjeta es la vista de una sesión dentro de una tarjeta: lo que los
// eventos sesion.iniciada y sesion.terminada del hub dejan en su proyección.
// La entidad completa es Sesion (workspace, repo, hilo, transcript…), que vive
// en la memoria del workspace; esta vista no cambia de forma para que la UI,
// el CLI y la exportación sigan mostrando las sesiones de las tarjetas.
type SesionTarjeta struct {
	Agente    string    `json:"agente"`
	ID        string    `json:"id"`
	Host      string    `json:"host,omitempty"`
	Terminal  string    `json:"terminal,omitempty"`
	Inicio    time.Time `json:"inicio"`
	Fin       time.Time `json:"fin,omitzero"`
	Resultado string    `json:"resultado,omitempty"`
}

// Grupo es el cambio entre workspaces al que pertenece una tarjeta.
type Grupo struct {
	ID     string `json:"id"`
	Titulo string `json:"titulo,omitempty"`
}

// ErrGrupo: id o título de grupo no válidos.
var ErrGrupo = errors.New("grupo no válido")

var grupoRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,47}$`)

// ValidarGrupo comprueba un grupo: id corto en minúsculas y título de 120 como mucho.
func ValidarGrupo(p PayloadGrupo) error {
	if p.ID == "" {
		return nil
	}
	if !grupoRe.MatchString(p.ID) {
		return fmt.Errorf("%w: id de grupo %q (minúsculas, números y guiones, de 2 a 48)", ErrGrupo, p.ID)
	}
	if utf8.RuneCountInString(p.Titulo) > 120 {
		return fmt.Errorf("%w: el título del grupo pasa de 120 caracteres", ErrGrupo)
	}
	return nil
}

type TipoTarjeta string

const (
	TipoTrabajo  TipoTarjeta = "trabajo"
	TipoRegistro TipoTarjeta = "registro"
)

// RepoTrabajo es la parte de una tarjeta que vive en un repo concreto.
type RepoTrabajo struct {
	Repo     string `json:"repo"`
	Rama     string `json:"rama,omitempty"`
	Base     string `json:"base,omitempty"`
	Worktree string `json:"worktree,omitempty"` // host:/ruta canónica Linux
	PRs      PRs    `json:"prs"`
}

// Relacion enlaza tarjetas: relacionada | anterior | siguiente | padre | derivada.
type Relacion struct {
	Tipo    string `json:"tipo"`
	Tarjeta string `json:"tarjeta"`
}

type PRs struct {
	QA   int   `json:"qa,omitempty"`
	Main []int `json:"main,omitempty"`
	// Detalle es lo último que se detectó de esos PRs (estado y fecha de
	// fusión). Vacío en tarjetas importadas o editadas a mano.
	Detalle []PR `json:"detalle,omitempty"`
}

// Estados de un PR detectado.
const (
	PRAbierto   = "abierto"
	PRFusionado = "fusionado"
	PRCerrado   = "cerrado" // cerrado sin fusionar
)

// PR es un pull request de la rama de una tarjeta.
type PR struct {
	Numero    int       `json:"numero"`
	Base      string    `json:"base"`
	Estado    string    `json:"estado"` // abierto | fusionado | cerrado
	Fusionado time.Time `json:"fusionado,omitzero"`
}

type Despliegue struct {
	QA   string `json:"qa,omitempty"`
	Prod string `json:"prod,omitempty"`
}

// EstadoCierre del último cierre narrativo.
type EstadoCierre string

const (
	CierreNinguno   EstadoCierre = ""
	CierrePendiente EstadoCierre = "pendiente" // lo fija el daemon local, no viaja por el hub
	CierreHecho     EstadoCierre = "hecho"
	CierreFallido   EstadoCierre = "falló"
)

// Tarjeta es la proyección del log de eventos. Nunca se edita directamente:
// se reconstruye aplicando eventos (ver Aplicar).
type Tarjeta struct {
	ID          string   `json:"id"`
	Tablero     string   `json:"tablero"`
	Titulo      string   `json:"titulo"`
	Estado      string   `json:"estado"`
	Responsable string   `json:"responsable,omitempty"`
	Prioridad   string   `json:"prioridad,omitempty"`
	Etiquetas   []string `json:"etiquetas,omitempty"`
	Origen      Origen   `json:"origen"`
	// Modelo es el --model de claude para las sesiones de esta tarjeta; vacío =
	// el del workspace. Una petición explícita (--modelo) gana sobre él.
	Modelo string `json:"modelo,omitempty"`
	// SinContexto apaga, solo para esta tarjeta, la carpeta de contexto del
	// workspace: sus sesiones no la heredan.
	SinContexto bool `json:"sin_contexto,omitempty"`
	// Padre es la tarjeta madre de esta (una subtarea): su worktree parte de la
	// rama de la madre y la madre la ve entre sus hijas. Vacío = tarjeta de primer
	// nivel. Solo cambia con el evento tarjeta.padre o al crearla.
	Padre string `json:"padre,omitempty"`
	// Grupo une tarjetas de distintos tableros (y hosts) que forman un mismo
	// cambio: cada una vive en su workspace, con su rama y su PR, y la Mesa las
	// muestra juntas. Nil = sin grupo. Solo cambia con el evento tarjeta.grupo.
	Grupo *Grupo `json:"grupo,omitempty"`

	// Tipo: trabajo (tiene repos y sesiones) o registro (solo memoria de algo que pasó).
	Tipo         TipoTarjeta   `json:"tipo"`
	Repos        []RepoTrabajo `json:"repos,omitempty"` // una tarjeta puede tocar varios repos (visto al importar cards)
	Entorno      Entorno       `json:"entorno"`
	Despliegue   Despliegue    `json:"despliegue"`
	SpecRefs     []string      `json:"spec_refs,omitempty"` // referencias a una spec externa (p.ej. F-02 de SPEC.md)
	Relacionadas []Relacion    `json:"relacionadas,omitempty"`

	DependeDe     []string `json:"depende_de,omitempty"`
	Bloquea       []string `json:"bloquea,omitempty"`
	Bloqueada     bool     `json:"bloqueada"`
	EsperaA       []string `json:"espera_a,omitempty"`
	DecisionesDEC []string `json:"decisiones_dec,omitempty"`

	Spec        []SpecVersion `json:"spec"`
	Bitacora    []Entrada     `json:"bitacora"`
	Decisiones  []Decision    `json:"decisiones"`
	Problemas   []Entrada     `json:"problemas"`
	Anotaciones []RawAnot     `json:"anotaciones,omitempty"`
	Recorridos  []RawAnot     `json:"recorridos,omitempty"`
	// SesionIDs son los ids de las sesiones de la tarjeta, en orden de inicio.
	// Es la referencia canónica: la entidad Sesion se resuelve en la memoria.
	SesionIDs []string `json:"sesion_ids"`
	// Sesiones es la vista de lectura de esas mismas sesiones, derivada de los
	// mismos eventos (ver SesionTarjeta). No es otra fuente de verdad.
	Sesiones []SesionTarjeta `json:"sesiones"`
	Cierre   EstadoCierre    `json:"cierre,omitempty"`

	// EstadoDesde es cuándo entró en la columna actual (para "esperando desde hace X").
	EstadoDesde time.Time `json:"estado_desde"`
	Creada      time.Time `json:"creada"`
	Actualizada time.Time `json:"actualizada"`
	UltimoSeq   uint64    `json:"ultimo_seq"`
}

// MarshalJSON serializa sesion_ids siempre como lista ([] y no null cuando la
// tarjeta aún no tuvo sesiones): quien lo lee no necesita tratar un null aparte.
func (t Tarjeta) MarshalJSON() ([]byte, error) {
	type copia Tarjeta // sin métodos: evita la recursión
	if t.SesionIDs == nil {
		t.SesionIDs = []string{}
	}
	return json.Marshal(copia(t))
}

// RawAnot guarda anotaciones/recorridos tal cual hasta F3, que define su modelo.
type RawAnot struct {
	Ts    time.Time       `json:"ts"`
	Autor Autor           `json:"autor"`
	Datos json.RawMessage `json:"datos"`
}

// SpecVigente devuelve la última versión de la spec, si hay.
func (t *Tarjeta) SpecVigente() (SpecVersion, bool) {
	if len(t.Spec) == 0 {
		return SpecVersion{}, false
	}
	return t.Spec[len(t.Spec)-1], true
}

// CasillasPendientes cuenta las casillas sin marcar de la spec vigente.
func (t *Tarjeta) CasillasPendientes() int {
	s, ok := t.SpecVigente()
	if !ok {
		return 0
	}
	n := 0
	for _, c := range s.HechoCuando {
		if !c.Marcada {
			n++
		}
	}
	return n
}

// SesionViva devuelve la última sesión sin fin.
func (t *Tarjeta) SesionViva() (SesionTarjeta, bool) {
	for i := len(t.Sesiones) - 1; i >= 0; i-- {
		if t.Sesiones[i].Fin.IsZero() {
			return t.Sesiones[i], true
		}
	}
	return SesionTarjeta{}, false
}
