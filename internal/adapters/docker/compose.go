package docker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Versión mínima de Compose: la que entiende las etiquetas !override y !reset
// de los archivos de fusión (2.24, enero de 2024), que es como amnesia reemplaza
// los puertos de un compose sin tocar el archivo del repo.
const (
	composeMinMayor = 2
	composeMinMenor = 24
)

// SinDocker es el error de «no hay Docker utilizable». Envuelve
// ErrNoDisponible y lleva el motivo en una frase para la persona.
type SinDocker struct{ Motivo string }

func (e *SinDocker) Error() string { return ErrNoDisponible.Error() + ": " + e.Motivo }

// Is hace que errors.Is(err, ErrNoDisponible) sea cierto.
func (e *SinDocker) Is(destino error) bool { return destino == ErrNoDisponible }

// Motivo devuelve la frase que explica por qué no hay Docker ("" si err no es
// de eso).
func Motivo(err error) string {
	var s *SinDocker
	if errors.As(err, &s) {
		return s.Motivo
	}
	return ""
}

// Orden identifica un proyecto de Compose: dónde están sus archivos, cómo se
// llama y adónde va lo que imprima. Lo que llega aquí ya fue validado por quien
// arma el entorno; el CLI vuelve a comprobar las formas antes de ejecutar.
type Orden struct {
	// Dir es la carpeta desde donde se ejecuta docker (la raíz del repo).
	Dir string
	// Proyecto es el nombre de proyecto (-p).
	Proyecto string
	// Archivos son rutas absolutas, en el orden en que se combinan (-f). Sin
	// archivos solo se identifica el proyecto por su nombre (basta para bajarlo).
	Archivos []string
	// Env son variables extra (CLAVE=valor) para la interpolación de Compose.
	// Pueden ser secretos: nunca se registran.
	Env []string
	// Salida recibe stdout y stderr del comando (nil = se descarta).
	Salida io.Writer
}

// PuertoPublicado es un puerto de un contenedor publicado en el host.
type PuertoPublicado struct {
	Host      int
	Interno   int
	Protocolo string
}

// ServicioEstado es el estado de un contenedor de un proyecto de Compose.
type ServicioEstado struct {
	Servicio   string
	Contenedor string
	// Estado es el de Docker: running, exited, restarting, created, dead…
	Estado string
	// Salud es healthy, unhealthy, starting o vacío si no hay healthcheck.
	Salud string
	// Salida es el código de salida (solo tiene sentido si terminó).
	Salida  int
	Puertos []PuertoPublicado
}

// Motor es lo que amnesia necesita de Docker Compose. Cada verbo es un método:
// no existe una puerta general que acepte argumentos arbitrarios.
type Motor interface {
	// Disponible comprueba que hay Docker y Compose utilizables. Si no, el
	// error es un *SinDocker con el motivo.
	Disponible(ctx context.Context) error
	// Up levanta el proyecto en segundo plano (`up -d`); servicios vacío = todos.
	Up(ctx context.Context, o Orden, servicios []string) error
	// Down baja el proyecto y borra sus contenedores y su red; con volumenes
	// borra también sus volúmenes con nombre.
	Down(ctx context.Context, o Orden, volumenes bool) error
	// PS lista los contenedores del proyecto, también los terminados.
	PS(ctx context.Context, o Orden) ([]ServicioEstado, error)
	// Exec corre un comando, sin intérprete, dentro del contenedor de un servicio.
	// Las variables de Orden.Env se pasan al comando por nombre (-e CLAVE), sin
	// poner su valor en los argumentos.
	Exec(ctx context.Context, o Orden, servicio string, cmd []string) error
	// Logs devuelve el final del log de todos los servicios desde una hora
	// (cero = sin límite de tiempo), con tope de líneas.
	Logs(ctx context.Context, o Orden, desde time.Time, maxLineas int) (string, error)
}

// ProyectoAmnesia es un proyecto de Compose que amnesia levantó, reconocido por
// las etiquetas amnesia.* que su override pone en cada servicio.
type ProyectoAmnesia struct {
	// Nombre es el proyecto de Compose (-p).
	Nombre string
	// Workspace y Tarjeta son los valores de amnesia.workspace y amnesia.tarjeta.
	Workspace, Tarjeta string
}

