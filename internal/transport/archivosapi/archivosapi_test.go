package archivosapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/hub"
	"github.com/antoniojosev/amnesia/internal/workspace"
)

func repo(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("uno\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, a := range [][]string{{"init", "-b", "main"}, {"config", "user.email", "a@b.c"}, {"config", "user.name", "T"}, {"config", "commit.gpgsign", "false"}, {"add", "."}, {"commit", "-m", "i"}} {
		c := exec.Command("git", a...)
		c.Dir = dir
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", a, err, out)
		}
	}
}

func montar(t *testing.T) (*httptest.Server, string) {
	t.Helper()
	ctx := context.Background()
	h, err := hub.Abrir(ctx, hub.NewMemStore())
	if err != nil {
		t.Fatal(err)
	}
	svc := app.NuevoServicio(h)
	yo := domain.Autor{Tipo: domain.AutorPersona, ID: "olga"}
	if _, err := svc.NuevoTablero(ctx, "per", "PER", "Personal", []string{"olga"}, yo); err != nil {
		t.Fatal(err)
	}
	for _, titulo := range []string{"con worktree", "sin worktree", "sin repo", "otro host"} {
		if _, err := svc.CrearTarjeta(ctx, "per", yo, app.NuevaTarjeta{Titulo: titulo}); err != nil {
			t.Fatal(err)
		}
	}
	raiz := t.TempDir()
	repo(t, filepath.Join(raiz, "api"))
	repo(t, filepath.Join(raiz, "otro"))
	wt := filepath.Join(t.TempDir(), "wt")
	repo(t, wt)
	set := func(id, w string) {
		if err := svc.Campo(ctx, "per", id, yo, "repos", []domain.RepoTrabajo{{Repo: "api", Worktree: w}}); err != nil {
			t.Fatal(err)
		}
	}
	set("PER-001", "mi-host:"+wt)
	set("PER-002", "")
	set("PER-004", "otro:"+wt) // worktree de otro host: cae al checkout de solo lectura
	tr := &app.Trabajo{Svc: svc}
	tr.UsarWorkspaces([]workspace.Workspace{{
		Nombre: "personal", Host: "mi-host", Raiz: raiz, Repos: workspace.Repos{Gestionados: []string{"api", "otro"}},
		Tablero: workspace.Tablero{ID: "per", Prefijo: "PER"},
	}})
	mux := http.NewServeMux()
	Registrar(mux, app.Archivos{Trabajo: tr})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv, wt
}

func llamar(t *testing.T, srv *httptest.Server, metodo, ruta string, cuerpo, salida any) int {
	t.Helper()
	var b []byte
	if cuerpo != nil {
		b, _ = json.Marshal(cuerpo)
	}
	req, _ := http.NewRequest(metodo, srv.URL+ruta, bytes.NewReader(b))
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if salida != nil {
		_ = json.NewDecoder(res.Body).Decode(salida)
	}
	return res.StatusCode
}

const tj = "/api/tableros/per/tarjetas/"

