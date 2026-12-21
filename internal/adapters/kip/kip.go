// Package kip es el adaptador de primera mano de Secretos.Compartir y
// Secretos.Traer sobre la CLI de kip (https://github.com/kipenv/kip): un
// proveedor por comando con el mapeo ya hecho.
//
//	Compartir  kip push <archivo> --json --reads N --ttl S   (stdout: {url,id,expires_at,max_reads})
//	Traer      kip pull <enlace> --stdout                    (stdout: el .env descifrado)
//
// amnesia no importa el código de kip: habla con su binario, que hace el
// cifrado en el cliente. kip es opcional y se configura con
// `integraciones.secretos.compartir: { proveedor: kip }`; si no está instalado,
// compartir y traer devuelven contratos.ErrNoSoportado con la explicación y
// cómo instalarlo, y el resto de amnesia sigue igual.
//
// Seguridad:
//   - El enlace que devuelve kip lleva la clave en su fragmento (#…). Este
//     paquete lo devuelve tal cual a quien llama y no lo guarda ni lo registra;
//     quien lo almacene debe quitarle el fragmento.
//   - Los errores no citan el enlace, su fragmento ni lo que kip imprima en
//     stdout: stderr, que sí se cita, se limpia de ambos.
//   - Las variables viajan a kip en un archivo .env temporal 0600 dentro de una
//     carpeta 0700 que se borra al terminar: kip push solo lee archivos. Al pasar
//     un enlace a `kip pull` este queda en la línea de comandos del proceso y es
//     visible un instante para quien pueda listar procesos de ese usuario: es
//     una limitación de la CLI de kip.
//   - kip corre con un entorno mínimo (HOME y las variables XDG para encontrar
//     su configuración), sin heredar el del daemon.
package kip

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/antoniojosev/amnesia/internal/entorno/contratos"
	"github.com/antoniojosev/amnesia/internal/entorno/proveedor"
	"github.com/antoniojosev/amnesia/internal/entorno/secretos"
	"github.com/antoniojosev/amnesia/internal/workspace"
)

// ErrNoInstalado: no hay un binario de kip donde amnesia pueda ejecutarlo.
var ErrNoInstalado = errors.New("kip no está instalado")

// Valores por defecto del preset (los del plan: una lectura, un día).
const (
	TTLPorDefecto      = 24 * time.Hour
	LecturasPorDefecto = 1
)

const (
	plazoPorDefecto = time.Minute
	maxSalida       = 4 << 20
	maxStderr       = 16 << 10
	maxStderrError  = 1 << 10
	// maxEnlace acota el enlace que se pasa a kip pull.
	maxEnlace = 4096
)

// Config configura el adaptador. Todos los campos son opcionales.
type Config struct {
	// Buscar resuelve el programa en el PATH (nil = exec.LookPath).
	Buscar func(string) (string, error)
	// Entorno es el entorno base de kip (KEY=VALUE). Nil = el mínimo de amnesia
	// más las variables XDG.
	Entorno []string
	// Plazo acota cada ejecución de kip (0 = un minuto: hay red de por medio).
	Plazo time.Duration
	// Temporal es la carpeta donde se crea el archivo temporal de compartir
	// (vacío = el temporal del sistema).
	Temporal string
}

// Adaptador resuelve y ejecuta kip.
type Adaptador struct{ cfg Config }

// Nuevo crea el adaptador.
func Nuevo(cfg Config) *Adaptador { return &Adaptador{cfg: cfg} }

func (a *Adaptador) plazo() time.Duration {
	if a.cfg.Plazo > 0 {
		return a.cfg.Plazo
	}
	return plazoPorDefecto
}

func (a *Adaptador) entorno() []string {
	if a.cfg.Entorno != nil {
		return a.cfg.Entorno
	}
	extra := map[string]string{}
	for _, k := range []string{"XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME"} {
		if v, ok := os.LookupEnv(k); ok {
			extra[k] = v
		}
	}
	return workspace.EntornoMinimo(extra)
}

// AyudaInstalar explica cómo conseguir kip y activarlo.
func AyudaInstalar(ruta string) string {
	var b strings.Builder
	b.WriteString("Instala kip (https://github.com/kipenv/kip: un binario, `go install github.com/kipenv/kip/cmd/kip@latest`) " +
		"y apúntalo a tu servidor con `kip config set --server <url>`; el binario debe estar en el PATH del daemon de amnesia")
	b.WriteString(" o indicar su ruta con `integraciones.secretos.compartir.ruta` en config.yaml")
	if ruta != "" {
		b.WriteString(" (la configurada hoy no sirve)")
	}
	b.WriteString(". Con otro servicio de secretos usa `integraciones.secretos.compartir.comando`.")
	return b.String()
}

