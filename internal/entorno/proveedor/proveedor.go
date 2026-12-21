// Package proveedor ejecuta proveedores por comando: programas externos, en
// cualquier lenguaje, que amnesia invoca como «<comando> <verbo>» con JSON por
// stdin y de los que espera JSON por stdout (el protocolo está en
// este paquete y en testdata/proveedor.sh). Es la forma de integrar herramientas de errores o de
// secretos sin tocar Go, como los credential helpers de git y de Docker.
//
// Reglas de seguridad:
//   - El comando sale de la configuración de la persona, nunca de una petición
//     ni de una tarjeta: se ejecuta sin shell, con los argumentos tal cual.
//   - El proceso no hereda el entorno del daemon: recibe un entorno mínimo (o el
//     que fije quien llama) más las variables AMNESIA_*.
//   - Ni la entrada ni la salida se registran, y los errores no citan el texto
//     de stdout ni de la configuración: pueden llevar secretos.
package proveedor

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/antoniojosev/amnesia/internal/workspace"
)

// TimeoutPorDefecto es el tiempo máximo de cada invocación.
const TimeoutPorDefecto = 30 * time.Second

// CodigoNoSoportado es el código de salida con el que un proveedor dice «no sé
// hacer este verbo» (EX_USAGE de sysexits.h). amnesia lo traduce a
// contratos.ErrNoSoportado y quien llama degrada, p. ej. no ofreciendo
// compartir.
const CodigoNoSoportado = 64

// Límites de lo que se lee del proceso: un proveedor desbocado no debe
// llenar la memoria del daemon.
const (
	maxStdout = 4 << 20
	maxStderr = 16 << 10
	// maxStderrEnError es lo que de stderr se cita en un error.
	maxStderrEnError = 1 << 10
)

// ErrNoSoportado se devuelve (envuelto) cuando el proveedor sale con
// CodigoNoSoportado.
var ErrNoSoportado = errors.New("el proveedor no soporta este verbo")

// ErrTimeout se devuelve (envuelto) cuando el proveedor excede su tiempo.
var ErrTimeout = errors.New("el proveedor excedió su tiempo máximo")

// Contexto son los datos de la tarjeta y del entorno que el proveedor recibe
// como variables AMNESIA_*. Los campos que no se conocen van vacíos; las cinco
// variables se definen siempre.
type Contexto struct {
	Workspace string // AMNESIA_WORKSPACE
	Tarjeta   string // AMNESIA_CARD
	Entorno   string // AMNESIA_ENV (el slug)
	Worktree  string // AMNESIA_WORKTREE
	URL       string // AMNESIA_URL (la de la app del entorno)
}

func (c Contexto) variables() map[string]string {
	return map[string]string{
		"AMNESIA_WORKSPACE": c.Workspace,
		"AMNESIA_CARD":      c.Tarjeta,
		"AMNESIA_ENV":       c.Entorno,
		"AMNESIA_WORKTREE":  c.Worktree,
		"AMNESIA_URL":       c.URL,
	}
}

// Proveedor es un comando externo que habla el protocolo.
type Proveedor struct {
	// Comando es el programa y sus argumentos; amnesia añade el verbo al final.
	Comando []string
	// Dir es el directorio de trabajo. Un programa con ruta relativa («./x.sh»)
	// se resuelve desde aquí. Vacío = el del daemon.
	Dir string
	// Timeout acota cada invocación (0 = TimeoutPorDefecto).
	Timeout time.Duration
	// Entorno es el entorno base del proceso (formato KEY=VALUE). Nil = el
	// mínimo de amnesia (HOME, PATH, SHELL, LANG…), sin heredar el del daemon.
	// Quien llama con un workspace pasa aquí workspace.EntornoProceso para que el
	// proveedor use la identidad del workspace. Las AMNESIA_* se añaden siempre.
	Entorno []string
}

