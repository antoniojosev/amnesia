package workspace

import (
	"os"
	"sort"

	"github.com/antoniojosev/amnesia/internal/shellq"
)

// variables que se heredan del proceso; el resto del entorno del daemon NO.
var envMinimo = []string{
	"HOME", "USER", "PATH", "SHELL", "LANG", "TERM",
	"WSL_DISTRO_NAME", "WSLENV", "XDG_RUNTIME_DIR", "DBUS_SESSION_BUS_ADDRESS",
}

// EntornoProceso construye el entorno de una terminal del workspace partiendo
// de un entorno mínimo. Nunca hereda el entorno completo del daemon: esa es la
// garantía de aislamiento entre workspaces. Encima va lo que el workspace recibe
// de la shell de la persona (entorno.shell; ver entorno_shell.go) y, por encima
// de eso, su identidad, AMNESIA_* y extra: la shell nunca pisa lo que fija amnesia.
func EntornoProceso(ws Workspace, extra map[string]string) []string {
	m := baseMinima()
	for k, v := range entornoShell(ws) {
		m[k] = v
	}
	if v := ws.Identidad.ClaudeConfigDir; v != "" {
		m["CLAUDE_CONFIG_DIR"] = v
	}
	if v := ws.Identidad.GhConfigDir; v != "" {
		m["GH_CONFIG_DIR"] = v
	}
	for k, v := range ws.Identidad.Env {
		m[k] = v
	}
	if v := ws.Identidad.GitNombre; v != "" {
		m["GIT_AUTHOR_NAME"], m["GIT_COMMITTER_NAME"] = v, v
	}
	if v := ws.Identidad.GitCorreo; v != "" {
		m["GIT_AUTHOR_EMAIL"], m["GIT_COMMITTER_EMAIL"] = v, v
	}
	if k := ws.Identidad.LlaveSSH; k != "" {
		// git pasa GIT_SSH_COMMAND por la shell: la ruta va entre comillas.
		m["GIT_SSH_COMMAND"] = "ssh -i " + shellq.Posix(k) + " -o IdentitiesOnly=yes"
	}
	m["AMNESIA_WORKSPACE"] = ws.Nombre
	for k, v := range extra {
		m[k] = v
	}
	// alias de compatibilidad con scripts pensados para otros gestores de worktrees
	if wt, ok := extra["AMNESIA_WORKTREE"]; ok {
		raiz := ws.Raiz
		if r, ok := extra["AMNESIA_REPO"]; ok && r != "" {
			raiz = r
		}
		m["ORCA_ROOT_PATH"] = raiz
		m["CONDUCTOR_ROOT_PATH"] = raiz
		m["ORCA_WORKTREE_PATH"] = wt
		m["ORCA_WORKSPACE_NAME"] = ws.Nombre
	}
	return aLista(m)
}

// EntornoMinimo es el entorno de una terminal sin workspace: solo las variables
// mínimas heredadas más extra. Tampoco hereda el entorno del daemon.
func EntornoMinimo(extra map[string]string) []string {
	m := baseMinima()
	for k, v := range extra {
		m[k] = v
	}
	return aLista(m)
}

func baseMinima() map[string]string {
	m := map[string]string{}
	for _, k := range append(envMinimo[:len(envMinimo):len(envMinimo)], envMinimoSO()...) {
		if v, ok := os.LookupEnv(k); ok {
			m[k] = v
		}
	}
	return m
}

func aLista(m map[string]string) []string {
	claves := make([]string, 0, len(m))
	for k := range m {
		claves = append(claves, k)
	}
	sort.Strings(claves)
	res := make([]string, 0, len(claves))
	for _, k := range claves {
		res = append(res, k+"="+m[k])
	}
	return res
}
