// Package distros lista las distros WSL de la máquina, las despierta e instala,
// actualiza o reinicia amnesia en una (binario, config y arranque). Solo el
// daemon orquestador lo usa: el de Windows, que es quien tiene wsl.exe a mano, o
// el de una distro que haga de orquestador. Toda la salida a wsl.exe pasa por la
// interfaz Runner para poder probarlo con un falso.
package distros

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"github.com/antoniojosev/amnesia/internal/distros/incrustado"
	"github.com/antoniojosev/amnesia/internal/entornovar"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
)

// Distro es una distro WSL y, si el orquestador la conoce, su daemon amnesia.
type Distro struct {
	Nombre  string `json:"nombre"`
	Estado  string `json:"estado"` // Running, Stopped, …
	Version int    `json:"version"`
	Amnesia bool   `json:"amnesia"`
	Host    string `json:"host,omitempty"`
	Puerto  int    `json:"puerto,omitempty"`
}

// Conocido es un peer que el orquestador ya ve (de su anuncio).
type Conocido struct {
	Host, Distro string
	Puerto       int
}

// Runner ejecuta wsl.exe con args; stdin puede ser nil. Devuelve stdout (aun con error).
type Runner interface {
	Run(ctx context.Context, stdin io.Reader, args ...string) ([]byte, error)
}

// TiempoLimite de cada llamada a wsl.exe.
const TiempoLimite = 60 * time.Second

// WSL es el Runner real: llama a wsl.exe desde Windows o, desde una distro, por
// la interoperabilidad de WSL.
type WSL struct {
	// Bin es la ruta de wsl.exe; vacío = buscarlo (ver rutaWSL).
	Bin string
}

func (w WSL) Run(ctx context.Context, stdin io.Reader, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, TiempoLimite)
	defer cancel()
	bin := w.Bin
	if bin == "" {
		bin = rutaWSL(runtime.GOOS, exec.LookPath, os.Getenv)
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = dirDeTrabajoWSL(runtime.GOOS, existeDir)
	cmd.Stdin = stdin
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return out.Bytes(), fmt.Errorf("wsl.exe tardó más de %s", TiempoLimite)
		}
		return out.Bytes(), fmt.Errorf("%w: %s", err, strings.TrimSpace(decodificar(errb.Bytes())))
	}
	return out.Bytes(), nil
}

// rutaWSL es dónde está wsl.exe: el del PATH o, si el PATH no lo lleva (el de un
// unit de systemd no tiene rutas de Windows), System32.
func rutaWSL(goos string, buscar func(string) (string, error), env func(string) string) string {
	if p, err := buscar("wsl.exe"); err == nil {
		return p
	}
	if goos == "windows" {
		raiz := env("SystemRoot")
		if raiz == "" {
			raiz = `C:\Windows`
		}
		return raiz + `\System32\wsl.exe`
	}
	return "/mnt/c/Windows/System32/wsl.exe"
}

// dirDeTrabajoWSL es la carpeta desde la que se lanza wsl.exe: desde una ruta
// \\wsl$ se queja del directorio, así que en una distro se parte de /mnt/c; en
// Windows se hereda la del daemon. Fuera de WSL (Linux nativo, macOS) /mnt/c no
// existe y tampoco hay wsl.exe que lanzar: se hereda la del daemon y el error será
// el de wsl.exe ausente, no un chdir.
func dirDeTrabajoWSL(goos string, existe func(string) bool) string {
	if goos == "windows" || !existe("/mnt/c") {
		return ""
	}
	return "/mnt/c"
}

func existeDir(ruta string) bool {
	st, err := os.Stat(ruta)
	return err == nil && st.IsDir()
}

// decodificar convierte la salida de wsl.exe (UTF-16LE con BOM) a texto; si no
// parece UTF-16 la devuelve tal cual.
func decodificar(b []byte) string {
	if len(b) >= 2 && b[0] == 0xFF && b[1] == 0xFE {
		b = b[2:]
	} else if !bytes.Contains(b, []byte{0}) {
		return string(b)
	}
	u := make([]uint16, 0, len(b)/2)
	for i := 0; i+1 < len(b); i += 2 {
		u = append(u, binary.LittleEndian.Uint16(b[i:]))
	}
	return string(utf16.Decode(u))
}