// Listador lo implementa un Motor que sabe listar los proyectos de Compose que
// amnesia levantó, incluso con todos sus contenedores detenidos. Es opcional:
// sin él no se pueden reconocer los proyectos huérfanos.
type Listador interface {
	ProyectosAmnesia(ctx context.Context) ([]ProyectoAmnesia, error)
}

// CLI implementa Motor con el comando `docker compose`. Respeta el contexto y
// el DOCKER_HOST del entorno, igual que lo haría la persona en su terminal.
type CLI struct {
	// Bin es el ejecutable (por defecto «docker» en el PATH).
	Bin string
	// EsperaSondeo acota las comprobaciones de Disponible (0 = 10 s).
	EsperaSondeo time.Duration
	// Imagen es la imagen con la que se copian los volúmenes (vacía o con una
	// forma no válida = ImagenCopia).
	Imagen string
}

var _ Motor = (*CLI)(nil)

func (c *CLI) bin() string {
	if c.Bin != "" {
		return c.Bin
	}
	return "docker"
}

var (
	proyectoRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,127}$`)
	servicioRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,99}$`)
	claveEnvRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
)

// maxSalidaLogs acota lo que se trae de `compose logs`.
const maxSalidaLogs = 512 << 10

// Disponible comprueba, en este orden: el comando docker, el daemon y la
// versión de Compose.
func (c *CLI) Disponible(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, c.espera())
	defer cancel()
	bin, err := exec.LookPath(c.bin())
	if err != nil {
		return &SinDocker{"no se encontró el comando docker en el PATH"}
	}
	if out, err := ejecutarCorto(ctx, bin, "version", "--format", "{{.Server.Version}}"); err != nil {
		return &SinDocker{"el daemon de Docker no responde" + sufijo(out)}
	}
	return comprobarCompose(ctx, bin)
}

// ComposeDisponible comprueba solo el comando docker y su Compose, sin hablar
// con el daemon (basta para leer y validar la configuración de un proyecto).
func (c *CLI) ComposeDisponible(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, c.espera())
	defer cancel()
	bin, err := exec.LookPath(c.bin())
	if err != nil {
		return &SinDocker{"no se encontró el comando docker en el PATH"}
	}
	return comprobarCompose(ctx, bin)
}

func (c *CLI) espera() time.Duration {
	if c.EsperaSondeo > 0 {
		return c.EsperaSondeo
	}
	return 10 * time.Second
}

func comprobarCompose(ctx context.Context, bin string) error {
	out, err := ejecutarCorto(ctx, bin, "compose", "version", "--short")
	if err != nil {
		return &SinDocker{"docker compose no está instalado" + sufijo(out)}
	}
	if mayor, menor, ok := versionCompose(out); ok && (mayor < composeMinMayor || (mayor == composeMinMayor && menor < composeMinMenor)) {
		return &SinDocker{fmt.Sprintf("docker compose %d.%d es anterior a %d.%d, que amnesia necesita para remapear puertos sin tocar el repo",
			mayor, menor, composeMinMayor, composeMinMenor)}
	}
	return nil
}

// sufijo da la primera línea de la salida de un comando fallido, acotada, para
// el motivo («: permission denied…»); vacío si no hay.
func sufijo(out string) string {
	l, _, _ := strings.Cut(strings.TrimSpace(out), "\n")
	l = strings.TrimSpace(l)
	if l == "" {
		return ""
	}
	if r := []rune(l); len(r) > 200 {
		l = string(r[:200]) + "…"
	}
	return ": " + l
}

// ejecutarCorto corre un comando de sondeo y devuelve su salida combinada.
func ejecutarCorto(ctx context.Context, bin string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, bin, args...)
	var b bytes.Buffer
	cmd.Stdout, cmd.Stderr = &b, &b
	cmd.WaitDelay = time.Second
	err := cmd.Run()
	return b.String(), err
}

var versionRe = regexp.MustCompile(`^v?(\d+)\.(\d+)`)

// versionCompose lee «v2.29.1», «2.24.0-desktop.1» o «5.0.2». ok=false si no es
// una versión reconocible (una compilación de desarrollo, por ejemplo): en ese
// caso no se bloquea nada.
func versionCompose(s string) (mayor, menor int, ok bool) {
	m := versionRe.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return 0, 0, false
	}
	mayor, _ = strconv.Atoi(m[1])
	menor, _ = strconv.Atoi(m[2])
	return mayor, menor, true
}

