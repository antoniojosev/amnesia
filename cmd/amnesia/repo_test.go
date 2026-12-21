package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/antoniojosev/amnesia/internal/config"
)

func repoGit(t *testing.T) string {
	t.Helper()
	d := t.TempDir()
	cmd := exec.Command("git", "init", "-q", "-b", "main")
	cmd.Dir = d
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	return d
}

// daemonConfigMemoria responde GET /memoria/config con el modo de commits dado.
func daemonConfigMemoria(t *testing.T, commits string) (home string, rutas *[]string) {
	t.Helper()
	var vistas []string
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/workspaces/{ws}/memoria/config", func(w http.ResponseWriter, r *http.Request) {
		vistas = append(vistas, r.URL.Path)
		_ = json.NewEncoder(w).Encode(map[string]any{"por_mensaje": "conservador", "paquete_chars": 10000, "commits": commits})
	})
	mux.HandleFunc("POST /hooks/post-commit", func(w http.ResponseWriter, r *http.Request) {
		vistas = append(vistas, r.URL.Path+"?"+r.URL.RawQuery)
		_, _ = w.Write([]byte("{}"))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	home = t.TempDir()
	cfg := "host: h\nlisten: " + strings.TrimPrefix(srv.URL, "http://") + "\n"
	if err := os.WriteFile(filepath.Join(home, "config.yaml"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	return home, &vistas
}

// En modo invisible (el defecto) el repo no recibe nada de amnesia.
func TestSetupRepoInvisibleNoInstalaNada(t *testing.T) {
	home, vistas := daemonConfigMemoria(t, "")
	d := repoGit(t)
	out, err := correr(t, home, "setup", "repo", d, "--workspace", "personal")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(out, "Modo invisible") || len(*vistas) != 1 || (*vistas)[0] != "/api/workspaces/personal/memoria/config" {
		t.Fatalf("salida %q, daemon %v", out, *vistas)
	}
	if _, err := os.Stat(filepath.Join(d, ".git", "hooks", "post-commit")); !os.IsNotExist(err) {
		t.Fatalf("en invisible no debe haber post-commit: %v", err)
	}
	if e, _ := os.ReadDir(d); len(e) != 1 || e[0].Name() != ".git" {
		t.Fatalf("el repo no debe ganar archivos: %v", e)
	}
}

// En modo visible el gancho se instala, avisa al daemon y se va al volver a invisible.
func TestSetupRepoVisibleInstalaElGancho(t *testing.T) {
	home, vistas := daemonConfigMemoria(t, "visible")
	d := repoGit(t)
	out, err := correr(t, home, "setup", "repo", d, "--workspace", "personal")
	if err != nil || !strings.Contains(out, "instalé el gancho") {
		t.Fatalf("%v\n%s", err, out)
	}
	hook := filepath.Join(d, ".git", "hooks", "post-commit")
	if st, err := os.Stat(hook); err != nil || st.Mode().Perm()&0o111 == 0 {
		t.Fatalf("gancho: %v %v", st, err)
	}
	// El comando que el gancho invoca llega al daemon con el worktree.
	if out, err := correr(t, home, "hook", "post-commit", "--worktree", d); err != nil || out != "" {
		t.Fatalf("hook post-commit: %v %q", err, out)
	}
	if n := len(*vistas); n != 2 || (*vistas)[1] != "/hooks/post-commit?worktree="+strings.ReplaceAll(strings.ReplaceAll(d, "/", "%2F"), " ", "+") {
		t.Fatalf("el daemon recibió %v", *vistas)
	}
	// --modo invisible no pregunta al daemon y quita el gancho.
	out, err = correr(t, home, "setup", "repo", d, "--mode", "invisible")
	if err != nil || !strings.Contains(out, "quité el gancho") {
		t.Fatalf("%v\n%s", err, out)
	}
	if _, err := os.Stat(hook); !os.IsNotExist(err) {
		t.Fatalf("el gancho debía irse: %v", err)
	}
}

func TestSetupRepoValidaLosArgumentos(t *testing.T) {
	home, _ := daemonConfigMemoria(t, "visible")
	d := repoGit(t)
	if _, err := correr(t, home, "setup", "repo", d); err == nil {
		t.Error("sin workspace ni modo debe fallar")
	}
	if _, err := correr(t, home, "setup", "repo", d, "--mode", "a-veces"); err == nil {
		t.Error("modo inválido")
	}
	if _, err := correr(t, home, "setup", "repo", t.TempDir(), "--mode", "visible"); err == nil {
		t.Error("una carpeta sin git no es un repo")
	}
}

// El gancho nunca estorba un commit: sin daemon, el comando sale bien y en silencio.
func TestHookPostCommitSinDaemonNoFalla(t *testing.T) {
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, "config.yaml"), []byte("host: h\nlisten: 127.0.0.1:1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := correr(t, home, "hook", "post-commit", "--worktree", "/x"); err != nil || out != "" {
		t.Fatalf("%v %q", err, out)
	}
}

// AMNESIA_URL es del hook de sesión, no del de commits: post-commit sin --url
// habla con el daemon de la configuración del --home, aunque la variable apunte
// a otro lado.
func TestHookPostCommitIgnoraAMNESIAURL(t *testing.T) {
	home, vistas := daemonConfigMemoria(t, "visible")
	t.Setenv("AMNESIA_URL", "http://127.0.0.1:1")
	if out, err := correr(t, home, "hook", "post-commit", "--worktree", "/x"); err != nil || out != "" {
		t.Fatalf("%v %q", err, out)
	}
	if len(*vistas) != 1 || (*vistas)[0] != "/hooks/post-commit?worktree=%2Fx" {
		t.Fatalf("el aviso debía llegar al daemon de la configuración: %v", *vistas)
	}
	// Con --url manda --url.
	if out, err := correr(t, home, "hook", "post-commit", "--url", "http://127.0.0.1:1", "--worktree", "/y"); err != nil || out != "" {
		t.Fatalf("%v %q", err, out)
	}
	if len(*vistas) != 1 {
		t.Fatalf("con --url el aviso va a esa URL: %v", *vistas)
	}
}

// Con un home que no es el estándar, `setup repo` lo embebe en el gancho; con
// el estándar no lleva nada.
func TestSetupRepoEmbebeElHomeNoEstandar(t *testing.T) {
	home, _ := daemonConfigMemoria(t, "visible")
	d := repoGit(t)
	if out, err := correr(t, home, "setup", "repo", d, "--workspace", "personal"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	b, _ := os.ReadFile(filepath.Join(d, ".git", "hooks", "post-commit"))
	if !strings.Contains(string(b), "hook post-commit --home '"+home+"' --worktree") {
		t.Fatalf("el gancho debía llevar el home %s:\n%s", home, b)
	}
	if got := homeParaGancho(config.HomeEstandar()); got != "" {
		t.Errorf("el home estándar no se embebe: %q", got)
	}
	if got := homeParaGancho("rel/home"); !filepath.IsAbs(got) {
		t.Errorf("un home relativo se embebe absoluto: %q", got)
	}
}
