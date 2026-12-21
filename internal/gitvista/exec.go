package gitvista

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

// TimeoutPorDefecto limita cada llamada a git.
const TimeoutPorDefecto = 10 * time.Second

// tope corta la salida de git sin cortar el proceso a medias: sigue leyendo y
// descarta, para que git termine solo (no deja zombis ni pipes rotos).
type tope struct {
	buf     bytes.Buffer
	max     int
	cortado bool
}

func (t *tope) Write(p []byte) (int, error) {
	if room := t.max - t.buf.Len(); room > 0 {
		if len(p) > room {
			t.buf.Write(p[:room])
			t.cortado = true
		} else {
			t.buf.Write(p)
		}
	} else if len(p) > 0 {
		t.cortado = true
	}
	return len(p), nil
}

// salida corre git en dir con timeout. aceptar1: el código 1 no es error
// (`git diff --no-index`). Devuelve la salida (a lo sumo max bytes) y si se cortó.
func (v Vista) salida(ctx context.Context, dir string, max int, aceptar1 bool, args ...string) (string, bool, error) {
	t := v.Timeout
	if t <= 0 {
		t = TimeoutPorDefecto
	}
	ctx, cancel := context.WithTimeout(ctx, t)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", append([]string{"--no-optional-locks", "--literal-pathspecs"}, args...)...)
	cmd.Dir = dir
	out, errb := &tope{max: max}, &bytes.Buffer{}
	cmd.Stdout, cmd.Stderr = out, errb
	if err := cmd.Run(); err != nil {
		var ee *exec.ExitError
		if aceptar1 && errors.As(err, &ee) && ee.ExitCode() == 1 {
			return out.buf.String(), out.cortado, nil
		}
		if ctx.Err() != nil {
			return "", false, fmt.Errorf("git %s: %w", args[0], ctx.Err())
		}
		return "", false, fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(errb.String()))
	}
	return out.buf.String(), out.cortado, nil
}

const maxSalida = 8 << 20

func (v Vista) git(ctx context.Context, dir string, args ...string) (string, error) {
	s, _, err := v.salida(ctx, dir, maxSalida, false, args...)
	return s, err
}

func (v Vista) refExiste(ctx context.Context, dir, ref string) bool {
	if ref == "" || strings.HasPrefix(ref, "-") {
		return false
	}
	_, err := v.git(ctx, dir, "rev-parse", "--verify", "--quiet", ref+"^{commit}")
	return err == nil
}
