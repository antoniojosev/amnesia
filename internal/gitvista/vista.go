// Package gitvista responde a la superficie Git de una tarjeta. Con la rama en
// checkout se comporta como el control de código de VS Code: cambios preparados
// (HEAD↔índice), cambios (índice↔árbol), sin seguimiento, stashes e historial,
// también en un repo sin commits, y acepta sus acciones (acciones.go). Sin
// checkout, muestra la rama contra su base y sólo lee.
package gitvista

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	gitad "github.com/antoniojosev/amnesia/internal/adapters/git"
	"github.com/antoniojosev/amnesia/internal/archivos"
)

const (
	maxCommitsConBase = 50
	maxCommitsSinBase = 20
	maxSinSeguimiento = 500
	// MaxDiff es el tamaño máximo del diff de un archivo.
	MaxDiff = 1 << 20
)

// ErrCommitInvalido: el hash no tiene forma de hash.
var ErrCommitInvalido = errors.New("commit inválido")

var reHash = regexp.MustCompile(`^[0-9a-f]{4,64}$`)

// Consulta describe dónde y de qué rama preguntar.
type Consulta struct {
	Raiz archivos.Raiz
	Repo string
	// Rama de la tarjeta ("" = la que haya en Raiz.Dir).
	Rama string
	// RamaCheckout: la rama real del checkout cuando no es Rama (informativo).
	RamaCheckout string
	// Bases candidatas, en orden; si ninguna resuelve se detecta la por defecto.
	Bases []string
	// Clave de la tarjeta: a dónde van las preguntas de git (ver Preguntas).
	Clave string
}

type Cambio struct {
	Ruta string `json:"ruta"`
	// Origen: la ruta previa de un renombrado.
	Origen   string `json:"origen,omitempty"`
	Estado   string `json:"estado"` // M | A | D | R | U
	Anadidas int    `json:"anadidas"`
	Quitadas int    `json:"quitadas"`
}

type Commit struct {
	Hash    string `json:"hash"`
	Corto   string `json:"corto"`
	Mensaje string `json:"mensaje"`
	Autor   string `json:"autor"`
	Fecha   string `json:"fecha"`
	SinPush bool   `json:"sin_push"`
}

type Estado struct {
	Tipo         string `json:"raiz_tipo"`
	SoloLectura  bool   `json:"solo_lectura"`
	Repo         string `json:"repo"`
	Rama         string `json:"rama"`
	Base         string `json:"base"`
	RamaCheckout string `json:"rama_checkout"`
	Adelante     int    `json:"adelante"`
	Atras        int    `json:"atras"`
	SinPush      int    `json:"sin_push"`
	SinCommit    int    `json:"sin_commit"`
	// SinCommits: la rama en checkout aún no tiene ningún commit.
	SinCommits bool `json:"sin_commits"`
	// Escribible: acepta acciones (rama en checkout y raíz no de solo lectura).
	Escribible bool `json:"escribible"`
	// Upstream de la rama ("" si nunca se subió).
	Upstream   string   `json:"upstream"`
	Preparados []Cambio `json:"preparados"` // HEAD↔índice; sólo con árbol
	// Cambios: índice↔árbol con árbol; sin él, la rama contra su base.
	Cambios        []Cambio `json:"cambios"`
	SinSeguimiento []string `json:"sin_seguimiento"`
	Commits        []Commit `json:"commits"`
	Stashes        []Stash  `json:"stashes"` // sólo con árbol
}

type Stash struct {
	Indice  int    `json:"indice"`
	Mensaje string `json:"mensaje"`
	Fecha   string `json:"fecha"`
}

type Diff struct {
	Ruta     string `json:"ruta"`
	Diff     string `json:"diff"`
	Truncado bool   `json:"truncado"`
}

