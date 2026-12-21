package memoriaapi

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/agente"
	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/pty"
	"github.com/antoniojosev/amnesia/internal/workspace"
)

// bancoRelevo es el banco con el hilo «Checkout» en una carpeta que existe y la
// carpeta de relevos del daemon fuera de ella.
func bancoRelevo(t *testing.T) (*banco, domain.Hilo, string) {
	t.Helper()
	b := nuevoBanco(t, true)
	raiz := t.TempDir()
	carpeta := filepath.Join(raiz, "app")
	if err := os.Mkdir(carpeta, 0o755); err != nil {
		t.Fatal(err)
	}
	b.tr.UsarWorkspaces([]workspace.Workspace{
		{Nombre: "personal", Host: "h", Raiz: raiz, Tablero: workspace.Tablero{ID: "per"}, Repos: workspace.Repos{Gestionados: []string{"app"}}},
		{Nombre: "empresa", Host: "h", Raiz: t.TempDir()},
	})
	b.tr.DirRelevos = filepath.Join(t.TempDir(), "relevos")
	h := b.nuevoHilo("personal", `{"nombre":"Checkout del cliente"}`)
	mem, _ := b.tr.Memoria.De("personal")
	h.Carpeta = carpeta
	if err := mem.GuardarHilo(context.Background(), h); err != nil {
		t.Fatal(err)
	}
	b.sesion("s-1", func(s *domain.Sesion) { s.Hilo, s.Dir, s.Resumen = h.ID, carpeta, "Quedó el carrito." })
	return b, h, carpeta
}

func TestRelevoDeHiloPorSuRutaYPorLaDelWorkspace(t *testing.T) {
	b, h, carpeta := bancoRelevo(t)
	for _, ruta := range []string{
		"/api/hilos/" + h.ID + "/relevo",
		"/api/hilos/" + h.ID + "/relevo?workspace=personal",
		"/api/workspaces/personal/hilos/" + h.ID + "/relevo",
		"/api/hilos/Checkout%20del%20cliente/relevo", // por nombre
	} {
		rec := b.pedir("POST", ruta, "")
		var r app.Relevo
		b.decodificar(rec.Body, &r)
		if rec.Code != 200 || r.Sujeto != "hilo" || r.Referencia != h.ID || r.Workspace != "personal" || r.Carpeta != carpeta {
			t.Fatalf("%s = %d %s", ruta, rec.Code, rec.Body)
		}
		if !strings.Contains(r.Hoja, "## Cómo probarlo") || !strings.Contains(r.Hoja, "última sesión: Quedó el carrito.") || r.Lineas > app.MaxLineasHoja {
			t.Errorf("%s: hoja:\n%s", ruta, r.Hoja)
		}
		if _, err := os.Stat(r.RutaAnexo); err != nil || !strings.HasPrefix(r.RutaAnexo, b.tr.DirRelevos) {
			t.Errorf("%s: anexo %q: %v", ruta, r.RutaAnexo, err)
		}
	}
	for ruta, quiero := range map[string]int{
		"/api/hilos/no-existe/relevo":                      http.StatusNotFound,
		"/api/hilos/" + h.ID + "/relevo?workspace=empresa": http.StatusNotFound, // un id de otro workspace no existe aquí
		"/api/hilos/" + h.ID + "/relevo?workspace=nada":    http.StatusNotFound,
		"/api/workspaces/nada/hilos/" + h.ID + "/relevo":   http.StatusNotFound,
		"/api/tableros/per/tarjetas/PER-099/relevo":        http.StatusNotFound,
		"/api/tableros/no-hay/tarjetas/PER-001/relevo":     http.StatusNotFound,
	} {
		if rec := b.pedir("POST", ruta, ""); rec.Code != quiero {
			t.Errorf("POST %s = %d, quiero %d (%s)", ruta, rec.Code, quiero, rec.Body)
		}
	}
}

func TestRelevoDeTarjeta(t *testing.T) {
	b, _, _ := bancoRelevo(t)
	rec := b.pedir("POST", "/api/tableros/per/tarjetas/"+b.tj.ID+"/relevo", "")
	var r app.Relevo
	b.decodificar(rec.Body, &r)
	if rec.Code != 200 || r.Sujeto != "tarjeta" || r.Referencia != b.tj.ID || !strings.Contains(r.Hoja, "# Relevo: tarjeta "+b.tj.ID) {
		t.Fatalf("relevo de tarjeta: %d %s", rec.Code, rec.Body)
	}
	if rec := b.pedir("POST", "/api/tableros/per/tarjetas/"+b.tj.ID+"/relevo", "no es json"); rec.Code != http.StatusBadRequest {
		t.Errorf("cuerpo inválido = %d", rec.Code)
	}
}

