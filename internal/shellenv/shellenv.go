// Package shellenv lee el entorno que deja la shell de inicio de sesión de la
// persona (lo que exporta su ~/.zshrc, ~/.bashrc, ~/.profile…), para que las
// terminales y los agentes que lanza amnesia vean lo mismo que una terminal
// abierta a mano: el PATH de nvm/fnm, AWS_PROFILE, las URL de sus herramientas.
//
// Es lo que hacen VS Code, Zed u Orca: correr la shell como de login e
// interactiva una vez, leer su entorno y guardarlo. Se vuelve a leer cuando
// cambia alguno de los archivos de inicio de la shell. Si falla (la shell no
// existe, tarda más que el plazo, su configuración se rompe), se recuerda el
// error para mostrarlo y no se reintenta hasta que pase un rato o cambie un
// archivo de inicio: nunca bloquea cada terminal con un plazo vencido.
//
// El entorno leído no sale de esta máquina: solo se usa para lanzar procesos de
// la misma persona. Qué parte reciben se decide por workspace (ver workspace.Entorno).
package shellenv

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Marca delimita el volcado del entorno en la salida de la shell: lo que
// impriman los archivos de inicio (banners, avisos de p10k) queda fuera.
const Marca = "__AMNESIA_ENV_7f3c__"

// EnvResolviendo va en el entorno de la shell mientras se lee: un archivo de
// inicio puede saltarse lo lento o interactivo (como VSCODE_RESOLVING_ENVIRONMENT).
const EnvResolviendo = "AMNESIA_RESOLVING_ENV"

const (
	// PlazoPorDefecto es lo más que se espera a la shell.
	PlazoPorDefecto = 10 * time.Second
	// ReintentoPorDefecto es cuánto se espera tras un fallo antes de volver a intentar.
	ReintentoPorDefecto = 2 * time.Minute
	// maxSalida acota lo que se lee de la shell.
	maxSalida = 4 << 20
)

// descartadas no se heredan nunca: describen la shell que se usó para leer el
// entorno, no a la persona, o las fija amnesia en cada proceso.
var descartadas = map[string]bool{
	"PWD": true, "OLDPWD": true, "SHLVL": true, "_": true, "TERM": true,
	"COLUMNS": true, "LINES": true, "PS1": true, "PS2": true, "PROMPT": true, "RPROMPT": true,
	EnvResolviendo: true,
}

// Descartada dice si una variable de la shell no se hereda nunca.
func Descartada(nombre string) bool {
	return descartadas[nombre] || strings.HasPrefix(nombre, "AMNESIA_")
}

// Estado es lo que se sabe de la última lectura, para mostrarlo.
type Estado struct {
	Shell     string    `json:"shell"`
	OK        bool      `json:"ok"`
	Error     string    `json:"error,omitempty"`
	Variables int       `json:"variables,omitempty"`
	Leido     time.Time `json:"leido,omitempty"`
}

// Resolutor lee y guarda el entorno de la shell. El valor cero no sirve: usar Nuevo.
type Resolutor struct {
	shell     string
	binario   string   // el ejecutable de amnesia: vuelca su entorno en JSON
	base      []string // entorno con que se lanza la shell
	plazo     time.Duration
	reintento time.Duration
	ahora     func() time.Time
	archivos  func() []string // archivos de inicio cuya fecha invalida lo leído
	// AlLeer, si no es nil, recibe cada entorno leído con éxito (p. ej. para
	// registrar los valores secretos que hay que tachar).
	AlLeer func(map[string]string)

	mu     sync.Mutex
	env    map[string]string
	firma  string
	estado Estado
	falla  time.Time
}

// Opciones de Nuevo.
type Opciones struct {
	Shell     string        // vacío = $SHELL
	Binario   string        // ejecutable de amnesia (obligatorio)
	Base      []string      // entorno con que se lanza la shell
	Plazo     time.Duration // 0 = PlazoPorDefecto
	Reintento time.Duration // 0 = ReintentoPorDefecto
	Home      string        // vacío = os.UserHomeDir
}

