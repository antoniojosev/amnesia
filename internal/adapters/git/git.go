// Package git envuelve el binario git (siempre exec, con contexto y timeout)
// para las operaciones de worktree que necesita amnesia.
package git

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// TimeoutPorDefecto limita cada invocación de git.
const TimeoutPorDefecto = 60 * time.Second

// Cliente ejecuta git. El cero es utilizable.
type Cliente struct {
	// Timeout por comando; 0 usa TimeoutPorDefecto.
	Timeout time.Duration
}

// Worktree describe una entrada de `git worktree list --porcelain`.
type Worktree struct {
	Ruta     string
	HEAD     string
	Rama     string // nombre corto (sin refs/heads/); vacío si detached
	Detached bool
	Bare     bool
}

func (c Cliente) run(ctx context.Context, dir string, args ...string) (string, error) {
	t := c.Timeout
	if t <= 0 {
		t = TimeoutPorDefecto
	}
	ctx, cancel := context.WithTimeout(ctx, t)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	// Nunca se pregunta por credenciales: sin terminal, git fallaría colgado.
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return "", fmt.Errorf("git %s: %w", args[0], ctx.Err())
		}
		return "", fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, causa(errb.String()))
	}
	return out.String(), nil
}

// causa deja de stderr lo que explica el fallo. Git escribe antes líneas de progreso
// («Preparing worktree…») y la interfaz enseña la primera: se queda con las fatal:/error:.
func causa(stderr string) string {
	var malas []string
	for _, l := range strings.Split(strings.TrimSpace(stderr), "\n") {
		l = strings.TrimSpace(l)
		if strings.HasPrefix(l, "fatal:") || strings.HasPrefix(l, "error:") {
			malas = append(malas, l)
		}
	}
	if len(malas) == 0 {
		return strings.TrimSpace(stderr)
	}
	return strings.Join(malas, " · ")
}

// WorktreeDeRama dice en qué worktree está ya la rama con checkout ("" si en ninguno).
// Git no deja la misma rama en dos worktrees: quien prepara una tarjeta reutiliza ese.
func (c Cliente) WorktreeDeRama(ctx context.Context, repo, rama string) string {
	lista, err := c.WorktreeList(ctx, repo)
	if err != nil {
		return ""
	}
	for _, w := range lista {
		if !w.Bare && !w.Detached && w.Rama == rama {
			return w.Ruta
		}
	}
	return ""
}

// Disponible dice si el binario git está en el PATH de este host.
func (Cliente) Disponible() bool {
	_, err := exec.LookPath("git")
	return err == nil
}

// Clonar clona url en destino (que no debe existir). El timeout del Cliente
// acota el comando entero; el "--" impide que una url se lea como opción.
func (c Cliente) Clonar(ctx context.Context, url, destino string) error {
	_, err := c.run(ctx, filepath.Dir(destino), "clone", "--", url, destino)
	return err
}

// EsRepo indica si dir es la raíz de trabajo de un repo git (o está dentro).
func (c Cliente) EsRepo(ctx context.Context, dir string) bool {
	out, err := c.run(ctx, dir, "rev-parse", "--is-inside-work-tree")
	return err == nil && strings.TrimSpace(out) == "true"
}

// RamaExiste indica si existe la rama local.
func (c Cliente) RamaExiste(ctx context.Context, repo, rama string) (bool, error) {
	_, err := c.run(ctx, repo, "rev-parse", "--verify", "--quiet", "refs/heads/"+rama)
	if err == nil {
		return true, nil
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) && ee.ExitCode() == 1 {
		return false, nil
	}
	return false, err
}

// WorktreeAdd crea el worktree en ruta con la rama dada. Si la rama no existe
// se crea desde base; si existe se reutiliza. Si ruta ya es un worktree de esa
// rama no hace nada.
func (c Cliente) WorktreeAdd(ctx context.Context, repo, ruta, rama, base string) error {
	lista, err := c.WorktreeList(ctx, repo)
	if err != nil {
		return err
	}
	destino := canonica(ruta)
	for _, w := range lista {
		if canonica(w.Ruta) != destino {
			continue
		}
		if w.Rama == rama {
			return nil
		}
		return fmt.Errorf("la ruta %s ya es un worktree de otra rama (%q)", ruta, w.Rama)
	}
	existe, err := c.RamaExiste(ctx, repo, rama)
	if err != nil {
		return err
	}
	if existe {
		_, err = c.run(ctx, repo, "worktree", "add", ruta, rama)
	} else {
		if base == "" {
			return errors.New("la rama no existe y no se indicó base")
		}
		_, err = c.run(ctx, repo, "worktree", "add", "-b", rama, ruta, base)
	}
	return err
}