func TestWorktreeEditable(t *testing.T) {
	srv, wt := montar(t)
	var l struct {
		Tipo        string `json:"raiz_tipo"`
		SoloLectura bool   `json:"solo_lectura"`
		Rama        string
		Entradas    []struct{ Nombre, Ruta string }
	}
	if c := llamar(t, srv, "GET", tj+"PER-001/archivos", nil, &l); c != 200 || l.Tipo != "worktree" || l.SoloLectura || l.Rama != "main" || len(l.Entradas) != 1 {
		t.Fatalf("listar: %d %+v", c, l)
	}
	if c := llamar(t, srv, "PUT", tj+"PER-001/archivo?ruta=a.txt", map[string]string{"contenido": "dos\n"}, nil); c != 200 {
		t.Fatalf("put: %d", c)
	}
	if b, _ := os.ReadFile(filepath.Join(wt, "a.txt")); string(b) != "dos\n" {
		t.Fatalf("no se guardó: %q", b)
	}
	var f struct {
		Contenido string
		Lineas    []int `json:"lineas_cambiadas"`
	}
	if c := llamar(t, srv, "GET", tj+"PER-001/archivo?ruta=a.txt", nil, &f); c != 200 || f.Contenido != "dos\n" || len(f.Lineas) != 1 {
		t.Fatalf("leer: %d %+v", c, f)
	}
	if c := llamar(t, srv, "PUT", tj+"PER-001/archivo?ruta=../x", map[string]string{"contenido": "x"}, nil); c != 400 {
		t.Fatalf("traversal: %d", c)
	}
	if c := llamar(t, srv, "PUT", tj+"PER-001/archivo?ruta=n/x.txt", map[string]string{"contenido": "x"}, nil); c != 404 {
		t.Fatalf("sin crear padre: %d", c)
	}
	if c := llamar(t, srv, "PUT", tj+"PER-001/archivo?ruta=n/x.txt&crear=1", map[string]string{"contenido": "x"}, nil); c != 200 {
		t.Fatalf("crear padre: %d", c)
	}
	if c := llamar(t, srv, "POST", tj+"PER-001/archivo?ruta=nuevo.txt&tipo=archivo", nil, nil); c != 201 {
		t.Fatalf("post: %d", c)
	}
	if c := llamar(t, srv, "POST", tj+"PER-001/archivo?ruta=nuevo.txt&tipo=archivo", nil, nil); c != 409 {
		t.Fatalf("post repetido: %d", c)
	}
	if c := llamar(t, srv, "POST", tj+"PER-001/archivo?ruta=zz&tipo=otro", nil, nil); c != 400 {
		t.Fatalf("tipo: %d", c)
	}
	var b struct{ Resultados []struct{ Ruta string } }
	if c := llamar(t, srv, "GET", tj+"PER-001/buscar?q=dos", nil, &b); c != 200 || len(b.Resultados) != 1 || b.Resultados[0].Ruta != "a.txt" {
		t.Fatalf("buscar: %d %+v", c, b)
	}
	big := strings.Repeat("x", 2<<20+1)
	if c := llamar(t, srv, "PUT", tj+"PER-001/archivo?ruta=a.txt", map[string]string{"contenido": big}, nil); c != 413 {
		t.Fatalf("grande: %d", c)
	}
}

func TestSoloLecturaSinWorktree(t *testing.T) {
	srv, _ := montar(t)
	for _, id := range []string{"PER-002", "PER-004"} {
		var l struct {
			Tipo        string `json:"raiz_tipo"`
			SoloLectura bool   `json:"solo_lectura"`
		}
		if c := llamar(t, srv, "GET", tj+id+"/archivos", nil, &l); c != 200 || l.Tipo != "repo" || !l.SoloLectura {
			t.Fatalf("%s listar: %d %+v", id, c, l)
		}
		if c := llamar(t, srv, "PUT", tj+id+"/archivo?ruta=a.txt", map[string]string{"contenido": "x"}, nil); c != 403 {
			t.Fatalf("%s put: %d", id, c)
		}
		if c := llamar(t, srv, "POST", tj+id+"/archivo?ruta=b&tipo=dir", nil, nil); c != 403 {
			t.Fatalf("%s post: %d", id, c)
		}
		if c := llamar(t, srv, "GET", tj+id+"/archivo?ruta=a.txt", nil, nil); c != 200 {
			t.Fatalf("%s leer: %d", id, c)
		}
	}
}

func TestSinRepoYSinWorkspace(t *testing.T) {
	srv, _ := montar(t)
	// PER-003 no tiene repos y el workspace gestiona dos: sin repo.
	if c := llamar(t, srv, "GET", tj+"PER-003/archivos", nil, nil); c != 422 {
		t.Fatalf("sin repo: %d", c)
	}
	if c := llamar(t, srv, "GET", tj+"PER-999/archivos", nil, nil); c != 404 {
		t.Fatalf("tarjeta: %d", c)
	}
	if c := llamar(t, srv, "GET", "/api/tableros/otro/tarjetas/X-1/archivos", nil, nil); c != 404 {
		t.Fatalf("workspace: %d", c)
	}
}