// Nuevo arma un resolutor. Devuelve nil si no hay shell que usar (Windows, o
// $SHELL vacía o inexistente): quien lo use sigue con el entorno mínimo.
func Nuevo(o Opciones) *Resolutor {
	sh := o.Shell
	if sh == "" {
		sh = os.Getenv("SHELL")
	}
	if sh == "" || o.Binario == "" || !filepath.IsAbs(sh) {
		return nil
	}
	if st, err := os.Stat(sh); err != nil || st.IsDir() {
		return nil
	}
	home := o.Home
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	r := &Resolutor{
		shell: sh, binario: o.Binario, base: o.Base,
		plazo: o.Plazo, reintento: o.Reintento, ahora: time.Now,
		archivos: func() []string { return ArchivosInicio(sh, home) },
	}
	if r.plazo <= 0 {
		r.plazo = PlazoPorDefecto
	}
	if r.reintento <= 0 {
		r.reintento = ReintentoPorDefecto
	}
	r.estado.Shell = sh
	return r
}

// ArchivosInicio son los archivos que una shell de login e interactiva lee al
// arrancar (los que existan o no: crear uno también invalida lo leído).
func ArchivosInicio(shell, home string) []string {
	if home == "" {
		return nil
	}
	j := func(n ...string) []string {
		out := make([]string, len(n))
		for i, x := range n {
			out[i] = filepath.Join(home, x)
		}
		return out
	}
	comunes := []string{"/etc/profile", "/etc/environment"}
	switch filepath.Base(shell) {
	case "zsh":
		zd := os.Getenv("ZDOTDIR")
		if zd == "" {
			zd = home
		}
		out := comunes
		for _, n := range []string{".zshenv", ".zprofile", ".zshrc", ".zlogin"} {
			out = append(out, filepath.Join(zd, n))
		}
		return append(out, "/etc/zsh/zshenv", "/etc/zsh/zprofile", "/etc/zsh/zshrc", "/etc/zshenv", "/etc/zprofile", "/etc/zshrc")
	case "bash":
		return append(comunes, j(".bash_profile", ".bash_login", ".profile", ".bashrc")...)
	case "fish":
		return append(comunes, j(".config/fish/config.fish")...)
	}
	return append(comunes, j(".profile")...)
}

// firma resume la fecha y el tamaño de los archivos de inicio.
func firma(archivos []string) string {
	var b strings.Builder
	for _, a := range archivos {
		if st, err := os.Stat(a); err == nil {
			fmt.Fprintf(&b, "%s:%d:%d;", a, st.ModTime().UnixNano(), st.Size())
		}
	}
	return b.String()
}