// base arma `docker compose -p P -f A -f B --progress plain`.
func (o Orden) base() ([]string, error) {
	if !proyectoRe.MatchString(o.Proyecto) {
		return nil, fmt.Errorf("docker compose: nombre de proyecto inválido")
	}
	args := []string{"compose", "-p", o.Proyecto}
	for _, a := range o.Archivos {
		if !filepath.IsAbs(a) || strings.ContainsRune(a, 0) {
			return nil, fmt.Errorf("docker compose: los archivos deben ser rutas absolutas")
		}
		args = append(args, "-f", a)
	}
	return append(args, "--progress", "plain"), nil
}

func nombresValidos(servicios []string) error {
	for _, s := range servicios {
		if !servicioRe.MatchString(s) {
			return fmt.Errorf("docker compose: nombre de servicio inválido")
		}
	}
	return nil
}

func (c *CLI) Up(ctx context.Context, o Orden, servicios []string) error {
	base, err := o.base()
	if err != nil {
		return err
	}
	if err := nombresValidos(servicios); err != nil {
		return err
	}
	args := append(base, "up", "-d")
	args = append(args, servicios...)
	return c.verbo(ctx, o, "up", args, o.Salida)
}

func (c *CLI) Down(ctx context.Context, o Orden, volumenes bool) error {
	base, err := o.base()
	if err != nil {
		return err
	}
	args := append(base, "down")
	if volumenes {
		args = append(args, "--volumes")
	}
	return c.verbo(ctx, o, "down", args, o.Salida)
}

func (c *CLI) Exec(ctx context.Context, o Orden, servicio string, cmd []string) error {
	base, err := o.base()
	if err != nil {
		return err
	}
	if err := nombresValidos([]string{servicio}); err != nil {
		return err
	}
	if len(cmd) == 0 || cmd[0] == "" || strings.HasPrefix(cmd[0], "-") {
		return fmt.Errorf("docker compose exec: comando inválido")
	}
	args := append(base, "exec", "-T")
	// Las variables de Orden.Env llegan al comando como «-e CLAVE» (sin valor):
	// docker toma el valor del entorno de su propio proceso, que ya lo lleva, así
	// que un secreto no aparece en los argumentos (visibles en la lista de procesos).
	for _, e := range o.Env {
		clave, _, _ := strings.Cut(e, "=")
		if claveEnvRe.MatchString(clave) {
			args = append(args, "-e", clave)
		}
	}
	args = append(args, servicio)
	args = append(args, cmd...)
	return c.verbo(ctx, o, "exec", args, o.Salida)
}

func (c *CLI) PS(ctx context.Context, o Orden) ([]ServicioEstado, error) {
	base, err := o.base()
	if err != nil {
		return nil, err
	}
	var b bytes.Buffer
	if err := c.verbo(ctx, o, "ps", append(base, "ps", "-a", "--format", "json"), &limitado{w: &b, max: 4 << 20}); err != nil {
		return nil, err
	}
	return parsearPS(b.Bytes())
}

func (c *CLI) Logs(ctx context.Context, o Orden, desde time.Time, maxLineas int) (string, error) {
	base, err := o.base()
	if err != nil {
		return "", err
	}
	args := append(base, "logs", "--no-color")
	if maxLineas > 0 {
		args = append(args, "--tail", strconv.Itoa(maxLineas))
	}
	if !desde.IsZero() {
		args = append(args, "--since", desde.UTC().Format(time.RFC3339))
	}
	var b bytes.Buffer
	if err := c.verbo(ctx, o, "logs", args, &limitado{w: &b, max: maxSalidaLogs}); err != nil {
		return "", err
	}
	return b.String(), nil
}

// verbo ejecuta y, si falla, nombra el verbo (nunca el contenido de los argumentos).
func (c *CLI) verbo(ctx context.Context, o Orden, verbo string, args []string, salida io.Writer) error {
	cmd := exec.CommandContext(ctx, c.bin(), args...)
	cmd.Dir = o.Dir
	if o.Dir != "" {
		if fi, err := os.Stat(o.Dir); err != nil || !fi.IsDir() {
			return fmt.Errorf("docker compose %s: la carpeta de trabajo no existe", verbo)
		}
	}
	if len(o.Env) > 0 {
		cmd.Env = append(os.Environ(), o.Env...)
	}
	if salida != nil {
		cmd.Stdout = salida
		if _, mismo := salida.(*limitado); !mismo {
			cmd.Stderr = salida
		}
	}
	cmd.WaitDelay = 2 * time.Second
	err := cmd.Run()
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		// El error no lleva la salida: puede traer valores de variables. Está en
		// el log, que es donde se mira.
		return fmt.Errorf("docker compose %s terminó con código %d", verbo, ee.ExitCode())
	}
	return fmt.Errorf("docker compose %s: %w", verbo, err)
}

