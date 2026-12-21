package docker

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/antoniojosev/amnesia/internal/domain"
)

// Atrapa-correos (E3.5): un contenedor de Mailpit por entorno que recibe el
// correo que la app del entorno envía por SMTP y lo guarda para mirarlo, sin
// entregárselo a nadie.
//
// Qué hace que nadie real lo reciba:
//   - Mailpit solo guarda lo que le llega; no reenvía a ningún servidor (amnesia
//     no le da configuración de relay) y su puerto SMTP solo se publica en
//     127.0.0.1, así que nada de fuera del equipo puede usarlo ni la app puede
//     «entregar» el correo a otro sitio por accidente.
//   - Los puertos del host los elige Docker (publicados solo en loopback): dos
//     entornos nunca chocan y no hay nada que reservar ni que soltar.
//
// El contenedor no lleva la etiqueta amnesia.tarjeta (la de los contenedores
// del entorno): si la llevara, el descubrimiento lo contaría como un miembro
// del entorno y su interfaz web pasaría por «la app». Lleva etiquetas propias.
//
// La interfaz web y la API de Mailpit, aunque solo se publican en loopback, se
// alcanzan desde el navegador de la persona (una página web puede apuntar un
// nombre de dominio suyo a 127.0.0.1 y leer la bandeja: DNS rebinding; Mailpit no
// valida el Host). Por eso arranca con autenticación de UI y API (MP_UI_AUTH) con
// una contraseña aleatoria que solo conoce el daemon: la bandeja de amnesia, que
// va detrás de `proteger`, es la única entrada. La contraseña viaja al contenedor
// por el entorno del proceso docker (no por la línea de comandos, que otros
// usuarios del equipo pueden ver) y el daemon la recupera de `docker inspect` al
// readoptar el contenedor. Nunca se registra.
//
// Cada verbo es un método con argumentos fijos: lo único que viene de fuera es
// el nombre del contenedor, la imagen y dos etiquetas, y los tres se validan
// antes de ir a la línea de comandos. Ninguna salida de estos comandos se
// registra.

// ImagenCorreo es la imagen de Mailpit por defecto. Es la etiqueta de una
// versión menor: recibe los arreglos de esa línea sin saltar a otra. Se puede
// fijar otra (o un digest) con integraciones.correo.imagen.
const ImagenCorreo = "axllent/mailpit:v1.31"

// Etiquetas con las que se reconoce un atrapa-correos de amnesia. Su valor es,
// respectivamente, la clave del entorno (tablero/tarjeta) y el workspace.
const (
	EtiquetaCorreoEntorno   = "amnesia.correo.entorno"
	EtiquetaCorreoWorkspace = "amnesia.correo.workspace"
)

// Puertos de Mailpit dentro del contenedor.
const (
	PuertoSMTPCorreo = 1025
	PuertoHTTPCorreo = 8025
)

// HostCorreo es la dirección del host en la que se publican los puertos.
const HostCorreo = "127.0.0.1"

var (
	nombreCorreoRe = regexp.MustCompile(`^amnesia-correo-[A-Za-z0-9_.-]{1,200}$`)
)

// OrdenCorreo describe el atrapa-correos de un entorno.
type OrdenCorreo struct {
	// Nombre del contenedor: «amnesia-correo-…».
	Nombre string
	// Imagen de Mailpit (vacía = ImagenCorreo).
	Imagen string
	// Entorno es la clave del entorno (tablero/tarjeta) y Workspace su workspace;
	// van como etiquetas para reconocer el contenedor después.
	Entorno, Workspace string
}

// SidecarCorreo es un atrapa-correos en marcha y los puertos del host, en
// loopback, por los que se llega a él.
type SidecarCorreo struct {
	Nombre string
	// SMTP es el puerto al que la app envía el correo; HTTP, el de la API y la
	// interfaz web de Mailpit.
	SMTP, HTTP int
	// Credencial es «usuario:contraseña» de la API de Mailpit (autenticación
	// básica). Vacía si el contenedor se creó sin autenticación. Es un secreto: no
	// se registra ni se devuelve por la API (String la omite).
	Credencial string
}

// String no incluye la credencial, para que un %v o un log no la filtre.
func (s SidecarCorreo) String() string {
	return fmt.Sprintf("{%s smtp=%d http=%d}", s.Nombre, s.SMTP, s.HTTP)
}

// variableAuthCorreo es la variable de Mailpit con la autenticación de UI y API.
const variableAuthCorreo = "MP_UI_AUTH"

// usuarioCorreo es el usuario de la autenticación de la bandeja.
const usuarioCorreo = "amnesia"

