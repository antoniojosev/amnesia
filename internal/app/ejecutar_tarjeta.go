package app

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

	"github.com/antoniojosev/amnesia/internal/permisos"
	"github.com/antoniojosev/amnesia/internal/workspace"
)

// Ejecutar en el worktree de una tarjeta, sin terminal: lo usa el asistente de la
// Terminal general (con general_access full) para cambios que tocan varios
// workspaces. Corre con el entorno y la identidad del workspace, nunca sobre el
// checkout principal, y lo destructivo no se ejecuta por aquí.

// ErrDestructivo: el comando coincide con un patrón destructivo del workspace.
var ErrDestructivo = errors.New("comando destructivo: hazlo desde una terminal de la tarjeta, donde se confirma")

// MaxSalidaEjecucion es lo más que se devuelve de la salida de un comando.
const MaxSalidaEjecucion = 64 << 10

// PlazoEjecucion es cuánto puede tardar como mucho (y por defecto).
const PlazoEjecucion = 2 * time.Minute

// ResultadoEjecucion es lo que dejó un comando.
type ResultadoEjecucion struct {
	Codigo   int    `json:"codigo"`
	Salida   string `json:"salida"`
	Cortada  bool   `json:"cortada,omitempty"`
	Worktree string `json:"worktree"`
	Duracion int64  `json:"duracion_ms"`
}

// worktreeDeTarjeta da el workspace, la tarjeta y su último worktree en este host.
func (t *Trabajo) worktreeDeTarjeta(tablero, tarjeta string) (workspace.Workspace, string, string, error) {
	t.mu.Lock()
	ws, ok := t.workspaces[tablero]
	t.mu.Unlock()
	if !ok {
		return ws, "", "", fmt.Errorf("%w: %s", ErrSinWorkspace, tablero)
	}
	tj, err := t.Svc.Tarjeta(tablero, tarjeta)
	if err != nil {
		return ws, "", "", err
	}
	for i := len(tj.Repos) - 1; i >= 0; i-- {
		if r, ok := strings.CutPrefix(tj.Repos[i].Worktree, ws.Host+":"); ok && r != "" {
			if st, err := os.Stat(r); err != nil || !st.IsDir() {
				return ws, "", "", fmt.Errorf("%w: %s no existe", ErrSinWorktree, r)
			}
			return ws, r, tj.Repos[i].Repo, nil
		}
	}
	return ws, "", "", fmt.Errorf("%w: trabájala primero", ErrSinWorktree)
}

// EjecutarEnTarjeta corre argv (sin shell) en el worktree de la tarjeta.
func (t *Trabajo) EjecutarEnTarjeta(ctx context.Context, tablero, tarjeta string, argv []string, plazo time.Duration) (ResultadoEjecucion, error) {
	if len(argv) == 0 || strings.TrimSpace(argv[0]) == "" {
		return ResultadoEjecucion{}, fmt.Errorf("%w: falta el comando", ErrDirInvalido)
	}
	for _, a := range argv {
		if strings.ContainsRune(a, 0) {
			return ResultadoEjecucion{}, fmt.Errorf("%w: argumento con NUL", ErrDirInvalido)
		}
	}
	ws, wt, repo, err := t.worktreeDeTarjeta(tablero, tarjeta)
	if err != nil {
		return ResultadoEjecucion{}, err
	}
	if p, ok := permisos.Destructivo(strings.Join(argv, " "), permisos.Efectivos(ws.Permisos.Destructivos, t.DestructivosHost)); ok {
		return ResultadoEjecucion{}, fmt.Errorf("%w (%s)", ErrDestructivo, p)
	}
	if plazo <= 0 || plazo > PlazoEjecucion {
		plazo = PlazoEjecucion
	}
	ctx, cancel := context.WithTimeout(ctx, plazo)
	defer cancel()
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = wt
	cmd.Env = workspace.EntornoProceso(ws, map[string]string{
		"AMNESIA_BOARD": tablero, "AMNESIA_CARD": tarjeta, "AMNESIA_WORKTREE": wt, "AMNESIA_REPO": filepath.Join(ws.Raiz, repo),
	})
	var buf bytes.Buffer
	cmd.Stdout, cmd.Stderr = &buf, &buf
	inicio := time.Now()
	err = cmd.Run()
	res := ResultadoEjecucion{Worktree: wt, Duracion: time.Since(inicio).Milliseconds()}
	b := buf.Bytes()
	if len(b) > MaxSalidaEjecucion {
		b, res.Cortada = b[len(b)-MaxSalidaEjecucion:], true
	}
	res.Salida = string(b)
	var salida *exec.ExitError
	switch {
	case err == nil:
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		res.Codigo = -1
		res.Salida += fmt.Sprintf("\n(cortado: pasó de %s)", plazo)
	case errors.As(err, &salida):
		res.Codigo = salida.ExitCode()
	default:
		return ResultadoEjecucion{}, err
	}
	return res, nil
}
