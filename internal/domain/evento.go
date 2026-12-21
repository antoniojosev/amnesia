// Package domain contiene las entidades y reglas puras de amnesia.
// No conoce almacenamiento, red ni procesos.
package domain

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"time"
)

// AutorTipo dice quién originó un evento.
type AutorTipo string

const (
	AutorPersona AutorTipo = "persona"
	AutorAgente  AutorTipo = "agente"
	AutorCommit  AutorTipo = "commit"
	AutorSistema AutorTipo = "sistema"
)

// Autor identifica al originador. Para un agente, ID es el session_id y Persona
// la persona por la que actúa; para un commit, ID es el sha y Persona el autor git mapeado.
type Autor struct {
	Tipo    AutorTipo `json:"tipo"`
	ID      string    `json:"id"`
	Persona string    `json:"persona,omitempty"`
}

// EsPersona indica si quien actúa es una persona del tablero (directamente).
func (a Autor) EsPersona() bool { return a.Tipo == AutorPersona && a.ID != "" }

// TipoEvento enumera los eventos del log de un tablero.
type TipoEvento string

const (
	EvTableroCreado      TipoEvento = "tablero.creado"
	EvTableroConfigurado TipoEvento = "tablero.configurado"

	EvTarjetaCreada   TipoEvento = "tarjeta.creada"
	EvTarjetaCampo    TipoEvento = "tarjeta.campo"
	EvTarjetaPadre    TipoEvento = "tarjeta.padre"
	EvTarjetaGrupo    TipoEvento = "tarjeta.grupo"
	EvEstadoCambiado  TipoEvento = "estado.cambiado"
	EvMarcaBloqueada  TipoEvento = "marca.bloqueada"
	EvSpecActualizada TipoEvento = "spec.actualizada"
	EvSpecMotivo      TipoEvento = "spec.motivo"
	EvCasillaMarcada  TipoEvento = "casilla.marcada"

	EvBitacora  TipoEvento = "bitacora.añadida"
	EvDecision  TipoEvento = "decision.añadida"
	EvProblema  TipoEvento = "problema.añadido"
	EvAnotacion TipoEvento = "anotacion.añadida"
	EvRecorrido TipoEvento = "recorrido.añadido"

	EvSesionIniciada  TipoEvento = "sesion.iniciada"
	EvSesionTerminada TipoEvento = "sesion.terminada"
	EvCierreHecho     TipoEvento = "cierre.hecho"
	EvCierreFallido   TipoEvento = "cierre.fallido"
	EvEntornoCambiado TipoEvento = "entorno.cambiado"
)

// Evento es la unidad del log append-only de un tablero.
// Seq lo asigna el hub al aceptar el evento y es el cursor de suscripción.
type Evento struct {
	ID         string          `json:"id"`
	Seq        uint64          `json:"seq"`
	Tablero    string          `json:"tablero"`
	Tipo       TipoEvento      `json:"tipo"`
	Tarjeta    string          `json:"tarjeta,omitempty"`
	Autor      Autor           `json:"autor"`
	Ts         time.Time       `json:"ts"`
	HostOrigen string          `json:"host_origen,omitempty"`
	Payload    json.RawMessage `json:"payload,omitempty"`
}

// NuevoEvento construye un evento con payload serializado. Seq y Ts los fija el hub.
func NuevoEvento(tablero string, tipo TipoEvento, tarjeta string, autor Autor, payload any) (Evento, error) {
	ev := Evento{ID: NuevoID(), Tablero: tablero, Tipo: tipo, Tarjeta: tarjeta, Autor: autor}
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			return Evento{}, fmt.Errorf("payload de %s: %w", tipo, err)
		}
		ev.Payload = b
	}
	return ev, nil
}

// Decodificar lee el payload en v.
func (e Evento) Decodificar(v any) error {
	if len(e.Payload) == 0 {
		return fmt.Errorf("evento %s sin payload", e.Tipo)
	}
	if err := json.Unmarshal(e.Payload, v); err != nil {
		return fmt.Errorf("payload de %s: %w", e.Tipo, err)
	}
	return nil
}

// NuevoID devuelve un id ordenable por tiempo (ms en hex + 8 bytes aleatorios).
func NuevoID() string {
	var r [8]byte
	_, _ = rand.Read(r[:])
	return fmt.Sprintf("%012x%s", time.Now().UnixMilli(), hex.EncodeToString(r[:]))
}

// ---- Payloads ----

type PayloadTablero struct {
	Tablero Tablero `json:"tablero"`
}

type PayloadTarjetaCreada struct {
	Titulo      string       `json:"titulo"`
	Tipo        TipoTarjeta  `json:"tipo,omitempty"`
	Estado      string       `json:"estado,omitempty"`
	Responsable string       `json:"responsable,omitempty"`
	Prioridad   string       `json:"prioridad,omitempty"`
	Etiquetas   []string     `json:"etiquetas,omitempty"`
	Origen      Origen       `json:"origen"`
	Spec        *SpecEntrada `json:"spec,omitempty"`
	// Padre es la tarjeta madre cuando se crea una subtarea (ver Tarjeta.Padre).
	Padre string `json:"padre,omitempty"`
}

// PayloadGrupo es el de tarjeta.grupo: la tarjeta entra en el grupo (un cambio
// que toca varios workspaces), o sale si el ID va vacío.
type PayloadGrupo struct {
	ID     string `json:"id"`
	Titulo string `json:"titulo,omitempty"`
}

// PayloadPadre es el de tarjeta.padre: la tarjeta pasa a ser hija de Padre, o
// deja de serlo si va vacío.
type PayloadPadre struct {
	Padre string `json:"padre"`
}

type PayloadCampo struct {
	Campo string          `json:"campo"`
	Valor json.RawMessage `json:"valor"`
}

type PayloadEstado struct {
	De string `json:"de"`
	A  string `json:"a"`
}

type PayloadBloqueada struct {
	Valor   bool     `json:"valor"`
	EsperaA []string `json:"espera_a,omitempty"`
}

// SpecEntrada es lo que llega al pegar una spec: texto de Qué y de Hecho cuando.
type SpecEntrada struct {
	Que         string `json:"que"`
	HechoCuando string `json:"hecho_cuando"`
	Origen      Origen `json:"origen"`
	Motivo      string `json:"motivo,omitempty"`
}

type PayloadMotivo struct {
	Version int    `json:"version"`
	Motivo  string `json:"motivo"`
}

type PayloadCasilla struct {
	Indice int  `json:"indice"`
	Valor  bool `json:"valor"`
}

type PayloadTexto struct {
	Texto string `json:"texto"`
}

type PayloadDecision struct {
	Que          string   `json:"que"`
	PorQue       string   `json:"por_que"`
	Alternativas []string `json:"alternativas,omitempty"`
}

type PayloadSesion struct {
	Agente    string `json:"agente"`
	SesionID  string `json:"sesion_id"`
	Host      string `json:"host,omitempty"`
	Terminal  string `json:"terminal,omitempty"`
	Resultado string `json:"resultado,omitempty"` // en sesion.terminada: terminada|falló
}

type PayloadCierre struct {
	SesionID string `json:"sesion_id"`
	Resumen  string `json:"resumen,omitempty"`
	Error    string `json:"error,omitempty"`
}

type PayloadEntorno struct {
	Entorno Entorno `json:"entorno"`
}
