package commits

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/antoniojosev/amnesia/internal/domain"
)

// El gancho post-commit solo existe en el modo visible: le avisa al daemon de
// que hubo un commit para que lea las marcas sin esperar a su siguiente ronda.
// En el modo invisible el repo no lleva nada de amnesia: ni ganchos ni
// archivos.

// MarcaGancho identifica los ganchos que escribió amnesia: solo esos se
// actualizan o se quitan; un post-commit ajeno nunca se toca.
const MarcaGancho = "# amnesia:post-commit"

// Errores de la instalación del gancho.
var (
	// ErrGanchoAjeno: el repo ya tiene un post-commit que no es de amnesia.
	ErrGanchoAjeno = errors.New("el repo ya tiene un post-commit que no es de amnesia; no lo toco")
	// ErrGanchosCompartidos: core.hooksPath apunta a una carpeta que puede ser de varios repos.
	ErrGanchosCompartidos = errors.New("el repo usa core.hooksPath (ganchos compartidos); no instalo nada ahí")
)

// ScriptPostCommit es el contenido del gancho: avisa al daemon del worktree
// donde se hizo el commit y nunca falla ni retrasa el commit. Con home no
// vacío lleva `--home`, para hablar con el daemon de ese home y no con el del
// home por defecto (git no pasa el entorno de quien configuró el repo).
func ScriptPostCommit(binario, home string) string {
	cmd := comillas(binario) + " hook post-commit"
	if home != "" {
		cmd += " --home " + comillas(home)
	}
	return "#!/bin/sh\n" +
		MarcaGancho + " (lo instala `amnesia setup repo`; bórralo para quitarlo)\n" +
		cmd + ` --worktree "$(git rev-parse --show-toplevel)" >/dev/null 2>&1 || true` + "\n"
}

func comillas(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// AccionGancho es lo que hizo Ganchos.AplicarModo.
type AccionGancho string

const (
	GanchoInstalado   AccionGancho = "instalado"
	GanchoActualizado AccionGancho = "actualizado"
	GanchoQuitado     AccionGancho = "quitado"
	GanchoNada        AccionGancho = "nada" // modo invisible y el repo no tenía gancho de amnesia
)

// ResultadoGancho dice qué se hizo y dónde.
type ResultadoGancho struct {
	Accion AccionGancho
	Ruta   string
}

// Ganchos prepara los ganchos de un repo. Git nil usa GitExec. Home, si no
// está vacío (ruta absoluta), se embebe en el gancho como `--home`: quien corre
// el daemon con un home que no es el estándar no pierde el aviso inmediato.
type Ganchos struct {
	Git  Exec
	Home string
}

func (g Ganchos) git() Exec {
	if g.Git == nil {
		return GitExec
	}
	return g.Git
}

// AplicarModo deja el repo como pide el modo de commits del workspace: en
// visible instala (o actualiza) el post-commit; en invisible no instala nada y
// quita el gancho de amnesia si una configuración anterior lo dejó. Un
// post-commit ajeno o un core.hooksPath compartido no se tocan (error).
func (g Ganchos) AplicarModo(ctx context.Context, repo, binario, modo string) (ResultadoGancho, error) {
	if !domain.InstalaGanchoDeCommit(modo) {
		ruta, err := g.rutaGancho(ctx, repo)
		if err != nil {
			if errors.Is(err, ErrGanchosCompartidos) {
				return ResultadoGancho{Accion: GanchoNada}, nil // nunca instalamos ahí
			}
			return ResultadoGancho{}, err
		}
		actual, err := os.ReadFile(ruta)
		if err != nil || !strings.Contains(string(actual), MarcaGancho) {
			return ResultadoGancho{Accion: GanchoNada, Ruta: ruta}, nil
		}
		if err := os.Remove(ruta); err != nil {
			return ResultadoGancho{}, err
		}
		return ResultadoGancho{Accion: GanchoQuitado, Ruta: ruta}, nil
	}
	if !filepath.IsAbs(binario) {
		return ResultadoGancho{}, fmt.Errorf("la ruta del binario debe ser absoluta: %q", binario)
	}
	ruta, err := g.rutaGancho(ctx, repo)
	if err != nil {
		return ResultadoGancho{}, err
	}
	accion := GanchoInstalado
	if actual, err := os.ReadFile(ruta); err == nil {
		if !strings.Contains(string(actual), MarcaGancho) {
			return ResultadoGancho{Ruta: ruta}, ErrGanchoAjeno
		}
		accion = GanchoActualizado
	}
	if err := os.MkdirAll(filepath.Dir(ruta), 0o755); err != nil {
		return ResultadoGancho{}, err
	}
	if err := os.WriteFile(ruta, []byte(ScriptPostCommit(binario, g.Home)), 0o755); err != nil {
		return ResultadoGancho{}, err
	}
	// WriteFile no cambia el modo de un archivo que ya existía.
	if err := os.Chmod(ruta, 0o755); err != nil {
		return ResultadoGancho{}, err
	}
	return ResultadoGancho{Accion: accion, Ruta: ruta}, nil
}

// rutaGancho es donde va el post-commit del repo (respeta los worktrees: los
// ganchos viven en el directorio git común). Con core.hooksPath no hay ruta propia.
func (g Ganchos) rutaGancho(ctx context.Context, repo string) (string, error) {
	if out, err := g.git()(ctx, repo, "config", "--get", "core.hooksPath"); err == nil && strings.TrimSpace(out) != "" {
		return "", ErrGanchosCompartidos
	}
	out, err := g.git()(ctx, repo, "rev-parse", "--git-path", "hooks")
	if err != nil {
		return "", fmt.Errorf("%s no es un repo git: %w", repo, err)
	}
	dir := strings.TrimSpace(out)
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(repo, dir)
	}
	return filepath.Join(dir, "post-commit"), nil
}