// ParsearLista interpreta la salida de `wsl.exe -l -v`. Excluye docker-desktop*.
func ParsearLista(salida []byte) []Distro {
	var out []Distro
	for i, l := range strings.Split(decodificar(salida), "\n") {
		f := strings.Fields(strings.ReplaceAll(l, "\r", ""))
		if len(f) > 0 && f[0] == "*" {
			f = f[1:]
		}
		if i == 0 && len(f) > 0 && strings.EqualFold(f[0], "NAME") || len(f) < 3 {
			continue
		}
		v, err := strconv.Atoi(f[len(f)-1])
		if err != nil || esDocker(f[0]) {
			continue
		}
		out = append(out, Distro{Nombre: f[0], Estado: f[1], Version: v})
	}
	return out
}

func esDocker(n string) bool { return strings.HasPrefix(strings.ToLower(n), "docker-desktop") }

// Servicio son los casos de uso Listar, Despertar, Instalar y Reiniciar.
type Servicio struct {
	Runner    Runner
	Conocidos func() []Conocido
	Persona   string
	// Propia es la distro en la que corre este daemon (WSL_DISTRO_NAME; vacía en
	// Windows): no se instala ni se reinicia desde sí misma, porque reiniciar su
	// daemon cortaría la petición y las sesiones que la atienden.
	Propia string
	// Binario abre el ejecutable de amnesia para Linux de la arquitectura pedida
	// (amd64 o arm64; vacía si no se pudo saber). Por defecto, el propio en Linux o
	// uno de DirsBinario (ver BuscarBinarioLinux).
	Binario func(arch string) (io.ReadCloser, error)
	// DirsBinario son las carpetas donde buscar amnesia-linux-<arch> cuando el
	// daemon no es un binario de Linux (el de Windows): junto a amnesia.exe y en el
	// home de amnesia.
	DirsBinario []string
	// PuertoLibre dice si nadie escucha en 127.0.0.1:p (por defecto, un Listen de prueba).
	PuertoLibre func(p int) bool
	// Dialogo abre el selector de carpetas de Windows dentro de una distro (ver
	// ElegirCarpeta). nil = sin diálogo nativo.
	Dialogo Dialogo
	// Vincular guarda en el orquestador el código de vínculo que da el daemon de la
	// distro recién instalada (`amnesia link create`): sin vínculo, el orquestador
	// no puede hablarle (la API pide credencial). NombreOrq es con qué nombre se le
	// da. nil = no se vincula.
	Vincular  func(ctx context.Context, codigo string) error
	NombreOrq string
	// EsperaVinculo es cuánto esperar entre intentos mientras arranca el daemon de
	// la distro (por defecto 750 ms; 20 intentos).
	EsperaVinculo time.Duration
}

// ErrDistro es un error que el cliente debe ver (distro inválida, etc.).
var ErrDistro = errors.New("distro no válida")

// ErrBinario: no hay un binario de amnesia para Linux que copiar a la distro.
var ErrBinario = errors.New("falta el binario de amnesia para Linux")

// Listar devuelve las distros marcando las que ya tienen amnesia.
func (s *Servicio) Listar(ctx context.Context) ([]Distro, error) {
	salida, err := s.Runner.Run(ctx, nil, "-l", "-v")
	if err != nil && len(salida) == 0 {
		return nil, fmt.Errorf("listando distros con wsl.exe: %w", err)
	}
	ds := ParsearLista(salida)
	cs := s.conocidos()
	for i := range ds {
		for _, c := range cs {
			if strings.EqualFold(c.Distro, ds[i].Nombre) {
				ds[i].Amnesia, ds[i].Host, ds[i].Puerto = true, c.Host, c.Puerto
				break
			}
		}
	}
	return ds, nil
}

func (s *Servicio) conocidos() []Conocido {
	if s.Conocidos == nil {
		return nil
	}
	return s.Conocidos()
}

