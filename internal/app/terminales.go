package app

import (
	"errors"
	"fmt"
	"github.com/antoniojosev/amnesia/internal/acceso"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/antoniojosev/amnesia/internal/agente"
	"github.com/antoniojosev/amnesia/internal/pty"
	"github.com/antoniojosev/amnesia/internal/workspace"
)

var (
	ErrSinWorktree     = errors.New("la tarjeta no tiene worktree en este host")
	ErrTerminalOcupada = errors.New("el agente de esa terminal está en curso; usa forzar para cerrarla igual")
	ErrDirInvalido     = errors.New("el directorio no existe o no es un directorio")
)

// GraciaTerminal es la espera antes de matar una terminal al cerrarla.
const GraciaTerminal = 3 * time.Second

// cerrarShell cierra la terminal que dejó una sesión ya terminada (si sigue viva) y
// espera a que acabe su aviso de salida (AlCerrarTerminal): la sesión que se abre
// a continuación usa el mismo id de terminal y, al retomar, el mismo id de sesión,
// así que un aviso tardío la daría por fallida. El tope solo evita colgarse.
func cerrarShell(term *pty.Terminal) {
	if term.Info().Viva {
		term.Terminar(GraciaTerminal)
	}
	select {
	case <-term.Avisada():
	case <-time.After(5 * time.Second):
	}
}

func (t *Trabajo) shell() []string {
	s := t.Shell
	if s == "" {
		s = shellPorDefecto()
	}
	return cmdShell(s)
}

// idLibre devuelve "<prefijo><N>" con la menor N ≥ 1 que no use ninguna terminal
// (viva o terminada: un id olvidado se puede reutilizar, uno que se ve no).
func (t *Trabajo) idLibre(prefijo string) string {
	usados := map[string]bool{}
	for _, i := range t.Terminales.Listar() {
		usados[i.ID] = true
	}
	for n := 1; ; n++ {
		if id := fmt.Sprintf("%s%d", prefijo, n); !usados[id] {
			return id
		}
	}
}

// AbrirShell abre un shell extra en el worktree de la tarjeta (el último de
// este host) con el entorno del workspace y sin sesión de agente.
func (t *Trabajo) AbrirShell(tablero, tarjeta string) (pty.Info, error) {
	t.mu.Lock()
	ws, ok := t.workspaces[tablero]
	t.mu.Unlock()
	if !ok {
		return pty.Info{}, fmt.Errorf("%w: %s", ErrSinWorkspace, tablero)
	}
	tj, err := t.Svc.Tarjeta(tablero, tarjeta)
	if err != nil {
		return pty.Info{}, err
	}
	worktree, repo := "", ""
	for i := len(tj.Repos) - 1; i >= 0; i-- {
		if r, ok := strings.CutPrefix(tj.Repos[i].Worktree, ws.Host+":"); ok && r != "" {
			worktree, repo = r, tj.Repos[i].Repo
			break
		}
	}
	if worktree == "" {
		return pty.Info{}, fmt.Errorf("%w: trabájala primero", ErrSinWorktree)
	}
	if st, err := os.Stat(worktree); err != nil || !st.IsDir() {
		return pty.Info{}, fmt.Errorf("%w: %s no existe", ErrSinWorktree, worktree)
	}

	t.muShell.Lock()
	defer t.muShell.Unlock()
	id := t.idLibre(IDTerminal(tablero, tj.ID) + "-sh")
	extra := map[string]string{
		"AMNESIA_BOARD": tablero,
		"AMNESIA_CARD":  tj.ID,
		"AMNESIA_URL":   t.URLDaemon, acceso.EnvToken: t.TokenDaemon,
		"AMNESIA_WORKTREE": worktree,
		"AMNESIA_REPO":     filepath.Join(ws.Raiz, repo),
		"AMNESIA_TERMINAL": id,
	}
	if t.PuertoDe != nil {
		if p := t.PuertoDe(tj.ID); p > 0 {
			extra["PORT"] = fmt.Sprint(p)
		}
	}
	carpeta, _ := contextoDe(ws, tj.SinContexto)
	term, err := t.Terminales.Crear(pty.Opciones{
		ID: id, Tarjeta: tj.ID, Workspace: ws.Nombre, Persona: t.Persona, Dir: worktree, Cmd: t.shell(), Env: workspace.EntornoProceso(ws, conContexto(t.conPuente(extra), carpeta)),
	})
	if err != nil {
		return pty.Info{}, err
	}
	return term.Info(), nil
}

// AbrirShellAislado abre la shell predeterminada sin tarjeta ni workspace.
func (t *Trabajo) AbrirShellAislado(dir string) (pty.Info, error) {
	return t.AbrirShellAisladoCon(dir, "")
}

// AbrirShellAisladoCon abre una shell de los perfiles (vacío = la predeterminada)
// sin tarjeta ni workspace, con entorno mínimo. dir vacío = $HOME.
func (t *Trabajo) AbrirShellAisladoCon(dir, shell string) (pty.Info, error) {
	ruta, err := t.rutaShell(shell)
	if err != nil {
		return pty.Info{}, err
	}
	if dir == "" {
		h, err := os.UserHomeDir()
		if err != nil {
			return pty.Info{}, err
		}
		dir = h
	}
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		return pty.Info{}, fmt.Errorf("%w: %s", ErrDirInvalido, dir)
	}
	t.muShell.Lock()
	defer t.muShell.Unlock()
	id := t.idLibre("sh-")
	term, err := t.Terminales.Crear(pty.Opciones{
		ID: id, Dir: dir, Cmd: cmdShell(ruta),
		Env: t.entornoShellAislado(id),
	})
	if err != nil {
		return pty.Info{}, err
	}
	return term.Info(), nil
}

