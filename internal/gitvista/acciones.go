package gitvista

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/antoniojosev/amnesia/internal/archivos"
)

// TimeoutLargo limita el commit (hooks). TimeoutRemoto, push/pull/fetch,
// que además pueden esperar a que la persona escriba su contraseña.
const (
	TimeoutLargo  = 2 * time.Minute
	TimeoutRemoto = 5 * time.Minute
)

const maxSalidaAccion = 64 << 10

var (
	// ErrNoEscribible: la tarjeta no tiene su rama en checkout o la raíz es de solo lectura.
	ErrNoEscribible = errors.New("esta vista git es de solo lectura")
	// ErrAccionInvalida: acción desconocida o con argumentos que no cuadran.
	ErrAccionInvalida = errors.New("acción inválida")
	// ErrGit: git rechazó la acción (nada que commitear, push rechazado, conflicto…).
	ErrGit = errors.New("git rechazó la acción")
)

// Acciones que acepta Ejecutar, las del control de código de VS Code.
const (
	Preparar       = "preparar"        // Rutas o Todo: git add
	Despreparar    = "despreparar"     // Rutas o Todo: git restore --staged
	Descartar      = "descartar"       // Rutas o Todo: vuelve el árbol al índice; borra lo sin seguimiento
	HacerCommit    = "commit"          // Mensaje; Enmendar; Todo prepara todo antes si no hay nada preparado
	DeshacerCommit = "deshacer-commit" // git reset --soft HEAD~1: los cambios vuelven a preparados
	Guardar        = "stash"           // Mensaje opcional; SinSeguimiento incluye los sin seguimiento
	AplicarStash   = "stash-aplicar"   // Indice
	SacarStash     = "stash-pop"       // Indice
	BorrarStash    = "stash-borrar"    // Indice
	Subir          = "push"            // sin upstream, lo crea en origin
	Traer          = "pull"            // sólo avance rápido
	Buscar         = "fetch"
)

// Accion es lo que pide la interfaz.
type Accion struct {
	Accion         string   `json:"accion"`
	Rutas          []string `json:"rutas"`
	Todo           bool     `json:"todo"`
	Mensaje        string   `json:"mensaje"`
	Enmendar       bool     `json:"enmendar"`
	SinSeguimiento bool     `json:"sin_seguimiento"`
	Indice         int      `json:"indice"`
}

// Resultado lleva lo que git dijo, para mostrarlo tal cual.
type Resultado struct {
	Salida string `json:"salida"`
}

