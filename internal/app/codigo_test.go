package app

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/antoniojosev/amnesia/internal/workspace"
)

func TestEsSecreto(t *testing.T) {
	si := []string{".env", "api/.env.local", "id_rsa", "deploy/id_ed25519.pub", "cert.pem", "app.key", ".npmrc", "x/credentials.json"}
	no := []string{".env.example", "src/env.ts", "README.md", "keys.go", "main.go"}
	for _, r := range si {
		if !EsSecreto(r) {
			t.Errorf("%s debería ser secreto", r)
		}
	}
	for _, r := range no {
		if EsSecreto(r) {
			t.Errorf("%s no es secreto", r)
		}
	}
}

func trabajoConRepo(t *testing.T) *Trabajo {
	t.Helper()
	raiz := t.TempDir()
	repo := filepath.Join(raiz, "web")
	if err := os.MkdirAll(filepath.Join(repo, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	for ruta, txt := range map[string]string{"src/prima.go": "func calcularPrima() {}\n", ".env": "CLAVE=calcularPrima\n", "README.md": "uso de calcularPrima\n"} {
		if err := os.WriteFile(filepath.Join(repo, ruta), []byte(txt), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"init", "-q"}, {"add", "."}, {"-c", "user.email=t@t", "-c", "user.name=t", "commit", "-qm", "x"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	tr := &Trabajo{}
	tr.UsarWorkspaces([]workspace.Workspace{{Nombre: "acme", Raiz: raiz, Repos: workspace.Repos{Gestionados: []string{"web"}}, Tablero: workspace.Tablero{ID: "acme", Prefijo: "ACME"}}})
	return tr
}

func TestBuscarYLeerCodigoSinSecretos(t *testing.T) {
	tr := trabajoConRepo(t)
	res, err := tr.BuscarCodigo("acme", "", "calcularPrima", 0)
	if err != nil {
		t.Fatal(err)
	}
	rutas := []string{}
	for _, r := range res {
		rutas = append(rutas, r.Ruta)
		if r.Repo != "web" {
			t.Fatalf("repo %q", r.Repo)
		}
	}
	if strings.Contains(strings.Join(rutas, ","), ".env") || len(res) != 2 {
		t.Fatalf("resultados: %v", rutas)
	}
	c, err := tr.LeerCodigo("acme", "web", "src/prima.go")
	if err != nil || !strings.Contains(c.Contenido, "calcularPrima") {
		t.Fatalf("leer: %v %+v", err, c)
	}
	if _, err := tr.LeerCodigo("acme", "web", ".env"); !errors.Is(err, ErrSecreto) {
		t.Fatalf("leer .env: %v", err)
	}
	if _, err := tr.LeerCodigo("acme", "web", "../../etc/passwd"); err == nil {
		t.Fatal("leyó fuera del repo")
	}
	if _, err := tr.LeerCodigo("acme", "otro", "x"); err == nil {
		t.Fatal("leyó un repo que no es del workspace")
	}
	salida, err := tr.GitCodigo(context.Background(), "acme", "web", "log")
	if err != nil || !strings.Contains(salida, "x") {
		t.Fatalf("git log: %v %q", err, salida)
	}
	if _, err := tr.GitCodigo(context.Background(), "acme", "web", "push"); err == nil {
		t.Fatal("aceptó una operación fuera de la lista")
	}
}

func TestNivelGeneral(t *testing.T) {
	tr := &Trabajo{}
	ws := workspace.Workspace{Nombre: "a"}
	if tr.NivelGeneral(ws) != "full" {
		t.Fatal("defecto")
	}
	tr.AccesoGeneralHost = func() string { return "view" }
	if tr.NivelGeneral(ws) != "view" {
		t.Fatal("el del host")
	}
	ws.AccesoGeneral = "delegate"
	if tr.NivelGeneral(ws) != "delegate" {
		t.Fatal("el del workspace manda")
	}
	tr.AccesoGeneralHost = func() string { return "basura" }
	ws.AccesoGeneral = ""
	if tr.NivelGeneral(ws) != "full" {
		t.Fatal("un valor inválido del host vale full")
	}
}
