package docker

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

// Volúmenes de un proyecto de Compose (E2.4): saber qué tiene montado el
// entorno de una tarjeta, copiar un volumen a un tar y devolverlo a su sitio.
//
// La copia la hace un contenedor efímero de alpine con el volumen montado y sin
// red: `tar` lee el volumen (o lo escribe) y amnesia solo mueve el flujo por su
// salida y su entrada. Cada verbo es un método con argumentos fijos: el nombre
// del volumen se valida antes de ir a la línea de comandos y es lo único que
// viene de fuera. Ninguna salida de estos comandos se registra.

// ImagenCopia es la imagen con la que se copian los volúmenes: pequeña, con
// tar y find, y fija para que el resultado sea el mismo en cualquier equipo.
const ImagenCopia = "alpine:3.20"

// Etiquetas con las que Compose marca lo que crea.
const (
	etiquetaProyecto = "com.docker.compose.project"
	etiquetaServicio = "com.docker.compose.service"
)

// ErrVolumenNoExiste: el volumen pedido no existe en este Docker.
var ErrVolumenNoExiste = errors.New("el volumen no existe")

var (
	volumenRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,254}$`)
	imagenRe  = regexp.MustCompile(`^[a-z0-9][a-z0-9._/-]*(:[A-Za-z0-9._-]+)?(@sha256:[0-9a-f]{64})?$`)
)

// NombreVolumenValido dice si es un nombre de volumen con nombre (no una ruta
// de bind mount, que empezaría por «/» o «.»).
func NombreVolumenValido(s string) bool { return volumenRe.MatchString(s) }

// VolumenProyecto es un volumen que Compose creó para el proyecto.
type VolumenProyecto struct {
	Nombre string
	// Driver es el del volumen: «local» guarda los datos en este Docker; otro
	// (nfs, un plugin de nube) los guarda fuera.
	Driver string
	// Servicios son los servicios cuyos contenedores lo montan (vacío si el
	// proyecto no tiene contenedores: apagado, el volumen sigue).
	Servicios []string
}

// MontajeAjeno es algo que un contenedor del proyecto monta y que no es un
// volumen del proyecto: un volumen externo o una carpeta del equipo.
type MontajeAjeno struct {
	// Tipo es «volume» o «bind».
	Tipo string
	// Origen es el nombre del volumen o la carpeta del host.
	Origen string
	// Destino es dónde lo ve el contenedor.
	Destino  string
	Servicio string
}

// Montajes es lo que un proyecto de Compose tiene montado.
type Montajes struct {
	Volumenes []VolumenProyecto
	Ajenos    []MontajeAjeno
}

// Volumenes es lo que amnesia necesita de Docker para los snapshots de un
// entorno. *CLI lo cumple; falso.Volumenes lo imita en memoria.
type Volumenes interface {
	// Disponible comprueba que Docker responde. Si no, el error es un
	// *SinDocker con el motivo.
	Disponible(ctx context.Context) error
	// Montajes lista los volúmenes del proyecto (también apagado) y lo ajeno
	// que montan sus contenedores.
	Montajes(ctx context.Context, proyecto string) (Montajes, error)
	// GuardarVolumen escribe en w un tar con todo el contenido del volumen.
	GuardarVolumen(ctx context.Context, volumen string, w io.Writer) error
	// RestaurarVolumen vacía el volumen y le pone el contenido del tar de r.
	// Quien llama comprueba antes que el tar está entero y que ningún
	// contenedor en marcha usa el volumen.
	RestaurarVolumen(ctx context.Context, volumen string, r io.Reader) error
	// EnUso devuelve los nombres de los contenedores en marcha que montan el volumen.
	EnUso(ctx context.Context, volumen string) ([]string, error)
}

var _ Volumenes = (*CLI)(nil)

func (c *CLI) imagenCopia() string {
	if c.Imagen != "" && imagenRe.MatchString(c.Imagen) {
		return c.Imagen
	}
	return ImagenCopia
}

// salidaDocker corre docker con estos argumentos y devuelve su salida estándar.
// El error nombra el verbo y la primera línea de stderr, nunca los argumentos.
func (c *CLI) salidaDocker(ctx context.Context, verbo string, args ...string) (string, error) {
	var out bytes.Buffer
	if err := c.correr(ctx, verbo, nil, &limitado{w: &out, max: 4 << 20}, args...); err != nil {
		return "", err
	}
	return out.String(), nil
}

// correr ejecuta docker con stdin y stdout dados (stdout nil = se descarta).
func (c *CLI) correr(ctx context.Context, verbo string, stdin io.Reader, stdout io.Writer, args ...string) error {
	cmd := exec.CommandContext(ctx, c.bin(), args...)
	cmd.Stdin = stdin
	cmd.Stdout = stdout
	var errb bytes.Buffer
	cmd.Stderr = &limitado{w: &errb, max: 16 << 10}
	cmd.WaitDelay = 2 * time.Second
	err := cmd.Run()
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if strings.Contains(strings.ToLower(errb.String()), "no such volume") {
		return ErrVolumenNoExiste
	}
	return fmt.Errorf("docker %s: %v%s", verbo, err, sufijo(errb.String()))
}

// Montajes ver Volumenes.
func (c *CLI) Montajes(ctx context.Context, proyecto string) (Montajes, error) {
	if !proyectoRe.MatchString(proyecto) {
		return Montajes{}, fmt.Errorf("docker: nombre de proyecto inválido")
	}
	etiqueta := "label=" + etiquetaProyecto + "=" + proyecto
	// Los volúmenes del proyecto, estén o no montados: apagado, siguen ahí.
	txt, err := c.salidaDocker(ctx, "volume ls", "volume", "ls", "--filter", etiqueta, "--format", "{{.Name}}|{{.Driver}}")
	if err != nil {
		return Montajes{}, err
	}
	var m Montajes
	propios := map[string]int{}
	for _, l := range strings.Split(txt, "\n") {
		nombre, driver, ok := strings.Cut(strings.TrimSpace(l), "|")
		if !ok || !volumenRe.MatchString(nombre) {
			continue
		}
		propios[nombre] = len(m.Volumenes)
		m.Volumenes = append(m.Volumenes, VolumenProyecto{Nombre: nombre, Driver: driver})
	}
	// Lo que montan los contenedores del proyecto (también detenidos).
	txt, err = c.salidaDocker(ctx, "ps", "ps", "-a", "-q", "--no-trunc", "--filter", etiqueta)
	if err != nil {
		return Montajes{}, err
	}
	var ids []string
	for _, l := range strings.Fields(txt) {
		if idRe.MatchString(l) && len(ids) < 200 {
			ids = append(ids, l)
		}
	}
	if len(ids) == 0 {
		return m, nil
	}
	// Solo servicio y montajes: `docker inspect` completo trae el entorno de
	// los contenedores, que puede llevar secretos.
	args := append([]string{"inspect", "--format", `{{index .Config.Labels "` + etiquetaServicio + `"}}|{{json .Mounts}}`}, ids...)
	txt, err = c.salidaDocker(ctx, "inspect", args...)
	if err != nil {
		return Montajes{}, err
	}
	visto := map[string]bool{}
	for _, l := range strings.Split(txt, "\n") {
		servicio, js, ok := strings.Cut(strings.TrimSpace(l), "|")
		if !ok {
			continue
		}
		var ms []struct {
			Type        string `json:"Type"`
			Name        string `json:"Name"`
			Source      string `json:"Source"`
			Destination string `json:"Destination"`
		}
		if err := json.Unmarshal([]byte(js), &ms); err != nil {
			continue // «null» o algo que no es una lista: sin montajes
		}
		for _, mt := range ms {
			switch mt.Type {
			case "volume":
				if i, esDelProyecto := propios[mt.Name]; esDelProyecto {
					if servicio != "" && !contiene(m.Volumenes[i].Servicios, servicio) {
						m.Volumenes[i].Servicios = append(m.Volumenes[i].Servicios, servicio)
					}
					continue
				}
				if clave := "v|" + mt.Name + "|" + servicio; !visto[clave] {
					visto[clave] = true
					m.Ajenos = append(m.Ajenos, MontajeAjeno{Tipo: "volume", Origen: mt.Name, Destino: mt.Destination, Servicio: servicio})
				}
			case "bind":
				if clave := "b|" + mt.Source + "|" + servicio + "|" + mt.Destination; !visto[clave] {
					visto[clave] = true
					m.Ajenos = append(m.Ajenos, MontajeAjeno{Tipo: "bind", Origen: mt.Source, Destino: mt.Destination, Servicio: servicio})
				}
			}
		}
	}
	return m, nil
}

var idRe = regexp.MustCompile(`^[0-9a-f]{12,64}$`)

func contiene(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

// existeVolumen comprueba que el volumen existe: `docker run -v nombre:…` lo
// crearía vacío, y una copia o una restauración no deben inventar volúmenes.
func (c *CLI) existeVolumen(ctx context.Context, nombre string) error {
	if !volumenRe.MatchString(nombre) {
		return fmt.Errorf("docker: nombre de volumen inválido")
	}
	return c.correr(ctx, "volume inspect", nil, io.Discard, "volume", "inspect", "--format", "{{.Name}}", nombre)
}

// PlazoRestaurarVolumen es lo más que puede tardar volver a una copia de un
// volumen. Restaurar no se interrumpe porque el cliente HTTP se desconecte: el
// contenedor vacía el volumen antes de extraer, y matarlo a medias lo dejaría
// vacío o parcial. Solo este plazo lo corta.
const PlazoRestaurarVolumen = 30 * time.Minute

// plazoLimpieza es lo que se le da a `docker rm -f` para quitar un contenedor
// de copia que se quedó sin dueño.
const plazoLimpieza = 15 * time.Second

// nombreContenedor da un nombre propio al contenedor de copia, para poder
// quitarlo si se cancela la operación (matar el CLI no mata el contenedor).
func nombreContenedor() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("amnesia-copia-%d", time.Now().UnixNano())
	}
	return "amnesia-copia-" + hex.EncodeToString(b[:])
}

// quitarContenedor fuerza el borrado de un contenedor de copia, con su propio
// plazo (el contexto de la operación ya está cancelado). Es un intento: si
// Docker no responde no hay más que hacer.
func (c *CLI) quitarContenedor(nombre string) {
	ctx, cancelar := context.WithTimeout(context.Background(), plazoLimpieza)
	defer cancelar()
	_ = c.correr(ctx, "rm", nil, nil, "rm", "-f", nombre)
}

// correrContenedor lanza un contenedor efímero con nombre propio y, si la
// operación falla (el contexto se cancela o vence, o quien recibe la salida
// deja de aceptarla), lo quita para que no quede huérfano leyendo o escribiendo
// el volumen.
//
// Corre con `--log-driver none`: lo que `tar` escribe por stdout es el volumen
// entero (datos de la base, posibles secretos) y, con el driver por defecto del
// daemon, también quedaría en su registro (duplicado en disco con json-file,
// persistido o enviado fuera con journald, syslog, fluentd, gelf o loki). La
// salida sigue llegando a este proceso por la conexión adjunta.
func (c *CLI) correrContenedor(ctx context.Context, verbo string, stdin io.Reader, stdout io.Writer, opciones ...string) error {
	nombre := nombreContenedor()
	args := append([]string{"run", "--rm", "--name", nombre, "--log-driver", "none"}, opciones...)
	err := c.correr(ctx, verbo, stdin, stdout, args...)
	// Con cualquier error se quita: no solo si se cancela el contexto, también si
	// falla quien recibe la salida (tope de la copia, disco lleno). Entonces el
	// CLI muere por la tubería rota pero el contenedor sigue leyendo el volumen.
	// Quitar uno que ya no existe no hace daño.
	if err != nil {
		c.quitarContenedor(nombre)
	}
	return err
}

// GuardarVolumen ver Volumenes. El volumen se monta de solo lectura y sin red.
func (c *CLI) GuardarVolumen(ctx context.Context, volumen string, w io.Writer) error {
	if err := c.existeVolumen(ctx, volumen); err != nil {
		return err
	}
	return c.correrContenedor(ctx, "run (copiar volumen)", nil, w,
		"--network", "none", "--security-opt", "no-new-privileges",
		"-v", volumen+":/datos:ro", c.imagenCopia(),
		"tar", "-C", "/datos", "--numeric-owner", "-cf", "-", ".")
}

// scriptRestaurar vacía /datos (también lo oculto) y extrae el tar de la
// entrada estándar. Es fijo: no lleva nada que venga de fuera.
const scriptRestaurar = "find /datos -mindepth 1 -delete && tar -C /datos --numeric-owner -xf -"

// RestaurarVolumen ver Volumenes. Corre desligado de la cancelación de ctx y
// con su propio plazo (PlazoRestaurarVolumen): ver su documentación.
func (c *CLI) RestaurarVolumen(ctx context.Context, volumen string, r io.Reader) error {
	if err := c.existeVolumen(ctx, volumen); err != nil {
		return err
	}
	rctx, cancelar := context.WithTimeout(context.WithoutCancel(ctx), PlazoRestaurarVolumen)
	defer cancelar()
	return c.correrContenedor(rctx, "run (restaurar volumen)", r, io.Discard,
		"-i", "--network", "none", "--security-opt", "no-new-privileges",
		"-v", volumen+":/datos", c.imagenCopia(),
		"sh", "-c", scriptRestaurar)
}

// EnUso ver Volumenes.
func (c *CLI) EnUso(ctx context.Context, volumen string) ([]string, error) {
	if !volumenRe.MatchString(volumen) {
		return nil, fmt.Errorf("docker: nombre de volumen inválido")
	}
	txt, err := c.salidaDocker(ctx, "ps", "ps", "--filter", "volume="+volumen, "--format", "{{.Names}}")
	if err != nil {
		return nil, err
	}
	var out []string
	for _, l := range strings.Split(txt, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	return out, nil
}