// binario resuelve el programa: la ruta pedida (absoluta) o el del PATH.
func (a *Adaptador) binario(ruta string) (string, error) {
	if ruta != "" {
		abs, err := filepath.Abs(ruta)
		if err == nil {
			if fi, err := os.Stat(abs); err == nil && fi.Mode().IsRegular() && fi.Mode().Perm()&0o111 != 0 {
				return abs, nil
			}
		}
		return "", fmt.Errorf("%w: la ruta configurada no es un programa ejecutable", ErrNoInstalado)
	}
	buscar := a.cfg.Buscar
	if buscar == nil {
		buscar = exec.LookPath
	}
	p, err := buscar("kip")
	if err != nil {
		return "", fmt.Errorf("%w: no está en el PATH", ErrNoInstalado)
	}
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	return p, nil
}

// Secretos devuelve el contrato de secretos sobre kip. ruta es la del binario
// si no está en el PATH ("" = buscarlo).
func (a *Adaptador) Secretos(ruta string) *Secretos { return &Secretos{a: a, ruta: ruta} }

// Secretos implementa contratos.Secretos con kip: solo comparte y trae.
type Secretos struct {
	a    *Adaptador
	ruta string
}

var _ contratos.Secretos = (*Secretos)(nil)

// Disponibilidad dice si se puede usar kip sin ejecutarlo: hay un binario. Si no,
// da el motivo y cómo instalarlo.
func (s *Secretos) Disponibilidad(context.Context) (disponible bool, motivo, ayuda string) {
	if _, err := s.a.binario(s.ruta); err != nil {
		return false, err.Error(), AyudaInstalar(s.ruta)
	}
	return true, "", ""
}

// Cargar no es de kip: no guarda variables, solo las comparte.
func (s *Secretos) Cargar(context.Context, contratos.Workspace) (map[string]string, error) {
	return nil, fmt.Errorf("%w: kip comparte y trae, no guarda las variables del workspace", contratos.ErrNoSoportado)
}

// noDisponible es el ErrNoSoportado explicado de un kip que falta.
func (s *Secretos) noDisponible(err error) error {
	return fmt.Errorf("%w: %v. %s", contratos.ErrNoSoportado, err, AyudaInstalar(s.ruta))
}

type salidaPush struct {
	URL       string `json:"url"`
	ID        string `json:"id"`
	ExpiresAt string `json:"expires_at"`
	MaxReads  int    `json:"max_reads"`
}

// Compartir cifra las variables con kip y devuelve el enlace (con su fragmento:
// la clave). Sin kip instalado, ErrNoSoportado con cómo instalarlo.
func (s *Secretos) Compartir(ctx context.Context, vars map[string]string, o contratos.OpcionesCompartir) (contratos.Link, error) {
	bin, err := s.a.binario(s.ruta)
	if err != nil {
		return contratos.Link{}, s.noDisponible(err)
	}
	if len(vars) == 0 {
		return contratos.Link{}, errors.New("kip: no hay variables que compartir")
	}
	if err := proveedor.ValidarVariables(vars); err != nil {
		return contratos.Link{}, fmt.Errorf("kip: %w", err)
	}
	ttl := o.TTL
	if ttl <= 0 {
		ttl = TTLPorDefecto
	}
	segundos := max(int64(ttl/time.Second), 1)
	lecturas := o.MaxLecturas
	if lecturas <= 0 {
		lecturas = LecturasPorDefecto
	}

	dir, err := os.MkdirTemp(s.a.cfg.Temporal, "amnesia-kip-*")
	if err != nil {
		return contratos.Link{}, fmt.Errorf("kip: carpeta temporal: %w", errorSinRuta(err))
	}
	defer os.RemoveAll(dir)
	archivo := filepath.Join(dir, secretos.Archivo)
	if err := os.WriteFile(archivo, secretos.Serializar(vars), 0o600); err != nil {
		return contratos.Link{}, fmt.Errorf("kip: archivo temporal: %w", errorSinRuta(err))
	}

	ahora := time.Now()
	out, err := s.a.correr(ctx, bin, dir, nil, "push", archivo, "--json",
		"--reads", strconv.Itoa(lecturas), "--ttl", strconv.FormatInt(segundos, 10))
	if err != nil {
		return contratos.Link{}, err
	}
	var r salidaPush
	if err := json.Unmarshal(bytes.TrimSpace(out), &r); err != nil {
		return contratos.Link{}, errors.New("kip push: la salida no es el JSON esperado ({url,id,expires_at,max_reads})")
	}
	if strings.TrimSpace(r.URL) == "" {
		return contratos.Link{}, errors.New("kip push: la salida no trae «url»")
	}
	l := contratos.Link{URL: r.URL, Caduca: ahora.Add(ttl).UTC()}
	if r.ExpiresAt != "" {
		if t, err := time.Parse(time.RFC3339, r.ExpiresAt); err == nil {
			l.Caduca = t
		}
	}
	return l, nil
}

