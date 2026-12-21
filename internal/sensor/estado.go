package sensor

import (
	"encoding/base64"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

// Estados que informa un agente por OSC 7501.
const (
	AgenteIdle    = "idle"
	AgenteTrabaja = "working"
	AgenteBloqueo = "blocked"
	AgenteListo   = "done"
)

// Fases del comando en primer plano.
const (
	FaseCorriendo = "corriendo"
	FaseTermino   = "termino"
)

// UmbralLargoPorDefecto es desde cuándo un comando cuenta como largo (sensor.largo_s).
const UmbralLargoPorDefecto = 30 * time.Second

const (
	maxDetalle = 200
	maxTitulo  = 120
	// entreCampanas es lo mínimo entre dos avisos de campana a los suscriptores:
	// un programa que repite BEL no debe inundar el WebSocket.
	entreCampanas = time.Second
	// entreRespuestas es lo mínimo entre dos respuestas a la consulta 7501. Un agente
	// pregunta una vez al arrancar; si la salida trae la respuesta de vuelta (un eco
	// que la devuelve, un fichero con la consulta que alguien muestra con cat) no se
	// entra en un bucle de pregunta y respuesta.
	entreRespuestas = 500 * time.Millisecond
	// entrePreguntas es lo mínimo entre dos preguntas de OSC 7600 que llegan al daemon.
	// Quien pregunta (el hook de arranque) lo hace una vez por sesión y la respuesta no es
	// una pregunta, así que no hay bucle posible: el tope solo evita que un programa que
	// repite la pregunta en un trozo de salida enorme genere trabajo sin límite. Es corto a
	// propósito: una pregunta legítima justo después de que la persona apruebe no se pierde.
	entrePreguntas = 20 * time.Millisecond
)

// TipoTransicion distingue las marcas de comando que el sensor entrega a quien
// segmenta la salida (el anillo de la terminal).
type TipoTransicion int

const (
	// TransEntrada: la shell terminó de pintar el prompt (OSC 133 B); lo que sigue es
	// lo que la persona escribe.
	TransEntrada TipoTransicion = iota + 1
	// TransInicio: un comando empezó (OSC 133 C, o el proceso en primer plano cambió).
	TransInicio
	// TransFin: el comando terminó (OSC 133 D o A, o la shell volvió al primer plano).
	TransFin
)

// Transicion es una marca de comando. Pos dice en qué punto del trozo de salida
// que se estaba leyendo ocurrió (el índice justo después de la secuencia); -1 si
// no viene de un byte del flujo sino del sondeo del primer plano, y entonces
// «ahora» es lo más preciso que se sabe.
type Transicion struct {
	Tipo   TipoTransicion
	Pos    int
	Nombre string // el proceso en primer plano, si se conoce (TransInicio)
	Codigo *int   // código de salida si la shell lo marcó (TransFin)
}

// EstadoTerminal es lo que se sabe de una terminal a partir de sus señales.
type EstadoTerminal struct {
	// Agente es lo que informa por OSC 7501: "" (nada), idle, working, blocked o done.
	Agente string `json:"agente"`
	// App es quien informa (p. ej. claude-code).
	App string `json:"app,omitempty"`
	// Motivo es el tipo de bloqueo (kind=permission…).
	Motivo string `json:"motivo,omitempty"`
	// Comando es el proceso en primer plano (Linux y Windows); vacío si la shell está libre
	// o si no se pudo averiguar. Tras terminar conserva el nombre hasta el siguiente.
	Comando string `json:"comando"`
	// Fase es "corriendo" o "termino" ("" si no ha corrido ninguno).
	Fase string `json:"fase,omitempty"`
	// Codigo es el código de salida del último comando, solo si la shell lo marcó (OSC 133 D).
	Codigo *int `json:"codigo,omitempty"`
	// Largo: el comando lleva (o llevó) más que el umbral sensor.largo_s.
	Largo bool `json:"largo,omitempty"`
	// Titulo es el último título que puso el programa (OSC 0/2).
	Titulo string `json:"titulo,omitempty"`
	// Campana es la hora del último BEL.
	Campana time.Time `json:"campana,omitzero"`
	// Desde es la hora del último cambio de agente o de comando.
	Desde time.Time `json:"desde"`
	// Detalle es el mensaje del agente cuando está bloqueado (lo que pide aprobar).
	Detalle string `json:"detalle,omitempty"`
}

// Sensor lleva el estado de una terminal. Es seguro para uso concurrente.
type Sensor struct {
	mu     sync.Mutex
	parser Parser
	est    EstadoTerminal
	umbral time.Duration
	ahora  func() time.Time

	inicioCmd     time.Time // cuándo empezó el comando en curso
	pgidCmd       int       // grupo en primer plano que se siguió
	pgidTerminado int       // grupo cuyo fin ya se anotó por OSC 133 y sigue en primer plano
	ultCampana    time.Time // último aviso de campana a los suscriptores
	ultRespuesta  time.Time // última respuesta a la consulta 7501
	ultPregunta   time.Time // última pregunta de OSC 7600 que se atendió
	candidato     int       // grupo visto en un solo sondeo que aún no cuenta como comando

	subs map[chan EstadoTerminal]struct{}
	// Responder recibe lo que hay que escribirle a la terminal (solo la respuesta
	// a la consulta 7501). Nunca se llama con el candado tomado.
	Responder func([]byte)
	// AlPreguntar se llama cuando un programa de la terminal pregunta por OSC 7600
	// (a lo más una vez cada entrePreguntas). Nunca con el candado tomado, y desde el
	// bucle de lectura: debe volver enseguida (quien la use hace el trabajo aparte).
	AlPreguntar func()
	// AlTransicion recibe, en orden, las marcas de inicio y fin de cada comando. La
	// llama la misma goroutine que alimenta o sondea, sin el candado tomado.
	AlTransicion func(Transicion)

	cola []Transicion // transiciones por entregar, bajo el candado
	pos  int          // posición de la marca que se está aplicando (-1 = sin byte)
}

// Nuevo crea el sensor de una terminal. umbral <= 0 usa el de por defecto.
func Nuevo(umbral time.Duration) *Sensor {
	if umbral <= 0 {
		umbral = UmbralLargoPorDefecto
	}
	return &Sensor{umbral: umbral, ahora: time.Now, subs: map[chan EstadoTerminal]struct{}{}, pos: -1}
}

// RespuestaConsulta7501 es lo único que contesta el daemon.
const RespuestaConsulta7501 = "\x1b]7501;?\x1b\\"

// Alimentar mira un trozo de la salida de la terminal. No lo modifica ni lo
// retiene. La respuesta a la consulta 7501 sale por Responder.
func (s *Sensor) Alimentar(p []byte) {
	s.mu.Lock()
	var fines []int
	evs := s.parser.alimentar(p, &fines)
	if len(evs) == 0 {
		s.mu.Unlock()
		return
	}
	responder := false
	notificar := false
	preguntar := false
	for i, ev := range evs {
		s.pos = fines[i]
		switch ev.Tipo {
		case Consulta7600:
			if ahora := s.ahora(); s.ultPregunta.IsZero() || ahora.Sub(s.ultPregunta) >= entrePreguntas {
				s.ultPregunta = ahora
				preguntar = true
			}
		case Consulta7501:
			responder = true
		case Estado7501:
			if s.aplicar7501(ev.Campos) {
				notificar = true
			}
		case Titulo:
			// Algunas shells ponen la línea de comando entera: sale por la API y el WS.
			s.est.Titulo = limpiar(Tachar(ev.Texto), maxTitulo)
		case Campana:
			ahora := s.ahora()
			s.est.Campana = ahora
			if ahora.Sub(s.ultCampana) >= entreCampanas {
				s.ultCampana = ahora
				notificar = true
			}
		case MarcaShell:
			if s.aplicarMarca(ev) {
				notificar = true
			}
		}
	}
	s.pos = -1
	s.difundir(notificar)
	f := s.Responder
	if responder {
		if ahora := s.ahora(); !s.ultRespuesta.IsZero() && ahora.Sub(s.ultRespuesta) < entreRespuestas {
			responder = false
		} else {
			s.ultRespuesta = ahora
		}
	}
	trs := s.tomarCola()
	al := s.AlPreguntar
	s.mu.Unlock()
	s.entregar(trs)
	if responder && f != nil {
		f([]byte(RespuestaConsulta7501))
	}
	if preguntar && al != nil {
		al()
	}
}

func (s *Sensor) aplicar7501(c map[string]string) bool {
	estado := c["state"]
	agente, motivo, detalle, app := "", "", "", ""
	switch estado {
	case AgenteIdle, AgenteTrabaja, AgenteBloqueo, AgenteListo:
		agente, app = estado, limpiar(c["app"], 60)
		if estado == AgenteBloqueo {
			motivo = limpiar(c["kind"], 60)
			if b, err := base64.StdEncoding.DecodeString(c["msg"]); err == nil {
				// Lo que el agente pide aprobar puede llevar secretos (un comando con
				// un token): se tachan antes de exponerlo por la API y el WebSocket.
				detalle = limpiar(Tachar(string(b)), maxDetalle)
			}
		}
	case "clear": // el agente salió
	default:
		return false
	}
	e := &s.est
	if e.Agente == agente && e.App == app && e.Motivo == motivo && e.Detalle == detalle {
		return false
	}
	e.Agente, e.App, e.Motivo, e.Detalle = agente, app, motivo, detalle
	e.Desde = s.ahora()
	return true
}

// aplicarMarca interpreta OSC 133: C empieza un comando, D lo termina (con su
// código) y A (el prompt vuelve) lo termina si nadie lo había hecho.
func (s *Sensor) aplicarMarca(ev Evento) bool {
	switch ev.Marca {
	case 'B':
		s.encolar(Transicion{Tipo: TransEntrada, Pos: s.pos})
	case 'C':
		if s.est.Fase == FaseCorriendo {
			return false
		}
		s.empezar("", 0)
		return true
	case 'D':
		if s.est.Fase != FaseCorriendo {
			// Un D sin C (la shell no marcó el inicio): se anota igual.
			s.inicioCmd = s.ahora()
		}
		var cod *int
		if ev.TieneCodigo {
			c := ev.Codigo
			cod = &c
		}
		s.terminar(cod)
		return true
	case 'A':
		if s.est.Fase != FaseCorriendo {
			return false
		}
		s.terminar(nil)
		return true
	}
	return false
}

// empezar anota un comando nuevo. Requiere el candado.
func (s *Sensor) empezar(nombre string, pgid int) {
	ahora := s.ahora()
	e := &s.est
	e.Comando, e.Fase, e.Codigo, e.Largo, e.Desde = nombre, FaseCorriendo, nil, false, ahora
	s.inicioCmd, s.pgidCmd = ahora, pgid
	s.encolar(Transicion{Tipo: TransInicio, Pos: s.pos, Nombre: nombre})
}

// terminar cierra el comando en curso con su código de salida, si se sabe. Si
// volvió a la shell un agente que no avisó de su salida, deja de contar como
// activo. Requiere el candado.
func (s *Sensor) terminar(codigo *int) {
	ahora := s.ahora()
	e := &s.est
	e.Fase, e.Desde = FaseTermino, ahora
	e.Codigo = codigo
	e.Largo = !s.inicioCmd.IsZero() && ahora.Sub(s.inicioCmd) >= s.umbral
	if e.Agente != "" {
		e.Agente, e.App, e.Motivo, e.Detalle = "", "", "", ""
	}
	s.pgidTerminado = s.pgidCmd
	s.pgidCmd = 0
	var cod *int
	if codigo != nil {
		c := *codigo
		cod = &c
	}
	s.encolar(Transicion{Tipo: TransFin, Pos: s.pos, Codigo: cod})
}

// encolar anota una transición para entregarla al soltar el candado. Requiere
// el candado.
func (s *Sensor) encolar(t Transicion) {
	if s.AlTransicion != nil {
		s.cola = append(s.cola, t)
	}
}

// tomarCola saca las transiciones pendientes. Requiere el candado.
func (s *Sensor) tomarCola() []Transicion {
	trs := s.cola
	s.cola = nil
	return trs
}

// entregar da las transiciones a quien las escucha. Nunca con el candado tomado.
func (s *Sensor) entregar(trs []Transicion) {
	if s.AlTransicion == nil {
		return
	}
	for _, t := range trs {
		s.AlTransicion(t)
	}
}

// PrimerPlano recibe lo que averiguó el sondeo: el grupo de procesos en primer
// plano de la PTY, su nombre y el grupo de la propia shell (base). ok=false si no
// se pudo averiguar (otro SO, el proceso ya no existe): se ignora.
func (s *Sensor) PrimerPlano(pgid int, nombre string, base int, ok bool) {
	if !ok {
		return
	}
	s.mu.Lock()
	cambio := false
	e := &s.est
	switch {
	case pgid == base:
		s.pgidTerminado, s.candidato = 0, 0
		if e.Fase == FaseCorriendo {
			s.terminar(nil)
			cambio = true
		}
	case e.Fase == FaseCorriendo:
		s.candidato = 0
		if pgid != s.pgidCmd || nombre != e.Comando {
			// Otro grupo toma la terminal (un subproceso, otro programa): mismo comando en curso.
			s.pgidCmd, e.Comando = pgid, nombre
			cambio = true
		}
		if !e.Largo && s.ahora().Sub(s.inicioCmd) >= s.umbral {
			e.Largo = true
			cambio = true
		}
	case pgid != s.pgidTerminado:
		// Un comando nuevo exige ver el mismo grupo en dos sondeos seguidos (o la marca
		// OSC 133 C): los subprocesos efímeros de la shell (ganchos del prompt) toman el
		// primer plano unos milisegundos y no deben pisar el «terminó» del comando anterior.
		if pgid != s.candidato {
			s.candidato = pgid
			break
		}
		s.candidato = 0
		s.empezar(nombre, pgid)
		cambio = true
	}
	s.difundir(cambio)
	trs := s.tomarCola()
	s.mu.Unlock()
	s.entregar(trs)
}

// Cerrar se llama cuando el proceso de la terminal termina: ya no hay agente ni
// comando en curso.
func (s *Sensor) Cerrar() {
	s.mu.Lock()
	cambio := false
	if s.est.Agente != "" {
		s.est.Agente, s.est.App, s.est.Motivo, s.est.Detalle = "", "", "", ""
		s.est.Desde = s.ahora()
		cambio = true
	}
	if s.est.Fase == FaseCorriendo {
		s.terminar(nil)
		cambio = true
	}
	s.difundir(cambio)
	trs := s.tomarCola()
	s.mu.Unlock()
	s.entregar(trs)
}

// Estado devuelve una copia del estado actual.
func (s *Sensor) Estado() EstadoTerminal {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.copiaEstado()
}

func (s *Sensor) copiaEstado() EstadoTerminal {
	e := s.est
	if e.Codigo != nil {
		c := *e.Codigo
		e.Codigo = &c
	}
	return e
}

// Suscribir devuelve un canal con los cambios de estado (el último gana: si el
// lector no drena, se queda con el más reciente) y la función que lo suelta. El
// canal no se cierra; quien lo usa sale por su propio contexto.
func (s *Sensor) Suscribir() (<-chan EstadoTerminal, func()) {
	ch := make(chan EstadoTerminal, 1)
	s.mu.Lock()
	s.subs[ch] = struct{}{}
	s.mu.Unlock()
	return ch, func() {
		s.mu.Lock()
		delete(s.subs, ch)
		s.mu.Unlock()
	}
}

// difundir entrega el estado actual a cada suscriptor sin bloquear: si su canal
// está lleno, se reemplaza lo pendiente por lo más nuevo. Se hace con el candado
// tomado para que dos orígenes (la lectura y el sondeo) no entreguen fuera de orden.
// Requiere el candado.
func (s *Sensor) difundir(hay bool) {
	if !hay || len(s.subs) == 0 {
		return
	}
	est := s.copiaEstado()
	for c := range s.subs {
		for {
			select {
			case c <- est:
			default:
				select {
				case <-c:
					continue
				default:
				}
			}
			break
		}
	}
}

// limpiar deja un texto de una línea: sin caracteres de control, UTF-8 válido y
// recortado a max runas.
func limpiar(s string, max int) string {
	s = strings.ToValidUTF8(s, "")
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) > max {
		r := []rune(s)
		s = string(r[:max]) + "…"
	}
	return s
}
