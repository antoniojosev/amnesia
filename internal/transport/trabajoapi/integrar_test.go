package trabajoapi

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

	"github.com/antoniojosev/amnesia/internal/adapters/memstore"
	"github.com/antoniojosev/amnesia/internal/agente"
	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/hub"
	"github.com/antoniojosev/amnesia/internal/workspace"
)

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func commitear(t *testing.T, dir, archivo, contenido string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, archivo), []byte(contenido), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, dir, "add", archivo)
	git(t, dir, "commit", "-q", "-m", "cambia "+archivo)
}

// bancoIntegrar es un repo real con una madre (LS-001) y su hija (LS-002), cada una
// con su worktree, tras el mux de la API.
type bancoIntegrar struct {
	mux               *http.ServeMux
	tr                *app.Trabajo
	dirMadre, dirHija string
}

func nuevoBancoIntegrar(t *testing.T) *bancoIntegrar {
	t.Helper()
	raiz, _ := filepath.EvalSymlinks(t.TempDir())
	repo := filepath.Join(raiz, "acme")
	if err := os.Mkdir(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	git(t, repo, "init", "-q", "-b", "main")
	git(t, repo, "commit", "-q", "--allow-empty", "-m", "inicio")
	b := &bancoIntegrar{dirMadre: filepath.Join(raiz, "acme-madre"), dirHija: filepath.Join(raiz, "acme-hija")}
	git(t, repo, "worktree", "add", "-q", "-b", "feature/madre", b.dirMadre, "main")
	commitear(t, b.dirMadre, "base.txt", "base\n")
	git(t, repo, "worktree", "add", "-q", "-b", "feature/hija", b.dirHija, "feature/madre")

	ctx := context.Background()
	h, err := hub.Abrir(ctx, hub.NewMemStore())
	if err != nil {
		t.Fatal(err)
	}
	svc := app.NuevoServicio(h)
	olga := domain.Autor{Tipo: domain.AutorPersona, ID: "olga"}
	if _, err := svc.NuevoTablero(ctx, "ls", "ls", "Acme", []string{"olga"}, olga); err != nil {
		t.Fatal(err)
	}
	madre, err := svc.CrearTarjeta(ctx, "ls", olga, app.NuevaTarjeta{Titulo: "Mapa por estado"})
	if err != nil {
		t.Fatal(err)
	}
	hija, err := svc.CrearSubtarea(ctx, "ls", olga, app.NuevaSubtarea{Padre: madre.ID, Titulo: "Endpoint"})
	if err != nil {
		t.Fatal(err)
	}
	sistema := domain.Autor{Tipo: domain.AutorSistema, ID: "amnesia"}
	for id, r := range map[string]domain.RepoTrabajo{
		madre.ID: {Repo: "acme", Rama: "feature/madre", Base: "main", Worktree: "h:" + b.dirMadre},
		hija.ID:  {Repo: "acme", Rama: "feature/hija", Base: "feature/madre", Worktree: "h:" + b.dirHija},
	} {
		if err := svc.Campo(ctx, "ls", id, sistema, "repos", []domain.RepoTrabajo{r}); err != nil {
			t.Fatal(err)
		}
	}
	b.tr = &app.Trabajo{Svc: svc, Sesiones: agente.NuevoRegistro(), Memoria: &memstore.Almacenes{Dir: t.TempDir()}, DirRelevos: filepath.Join(t.TempDir(), "relevos")}
	t.Cleanup(func() { _ = b.tr.Memoria.Cerrar() })
	b.tr.UsarWorkspaces([]workspace.Workspace{{
		Nombre: "personal", Host: "h", Raiz: raiz, Repos: workspace.Repos{Gestionados: []string{"acme"}},
		Tablero: workspace.Tablero{ID: "ls", Prefijo: "LS"},
		Identidad: workspace.Identidad{Env: map[string]string{
			"GIT_AUTHOR_NAME": "t", "GIT_AUTHOR_EMAIL": "t@example.com", "GIT_COMMITTER_NAME": "t", "GIT_COMMITTER_EMAIL": "t@example.com",
		}},
	}})
	b.mux = http.NewServeMux()
	Registrar(b.mux, b.tr, "olga")
	return b
}

func (b *bancoIntegrar) pedir(ruta, autor string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", ruta, nil)
	if autor != "" {
		r.Header.Set("X-Amnesia-Autor", autor)
	}
	rec := httptest.NewRecorder()
	b.mux.ServeHTTP(rec, r)
	return rec
}

func (b *bancoIntegrar) estadoHija(t *testing.T) string {
	t.Helper()
	tj, err := b.tr.Svc.Tarjeta("ls", "LS-002")
	if err != nil {
		t.Fatal(err)
	}
	return tj.Estado
}

// Integrar es de personas: un agente recibe 403 y el repo queda como estaba; la
// persona (por cabecera o la del daemon) integra y recibe el resultado.
func TestIntegrarHTTPRechazaAUnAgenteYIntegraAUnaPersona(t *testing.T) {
	b := nuevoBancoIntegrar(t)
	commitear(t, b.dirHija, "de-la-hija.txt", "hija\n")
	cabeza := git(t, b.dirMadre, "rev-parse", "HEAD")
	const ruta = "/api/tableros/ls/tarjetas/LS-002/integrar"

	for _, ruta := range []string{ruta, ruta + "/relevo"} {
		if rec := b.pedir(ruta, "agente:s1:olga"); rec.Code != http.StatusForbidden {
			t.Fatalf("POST %s como agente = %d %s", ruta, rec.Code, rec.Body)
		}
	}
	if git(t, b.dirMadre, "rev-parse", "HEAD") != cabeza || b.estadoHija(t) == "hecho" {
		t.Fatal("un agente no integra nada")
	}
	// Una cabecera que no se entiende no pasa por persona.
	for _, mala := range []string{"agente", "persona:", "robot:x", "agente:s1"} {
		if rec := b.pedir(ruta, mala); rec.Code != http.StatusBadRequest {
			t.Fatalf("cabecera %q = %d %s", mala, rec.Code, rec.Body)
		}
	}

	// Lo sin commitear en la carpeta de la hija no entra: la respuesta lo avisa.
	if err := os.WriteFile(filepath.Join(b.dirHija, "base.txt"), []byte("a medias\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	rec := b.pedir(ruta, "persona:olga")
	var res app.ResultadoIntegrar
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("persona = %d %s", rec.Code, rec.Body)
	}
	if res.Estado != app.IntegracionIntegrada || !res.Hecha || res.Madre != "LS-001" || res.Hija != "LS-002" {
		t.Fatalf("resultado: %+v", res)
	}
	if len(res.Avisos) != 1 || !strings.Contains(res.Avisos[0], "sin commitear") {
		t.Fatalf("debe avisar de los cambios sin commitear: %+v", res.Avisos)
	}
	if _, err := os.Stat(filepath.Join(b.dirMadre, "de-la-hija.txt")); err != nil || b.estadoHija(t) != "hecho" {
		t.Fatalf("la madre tiene lo de la hija y la hija pasó a hecho: %v %q", err, b.estadoHija(t))
	}
	// Sin cabecera actúa la persona del daemon.
	if rec := b.pedir(ruta, ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"ya-integrada"`) {
		t.Fatalf("sin cabecera = %d %s", rec.Code, rec.Body)
	}
}

// Conflicto por la ruta: estado conflicto con archivos y la ruta de la vista Git;
// pasarlo a un agente da el relevo de la madre con esos archivos.
func TestIntegrarHTTPConflictoYRelevo(t *testing.T) {
	b := nuevoBancoIntegrar(t)
	commitear(t, b.dirHija, "base.txt", "hija\n")
	commitear(t, b.dirMadre, "base.txt", "madre\n")
	const ruta = "/api/tableros/ls/tarjetas/LS-002/integrar"

	if rec := b.pedir(ruta+"/relevo", ""); rec.Code != http.StatusConflict {
		t.Fatalf("sin conflicto no hay nada que pasar: %d %s", rec.Code, rec.Body)
	}
	rec := b.pedir(ruta, "")
	var res app.ResultadoIntegrar
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("integrar = %d %s", rec.Code, rec.Body)
	}
	if res.Estado != app.IntegracionConflicto || len(res.Archivos) != 1 || res.Archivos[0] != "base.txt" || res.Git != "/api/tableros/ls/tarjetas/LS-001/git" || res.Hecha {
		t.Fatalf("resultado: %+v", res)
	}
	if b.estadoHija(t) == "hecho" {
		t.Fatal("con conflicto la hija no pasa a hecho")
	}

	rec = b.pedir(ruta+"/relevo", "")
	var rel app.Relevo
	if err := json.Unmarshal(rec.Body.Bytes(), &rel); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("relevo = %d %s", rec.Code, rec.Body)
	}
	if rel.Referencia != "LS-001" || !strings.Contains(rel.Hoja, "base.txt") {
		t.Fatalf("el relevo es de la madre y lleva el archivo en conflicto: %+v", rel)
	}

	// Lo que no existe o no es una subtarea.
	for ruta, quiero := range map[string]int{
		"/api/tableros/ls/tarjetas/LS-099/integrar":     http.StatusNotFound,
		"/api/tableros/no-hay/tarjetas/LS-002/integrar": http.StatusNotFound,
		"/api/tableros/ls/tarjetas/LS-001/integrar":     http.StatusUnprocessableEntity, // la madre no tiene madre
	} {
		if rec := b.pedir(ruta, ""); rec.Code != quiero {
			t.Errorf("POST %s = %d, quiero %d (%s)", ruta, rec.Code, quiero, rec.Body)
		}
	}
}

// Si el cliente se va a mitad (el contexto de la petición se cancela), git no se
// corta: la integración termina y no deja una fusión a medias ni un index.lock.
func TestIntegrarHTTPNoSeCortaSiElClienteSeVa(t *testing.T) {
	b := nuevoBancoIntegrar(t)
	commitear(t, b.dirHija, "de-la-hija.txt", "hija\n")
	ctx, cancelar := context.WithCancel(context.Background())
	cancelar() // el cliente ya se fue
	r := httptest.NewRequest("POST", "/api/tableros/ls/tarjetas/LS-002/integrar", nil).WithContext(ctx)
	rec := httptest.NewRecorder()
	b.mux.ServeHTTP(rec, r)

	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"integrada"`) {
		t.Fatalf("integrar con el cliente ausente = %d %s", rec.Code, rec.Body)
	}
	if b.estadoHija(t) != "hecho" {
		t.Fatalf("la integración se completa: %q", b.estadoHija(t))
	}
	if got := git(t, b.dirMadre, "status", "--porcelain"); got != "" {
		t.Fatalf("la madre queda limpia: %q", got)
	}
}

// Una subtarea sin commits propios responde 409 y no pasa a hecho.
func TestIntegrarHTTPHijaSinCommitsEs409(t *testing.T) {
	b := nuevoBancoIntegrar(t)
	rec := b.pedir("/api/tableros/ls/tarjetas/LS-002/integrar", "")
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "no tiene commits propios") {
		t.Fatalf("hija sin commits = %d %s", rec.Code, rec.Body)
	}
	if b.estadoHija(t) == "hecho" {
		t.Fatal("la hija no pasa a hecho")
	}
}
