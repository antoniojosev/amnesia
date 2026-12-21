package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"time"

	"github.com/antoniojosev/amnesia/internal/agente"
	"github.com/antoniojosev/amnesia/internal/canal"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/pty"
	"github.com/antoniojosev/amnesia/internal/sensor"
)

// Avisos conecta el canal de avisos (internal/canal) con las sesiones y las
// terminales del daemon: dice qué sigue cada sesión, le entrega lo pendiente y
// la da de baja cuando termina. Todos sus métodos admiten un *Avisos nil (no
// hacen nada): un daemon sin memoria no tiene canal.
type Avisos struct {
	Trabajo *Trabajo
	Canal   *canal.Canal
}

var _ agente.Avisos = (*Avisos)(nil)

// pistaHerramienta es cómo pide el detalle una sesión que lanzó amnesia.
const pistaHerramienta = "pídelo con la herramienta context_changes"

func (a *Avisos) activo() bool { return a != nil && a.Canal != nil && a.Trabajo != nil }

func (a *Avisos) log() *slog.Logger { return slog.Default() }

// alcanceSesion es lo que sigue una sesión que lanzó amnesia: su tarjeta, su
// entorno, su hilo y las terminales de su workspace. ok=false si no se sabe a
// qué workspace pertenece.
func (a *Avisos) alcanceSesion(s agente.Sesion) (canal.Alcance, bool) {
	ws := s.Workspace
	if ws == "" && s.Tablero != "" {
		if w, ok := a.Trabajo.Workspace(s.Tablero); ok {
			ws = w.Nombre
		}
	}
	if ws == "" || s.ID == "" {
		return canal.Alcance{}, false
	}
	id := s.ID
	return canal.Alcance{
		Sesion: id, Workspace: ws, Tablero: s.Tablero, Tarjeta: s.Tarjeta, Hilo: s.Hilo, Terminal: s.Terminal,
		HiloActual: func() string {
			if x, ok := a.Trabajo.Sesiones.Obtener(id); ok {
				return x.Hilo
			}
			return ""
		},
		Trabajando: func() bool {
			x, ok := a.Trabajo.Sesiones.Obtener(id)
			return ok && x.Estado == agente.Trabajando
		},
	}, true
}

// Alta empieza a seguir la sesión (idempotente).
func (a *Avisos) Alta(s agente.Sesion) {
	if !a.activo() {
		return
	}
	al, ok := a.alcanceSesion(s)
	if !ok {
		return
	}
	if err := a.Canal.Alta(al); err != nil {
		a.log().Warn("canal: seguir la sesión", "sesion", s.ID, "err", err)
	}
}

// Entregar da el texto de los avisos pendientes de la sesión, una sola vez (vacío
// si no hay). La spec que la sesión ya vio no cuenta.
func (a *Avisos) Entregar(s agente.Sesion) string {
	if !a.activo() {
		return ""
	}
	a.Alta(s)
	e, err := a.Canal.Entregar(context.Background(), s.ID, canal.Opciones{Vista: canal.Vista{SpecVista: s.SpecVista}})
	if err != nil {
		if !errorsEsDesconocida(err) {
			a.log().Warn("canal: entregar avisos", "sesion", s.ID, "err", err)
		}
		return ""
	}
	a.Trabajo.registrarEntregaAvisos(s, e)
	return e.Texto(pistaHerramienta)
}

// ErrSesionSinCanal es lo que devuelve EmpujarAltas si la sesión no es una de las
// que lanzó este daemon (la entrega inmediata solo existe para ellas).
var ErrSesionSinCanal = errors.New("la sesión no es de este daemon: no hay entrega inmediata")

// ConoceSesion dice si EmpujarAltas puede atender esa sesión.
func (a *Avisos) ConoceSesion(sesion string) bool {
	if !a.activo() {
		return false
	}
	_, ok := a.Trabajo.Sesiones.Obtener(sesion)
	return ok
}

