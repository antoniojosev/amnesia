package commits

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Objetivo es un worktree vigilado de un tablero. Tarjeta es la que trabaja
// en él (vacía si la sesión no cuelga de una): todo commit de su rama es suyo.
type Objetivo struct {
	Tablero, Tarjeta, Worktree, UltimoSHA string
}

// Cursor persiste el último SHA visto por worktree.
type Cursor interface {
	Leer(worktree string) string
	Guardar(worktree, sha string)
}

// CursorArchivo guarda los SHAs en un JSON con escritura atómica.
type CursorArchivo struct {
	mu   sync.Mutex
	ruta string
	m    map[string]string
}

// NuevoCursorArchivo carga ruta si existe (un archivo corrupto se trata como vacío).
func NuevoCursorArchivo(ruta string) *CursorArchivo {
	c := &CursorArchivo{ruta: ruta, m: map[string]string{}}
	if b, err := os.ReadFile(ruta); err == nil {
		if json.Unmarshal(b, &c.m) != nil || c.m == nil {
			c.m = map[string]string{}
		}
	}
	return c
}

func (c *CursorArchivo) Leer(worktree string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.m[worktree]
}

func (c *CursorArchivo) Guardar(worktree, sha string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.m[worktree] = sha
	b, err := json.MarshalIndent(c.m, "", "  ")
	if err != nil {
		return
	}
	if os.MkdirAll(filepath.Dir(c.ruta), 0o755) != nil {
		return
	}
	tmp, err := os.CreateTemp(filepath.Dir(c.ruta), ".cursor-*")
	if err != nil {
		return
	}
	_, werr := tmp.Write(b)
	cerr := tmp.Close()
	if werr != nil || cerr != nil || os.Rename(tmp.Name(), c.ruta) != nil {
		os.Remove(tmp.Name())
	}
}

// Vigilante sondea los worktrees y avisa de commits nuevos.
type Vigilante struct {
	Escaner Escaner
	Cursor  Cursor // opcional; si nil solo se usa Objetivo.UltimoSHA en memoria

	mu       sync.Mutex
	pendient map[string]bool
	aviso    chan struct{}
	memoria  map[string]string
}

func (v *Vigilante) init() {
	if v.aviso == nil {
		v.aviso = make(chan struct{}, 1)
		v.pendient = map[string]bool{}
		v.memoria = map[string]string{}
	}
}

// Forzar pide escanear worktree ya (p. ej. desde el hook Stop). Solo surte
// efecto con Vigilar en marcha; no bloquea.
func (v *Vigilante) Forzar(worktree string) {
	v.mu.Lock()
	v.init()
	v.pendient[worktree] = true
	v.mu.Unlock()
	select {
	case v.aviso <- struct{}{}:
	default:
	}
}

// Vigilar bloquea hasta que ctx termine. Cada intervalo hace `git rev-parse
// HEAD` por worktree y solo si cambió llama a Nuevos y aplicar. El último SHA
// sale de Cursor, luego de la memoria, luego de Objetivo.UltimoSHA.
func (v *Vigilante) Vigilar(ctx context.Context, worktrees func() []Objetivo, intervalo time.Duration, aplicar func(Objetivo, []Commit)) {
	v.mu.Lock()
	v.init()
	v.mu.Unlock()
	t := time.NewTicker(intervalo)
	defer t.Stop()
	v.ronda(ctx, worktrees(), nil, aplicar)
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			v.ronda(ctx, worktrees(), nil, aplicar)
		case <-v.aviso:
			v.mu.Lock()
			forz := v.pendient
			v.pendient = map[string]bool{}
			v.mu.Unlock()
			v.ronda(ctx, worktrees(), forz, aplicar)
		}
	}
}

// ronda escanea todos (solo = nil) o solo los worktrees de solo.
func (v *Vigilante) ronda(ctx context.Context, objs []Objetivo, solo map[string]bool, aplicar func(Objetivo, []Commit)) {
	for _, o := range objs {
		if ctx.Err() != nil {
			return
		}
		if solo != nil && !solo[o.Worktree] {
			continue
		}
		v.escanear(ctx, o, aplicar)
	}
}

func (v *Vigilante) ultimo(o Objetivo) string {
	if v.Cursor != nil {
		if s := v.Cursor.Leer(o.Worktree); s != "" {
			return s
		}
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if s := v.memoria[o.Worktree]; s != "" {
		return s
	}
	return o.UltimoSHA
}

func (v *Vigilante) escanear(ctx context.Context, o Objetivo, aplicar func(Objetivo, []Commit)) {
	head := v.Escaner.Head(ctx, o.Worktree)
	if head == "" {
		return
	}
	o.UltimoSHA = v.ultimo(o)
	if head == o.UltimoSHA {
		return
	}
	cs, nuevoHead, err := v.Escaner.Nuevos(ctx, o.Worktree, o.UltimoSHA)
	if err != nil {
		return // se reintenta en la siguiente ronda
	}
	if len(cs) > 0 {
		aplicar(o, cs)
	}
	v.mu.Lock()
	v.memoria[o.Worktree] = nuevoHead
	v.mu.Unlock()
	if v.Cursor != nil {
		v.Cursor.Guardar(o.Worktree, nuevoHead)
	}
}
