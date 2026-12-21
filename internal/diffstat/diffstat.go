// Package diffstat calcula y cachea cuánto cambió un worktree respecto a su
// base (líneas añadidas/quitadas y archivos). Los handlers HTTP nunca esperan a
// git: sirven el último valor cacheado y el refresco corre en segundo plano.
package diffstat

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Stat es el resumen del diff de un worktree.
type Stat struct {
	Anadidas int `json:"anadidas"`
	Quitadas int `json:"quitadas"`
	Archivos int `json:"archivos"`
}

// Calculador obtiene el Stat de un worktree contra una base.
type Calculador func(ctx context.Context, worktree, base string) (Stat, error)

// Firma identifica el estado del worktree: si no cambia, no se recalcula.
type Firma func(ctx context.Context, worktree string) (string, error)

// Cache guarda el último Stat por worktree y lo refresca en segundo plano.
type Cache struct {
	// Cada es el mínimo entre refrescos de un mismo worktree (por defecto 10 s).
	Cada time.Duration
	// Timeout de cada refresco (por defecto 30 s).
	Timeout time.Duration
	// Calcular y FirmaDe son sustituibles en tests; por defecto usan git.
	Calcular Calculador
	FirmaDe  Firma
	Reloj    func() time.Time

	mu       sync.Mutex
	entradas map[string]*entrada
}

type entrada struct {
	base        string
	stat        Stat
	listo       bool
	firma       string
	revisado    time.Time
	refrescando bool
}

// Consultar devuelve el último valor conocido; ok=false si aún no hay (o git
// no pudo calcularlo). Nunca bloquea: si toca refrescar, lanza una goroutine.
func (c *Cache) Consultar(worktree, base string) (Stat, bool) {
	if worktree == "" {
		return Stat{}, false
	}
	ahora := c.ahora()
	c.mu.Lock()
	if c.entradas == nil {
		c.entradas = map[string]*entrada{}
	}
	e, ok := c.entradas[worktree]
	if !ok {
		e = &entrada{}
		c.entradas[worktree] = e
	}
	if e.base != base {
		e.base, e.firma, e.listo = base, "", false
	}
	cada := c.Cada
	if cada <= 0 {
		cada = 10 * time.Second
	}
	lanzar := !e.refrescando && (e.revisado.IsZero() || ahora.Sub(e.revisado) >= cada)
	if lanzar {
		e.refrescando = true
	}
	stat, listo := e.stat, e.listo
	c.mu.Unlock()
	if lanzar {
		go c.refrescar(worktree, base)
	}
	return stat, listo
}

func (c *Cache) refrescar(worktree, base string) {
	t := c.Timeout
	if t <= 0 {
		t = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), t)
	defer cancel()
	firmaDe, calcular := c.FirmaDe, c.Calcular
	if firmaDe == nil {
		firmaDe = firmaGit
	}
	if calcular == nil {
		calcular = CalcularGit
	}
	c.mu.Lock()
	previa, tenia := c.entradas[worktree].firma, c.entradas[worktree].listo
	c.mu.Unlock()

	firma, errF := firmaDe(ctx, worktree)
	var (
		stat    Stat
		err     error
		calculo bool
	)
	if errF == nil && tenia && firma == previa {
		// HEAD e índice intactos: se conserva el valor.
	} else {
		stat, err = calcular(ctx, worktree, base)
		calculo = true
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	e := c.entradas[worktree]
	e.refrescando, e.revisado = false, c.ahora()
	if !calculo {
		return
	}
	if err != nil {
		e.listo = false
		return
	}
	e.stat, e.listo, e.firma = stat, true, firma
}

func (c *Cache) ahora() time.Time {
	if c.Reloj != nil {
		return c.Reloj()
	}
	return time.Now()
}

// ---- git ----

func git(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.WaitDelay = 2 * time.Second
	if err := cmd.Run(); err != nil {
		return "", err
	}
	return out.String(), nil
}

// firmaGit combina HEAD y la fecha de modificación del índice del worktree.
func firmaGit(ctx context.Context, worktree string) (string, error) {
	head, err := git(ctx, worktree, "rev-parse", "HEAD")
	if err != nil {
		return "", err
	}
	idx, err := git(ctx, worktree, "rev-parse", "--path-format=absolute", "--git-path", "index")
	if err != nil {
		return "", err
	}
	var mt int64
	if st, err := os.Stat(strings.TrimSpace(idx)); err == nil {
		mt = st.ModTime().UnixNano()
	}
	return strings.TrimSpace(head) + ":" + strconv.FormatInt(mt, 10), nil
}

// CalcularGit mide el worktree contra el merge-base con base (local u
// origin/<base>): commits propios + cambios sin commitear en un solo diff
// (así una línea tocada dos veces no cuenta doble), más los archivos sin
// seguimiento. Si no hay base resoluble, solo cuenta contra HEAD.
func CalcularGit(ctx context.Context, worktree, base string) (Stat, error) {
	if _, err := git(ctx, worktree, "rev-parse", "--verify", "-q", "HEAD"); err != nil {
		return Stat{}, err
	}
	ref := "HEAD"
	if base != "" {
		for _, b := range []string{base, "origin/" + base} {
			if mb, err := git(ctx, worktree, "merge-base", b, "HEAD"); err == nil && strings.TrimSpace(mb) != "" {
				ref = strings.TrimSpace(mb)
				break
			}
		}
	}
	out, err := git(ctx, worktree, "diff", "--numstat", ref)
	if err != nil {
		return Stat{}, err
	}
	st := parsearNumstat(out)
	if sin, err := git(ctx, worktree, "ls-files", "--others", "--exclude-standard"); err == nil {
		for _, l := range strings.Split(sin, "\n") {
			if strings.TrimSpace(l) != "" {
				st.Archivos++
			}
		}
	}
	return st, nil
}

func parsearNumstat(out string) Stat {
	var st Stat
	for _, l := range strings.Split(out, "\n") {
		campos := strings.SplitN(l, "\t", 3)
		if len(campos) < 3 {
			continue
		}
		st.Archivos++
		// los binarios salen como "-\t-\tpath": cuentan como archivo sin líneas.
		if a, err := strconv.Atoi(campos[0]); err == nil {
			st.Anadidas += a
		}
		if q, err := strconv.Atoi(campos[1]); err == nil {
			st.Quitadas += q
		}
	}
	return st
}