// Resultado de Instalar.
type Resultado struct {
	Host   string `json:"host"`
	Puerto int    `json:"puerto"`
	// Actualizada: la distro ya tenía amnesia y se le puso el binario nuevo.
	Actualizada bool `json:"actualizada"`
	// Vinculo dice por qué no se pudo vincular el daemon de la distro con el
	// orquestador (vacío = vinculado, o sin vincular porque no se pidió).
	Vinculo string `json:"vinculo,omitempty"`
}

// Los scripts de las distros no llevan comillas dobles: Windows arma la línea de
// comandos de wsl.exe y cada comilla de más es un escape que perder. ~ y $HOME
// sin comillas valen porque son rutas de usuario sin espacios.
const (
	scriptBinario = `mkdir -p ~/.local/bin && cat > ~/.local/bin/amnesia.new && chmod +x ~/.local/bin/amnesia.new && mv ~/.local/bin/amnesia.new ~/.local/bin/amnesia`
	scriptLeerCfg = `cat ~/.amnesia/config.yaml 2>/dev/null; true`
	scriptEscrCfg = `mkdir -p ~/.amnesia && { [ -e ~/.amnesia/config.yaml ] || cat > ~/.amnesia/config.yaml; }`
	prefijoPath   = `PATH=$HOME/.local/bin:$PATH; export PATH; `
	// amnesia instalado en la distro (en el PATH o en ~/.local/bin).
	scriptHayAmnesia = prefijoPath + `command -v amnesia`
	// Un unit previo que difiere se respeta (setup no lo pisa) y se activa igual.
	// Se REINICIA en vez de «enable --now»: este último no hace nada con un daemon
	// ya activo y se quedaría con el binario viejo en memoria, que es justo lo que
	// una actualización quiere cambiar; restart arranca el daemon si estaba parado.
	// Si falla, el error sube en vez de quedar un daemon que nunca arranca.
	scriptSystemd = prefijoPath + `{ amnesia setup systemd || [ -e ~/.config/systemd/user/amnesia.service ]; } && systemctl --user daemon-reload && systemctl --user enable amnesia.service && systemctl --user restart amnesia.service; rc=$?; loginctl enable-linger $USER >/dev/null 2>&1; exit $rc`
	// Sin systemd: se para el daemon que hubiera (el binario viejo, que `amnesia serve`
	// no desplaza porque ya hay uno) y se lanza el nuevo. El corchete evita que el
	// patrón coincida con el propio sh -c que lo lleva escrito; solo coincide el
	// proceso `amnesia serve` (por su ruta o sin ella), no los `amnesia hook …` ni
	// otro que lo nombre en un argumento.
	scriptSetsid = prefijoPath + `pkill -f '(^|/)[a]mnesia serve( |$)' >/dev/null 2>&1; for i in 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15 16 17 18 19 20; do pgrep -f '(^|/)[a]mnesia serve( |$)' >/dev/null 2>&1 || break; sleep 0.5; done; setsid -f amnesia serve >/dev/null 2>&1 < /dev/null`
)

// Despertar arranca la distro (`wsl.exe -d <distro> --exec true`). Con systemd y
// linger en la distro, su daemon arranca solo. Falla con ErrDistro si no existe.
func (s *Servicio) Despertar(ctx context.Context, nombre string) error {
	if _, err := s.buscar(ctx, nombre); err != nil {
		return err
	}
	return s.despertar(ctx, nombre)
}

func (s *Servicio) despertar(ctx context.Context, nombre string) error {
	if _, err := s.Runner.Run(ctx, nil, "-d", nombre, "--exec", "true"); err != nil {
		return fmt.Errorf("despertando %s: %w", nombre, err)
	}
	return nil
}