// limitado escribe hasta max bytes y descarta el resto sin fallar.
type limitado struct {
	w   io.Writer
	max int
	n   int
}

func (l *limitado) Write(p []byte) (int, error) {
	if resto := l.max - l.n; resto > 0 {
		q := p
		if len(q) > resto {
			q = q[:resto]
		}
		n, err := l.w.Write(q)
		l.n += n
		if err != nil {
			return n, err
		}
	}
	return len(p), nil
}

// psJSON es una fila de `docker compose ps --format json`.
type psJSON struct {
	Name       string `json:"Name"`
	Service    string `json:"Service"`
	State      string `json:"State"`
	Health     string `json:"Health"`
	ExitCode   int    `json:"ExitCode"`
	Publishers []struct {
		TargetPort    int    `json:"TargetPort"`
		PublishedPort int    `json:"PublishedPort"`
		Protocol      string `json:"Protocol"`
	} `json:"Publishers"`
}

// parsearPS lee la salida de `compose ps --format json`: según la versión es
// una lista JSON o un objeto por línea.
func parsearPS(b []byte) ([]ServicioEstado, error) {
	b = bytes.TrimSpace(b)
	if len(b) == 0 {
		return nil, nil
	}
	var filas []psJSON
	if b[0] == '[' {
		if err := json.Unmarshal(b, &filas); err != nil {
			return nil, fmt.Errorf("docker compose ps: respuesta inválida")
		}
	} else {
		dec := json.NewDecoder(bytes.NewReader(b))
		for dec.More() {
			var f psJSON
			if err := dec.Decode(&f); err != nil {
				return nil, fmt.Errorf("docker compose ps: respuesta inválida")
			}
			filas = append(filas, f)
		}
	}
	out := make([]ServicioEstado, 0, len(filas))
	for _, f := range filas {
		s := ServicioEstado{Servicio: f.Service, Contenedor: f.Name, Estado: f.State, Salud: f.Health, Salida: f.ExitCode}
		for _, p := range f.Publishers {
			if p.PublishedPort > 0 {
				s.Puertos = append(s.Puertos, PuertoPublicado{Host: p.PublishedPort, Interno: p.TargetPort, Protocolo: p.Protocol})
			}
		}
		out = append(out, s)
	}
	return out, nil
}

var _ Listador = (*CLI)(nil)

// ProyectosAmnesia lista los proyectos de Compose con contenedores (también
// detenidos) etiquetados por amnesia. Solo devuelve nombres que son un proyecto
// válido: lo demás no se podría bajar después.
func (c *CLI) ProyectosAmnesia(ctx context.Context) ([]ProyectoAmnesia, error) {
	const formato = `{{.Label "com.docker.compose.project"}}|{{.Label "amnesia.workspace"}}|{{.Label "amnesia.tarjeta"}}`
	var b bytes.Buffer
	cmd := exec.CommandContext(ctx, c.bin(), "ps", "-a", "--filter", "label=amnesia.tarjeta", "--format", formato)
	cmd.Stdout = &limitado{w: &b, max: 4 << 20}
	cmd.WaitDelay = 2 * time.Second
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("docker ps: %w", err)
	}
	return parsearProyectos(b.String()), nil
}

// parsearProyectos lee las líneas «proyecto|workspace|tarjeta», sin repetir
// proyectos y saltando las que no tienen la forma o nombran un proyecto inválido.
func parsearProyectos(s string) []ProyectoAmnesia {
	vistos := map[string]bool{}
	var out []ProyectoAmnesia
	for _, l := range strings.Split(s, "\n") {
		campos := strings.Split(strings.TrimRight(l, "\r"), "|")
		if len(campos) != 3 || !proyectoRe.MatchString(campos[0]) || campos[1] == "" || campos[2] == "" || vistos[campos[0]] {
			continue
		}
		vistos[campos[0]] = true
		out = append(out, ProyectoAmnesia{Nombre: campos[0], Workspace: campos[1], Tarjeta: campos[2]})
	}
	return out
}