// Programa es el nombre del programa del proveedor, apto para mensajes.
func (p Proveedor) Programa() string {
	if len(p.Comando) == 0 {
		return ""
	}
	return filepath.Base(p.Comando[0])
}

func (p Proveedor) timeout() time.Duration {
	if p.Timeout > 0 {
		return p.Timeout
	}
	return TimeoutPorDefecto
}

// Invocar ejecuta «<comando> <verbo>» con entrada serializada a JSON por stdin
// (nil = «{}») y devuelve lo que el proveedor escribió en stdout. Una salida
// distinta de 0 es un error con el texto de stderr; CodigoNoSoportado es
// ErrNoSoportado; pasar el tiempo es ErrTimeout.
func (p Proveedor) Invocar(ctx context.Context, verbo string, c Contexto, entrada any) ([]byte, error) {
	if len(p.Comando) == 0 || strings.TrimSpace(p.Comando[0]) == "" {
		return nil, errors.New("proveedor sin comando")
	}
	if verbo == "" || strings.ContainsAny(verbo, " \t\r\n\x00") || strings.HasPrefix(verbo, "-") {
		return nil, fmt.Errorf("verbo inválido %q", verbo)
	}
	if entrada == nil {
		entrada = struct{}{}
	}
	cuerpo, err := json.Marshal(entrada)
	if err != nil {
		return nil, fmt.Errorf("proveedor %s %s: entrada no serializable: %w", p.Programa(), verbo, err)
	}

	ctx, cancel := context.WithTimeout(ctx, p.timeout())
	defer cancel()
	argv := append(append([]string{}, p.Comando...), verbo)
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = p.Dir
	cmd.Env = p.entorno(c)
	cmd.Stdin = bytes.NewReader(cuerpo)
	stdout := topeBuffer{max: maxStdout}
	stderr := colaBuffer{max: maxStderr}
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	aislar(cmd)
	// Un proveedor puede dejar nietos con stdout abierto: sin WaitDelay,
	// Wait esperaría a que lo cierren. Al cancelar se mata el grupo entero.
	cmd.WaitDelay = 2 * time.Second

	err = cmd.Run()
	// Haya salido como salga, nada de lo que lanzó debe sobrevivirle.
	matarGrupo(cmd)
	// Salió con 0 y solo venció el WaitDelay (un nieto retenía stdout): la
	// salida ya está completa, lo que falló fue esperar a que se cerrara.
	if errors.Is(err, exec.ErrWaitDelay) && cmd.ProcessState != nil && cmd.ProcessState.Success() {
		err = nil
	}
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil, fmt.Errorf("proveedor %s %s: %w (%s)", p.Programa(), verbo, ErrTimeout, p.timeout())
		}
		if ctx.Err() != nil {
			return nil, fmt.Errorf("proveedor %s %s: cancelado: %w", p.Programa(), verbo, ctx.Err())
		}
		var salida *exec.ExitError
		if errors.As(err, &salida) {
			if salida.ExitCode() == CodigoNoSoportado {
				return nil, fmt.Errorf("proveedor %s %s: %w", p.Programa(), verbo, ErrNoSoportado)
			}
			msg := textoStderr(stderr.String())
			if msg == "" {
				msg = "sin mensaje en stderr"
			}
			return nil, fmt.Errorf("proveedor %s %s: salió con código %d: %s", p.Programa(), verbo, salida.ExitCode(), msg)
		}
		if errors.Is(err, exec.ErrNotFound) || errors.Is(err, exec.ErrDot) {
			return nil, fmt.Errorf("proveedor %s: no se encontró el programa (¿está en el PATH o la ruta es correcta?)", p.Programa())
		}
		return nil, fmt.Errorf("proveedor %s %s: %w", p.Programa(), verbo, err)
	}
	if stdout.desbordado {
		return nil, fmt.Errorf("proveedor %s %s: la salida pasa de %d bytes", p.Programa(), verbo, maxStdout)
	}
	return stdout.Bytes(), nil
}

