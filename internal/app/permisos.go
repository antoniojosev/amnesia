package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/antoniojosev/amnesia/internal/agente"
	"github.com/antoniojosev/amnesia/internal/permisos"
)

// Decisiones que puede tomar la persona sobre un permiso.
const (
	DecisionAprobar  = "aprobar"
	DecisionRechazar = "rechazar"
	DecisionSiempre  = "siempre"
	// DecisionResponder contesta una pregunta (AskUserQuestion) con sus respuestas;
	// DecisionTerminal la devuelve a la terminal: el agente pregunta allí, como siempre.
	DecisionResponder = "responder"
	DecisionTerminal  = "terminal"
)

// Lo que se le dice al agente (la respuesta del hook).
const (
	RespuestaAllow = "allow"
	RespuestaDeny  = "deny"
)

// Quién decidió, en ResultadoPermiso.Origen.
const (
	OrigenPersona = "persona" // la persona, desde la interfaz
	OrigenRegla   = "regla"   // una regla «siempre» de esa sesión
)

// MaxPermisosPendientes acota lo que puede esperar una decisión a la vez: pasado el tope, los
// pedidos nuevos no se deciden aquí y el agente pregunta en su terminal. Un proceso que inunde el
// daemon de pedidos no llena la ventana de la persona.
const MaxPermisosPendientes = 64

var (
	// ErrPermisoNoExiste es lo que devuelve Decidir con un permiso que ya no está
	// pendiente: lo decidió otra pestaña, venció la espera o el agente lo cerró.
	ErrPermisoNoExiste = errors.New("el permiso ya no está pendiente")
	// ErrDecisionInvalida es una decisión que no es aprobar, rechazar ni siempre.
	ErrDecisionInvalida = errors.New("la decisión debe ser aprobar, rechazar o siempre")
	// ErrReglaNoExiste es lo que devuelve QuitarRegla con una regla que no está.
	ErrReglaNoExiste = errors.New("la regla no existe")
)

// Permiso es lo que un agente pide hacer y espera que la persona decida.
type Permiso struct {
	ID string `json:"id"`
	// Sesion es lo que identifica a la sesión del agente: la que lanzó amnesia
	// (Trabajar, sesiones) o, en un agente abierto a mano, la que él mismo informa
	// (y, si no, su terminal). Las reglas «siempre» se atan a ella.
	Sesion   string `json:"sesion"`
	Terminal string `json:"terminal,omitempty"`
	// Workspace y Tarjeta ubican el pedido (vacíos fuera de un workspace).
	Workspace string `json:"workspace,omitempty"`
	Tarjeta   string `json:"tarjeta,omitempty"`
	// Hilo e HiloClave son el hilo de la sesión (su id y su clave legible,
	// «NUB-H12»), si la lanzó amnesia en un hilo.
	Hilo      string `json:"hilo,omitempty"`
	HiloClave string `json:"hilo_clave,omitempty"`
	Agente    string `json:"agente"`
	// Herramienta es la del agente (Bash, Write, mcp__…). Detalle es lo que va a
	// hacer: el comando o el diff completo (cortado en permisos.MaxDetalle).
	Herramienta string `json:"herramienta"`
	Detalle     string `json:"detalle"`
	Truncado    bool   `json:"truncado,omitempty"`
	// Destructivo es el patrón de permisos.destructivos con el que coincide
	// ("" si no): ese pedido pregunta siempre, aunque haya una regla.
	Destructivo string `json:"destructivo,omitempty"`
	// Tipo es "" en el permiso de una herramienta, TipoContexto en la confirmación de
	// dar contexto a un host remoto (permisos_contexto.go; Destino es entonces ese host)
	// y TipoPregunta cuando el agente hace una pregunta con opciones (Preguntas).
	Tipo      string              `json:"tipo,omitempty"`
	Preguntas []permisos.Pregunta `json:"preguntas,omitempty"`
	Programa  string              `json:"programa,omitempty"` // ssh, docker…: el que lleva a Destino
	Destino   string              `json:"destino,omitempty"`
	Fecha     time.Time           `json:"fecha"`
}

