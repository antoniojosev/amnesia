//go:build !windows

package distros

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// wslFalso es un ejecutable `wsl.exe` de mentira (un script de sh): contesta como
// lo haría wsl.exe para listar, despertar, uname y systemctl, y anota cada llamada
// (una línea por llamada, con los argumentos separados por el carácter 0x1f) y lo que recibió por stdin.
// Así se prueba el Runner real (WSL) y el flujo completo sin un Windows.
type wslFalso struct {
	dir string
	Bin string
}

const guionWSLFalso = `#!/bin/sh
d="$FAKE_WSL_DIR"
n=$(( $(cat "$d/n" 2>/dev/null || echo 0) + 1 ))
echo "$n" > "$d/n"
# el stdin de la llamada, para ver qué se copió
cat > "$d/stdin-$n"
sep=$(printf '\037')
args=""
for a in "$@"; do args="$args$sep$a"; done
echo "${args#"$sep"}" >> "$d/llamadas"
case "$*" in
  "-l -v") cat "$d/lista.bin" ;;
  *"uname -m") echo "$FAKE_WSL_UNAME" ;;
  *"is-system-running") echo "$FAKE_WSL_SYSTEMD" ;;
  *"command -v amnesia") [ "$FAKE_WSL_SIN_AMNESIA" = 1 ] && { echo "no" >&2; exit 1; } ; echo /home/x/.local/bin/amnesia ;;
  *"--exec true") [ "$FAKE_WSL_NO_ARRANCA" = 1 ] && { printf 'Error: 0x8007019e\n' >&2; exit 1; } ;;
esac
exit 0
`

func nuevoWSLFalso(t *testing.T) *wslFalso {
	t.Helper()
	dir := t.TempDir()
	bin := filepath.Join(dir, "wsl.exe")
	if err := os.WriteFile(bin, []byte(guionWSLFalso), 0o755); err != nil {
		t.Fatal(err)
	}
	lista := "  NAME            STATE           VERSION\r\n* Ubuntu-24.04    Running         2\r\n  Debian          Stopped         2\r\n  docker-desktop  Running         2\r\n"
	if err := os.WriteFile(filepath.Join(dir, "lista.bin"), utf16le(lista), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAKE_WSL_DIR", dir)
	t.Setenv("FAKE_WSL_UNAME", "x86_64")
	t.Setenv("FAKE_WSL_SYSTEMD", "running")
	return &wslFalso{dir: dir, Bin: bin}
}

// llamadas devuelve los argumentos de cada llamada a wsl.exe, unidos con espacios.
func (w *wslFalso) llamadas(t *testing.T) []string {
	t.Helper()
	b, _ := os.ReadFile(filepath.Join(w.dir, "llamadas"))
	var out []string
	for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		if l != "" {
			out = append(out, strings.ReplaceAll(l, "\x1f", " "))
		}
	}
	return out
}

func (w *wslFalso) stdin(t *testing.T, n int) string {
	t.Helper()
	b, _ := os.ReadFile(filepath.Join(w.dir, "stdin-"+string(rune('0'+n))))
	return string(b)
}

func (w *wslFalso) servicio() *Servicio {
	return &Servicio{
		Runner:      WSL{Bin: w.Bin},
		Persona:     "ana",
		Binario:     func(string) (io.ReadCloser, error) { return io.NopCloser(strings.NewReader("ELF-BIN")), nil },
		PuertoLibre: func(int) bool { return true },
	}
}

// Listar: el Runner real ejecuta `wsl.exe -l -v` y se entiende su UTF-16.
func TestWSLFalsoListar(t *testing.T) {
	w := nuevoWSLFalso(t)
	ds, err := w.servicio().Listar(context.Background())
	if err != nil || len(ds) != 2 || ds[0].Nombre != "Ubuntu-24.04" || ds[1].Nombre != "Debian" || ds[1].Estado != "Stopped" {
		t.Fatalf("%+v %v", ds, err)
	}
	if got := w.llamadas(t); len(got) != 1 || got[0] != "-l -v" {
		t.Fatalf("llamadas: %q", got)
	}
}

