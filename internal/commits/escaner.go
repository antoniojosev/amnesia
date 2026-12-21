package commits

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// Exec ejecuta `git args...` en dir y devuelve stdout.
type Exec func(ctx context.Context, dir string, args ...string) (string, error)

// GitExec es la implementación real sobre os/exec.
func GitExec(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(errb.String()))
	}
	return out.String(), nil
}

// Commit es un commit leído del repo.
type Commit struct {
	SHA, Autor, Email, Fecha, Mensaje string
}

// Escaner lista commits nuevos de un worktree. Git nil usa GitExec.
type Escaner struct{ Git Exec }

const formatoLog = "--format=%H%x1f%an%x1f%ae%x1f%aI%x1f%B%x1e"

func (e Escaner) git() Exec {
	if e.Git == nil {
		return GitExec
	}
	return e.Git
}

// Head devuelve el SHA de HEAD ("" si el repo aún no tiene commits).
func (e Escaner) Head(ctx context.Context, worktree string) string {
	out, err := e.git()(ctx, worktree, "rev-parse", "--verify", "-q", "HEAD")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

// Nuevos devuelve (antiguos primero) los commits alcanzables desde HEAD que
// no estaban en desdeSHA, y el HEAD actual.
//   - desdeSHA vacío (o desconocido para el repo): solo el HEAD actual, para
//     no reprocesar historia antigua.
//   - desdeSHA ancestro de HEAD: `desde..HEAD`.
//   - desdeSHA ya no es ancestro (rebase, amend, reset): también `desde..HEAD`,
//     que son los commits de HEAD no alcanzables desde el SHA viejo; tras un
//     rebase incluye los commits reescritos (SHAs nuevos). No se usa
//     --cherry-pick porque ocultaría un amend que solo cambia el mensaje
//     (mismo patch-id) y con él las marcas nuevas. El consumidor debe ser
//     idempotente por SHA si no quiere notas repetidas.
func (e Escaner) Nuevos(ctx context.Context, worktree, desdeSHA string) ([]Commit, string, error) {
	head := e.Head(ctx, worktree)
	if head == "" {
		return nil, "", nil
	}
	if desdeSHA == head {
		return nil, head, nil
	}
	args := []string{"log", "-1", formatoLog, head}
	if desdeSHA != "" {
		if _, err := e.git()(ctx, worktree, "cat-file", "-e", desdeSHA+"^{commit}"); err == nil {
			args = []string{"log", "--reverse", formatoLog, desdeSHA + "..HEAD"}
		}
	}
	out, err := e.git()(ctx, worktree, args...)
	if err != nil {
		return nil, head, err
	}
	return parseLog(out), head, nil
}

// ErrRefInvalida se devuelve cuando una referencia (rama base, sha) podría
// leerse como opción de git.
var ErrRefInvalida = errors.New("referencia de git no válida")

// refSegura rechaza lo que git podría tomar por una opción o que no es una sola
// palabra: las ramas base vienen de configuración y de tarjetas, no se arman
// comandos con texto ajeno.
func refSegura(ref string) error {
	if ref == "" || strings.HasPrefix(ref, "-") || strings.ContainsAny(ref, " \t\r\n\x00") {
		return fmt.Errorf("%w: %q", ErrRefInvalida, ref)
	}
	return nil
}

// Rango lista (antiguos primero) los commits de `base..HEAD` que son de la
// propia línea de la rama: los de un worktree que no están en su base, sin los
// merges ni lo que entró por ellos (`--first-parent`). Como mucho max (0 = sin
// tope), los más recientes. Límite: un `git pull` que avanza en fast-forward
// no deja merge y sus commits se ven como propios.
func (e Escaner) Rango(ctx context.Context, worktree, base string, max int) ([]Commit, error) {
	if err := refSegura(base); err != nil {
		return nil, err
	}
	return e.log(ctx, worktree, max, base+"..HEAD")
}

// Desde lista (antiguos primero) los commits de la propia línea de HEAD (sin
// merges ni lo que entró por ellos) con fecha de commit posterior a desde (es lo
// que filtra `git log --since`, no la fecha de autor). Es el recurso cuando no
// hay base ni sha de partida.
func (e Escaner) Desde(ctx context.Context, worktree string, desde time.Time, max int) ([]Commit, error) {
	return e.log(ctx, worktree, max, "--since="+desde.UTC().Format(time.RFC3339), "HEAD")
}

func (e Escaner) log(ctx context.Context, worktree string, max int, args ...string) ([]Commit, error) {
	a := []string{"log", "--reverse", "--first-parent", "--no-merges"}
	if max > 0 {
		a = append(a, "--max-count="+strconv.Itoa(max))
	}
	a = append(a, formatoLog)
	a = append(a, args...)
	out, err := e.git()(ctx, worktree, a...)
	if err != nil {
		return nil, err
	}
	return parseLog(out), nil
}

// EsCommit dice si ref nombra un commit que el repo conoce.
func (e Escaner) EsCommit(ctx context.Context, worktree, ref string) bool {
	if refSegura(ref) != nil {
		return false
	}
	_, err := e.git()(ctx, worktree, "cat-file", "-e", ref+"^{commit}")
	return err == nil
}

// Rama devuelve la rama actual del worktree ("" con HEAD suelto o sin repo).
func (e Escaner) Rama(ctx context.Context, worktree string) string {
	out, err := e.git()(ctx, worktree, "symbolic-ref", "--short", "-q", "HEAD")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

// Archivos lista los archivos que toca un commit (rutas del repo).
func (e Escaner) Archivos(ctx context.Context, worktree, sha string) ([]string, error) {
	if err := refSegura(sha); err != nil {
		return nil, err
	}
	out, err := e.git()(ctx, worktree, "diff-tree", "--no-commit-id", "--name-only", "-r", "--root", "-z", sha)
	if err != nil {
		return nil, err
	}
	var fs []string
	for _, f := range strings.Split(out, "\x00") {
		if f = strings.TrimSpace(f); f != "" {
			fs = append(fs, f)
		}
	}
	return fs, nil
}

func parseLog(out string) []Commit {
	var cs []Commit
	for _, reg := range strings.Split(out, "\x1e") {
		reg = strings.TrimLeft(reg, "\n")
		if strings.TrimSpace(reg) == "" {
			continue
		}
		f := strings.SplitN(reg, "\x1f", 5)
		if len(f) < 5 {
			continue
		}
		cs = append(cs, Commit{SHA: f[0], Autor: f[1], Email: f[2], Fecha: f[3], Mensaje: strings.TrimRight(f[4], "\n ")})
	}
	return cs
}
