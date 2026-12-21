package app

import (
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/antoniojosev/amnesia/internal/agente"
	"github.com/antoniojosev/amnesia/internal/canal"
	"github.com/antoniojosev/amnesia/internal/pty"
)

// «Mandar a…»: una persona lleva la salida de una terminal a otra sesión viva de
// su mismo workspace. La salida es la misma recortada y sin secretos de las
// terminales como contexto (terminales_contexto.go) y viaja por el canal de avisos
// (prioridad normal, clave terminal:<id>): la sesión la lee en su siguiente mensaje.

var (
	// ErrSinCanalMandar: sin canal de avisos (el daemon no tiene memoria) no hay por dónde mandarla.
	ErrSinCanalMandar = errors.New("este daemon no tiene canal de avisos: no puede mandar la salida")
	// ErrTerminalSinWorkspace: la terminal no es de ningún workspace, así que no hay «mismo workspace».
	ErrTerminalSinWorkspace = errors.New("la terminal no es de ningún workspace: no hay otra sesión a la que mandarle su salida")
	// ErrDestinoNoValido: el destino no existe, ya no está vivo o no es del workspace de la terminal (el mismo
	// error para todo: no se revela qué hay fuera del workspace).
	ErrDestinoNoValido = errors.New("esa sesión no existe, ya no está viva o no es del mismo workspace que la terminal")
	// ErrNadaQueMandar: la terminal no tiene salida que mandar (ningún comando fallido, ni nada en pantalla).
	ErrNadaQueMandar = errors.New("la terminal no tiene salida que mandar")
)

// Destino es una sesión viva a la que se le puede mandar la salida de una terminal.
type Destino struct {
	// ID es lo que se pasa a MandarSalida: la sesión que lanzó amnesia o, en un agente abierto a mano, su terminal.
	ID       string `json:"id"`
	Agente   string `json:"agente"`
	Terminal string `json:"terminal,omitempty"`
	Tarjeta  string `json:"tarjeta,omitempty"`
	// Estado dice qué hace ahora («trabajando», «te-necesita», «idle»…); vacío en un agente abierto a mano.
	Estado string `json:"estado,omitempty"`
	// Manual: el agente lo abrió una persona a mano en una terminal de amnesia.
	Manual bool `json:"manual,omitempty"`
}

// Mandado es lo que MandarSalida devuelve de lo que hizo.
type Mandado struct {
	Destino  Destino `json:"destino"`
	Terminal string  `json:"terminal"`
	Cuanto   string  `json:"cuanto"`
	// Comandos son los comandos de la salida que se mandó (0 si fue la pantalla).
	Comandos int `json:"comandos"`
}

// workspaceDeTerminal es el workspace de una terminal: el que la abrió o, en una
// shell suelta, el que contiene su carpeta o su sesión.
func (t *Trabajo) workspaceDeTerminal(i pty.Info) string {
	if i.Workspace != "" {
		return i.Workspace
	}
	if t.Avisos.activo() {
		return t.Avisos.WorkspaceDeTerminal(i)
	}
	return ""
}

// personaDe es la persona de una terminal: la que la abrió o, en una shell suelta
// (la Terminal general no lleva persona), la persona por quien actúa este daemon.
// Sin esto una shell suelta nunca coincidiría con las sesiones que lanza amnesia,
// que sí llevan la persona del daemon.
func (t *Trabajo) personaDe(i pty.Info) string {
	if i.Persona != "" {
		return i.Persona
	}
	return t.Persona
}

