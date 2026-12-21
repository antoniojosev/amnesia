package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	gitad "github.com/antoniojosev/amnesia/internal/adapters/git"
	"github.com/antoniojosev/amnesia/internal/archivos"
)

// ErrSinRepo: la tarjeta no tiene repo (ni propio ni un único gestionado).
var ErrSinRepo = errors.New("la tarjeta no tiene repo")

// TTLBusquedaRama es cuánto se recuerda dónde vive la rama de una tarjeta.
const TTLBusquedaRama = 30 * time.Second

// timeoutBusquedaRama acota cada llamada a git de la búsqueda de ramas.
const timeoutBusquedaRama = 10 * time.Second

// Ubicacion es la raíz de una tarjeta más lo que las superficies de git
// necesitan saber de dónde salió.
type Ubicacion struct {
	archivos.Raiz
	Repo string // nombre del repo gestionado ("" si no se conoce)
	// Rama es la de la tarjeta (la del worktree, o la registrada en la tarjeta).
	Rama string
	// RamaCheckout: sólo si los archivos son el checkout de un repo cuya rama
	// actual no es Rama. Entonces lo que se ve es el HEAD de ese checkout.
	RamaCheckout string
	// Bases candidatas en orden: la de la tarjeta y la del workspace.
	Bases []string
}

// Archivos resuelve en qué directorio trabajan las superficies de archivos de
// una tarjeta. La raíz sale siempre de los datos del daemon, nunca del cliente.
type Archivos struct {
	Trabajo *Trabajo
	// Cache recuerda 30 s la búsqueda de ramas (nil: sin caché).
	Cache *CacheRamas
}

// NuevoArchivos arma Archivos con su caché de ramas.
func NuevoArchivos(t *Trabajo) Archivos { return Archivos{Trabajo: t, Cache: &CacheRamas{}} }

// Raiz da el directorio de archivos de la tarjeta (ver Ubicacion).
func (a Archivos) Raiz(tablero, tarjeta string) (archivos.Raiz, error) {
	u, err := a.Ubicacion(tablero, tarjeta)
	return u.Raiz, err
}

// Ubicacion da el worktree de la tarjeta en este host; si no tiene, el worktree
// que tenga checkout de su rama en algún repo del workspace; si no, el checkout
// principal del repo en solo lectura.
func (a Archivos) Ubicacion(tablero, tarjeta string) (Ubicacion, error) {
	a.Trabajo.mu.Lock()
	ws, ok := a.Trabajo.workspaces[tablero]
	a.Trabajo.mu.Unlock()
	if !ok {
		return Ubicacion{}, fmt.Errorf("%w: %s", ErrSinWorkspace, tablero)
	}
	tj, err := a.Trabajo.Svc.Tarjeta(tablero, tarjeta)
	if err != nil {
		return Ubicacion{}, err
	}
	var rama, baseTj, repoTj string
	if n := len(tj.Repos); n > 0 {
		ult := tj.Repos[n-1]
		rama, baseTj, repoTj = ult.Rama, ult.Base, ult.Repo
	}
	u := Ubicacion{Rama: rama, Repo: repoTj, Bases: bases(baseTj, ws.Worktrees.BasePorDefecto)}

	for i := len(tj.Repos) - 1; i >= 0; i-- {
		if wt, ok := strings.CutPrefix(tj.Repos[i].Worktree, ws.Host+":"); ok && esDir(wt) {
			u.Raiz = archivos.Raiz{Dir: wt, Tipo: archivos.TipoWorktree}
			u.Repo, u.Rama = tj.Repos[i].Repo, tj.Repos[i].Rama
			return u, nil
		}
	}

	if rama != "" {
		if enc, ok := a.buscarRama(tablero, tarjeta, ws.Raiz, ws.Repos.Gestionados, repoTj, rama); ok {
			u.Repo = enc.repo
			if enc.worktree {
				u.Raiz = archivos.Raiz{Dir: enc.dir, Tipo: archivos.TipoWorktree}
				return u, nil
			}
			u.Raiz = archivos.Raiz{Dir: enc.dir, Tipo: archivos.TipoRepo, SoloLectura: true}
			if actual := (gitad.Cliente{Timeout: timeoutBusquedaRama}).RamaActual(context.Background(), enc.dir); actual != rama {
				u.RamaCheckout = actual
				if actual == "" {
					u.RamaCheckout = "HEAD"
				}
			}
			return u, nil
		}
	}

	repo, _ := elegirRepo(ws, tj, "", "")
	if repo == "" {
		return Ubicacion{}, ErrSinRepo
	}
	if !nombreRepoValido(repo) {
		return Ubicacion{}, fmt.Errorf("%w: nombre de repo inválido", ErrSinRepo)
	}
	dir := filepath.Join(ws.Raiz, repo)
	if !esDir(dir) {
		return Ubicacion{}, fmt.Errorf("%w: %s no existe en este host", ErrSinRepo, dir)
	}
	u.Repo = repo
	u.Raiz = archivos.Raiz{Dir: dir, Tipo: archivos.TipoRepo, SoloLectura: true}
	if actual := (gitad.Cliente{Timeout: timeoutBusquedaRama}).RamaActual(context.Background(), dir); u.Rama == "" {
		u.Rama = actual // sin rama de tarjeta: lo que hay en el checkout
	} else if actual != u.Rama {
		u.RamaCheckout = actual
		if actual == "" {
			u.RamaCheckout = "HEAD"
		}
	}
	return u, nil
}

