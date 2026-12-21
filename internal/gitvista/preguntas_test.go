package gitvista

import (
	"context"
	"errors"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/archivos"
)

// El binario de test hace de ayudante askpass, como el de amnesia en main.
func TestMain(m *testing.M) {
	if sock := os.Getenv(EnvAskpass); sock != "" {
		texto := ""
		if len(os.Args) > 1 {
			texto = os.Args[1]
		}
		if err := Ayudar(sock, texto, os.Stdout); err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// servidorGit sirve los repos de raiz por HTTP con usuario y contraseña.
func servidorGit(t *testing.T, raiz, usuario, clave string) string {
	t.Helper()
	exe, err := exec.Command("git", "--exec-path").Output()
	if err != nil {
		t.Skip("sin git --exec-path")
	}
	backend := filepath.Join(strings.TrimSpace(string(exe)), "git-http-backend")
	if _, err := os.Stat(backend); err != nil {
		t.Skip("sin git-http-backend")
	}
	h := &cgi.Handler{Path: backend, Env: []string{"GIT_PROJECT_ROOT=" + raiz, "GIT_HTTP_EXPORT_ALL=1", "REMOTE_USER=" + usuario}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if u, c, ok := r.BasicAuth(); !ok || u != usuario || c != clave {
			w.Header().Set("WWW-Authenticate", `Basic realm="git"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// sinConfigGlobal: que ni un credential helper ni la config del usuario respondan por nosotros.
func sinConfigGlobal(t *testing.T) {
	vacia := filepath.Join(t.TempDir(), "gitconfig")
	os.WriteFile(vacia, nil, 0o644)
	t.Setenv("GIT_CONFIG_GLOBAL", vacia)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
}

// responderCuando contesta las preguntas de la tarjeta en orden.
func responderCuando(t *testing.T, p *Preguntas, clave string, respuestas ...string) chan []Pregunta {
	vistas := make(chan []Pregunta, 1)
	go func() {
		var out []Pregunta
		limite := time.Now().Add(20 * time.Second)
		for len(respuestas) > 0 && time.Now().Before(limite) {
			if q := p.Pendiente(clave); q != nil {
				if err := p.Responder(clave, q.ID, respuestas[0], respuestas[0] == "<cancelar>"); err == nil {
					out = append(out, *q)
					respuestas = respuestas[1:]
				}
			}
			time.Sleep(10 * time.Millisecond)
		}
		vistas <- out
	}()
	return vistas
}

func TestPushPideUsuarioYContrasena(t *testing.T) {
	sinConfigGlobal(t)
	_, wt := escenario(t)
	remotos := t.TempDir()
	git(t, remotos, "init", "-q", "--bare", "r.git")
	git(t, filepath.Join(remotos, "r.git"), "config", "http.receivepack", "true")
	url := servidorGit(t, remotos, "ana", "s3creta")
	git(t, wt, "remote", "add", "origin", url+"/r.git")

	bin, _ := os.Executable()
	v := Vista{Preguntas: NuevasPreguntas(), Ayudante: bin}
	q := Consulta{Raiz: archivos.Raiz{Dir: wt, Tipo: archivos.TipoWorktree}, Rama: "feat", Bases: []string{"main"}, Clave: "nub/NUB-1"}

	vistas := responderCuando(t, v.Preguntas, q.Clave, "ana", "s3creta")
	if _, err := v.Ejecutar(context.Background(), q, Accion{Accion: Subir}); err != nil {
		t.Fatalf("push: %v", err)
	}
	ps := <-vistas
	if len(ps) != 2 || !strings.Contains(ps[0].Texto, "Username") || ps[0].Secreto || !strings.Contains(ps[1].Texto, "Password") || !ps[1].Secreto {
		t.Fatalf("preguntas: %+v", ps)
	}
	if e, _ := v.Estado(context.Background(), q); e.Upstream != "origin/feat" {
		t.Fatalf("upstream: %q", e.Upstream)
	}
	// Nada quedó guardado: el siguiente fetch vuelve a preguntar, y cancelar lo aborta.
	vistas = responderCuando(t, v.Preguntas, q.Clave, "<cancelar>")
	if _, err := v.Ejecutar(context.Background(), q, Accion{Accion: Buscar}); !errors.Is(err, ErrGit) {
		t.Fatalf("fetch cancelado: %v", err)
	}
	if ps = <-vistas; len(ps) != 1 {
		t.Fatalf("debió preguntar otra vez: %+v", ps)
	}
	if v.Preguntas.Pendiente(q.Clave) != nil {
		t.Fatal("quedó una pregunta colgada")
	}
}

func TestSinAyudanteNoSeCuelga(t *testing.T) {
	sinConfigGlobal(t)
	_, wt := escenario(t)
	remotos := t.TempDir()
	git(t, remotos, "init", "-q", "--bare", "r.git")
	git(t, wt, "remote", "add", "origin", servidorGit(t, remotos, "ana", "x")+"/r.git")
	q := Consulta{Raiz: archivos.Raiz{Dir: wt}, Rama: "feat", Clave: "nub/NUB-1"}
	inicio := time.Now()
	if _, err := (Vista{}).Ejecutar(context.Background(), q, Accion{Accion: Subir}); !errors.Is(err, ErrGit) || time.Since(inicio) > 20*time.Second {
		t.Fatalf("sin askpass: %v (%s)", err, time.Since(inicio))
	}
}

func TestResponderPreguntaAjena(t *testing.T) {
	p := NuevasPreguntas()
	go p.preguntar(context.Background(), "a/1", "Password for x: ")
	for p.Pendiente("a/1") == nil {
		time.Sleep(time.Millisecond)
	}
	id := p.Pendiente("a/1").ID
	if err := p.Responder("b/2", id, "x", false); !errors.Is(err, ErrSinPregunta) {
		t.Fatalf("otra tarjeta: %v", err)
	}
	if err := p.Responder("a/1", "999", "x", false); !errors.Is(err, ErrSinPregunta) {
		t.Fatalf("otro id: %v", err)
	}
	if err := p.Responder("a/1", id, "x", false); err != nil {
		t.Fatal(err)
	}
}