func TestRelevoSinMemoriaOSinCarpetaDeRelevos(t *testing.T) {
	b := nuevoBanco(t, false)
	if rec := b.pedir("POST", "/api/hilos/x/relevo", ""); rec.Code != http.StatusServiceUnavailable {
		t.Errorf("sin memoria = %d", rec.Code)
	}
	b2, h, _ := bancoRelevo(t)
	b2.tr.DirRelevos = ""
	rec := b2.pedir("POST", "/api/hilos/"+h.ID+"/relevo", "")
	var r app.Relevo
	b2.decodificar(rec.Body, &r)
	if rec.Code != 200 || r.RutaAnexo != "" || len(r.Avisos) != 1 {
		t.Errorf("sin carpeta de relevos: la hoja sale y avisa: %d %s", rec.Code, rec.Body)
	}
}

func TestSeguirValidaLaPeticionAntesDeLanzarNada(t *testing.T) {
	b, h, _ := bancoRelevo(t)
	ruta := "/api/workspaces/personal/hilos/" + h.ID + "/seguir"
	for cuerpo, quiero := range map[string]int{
		`{"agente":"codex"}`: http.StatusBadRequest,
		`{"hoja":"` + strings.Repeat("x", app.MaxBytesHoja+1) + `"}`: http.StatusBadRequest,
		`{"modelo":"--mal"}`: http.StatusBadRequest,
		`no es json`:         http.StatusBadRequest,
	} {
		if rec := b.pedir("POST", ruta, cuerpo); rec.Code != quiero {
			t.Errorf("POST seguir %.30s = %d, quiero %d (%s)", cuerpo, rec.Code, quiero, rec.Body)
		}
	}
	for _, r := range []string{"/api/workspaces/personal/hilos/no-existe/seguir", "/api/workspaces/nada/hilos/x/seguir", "/api/tableros/per/tarjetas/PER-099/seguir"} {
		if rec := b.pedir("POST", r, ""); rec.Code != http.StatusNotFound {
			t.Errorf("POST %s = %d", r, rec.Code)
		}
	}
	// OpenCode sin instalar: 422.
	t.Setenv("PATH", t.TempDir())
	if rec := b.pedir("POST", ruta, `{"agente":"opencode"}`); rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("opencode sin instalar = %d (%s)", rec.Code, rec.Body)
	}
	if s := b.tr.Sesiones.Listar(); len(s) != 0 {
		t.Errorf("ninguna petición inválida lanza una sesión: %+v", s)
	}
}

// El camino feliz: seguir un hilo con Claude lanza la sesión en la carpeta del hilo.
func TestSeguirUnHiloLanzaClaudeEnSuCarpeta(t *testing.T) {
	b, h, carpeta := bancoRelevo(t)
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte("#!/bin/sh\npwd -P > \"$AMNESIA_WORKTREE/.cwd\"\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	b.tr.Binario, b.tr.URLDaemon, b.tr.DirRun = "true", "http://127.0.0.1:1", t.TempDir()
	b.tr.Terminales = pty.NuevoGestor(b.tr.AlCerrarTerminal)
	t.Cleanup(func() {
		b.tr.Terminales.TerminarTodas(time.Second)
		for limite := time.Now().Add(5 * time.Second); time.Now().Before(limite); time.Sleep(10 * time.Millisecond) {
			todas := true
			for _, s := range b.tr.Sesiones.Listar() {
				todas = todas && (s.Estado == agente.Terminada || s.Estado == agente.Fallo)
			}
			if todas {
				break
			}
		}
		time.Sleep(100 * time.Millisecond)
	})

	rec := b.pedir("POST", "/api/workspaces/personal/hilos/"+h.ID+"/seguir", `{"agente":"claude","hoja":"# Relevo\n- sigue por el carrito\n"}`)
	var r app.ResultadoSeguir
	b.decodificar(rec.Body, &r)
	if rec.Code != http.StatusCreated || r.Sesion.Hilo != h.ID || r.Carpeta != carpeta || r.Agente != "claude" || r.Nota != "relevo de Claude a Claude" || r.Hoja != "# Relevo\n- sigue por el carrito\n" {
		t.Fatalf("seguir = %d %s", rec.Code, rec.Body)
	}
	for limite := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if got, err := os.ReadFile(filepath.Join(carpeta, ".cwd")); err == nil {
			if strings.TrimSpace(string(got)) != carpeta {
				t.Errorf("claude arrancó en %q, quiero %q", got, carpeta)
			}
			break
		}
		if time.Now().After(limite) {
			t.Fatal("claude no arrancó")
		}
	}
}