// Vista consulta git. El cero es utilizable (push/pull/fetch sin poder preguntar).
type Vista struct {
	Timeout time.Duration // por comando; 0 = TimeoutPorDefecto
	// Preguntas y Ayudante (ejecutable askpass, el propio binario) dejan que
	// push/pull/fetch pidan contraseña o passphrase a la interfaz.
	Preguntas *Preguntas
	Ayudante  string
}

// contexto es lo resuelto de una consulta.
type contexto struct {
	dir      string
	rama     string // nombre a mostrar
	ref      string // ref a comparar; "" si la rama no existe en este repo
	base     string // nombre mostrado de la base; "" si no resuelve
	baseRef  string
	mb       string // merge-base base..ref
	conArbol bool   // Dir tiene la rama en checkout: cuentan los cambios sin commit
	sinNacer bool   // la rama en checkout no tiene commits (ref = "HEAD", sin historia)
}

func (v Vista) resolver(ctx context.Context, q Consulta) contexto {
	dir := q.Raiz.Dir
	g := gitad.Cliente{Timeout: v.Timeout}
	actual := g.RamaActual(ctx, dir)
	c := contexto{dir: dir, rama: q.Rama}
	if c.rama == "" {
		c.rama = actual
	}
	switch {
	case c.rama == "": // detached sin rama de tarjeta
		c.ref, c.conArbol = "HEAD", true
		if s, err := v.git(ctx, dir, "rev-parse", "--short", "HEAD"); err == nil {
			c.rama = strings.TrimSpace(s)
		}
	case v.refExiste(ctx, dir, "refs/heads/"+c.rama):
		c.ref, c.conArbol = "refs/heads/"+c.rama, actual == c.rama
	case v.refExiste(ctx, dir, "refs/remotes/origin/"+c.rama):
		c.ref = "refs/remotes/origin/" + c.rama
	case actual != "" && actual == c.rama: // en checkout pero sin commits todavía
		c.ref, c.conArbol, c.sinNacer = "HEAD", true, true
	}
	if c.ref == "" || c.sinNacer {
		return c
	}
	for _, cand := range q.Bases {
		b := limpiarBase(cand)
		if b == "" {
			continue
		}
		for _, r := range []string{b, "origin/" + b} {
			if v.refExiste(ctx, dir, r) {
				c.base, c.baseRef = b, r
				break
			}
		}
		if c.base != "" {
			break
		}
	}
	if c.base == "" {
		if b, err := g.RamaPorDefecto(ctx, dir); err == nil && v.refExiste(ctx, dir, b) {
			c.base, c.baseRef = b, b
		}
	}
	if c.baseRef != "" {
		if s, err := v.git(ctx, dir, "merge-base", c.baseRef, c.ref); err == nil {
			c.mb = strings.TrimSpace(s)
		}
	}
	return c
}

// Estado arma la vista Git de la tarjeta.
func (v Vista) Estado(ctx context.Context, q Consulta) (e Estado, err error) {
	// Listas siempre como [] en JSON, nunca null: la interfaz las recorre sin comprobar.
	defer func() {
		if e.Cambios == nil {
			e.Cambios = []Cambio{}
		}
		if e.SinSeguimiento == nil {
			e.SinSeguimiento = []string{}
		}
		if e.Preparados == nil {
			e.Preparados = []Cambio{}
		}
		if e.Commits == nil {
			e.Commits = []Commit{}
		}
		if e.Stashes == nil {
			e.Stashes = []Stash{}
		}
	}()
	return v.estado(ctx, q)
}