// Ejecutar corre una acción sobre el checkout de la tarjeta.
func (v Vista) Ejecutar(ctx context.Context, q Consulta, a Accion) (Resultado, error) {
	c := v.resolver(ctx, q)
	if !c.conArbol || q.Raiz.SoloLectura {
		return Resultado{}, ErrNoEscribible
	}
	rutas, err := rutasSeguras(q.Raiz, a.Rutas)
	if err != nil {
		return Resultado{}, err
	}
	conRutas := func() error {
		if !a.Todo && len(rutas) == 0 {
			return fmt.Errorf("%w: faltan las rutas", ErrAccionInvalida)
		}
		return nil
	}
	d := c.dir
	switch a.Accion {
	case Preparar:
		if err := conRutas(); err != nil {
			return Resultado{}, err
		}
		if a.Todo {
			return v.correr(ctx, d, 0, lit, "add", "-A")
		}
		return v.correr(ctx, d, 0, append([]string{lit, "add", "-A", "--"}, rutas...)...)
	case Despreparar:
		if err := conRutas(); err != nil {
			return Resultado{}, err
		}
		if c.sinNacer { // sin HEAD no hay a qué volver: se sacan del índice
			if a.Todo {
				return v.correr(ctx, d, 0, lit, "rm", "--cached", "-r", "-q", "--", ".")
			}
			return v.correr(ctx, d, 0, append([]string{lit, "rm", "--cached", "-r", "-q", "--ignore-unmatch", "--"}, rutas...)...)
		}
		if a.Todo {
			return v.correr(ctx, d, 0, "reset", "-q")
		}
		return v.correr(ctx, d, 0, append([]string{lit, "restore", "--staged", "--"}, rutas...)...)
	case Descartar:
		if err := conRutas(); err != nil {
			return Resultado{}, err
		}
		return v.descartar(ctx, d, a.Todo, rutas)
	case HacerCommit:
		msg := strings.TrimSpace(a.Mensaje)
		if msg == "" && !a.Enmendar {
			return Resultado{}, fmt.Errorf("%w: falta el mensaje", ErrAccionInvalida)
		}
		if a.Enmendar && c.sinNacer {
			return Resultado{}, fmt.Errorf("%w: no hay commit que enmendar", ErrAccionInvalida)
		}
		if a.Todo && !v.hayPreparados(ctx, d) {
			if _, err := v.correr(ctx, d, 0, lit, "add", "-A"); err != nil {
				return Resultado{}, err
			}
		}
		args := []string{"commit"}
		if a.Enmendar {
			args = append(args, "--amend")
			if msg == "" {
				args = append(args, "--no-edit")
			}
		}
		if msg != "" {
			args = append(args, "-m", msg)
		}
		return v.correr(ctx, d, TimeoutLargo, args...)
	case DeshacerCommit:
		if c.sinNacer {
			return Resultado{}, fmt.Errorf("%w: no hay commits", ErrAccionInvalida)
		}
		if v.refExiste(ctx, d, "HEAD~1") {
			return v.correr(ctx, d, 0, "reset", "--soft", "HEAD~1")
		}
		// El primer commit: la rama vuelve a no tener commits; el índice queda igual.
		return v.correr(ctx, d, 0, "update-ref", "-d", "HEAD")
	case Guardar:
		args := []string{"stash", "push"}
		if a.SinSeguimiento {
			args = append(args, "--include-untracked")
		}
		if m := strings.TrimSpace(a.Mensaje); m != "" {
			args = append(args, "-m", m)
		}
		return v.correr(ctx, d, 0, args...)
	case AplicarStash, SacarStash, BorrarStash:
		if a.Indice < 0 {
			return Resultado{}, fmt.Errorf("%w: índice de stash", ErrAccionInvalida)
		}
		verbo := map[string]string{AplicarStash: "apply", SacarStash: "pop", BorrarStash: "drop"}[a.Accion]
		return v.correr(ctx, d, 0, "stash", verbo, fmt.Sprintf("stash@{%d}", a.Indice))
	case Subir:
		if c.sinNacer {
			return Resultado{}, fmt.Errorf("%w: la rama no tiene commits", ErrAccionInvalida)
		}
		if v.upstream(ctx, d, c.rama) != "" {
			return v.remoto(ctx, q.Clave, d, "push")
		}
		if c.rama == "" || strings.HasPrefix(c.rama, "-") || !v.refExiste(ctx, d, "refs/heads/"+c.rama) {
			return Resultado{}, fmt.Errorf("%w: sin rama para subir", ErrAccionInvalida)
		}
		return v.remoto(ctx, q.Clave, d, "push", "-u", "origin", c.rama)
	case Traer:
		return v.remoto(ctx, q.Clave, d, "pull", "--ff-only")
	case Buscar:
		return v.remoto(ctx, q.Clave, d, "fetch", "--prune")
	}
	return Resultado{}, fmt.Errorf("%w: %q", ErrAccionInvalida, a.Accion)
}

// descartar vuelve los archivos del árbol a como están en el índice; los que
// no tienen seguimiento se borran (como «Descartar cambios» de VS Code).
func (v Vista) descartar(ctx context.Context, dir string, todo bool, rutas []string) (Resultado, error) {
	if todo {
		if _, err := v.correr(ctx, dir, 0, lit, "checkout", "-q", "--", "."); err != nil && !strings.Contains(err.Error(), "did not match") {
			return Resultado{}, err
		}
		return v.correr(ctx, dir, 0, lit, "clean", "-f", "-d", "-q", "--", ".")
	}
	var seguidas, sueltas []string
	for _, r := range rutas {
		if v.sinSeguimiento(ctx, dir, r) {
			sueltas = append(sueltas, r)
		} else {
			seguidas = append(seguidas, r)
		}
	}
	var res Resultado
	if len(seguidas) > 0 {
		r, err := v.correr(ctx, dir, 0, append([]string{lit, "checkout", "-q", "--"}, seguidas...)...)
		if err != nil {
			return r, err
		}
		res = r
	}
	if len(sueltas) > 0 {
		return v.correr(ctx, dir, 0, append([]string{lit, "clean", "-f", "-q", "--"}, sueltas...)...)
	}
	return res, nil
}

func (v Vista) hayPreparados(ctx context.Context, dir string) bool {
	_, _, err := v.salida(ctx, dir, 0, false, "diff", "--cached", "--quiet")
	return err != nil
}

