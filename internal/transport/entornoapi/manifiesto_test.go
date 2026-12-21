package entornoapi

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/entorno/manifiesto"
	"github.com/antoniojosev/amnesia/internal/workspace"
)

// montarManifiesto sirve la ruta con un workspace «empresa» cuya raíz tiene los
// repos «web» (gestionado, un proyecto node) y «docs» (de contexto), y devuelve
// el directorio de workspaces donde se guarda el manifiesto propio.
func montarManifiesto(t *testing.T) (*httptest.Server, string, string) {
	t.Helper()
	raiz := t.TempDir()
	for repo, pkg := range map[string]string{
		"web":  `{"scripts":{"dev":"vite"},"devDependencies":{"vite":"5"}}`,
		"docs": `{"scripts":{"start":"serve"}}`,
	} {
		if err := os.MkdirAll(filepath.Join(raiz, repo), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(raiz, repo, "package.json"), []byte(pkg), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	tr := &app.Trabajo{}
	tr.UsarWorkspaces([]workspace.Workspace{{
		Nombre: "empresa", Host: "h", Raiz: raiz,
		Repos: workspace.Repos{Gestionados: []string{"web", "ausente"}, Contexto: []string{"docs"}},
	}})
	dir := t.TempDir()
	mux := http.NewServeMux()
	RegistrarManifiesto(mux, &manifiesto.Servicio{Dir: dir, Repo: tr.CarpetaRepo})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv, dir, raiz
}

func llamar(t *testing.T, metodo, url, cuerpo string) (int, []byte) {
	t.Helper()
	req, err := http.NewRequest(metodo, url, strings.NewReader(cuerpo))
	if err != nil {
		t.Fatal(err)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	if res.StatusCode != http.StatusMethodNotAllowed && res.Header.Get("Cache-Control") != "no-store" { // el 405 lo da el mux
		t.Errorf("%s %s: falta Cache-Control: no-store", metodo, url)
	}
	return res.StatusCode, b
}

func TestManifiestoGETDaElBorrador(t *testing.T) {
	srv, _, _ := montarManifiesto(t)
	c, b := llamar(t, "GET", srv.URL+"/api/workspaces/empresa/entornos/web/manifiesto", "")
	if c != 200 {
		t.Fatalf("%d %s", c, b)
	}
	var r manifiesto.Respuesta
	if err := json.Unmarshal(b, &r); err != nil {
		t.Fatal(err)
	}
	if r.Workspace != "empresa" || r.Repo != "web" || r.Origen != "ninguno" || r.Propio != nil {
		t.Errorf("%+v", r)
	}
	if r.Efectivo.Stack != "node/vite" || r.Efectivo.Comando != "npm run dev" || r.Efectivo.Nivel != 1 {
		t.Errorf("borrador: %+v", r.Efectivo)
	}
	// Las claves son estables y las listas salen como [].
	var crudo map[string]json.RawMessage
	_ = json.Unmarshal(b, &crudo)
	if string(crudo["propio"]) != "null" || string(crudo["avisos"]) != "[]" {
		t.Errorf("propio=%s avisos=%s", crudo["propio"], crudo["avisos"])
	}
	// Un repo de contexto también tiene manifiesto.
	if c, _ := llamar(t, "GET", srv.URL+"/api/workspaces/empresa/entornos/docs/manifiesto", ""); c != 200 {
		t.Errorf("repo de contexto: %d", c)
	}
}

func TestManifiestoPUTGuardaYElGETLoDevuelve(t *testing.T) {
	srv, dir, raiz := montarManifiesto(t)
	url := srv.URL + "/api/workspaces/empresa/entornos/web/manifiesto"
	c, b := llamar(t, "PUT", url, `{"nivel":1,"comando":"pnpm dev","app":{"puerto":5173,"listo":"/"},"tests":"pnpm test"}`)
	if c != 200 {
		t.Fatalf("%d %s", c, b)
	}
	var r manifiesto.Respuesta
	_ = json.Unmarshal(b, &r)
	if r.Origen != "propio" || r.Propio == nil || r.Efectivo.Comando != "pnpm dev" || r.Borrador.Comando != "npm run dev" {
		t.Errorf("%+v", r)
	}
	if _, err := os.Stat(filepath.Join(dir, "empresa", "entornos", "web.yaml")); err != nil {
		t.Errorf("el manifiesto propio va al workspace: %v", err)
	}
	if _, err := os.Stat(filepath.Join(raiz, "web", "entornos")); !os.IsNotExist(err) {
		t.Error("no se escribe en el repo")
	}
	c, b = llamar(t, "GET", url, "")
	_ = json.Unmarshal(b, &r)
	if c != 200 || r.Origen != "propio" || r.Efectivo.Tests != "pnpm test" {
		t.Errorf("GET tras PUT: %d %+v", c, r)
	}
}

func TestManifiestoErrores(t *testing.T) {
	srv, dir, _ := montarManifiesto(t)
	base := srv.URL + "/api/workspaces/"
	casos := []struct {
		nombre, metodo, ruta, cuerpo string
		codigo                       int
	}{
		{"workspace desconocido", "GET", "nadie/entornos/web/manifiesto", "", 404},
		{"repo desconocido", "GET", "empresa/entornos/otro/manifiesto", "", 404},
		{"repo declarado pero sin carpeta", "GET", "empresa/entornos/ausente/manifiesto", "", 404},
		{"PUT en un repo desconocido", "PUT", "empresa/entornos/otro/manifiesto", `{"nivel":0}`, 404},
		{"nombre de repo con ruta", "GET", "empresa/entornos/..%2Fweb/manifiesto", "", 404},
		{"campo desconocido", "PUT", "empresa/entornos/web/manifiesto", `{"nivel":0,"ejecutar":"rm -rf /"}`, 400},
		{"tipo equivocado", "PUT", "empresa/entornos/web/manifiesto", `{"nivel":"uno"}`, 400},
		{"JSON roto", "PUT", "empresa/entornos/web/manifiesto", `{"nivel":`, 400},
		{"contenido de más", "PUT", "empresa/entornos/web/manifiesto", `{"nivel":0} {"nivel":1}`, 400},
		{"cuerpo vacío", "PUT", "empresa/entornos/web/manifiesto", ``, 400},
		{"manifiesto inválido", "PUT", "empresa/entornos/web/manifiesto", `{"nivel":1}`, 400},
		{"ruta que escapa", "PUT", "empresa/entornos/web/manifiesto", `{"nivel":2,"compose":["../../etc/passwd"]}`, 400},
		{"cuerpo enorme", "PUT", "empresa/entornos/web/manifiesto", `{"nivel":1,"comando":"` + strings.Repeat("a", 70<<10) + `"}`, 400},
	}
	for _, c := range casos {
		t.Run(c.nombre, func(t *testing.T) {
			codigo, b := llamar(t, c.metodo, base+c.ruta, c.cuerpo)
			if codigo != c.codigo {
				t.Fatalf("%d, se esperaba %d: %s", codigo, c.codigo, b)
			}
			var e map[string]string
			if json.Unmarshal(b, &e) != nil || e["error"] == "" {
				t.Errorf("el error va como {\"error\": ...}: %s", b)
			}
		})
	}
	if ents, _ := os.ReadDir(dir); len(ents) != 0 {
		t.Errorf("ningún error debe dejar archivos: %v", ents)
	}
	// Otros métodos no existen.
	if c, _ := llamar(t, "DELETE", base+"empresa/entornos/web/manifiesto", ""); c != http.StatusMethodNotAllowed {
		t.Errorf("DELETE: %d", c)
	}
}