// credencialAleatoria genera «amnesia:<32 hex>».
func credencialAleatoria() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("docker: no se pudo generar la contraseña del atrapa-correos")
	}
	return usuarioCorreo + ":" + hex.EncodeToString(b[:]), nil
}

// RefCorreo es un contenedor de atrapa-correos de amnesia, esté o no en marcha.
type RefCorreo struct {
	Nombre, Entorno, Workspace string
}

// Correo es lo que amnesia necesita de Docker para el atrapa-correos. *CLI lo
// cumple; falso.Correos lo imita en memoria.
type Correo interface {
	// DockerDisponible comprueba que hay Docker y que su daemon responde. Si no,
	// el error es un *SinDocker con el motivo. No exige Compose.
	DockerDisponible(ctx context.Context) error
	// LevantarCorreo deja en marcha el atrapa-correos y devuelve sus puertos. Es
	// idempotente: con el contenedor ya en marcha lo adopta; si existe pero está
	// detenido, lo recrea.
	LevantarCorreo(ctx context.Context, o OrdenCorreo) (SidecarCorreo, error)
	// BuscarCorreo devuelve el atrapa-correos en marcha con ese nombre; false si
	// no existe o no está en marcha.
	BuscarCorreo(ctx context.Context, nombre string) (SidecarCorreo, bool, error)
	// QuitarCorreo borra el contenedor (también detenido). Es idempotente.
	QuitarCorreo(ctx context.Context, nombre string) error
	// ListarCorreos lista los contenedores de atrapa-correos de amnesia, también
	// detenidos.
	ListarCorreos(ctx context.Context) ([]RefCorreo, error)
}

var _ Correo = (*CLI)(nil)

// DockerDisponible ver Correo.
func (c *CLI) DockerDisponible(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, c.espera())
	defer cancel()
	bin, err := exec.LookPath(c.bin())
	if err != nil {
		return &SinDocker{"no se encontró el comando docker en el PATH"}
	}
	if out, err := ejecutarCorto(ctx, bin, "version", "--format", "{{.Server.Version}}"); err != nil {
		return &SinDocker{"el daemon de Docker no responde" + sufijo(out)}
	}
	return nil
}