func (v Vista) estado(ctx context.Context, q Consulta) (Estado, error) {
	c := v.resolver(ctx, q)
	e := Estado{
		Tipo: q.Raiz.Tipo, SoloLectura: q.Raiz.SoloLectura, Repo: q.Repo, Rama: c.rama, Base: c.base, RamaCheckout: q.RamaCheckout,
		Cambios: []Cambio{}, SinSeguimiento: []string{}, Commits: []Commit{},
	}
	if c.ref == "" {
		return e, nil
	}
	dir := c.dir

	if c.conArbol {
		v.arbol(ctx, q, c, &e)
		return e, nil
	}

	v.contarContraBase(ctx, c, &e)

	// Commits de la rama (contra su base si la hay).
	rango, max := []string{c.ref}, maxCommitsSinBase
	if c.baseRef != "" {
		rango, max = []string{c.baseRef + ".." + c.ref}, maxCommitsConBase
	}
	e.Commits = v.log(ctx, dir, max, rango...)
	if c.baseRef == "" {
		e.Adelante = len(e.Commits)
	}
	e.SinPush = v.marcarSinPush(ctx, c, &e)

	// Lo que cambió la rama respecto a su base.
	if c.mb != "" {
		e.Cambios = v.cambios(ctx, dir, c.mb, c.ref)
	}
	return e, nil
}

// arbol llena el estado de un checkout como lo ve VS Code.
func (v Vista) arbol(ctx context.Context, q Consulta, c contexto, e *Estado) {
	dir := c.dir
	e.SinCommits = c.sinNacer
	e.Escribible = !q.Raiz.SoloLectura
	e.Stashes = v.stashes(ctx, dir)
	e.Upstream = v.upstream(ctx, dir, c.rama)
	e.Preparados = v.cambios(ctx, dir, "--cached") // sin HEAD, git compara con el árbol vacío
	e.Cambios = v.cambios(ctx, dir)
	if s, err := v.git(ctx, dir, "ls-files", "--others", "--exclude-standard", "-z"); err == nil {
		e.SinSeguimiento = partirNUL(s)
		if len(e.SinSeguimiento) > maxSinSeguimiento {
			e.SinSeguimiento = e.SinSeguimiento[:maxSinSeguimiento]
		}
	}
	if s, err := v.git(ctx, dir, "status", "--porcelain=v1", "-z"); err == nil {
		e.SinCommit = contarPorcelain(s)
	}
	if c.sinNacer {
		return
	}
	v.contarContraBase(ctx, c, e)
	e.Commits = v.log(ctx, dir, maxCommitsConBase, c.ref) // historial completo de la rama
	e.SinPush = v.marcarSinPush(ctx, c, e)
}

// contarContraBase: cuántos commits va la rama por delante y por detrás de su base.
func (v Vista) contarContraBase(ctx context.Context, c contexto, e *Estado) {
	if c.baseRef == "" {
		return
	}
	if s, err := v.git(ctx, c.dir, "rev-list", "--left-right", "--count", c.baseRef+"..."+c.ref); err == nil {
		if f := strings.Fields(s); len(f) == 2 {
			fmt.Sscan(f[0], &e.Atras)
			fmt.Sscan(f[1], &e.Adelante)
		}
	}
}

// cambios corre `diff --name-status` y `--numstat` con los mismos argumentos.
func (v Vista) cambios(ctx context.Context, dir string, fin ...string) []Cambio {
	args := []string{"diff", "-z", "-M", "--no-color"}
	ns, err1 := v.git(ctx, dir, append(append(args, "--name-status"), fin...)...)
	nu, err2 := v.git(ctx, dir, append(append(args, "--numstat"), fin...)...)
	if err1 != nil || err2 != nil {
		return nil
	}
	return parsearCambios(ns, nu)
}

func (v Vista) log(ctx context.Context, dir string, max int, rango ...string) []Commit {
	s, err := v.git(ctx, dir, append([]string{"log", "--no-color", fmt.Sprintf("--max-count=%d", max), formatoLog}, rango...)...)
	if err != nil {
		return nil
	}
	return parsearLog(s)
}

