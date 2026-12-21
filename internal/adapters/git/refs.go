package git

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// RefExiste indica si ref resuelve a un commit (rama, tag, hash, origin/x).
func (c Cliente) RefExiste(ctx context.Context, repo, ref string) bool {
	if ref == "" || strings.HasPrefix(ref, "-") {
		return false
	}
	_, err := c.run(ctx, repo, "rev-parse", "--verify", "--quiet", ref+"^{commit}")
	return err == nil
}

// RamaActual da la rama con checkout en dir ("" si está detached).
func (c Cliente) RamaActual(ctx context.Context, dir string) string {
	out, err := c.run(ctx, dir, "branch", "--show-current")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

// WorktreeAddDetach crea un worktree con HEAD suelto en el commit de ref. Es lo
// que hace falta para tener una base (main) a la vez que el repo la tiene con
// checkout: git no deja que dos worktrees compartan una rama. ruta no debe
// existir. Si ya es un worktree registrado, no hace nada.
//
// Si la ruta está registrada pero sin carpeta (se borró a mano), se vuelve a
// crear con --force, que solo reemplaza ese registro: nunca se hace un
// «worktree prune», que olvidaría también los worktrees ajenos cuya carpeta no
// esté accesible en ese momento (un disco desmontado, una ruta de otra distro).
func (c Cliente) WorktreeAddDetach(ctx context.Context, repo, ruta, ref string) error {
	lista, err := c.WorktreeList(ctx, repo)
	if err != nil {
		return err
	}
	destino := canonica(ruta)
	args := []string{"worktree", "add", "--detach"}
	for _, w := range lista {
		if canonica(w.Ruta) != destino {
			continue
		}
		if st, err := os.Stat(ruta); err == nil && st.IsDir() {
			return nil
		}
		args = append(args, "--force")
		break
	}
	// ref no empieza por «-» (lo valida quien llama) y va como argumento propio.
	_, err = c.run(ctx, repo, append(args, ruta, ref)...)
	return err
}

// CommitDe resuelve ref al commit completo al que apunta ahora en el repo.
func (c Cliente) CommitDe(ctx context.Context, repo, ref string) (string, error) {
	if ref == "" || strings.HasPrefix(ref, "-") {
		return "", fmt.Errorf("git: referencia no válida")
	}
	out, err := c.run(ctx, repo, "rev-parse", "--verify", "--quiet", ref+"^{commit}")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

// RepoDeWorktree da la carpeta común de git (el .git del repo) a la que
// pertenece el worktree de dir, para poder quitarlo sin saber de qué repo era.
// Sirve como carpeta de trabajo de los comandos de git del repo.
func (c Cliente) RepoDeWorktree(ctx context.Context, dir string) (string, error) {
	out, err := c.run(ctx, dir, "rev-parse", "--git-common-dir")
	if err != nil {
		return "", err
	}
	comun := strings.TrimSpace(out)
	if comun == "" {
		return "", fmt.Errorf("git: sin carpeta común")
	}
	if !filepath.IsAbs(comun) {
		comun = filepath.Join(dir, comun)
	}
	return filepath.Clean(comun), nil
}

// Cabeza devuelve el commit completo de HEAD en dir.
func (c Cliente) Cabeza(ctx context.Context, dir string) (string, error) {
	out, err := c.run(ctx, dir, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

// CheckoutDetach lleva el worktree de dir al commit de ref con HEAD suelto,
// descartando lo que tenga sin commitear (es un worktree de base que amnesia
// creó: nadie edita ahí). Devuelve si el commit cambió.
func (c Cliente) CheckoutDetach(ctx context.Context, dir, ref string) (bool, error) {
	antes, _ := c.Cabeza(ctx, dir)
	if _, err := c.run(ctx, dir, "checkout", "--detach", "--force", ref, "--"); err != nil {
		return false, err
	}
	despues, err := c.Cabeza(ctx, dir)
	if err != nil {
		return false, err
	}
	return antes != despues, nil
}
