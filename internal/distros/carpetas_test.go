package distros

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/antoniojosev/amnesia/internal/dialogo"
)

// El script de sugerir se prueba con un sh de verdad sobre un home de prueba.
func correrScript(t *testing.T, home, stdin string) Sugerencia {
	t.Helper()
	cmd := exec.Command("sh", "-c", scriptSugerir)
	cmd.Env = []string{"HOME=" + home, "PATH=" + os.Getenv("PATH")}
	cmd.Stdin = strings.NewReader(stdin)
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	sug, err := parsearSugerencia(out)
	if err != nil {
		t.Fatalf("%v (salida %q)", err, out)
	}
	return sug
}

func TestScriptSugerir(t *testing.T) {
	home := t.TempDir()
	// Gestionada que aún no existe.
	if s := correrScript(t, home, "\nmi-ws\n"); s.Raiz != home+"/amnesia/mi-ws" || !s.Gestionada || s.Existe || len(s.Repos) != 0 {
		t.Fatalf("gestionada nueva: %+v", s)
	}
	// Carpeta con un repo (.git directorio), un worktree (.git archivo) y otra carpeta.
	raiz := filepath.Join(home, "code")
	for _, d := range []string{"api/.git", "web/.git", "notas"} {
		if err := os.MkdirAll(filepath.Join(raiz, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(raiz, "wt"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(raiz, "wt", ".git"), []byte("gitdir: x"), 0o644); err != nil {
		t.Fatal(err)
	}
	s := correrScript(t, home, raiz+"\n\n")
	if s.Raiz != raiz || s.Gestionada || !s.Existe || strings.Join(s.Repos, ",") != "api,web" {
		t.Fatalf("raíz con repos: %+v", s)
	}
	// Fuera del home: error para la persona.
	cmd := exec.Command("sh", "-c", scriptSugerir)
	cmd.Env = []string{"HOME=" + home, "PATH=" + os.Getenv("PATH")}
	cmd.Stdin = strings.NewReader(t.TempDir() + "\n\n")
	out, _ := cmd.Output()
	if _, err := parsearSugerencia(out); !errors.Is(err, ErrRuta) {
		t.Fatalf("fuera del home: %v", err)
	}
}

type runnerSugerir struct {
	falso
	salida string
}

func (r *runnerSugerir) Run(ctx context.Context, stdin io.Reader, args ...string) ([]byte, error) {
	if strings.Contains(strings.Join(args, " "), "--exec sh -c "+scriptSugerir) {
		b, _ := io.ReadAll(stdin)
		r.llamadas = append(r.llamadas, llamada{args, string(b)})
		return []byte(r.salida), nil
	}
	return r.falso.Run(ctx, stdin, args...)
}

func TestSugerirValidaYPasaLaRaizPorStdin(t *testing.T) {
	r := &runnerSugerir{salida: "H /home/ana\nP /home/ana/code\nE\nR api\n"}
	s := &Servicio{Runner: r}
	if _, err := s.Sugerir(context.Background(), "Ubuntu-24.04", `C:\Users\ana`, ""); !errors.Is(err, ErrRuta) {
		t.Fatalf("ruta de Windows: %v", err)
	}
	if _, err := s.Sugerir(context.Background(), "NoExiste", "", "x"); !errors.Is(err, ErrDistro) {
		t.Fatalf("distro inexistente: %v", err)
	}
	sug, err := s.Sugerir(context.Background(), "Ubuntu-24.04", "/home/ana/code", "Mal Nombre")
	if err != nil {
		t.Fatal(err)
	}
	if sug.Raiz != "/home/ana/code" || !sug.Existe || len(sug.Repos) != 1 {
		t.Fatalf("sugerencia: %+v", sug)
	}
	ultima := r.llamadas[len(r.llamadas)-1]
	if ultima.stdin != "/home/ana/code\n\n" || ultima.args[1] != "Ubuntu-24.04" {
		t.Fatalf("llamada: %+v (un nombre inválido no se pasa)", ultima)
	}
}

type dialogoFalso struct {
	elegida, inicial string
	cancelado        bool
	err              error
}

func (d *dialogoFalso) ElegirUNC(_ context.Context, inicial string) (string, bool, error) {
	d.inicial = inicial
	return d.elegida, d.cancelado, d.err
}

func TestElegirCarpetaEnDistroSinAmnesia(t *testing.T) {
	r := &runnerSugerir{salida: "H /home/ana\nP /home/ana\nE\n"}
	d := &dialogoFalso{elegida: `\\wsl.localhost\Ubuntu-24.04\home\ana\code`}
	s := &Servicio{Runner: r, Dialogo: d}
	ruta, cancelado, err := s.ElegirCarpeta(context.Background(), "Ubuntu-24.04", "")
	if err != nil || cancelado || ruta != "/home/ana/code" {
		t.Fatalf("elegir: %q %v %v", ruta, cancelado, err)
	}
	if d.inicial != `\\wsl.localhost\Ubuntu-24.04\home\ana` {
		t.Fatalf("abre en %q, quiero el home de la distro", d.inicial)
	}
	for _, mala := range []string{`C:\Users\ana`, `\\wsl.localhost\Ubuntu-Trabajo\home\ana`} {
		d.elegida = mala
		if _, _, err := s.ElegirCarpeta(context.Background(), "Ubuntu-24.04", ""); !errors.Is(err, ErrRuta) {
			t.Errorf("%s: %v, quiero ErrRuta", mala, err)
		}
	}
	d.elegida, d.cancelado = "", true
	if _, c, err := s.ElegirCarpeta(context.Background(), "Ubuntu-24.04", ""); err != nil || !c {
		t.Fatalf("cancelar: %v %v", c, err)
	}
	if _, _, err := (&Servicio{Runner: r}).ElegirCarpeta(context.Background(), "Ubuntu-24.04", ""); !errors.Is(err, dialogo.ErrSinDialogo) {
		t.Fatalf("sin diálogo: %v", err)
	}
}
