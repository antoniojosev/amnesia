// Package gh pregunta a la CLI de GitHub (gh) por los pull requests de una
// rama. gh es opcional: si no está instalado o no tiene sesión, las consultas
// devuelven ErrNoDisponible y quien llama no cambia nada.
//
//	gh pr list --head <rama> --state all --json number,baseRefName,state,mergedAt --limit 50
//
// gh corre en la carpeta del repo (de ahí saca el remoto de GitHub), sin
// preguntar nada (GH_PROMPT_DISABLED) y con el GH_CONFIG_DIR del workspace si
// lo fija. Nunca se le pasa un token: usa la sesión que ya tenga quien corre
// el daemon.
package gh

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/antoniojosev/amnesia/internal/domain"
)

// ErrNoDisponible: gh no está instalado o no tiene sesión iniciada.
var ErrNoDisponible = errors.New("gh no está disponible")

// TimeoutPorDefecto acota cada consulta a GitHub.
const TimeoutPorDefecto = 20 * time.Second

// limitePRs es cuántos PRs de una rama se piden como mucho.
const limitePRs = "50"

// Ejecutor corre gh en dir con el entorno dado y devuelve su stdout. El real
// es exec; los tests ponen uno falso (sin red).
type Ejecutor func(ctx context.Context, dir string, env []string, args ...string) ([]byte, error)

// ErrSalida es el error de un gh que terminó mal: código y stderr.
type ErrSalida struct {
	Codigo int
	Stderr string
}

func (e *ErrSalida) Error() string {
	return fmt.Sprintf("gh salió con %d: %s", e.Codigo, e.Stderr)
}

// Cliente consulta gh. El cero es utilizable.
type Cliente struct {
	// Timeout por consulta; 0 usa TimeoutPorDefecto.
	Timeout time.Duration
	// Ejecutar sustituye a exec (nil = el binario gh del PATH).
	Ejecutar Ejecutor
}

// Disponible dice si hay un gh en el PATH (no comprueba la sesión).
func (c Cliente) Disponible() bool {
	if c.Ejecutar != nil {
		return true
	}
	_, err := exec.LookPath("gh")
	return err == nil
}

// PRsDeRama devuelve los PRs cuya rama de origen es rama en el repo de dir,
// en cualquier estado. ghConfigDir vacío = la configuración de gh por defecto.
func (c Cliente) PRsDeRama(ctx context.Context, dir, rama, ghConfigDir string) ([]domain.PR, error) {
	if err := ValidarRama(rama); err != nil {
		return nil, err
	}
	out, err := c.correr(ctx, dir, ghConfigDir, "pr", "list", "--head", strings.TrimSpace(rama), "--state", "all",
		"--json", "number,baseRefName,state,mergedAt", "--limit", limitePRs)
	if err != nil {
		return nil, err
	}
	return Parsear(out)
}

// correr ejecuta gh en dir sin preguntar nada, con el GH_CONFIG_DIR del
// workspace si lo hay, y traduce «sin sesión» a ErrNoDisponible.
func (c Cliente) correr(ctx context.Context, dir, ghConfigDir string, args ...string) ([]byte, error) {
	if !c.Disponible() {
		return nil, fmt.Errorf("%w: no está instalado", ErrNoDisponible)
	}
	t := c.Timeout
	if t <= 0 {
		t = TimeoutPorDefecto
	}
	ctx, cancel := context.WithTimeout(ctx, t)
	defer cancel()
	run := c.Ejecutar
	if run == nil {
		run = ejecutar
	}
	out, err := run(ctx, dir, entornoGH(ghConfigDir), args...)
	if err != nil {
		var es *ErrSalida
		// gh sale con 4 cuando falta iniciar sesión.
		if errors.As(err, &es) && (es.Codigo == 4 || strings.Contains(es.Stderr, "gh auth login")) {
			return nil, fmt.Errorf("%w: sin sesión (gh auth login)", ErrNoDisponible)
		}
		return nil, err
	}
	return out, nil
}

// entornoGH es el entorno con que corre gh: el del daemon, sin preguntar nada
// ni colores, y con el GH_CONFIG_DIR del workspace si lo fija.
func entornoGH(ghConfigDir string) []string {
	env := append(os.Environ(), "GH_PROMPT_DISABLED=1", "GH_NO_UPDATE_NOTIFIER=1", "NO_COLOR=1", "GIT_TERMINAL_PROMPT=0", "GH_SPINNER_DISABLED=1")
	if ghConfigDir != "" {
		env = append(env, "GH_CONFIG_DIR="+ghConfigDir)
	}
	return env
}

// ValidarRama rechaza lo que no puede ser un nombre de rama y lo que gh leería
// como una opción.
func ValidarRama(rama string) error {
	rama = strings.TrimSpace(rama)
	if rama == "" || strings.HasPrefix(rama, "-") || len(rama) > 250 ||
		strings.ContainsAny(rama, " \t\n\r~^:?*[\\\x00") || strings.Contains(rama, "..") {
		return fmt.Errorf("rama inválida: %q", rama)
	}
	return nil
}

// Parsear lee la salida JSON de `gh pr list`.
func Parsear(b []byte) ([]domain.PR, error) {
	var crudos []struct {
		Number      int       `json:"number"`
		BaseRefName string    `json:"baseRefName"`
		State       string    `json:"state"`
		MergedAt    time.Time `json:"mergedAt"`
	}
	if err := json.Unmarshal(b, &crudos); err != nil {
		return nil, fmt.Errorf("salida de gh inesperada: %w", err)
	}
	out := make([]domain.PR, 0, len(crudos))
	for _, c := range crudos {
		if c.Number <= 0 {
			continue
		}
		pr := domain.PR{Numero: c.Number, Base: c.BaseRefName}
		switch {
		case strings.EqualFold(c.State, "MERGED") || !c.MergedAt.IsZero():
			pr.Estado, pr.Fusionado = domain.PRFusionado, c.MergedAt.UTC()
		case strings.EqualFold(c.State, "OPEN"):
			pr.Estado = domain.PRAbierto
		default:
			pr.Estado = domain.PRCerrado
		}
		out = append(out, pr)
	}
	return out, nil
}

// maxSalida es lo más que se guarda de la salida de gh; de un log largo queda la cola.
const maxSalida = 16 << 20

func ejecutar(ctx context.Context, dir string, env []string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "gh", args...)
	cmd.Dir, cmd.Env = dir, env
	out := &cola{max: maxSalida}
	var errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = out, &errb
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("gh: %w", ctx.Err())
		}
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return nil, &ErrSalida{Codigo: ee.ExitCode(), Stderr: recortar(errb.String())}
		}
		return nil, fmt.Errorf("gh: %w", err)
	}
	return out.Bytes(), nil
}

// cola guarda como mucho los últimos max bytes que se le escriben.
type cola struct {
	b   []byte
	max int
}

func (c *cola) Write(p []byte) (int, error) {
	c.b = append(c.b, p...)
	if len(c.b) > 2*c.max {
		c.b = append([]byte(nil), c.b[len(c.b)-c.max:]...)
	}
	return len(p), nil
}

func (c *cola) Bytes() []byte {
	if len(c.b) > c.max {
		return c.b[len(c.b)-c.max:]
	}
	return c.b
}

func recortar(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 300 {
		s = s[:300] + "…"
	}
	return s
}