// Entorno devuelve el entorno de la shell (sin las variables descartadas). Lee
// la shell la primera vez, cuando cambió un archivo de inicio, y tras un fallo
// cuando pasó el tiempo de reintento. El mapa devuelto es una copia.
func (r *Resolutor) Entorno() (map[string]string, error) {
	if r == nil {
		return nil, errors.New("sin shell")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	f := firma(r.archivos())
	switch {
	case r.env != nil && f == r.firma:
		return copiar(r.env), nil
	case !r.estado.OK && !r.falla.IsZero() && f == r.firma && r.ahora().Sub(r.falla) < r.reintento:
		return nil, errors.New(r.estado.Error)
	}
	env, err := r.leer()
	r.firma = f
	r.estado.Leido = r.ahora()
	if err != nil {
		r.env = nil
		r.falla = r.ahora()
		r.estado.OK, r.estado.Error, r.estado.Variables = false, err.Error(), 0
		return nil, err
	}
	r.env, r.falla = env, time.Time{}
	r.estado.OK, r.estado.Error, r.estado.Variables = true, "", len(env)
	if r.AlLeer != nil {
		r.AlLeer(copiar(env))
	}
	return copiar(env), nil
}

// Estado es lo que se sabe de la última lectura (sin forzar una nueva).
func (r *Resolutor) Estado() Estado {
	if r == nil {
		return Estado{}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.estado
}

// Problema es el error de la última lectura ("" si fue bien o aún no se leyó).
func (r *Resolutor) Problema() string {
	if r == nil {
		return ""
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.estado.Error
}

// leer corre la shell de login e interactiva y vuelca el entorno con el propio
// binario de amnesia (`amnesia __entorno`), que lo imprime en JSON entre marcas:
// no depende de `env -0` ni de cómo cita cada shell.
func (r *Resolutor) leer() (map[string]string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), r.plazo)
	defer cancel()
	cmd := exec.CommandContext(ctx, r.shell, "-l", "-i", "-c", citar(r.binario)+" __entorno")
	cmd.Env = append(append([]string{}, r.base...), EnvResolviendo+"=1", "TERM=dumb", "COLUMNS=80", "LINES=24")
	cmd.Stdin = nil // /dev/null: un archivo de inicio que pregunte algo no bloquea
	if d, err := os.UserHomeDir(); err == nil {
		cmd.Dir = d
	}
	var out, errOut limitado
	out.max, errOut.max = maxSalida, 64<<10
	cmd.Stdout, cmd.Stderr = &out, &errOut
	prepararGrupo(cmd)
	err := cmd.Run()
	if ctx.Err() != nil {
		return nil, fmt.Errorf("la shell %s tardó más de %s en arrancar (revisa tu archivo de inicio)", filepath.Base(r.shell), r.plazo)
	}
	env, perr := Parsear(out.Bytes())
	if perr == nil {
		return env, nil
	}
	if err != nil {
		msg := strings.TrimSpace(ultimaLinea(errOut.String()))
		if msg == "" {
			msg = err.Error()
		}
		return nil, fmt.Errorf("la shell %s falló al arrancar: %s", filepath.Base(r.shell), msg)
	}
	return nil, perr
}

// Parsear saca el entorno de la salida de la shell: el JSON entre las dos marcas.
func Parsear(b []byte) (map[string]string, error) {
	m := []byte(Marca)
	i := bytes.Index(b, m)
	if i < 0 {
		return nil, errors.New("la shell no devolvió su entorno")
	}
	resto := b[i+len(m):]
	j := bytes.Index(resto, m)
	if j < 0 {
		return nil, errors.New("la shell devolvió su entorno incompleto")
	}
	var crudo map[string]string
	if err := json.Unmarshal(resto[:j], &crudo); err != nil {
		return nil, fmt.Errorf("entorno ilegible: %w", err)
	}
	out := make(map[string]string, len(crudo))
	for k, v := range crudo {
		if k == "" || Descartada(k) || strings.ContainsAny(k, "=\x00") || strings.ContainsRune(v, 0) {
			continue
		}
		out[k] = v
	}
	if out["PATH"] == "" {
		return nil, errors.New("la shell devolvió un entorno sin PATH")
	}
	return out, nil
}

// Volcar escribe el entorno del proceso en JSON entre marcas (lo que corre
// `amnesia __entorno` dentro de la shell).
func Volcar(w interface{ Write([]byte) (int, error) }, environ []string) error {
	m := make(map[string]string, len(environ))
	for _, kv := range environ {
		if k, v, ok := strings.Cut(kv, "="); ok && k != "" {
			m[k] = v
		}
	}
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	_, err = w.Write([]byte("\n" + Marca + string(b) + Marca + "\n"))
	return err
}

// citar pone una ruta entre comillas simples (sh, bash, zsh y fish las leen igual
// mientras la ruta no lleve comillas simples ni barras invertidas).
func citar(s string) string {
	if !strings.ContainsAny(s, `'\`) {
		return "'" + s + "'"
	}
	return "'" + strings.NewReplacer(`\`, `\\`, `'`, `'\''`).Replace(s) + "'"
}

func copiar(m map[string]string) map[string]string {
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func ultimaLinea(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.LastIndexByte(s, '\n'); i >= 0 {
		s = s[i+1:]
	}
	if len(s) > 300 {
		s = s[:300]
	}
	return s
}

// limitado es un buffer que deja de crecer al llegar a max.
type limitado struct {
	bytes.Buffer
	max int
}

func (l *limitado) Write(p []byte) (int, error) {
	if falta := l.max - l.Len(); falta > 0 {
		if len(p) > falta {
			l.Buffer.Write(p[:falta])
		} else {
			l.Buffer.Write(p)
		}
	}
	return len(p), nil
}