// ReglaPermiso es un «siempre»: esa herramienta, en esa sesión, sin preguntar
// (menos lo destructivo). Vive en la memoria del daemon y muere con la sesión.
type ReglaPermiso struct {
	ID          string `json:"id"`
	Sesion      string `json:"sesion"`
	Terminal    string `json:"terminal,omitempty"`
	Workspace   string `json:"workspace,omitempty"`
	Herramienta string `json:"herramienta"`
	// Tipo y Destino: ver Permiso. Un «siempre para este host» no depende de una sesión
	// ni de una terminal y, a diferencia del de una herramienta, se guarda en disco.
	Tipo     string    `json:"tipo,omitempty"`
	Programa string    `json:"programa,omitempty"`
	Destino  string    `json:"destino,omitempty"`
	Desde    time.Time `json:"desde"`
}

// PeticionPermiso es lo que manda el hook (amnesia hook permiso) o el plugin de
// OpenCode cuando el agente va a preguntar por un permiso.
type PeticionPermiso struct {
	// Sesion es la sesión que lanzó este daemon (Trabajar, sesiones); vacía en un
	// agente abierto a mano, que se identifica por su Terminal.
	Sesion   string `json:"sesion,omitempty"`
	Terminal string `json:"terminal,omitempty"`
	// SesionAgente es la sesión que informa el propio agente (session_id de
	// Claude, sessionID de OpenCode): una terminal puede ver pasar varias.
	SesionAgente string `json:"sesion_agente,omitempty"`
	Cwd          string `json:"cwd,omitempty"`
	Agente       string `json:"agente,omitempty"` // claude, opencode…
	Herramienta  string `json:"herramienta"`
	// Entrada es la entrada de la herramienta tal como la manda Claude; Detalle,
	// el texto ya armado (lo manda OpenCode). Si va Detalle, manda sobre Entrada.
	Entrada json.RawMessage `json:"entrada,omitempty"`
	Detalle string          `json:"detalle,omitempty"`
}

// ResultadoPermiso es la respuesta al agente. Decision vacía = no decide nada:
// el agente pregunta como siempre en su terminal.
type ResultadoPermiso struct {
	Decision string `json:"decision"`
	Mensaje  string `json:"mensaje,omitempty"`
	Origen   string `json:"origen,omitempty"`
	// Respuestas son las de una pregunta contestada desde la interfaz: texto de la
	// pregunta → respuesta (las múltiples van separadas por ", ").
	Respuestas map[string]string `json:"respuestas,omitempty"`
}

// Vacio dice si no se decidió nada (el agente pregunta como siempre).
func (r ResultadoPermiso) Vacio() bool {
	return r.Decision == "" && r.Mensaje == "" && r.Origen == "" && len(r.Respuestas) == 0
}

// TipoPregunta marca un pedido que no es un permiso sino una pregunta con opciones.
const TipoPregunta = "pregunta"

// decisionTomada es lo que la interfaz decidió sobre un pedido pendiente.
type decisionTomada struct {
	decision   string
	respuestas map[string]string
}

// EstadoPermisos es lo que la interfaz muestra: lo que espera una decisión y las
// reglas «siempre» vivas.
type EstadoPermisos struct {
	Pendientes []Permiso      `json:"pendientes"`
	Reglas     []ReglaPermiso `json:"reglas"`
}

// VistaPermisos es el estado más lo que la interfaz necesita para explicarlo.
type VistaPermisos struct {
	EstadoPermisos
	// EsperaS son los segundos que espera el hook con la interfaz abierta.
	EsperaS int `json:"espera_s"`
	// Destructivos son los patrones que siempre preguntan, por workspace; la clave
	// "" es la lista general (la del daemon o la de por defecto).
	Destructivos map[string][]string `json:"destructivos"`
}

// Permisos decide los permisos de los agentes desde la interfaz: guarda lo que
// espera una decisión, las reglas «siempre» de cada sesión y cuántas pestañas de
// la interfaz están conectadas. Todo en memoria: nada de esto sobrevive al
// daemon, a propósito (un «siempre» no debe sobrevivir a la sesión, ni un
// permiso pendiente a quien lo pidió).
//
// Nunca aprueba nada por su cuenta: cualquier fallo, plazo vencido o falta de
// interfaz termina en «no decide» y el agente pregunta en su terminal.
type Permisos struct {
	Trabajo *Trabajo
	// Espera es cuánto espera una decisión con la interfaz conectada (0 = no
	// espera nunca). Sin ninguna pestaña conectada no se espera, valga lo que valga.
	Espera time.Duration
	// Destructivos es la lista general de comandos que siempre preguntan (vacía =
	// la de por defecto); un workspace puede fijar la suya.
	Destructivos []string
	// Reloj da la hora actual (nil = time.Now).
	Reloj func() time.Time

	mu         sync.Mutex
	pendientes map[string]*pendiente
	reglas     map[string]ReglaPermiso // por id
	uis        int                     // pestañas conectadas
	subs       map[chan struct{}]struct{}

	// Contexto a hosts remotos (permisos_contexto.go).
	concesiones map[string]time.Time // terminal+destino → hasta cuándo vale el «aprobar»
	rechazos    map[string]time.Time // terminal+destino → hasta cuándo no se vuelve a preguntar
	hostsFijos  map[string]string    // «programa:destino» → id de su regla «siempre»
	archivoHost string               // dónde se guardan los hosts «siempre» ("" = solo en memoria)
}

