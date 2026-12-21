package distros

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

type runnerVinculo struct {
	fallos int // cuántas veces falla antes de dar el código (el daemon arrancando)
	args   [][]string
}

func (r *runnerVinculo) Run(_ context.Context, _ io.Reader, args ...string) ([]byte, error) {
	r.args = append(r.args, args)
	if r.fallos > 0 {
		r.fallos--
		return nil, errors.New("el daemon no responde")
	}
	return []byte("aviso cualquiera\namnesia-link-v1.abc\n"), nil
}

func TestVincularReintentaYGuardaElCodigo(t *testing.T) {
	r := &runnerVinculo{fallos: 2}
	var guardado string
	s := &Servicio{Runner: r, NombreOrq: "windows-pc", EsperaVinculo: time.Millisecond,
		Vincular: func(_ context.Context, c string) error { guardado = c; return nil }}
	if err := s.vincular(context.Background(), "Debian"); err != nil {
		t.Fatal(err)
	}
	if guardado != "amnesia-link-v1.abc" || len(r.args) != 3 {
		t.Fatalf("código %q tras %d intentos", guardado, len(r.args))
	}
	ultimo := strings.Join(r.args[2], " ")
	if !strings.Contains(ultimo, "-d Debian --exec sh -c") || !strings.HasSuffix(ultimo, "sh windows-pc") || !strings.Contains(ultimo, "--replace --code-only") {
		t.Fatalf("args: %q", ultimo)
	}
}

func TestVincularSinDaemonDiceCómoSeguir(t *testing.T) {
	s := &Servicio{Runner: &runnerVinculo{fallos: 100}, EsperaVinculo: time.Millisecond,
		Vincular: func(context.Context, string) error { return nil }}
	err := s.vincular(context.Background(), "Debian")
	if err == nil || !strings.Contains(err.Error(), "amnesia link create") {
		t.Fatalf("%v", err)
	}
}