// Sin la ruta explícita, WSL busca wsl.exe en el PATH.
func TestWSLBuscaWslExeEnElPATH(t *testing.T) {
	w := nuevoWSLFalso(t)
	t.Setenv("PATH", w.dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	s := w.servicio()
	s.Runner = WSL{}
	if ds, err := s.Listar(context.Background()); err != nil || len(ds) != 2 {
		t.Fatalf("%+v %v", ds, err)
	}
}

func TestWSLFalsoDespertar(t *testing.T) {
	w := nuevoWSLFalso(t)
	if err := w.servicio().Despertar(context.Background(), "Debian"); err != nil {
		t.Fatal(err)
	}
	got := w.llamadas(t)
	if len(got) != 2 || got[1] != "-d Debian --exec true" {
		t.Fatalf("llamadas: %q", got)
	}
}

// Si wsl.exe no puede arrancar la distro, el error lleva lo que dijo (no solo «exit status 1»).
func TestWSLFalsoDespertarQueFalla(t *testing.T) {
	w := nuevoWSLFalso(t)
	t.Setenv("FAKE_WSL_NO_ARRANCA", "1")
	err := w.servicio().Despertar(context.Background(), "Debian")
	if err == nil || !strings.Contains(err.Error(), "0x8007019e") {
		t.Fatalf("%v", err)
	}
}

// Instalar de punta a punta contra el Runner real: despierta, mira la arquitectura,
// copia el binario por stdin, escribe la config, y REINICIA el servicio.
func TestWSLFalsoInstalar(t *testing.T) {
	w := nuevoWSLFalso(t)
	t.Setenv("FAKE_WSL_UNAME", "aarch64")
	t.Setenv("FAKE_WSL_SIN_AMNESIA", "1") // distro virgen: «command -v amnesia» falla
	var arch string
	s := w.servicio()
	s.Binario = func(a string) (io.ReadCloser, error) {
		arch = a
		return io.NopCloser(strings.NewReader("ELF-BIN")), nil
	}
	r, err := s.Instalar(context.Background(), "Debian")
	if err != nil || r.Host != "debian" || r.Puerto != 9812 || r.Actualizada {
		t.Fatalf("%+v %v", r, err)
	}
	if arch != "arm64" {
		t.Errorf("arquitectura pedida: %q", arch)
	}
	llamadas := w.llamadas(t)
	quiero := []string{
		"-l -v",
		"-d Debian --exec true",
		"-d Debian --exec sh -c " + scriptHayAmnesia,
		"-d Debian --exec uname -m",
		"-d Debian --exec sh -c " + scriptLeerCfg,
		"-d Debian --exec sh -c " + scriptBinario,
		"-d Debian --exec sh -c " + scriptEscrCfg,
		"-d Debian --exec bash -lc systemctl --user is-system-running",
		"-d Debian --exec bash -lc " + scriptSystemd,
	}
	if strings.Join(llamadas, "\n") != strings.Join(quiero, "\n") {
		t.Fatalf("llamadas:\n%s\nquiero:\n%s", strings.Join(llamadas, "\n"), strings.Join(quiero, "\n"))
	}
	if got := w.stdin(t, 6); got != "ELF-BIN" {
		t.Errorf("el binario copiado: %q", got)
	}
	if got := w.stdin(t, 7); !strings.Contains(got, "listen: 127.0.0.1:9812") || !strings.Contains(got, "orchestrator: false") {
		t.Errorf("config escrita: %q", got)
	}
	if !strings.Contains(llamadas[len(llamadas)-1], "systemctl --user restart amnesia.service") {
		t.Errorf("no reinicia: %q", llamadas[len(llamadas)-1])
	}
}

func TestWSLFalsoReiniciar(t *testing.T) {
	w := nuevoWSLFalso(t)
	if err := w.servicio().Reiniciar(context.Background(), "Ubuntu-24.04"); err != nil {
		t.Fatal(err)
	}
	llamadas := w.llamadas(t)
	quiero := []string{
		"-l -v",
		"-d Ubuntu-24.04 --exec true",
		"-d Ubuntu-24.04 --exec sh -c " + scriptHayAmnesia,
		"-d Ubuntu-24.04 --exec bash -lc systemctl --user is-system-running",
		"-d Ubuntu-24.04 --exec bash -lc " + scriptSystemd,
	}
	if strings.Join(llamadas, "\n") != strings.Join(quiero, "\n") {
		t.Fatalf("llamadas:\n%s", strings.Join(llamadas, "\n"))
	}
}

func TestWSLFalsoReiniciarSinSystemd(t *testing.T) {
	w := nuevoWSLFalso(t)
	t.Setenv("FAKE_WSL_SYSTEMD", "offline")
	if err := w.servicio().Reiniciar(context.Background(), "Ubuntu-24.04"); err != nil {
		t.Fatal(err)
	}
	llamadas := w.llamadas(t)
	if last := llamadas[len(llamadas)-1]; last != "-d Ubuntu-24.04 --exec sh -c "+scriptSetsid {
		t.Fatalf("última llamada: %q", last)
	}
}

func TestWSLFalsoReiniciarSinAmnesia(t *testing.T) {
	w := nuevoWSLFalso(t)
	t.Setenv("FAKE_WSL_SIN_AMNESIA", "1")
	err := w.servicio().Reiniciar(context.Background(), "Debian")
	if err == nil || !strings.Contains(err.Error(), "no está instalado") {
		t.Fatalf("%v", err)
	}
	for _, l := range w.llamadas(t) {
		if strings.Contains(l, "restart") || strings.Contains(l, "setsid") {
			t.Fatalf("reinició sin amnesia: %q", l)
		}
	}
}

// uname falla (wsl.exe sin respuesta): nada se copia ni se reinicia.
func TestWSLFalsoInstalarSiUnameFalla(t *testing.T) {
	w := nuevoWSLFalso(t)
	s := w.servicio()
	s.Runner = unameQueFalla{WSL{Bin: w.Bin}}
	if _, err := s.Instalar(context.Background(), "Debian"); err == nil || !strings.Contains(err.Error(), "arquitectura") {
		t.Fatalf("%v", err)
	}
	for _, l := range w.llamadas(t) {
		if strings.Contains(l, "mkdir") || strings.Contains(l, "restart") {
			t.Fatalf("tocó la distro: %q", l)
		}
	}
}

// unameQueFalla delega en wsl.exe salvo en `uname -m`, que hace fallar.
type unameQueFalla struct{ Runner }

func (u unameQueFalla) Run(ctx context.Context, stdin io.Reader, args ...string) ([]byte, error) {
	if strings.HasSuffix(strings.Join(args, " "), "uname -m") {
		return nil, errors.New("wsl.exe: no responde")
	}
	return u.Runner.Run(ctx, stdin, args...)
}

// Una distro con amnesia instalado pero sin anuncio fresco también se ACTUALIZA.
func TestWSLFalsoActualizarSinAnuncio(t *testing.T) {
	w := nuevoWSLFalso(t)
	r, err := w.servicio().Instalar(context.Background(), "Debian") // sin Conocidos; «command -v amnesia» acierta
	if err != nil || !r.Actualizada {
		t.Fatalf("%+v %v", r, err)
	}
}

// Una distro con amnesia ya conocido se ACTUALIZA: mismo flujo, y el resultado lo dice.
func TestWSLFalsoActualizar(t *testing.T) {
	w := nuevoWSLFalso(t)
	s := w.servicio()
	s.Conocidos = func() []Conocido { return []Conocido{{Host: "debian", Distro: "Debian", Puerto: 9900}} }
	r, err := s.Instalar(context.Background(), "Debian")
	if err != nil || !r.Actualizada || r.Host != "debian" {
		t.Fatalf("%+v %v", r, err)
	}
}
