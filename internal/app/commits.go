package app

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/antoniojosev/amnesia/internal/commits"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/memoria"
	"github.com/antoniojosev/amnesia/internal/workspace"
)

// AplicarCommits convierte los commits nuevos de un worktree en notas y avances
// de tarjeta. Idempotente por SHA: si la tarjeta ya tiene una entrada de ese
// commit (p.ej. tras un rebase que reescanea), no se repite.
func (s *Servicio) AplicarCommits(ctx context.Context, tablero string, cs []commits.Commit, mapeo commits.Mapeo) error {
	def, _, err := s.hub.Tablero(tablero)
	if err != nil {
		return err
	}
	estado := func(id string) (string, bool) {
		t, err := s.hub.Tarjeta(tablero, id)
		if err != nil {
			return "", false
		}
		return t.Estado, true
	}
	vistos := map[string]bool{} // tarjeta|sha
	for _, a := range commits.Plan(cs, []string{def.Prefijo}, mapeo, estado, def.Indice) {
		t, err := s.hub.Tarjeta(tablero, a.Tarjeta)
		if err != nil {
			continue
		}
		autor := domain.Autor{Tipo: domain.AutorCommit, ID: a.SHA, Persona: a.Autor}
		clave := a.Tarjeta + "|" + a.SHA
		switch a.Tipo {
		case commits.TipoNota:
			if vistos[clave] || yaTieneCommit(t, a.SHA) {
				continue
			}
			vistos[clave] = true
			if err := s.notaDeCommit(ctx, tablero, a.Tarjeta, autor, a.Texto); err != nil {
				return err
			}
		case commits.TipoMover:
			if _, err := s.Mover(ctx, tablero, a.Tarjeta, autor, a.Columna); err != nil {
				// Una regla puede impedirlo (p.ej. la columna cambió entretanto): se anota, no se rompe.
				_ = s.Nota(ctx, tablero, a.Tarjeta, sistemaAutor(), fmt.Sprintf("commit %s no movió la tarjeta a %s: %v", corto(a.SHA), a.Columna, err))
			}
		}
	}
	return nil
}

// BaseDeWorktree devuelve la rama base sobre la que se creó el worktree de la
// tarjeta (vacía si la tarjeta no lo conoce: se trabajó en la carpeta del repo,
// sin worktree). Los commits de la tarjeta son los de `base..HEAD` en ese worktree.
func BaseDeWorktree(t domain.Tarjeta, worktree string) string {
	for _, r := range t.Repos {
		if r.Worktree == worktree || strings.HasSuffix(r.Worktree, ":"+worktree) {
			return r.Base
		}
	}
	return ""
}

