package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/antoniojosev/amnesia/internal/hub"
	"github.com/antoniojosev/amnesia/internal/workspace"
)

func TestCrearWorkspaceEnCaliente(t *testing.T) {
	ctx := context.Background()
	h, _ := hub.Abrir(ctx, hub.NewMemStore())
	tr := &Trabajo{Svc: NuevoServicio(h)}
	tr.UsarWorkspaces(nil)
	home := t.TempDir()
	raiz := filepath.Join(home, "p")
	os.MkdirAll(filepath.Join(raiz, "api", ".git"), 0o755)
	dir := filepath.Join(home, ".amnesia", "workspaces")
	c := &Workspaces{Trabajo: tr, Dir: dir, Home: home, Host: "h", Persona: "olga"}

	ws, err := c.Crear(ctx, workspace.Nuevo{Nombre: "nuevo", Prefijo: "NU", Raiz: raiz, Repos: []string{"api"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "nuevo.yaml")); err != nil {
		t.Fatal(err)
	}
	if got := tr.Workspaces(); len(got) != 1 || got[0].Nombre != "nuevo" {
		t.Fatalf("no quedó activo: %+v", got)
	}
	if tb, _, err := h.Tablero(ws.Tablero.ID); err != nil || tb.Prefijo != "NU" {
		t.Fatalf("tablero: %+v %v", tb, err)
	}
	if _, err := c.Crear(ctx, workspace.Nuevo{Nombre: "nuevo", Prefijo: "ZZ", Raiz: raiz, Repos: []string{"api"}}); !errors.Is(err, workspace.ErrDuplicado) {
		t.Fatalf("duplicado: %v", err)
	}
}

func TestSugerirRaizGestionada(t *testing.T) {
	home := t.TempDir()
	c := &Workspaces{Home: home}
	s, err := c.Sugerir("", "personal")
	if err != nil || !s.Gestionada || s.Existe || s.Raiz != filepath.Join(home, "amnesia", "personal") || len(s.Repos) != 0 {
		t.Fatalf("sugerencia = %+v, %v", s, err)
	}
}

type clonadorFalso struct {
	urls []string
	err  error
}

func (f *clonadorFalso) Clonar(_ context.Context, url, destino string) error {
	f.urls = append(f.urls, url)
	if err := os.MkdirAll(destino, 0o755); err != nil {
		return err
	}
	if f.err != nil {
		return f.err
	}
	return os.MkdirAll(filepath.Join(destino, ".git"), 0o755)
}

func wsParaRepos(t *testing.T, g Clonador) (*Workspaces, string, string) {
	t.Helper()
	ctx := context.Background()
	h, _ := hub.Abrir(ctx, hub.NewMemStore())
	tr := &Trabajo{Svc: NuevoServicio(h)}
	tr.UsarWorkspaces(nil)
	home := t.TempDir()
	raiz := filepath.Join(home, "p")
	os.MkdirAll(filepath.Join(raiz, "api", ".git"), 0o755)
	os.MkdirAll(filepath.Join(raiz, "suelto", ".git"), 0o755)
	os.MkdirAll(filepath.Join(raiz, "sin-git"), 0o755)
	c := &Workspaces{Trabajo: tr, Dir: filepath.Join(home, ".amnesia", "workspaces"), Home: home, Host: "h", Persona: "olga", Git: g}
	if _, err := c.Crear(ctx, workspace.Nuevo{Nombre: "nuevo", Prefijo: "NU", Raiz: raiz, Repos: []string{"api"}}); err != nil {
		t.Fatal(err)
	}
	return c, home, raiz
}

func TestAnadirRepoClonaYRecargaEnCaliente(t *testing.T) {
	f := &clonadorFalso{}
	c, _, raiz := wsParaRepos(t, f)
	ws, err := c.AnadirRepo(context.Background(), "nuevo", NuevoRepo{URL: "git@github.com:acme/web.git"})
	if err != nil {
		t.Fatal(err)
	}
	if len(f.urls) != 1 || len(ws.Repos.Gestionados) != 2 || ws.Repos.Gestionados[1] != "web" {
		t.Fatalf("%v %+v", f.urls, ws.Repos)
	}
	if got := c.Trabajo.Workspaces()[0].Repos.Gestionados; len(got) != 2 {
		t.Fatalf("no quedó activo: %v", got)
	}
	cargados, _ := workspace.Cargar(c.Dir)
	if len(cargados) != 1 || len(cargados[0].Repos.Gestionados) != 2 {
		t.Fatalf("yaml: %+v", cargados)
	}
	if _, err := os.Stat(filepath.Join(raiz, "web", ".git")); err != nil {
		t.Fatal(err)
	}
	// mismo destino: no se pisa ni se vuelve a clonar
	if _, err := c.AnadirRepo(context.Background(), "nuevo", NuevoRepo{URL: "https://x.dev/o/web"}); !errors.Is(err, workspace.ErrDuplicado) || len(f.urls) != 1 {
		t.Fatalf("pisó: %v %v", err, f.urls)
	}
	// nombre propio y papel de contexto
	ws, err = c.AnadirRepo(context.Background(), "nuevo", NuevoRepo{URL: "https://x.dev/o/web", Nombre: "web-docs", Papel: workspace.PapelContexto})
	if err != nil || len(ws.Repos.Contexto) != 1 || ws.Repos.Contexto[0] != "web-docs" {
		t.Fatalf("%+v %v", ws.Repos, err)
	}
}

func TestAnadirRepoClonadoFallidoLimpia(t *testing.T) {
	f := &clonadorFalso{err: errors.New("sin permisos")}
	c, _, raiz := wsParaRepos(t, f)
	_, err := c.AnadirRepo(context.Background(), "nuevo", NuevoRepo{URL: "https://x.dev/o/privado"})
	if !errors.Is(err, ErrClonado) {
		t.Fatalf("%v", err)
	}
	if _, e := os.Stat(filepath.Join(raiz, "privado")); !os.IsNotExist(e) {
		t.Fatal("quedó un clon a medias")
	}
	if got := c.Trabajo.Workspaces()[0].Repos.Gestionados; len(got) != 1 {
		t.Fatalf("registró un repo que no se clonó: %v", got)
	}
}

func TestAnadirRepoCarpetaExistente(t *testing.T) {
	c, home, raiz := wsParaRepos(t, nil)
	ctx := context.Background()
	if ws, err := c.AnadirRepo(ctx, "nuevo", NuevoRepo{Carpeta: "suelto"}); err != nil || len(ws.Repos.Gestionados) != 2 {
		t.Fatalf("%+v %v", ws.Repos, err)
	}
	os.MkdirAll(filepath.Join(raiz, "otro", ".git"), 0o755)
	if _, err := c.AnadirRepo(ctx, "nuevo", NuevoRepo{Carpeta: filepath.Join(raiz, "otro"), Papel: workspace.PapelContexto}); err != nil {
		t.Fatal(err)
	}
	casos := map[string]NuevoRepo{
		"sin git":     {Carpeta: "sin-git"},
		"no existe":   {Carpeta: "nada"},
		"escape":      {Carpeta: "../x"},
		"fuera":       {Carpeta: filepath.Join(home, "api")},
		"anidada":     {Carpeta: filepath.Join(raiz, "api", "sub")},
		"ambas":       {Carpeta: "api", URL: "https://x.dev/a/b"},
		"ninguna":     {},
		"url mala":    {URL: "--upload-pack=touch /tmp/x"},
		"nombre malo": {URL: "https://x.dev/a/b", Nombre: "../b"},
		"papel malo":  {Carpeta: "api", Papel: "x"},
	}
	for k, n := range casos {
		if _, err := c.AnadirRepo(ctx, "nuevo", n); !errors.Is(err, workspace.ErrInvalido) {
			t.Errorf("%s: %v", k, err)
		}
	}
	if _, err := c.AnadirRepo(ctx, "nuevo", NuevoRepo{Carpeta: "api"}); !errors.Is(err, workspace.ErrDuplicado) {
		t.Errorf("ya registrado: %v", err)
	}
	if _, err := c.AnadirRepo(ctx, "nada", NuevoRepo{Carpeta: "api"}); !errors.Is(err, workspace.ErrNoExiste) {
		t.Errorf("workspace: %v", err)
	}
	if _, err := c.AnadirRepo(ctx, "nuevo", NuevoRepo{URL: "https://x.dev/a/b"}); err == nil {
		t.Error("sin clonador debía fallar")
	}
}