type pendiente struct {
	Permiso
	decision chan decisionTomada // buffer 1; recibe la primera decisión (nil en la confirmación de contexto)
	decidido bool
	vence    *time.Timer // la confirmación de contexto caduca sola
}

var _ agente.Permisos = (*Permisos)(nil)

// NuevoPermisos arma los permisos del daemon y los deja como el Permisos de t.
func NuevoPermisos(t *Trabajo, espera time.Duration, destructivos []string) *Permisos {
	p := &Permisos{Trabajo: t, Espera: espera, Destructivos: destructivos}
	t.Permisos = p
	return p
}

func (p *Permisos) ahora() time.Time {
	if p.Reloj != nil {
		return p.Reloj()
	}
	return time.Now()
}

func nuevoID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// ---- Interfaz conectada ----

// ConectarUI cuenta una pestaña de la interfaz conectada hasta que se llame a
// soltar. Mientras haya alguna, el hook espera la decisión; sin ninguna, no.
func (p *Permisos) ConectarUI() (soltar func()) {
	if p == nil {
		return func() {}
	}
	p.mu.Lock()
	p.uis++
	p.mu.Unlock()
	var una sync.Once
	return func() {
		una.Do(func() {
			p.mu.Lock()
			p.uis--
			p.mu.Unlock()
		})
	}
}