// AgentesSueltos son los CLI de agente que la Terminal general puede abrir sueltos:
// en una shell normal, con la config del propio CLI, sin sesión ni hilo de amnesia.
var AgentesSueltos = map[string]bool{"claude": true, "opencode": true}

// ErrAgenteDesconocido: el agente pedido no es uno de AgentesSueltos.
var ErrAgenteDesconocido = errors.New("ese agente no se puede abrir desde la Terminal general")

// AbrirAgenteSuelto abre la shell (vacío = la predeterminada) en dir y escribe el
// comando del agente, como un perfil de terminal: al salir del agente queda la shell.
// Va por la shell para que el agente herede su PATH y su rc, igual que a mano.
func (t *Trabajo) AbrirAgenteSuelto(dir, shell, agente string) (pty.Info, error) {
	if !AgentesSueltos[agente] {
		return pty.Info{}, ErrAgenteDesconocido
	}
	info, err := t.AbrirShellAisladoCon(dir, shell)
	if err != nil {
		return pty.Info{}, err
	}
	term, err := t.Terminales.Obtener(info.ID)
	if err != nil {
		return pty.Info{}, err
	}
	if err := term.Escribir([]byte(agente + "\r")); err != nil {
		return pty.Info{}, err
	}
	return info, nil
}

// ErrSinGH: gh no está en el PATH de este host.
var ErrSinGH = errors.New("gh (la CLI de GitHub) no está instalado en este host")

// AbrirLoginGitHub abre una shell de la Terminal general con «gh auth login»
// escrito, para que la persona inicie sesión en GitHub ahí mismo (el navegador o
// el código los guía gh). Con workspace, la shell lleva su entorno: si fija
// GH_CONFIG_DIR, la sesión queda en esa configuración y no en la de siempre. El
// comando es fijo: nada de la petición llega a la shell.
func (t *Trabajo) AbrirLoginGitHub(workspaceNombre string) (pty.Info, error) {
	if _, err := exec.LookPath("gh"); err != nil {
		return pty.Info{}, ErrSinGH
	}
	h, err := os.UserHomeDir()
	if err != nil {
		return pty.Info{}, err
	}
	ruta, err := t.rutaShell("")
	if err != nil {
		return pty.Info{}, err
	}
	var ws *workspace.Workspace
	if workspaceNombre != "" {
		for _, w := range t.Workspaces() {
			if w.Nombre == workspaceNombre {
				ws = &w
				break
			}
		}
		if ws == nil {
			return pty.Info{}, ErrSinWorkspace
		}
	}
	t.muShell.Lock()
	id := t.idLibre("sh-")
	env := t.entornoShellAislado(id)
	if ws != nil {
		env = workspace.EntornoProceso(*ws, t.conPuente(map[string]string{"AMNESIA_TERMINAL": id, "AMNESIA_URL": t.URLDaemon, acceso.EnvToken: t.TokenDaemon}))
	}
	term, err := t.Terminales.Crear(pty.Opciones{ID: id, Dir: h, Cmd: cmdShell(ruta), Env: env})
	t.muShell.Unlock()
	if err != nil {
		return pty.Info{}, err
	}
	if err := term.Escribir([]byte("gh auth login\r")); err != nil {
		return pty.Info{}, err
	}
	return term.Info(), nil
}

// entornoShellAislado es el entorno de una shell de la Terminal general: el mínimo
// del sistema, quién es la terminal y dónde está el daemon, y las variables del
// puente de agentes. Son variables del proceso, no órdenes de una shell: PowerShell,
// pwsh, cmd, Git Bash y bash las ven igual y las heredan a lo que abran desde ahí,
// por eso no depende de qué shell se elija.
func (t *Trabajo) entornoShellAislado(id string) []string {
	return workspace.EntornoMinimo(t.conPuente(map[string]string{"AMNESIA_TERMINAL": id, "AMNESIA_URL": t.URLDaemon, acceso.EnvToken: t.TokenDaemon}))
}

// CerrarTerminal termina (con GraciaTerminal) y olvida una terminal. Si es la del
// agente de una tarjeta y la sesión sigue en curso, falla con ErrTerminalOcupada
// salvo forzar.
func (t *Trabajo) CerrarTerminal(id string, forzar bool) error {
	term, err := t.Terminales.Obtener(id)
	if err != nil {
		return err
	}
	if !forzar {
		t.mu.Lock()
		sesion := t.porTerminal[id]
		t.mu.Unlock()
		if s, ok := t.Sesiones.Obtener(sesion); ok {
			switch s.Estado {
			case agente.Preparando, agente.Trabajando, agente.TeNecesita, agente.Idle:
				return ErrTerminalOcupada
			}
		}
	}
	if term.Info().Viva {
		term.Terminar(GraciaTerminal)
	}
	return t.Terminales.Olvidar(id)
}

// RegistrarSesionTerminal asocia una terminal con la sesión de su agente (lo hace
// Trabajar; se expone para los transportes que montan terminales a mano en tests).
func (t *Trabajo) RegistrarSesionTerminal(terminal, sesion string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.porTerminal == nil {
		t.porTerminal = map[string]string{}
	}
	t.porTerminal[terminal] = sesion
}