// buscar da la distro por su nombre exacto. Es lo que impide pasar a wsl.exe un
// nombre que no sea de una distro (una opción, por ejemplo).
func (s *Servicio) buscar(ctx context.Context, nombre string) (Distro, error) {
	if nombre == "" || esDocker(nombre) {
		return Distro{}, fmt.Errorf("%w: %q", ErrDistro, nombre)
	}
	ds, err := s.Listar(ctx)
	if err != nil {
		return Distro{}, err
	}
	for _, d := range ds {
		if d.Nombre == nombre {
			if s.Propia != "" && strings.EqualFold(nombre, s.Propia) {
				return Distro{}, fmt.Errorf("%w: %q es la distro en la que corre este daemon", ErrDistro, nombre)
			}
			return d, nil
		}
	}
	return Distro{}, fmt.Errorf("%w: %q no existe en WSL", ErrDistro, nombre)
}

// Instalar despierta la distro, copia el binario (el de su arquitectura), escribe
// la config si falta y (re)inicia el daemon. Es idempotente: reinstalar actualiza
// el binario y conserva la config. El daemon que ya corría se reinicia, así que
// una actualización corta las sesiones vivas de esa distro. Todo lo que puede
// rechazarse (arquitectura sin binario, falta de binario, un puerto de la config
// que choca con otro host) se comprueba antes de tocar el binario de la distro.
func (s *Servicio) Instalar(ctx context.Context, nombre string) (Resultado, error) {
	d, err := s.buscar(ctx, nombre)
	if err != nil {
		return Resultado{}, err
	}
	if err := s.despertar(ctx, nombre); err != nil {
		return Resultado{}, err
	}
	// Una distro con amnesia pero dormida o sin anuncio fresco no está entre los
	// Conocidos: se mira en la propia distro, antes de que la copia lo cree.
	actualizada := d.Amnesia || s.hayAmnesia(ctx, nombre)
	arch, err := s.arquitectura(ctx, nombre)
	if err != nil {
		return Resultado{}, err
	}
	bin, err := s.abrirBinario(arch)
	if err != nil {
		return Resultado{}, fmt.Errorf("abriendo el binario de amnesia: %w", err)
	}
	defer bin.Close()
	res, cfgNueva, err := s.planConfig(ctx, nombre)
	if err != nil {
		return Resultado{}, err
	}
	if _, err := s.Runner.Run(ctx, bin, "-d", nombre, "--exec", "sh", "-c", scriptBinario); err != nil {
		return Resultado{}, fmt.Errorf("copiando el binario a %s: %w", nombre, err)
	}
	if cfgNueva != "" {
		if _, err := s.Runner.Run(ctx, strings.NewReader(cfgNueva), "-d", nombre, "--exec", "sh", "-c", scriptEscrCfg); err != nil {
			return Resultado{}, fmt.Errorf("escribiendo la config en %s: %w", nombre, err)
		}
	}
	if err := s.arrancar(ctx, nombre); err != nil {
		return Resultado{}, err
	}
	res.Actualizada = actualizada
	if s.Vincular != nil {
		if err := s.vincular(ctx, nombre); err != nil {
			res.Vinculo = err.Error()
		}
	}
	return res, nil
}

// scriptVincular da un vínculo al orquestador desde el daemon de la distro. El
// nombre va como $1 (sin comillas: ver arriba; está validado y no lleva espacios).
const scriptVincular = prefijoPath + `exec amnesia link create --scope control --replace --code-only --name $1`

// vincular pide al daemon de la distro (que acaba de arrancar) un código de
// vínculo y lo guarda en el orquestador. Reintenta mientras el daemon arranca.
func (s *Servicio) vincular(ctx context.Context, nombre string) error {
	espera := s.EsperaVinculo
	if espera <= 0 {
		espera = 750 * time.Millisecond
	}
	orq := s.NombreOrq
	if orq == "" {
		orq = "orquestador"
	}
	var ultimo error
	for i := 0; i < 20; i++ {
		out, err := s.Runner.Run(ctx, nil, "-d", nombre, "--exec", "sh", "-c", scriptVincular, "sh", orq)
		if err == nil {
			codigo := ""
			for _, l := range strings.Split(decodificar(out), "\n") {
				if l = strings.TrimSpace(l); strings.HasPrefix(l, "amnesia-link-v1.") {
					codigo = l
				}
			}
			if codigo == "" {
				return fmt.Errorf("el daemon de %s no devolvió un código de vínculo", nombre)
			}
			return s.Vincular(ctx, codigo)
		}
		ultimo = err
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(espera):
		}
	}
	return fmt.Errorf("no se pudo vincular %s (¿su daemon no arrancó?): %w; hazlo a mano con «amnesia link create» allí", nombre, ultimo)
}