// InvocarJSON invoca y decodifica la salida en salida (nil = ignorarla). Un
// error de formato nunca cita la salida del proveedor.
func (p Proveedor) InvocarJSON(ctx context.Context, verbo string, c Contexto, entrada, salida any) error {
	b, err := p.Invocar(ctx, verbo, c, entrada)
	if err != nil {
		return err
	}
	if salida == nil {
		return nil
	}
	if err := decodificar(b, salida); err != nil {
		return fmt.Errorf("proveedor %s %s: %w", p.Programa(), verbo, err)
	}
	return nil
}

// decodificar lee un único documento JSON. Los errores del decodificador de
// encoding/json pueden citar el valor ofensivo; aquí solo se dice qué campo o
// qué desplazamiento falló.
func decodificar(b []byte, destino any) error {
	if len(bytes.TrimSpace(b)) == 0 {
		return errors.New("salida vacía: se esperaba un objeto JSON")
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	if err := dec.Decode(destino); err != nil {
		var se *json.SyntaxError
		var te *json.UnmarshalTypeError
		switch {
		case errors.As(err, &se):
			return fmt.Errorf("la salida no es JSON válido (byte %d)", se.Offset)
		case errors.As(err, &te):
			return fmt.Errorf("la salida tiene un tipo inesperado en %q (se esperaba %s)", te.Field, te.Type)
		}
		return errors.New("la salida no es JSON válido")
	}
	if dec.More() {
		return errors.New("la salida lleva más de un documento JSON")
	}
	return nil
}

// entorno arma el entorno del proceso: la base (mínima por defecto) más las AMNESIA_*.
func (p Proveedor) entorno(c Contexto) []string {
	base := p.Entorno
	if base == nil {
		base = workspace.EntornoMinimo(nil)
	}
	propias := c.variables()
	env := make([]string, 0, len(base)+len(propias))
	for _, kv := range base {
		k, _, _ := strings.Cut(kv, "=")
		if _, pisa := propias[k]; !pisa {
			env = append(env, kv)
		}
	}
	for _, k := range []string{"AMNESIA_WORKSPACE", "AMNESIA_CARD", "AMNESIA_ENV", "AMNESIA_WORKTREE", "AMNESIA_URL"} {
		env = append(env, k+"="+propias[k])
	}
	return env
}

// textoStderr deja la cola de stderr en una línea corta para un mensaje de error.
func textoStderr(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > maxStderrEnError {
		s = "…" + s[len(s)-maxStderrEnError:]
	}
	return strings.ToValidUTF8(s, "")
}

// topeBuffer acumula hasta max bytes y descarta el resto, marcándolo. No
// embebe bytes.Buffer a propósito: su ReadFrom promovido saltaría el tope.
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
		return len(p), nil // sigue leyendo para no bloquear al proceso
	}
	return b.buf.Write(p)
}

func (b *topeBuffer) Bytes() []byte  { return b.buf.Bytes() }
func (b *topeBuffer) String() string { return b.buf.String() }

// colaBuffer guarda los últimos max bytes que se le escriben y descarta lo más
// antiguo: para stderr importa el final (el error), no el principio (los logs
// de arranque). Como topeBuffer, no embebe bytes.Buffer para no saltarse el tope.
type colaBuffer struct {
	buf []byte
	max int
}

func (b *colaBuffer) Write(p []byte) (int, error) {
	n := len(p)
	if len(p) >= b.max {
		p = p[len(p)-b.max:]
		b.buf = append(b.buf[:0], p...)
		return n, nil
	}
	b.buf = append(b.buf, p...)
	if sobra := len(b.buf) - b.max; sobra > 0 {
		b.buf = b.buf[:copy(b.buf, b.buf[sobra:])]
	}
	return n, nil
}

func (b *colaBuffer) String() string { return string(b.buf) }
