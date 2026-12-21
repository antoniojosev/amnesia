// Package dialogo abre el selector de carpetas nativo de Windows desde un daemon
// que corre dentro de una distro WSL: el navegador no expone rutas absolutas.
package dialogo

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/antoniojosev/amnesia/internal/workspace"
)

// Timeout es lo máximo que puede esperar un diálogo abierto.
const Timeout = 10 * time.Minute

const powershellSystem32 = "/mnt/c/Windows/System32/WindowsPowerShell/v1.0/powershell.exe"

var (
	// ErrSinDialogo: no hay WSL o falla la interop; la UI cae al explorador propio.
	ErrSinDialogo = errors.New("no hay diálogo nativo disponible")
	// ErrOcupado: ya hay un diálogo abierto en este daemon.
	ErrOcupado = errors.New("ya hay un diálogo abierto")
	// ErrRuta: la carpeta elegida no sirve como raíz (mensaje apto para el usuario).
	ErrRuta = errors.New("ruta inválida")
	// ErrTiempo: el diálogo superó el Timeout y se mató.
	ErrTiempo = errors.New("el diálogo tardó demasiado y se cerró")
)

// Ejecutor corre un script PowerShell y devuelve su stdout.
type Ejecutor interface {
	Ejecutar(ctx context.Context, script string) (string, error)
}

// Powershell es el Ejecutor real: powershell.exe vía interop de WSL.
type Powershell struct{}

func (Powershell) Ejecutar(ctx context.Context, script string) (string, error) {
	exe, err := exec.LookPath("powershell.exe")
	if err != nil {
		if _, e := os.Stat(powershellSystem32); e != nil {
			return "", fmt.Errorf("%w: no se encuentra powershell.exe", ErrSinDialogo)
		}
		exe = powershellSystem32
	}
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "-NoProfile", "-NonInteractive", "-STA", "-ExecutionPolicy", "Bypass", "-EncodedCommand", Codificar(script))
	if st, err := os.Stat("/mnt/c"); err == nil && st.IsDir() {
		cmd.Dir = "/mnt/c" // evita el aviso de UNC como directorio actual
	}
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return "", ErrTiempo
		}
		return "", fmt.Errorf("%w: %v: %s", ErrSinDialogo, err, strings.TrimSpace(errb.String()))
	}
	return out.String(), nil
}

// Servicio abre el diálogo, de a uno por daemon, y devuelve rutas dentro del home:
// de Linux si el daemon corre en una distro WSL, de Windows si es el daemon nativo.
type Servicio struct {
	Ejecutor Ejecutor
	Distro   string // WSL_DISTRO_NAME de este daemon; vacío = no es WSL
	Home     string
	// Nativo: el daemon corre en Windows; el diálogo abre y devuelve rutas de Windows.
	Nativo bool

	mu sync.Mutex
}

// Nuevo arma el servicio real para esta distro.
func Nuevo(home string) *Servicio {
	return &Servicio{Ejecutor: Powershell{}, Distro: os.Getenv("WSL_DISTRO_NAME"), Home: home, Nativo: runtime.GOOS == "windows"}
}

// ElegirUNC abre el diálogo en inicial (ruta de Windows, p. ej. una UNC de una
// distro) y devuelve la ruta elegida sin traducir. Sirve al orquestador de
// Windows para elegir carpetas dentro de una distro que aún no tiene amnesia.
func (s *Servicio) ElegirUNC(ctx context.Context, inicial string) (elegida string, cancelado bool, err error) {
	if s.Ejecutor == nil {
		return "", false, ErrSinDialogo
	}
	if !s.mu.TryLock() {
		return "", false, ErrOcupado
	}
	defer s.mu.Unlock()
	return s.abrir(ctx, inicial)
}

