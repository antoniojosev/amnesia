package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/hub"
	"github.com/antoniojosev/amnesia/internal/workspace"
)

// Workspaces crea workspaces desde la interfaz: valida, crea su tablero si falta,
// escribe <home>/workspaces/<nombre>.yaml y lo activa en caliente.
type Workspaces struct {
	Trabajo *Trabajo
	Dir     string // <home>/workspaces
	Home    string // el home del usuario: la raíz debe caer dentro
	Host    string
	Persona string
	// Git clona repos al añadirlos desde una URL (nil: solo se registran checkouts existentes).
	Git Clonador

	mu sync.Mutex // serializa la creación: la unicidad se comprueba contra lo cargado
}

// Crear devuelve el workspace ya activo. Los errores envuelven workspace.ErrInvalido
// o workspace.ErrDuplicado cuando el problema es de la petición.
func (c *Workspaces) Crear(ctx context.Context, n workspace.Nuevo) (workspace.Workspace, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	actuales := c.Trabajo.Workspaces()
	// Sin raíz (o con la propuesta) se usa la carpeta gestionada, que se crea aquí.
	gestionada := workspace.RaizGestionada(c.Home, n.Nombre)
	if n.Raiz == "" {
		n.Raiz = gestionada
	}
	if filepath.Clean(n.Raiz) == gestionada {
		if err := os.MkdirAll(gestionada, 0o755); err != nil {
			return workspace.Workspace{}, err
		}
	}
	ws, err := workspace.Construir(n, c.Host, c.Home, actuales)
	if err != nil {
		return workspace.Workspace{}, err
	}
	autor := domain.Autor{Tipo: domain.AutorPersona, ID: c.Persona}
	if _, err := c.Trabajo.Svc.NuevoTablero(ctx, ws.Tablero.ID, ws.Tablero.Prefijo, ws.Nombre, []string{c.Persona}, autor); err != nil && !errors.Is(err, hub.ErrTableroExiste) {
		return workspace.Workspace{}, err
	}
	if err := workspace.Escribir(c.Dir, ws); err != nil {
		return workspace.Workspace{}, err
	}
	c.Trabajo.UsarWorkspaces(append(actuales, ws))
	return ws, nil
}

// Sugerencia es la raíz propuesta y los repos que ya hay en ella.
type Sugerencia struct {
	Raiz       string   `json:"raiz"`
	Gestionada bool     `json:"gestionada"` // la carpeta la controla amnesia (~/amnesia/<nombre>)
	Existe     bool     `json:"existe"`
	Repos      []string `json:"repos"`
}

// Sugerir propone la raíz (la gestionada si no se indica) y lista sus repos.
// Una raíz gestionada que aún no existe no es un error: se crea al guardar.
func (c *Workspaces) Sugerir(raiz, nombre string) (Sugerencia, error) {
	gestionada := workspace.RaizGestionada(c.Home, nombre)
	if raiz == "" {
		raiz = gestionada
	}
	s := Sugerencia{Raiz: raiz, Gestionada: filepath.Clean(raiz) == gestionada, Repos: []string{}}
	if _, err := os.Stat(raiz); err != nil && s.Gestionada {
		return s, nil
	}
	repos, err := c.SugerirRepos(raiz)
	if err != nil {
		return s, err
	}
	s.Existe, s.Repos = true, repos
	return s, nil
}

// SugerirRepos lista los checkouts principales bajo raiz (dentro del home).
func (c *Workspaces) SugerirRepos(raiz string) ([]string, error) {
	r, err := workspace.SugerirRepos(raiz, c.Home)
	if err != nil {
		return nil, errors.Join(workspace.ErrInvalido, err)
	}
	return r, nil
}

// Clonador es lo que AnadirRepo necesita de git (lo cumple adapters/git.Cliente
// con su timeout de 5 minutos).
type Clonador interface {
	Clonar(ctx context.Context, url, destino string) error
}

// ErrClonado envuelve el fallo de `git clone` (url inaccesible, sin permisos, timeout).
var ErrClonado = errors.New("no se pudo clonar")