// RamaPorDefecto devuelve la rama de la que parten los worktrees nuevos cuando
// nadie la configura: la de origin/HEAD, si no `main`, si no `master` (locales
// primero, luego en origin).
func (c Cliente) RamaPorDefecto(ctx context.Context, repo string) (string, error) {
	if out, err := c.run(ctx, repo, "symbolic-ref", "--quiet", "--short", "refs/remotes/origin/HEAD"); err == nil {
		if r := strings.TrimPrefix(strings.TrimSpace(out), "origin/"); r != "" && r != strings.TrimSpace(out) {
			if ok, _ := c.RamaExiste(ctx, repo, r); ok {
				return r, nil
			}
			return "origin/" + r, nil
		}
	}
	for _, r := range []string{"main", "master"} {
		if ok, _ := c.RamaExiste(ctx, repo, r); ok {
			return r, nil
		}
	}
	for _, r := range []string{"main", "master"} {
		if _, err := c.run(ctx, repo, "rev-parse", "--verify", "--quiet", "refs/remotes/origin/"+r); err == nil {
			return "origin/" + r, nil
		}
	}
	return "", errors.New("no encuentro main ni master en el repo; indica la base")
}

// BaseActual es de dónde partir sin main ni master: la rama con checkout o,
// con HEAD suelto, su commit.
func (c Cliente) BaseActual(ctx context.Context, repo string) (string, error) {
	if r := c.RamaActual(ctx, repo); r != "" {
		if ok, _ := c.RamaExiste(ctx, repo, r); ok {
			return r, nil
		}
	}
	out, err := c.run(ctx, repo, "rev-parse", "--verify", "--quiet", "HEAD")
	if err != nil {
		return "", errors.New("el repo no tiene commits; indica la base")
	}
	return strings.TrimSpace(out), nil
}

// WorktreeList parsea `git worktree list --porcelain`.
func (c Cliente) WorktreeList(ctx context.Context, repo string) ([]Worktree, error) {
	out, err := c.run(ctx, repo, "worktree", "list", "--porcelain")
	if err != nil {
		return nil, err
	}
	return parsePorcelain(out), nil
}

func parsePorcelain(s string) []Worktree {
	var res []Worktree
	var cur *Worktree
	cierra := func() {
		if cur != nil {
			res = append(res, *cur)
			cur = nil
		}
	}
	for _, l := range strings.Split(s, "\n") {
		l = strings.TrimRight(l, "\r")
		if l == "" {
			cierra()
			continue
		}
		clave, val, _ := strings.Cut(l, " ")
		if clave == "worktree" {
			cierra()
			cur = &Worktree{Ruta: val}
			continue
		}
		if cur == nil {
			continue
		}
		switch clave {
		case "HEAD":
			cur.HEAD = val
		case "branch":
			cur.Rama = strings.TrimPrefix(val, "refs/heads/")
		case "detached":
			cur.Detached = true
		case "bare":
			cur.Bare = true
		}
	}
	cierra()
	return res
}

// WorktreeRemove elimina el worktree; force descarta cambios sin commitear.
func (c Cliente) WorktreeRemove(ctx context.Context, repo, ruta string, force bool) error {
	args := []string{"worktree", "remove"}
	if force {
		args = append(args, "--force")
	}
	args = append(args, ruta)
	_, err := c.run(ctx, repo, args...)
	return err
}

func canonica(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	// la ruta puede no existir aún: canonicaliza el padre más cercano
	dir, base := filepath.Split(filepath.Clean(p))
	if dir == "" || dir == p {
		return p
	}
	if _, err := os.Stat(dir); err != nil && dir == string(filepath.Separator) {
		return p
	}
	return filepath.Join(canonica(filepath.Clean(dir)), base)
}