// abrir ejecuta el diálogo y devuelve la carpeta elegida ("" y cancelado si se cerró).
func (s *Servicio) abrir(ctx context.Context, inicial string) (string, bool, error) {
	salida, err := s.Ejecutor.Ejecutar(ctx, Script(inicial, false))
	if err != nil {
		if errors.Is(err, ErrSinDialogo) || errors.Is(err, ErrTiempo) {
			return "", false, err
		}
		return "", false, fmt.Errorf("%w: %v", ErrSinDialogo, err)
	}
	elegida := strings.TrimSpace(strings.TrimPrefix(salida, "\ufeff"))
	if elegida == "" {
		return "", true, nil
	}
	return elegida, false, nil
}

// Elegir devuelve la ruta Linux elegida; cancelado si el usuario cerró el diálogo.
func (s *Servicio) Elegir(ctx context.Context, inicial string) (ruta string, cancelado bool, err error) {
	if (s.Distro == "" && !s.Nativo) || s.Ejecutor == nil {
		return "", false, fmt.Errorf("%w: el daemon no corre en WSL", ErrSinDialogo)
	}
	if !s.mu.TryLock() {
		return "", false, ErrOcupado
	}
	defer s.mu.Unlock()

	if s.Nativo {
		elegida, cancelado, err := s.abrir(ctx, s.carpetaInicial(inicial))
		if err != nil || cancelado {
			return "", cancelado, err
		}
		if _, err := workspace.RaizSegura(elegida, s.Home); err != nil {
			return "", false, fmt.Errorf("%w: %v", ErrRuta, err)
		}
		return filepath.Clean(elegida), false, nil
	}
	elegida, cancelado, err := s.abrir(ctx, UNC(s.Distro, s.carpetaInicial(inicial)))
	if err != nil || cancelado {
		return "", cancelado, err
	}
	linux, err := ALinux(elegida, s.Distro)
	if err != nil {
		return "", false, err
	}
	if _, err := workspace.RaizSegura(linux, s.Home); err != nil {
		return "", false, fmt.Errorf("%w: %v", ErrRuta, err)
	}
	return linux, false, nil
}

// carpetaInicial es la carpeta donde abre el diálogo: la inicial si existe dentro
// del home (o su ancestro existente más cercano), si no el home.
func (s *Servicio) carpetaInicial(inicial string) string {
	if !filepath.IsAbs(inicial) {
		return s.Home
	}
	p := filepath.Clean(inicial)
	for p != "." {
		if st, err := os.Stat(p); err == nil && st.IsDir() {
			if _, err := workspace.RaizSegura(p, s.Home); err == nil {
				return p
			}
			break
		}
		padre := filepath.Dir(p)
		if padre == p { // la raíz del disco («/» o «C:\»)
			break
		}
		p = padre
	}
	return s.Home
}

// UNC convierte una ruta Linux a \\wsl.localhost\<distro>\...
func UNC(distro, ruta string) string {
	return `\\wsl.localhost\` + distro + strings.ReplaceAll(filepath.Clean(ruta), "/", `\`)
}

// ALinux convierte \\wsl.localhost\<distro>\... o \\wsl$\<distro>\... a ruta Linux,
// solo si la distro es la de este daemon. Cualquier otra cosa es ErrRuta.
func ALinux(elegida, distro string) (string, error) {
	var resto string
	l := strings.ToLower(elegida)
	switch {
	case strings.HasPrefix(l, `\\wsl.localhost\`):
		resto = elegida[len(`\\wsl.localhost\`):]
	case strings.HasPrefix(l, `\\wsl$\`):
		resto = elegida[len(`\\wsl$\`):]
	default:
		return "", fmt.Errorf("%w: Elegiste una carpeta de Windows (%s); la raíz debe estar en tu home de %s", ErrRuta, elegida, distro)
	}
	partes := strings.Split(strings.Trim(resto, `\`), `\`)
	if !strings.EqualFold(partes[0], distro) {
		return "", fmt.Errorf("%w: Elegiste una carpeta de otra distro (%s); la raíz debe estar en tu home de %s", ErrRuta, partes[0], distro)
	}
	return "/" + strings.Join(partes[1:], "/"), nil
}