// HayUI dice si hay alguna pestaña de la interfaz conectada.
func (p *Permisos) HayUI() bool {
	if p == nil {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.uis > 0
}

// Suscribir avisa (sin datos, y juntando avisos seguidos) cada vez que cambia lo
// pendiente o las reglas: quien escucha vuelve a pedir Estado.
func (p *Permisos) Suscribir() (<-chan struct{}, func()) {
	c := make(chan struct{}, 1)
	p.mu.Lock()
	if p.subs == nil {
		p.subs = map[chan struct{}]struct{}{}
	}
	p.subs[c] = struct{}{}
	p.mu.Unlock()
	return c, func() {
		p.mu.Lock()
		delete(p.subs, c)
		p.mu.Unlock()
	}
}

// avisar despierta a los suscriptores. Con p.mu tomado.
func (p *Permisos) avisar() {
	for c := range p.subs {
		select {
		case c <- struct{}{}:
		default:
		}
	}
}

// ---- Lo que pide el agente ----

// patrones son los destructivos que rigen en el workspace.
func (p *Permisos) patrones(workspace string) []string {
	if p.Trabajo != nil && workspace != "" {
		if ws, ok := p.Trabajo.WorkspacePorNombre(workspace); ok {
			return permisos.Efectivos(ws.Permisos.Destructivos, p.Destructivos)
		}
	}
	return permisos.Efectivos(p.Destructivos)
}

// identidad resuelve quién pregunta: ok=false si no es una sesión de este
// daemon ni una terminal viva suya (nadie crea pedidos con nombres inventados).
func (p *Permisos) identidad(pet PeticionPermiso) (sesion, terminal, workspace, tarjeta string, ok bool) {
	t := p.Trabajo
	if t == nil {
		return "", "", "", "", false
	}
	if pet.Sesion != "" {
		s, hay := t.Sesiones.Obtener(pet.Sesion)
		if !hay {
			return "", "", "", "", false
		}
		ws := s.Workspace
		if ws == "" && s.Tablero != "" {
			if w, hay := t.Workspace(s.Tablero); hay {
				ws = w.Nombre
			}
		}
		return s.ID, s.Terminal, ws, s.Tarjeta, true
	}
	if pet.Terminal == "" || t.Terminales == nil {
		return "", "", "", "", false
	}
	if term, err := t.Terminales.Obtener(pet.Terminal); err != nil || !term.Info().Viva {
		return "", "", "", "", false
	}
	sesion = pet.SesionAgente
	if sesion == "" {
		sesion = pet.Terminal
	}
	// Un `claude --resume <id>` de una sesión que lanzó amnesia, en otra terminal:
	// no se hace pasar por ella (ni sus reglas ni su estado); pregunta el agente.
	if _, gestionada := t.Sesiones.Obtener(sesion); gestionada {
		return "", "", "", "", false
	}
	if pet.Cwd != "" {
		if u, hay := t.ubicar(filepath.Clean(pet.Cwd)); hay {
			workspace = u.WS.Nombre
			if u.Tarjeta != nil {
				tarjeta = u.Tarjeta.ID
			}
		}
	}
	return sesion, pet.Terminal, workspace, tarjeta, true
}

// Pedir resuelve el permiso que pide un agente: lo permite una regla «siempre»
// (salvo en lo destructivo), lo decide la persona desde la interfaz, o no se
// decide nada. Con la interfaz conectada espera la decisión hasta p.Espera; sin
// ninguna, o vencida la espera, o si ctx termina (el agente cerró el hook porque
// la persona contestó en su terminal), devuelve «sin decisión» y el agente
// pregunta como siempre. Jamás devuelve allow sin una regla o una persona.
func (p *Permisos) Pedir(ctx context.Context, pet PeticionPermiso) ResultadoPermiso {
	if p == nil || strings.TrimSpace(pet.Herramienta) == "" {
		return ResultadoPermiso{}
	}
	sesion, terminal, ws, tarjeta, ok := p.identidad(pet)
	if !ok {
		return ResultadoPermiso{}
	}
	// El texto entero decide si es destructivo; solo lo que se muestra se recorta.
	completo := pet.Detalle
	if completo == "" {
		completo = permisos.DetalleCompleto(pet.Herramienta, pet.Entrada)
	}
	detalle, truncado := permisos.Recortar(completo)
	agt := pet.Agente
	if agt == "" {
		agt = "claude"
	}
	perm := Permiso{
		ID: nuevoID(), Sesion: sesion, Terminal: terminal, Workspace: ws, Tarjeta: tarjeta,
		Agente: agt, Herramienta: pet.Herramienta, Detalle: detalle, Truncado: truncado, Fecha: p.ahora(),
	}
	// Una pregunta con opciones no es un permiso: se pinta con sus opciones y se contesta.
	if permisos.EsPregunta(pet.Herramienta) {
		if ps := permisos.Preguntas(pet.Entrada); ps != nil {
			perm.Tipo, perm.Preguntas = TipoPregunta, ps
			perm.Detalle, perm.Truncado = permisos.Recortar(permisos.DetallePregunta(ps))
		}
	}
	if p.Trabajo != nil && p.Trabajo.Sesiones != nil {
		if s, hay := p.Trabajo.Sesiones.Obtener(sesion); hay {
			perm.Hilo, perm.HiloClave = s.Hilo, s.HiloClave
		}
	}
	if !permisos.EsEdicion(pet.Herramienta) {
		if patron, hay := permisos.Destructivo(completo, p.patrones(ws)); hay {
			perm.Destructivo = patron
		}
	}

	// Una regla vale solo en la terminal donde se dio, no en otra que reanude esa
	// misma sesión (en un agente abierto a mano la sesión la informa el agente).
	p.mu.Lock()
	regla := perm.Destructivo == "" && p.reglaVigente(sesion, terminal, pet.Herramienta)
	p.mu.Unlock()
	if regla {
		// Lo resuelve la regla: la sesión no pasa a «te necesita» ni vuelve (cada paso
		// emitiría cambios y reiniciaría Desde, que la Mesa usa para ordenar).
		return ResultadoPermiso{Decision: RespuestaAllow, Origen: OrigenRegla}
	}
	p.marcarSesion(sesion, true, pet.Herramienta)

	p.mu.Lock()
	espera := p.Espera
	if p.uis == 0 || espera <= 0 || len(p.pendientes) >= MaxPermisosPendientes {
		p.mu.Unlock()
		return ResultadoPermiso{} // sin interfaz delante: pregunta el agente
	}
	if p.pendientes == nil {
		p.pendientes = map[string]*pendiente{}
	}
	pd := &pendiente{Permiso: perm, decision: make(chan decisionTomada, 1)}
	p.pendientes[perm.ID] = pd
	p.avisar()
	p.mu.Unlock()

	timer := time.NewTimer(espera)
	defer timer.Stop()
	var tomada decisionTomada
	select {
	case tomada = <-pd.decision:
	case <-timer.C:
	case <-ctx.Done():
	}
	p.mu.Lock()
	delete(p.pendientes, perm.ID)
	// Una decisión que llegó justo al vencer la espera cuenta: la persona la tomó.
	select {
	case tomada = <-pd.decision:
	default:
	}
	decision := tomada.decision
	var res ResultadoPermiso
	switch decision {
	case DecisionResponder:
		res = ResultadoPermiso{Decision: RespuestaAllow, Origen: OrigenPersona, Respuestas: tomada.respuestas}
	case DecisionTerminal:
		// Sin decisión: el agente hace su pregunta en la terminal.
	case DecisionAprobar:
		res = ResultadoPermiso{Decision: RespuestaAllow, Origen: OrigenPersona}
	case DecisionRechazar:
		res = ResultadoPermiso{Decision: RespuestaDeny, Origen: OrigenPersona, Mensaje: "La persona rechazó este permiso desde la interfaz de amnesia."}
	case DecisionSiempre:
		res = ResultadoPermiso{Decision: RespuestaAllow, Origen: OrigenPersona}
		if perm.Destructivo == "" {
			p.nuevaRegla(perm)
		}
	}
	p.avisar()
	p.mu.Unlock()
	if res.Decision != "" {
		p.marcarSesion(sesion, false, "")
	}
	return res
}

// reglaVigente: ¿hay un «siempre» para esa herramienta en esa sesión y esa
// terminal? La de una sesión que lanzó amnesia no cambia. Con p.mu tomado.
func (p *Permisos) reglaVigente(sesion, terminal, herramienta string) bool {
	for _, r := range p.reglas {
		if r.Sesion == sesion && r.Herramienta == herramienta && r.Terminal == terminal {
			return true
		}
	}
	return false
}

// nuevaRegla guarda el «siempre» (una sola por sesión y herramienta). Con p.mu tomado.
func (p *Permisos) nuevaRegla(perm Permiso) {
	if p.reglaVigente(perm.Sesion, perm.Terminal, perm.Herramienta) {
		return
	}
	if p.reglas == nil {
		p.reglas = map[string]ReglaPermiso{}
	}
	id := nuevoID()
	p.reglas[id] = ReglaPermiso{ID: id, Sesion: perm.Sesion, Terminal: perm.Terminal, Workspace: perm.Workspace, Herramienta: perm.Herramienta, Desde: p.ahora()}
}

// marcarSesion refleja en la sesión que lanzó amnesia que espera un permiso (la
// Mesa la pone en «te necesita») y, decidido, que vuelve a trabajar. Lo que hacía
// el hook http PermissionRequest antes de que lo decidiera la persona.
func (p *Permisos) marcarSesion(id string, espera bool, herramienta string) {
	if p.Trabajo == nil || p.Trabajo.Sesiones == nil {
		return
	}
	p.Trabajo.Sesiones.Actualizar(id, func(s *agente.Sesion) {
		switch {
		case espera:
			s.Estado, s.Motivo, s.Necesita = agente.TeNecesita, "pide permiso para "+herramienta, agente.NecesitaPermiso
		case s.Estado == agente.TeNecesita && s.Necesita == agente.NecesitaPermiso:
			s.Estado, s.Motivo, s.Necesita = agente.Trabajando, "", ""
		}
	})
}

// ---- Lo que decide la persona ----

// Decidir resuelve un permiso pendiente. «siempre» sobre un destructivo vale solo
// esta vez: no crea regla (se devuelve regla=false).
func (p *Permisos) Decidir(id, decision string) (regla bool, err error) {
	return p.DecidirCon(id, decision, nil)
}

// DecidirCon es Decidir con las respuestas de una pregunta. «responder» exige
// una respuesta por pregunta; «terminal» devuelve la pregunta a la consola del
// agente. Ninguna de las dos vale para un permiso corriente.
func (p *Permisos) DecidirCon(id, decision string, respuestas map[string]string) (regla bool, err error) {
	switch decision {
	case DecisionAprobar, DecisionRechazar, DecisionSiempre, DecisionResponder, DecisionTerminal:
	default:
		return false, ErrDecisionInvalida
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	pd, ok := p.pendientes[id]
	if !ok || pd.decidido {
		return false, ErrPermisoNoExiste
	}
	esPregunta := pd.Tipo == TipoPregunta
	if (decision == DecisionResponder || decision == DecisionTerminal) != esPregunta && decision != DecisionRechazar {
		return false, ErrDecisionInvalida
	}
	if decision == DecisionResponder {
		for _, q := range pd.Preguntas {
			if strings.TrimSpace(respuestas[q.Texto]) == "" {
				return false, fmt.Errorf("%w: falta la respuesta a «%s»", ErrDecisionInvalida, q.Texto)
			}
		}
	}
	pd.decidido = true
	if pd.Tipo == TipoContexto {
		p.resolverContexto(pd, decision)
		return decision == DecisionSiempre, nil
	}
	pd.decision <- decisionTomada{decision: decision, respuestas: respuestas}
	return decision == DecisionSiempre && pd.Destructivo == "", nil
}

// QuitarRegla retira un «siempre»: esa herramienta vuelve a preguntar.
func (p *Permisos) QuitarRegla(id string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	r, ok := p.reglas[id]
	if !ok {
		return ErrReglaNoExiste
	}
	delete(p.reglas, id)
	if r.Tipo == TipoContexto {
		delete(p.hostsFijos, claveHost(r.Programa, r.Destino))
		p.guardarHosts()
	}
	p.avisar()
	return nil
}

// ---- Vida de las reglas ----

// Baja olvida las reglas de la sesión: un «siempre» solo vale mientras vive.
func (p *Permisos) Baja(sesion string) {
	if p == nil || sesion == "" {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.olvidar(func(r ReglaPermiso) bool { return r.Sesion == sesion })
}

// BajaTerminal olvida las reglas de lo que corrió en la terminal (se cerró).
func (p *Permisos) BajaTerminal(terminal string) {
	if p == nil || terminal == "" {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.olvidar(func(r ReglaPermiso) bool { return r.Terminal == terminal })
	p.olvidarContexto(terminal)
}

func (p *Permisos) olvidar(quitar func(ReglaPermiso) bool) {
	cambio := false
	for id, r := range p.reglas {
		if quitar(r) {
			delete(p.reglas, id)
			cambio = true
		}
	}
	if cambio {
		p.avisar()
	}
}

// ---- Lo que ve la interfaz ----

// FiltroPermisos acota Estado: vacío = todo.
type FiltroPermisos struct {
	Workspace string
	Terminal  string
}

// Estado lista lo pendiente (el más antiguo primero) y las reglas vivas.
func (p *Permisos) Estado(f FiltroPermisos) EstadoPermisos {
	out := EstadoPermisos{Pendientes: []Permiso{}, Reglas: []ReglaPermiso{}}
	if p == nil {
		return out
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, pd := range p.pendientes {
		if (f.Workspace == "" || pd.Workspace == f.Workspace) && (f.Terminal == "" || pd.Terminal == f.Terminal) {
			out.Pendientes = append(out.Pendientes, pd.Permiso)
		}
	}
	for _, r := range p.reglas {
		if (f.Workspace == "" || r.Workspace == f.Workspace) && (f.Terminal == "" || r.Terminal == f.Terminal) {
			out.Reglas = append(out.Reglas, r)
		}
	}
	sort.Slice(out.Pendientes, func(i, j int) bool { return out.Pendientes[i].Fecha.Before(out.Pendientes[j].Fecha) })
	sort.Slice(out.Reglas, func(i, j int) bool { return out.Reglas[i].Desde.Before(out.Reglas[j].Desde) })
	return out
}

// Vista es Estado más la espera y los destructivos de cada workspace.
func (p *Permisos) Vista(f FiltroPermisos) VistaPermisos {
	v := VistaPermisos{EstadoPermisos: p.Estado(f), Destructivos: map[string][]string{}}
	if p == nil {
		v.Destructivos[""] = permisos.Efectivos()
		return v
	}
	v.EsperaS = int(p.Espera / time.Second)
	v.Destructivos[""] = p.patrones("")
	if p.Trabajo != nil {
		for _, ws := range p.Trabajo.Workspaces() {
			v.Destructivos[ws.Nombre] = p.patrones(ws.Nombre)
		}
	}
	return v
}