// etiquetaValida acota lo que va en una etiqueta: texto corto, sin control.
func etiquetaValida(s string) bool {
	if s == "" || len(s) > 200 {
		return false
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

// LevantarCorreo ver Correo.
func (c *CLI) LevantarCorreo(ctx context.Context, o OrdenCorreo) (SidecarCorreo, error) {
	if !nombreCorreoRe.MatchString(o.Nombre) {
		return SidecarCorreo{}, fmt.Errorf("docker: nombre de contenedor inválido")
	}
	imagen := o.Imagen
	if imagen == "" {
		imagen = ImagenCorreo
	}
	if !domain.ImagenValida(imagen) {
		return SidecarCorreo{}, fmt.Errorf("docker: imagen del atrapa-correos inválida")
	}
	if !etiquetaValida(o.Entorno) || !etiquetaValida(o.Workspace) {
		return SidecarCorreo{}, fmt.Errorf("docker: etiquetas del atrapa-correos inválidas")
	}
	// Ya en marcha: se adopta (el daemon se reinició, o se pide dos veces). Uno sin
	// autenticación (de una versión anterior) no se adopta: su bandeja quedaría
	// abierta a cualquier página del navegador, así que se recrea.
	if sc, ok, err := c.BuscarCorreo(ctx, o.Nombre); err != nil {
		return SidecarCorreo{}, err
	} else if ok && sc.Credencial != "" {
		return sc, nil
	}
	// Detenido, a medias o sin autenticación: se quita para recrearlo.
	if err := c.QuitarCorreo(ctx, o.Nombre); err != nil {
		return SidecarCorreo{}, err
	}
	cred, err := credencialAleatoria()
	if err != nil {
		return SidecarCorreo{}, err
	}
	args := []string{
		"run", "-d", "--name", o.Nombre,
		// Sin valor: docker lo toma del entorno de su proceso (ver correrEnv).
		"--env", variableAuthCorreo,
		// Que anuncie AUTH (sin él, una app con SMTP_USER y SMTP_PASSWORD no puede
		// entregar) y acepte cualquier credencial, también sin TLS: es un atrapa-correos
		// de loopback y no hay relay. No son secretos, van con valor.
		"--env", "MP_SMTP_AUTH_ACCEPT_ANY=1",
		"--env", "MP_SMTP_AUTH_ALLOW_INSECURE=1",
		"--label", EtiquetaCorreoEntorno + "=" + o.Entorno,
		"--label", EtiquetaCorreoWorkspace + "=" + o.Workspace,
		// Solo loopback, con puerto de host elegido por Docker.
		"--publish", HostCorreo + "::" + strconv.Itoa(PuertoSMTPCorreo),
		"--publish", HostCorreo + "::" + strconv.Itoa(PuertoHTTPCorreo),
		"--security-opt", "no-new-privileges", "--cap-drop", "ALL",
		"--memory", "256m", "--pids-limit", "256",
		imagen,
	}
	var errb bytes.Buffer
	if err := c.correrEnv(ctx, []string{variableAuthCorreo + "=" + cred}, nil, &errb, args...); err != nil {
		if ctx.Err() != nil {
			return SidecarCorreo{}, ctx.Err()
		}
		// Si no quedó nada en marcha no hay que dejar basura: un `run` que falla
		// tras crear el contenedor (el puerto, el límite) lo deja detenido.
		c.quitarContenedor(o.Nombre)
		return SidecarCorreo{}, fmt.Errorf("docker run (atrapa-correos): %v%s", err, ultimaLinea(errb.String()))
	}
	sc, ok, err := c.BuscarCorreo(ctx, o.Nombre)
	if err != nil {
		c.quitarContenedor(o.Nombre)
		return SidecarCorreo{}, err
	}
	if !ok {
		c.quitarContenedor(o.Nombre)
		return SidecarCorreo{}, fmt.Errorf("docker: el atrapa-correos no quedó en marcha")
	}
	if sc.Credencial == "" {
		c.quitarContenedor(o.Nombre)
		return SidecarCorreo{}, fmt.Errorf("docker: el atrapa-correos no quedó con autenticación")
	}
	return sc, nil
}

// BuscarCorreo ver Correo.
func (c *CLI) BuscarCorreo(ctx context.Context, nombre string) (SidecarCorreo, bool, error) {
	if !nombreCorreoRe.MatchString(nombre) {
		return SidecarCorreo{}, false, fmt.Errorf("docker: nombre de contenedor inválido")
	}
	// Solo el estado, los puertos y la variable de autenticación: `docker inspect`
	// completo trae el entorno entero del contenedor.
	var out, errb bytes.Buffer
	err := c.correrCon(ctx, &out, &errb, "inspect", "--type", "container",
		"--format", formatoInspeccionCorreo, nombre)
	if err != nil {
		if ctx.Err() != nil {
			return SidecarCorreo{}, false, ctx.Err()
		}
		if sinContenedor(errb.String()) {
			return SidecarCorreo{}, false, nil
		}
		if e := sinDocker(err, errb.String()); e != nil {
			return SidecarCorreo{}, false, e
		}
		return SidecarCorreo{}, false, fmt.Errorf("docker inspect (atrapa-correos): %v%s", err, sufijo(errb.String()))
	}
	return parsearCorreo(nombre, out.String())
}

// formatoInspeccionCorreo da «en marcha|puertos en JSON|MP_UI_AUTH=…» (lo último,
// vacío si el contenedor no la lleva).
const formatoInspeccionCorreo = `{{.State.Running}}|{{json .NetworkSettings.Ports}}|` +
	`{{range .Config.Env}}{{if eq (index (split . "=") 0) "` + variableAuthCorreo + `"}}{{.}}{{end}}{{end}}`

// parsearCorreo lee «true|{"1025/tcp":[{"HostIp":"127.0.0.1","HostPort":"49153"}],…}|MP_UI_AUTH=usuario:clave».
func parsearCorreo(nombre, salida string) (SidecarCorreo, bool, error) {
	campos := strings.SplitN(strings.TrimSpace(salida), "|", 3)
	if len(campos) < 2 {
		return SidecarCorreo{}, false, fmt.Errorf("docker inspect: respuesta inválida")
	}
	marcha, js := campos[0], campos[1]
	if marcha != "true" {
		return SidecarCorreo{}, false, nil
	}
	var puertos map[string][]struct {
		HostIP   string `json:"HostIp"`
		HostPort string `json:"HostPort"`
	}
	if err := json.Unmarshal([]byte(js), &puertos); err != nil {
		return SidecarCorreo{}, false, fmt.Errorf("docker inspect: respuesta inválida")
	}
	sc := SidecarCorreo{Nombre: nombre}
	if len(campos) == 3 {
		sc.Credencial = strings.TrimSpace(strings.TrimPrefix(campos[2], variableAuthCorreo+"="))
	}
	for _, p := range []struct {
		clave string
		dst   *int
	}{{strconv.Itoa(PuertoSMTPCorreo) + "/tcp", &sc.SMTP}, {strconv.Itoa(PuertoHTTPCorreo) + "/tcp", &sc.HTTP}} {
		for _, m := range puertos[p.clave] {
			// Solo la publicación en loopback cuenta: cualquier otra no es la nuestra.
			if m.HostIP != HostCorreo {
				continue
			}
			if n, err := strconv.Atoi(m.HostPort); err == nil && n > 0 && n <= 65535 {
				*p.dst = n
				break
			}
		}
	}
	if sc.SMTP == 0 || sc.HTTP == 0 {
		return SidecarCorreo{}, false, fmt.Errorf("docker: el atrapa-correos no publicó sus puertos en %s", HostCorreo)
	}
	return sc, true, nil
}

// QuitarCorreo ver Correo.
func (c *CLI) QuitarCorreo(ctx context.Context, nombre string) error {
	if !nombreCorreoRe.MatchString(nombre) {
		return fmt.Errorf("docker: nombre de contenedor inválido")
	}
	var errb bytes.Buffer
	if err := c.correrCon(ctx, nil, &errb, "rm", "-f", nombre); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if sinContenedor(errb.String()) {
			return nil
		}
		if e := sinDocker(err, errb.String()); e != nil {
			return e
		}
		return fmt.Errorf("docker rm (atrapa-correos): %v%s", err, sufijo(errb.String()))
	}
	return nil
}

// ListarCorreos ver Correo.
func (c *CLI) ListarCorreos(ctx context.Context) ([]RefCorreo, error) {
	const formato = `{{.Names}}|{{.Label "` + EtiquetaCorreoEntorno + `"}}|{{.Label "` + EtiquetaCorreoWorkspace + `"}}`
	txt, err := c.salidaDocker(ctx, "ps", "ps", "-a", "--filter", "label="+EtiquetaCorreoEntorno, "--format", formato)
	if err != nil {
		return nil, err
	}
	return parsearRefsCorreo(txt), nil
}

// parsearRefsCorreo lee las líneas «nombre|entorno|workspace», saltando las que
// no tienen la forma o nombran un contenedor que amnesia no pondría.
func parsearRefsCorreo(s string) []RefCorreo {
	var out []RefCorreo
	for _, l := range strings.Split(s, "\n") {
		campos := strings.Split(strings.TrimRight(l, "\r"), "|")
		if len(campos) != 3 || !nombreCorreoRe.MatchString(campos[0]) || campos[1] == "" {
			continue
		}
		out = append(out, RefCorreo{Nombre: campos[0], Entorno: campos[1], Workspace: campos[2]})
	}
	return out
}

// correrCon ejecuta docker con la salida y los errores acotados. Si out es nil
// se descarta.
func (c *CLI) correrCon(ctx context.Context, out, errb *bytes.Buffer, args ...string) error {
	return c.correrEnv(ctx, nil, out, errb, args...)
}

// correrEnv es correrCon con variables extra en el entorno del proceso docker
// (para pasar un secreto con `--env NOMBRE`, sin ponerlo en la línea de comandos).
func (c *CLI) correrEnv(ctx context.Context, env []string, out, errb *bytes.Buffer, args ...string) error {
	cmd := exec.CommandContext(ctx, c.bin(), args...)
	if len(env) > 0 {
		cmd.Env = append(os.Environ(), env...)
	}
	if out != nil {
		cmd.Stdout = &limitado{w: out, max: 1 << 20}
	}
	if errb != nil {
		cmd.Stderr = &limitado{w: errb, max: 16 << 10}
	}
	cmd.WaitDelay = 2 * time.Second
	return cmd.Run()
}

// sinContenedor dice si el texto de error de docker es «no existe ese contenedor».
func sinContenedor(stderr string) bool {
	t := strings.ToLower(stderr)
	return strings.Contains(t, "no such container") || strings.Contains(t, "no such object")
}

// sinDocker devuelve un *SinDocker si el fallo de un comando es que no hay
// Docker utilizable (sin el comando, o con el daemon parado), y nil si es otra
// cosa. Así quien llama distingue «no hay Docker» de «Docker falló».
func sinDocker(err error, stderr string) error {
	if errors.Is(err, exec.ErrNotFound) || errors.Is(err, os.ErrNotExist) {
		return &SinDocker{"no se encontró el comando docker en el PATH"}
	}
	if strings.Contains(strings.ToLower(stderr), "cannot connect to the docker daemon") {
		return &SinDocker{"el daemon de Docker no responde"}
	}
	return nil
}

// ultimaLinea da la última línea no vacía de la salida de error, acotada, para
// el motivo («: pull access denied…»). En un `run` que descarga la imagen, la
// primera línea es el progreso y la causa viene al final.
func ultimaLinea(out string) string {
	ls := strings.Split(strings.TrimSpace(out), "\n")
	for i := len(ls) - 1; i >= 0; i-- {
		if l := strings.TrimSpace(ls[i]); l != "" {
			return sufijo(l)
		}
	}
	return ""
}