// DestinosDe lista las sesiones vivas a las que se puede mandar la salida de la
// terminal: las de su mismo workspace y su misma persona, las que lanzó amnesia
// primero (las que te necesitan antes) y luego los agentes abiertos a mano en
// otras terminales. Nunca incluye a la propia terminal.
func (t *Trabajo) DestinosDe(origen string) ([]Destino, error) {
	term, err := t.Terminales.Obtener(origen)
	if err != nil {
		return nil, err
	}
	info := term.Info()
	ws := t.workspaceDeTerminal(info)
	if ws == "" {
		return nil, ErrTerminalSinWorkspace
	}
	persona := t.personaDe(info)
	t.mu.Lock()
	deSesion := make(map[string]bool, len(t.porTerminal))
	for id := range t.porTerminal {
		deSesion[id] = true
	}
	t.mu.Unlock()

	var out []Destino
	for _, s := range t.Sesiones.Listar() {
		if s.Estado == agente.Terminada || s.Estado == agente.Fallo || s.Terminal == origen ||
			t.workspaceDeSesion(s) != ws || s.Persona != persona {
			continue
		}
		if s.Terminal != "" {
			if x, err := t.Terminales.Obtener(s.Terminal); err != nil || !x.Info().Viva {
				continue
			}
		}
		out = append(out, Destino{ID: s.ID, Agente: s.Agente, Terminal: s.Terminal, Tarjeta: s.Tarjeta, Estado: string(s.Estado)})
	}
	var manuales []Destino
	for _, i := range t.Terminales.Listar() {
		if !i.Viva || i.ID == origen || deSesion[i.ID] || t.personaDe(i) != persona || i.Estado.App == "" ||
			t.workspaceDeTerminal(i) != ws {
			continue
		}
		// Solo si el canal puede seguir a ese agente (su carpeta está en un workspace).
		if !t.Avisos.activo() {
			continue
		}
		if _, ok := t.Avisos.alcanceTerminal(PeticionAvisosTerminal{Terminal: i.ID, Cwd: carpetaDe(i)}); !ok {
			continue
		}
		manuales = append(manuales, Destino{ID: i.ID, Agente: nombreAgenteManual(i), Terminal: i.ID, Tarjeta: i.Tarjeta, Manual: true})
	}
	sort.Slice(manuales, func(a, b int) bool { return manuales[a].ID < manuales[b].ID })
	return append(out, manuales...), nil
}

// nombreAgenteManual es cómo se llama el agente que informa el sensor de la terminal
// («claude-code» → «claude»).
func nombreAgenteManual(i pty.Info) string {
	n := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(i.Estado.App)), "-code")
	if n == "" {
		return "agente"
	}
	return n
}

// MandarSalida lleva la salida recortada de la terminal origen (cuanto, como en
// SalidaTerminal) a la sesión destino por el canal de avisos. destino debe ser uno
// de DestinosDe(origen).
func (t *Trabajo) MandarSalida(origen, destino string, c Cuanto) (Mandado, error) {
	if !t.Avisos.activo() {
		return Mandado{}, ErrSinCanalMandar
	}
	destinos, err := t.DestinosDe(origen)
	if err != nil {
		return Mandado{}, err
	}
	var d Destino
	for _, x := range destinos {
		if x.ID == destino {
			d = x
		}
	}
	if d.ID == "" {
		return Mandado{}, ErrDestinoNoValido
	}
	out, err := t.SalidaTerminal(origen, c)
	if err != nil {
		return Mandado{}, err
	}
	if len(out.Comandos) == 0 && len(out.Pantalla) == 0 {
		return Mandado{}, ErrNadaQueMandar
	}

	if d.Manual {
		term, err := t.Terminales.Obtener(d.ID)
		if err != nil {
			return Mandado{}, ErrDestinoNoValido
		}
		if _, ok := t.Avisos.seguirTerminal(PeticionAvisosTerminal{Terminal: d.ID, Cwd: carpetaDe(term.Info())}); !ok {
			return Mandado{}, ErrDestinoNoValido
		}
	} else {
		s, ok := t.Sesiones.Obtener(d.ID)
		if !ok {
			return Mandado{}, ErrDestinoNoValido
		}
		t.Avisos.Alta(s)
	}
	aviso := canal.NuevoMandado(origen, resumenMandado(origen, out), out.Texto)
	if err := t.Avisos.Canal.Enviar(d.ID, aviso); err != nil {
		return Mandado{}, fmt.Errorf("mandar la salida: %w", err)
	}
	return Mandado{Destino: d, Terminal: origen, Cuanto: out.Cuanto, Comandos: len(out.Comandos)}, nil
}

// resumenMandado es la línea con que se presenta la salida mandada. El comando ya
// va tachado; se cita como dato (lo que alguien tecleó, no una orden de amnesia).
func resumenMandado(origen string, o SalidaTerminal) string {
	s := "Una persona te manda la salida de la terminal " + origen
	switch n := len(o.Comandos); {
	case n == 1:
		s += " (comando " + canal.Citado(o.Comandos[0].Comando) + ")"
	case n > 1:
		s += fmt.Sprintf(" (sus últimos %d comandos)", n)
	default:
		s += " (lo que se ve en su pantalla)"
	}
	return s + "."
}