// marcarSinPush marca los commits que el remoto no tiene y da cuántos son. Sin
// upstream ni origin/<rama>, la rama nunca se subió: todos van sin push.
func (v Vista) marcarSinPush(ctx context.Context, c contexto, e *Estado) int {
	remoto := v.upstream(ctx, c.dir, c.rama)
	if remoto == "" && v.refExiste(ctx, c.dir, "refs/remotes/origin/"+c.rama) {
		remoto = "refs/remotes/origin/" + c.rama
	}
	if remoto == "" {
		for i := range e.Commits {
			e.Commits[i].SinPush = true
		}
		return e.Adelante
	}
	s, err := v.git(ctx, c.dir, "rev-list", "--max-count=1000", remoto+".."+c.ref)
	if err != nil {
		return 0
	}
	pend := map[string]bool{}
	for _, h := range strings.Fields(s) {
		pend[h] = true
	}
	for i := range e.Commits {
		e.Commits[i].SinPush = pend[e.Commits[i].Hash]
	}
	return len(pend)
}

// upstream da el upstream configurado de la rama ("" si no tiene).
func (v Vista) upstream(ctx context.Context, dir, rama string) string {
	if rama == "" || strings.HasPrefix(rama, "-") {
		return ""
	}
	s, err := v.git(ctx, dir, "rev-parse", "--abbrev-ref", "--symbolic-full-name", rama+"@{u}")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(s)
}

func (v Vista) stashes(ctx context.Context, dir string) []Stash {
	s, err := v.git(ctx, dir, "stash", "list", "--format=%gs%x1f%aI%x1e")
	if err != nil {
		return nil
	}
	var out []Stash
	for _, reg := range strings.Split(s, "\x1e") {
		reg = strings.TrimLeft(reg, "\n")
		p := strings.Split(reg, "\x1f")
		if len(p) < 2 {
			continue
		}
		out = append(out, Stash{Indice: len(out), Mensaje: p[0], Fecha: p[1]})
	}
	return out
}

// Diff devuelve el diff unificado de un archivo: el de un commit; con la rama en
// checkout, el preparado (HEAD↔índice) si preparado, si no el del árbol
// (índice↔disco); sin checkout, el de la rama contra su base.
func (v Vista) Diff(ctx context.Context, q Consulta, ruta, commit string, preparado bool) (Diff, error) {
	_, limpia, err := q.Raiz.RutaSegura(ruta)
	if err != nil {
		return Diff{}, err
	}
	if limpia == "" {
		return Diff{}, fmt.Errorf("%w: falta la ruta", archivos.ErrRutaInvalida)
	}
	dir := q.Raiz.Dir
	var args []string
	aceptar1 := false
	if commit != "" {
		if !reHash.MatchString(commit) {
			return Diff{}, ErrCommitInvalido
		}
		args = []string{"show", "--format=", "--no-color", "-M", commit, "--", limpia}
	} else {
		c := v.resolver(ctx, q)
		if c.ref == "" {
			return Diff{Ruta: limpia}, nil
		}
		switch {
		case c.conArbol && preparado:
			args = []string{"diff", "--cached", "--no-color", "-M", "--", limpia}
		case c.conArbol && v.sinSeguimiento(ctx, dir, limpia):
			args, aceptar1 = []string{"diff", "--no-index", "--no-color", "--", "/dev/null", limpia}, true
		case c.conArbol:
			args = []string{"diff", "--no-color", "-M", "--", limpia}
		case c.mb == "":
			return Diff{Ruta: limpia}, nil
		default:
			args = []string{"diff", "--no-color", "-M", c.mb, c.ref, "--", limpia}
		}
	}
	s, cortado, err := v.salida(ctx, dir, MaxDiff, aceptar1, args...)
	if err != nil {
		return Diff{}, err
	}
	return Diff{Ruta: limpia, Diff: s, Truncado: cortado}, nil
}

func (v Vista) sinSeguimiento(ctx context.Context, dir, ruta string) bool {
	s, err := v.git(ctx, dir, "ls-files", "--others", "--exclude-standard", "-z", "--", ruta)
	return err == nil && strings.TrimRight(s, "\x00") != ""
}