// NuevoRepo es la petición de añadir un repo a un workspace: o bien una URL a
// clonar en <raíz>/<Nombre>, o bien un checkout que ya está bajo la raíz.
type NuevoRepo struct {
	URL     string // clonar esta url...
	Carpeta string // ...o registrar este checkout (nombre bajo la raíz o ruta absoluta directamente bajo ella)
	Nombre  string // carpeta destino al clonar; vacío: se deduce de la url
	Papel   string // workspace.PapelTrabajo (por defecto) o workspace.PapelContexto
}

// AnadirRepo clona o registra el repo en el workspace nombre y lo activa en
// caliente. Nunca pisa una carpeta existente. Los errores envuelven
// workspace.ErrInvalido, ErrDuplicado, ErrNoExiste o ErrClonado.
func (c *Workspaces) AnadirRepo(ctx context.Context, nombre string, n NuevoRepo) (workspace.Workspace, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	invalido := func(m string, a ...any) error {
		return fmt.Errorf("%w: %s", workspace.ErrInvalido, fmt.Sprintf(m, a...))
	}

	actuales := c.Trabajo.Workspaces()
	idx := -1
	for i, w := range actuales {
		if w.Nombre == nombre {
			idx = i
		}
	}
	if idx < 0 {
		return workspace.Workspace{}, fmt.Errorf("%w: %q", workspace.ErrNoExiste, nombre)
	}
	ws := actuales[idx]
	if n.Papel == "" {
		n.Papel = workspace.PapelTrabajo
	}
	if n.Papel != workspace.PapelTrabajo && n.Papel != workspace.PapelContexto {
		return workspace.Workspace{}, invalido("el papel es %q o %q", workspace.PapelTrabajo, workspace.PapelContexto)
	}
	if (n.URL == "") == (n.Carpeta == "") {
		return workspace.Workspace{}, invalido("indica la url a clonar o la carpeta a registrar, no ambas")
	}
	raiz, err := workspace.RaizSegura(ws.Raiz, c.Home)
	if err != nil {
		return workspace.Workspace{}, invalido("%v", err)
	}

	repo := ""
	if n.URL != "" {
		repo = n.Nombre
		if repo == "" {
			if repo, err = workspace.NombreDeURL(n.URL); err != nil {
				return workspace.Workspace{}, err
			}
		}
		if !workspace.URLValida(n.URL) {
			return workspace.Workspace{}, invalido("la url no es https, ssh ni git@host:ruta")
		}
		if !workspace.NombreRepoValido(repo) {
			return workspace.Workspace{}, invalido("el nombre de carpeta %q no es válido", repo)
		}
		if c.Git == nil {
			return workspace.Workspace{}, errors.New("este daemon no puede clonar")
		}
		destino := filepath.Join(raiz, repo)
		if _, err := os.Lstat(destino); err == nil {
			return workspace.Workspace{}, fmt.Errorf("%w: ya existe %s", workspace.ErrDuplicado, destino)
		}
		if err := c.Git.Clonar(ctx, n.URL, destino); err != nil {
			os.RemoveAll(destino) // no existía antes: lo que quede es un clon a medias
			return workspace.Workspace{}, fmt.Errorf("%w: %v", ErrClonado, err)
		}
	} else {
		repo = n.Carpeta
		if filepath.IsAbs(repo) {
			if filepath.Clean(filepath.Dir(repo)) != filepath.Clean(raiz) {
				return workspace.Workspace{}, invalido("la carpeta debe estar directamente bajo %s", raiz)
			}
			repo = filepath.Base(repo)
		}
		if !workspace.NombreRepoValido(repo) || strings.ContainsAny(repo, `/\`) {
			return workspace.Workspace{}, invalido("el nombre de carpeta %q no es válido", repo)
		}
		if !workspace.EsCheckout(filepath.Join(raiz, repo)) {
			return workspace.Workspace{}, invalido("%q no es un repo git bajo %s", repo, raiz)
		}
	}

	if err := workspace.AnadirRepo(c.Dir, nombre, repo, n.Papel); err != nil {
		return workspace.Workspace{}, err
	}
	if n.Papel == workspace.PapelContexto {
		ws.Repos.Contexto = append(append([]string{}, ws.Repos.Contexto...), repo)
	} else {
		ws.Repos.Gestionados = append(append([]string{}, ws.Repos.Gestionados...), repo)
	}
	actuales[idx] = ws
	c.Trabajo.UsarWorkspaces(actuales)
	return ws, nil
}

// FijarContexto cambia la carpeta de contexto del workspace nombre (vacía la
// quita) y la activa en caliente: la heredan las sesiones que se abran o
// retomen desde ahora. Los errores envuelven workspace.ErrInvalido o ErrNoExiste.
func (c *Workspaces) FijarContexto(nombre string, ctx workspace.Contexto) (workspace.Workspace, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	actuales := c.Trabajo.Workspaces()
	idx := -1
	for i, w := range actuales {
		if w.Nombre == nombre {
			idx = i
		}
	}
	if idx < 0 {
		return workspace.Workspace{}, fmt.Errorf("%w: %q", workspace.ErrNoExiste, nombre)
	}
	carpeta, err := workspace.ContextoSeguro(strings.TrimSpace(ctx.Carpeta), c.Home)
	if err != nil {
		return workspace.Workspace{}, err
	}
	ctx.Carpeta = carpeta
	if carpeta == "" {
		ctx.MemoriaCompartida = false
	}
	if err := workspace.FijarContexto(c.Dir, nombre, ctx); err != nil {
		return workspace.Workspace{}, err
	}
	ws := actuales[idx]
	ws.Contexto = ctx
	actuales[idx] = ws
	c.Trabajo.UsarWorkspaces(actuales)
	return ws, nil
}

// SugerirContexto propone carpetas de contexto para el workspace nombre a partir
// de las sesiones de claude de la persona (ver workspace.SugerirContexto).
func (c *Workspaces) SugerirContexto(nombre string) ([]workspace.CandidataContexto, error) {
	ws, ok := c.Trabajo.WorkspacePorNombre(nombre)
	if !ok {
		return nil, fmt.Errorf("%w: %q", workspace.ErrNoExiste, nombre)
	}
	return workspace.SugerirContexto(ws, c.Home), nil
}

// AsegurarTablero da tablero a un workspace que no tiene: elige un prefijo libre
// (ver workspace.PrefijoLibre), crea el tablero con las columnas de serie, lo
// anota en el yaml y lo activa en caliente. A uno que ya tiene lo devuelve tal
// cual. Es lo que hace falta para convertir en tarjeta el primer hilo de un
// workspace sin tablero.
func (c *Workspaces) AsegurarTablero(ctx context.Context, nombre string) (workspace.Workspace, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	actuales := c.Trabajo.Workspaces()
	idx := -1
	for i, w := range actuales {
		if w.Nombre == nombre {
			idx = i
		}
	}
	if idx < 0 {
		return workspace.Workspace{}, fmt.Errorf("%w: %q", workspace.ErrNoExiste, nombre)
	}
	ws := actuales[idx]
	if ws.Tablero.ID != "" {
		return ws, nil
	}
	prefijo := workspace.PrefijoLibre(ws.Nombre, actuales)
	tab := workspace.Tablero{ID: strings.ToLower(prefijo), Prefijo: prefijo}
	autor := domain.Autor{Tipo: domain.AutorPersona, ID: c.Persona}
	if _, err := c.Trabajo.Svc.NuevoTablero(ctx, tab.ID, tab.Prefijo, ws.Nombre, []string{c.Persona}, autor); err != nil {
		if errors.Is(err, hub.ErrTableroExiste) { // de otro: no se adopta un tablero ajeno
			return workspace.Workspace{}, fmt.Errorf("%w: ya hay un tablero %q que no es de este workspace; créale uno a mano", workspace.ErrDuplicado, tab.ID)
		}
		return workspace.Workspace{}, err
	}
	if err := workspace.FijarTablero(c.Dir, ws.Nombre, tab); err != nil {
		return workspace.Workspace{}, err
	}
	ws.Tablero = tab
	actuales[idx] = ws
	c.Trabajo.UsarWorkspaces(actuales)
	return ws, nil
}