// remoto corre una acción que habla con el remoto; lo que git o ssh pregunten
// (contraseña, passphrase, clave del host) llega a la interfaz como Pregunta.
func (v Vista) remoto(ctx context.Context, clave, dir string, args ...string) (Resultado, error) {
	env, cerrar, err := v.sesionAskpass(ctx, clave)
	if err != nil {
		return Resultado{}, err
	}
	defer cerrar()
	return v.correrEnv(ctx, dir, TimeoutRemoto, env, args...)
}

// correr ejecuta una acción de git: sin prompts ni editor, y con lo que git
// escribió en stdout y stderr como resultado (o como texto del error).
func (v Vista) correr(ctx context.Context, dir string, timeout time.Duration, args ...string) (Resultado, error) {
	return v.correrEnv(ctx, dir, timeout, nil, args...)
}

// correrEnv es correr con un askpass (env de sesionAskpass); sin él, git y ssh
// no pueden preguntar nada y fallan en lugar de quedarse esperando.
func (v Vista) correrEnv(ctx context.Context, dir string, timeout time.Duration, askpass []string, args ...string) (Resultado, error) {
	if timeout <= 0 {
		timeout = v.Timeout
	}
	if timeout <= 0 {
		timeout = TimeoutPorDefecto
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", append([]string{"-c", "color.ui=false"}, args...)...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_EDITOR=true")
	if askpass != nil {
		cmd.Env = append(cmd.Env, askpass...)
	} else {
		cmd.Env = append(cmd.Env, "GIT_ASKPASS=", "SSH_ASKPASS=", "GIT_SSH_COMMAND=ssh -o BatchMode=yes")
	}
	out := &tope{max: maxSalidaAccion}
	cmd.Stdout, cmd.Stderr = out, out
	err := cmd.Run()
	texto := strings.TrimSpace(out.buf.String())
	if err != nil {
		if ctx.Err() != nil {
			return Resultado{}, fmt.Errorf("%w: git %s tardó demasiado", ErrGit, args[0])
		}
		if texto == "" {
			texto = err.Error()
		}
		return Resultado{}, fmt.Errorf("%w: %s", ErrGit, texto)
	}
	return Resultado{Salida: texto}, nil
}

// lit va delante de los comandos con rutas: las rutas son literales, no patrones.
// No va en todos: con él, `stash push --include-untracked` deja lo sin
// seguimiento en el árbol (git 2.4x).
const lit = "--literal-pathspecs"

func rutasSeguras(r archivos.Raiz, rutas []string) ([]string, error) {
	out := make([]string, 0, len(rutas))
	for _, x := range rutas {
		_, limpia, err := r.RutaSegura(x)
		if err != nil {
			return nil, err
		}
		if limpia == "" {
			return nil, fmt.Errorf("%w: ruta vacía", archivos.ErrRutaInvalida)
		}
		out = append(out, limpia)
	}
	return out, nil
}

// DetalleCommit es un commit con su mensaje completo y sus archivos.
type DetalleCommit struct {
	Commit
	Cuerpo   string   `json:"cuerpo"`
	Archivos []Cambio `json:"archivos"`
}

// Commit da el detalle de un commit (contra su primer padre).
func (v Vista) Commit(ctx context.Context, q Consulta, hash string) (DetalleCommit, error) {
	if !reHash.MatchString(hash) {
		return DetalleCommit{}, ErrCommitInvalido
	}
	dir := q.Raiz.Dir
	s, err := v.git(ctx, dir, "show", "-s", "--no-color", "--format=%H%x1f%h%x1f%an%x1f%aI%x1f%s%x1f%b", hash)
	if err != nil {
		return DetalleCommit{}, fmt.Errorf("%w: %v", ErrCommitInvalido, err)
	}
	p := strings.SplitN(strings.TrimRight(s, "\n"), "\x1f", 6)
	if len(p) < 6 {
		return DetalleCommit{}, ErrCommitInvalido
	}
	d := DetalleCommit{
		Commit: Commit{Hash: p[0], Corto: p[1], Autor: p[2], Fecha: p[3], Mensaje: p[4]},
		Cuerpo: strings.TrimSpace(p[5]), Archivos: []Cambio{},
	}
	args := []string{"show", "--format=", "-z", "-M", "--no-color", "--first-parent", "-m"}
	ns, err1 := v.git(ctx, dir, append(append(args, "--name-status"), hash)...)
	nu, err2 := v.git(ctx, dir, append(append(args, "--numstat"), hash)...)
	if err1 == nil && err2 == nil {
		if c := parsearCambios(strings.TrimLeft(ns, "\n"), strings.TrimLeft(nu, "\n")); c != nil {
			d.Archivos = c
		}
	}
	return d, nil
}