// Traer descifra el enlace con kip y devuelve las variables del .env que
// contiene. El enlace debe ser completo (con su fragmento). Un enlace de una
// lectura queda gastado: no se puede volver a traer.
func (s *Secretos) Traer(ctx context.Context, enlace string) (map[string]string, error) {
	if err := validarEnlace(enlace); err != nil {
		return nil, err
	}
	bin, err := s.a.binario(s.ruta)
	if err != nil {
		return nil, s.noDisponible(err)
	}
	dir, err := os.MkdirTemp(s.a.cfg.Temporal, "amnesia-kip-*")
	if err != nil {
		return nil, fmt.Errorf("kip: carpeta temporal: %w", errorSinRuta(err))
	}
	defer os.RemoveAll(dir)
	out, err := s.a.correr(ctx, bin, dir, secretosDe(enlace), "pull", enlace, "--stdout")
	if err != nil {
		return nil, err
	}
	vars, err := proveedor.ParsearEnv(out)
	if err != nil {
		return nil, fmt.Errorf("kip pull: el contenido del enlace no es un .env: %w", err)
	}
	if err := proveedor.ValidarVariables(vars); err != nil {
		return nil, fmt.Errorf("kip pull: %w", err)
	}
	return vars, nil
}

// validarEnlace exige un enlace http(s) sin espacios ni caracteres de control:
// nunca puede pasar por una opción de kip ni partirse en varios argumentos.
func validarEnlace(l string) error {
	if len(l) > maxEnlace {
		return errors.New("kip: el enlace es demasiado largo")
	}
	if !strings.HasPrefix(l, "https://") && !strings.HasPrefix(l, "http://") {
		return errors.New("kip: el enlace debe empezar por http:// o https://")
	}
	for _, r := range l {
		if r <= ' ' || r == 0x7f {
			return errors.New("kip: el enlace trae espacios o caracteres de control")
		}
	}
	return nil
}

// secretosDe son los textos que no deben salir en un mensaje: el enlace entero
// y su fragmento (la clave).
func secretosDe(enlace string) []string {
	s := []string{enlace}
	if _, frag, ok := strings.Cut(enlace, "#"); ok && frag != "" {
		s = append(s, frag)
	}
	return s
}

// fragmentoRe reconoce lo que parece la clave de un enlace de kip (#…) por si
// kip la cita de otra forma.
var fragmentoRe = regexp.MustCompile(`#[A-Za-z0-9_\-+/=]{12,}`)

// limpiar deja stderr en una cola corta sin los textos secretos.
func limpiar(stderr string, secretos []string) string {
	for _, sec := range secretos {
		if sec != "" {
			stderr = strings.ReplaceAll(stderr, sec, "[enlace]")
		}
	}
	stderr = fragmentoRe.ReplaceAllString(stderr, "#[clave]")
	stderr = strings.TrimSpace(stderr)
	if len(stderr) > maxStderrError {
		stderr = "…" + stderr[len(stderr)-maxStderrError:]
	}
	return strings.ToValidUTF8(stderr, "")
}

func errorSinRuta(err error) error {
	var pe *os.PathError
	if errors.As(err, &pe) {
		return pe.Err
	}
	return err
}

// correr ejecuta kip y devuelve su stdout. Un código distinto de 0 es un error
// con el stderr de kip ya limpio de enlaces y claves.
func (a *Adaptador) correr(ctx context.Context, bin, dir string, secretos []string, args ...string) ([]byte, error) {
	ctx, cancelar := context.WithTimeout(ctx, a.plazo())
	defer cancelar()
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = dir
	cmd.Env = a.entorno()
	var stdout, stderr topeBuffer
	stdout.max, stderr.max = maxSalida, maxStderr
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	cmd.WaitDelay = 2 * time.Second
	verbo := args[0]

	if err := cmd.Run(); err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			// Envuelve el error del contexto: la API traduce un plazo agotado a 504.
			return nil, fmt.Errorf("kip %s: excedió su tiempo máximo (%s): %w", verbo, a.plazo(), ctx.Err())
		}
		if ctx.Err() != nil {
			return nil, fmt.Errorf("kip %s: cancelado: %w", verbo, ctx.Err())
		}
		var salida *exec.ExitError
		if errors.As(err, &salida) {
			msg := limpiar(stderr.buf.String(), secretos)
			if msg == "" {
				msg = "sin mensaje en stderr"
			}
			return nil, fmt.Errorf("kip %s: salió con código %d: %s", verbo, salida.ExitCode(), msg)
		}
		if errors.Is(err, exec.ErrNotFound) {
			return nil, fmt.Errorf("%w: no se encontró el programa", ErrNoInstalado)
		}
		return nil, fmt.Errorf("kip %s: %w", verbo, errorSinRuta(err))
	}
	if stdout.desbordado {
		return nil, fmt.Errorf("kip %s: la salida pasa de %d bytes", verbo, maxSalida)
	}
	return stdout.buf.Bytes(), nil
}

// topeBuffer acumula hasta max bytes y descarta el resto sin bloquear al proceso.
type topeBuffer struct {
	buf        bytes.Buffer
	max        int
	desbordado bool
}

func (b *topeBuffer) Write(p []byte) (int, error) {
	if libre := b.max - b.buf.Len(); len(p) > libre {
		b.desbordado = true
		if libre > 0 {
			b.buf.Write(p[:libre])
		}
		return len(p), nil
	}
	return b.buf.Write(p)
}
