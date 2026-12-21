package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/agente"
	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/domain"
)

// daemonFalso responde las rutas de sesiones y guarda lo que recibe.
type daemonFalso struct {
	cuerpo     map[string]any
	consulta   url.Values
	rutaResume string
}

func montarDaemonFalso(t *testing.T) (*daemonFalso, string) {
	t.Helper()
	d := &daemonFalso{}
	sesion := domain.Sesion{ID: "3f2a9c10-1111-4222-8333-444455556666", Workspace: "personal", Repo: "catalogo", Dir: "/w/catalogo",
		Terminal: "ses-3f2a9c10", Inicio: time.Date(2026, 10, 12, 10, 0, 0, 0, time.UTC)}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/sesiones", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&d.cuerpo)
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(app.ResultadoSesion{Sesion: sesion, Terminal: sesion.Terminal, Modelo: "opusplan"})
	})
	mux.HandleFunc("POST /api/sesiones/{id}/retomar", func(w http.ResponseWriter, r *http.Request) {
		d.rutaResume = r.PathValue("id")
		_ = json.NewDecoder(r.Body).Decode(&d.cuerpo)
		_ = json.NewEncoder(w).Encode(app.ResultadoSesion{Sesion: sesion, Terminal: sesion.Terminal, Modelo: "sonnet", Retomada: true})
	})
	mux.HandleFunc("GET /api/sesiones", func(w http.ResponseWriter, r *http.Request) {
		d.consulta = r.URL.Query()
		_ = json.NewEncoder(w).Encode([]app.SesionVista{
			{Sesion: sesion, Estado: agente.TeNecesita, Motivo: "permiso"},
			{Sesion: domain.Sesion{ID: "otra", Workspace: "nimbo", Tarjeta: "NUB-1", Inicio: sesion.Inicio}, Estado: agente.Terminada},
		})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	home := t.TempDir()
	cfg := "host: h\nlisten: " + strings.TrimPrefix(srv.URL, "http://") + "\n"
	if err := os.WriteFile(filepath.Join(home, "config.yaml"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	return d, home
}

func correr(t *testing.T, home string, args ...string) (string, error) {
	t.Helper()
	cmd := raiz()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs(append([]string{"--home", home}, args...))
	err := cmd.Execute()
	return out.String(), err
}

func TestSessionNew(t *testing.T) {
	d, home := montarDaemonFalso(t)
	out, err := correr(t, home, "session", "new", "personal", "--repo", "catalogo", "--dir", "web", "--thread", "checkout", "--model", "sonnet")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for k, v := range map[string]string{"workspace": "personal", "repo": "catalogo", "dir": "web", "hilo": "checkout", "modelo": "sonnet"} {
		if d.cuerpo[k] != v {
			t.Errorf("cuerpo[%s] = %v, quiero %s (%v)", k, d.cuerpo[k], v, d.cuerpo)
		}
	}
	if _, hay := d.cuerpo["tarjeta"]; hay {
		t.Errorf("sin --card no se manda tarjeta: %v", d.cuerpo)
	}
	for _, quiero := range []string{"Sesión nueva 3f2a9c10-1111-4222-8333-444455556666", "/w/catalogo", "opusplan", "Sin tarjeta", "amnesia term attach ses-3f2a9c10"} {
		if !strings.Contains(out, quiero) {
			t.Errorf("la salida no dice %q:\n%s", quiero, out)
		}
	}

	if _, err := correr(t, home, "session", "new", "personal", "--card", "LS-001"); err != nil || d.cuerpo["tarjeta"] != "LS-001" {
		t.Errorf("--card: %v %v", err, d.cuerpo)
	}
	if _, err := correr(t, home, "session", "new"); err == nil {
		t.Error("falta el workspace")
	}
}

func TestSessionLs(t *testing.T) {
	d, home := montarDaemonFalso(t)
	out, err := correr(t, home, "session", "ls", "personal", "--repo", "catalogo", "--estado", "te-necesita", "--hilo", "h1", "--card", "LS-1")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for k, v := range map[string]string{"workspace": "personal", "repo": "catalogo", "estado": "te-necesita", "hilo": "h1", "tarjeta": "LS-1"} {
		if d.consulta.Get(k) != v {
			t.Errorf("consulta[%s] = %q, quiero %q", k, d.consulta.Get(k), v)
		}
	}
	for _, quiero := range []string{"3f2a9c10-1111-4222-8333-444455556666", "te-necesita: permiso", "personal", "catalogo", "NUB-1", "terminada"} {
		if !strings.Contains(out, quiero) {
			t.Errorf("la lista no dice %q:\n%s", quiero, out)
		}
	}
	if _, err := correr(t, home, "session", "ls"); err != nil || d.consulta.Get("workspace") != "" {
		t.Errorf("sin workspace lista todas: %v %v", err, d.consulta)
	}
}

func TestSessionResume(t *testing.T) {
	d, home := montarDaemonFalso(t)
	out, err := correr(t, home, "session", "resume", "3f2a9c10-1111-4222-8333-444455556666", "--modelo", "sonnet")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if d.rutaResume != "3f2a9c10-1111-4222-8333-444455556666" || d.cuerpo["modelo"] != "sonnet" {
		t.Errorf("%q %v", d.rutaResume, d.cuerpo)
	}
	if !strings.Contains(out, "Retomada la sesión") {
		t.Errorf("salida: %s", out)
	}
}

func TestSessionErrorDelDaemonLlegaAlUsuario(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/sesiones", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":"este host no tiene ese workspace: \"nada\""}`))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	home := t.TempDir()
	_ = os.WriteFile(filepath.Join(home, "config.yaml"), []byte("host: h\nlisten: "+strings.TrimPrefix(srv.URL, "http://")+"\n"), 0o600)
	_, err := correr(t, home, "session", "new", "nada")
	if err == nil || !strings.Contains(err.Error(), "no tiene ese workspace") {
		t.Fatalf("%v", err)
	}
}

// Una terminal de tarjeta se reutiliza entre sesiones: `term ls` debe mostrar el
// estado de la sesión que sigue en marcha, no el de una antigua terminada de la
// misma terminal, venga como venga ordenada la respuesta.
func TestTermLsMuestraLaSesionVivaDeUnaTerminalReutilizada(t *testing.T) {
	ini := time.Date(2026, 10, 12, 10, 0, 0, 0, time.UTC)
	vieja := app.SesionVista{Sesion: domain.Sesion{ID: "vieja", Terminal: "ls-ls-1", Inicio: ini}, Estado: agente.Terminada}
	nueva := app.SesionVista{Sesion: domain.Sesion{ID: "nueva", Terminal: "ls-ls-1", Inicio: ini.Add(time.Hour)}, Estado: agente.Trabajando, Motivo: "editando", EnCurso: true}
	for nombre, filas := range map[string][]app.SesionVista{
		"viva primero":      {nueva, vieja},
		"historial primero": {vieja, nueva},
	} {
		t.Run(nombre, func(t *testing.T) {
			var consulta url.Values
			mux := http.NewServeMux()
			mux.HandleFunc("GET /api/terminales", func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte(`[{"id":"ls-ls-1","tarjeta":"LS-1","viva":true,"clientes":0}]`))
			})
			mux.HandleFunc("GET /api/sesiones", func(w http.ResponseWriter, r *http.Request) {
				consulta = r.URL.Query()
				_ = json.NewEncoder(w).Encode(filas)
			})
			srv := httptest.NewServer(mux)
			defer srv.Close()
			home := t.TempDir()
			_ = os.WriteFile(filepath.Join(home, "config.yaml"), []byte("host: h\nlisten: "+strings.TrimPrefix(srv.URL, "http://")+"\n"), 0o600)
			out, err := correr(t, home, "term", "ls")
			if err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			if !strings.Contains(out, "agente trabajando: editando") || strings.Contains(out, "terminada") {
				t.Errorf("debía mostrar la sesión viva:\n%s", out)
			}
			if consulta.Get("vivas") != "1" {
				t.Errorf("pide solo el registro vivo: %v", consulta)
			}
		})
	}
}

func TestSessionLsMarcaComoAcaboElHistorial(t *testing.T) {
	var buf bytes.Buffer
	imprimirSesiones(&buf, []app.SesionVista{
		{Sesion: domain.Sesion{ID: "a", Workspace: "personal", Resultado: "falló"}, Estado: agente.Terminada},
		{Sesion: domain.Sesion{ID: "b", Workspace: "personal", Resultado: "terminada"}, Estado: agente.Terminada},
	})
	if !strings.Contains(buf.String(), "terminada (falló)") || strings.Contains(buf.String(), "terminada (terminada)") {
		t.Errorf("salida:\n%s", buf.String())
	}
}

func TestCardModel(t *testing.T) {
	var cuerpo map[string]any
	var ruta string
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/tableros/{t}/tarjetas/{id}/campo", func(w http.ResponseWriter, r *http.Request) {
		ruta = r.URL.Path
		_ = json.NewDecoder(r.Body).Decode(&cuerpo)
		_, _ = w.Write([]byte(`{}`))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	home := t.TempDir()
	_ = os.WriteFile(filepath.Join(home, "config.yaml"), []byte("host: h\nlisten: "+strings.TrimPrefix(srv.URL, "http://")+"\n"), 0o600)
	if out, err := correr(t, home, "card", "model", "ls", "LS-1", "sonnet"); err != nil || !strings.Contains(out, "modelo actualizado") {
		t.Fatalf("%v\n%s", err, out)
	}
	if cuerpo["campo"] != "modelo" || cuerpo["valor"] != "sonnet" {
		t.Errorf("cuerpo: %v (ruta %s)", cuerpo, ruta)
	}
	if _, err := correr(t, home, "card", "model", "ls", "LS-1", "-"); err != nil || cuerpo["valor"] != "" {
		t.Errorf("«-» quita el modelo: %v %v", err, cuerpo)
	}
}