// hayAmnesia dice si la distro ya tiene el ejecutable de amnesia instalado.
func (s *Servicio) hayAmnesia(ctx context.Context, nombre string) bool {
	_, err := s.Runner.Run(ctx, nil, "-d", nombre, "--exec", "sh", "-c", scriptHayAmnesia)
	return err == nil
}

// Reiniciar reinicia el daemon de amnesia de la distro (la despierta antes). Corta
// las sesiones vivas de esa distro. Falla con ErrDistro si amnesia no está
// instalado en ella.
func (s *Servicio) Reiniciar(ctx context.Context, nombre string) error {
	if _, err := s.buscar(ctx, nombre); err != nil {
		return err
	}
	if err := s.despertar(ctx, nombre); err != nil {
		return err
	}
	if !s.hayAmnesia(ctx, nombre) {
		return fmt.Errorf("%w: amnesia no está instalado en %s", ErrDistro, nombre)
	}
	return s.arrancar(ctx, nombre)
}

// arrancar deja corriendo el daemon con el binario que hay en disco: reinicia el
// servicio de systemd o, sin systemd, relanza `amnesia serve`.
func (s *Servicio) arrancar(ctx context.Context, nombre string) error {
	if s.haySystemd(ctx, nombre) {
		if _, err := s.Runner.Run(ctx, nil, "-d", nombre, "--exec", "bash", "-lc", scriptSystemd); err != nil {
			return fmt.Errorf("reiniciando el servicio systemd en %s: %w", nombre, err)
		}
		return nil
	}
	if _, err := s.Runner.Run(ctx, nil, "-d", nombre, "--exec", "sh", "-c", scriptSetsid); err != nil {
		return fmt.Errorf("arrancando amnesia en %s: %w", nombre, err)
	}
	return nil
}

// arquitectura es la de la distro en términos de Go: amd64 o arm64. Si `uname -m`
// falla es un error (no se adivina: copiar el binario de otra arquitectura deja una
// distro con un amnesia que no arranca); si contesta vacío ("") se trata como la
// de este daemon.
func (s *Servicio) arquitectura(ctx context.Context, nombre string) (string, error) {
	out, err := s.Runner.Run(ctx, nil, "-d", nombre, "--exec", "uname", "-m")
	if err != nil {
		return "", fmt.Errorf("preguntando la arquitectura de %s: %w", nombre, err)
	}
	return ArquitecturaLinux(decodificar(out))
}

// ArquitecturaLinux traduce la salida de `uname -m` a GOARCH. Vacía = desconocida;
// una arquitectura que amnesia no compila es un ErrDistro.
func ArquitecturaLinux(unameM string) (string, error) {
	switch m := strings.TrimSpace(unameM); m {
	case "":
		return "", nil
	case "x86_64", "amd64":
		return "amd64", nil
	case "aarch64", "arm64":
		return "arm64", nil
	default:
		return "", fmt.Errorf("%w: la arquitectura %q no tiene binario de amnesia", ErrDistro, m)
	}
}

func (s *Servicio) abrirBinario(arch string) (io.ReadCloser, error) {
	if s.Binario != nil {
		return s.Binario(arch)
	}
	return abrirBinarioPorDefecto(arch, runtime.GOOS, runtime.GOARCH, os.Executable, s.DirsBinario, os.Getenv, incrustado.Abrir)
}

// EnvBinarioLinux es la variable con la ruta de un binario de amnesia para Linux
// a usar en lugar de buscarlo.
const EnvBinarioLinux = "AMNESIA_LINUX_BINARY"

// envBinarioLinuxAntigua es el nombre en español de EnvBinarioLinux: se lee una
// versión más como respaldo.
const envBinarioLinuxAntigua = "AMNESIA_BINARIO_LINUX"