// EmpujarAltas entrega al momento los avisos de prioridad alta de la sesión: da
// los que ya esperan y, mientras ctx viva, cada uno que llegue, llamando a enviar
// con el texto listo para el agente. Si enviar falla, el aviso sigue pendiente y
// llegará con el siguiente mensaje. Solo para sesiones que lanzó este daemon.
// Vuelve cuando ctx termina (con su error) o si la sesión deja de existir.
func (a *Avisos) EmpujarAltas(ctx context.Context, sesion string, enviar func(texto string) error) error {
	if !a.activo() {
		return canal.ErrSinMemoria
	}
	s, ok := a.Trabajo.Sesiones.Obtener(sesion)
	if !ok {
		return fmt.Errorf("%w: %s", ErrSesionSinCanal, sesion)
	}
	a.Alta(s)
	senales, soltar := a.Canal.SuscribirAltas(sesion)
	defer soltar()
	for {
		e, err := a.Canal.EntregarAltas(ctx, sesion, func(e canal.Entrega) error {
			return enviar(e.TextoInmediato(pistaHerramienta))
		})
		if err == nil {
			a.Trabajo.registrarEntregaAvisos(s, e)
		} else {
			if errorsEsDesconocida(err) || ctx.Err() != nil {
				return err // la sesión terminó o quien escuchaba se fue
			}
			// Un envío fallido o un fallo de memoria: lo pendiente espera a que llegue un
			// aviso nuevo o a que la persona escriba. No se reintenta en bucle.
			a.log().Warn("canal: empujar avisos alta", "sesion", sesion, "err", err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-senales:
		}
	}
}

// registrarEntregaAvisos anota, por bloque, lo que costaron los avisos que se
// entregaron con su texto (los resumidos no llevan texto y no se cuentan; los de
// spec, columna y demás no son un bloque).
func (t *Trabajo) registrarEntregaAvisos(s agente.Sesion, e canal.Entrega) {
	for b, tokens := range canal.TokensPorBloque(e.Completos) {
		t.registrarEntrega(s, b, tokens)
	}
}

// AlResultadoDeTests lleva a las sesiones de la tarjeta el resultado de una
// corrida de tests (ver canal.AlResultadoDeTests). Sin canal no hace nada.
func (a *Avisos) AlResultadoDeTests(tablero, tarjeta, origen string, r canal.ResultadoTests) {
	if !a.activo() {
		return
	}
	a.Canal.AlResultadoDeTests(tablero, tarjeta, origen, r)
}

// Baja deja de seguir la sesión y descarta lo que le quedaba pendiente.
func (a *Avisos) Baja(sesion string) {
	if a != nil && a.Trabajo != nil {
		a.Trabajo.olvidarInicio(sesion)
	}
	if !a.activo() {
		return
	}
	a.Canal.Baja(sesion)
}

// MaxCambiosMostrados es cuántos avisos, los más nuevos, muestra context_changes.
const MaxCambiosMostrados = 50

// Cambios da el detalle de lo que pasó desde ese instante (lo entregado, lo
// resumido y lo pendiente), hasta 200 avisos, los más nuevos, y da por entregado
// lo que seguía pendiente entre los MaxCambiosMostrados últimos: quien lo pide ya
// lo está leyendo. No gasta la cuota de la hora.
func (a *Avisos) Cambios(ctx context.Context, s agente.Sesion, desde time.Time) ([]domain.AvisoCanal, error) {
	if !a.activo() {
		return nil, canal.ErrSinMemoria
	}
	a.Alta(s)
	as, err := a.Canal.Cambios(ctx, s.ID, desde, 200)
	if err != nil {
		return nil, err
	}
	vistos := as[max(len(as)-MaxCambiosMostrados, 0):]
	var pend []string
	for _, x := range vistos {
		if x.Pendiente() {
			pend = append(pend, x.ID)
		}
	}
	if len(pend) > 0 {
		if _, err := a.Canal.MarcarEntregados(ctx, s.ID, nil, pend); err != nil {
			return nil, err
		}
	}
	// Pedir el detalle de un aviso es usar el bloque del que habla.
	usados := map[canal.Bloque]bool{}
	for _, x := range vistos {
		if b, ok := canal.BloqueDeAviso(x); ok && !usados[b] {
			usados[b] = true
			a.Trabajo.registrarUso(s, b, domain.UsoAviso)
		}
	}
	return as, nil
}

// ---- Agentes abiertos a mano en una terminal ----

// PeticionAvisosTerminal es lo que manda el hook de un agente abierto a mano en
// una terminal de amnesia (o el plugin de OpenCode) con cada mensaje.
type PeticionAvisosTerminal struct {
	Terminal string `json:"terminal"`
	Cwd      string `json:"cwd"`
	Agente   string `json:"agente,omitempty"` // claude, opencode…
	// Ver pide los avisos sin darlos por entregados y con sus ids: quien los pide
	// los confirma después (POST …/avisos/entregados) cuando de verdad los llevó al
	// modelo. Lo usa el plugin de OpenCode, cuyo hook también corre en llamadas
	// auxiliares (título, compactación) que no son del agente.
	Ver bool `json:"ver,omitempty"`
}

// AvisosVistos es lo que VerTerminal devuelve: el texto y los avisos que lo forman.
type AvisosVistos struct {
	Texto     string
	IDs       []string
	Resumidos []string
}

// alcanceTerminal es lo que sigue un agente abierto a mano: el worktree de la
// tarjeta en que está (su tarjeta y su entorno) o el workspace que contiene su
// carpeta. La clave de sus avisos es su terminal.
func (a *Avisos) alcanceTerminal(p PeticionAvisosTerminal) (canal.Alcance, bool) {
	if p.Terminal == "" || p.Cwd == "" || a.Trabajo.Terminales == nil {
		return canal.Alcance{}, false
	}
	// Solo una terminal viva de este daemon cuenta: así nadie crea seguimientos con
	// nombres inventados.
	if term, err := a.Trabajo.Terminales.Obtener(p.Terminal); err != nil || !term.Info().Viva {
		return canal.Alcance{}, false
	}
	u, ok := a.Trabajo.ubicar(filepath.Clean(p.Cwd))
	if !ok || u.WS.Nombre == "" {
		return canal.Alcance{}, false
	}
	al := canal.Alcance{Sesion: p.Terminal, Workspace: u.WS.Nombre, Terminal: p.Terminal}
	if u.Tarjeta != nil {
		al.Tablero, al.Tarjeta = u.WS.Tablero.ID, u.Tarjeta.ID
	}
	id := p.Terminal
	al.Trabajando = func() bool {
		term, err := a.Trabajo.Terminales.Obtener(id)
		return err == nil && term.Estado().Agente == sensor.AgenteTrabaja
	}
	return al, true
}

// AltaTerminal empieza a seguir al agente abierto a mano en la terminal.
func (a *Avisos) AltaTerminal(p PeticionAvisosTerminal) {
	if !a.activo() {
		return
	}
	al, ok := a.alcanceTerminal(p)
	if !ok {
		return
	}
	if err := a.Canal.Alta(al); err != nil {
		a.log().Warn("canal: seguir la terminal", "terminal", p.Terminal, "err", err)
	}
}

// EntregarTerminal da el texto de los avisos pendientes del agente abierto a
// mano en la terminal, una sola vez (vacío si no hay o si la carpeta no está en
// un workspace).
func (a *Avisos) EntregarTerminal(p PeticionAvisosTerminal) string {
	al, ok := a.seguirTerminal(p)
	if !ok {
		return ""
	}
	e, err := a.Canal.Entregar(context.Background(), p.Terminal, canal.Opciones{})
	if err != nil {
		a.log().Warn("canal: entregar avisos", "terminal", p.Terminal, "err", err)
		return ""
	}
	for b, tokens := range canal.TokensPorBloque(e.Completos) {
		if r := a.Trabajo.registro(); r != nil {
			r.Entrega(al.Workspace, p.Terminal, b, tokens)
		}
	}
	return e.Texto(a.pistaTerminal(al))
}

// VerTerminal es EntregarTerminal sin darlo por entregado: devuelve además los
// ids, y los avisos siguen pendientes hasta que quien los pidió los confirme.
func (a *Avisos) VerTerminal(p PeticionAvisosTerminal) AvisosVistos {
	al, ok := a.seguirTerminal(p)
	if !ok {
		return AvisosVistos{}
	}
	e, err := a.Canal.Pendientes(context.Background(), p.Terminal, canal.Opciones{})
	if err != nil {
		a.log().Warn("canal: ver avisos", "terminal", p.Terminal, "err", err)
		return AvisosVistos{}
	}
	v := AvisosVistos{Texto: e.Texto(a.pistaTerminal(al))}
	for _, x := range e.Completos {
		v.IDs = append(v.IDs, x.ID)
	}
	for _, x := range e.Resumidos {
		v.Resumidos = append(v.Resumidos, x.ID)
	}
	return v
}

// seguirTerminal da de alta (idempotente) al agente abierto a mano y devuelve lo
// que sigue; ok=false si no hay canal o la terminal no es de un workspace.
func (a *Avisos) seguirTerminal(p PeticionAvisosTerminal) (canal.Alcance, bool) {
	if !a.activo() {
		return canal.Alcance{}, false
	}
	al, ok := a.alcanceTerminal(p)
	if !ok {
		return canal.Alcance{}, false
	}
	if err := a.Canal.Alta(al); err != nil {
		a.log().Warn("canal: seguir la terminal", "terminal", p.Terminal, "err", err)
		return canal.Alcance{}, false
	}
	return al, true
}

// pistaTerminal dice al agente abierto a mano cómo pedir el detalle. La terminal
// ya tiene AMNESIA_URL: la dirección del daemon no entra en el contexto.
func (a *Avisos) pistaTerminal(al canal.Alcance) string {
	return "pídelo con GET $AMNESIA_URL/api/sesiones/" + al.Sesion + "/avisos"
}

// BajaTerminal deja de seguir a la terminal cuando se cierra.
func (a *Avisos) BajaTerminal(terminal string) {
	if a != nil && a.Trabajo != nil {
		a.Trabajo.olvidarInicio(terminal)
	}
	if !a.activo() {
		return
	}
	a.Canal.Baja(terminal)
}

// WorkspaceDeTerminal dice a qué workspace pertenece una terminal ("" si a
// ninguno): el de la sesión que lanzó amnesia en ella o el que contiene su
// carpeta. Es lo que usa el canal para llevar el sensor a las sesiones de un
// mismo workspace.
func (a *Avisos) WorkspaceDeTerminal(info pty.Info) string {
	if !a.activo() {
		return ""
	}
	t := a.Trabajo
	t.mu.Lock()
	id := t.porTerminal[info.ID]
	t.mu.Unlock()
	if id != "" {
		if s, ok := t.Sesiones.Obtener(id); ok {
			if s.Workspace != "" {
				return s.Workspace
			}
			if ws, ok := t.Workspace(s.Tablero); ok {
				return ws.Nombre
			}
		}
	}
	if info.Dir == "" {
		return ""
	}
	if u, ok := t.ubicar(filepath.Clean(info.Dir)); ok {
		return u.WS.Nombre
	}
	return ""
}

func errorsEsDesconocida(err error) bool {
	return errors.Is(err, canal.ErrSesionDesconocida)
}

// NuevoCanal arma el canal del daemon sobre el hub y el sensor de las terminales
// del Trabajo, con el presupuesto dado, y lo deja como el Avisos de t. t.Memoria
// y t.Terminales deben estar ya puestos. nil si no hay memoria (sin ella no hay
// dónde guardar avisos).
func NuevoCanal(t *Trabajo, h canal.Eventos, p canal.Presupuesto) (*Avisos, error) {
	if t.Memoria == nil {
		return nil, fmt.Errorf("canal: %w", canal.ErrSinMemoria)
	}
	av := &Avisos{Trabajo: t}
	av.Canal = &canal.Canal{Memoria: t.Memoria, Hub: h, Presupuesto: p, WorkspaceDe: av.WorkspaceDeTerminal}
	if t.Terminales != nil {
		av.Canal.Terminales = t.Terminales
	}
	t.Avisos = av
	return av, nil
}