func bases(vs ...string) []string {
	var out []string
	for _, v := range vs {
		if v = strings.TrimSpace(v); v != "" {
			out = append(out, v)
		}
	}
	return out
}

func nombreRepoValido(r string) bool {
	return r == filepath.Base(r) && r != "." && r != ".." && r != ""
}

func esDir(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}

// ---- búsqueda de la rama de una tarjeta entre los repos del workspace ----

type encontrada struct {
	repo, dir string
	worktree  bool
}

// buscarRama recorre los repos (el de la tarjeta primero): un worktree con la
// rama en checkout gana; si no, el repo donde la rama existe (local o en origin).
func (a Archivos) buscarRama(tablero, tarjeta, raiz string, gestionados []string, repoTj, rama string) (encontrada, bool) {
	clave := tablero + "\x00" + tarjeta + "\x00" + repoTj + "\x00" + rama
	if enc, ok, hit := a.Cache.get(clave); hit && (!ok || esDir(enc.dir)) {
		return enc, ok
	}
	enc, ok := buscarRamaEnRepos(raiz, gestionados, repoTj, rama)
	a.Cache.put(clave, enc, ok)
	return enc, ok
}

func buscarRamaEnRepos(raiz string, gestionados []string, repoTj, rama string) (encontrada, bool) {
	var repos []string
	vistos := map[string]bool{}
	for _, r := range append([]string{repoTj}, gestionados...) {
		if r != "" && !vistos[r] && nombreRepoValido(r) {
			vistos[r] = true
			repos = append(repos, r)
		}
	}
	g := gitad.Cliente{Timeout: timeoutBusquedaRama}
	ctx := context.Background()
	var enRepo *encontrada
	for _, r := range repos {
		dir := filepath.Join(raiz, r)
		if !esDir(dir) {
			continue
		}
		wts, err := g.WorktreeList(ctx, dir)
		if err != nil {
			continue
		}
		for _, w := range wts {
			if w.Rama == rama && !w.Bare && esDir(w.Ruta) {
				return encontrada{repo: r, dir: w.Ruta, worktree: true}, true
			}
		}
		if enRepo == nil && (g.RefExiste(ctx, dir, "refs/heads/"+rama) || g.RefExiste(ctx, dir, "refs/remotes/origin/"+rama)) {
			enRepo = &encontrada{repo: r, dir: dir}
		}
	}
	if enRepo != nil {
		return *enRepo, true
	}
	return encontrada{}, false
}

// CacheRamas recuerda 30 s el resultado de buscar la rama de una tarjeta.
type CacheRamas struct {
	mu    sync.Mutex
	items map[string]entradaCache
	// Ahora permite fijar el reloj en tests (nil: time.Now).
	Ahora func() time.Time
}

type entradaCache struct {
	enc   encontrada
	ok    bool
	vence time.Time
}

func (c *CacheRamas) ahora() time.Time {
	if c.Ahora != nil {
		return c.Ahora()
	}
	return time.Now()
}

func (c *CacheRamas) get(k string) (enc encontrada, ok, hit bool) {
	if c == nil {
		return encontrada{}, false, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	e, h := c.items[k]
	if !h || !c.ahora().Before(e.vence) {
		delete(c.items, k)
		return encontrada{}, false, false
	}
	return e.enc, e.ok, true
}

func (c *CacheRamas) put(k string, enc encontrada, ok bool) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.items == nil {
		c.items = map[string]entradaCache{}
	}
	c.items[k] = entradaCache{enc: enc, ok: ok, vence: c.ahora().Add(TTLBusquedaRama)}
}

// ErrHiloSinCarpeta: el hilo no tiene carpeta conocida en un repo del workspace.
var ErrHiloSinCarpeta = errors.New("el hilo no trabaja en un repo del workspace (aún no tiene carpeta, o su carpeta no es de un repo declarado)")

// UbicacionHilo da la carpeta de trabajo de un hilo para Archivos y Git: la raíz
// del repo (checkout o worktree) donde trabaja, solo si es uno de los repos que
// declara el workspace. A diferencia de una tarjeta, no es de solo lectura: el
// hilo trabaja ahí, en la rama que tenga.
func (a Archivos) UbicacionHilo(ctx context.Context, workspaceNombre, hilo string) (Ubicacion, error) {
	ws, _, g, err := a.Trabajo.gitDeHilo(ctx, workspaceNombre, hilo)
	if err != nil {
		return Ubicacion{}, err
	}
	if g.Carpeta == "" || g.Repo == "" {
		return Ubicacion{}, ErrHiloSinCarpeta
	}
	raiz := raizRepoDe(ctx, g.Carpeta)
	if raiz == "" || !esDir(raiz) {
		return Ubicacion{}, ErrHiloSinCarpeta
	}
	tipo := archivos.TipoWorktree
	if mismaRuta(raiz, filepath.Join(ws.Raiz, g.Repo)) {
		tipo = archivos.TipoRepo
	}
	return Ubicacion{
		Raiz: archivos.Raiz{Dir: raiz, Tipo: tipo}, Repo: g.Repo, Rama: g.Rama,
		Bases: bases(g.Base, ws.Worktrees.BasePorDefecto),
	}, nil
}