// abrirBinarioPorDefecto elige qué copiar a la distro: el indicado por
// AMNESIA_LINUX_BINARY; el propio ejecutable si este daemon es de Linux con la
// misma arquitectura; si no, amnesia-linux-<arch> en dirs y, en último lugar, el
// que el propio ejecutable lleve dentro (abrirIncrustado; nil = ninguno). Nunca
// copia un archivo que no sea un ELF de esa arquitectura (el amnesia.exe de
// Windows no sirve).
func abrirBinarioPorDefecto(arch, goos, goarch string, exe func() (string, error), dirs []string, env func(string) string, abrirIncrustado func(string) (io.ReadCloser, error)) (io.ReadCloser, error) {
	if p := entornovar.LeerCon(env, EnvBinarioLinux, envBinarioLinuxAntigua); p != "" {
		if !esELF(p, arch) {
			return nil, fmt.Errorf("%w: %s (de %s) no es un ejecutable de Linux%s", ErrBinario, p, EnvBinarioLinux, deArch(arch))
		}
		return os.Open(p)
	}
	if goos == "linux" && (arch == "" || arch == goarch) {
		p, err := exe()
		if err != nil {
			return nil, err
		}
		return os.Open(p)
	}
	arch = archPorDefecto(arch, goarch)
	p, err := BuscarBinarioLinux(arch, dirs)
	if err == nil {
		return os.Open(p)
	}
	if abrirIncrustado != nil {
		if r, errInc := abrirIncrustado(arch); errInc == nil {
			return r, nil
		} else if !errors.Is(errInc, incrustado.ErrNoIncrustado) {
			return nil, fmt.Errorf("%w: %v", ErrBinario, errInc)
		}
	}
	return nil, err
}

// archPorDefecto es arch o, si se desconoce, la del daemon (goarch) cuando amnesia
// la compila; si no, amd64. Un daemon de Windows ARM no copia un binario amd64 a
// una distro de la que no sabe nada.
func archPorDefecto(arch, goarch string) string {
	switch {
	case arch != "":
		return arch
	case goarch == "arm64":
		return "arm64"
	}
	return "amd64"
}

func deArch(arch string) string {
	if arch == "" {
		return ""
	}
	return " " + arch
}

// BuscarBinarioLinux halla amnesia-linux-<arch> en dirs (en ese orden) y devuelve
// su ruta. arch vacía = la de este daemon (ver archPorDefecto). Solo vale un ELF de
// esa arquitectura.
func BuscarBinarioLinux(arch string, dirs []string) (string, error) {
	arch = archPorDefecto(arch, runtime.GOARCH)
	nombre := "amnesia-linux-" + arch
	for _, d := range dirs {
		if d == "" {
			continue
		}
		if p := filepath.Join(d, nombre); esELF(p, arch) {
			return p, nil
		}
	}
	return "", fmt.Errorf("%w (%s): usa un amnesia.exe de `make dist-windows` (lo lleva dentro), ponlo como %s junto a amnesia.exe o en la carpeta de amnesia, o apunta %s a él", ErrBinario, arch, nombre, EnvBinarioLinux)
}

// esELF dice si ruta es un archivo ELF de 64 bits para la arquitectura (vacía =
// cualquiera de las dos que se compilan).
func esELF(ruta, arch string) bool {
	f, err := os.Open(ruta)
	if err != nil {
		return false
	}
	defer f.Close()
	var cab [20]byte
	if _, err := io.ReadFull(f, cab[:]); err != nil {
		return false
	}
	if string(cab[:4]) != "\x7fELF" || cab[4] != 2 { // 2 = 64 bits
		return false
	}
	switch m := binary.LittleEndian.Uint16(cab[18:20]); {
	case m == 0x3E && (arch == "" || arch == "amd64"):
		return true
	case m == 0xB7 && (arch == "" || arch == "arm64"):
		return true
	}
	return false
}