// AvanzarPorRama lleva la tarjeta de backlog (o cualquier columna anterior) a
// «en-curso» cuando su rama tiene ya algún commit propio (`base..HEAD` en su
// worktree, sin lo que entró por un merge). No hace falta ninguna marca en el mensaje: amnesia creó la rama de
// la tarjeta, así que todo commit en ella es suyo. Devuelve si movió la tarjeta;
// una tarjeta que ya está en en-curso o más adelante, o sin base conocida, no se
// toca. El autor del movimiento es el commit (un commit solo avanza).
func (s *Servicio) AvanzarPorRama(ctx context.Context, tablero, tarjeta, worktree string) (bool, error) {
	if worktree == "" {
		return false, nil
	}
	def, _, err := s.hub.Tablero(tablero)
	if err != nil {
		return false, err
	}
	t, err := s.hub.Tarjeta(tablero, tarjeta)
	if err != nil {
		return false, err
	}
	destino, ok := def.AvanceDePrimerCommit(t.Estado)
	if !ok {
		return false, nil
	}
	base := BaseDeWorktree(t, worktree)
	if base == "" || strings.HasPrefix(base, "-") {
		return false, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	n, err := git(ctx, worktree, "rev-list", "--count", "--first-parent", "--no-merges", base+"..HEAD")
	if err != nil {
		return false, err
	}
	if strings.TrimSpace(n) == "0" {
		return false, nil
	}
	head, err := git(ctx, worktree, "rev-parse", "HEAD")
	if err != nil {
		return false, err
	}
	autor := domain.Autor{Tipo: domain.AutorCommit, ID: strings.TrimSpace(head)}
	if _, err := s.Mover(ctx, tablero, tarjeta, autor, destino); err != nil {
		return false, err
	}
	return true, nil
}

// notaDeCommit anota el commit en la bitácora de la tarjeta una sola vez: lee
// la tarjeta y escribe bajo el mismo candado, para que dos quienes traigan el
// mismo commit a la vez (el vigilante y el cierre) no lo dupliquen. Con la
// tarjeta ilegible escribe igual y deja que Nota diga el error.
func (s *Servicio) notaDeCommit(ctx context.Context, tablero, tarjeta string, autor domain.Autor, texto string) error {
	s.muNotaCommit.Lock()
	defer s.muNotaCommit.Unlock()
	if t, err := s.hub.Tarjeta(tablero, tarjeta); err == nil && yaTieneCommit(t, autor.ID) {
		return nil
	}
	return s.Nota(ctx, tablero, tarjeta, autor, texto)
}

func yaTieneCommit(t domain.Tarjeta, sha string) bool {
	for _, e := range t.Bitacora {
		if e.Autor.Tipo == domain.AutorCommit && e.Autor.ID == sha {
			return true
		}
	}
	return false
}

func corto(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

func sistemaAutor() domain.Autor { return domain.Autor{Tipo: domain.AutorSistema, ID: "amnesia"} }

// ---- Fuente para la cola de cierre ----

// Entorno devuelve el nombre del workspace, su entorno de proceso (con su
// identidad aislada) y el modelo de cierre configurado. Se busca por nombre; con
// él vacío, por el tablero (los cierres encolados antes de guardar el workspace).
func (t *Trabajo) Entorno(workspaceNombre, tablero, worktree string) (string, []string, string, error) {
	var ws workspace.Workspace
	var ok bool
	if workspaceNombre != "" {
		ws, ok = t.WorkspacePorNombre(workspaceNombre)
	} else { // un cierre encolado antes de que la cola guardara el workspace
		ws, ok = t.Workspace(tablero)
	}
	if !ok {
		quien := workspaceNombre
		if quien == "" {
			quien = tablero
		}
		return "", nil, "", fmt.Errorf("%w: %s", ErrSinWorkspace, quien)
	}
	modelo := ws.Cierre.Modelo
	if modelo == "" {
		modelo = "haiku"
	}
	return ws.Nombre, workspace.EntornoProceso(ws, map[string]string{"AMNESIA_WORKTREE": worktree}), modelo, nil
}

// Diff devuelve los commits de la rama sobre la base más lo que no está commiteado.
func (t *Trabajo) Diff(ctx context.Context, worktree, base string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	// Carpeta sin git o repo sin commits (se trabajó sin worktree): no hay diff.
	if _, err := git(ctx, worktree, "rev-parse", "--verify", "--quiet", "HEAD"); err != nil {
		return "", nil
	}
	var b strings.Builder
	if base != "" {
		out, err := git(ctx, worktree, "diff", "--no-color", "--no-ext-diff", base+"...HEAD")
		if err != nil {
			return "", err
		}
		b.WriteString(out)
	}
	out, err := git(ctx, worktree, "diff", "--no-color", "--no-ext-diff", "HEAD")
	if err != nil {
		return "", err
	}
	if out != "" {
		b.WriteString("\n# Cambios sin commitear\n")
		b.WriteString(out)
	}
	return b.String(), nil
}

// Objetivos devuelve los worktrees a vigilar: los de sesiones conocidas en este host.
func (t *Trabajo) Objetivos() []commits.Objetivo {
	vistos := map[string]bool{}
	var out []commits.Objetivo
	for _, s := range t.Sesiones.Listar() {
		// Sin tablero (sesión sin tarjeta) no hay a quién aplicar las marcas de commit.
		if s.Worktree == "" || s.Tablero == "" || vistos[s.Worktree] {
			continue
		}
		vistos[s.Worktree] = true
		out = append(out, commits.Objetivo{Tablero: s.Tablero, Tarjeta: s.Tarjeta, Worktree: s.Worktree})
	}
	return out
}

func git(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
	}
	return string(out), nil
}

// ---- Commits al cerrar la sesión ----

// RegistrarCommits deja en la memoria los commits de la sesión (una observación
// «hecho» por commit, ver memoria.Commits) y, si la sesión cuelga de una tarjeta,
// la adelanta a en-curso si su rama ya tiene commits. Lo llama el cierre de la
// sesión; cada parte falla por separado y se informan juntas.
func (t *Trabajo) RegistrarCommits(ctx context.Context, p memoria.PeticionCommits) error {
	m := t.memoriaConversacion()
	if m == nil {
		return nil
	}
	var errs []error
	res, err := memoria.Commits{Memoria: m}.Registrar(ctx, p)
	if err != nil {
		errs = append(errs, err)
	}
	if res.ErrReflejo != nil {
		errs = append(errs, res.ErrReflejo)
	}
	if p.Tarjeta != "" && p.Tablero != "" && t.Svc != nil {
		if _, err := t.Svc.AvanzarPorRama(ctx, p.Tablero, p.Tarjeta, p.Dir); err != nil {
			errs = append(errs, fmt.Errorf("avanzar la tarjeta por su rama: %w", err))
		}
	}
	return errors.Join(errs...)
}
