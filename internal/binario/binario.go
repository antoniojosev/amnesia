// Package binario encuentra el ejecutable de una herramienta (claude, opencode…) para un proceso que el
// daemon lanza con el entorno de un workspace. exec.Command busca con el PATH del propio daemon, y un daemon
// arrancado por systemd o por el Programador de tareas no tiene el PATH de la shell de la persona: ahí no
// están fnm, nvm, ~/.local/bin… Por eso se busca primero en el PATH del entorno que recibirá el proceso.
package binario

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// Buscar devuelve la ruta del ejecutable nombre. Orden: el PATH de env (el entorno del workspace, con el de
// la shell de la persona), el PATH del daemon y, por último, donde suelen quedar las instalaciones de
// usuario. Un nombre con separador se devuelve tal cual. Si no aparece, devuelve nombre: el error de exec
// dirá que no está.
func Buscar(nombre string, env []string) string {
	if nombre == "" || strings.ContainsRune(nombre, filepath.Separator) || strings.ContainsRune(nombre, '/') {
		return nombre
	}
	if p := enPath(nombre, valorEnv(env, "PATH")); p != "" {
		return p
	}
	if p, err := exec.LookPath(nombre); err == nil {
		return p
	}
	home := valorEnv(env, "HOME")
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	if home == "" {
		return nombre
	}
	extra := []string{
		filepath.Join(home, ".local", "share", "fnm", "aliases", "default", "bin"),
		filepath.Join(home, ".local", "bin"),
		filepath.Join(home, ".claude", "local"),
		filepath.Join(home, ".npm-global", "bin"),
		filepath.Join(home, ".bun", "bin"),
	}
	if p := enPath(nombre, strings.Join(extra, string(os.PathListSeparator))); p != "" {
		return p
	}
	return nombre
}

func valorEnv(env []string, clave string) string {
	v := ""
	for _, kv := range env { // la última gana, como en exec
		k, val, ok := strings.Cut(kv, "=")
		if ok && (k == clave || (runtime.GOOS == "windows" && strings.EqualFold(k, clave))) {
			v = val
		}
	}
	return v
}

func enPath(nombre, path string) string {
	for _, dir := range filepath.SplitList(path) {
		if dir == "" || !filepath.IsAbs(dir) {
			continue
		}
		for _, n := range candidatos(nombre) {
			p := filepath.Join(dir, n)
			if fi, err := os.Stat(p); err == nil && !fi.IsDir() && ejecutable(fi) {
				return p
			}
		}
	}
	return ""
}

func candidatos(nombre string) []string {
	if runtime.GOOS == "windows" && filepath.Ext(nombre) == "" {
		return []string{nombre + ".exe", nombre + ".cmd", nombre}
	}
	return []string{nombre}
}

func ejecutable(fi os.FileInfo) bool {
	return runtime.GOOS == "windows" || fi.Mode().Perm()&0o111 != 0
}