// planConfig lee la config de la distro y dice qué hay que escribir: nada ("") si
// ya tiene una o la nueva con un puerto libre. Falla con ErrDistro si la config que
// ya tiene escucha en el puerto de otro host (el orquestador, p. ej. el 9810 de un
// amnesia anterior): dos daemons no pueden compartirlo, y el orquestador mostraría
// los datos de uno con el nombre del otro.
func (s *Servicio) planConfig(ctx context.Context, nombre string) (Resultado, string, error) {
	actual, err := s.Runner.Run(ctx, nil, "-d", nombre, "--exec", "sh", "-c", scriptLeerCfg)
	if err != nil {
		return Resultado{}, "", fmt.Errorf("leyendo la config de %s: %w", nombre, err)
	}
	if h, p, ok := LeerConfig(actual); ok {
		if err := s.choquePuerto(nombre, h, p); err != nil {
			return Resultado{}, "", err
		}
		return Resultado{Host: h, Puerto: p}, "", nil
	}
	puerto, err := s.puertoLibre()
	if err != nil {
		return Resultado{}, "", err
	}
	host := strings.ToLower(nombre)
	return Resultado{Host: host, Puerto: puerto}, ConfigNueva(host, s.Persona, puerto), nil
}

// choquePuerto da un ErrDistro si otro host de los Conocidos (no la propia distro)
// usa el puerto en el que la config de la distro dice que escucha.
func (s *Servicio) choquePuerto(nombre, host string, puerto int) error {
	for _, c := range s.conocidos() {
		if c.Puerto != puerto || strings.EqualFold(c.Host, host) || strings.EqualFold(c.Distro, nombre) {
			continue
		}
		arreglo := "cambia «listen» en ~/.amnesia/config.yaml de la distro a otro puerto (y quita «orchestrator: true» si lo tiene) y vuelve a instalar"
		if libre, err := s.puertoLibre(); err == nil {
			arreglo = fmt.Sprintf("cambia «listen» en ~/.amnesia/config.yaml de la distro a 127.0.0.1:%d (y quita «orchestrator: true» si lo tiene) y vuelve a instalar", libre)
		}
		return fmt.Errorf("%w: la config de %s escucha en el puerto %d, que ya usa el host %q; %s", ErrDistro, nombre, puerto, c.Host, arreglo)
	}
	return nil
}

// ConfigNueva es el config.yaml de un daemon no orquestador.
func ConfigNueva(host, persona string, puerto int) string {
	return fmt.Sprintf("host: %s\nperson: %s\nlisten: 127.0.0.1:%d\npeers:\n  orchestrator: false\n", host, persona, puerto)
}

// LeerConfig extrae host y puerto de un config.yaml existente (ok=false si no hay).
func LeerConfig(b []byte) (host string, puerto int, ok bool) {
	for _, l := range strings.Split(string(b), "\n") {
		k, v, found := strings.Cut(strings.TrimSpace(l), ":")
		if !found {
			continue
		}
		v = strings.Trim(strings.TrimSpace(v), `"'`)
		switch k {
		case "host":
			host = v
		case "listen", "escuchar":
			if _, p, err := net.SplitHostPort(v); err == nil {
				puerto, _ = strconv.Atoi(p)
			}
		}
	}
	return host, puerto, host != "" && puerto > 0
}

func (s *Servicio) haySystemd(ctx context.Context, nombre string) bool {
	out, _ := s.Runner.Run(ctx, nil, "-d", nombre, "--exec", "bash", "-lc", "systemctl --user is-system-running")
	e := strings.TrimSpace(decodificar(out))
	return e == "running" || e == "degraded"
}

const primerPuerto = 9812

func (s *Servicio) puertoLibre() (int, error) {
	usados := map[int]bool{}
	for _, c := range s.conocidos() {
		usados[c.Puerto] = true
	}
	libre := s.PuertoLibre
	if libre == nil {
		libre = puertoLibreLocal
	}
	for p := primerPuerto; p < primerPuerto+200; p++ {
		if !usados[p] && libre(p) {
			return p, nil
		}
	}
	return 0, errors.New("no hay puertos libres desde 9812")
}

func puertoLibreLocal(p int) bool {
	l, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(p))
	if err != nil {
		return false
	}
	l.Close()
	return true
}
