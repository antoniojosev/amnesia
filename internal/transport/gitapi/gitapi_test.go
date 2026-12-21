package gitapi

import (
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
	"github.com/antoniojosev/amnesia/internal/gitvista"
	"github.com/antoniojosev/amnesia/internal/hub"
	"github.com/antoniojosev/amnesia/internal/workspace"
)

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	c := exec.Command("git", args...)
	c.Dir = dir
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
}

func TestGitPorRamaDeLaTarjeta(t *testing.T) {
	ctx := context.Background()
	h, _ := hub.Abrir(ctx, hub.NewMemStore())
	svc := app.NuevoServicio(h)
	yo := domain.Autor{Tipo: domain.AutorPersona, ID: "olga"}
	if _, err := svc.NuevoTablero(ctx, "nub", "NUB", "Nimbo", []string{"olga"}, yo); err != nil {
		t.Fatal(err)
	}
	tj, _ := svc.CrearTarjeta(ctx, "nub", yo, app.NuevaTarjeta{Titulo: "importada"})
	if err := svc.Campo(ctx, "nub", tj.ID, yo, "repos", []domain.RepoTrabajo{{Rama: "feat/x", Base: "main"}}); err != nil {
		t.Fatal(err)
	}
	raiz := t.TempDir()
	repo := filepath.Join(raiz, "api")
	os.MkdirAll(repo, 0o755)
	os.WriteFile(filepath.Join(repo, "a.txt"), []byte("uno\n"), 0o644)
	for _, a := range [][]string{{"init", "-b", "main"}, {"config", "user.email", "a@b.c"}, {"config", "user.name", "T"}, {"config", "commit.gpgsign", "false"}, {"add", "."}, {"commit", "-m", "i"}, {"checkout", "-q", "-b", "feat/x"}} {
		git(t, repo, a...)
	}
	os.WriteFile(filepath.Join(repo, "a.txt"), []byte("uno\ndos\n"), 0o644)
	git(t, repo, "commit", "-qam", "dos")
	git(t, repo, "checkout", "-q", "main")

	tr := &app.Trabajo{Svc: svc}
	tr.UsarWorkspaces([]workspace.Workspace{{
		Nombre: "c", Host: "h", Raiz: raiz, Repos: workspace.Repos{Gestionados: []string{"api", "web"}},
		Tablero: workspace.Tablero{ID: "nub", Prefijo: "NUB"},
	}})
	mux := http.NewServeMux()
	Registrar(mux, app.NuevoArchivos(tr), gitvista.Vista{Preguntas: gitvista.NuevasPreguntas()})

	get := func(ruta string, v any) int {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest("GET", ruta, nil))
		if v != nil && rec.Code == 200 {
			if err := json.Unmarshal(rec.Body.Bytes(), v); err != nil {
				t.Fatal(err)
			}
		}
		return rec.Code
	}
	var e gitvista.Estado
	if c := get("/api/tableros/nub/tarjetas/"+tj.ID+"/git", &e); c != 200 || e.Rama != "feat/x" || e.RamaCheckout != "main" || !e.SoloLectura || e.Repo != "api" || len(e.Cambios) != 1 || e.Adelante != 1 {
		t.Fatalf("estado: %d %+v", c, e)
	}
	var d gitvista.Diff
	if c := get("/api/tableros/nub/tarjetas/"+tj.ID+"/git/diff?ruta=a.txt", &d); c != 200 || !strings.Contains(d.Diff, "+dos") {
		t.Fatalf("diff: %d %q", c, d.Diff)
	}
	if c := get("/api/tableros/nub/tarjetas/"+tj.ID+"/git/diff?ruta=../x", nil); c != 400 {
		t.Fatalf("ruta mala: %d", c)
	}
	var det gitvista.DetalleCommit
	if c := get("/api/tableros/nub/tarjetas/"+tj.ID+"/git/commit?hash="+e.Commits[0].Hash, &det); c != 200 || det.Mensaje != "dos" || len(det.Archivos) != 1 {
		t.Fatalf("commit: %d %+v", c, det)
	}
	post := func(cuerpo string) int {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest("POST", "/api/tableros/nub/tarjetas/"+tj.ID+"/git/accion", strings.NewReader(cuerpo)))
		return rec.Code
	}
	// La rama de la tarjeta no está en checkout: no se escribe.
	if c := post(`{"accion":"preparar","todo":true}`); c != 403 {
		t.Fatalf("accion sin checkout: %d", c)
	}
	if c := post(`{`); c != 400 {
		t.Fatalf("cuerpo malo: %d", c)
	}
	var pq struct{ Pregunta *gitvista.Pregunta }
	if c := get("/api/tableros/nub/tarjetas/"+tj.ID+"/git/pregunta", &pq); c != 200 || pq.Pregunta != nil {
		t.Fatalf("sin pregunta: %d %+v", c, pq)
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("POST", "/api/tableros/nub/tarjetas/"+tj.ID+"/git/pregunta", strings.NewReader(`{"id":"1","respuesta":"x"}`)))
	if rec.Code != 410 {
		t.Fatalf("responder sin pregunta: %d", rec.Code)
	}
	if c := get("/api/tableros/nub/tarjetas/NUB-999/git", nil); c != 404 {
		t.Fatalf("inexistente: %d", c)
	}
}
