package workspace

import (
	"fmt"
	"sync"
)

// Modos de entorno.shell: qué reciben del entorno de la shell de la persona las
// terminales y los agentes de un workspace.
const (
	// ShellHeredar: todo lo que exporta la shell de login, como una terminal
	// abierta a mano (el defecto).
	ShellHeredar = "heredar"
	// ShellLista: solo las variables nombradas en entorno.variables, más las
	// básicas (VariablesSiempre).
	ShellLista = "lista"
	// ShellNada: nada de la shell; solo el entorno mínimo de amnesia.
	ShellNada = "nada"
)

// VariablesSiempre pasan de la shell también en modo lista: sin ellas no se
// encuentran los programas ni funciona el idioma o el agente ssh.
var VariablesSiempre = []string{"PATH", "LANG", "LC_ALL", "LC_CTYPE", "SSH_AUTH_SOCK"}

// Variables que dan otra identidad a gh o a claude. Si el workspace fija la suya
// (gh_config_dir, claude_config_dir), no se heredan de la shell: si no, un
// GH_TOKEN personal del .zshrc usaría tu cuenta en el workspace de un cliente.
var (
	identidadGh     = []string{"GH_TOKEN", "GITHUB_TOKEN", "GH_ENTERPRISE_TOKEN", "GITHUB_ENTERPRISE_TOKEN", "GH_HOST", "GH_CONFIG_DIR"}
	identidadClaude = []string{"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "CLAUDE_CODE_OAUTH_TOKEN", "CLAUDE_CONFIG_DIR"}
)

// Entorno es el bloque environment del yaml del workspace.
type Entorno struct {
	// Shell es heredar (vacío), lista o nada.
	Shell string `yaml:"shell,omitempty"`
	// Variables son las que pasan en modo lista.
	Variables []string `yaml:"variables,omitempty"`
	// Excluir son las que nunca pasan de la shell, en cualquier modo.
	Excluir []string `yaml:"exclude,omitempty"`
}

// ModoShell es el modo efectivo (vacío = heredar).
func (e Entorno) ModoShell() string {
	if e.Shell == "" {
		return ShellHeredar
	}
	return e.Shell
}

func (e Entorno) validar() error {
	switch e.Shell {
	case "", ShellHeredar, ShellLista, ShellNada:
	default:
		return fmt.Errorf("environment.shell inválido: %q (heredar, lista o nada)", e.Shell)
	}
	for _, n := range append(append([]string{}, e.Variables...), e.Excluir...) {
		if !envNombreRe.MatchString(n) {
			return fmt.Errorf("environment: nombre de variable inválido %q", n)
		}
	}
	return nil
}

// ResolutorShell da el entorno de la shell de la persona (shellenv.Resolutor).
type ResolutorShell interface {
	Entorno() (map[string]string, error)
	// Problema es el error de la última lectura ("" si fue bien o aún no se leyó).
	Problema() string
}

var (
	muShell        sync.RWMutex
	resolutorShell ResolutorShell
)

// UsarShell fija de dónde sale el entorno de la shell (nil = de ningún sitio).
// Lo llama el daemon al arrancar; sin llamarlo, EntornoProceso no hereda nada
// de la shell (así se comportan las pruebas y las herramientas de línea de comandos).
func UsarShell(r ResolutorShell) {
	muShell.Lock()
	resolutorShell = r
	muShell.Unlock()
}

// entornoShell es lo que el workspace recibe de la shell según su modo, sin las
// variables de identidad que el propio workspace fija.
func entornoShell(ws Workspace) map[string]string {
	modo := ws.Entorno.ModoShell()
	if modo == ShellNada {
		return nil
	}
	muShell.RLock()
	r := resolutorShell
	muShell.RUnlock()
	if r == nil {
		return nil
	}
	env, err := r.Entorno()
	if err != nil || len(env) == 0 {
		return nil
	}
	if modo == ShellLista {
		permitidas := map[string]bool{}
		for _, n := range VariablesSiempre {
			permitidas[n] = true
		}
		for _, n := range ws.Entorno.Variables {
			permitidas[n] = true
		}
		for k := range env {
			if !permitidas[k] {
				delete(env, k)
			}
		}
	}
	for _, n := range ws.Entorno.Excluir {
		delete(env, n)
	}
	if ws.Identidad.GhConfigDir != "" {
		for _, n := range identidadGh {
			delete(env, n)
		}
	}
	if ws.Identidad.ClaudeConfigDir != "" {
		for _, n := range identidadClaude {
			delete(env, n)
		}
	}
	return env
}

// ProblemaShell dice por qué el workspace no está recibiendo el entorno de la
// shell ("" si lo recibe, si su modo es nada o si el daemon no lo lee), para
// mostrarlo en vez de fallar en silencio.
func ProblemaShell(ws Workspace) string {
	if ws.Entorno.ModoShell() == ShellNada {
		return ""
	}
	muShell.RLock()
	r := resolutorShell
	muShell.RUnlock()
	if r == nil {
		return ""
	}
	return r.Problema()
}
