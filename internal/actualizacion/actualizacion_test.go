package actualizacion

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func TestMasNueva(t *testing.T) {
	casos := []struct {
		a, b   string
		quiero bool
	}{
		{"v0.2.0", "v0.1.1", true},
		{"v0.1.1", "v0.1.1", false},
		{"v0.1.0", "v0.1.1", false},
		{"v1.0.0", "v0.99.9", true},
		{"v0.10.0", "v0.9.0", true},
		{"0.2.0", "v0.1.0", true},
		{"v0.2.0", "v0.2.0-rc.1", true},  // la final gana a su prerelease
		{"v0.2.0-rc.2", "v0.2.0", false}, // y no al revés
		{"v0.1.1", "v0.1.1-3-gabc123", false},
		{"v0.1.2", "v0.1.1-3-gabc123", true}, // compilado tras v0.1.1: v0.1.2 es más nueva
		{"v0.1.1", "v0.1.1-dirty", false},
		{"v0.2.0", "dev", false},
		{"v0.2.0", "6d2b5fb", false},
		{"latest", "v0.1.0", false},
		{"v0.2", "v0.1.0", false},
	}
	for _, c := range casos {
		if got := MasNueva(c.a, c.b); got != c.quiero {
			t.Errorf("MasNueva(%q, %q) = %v, quiero %v", c.a, c.b, got, c.quiero)
		}
	}
}

func TestTraeSeguridad(t *testing.T) {
	if !TraeSeguridad("Security update.\n\n### Security\n\n- Go 1.26.12") {
		t.Error("una sección ### Security cuenta")
	}
	if !TraeSeguridad("## security\nalgo") {
		t.Error("sin distinguir mayúsculas")
	}
	if TraeSeguridad("### Added\n- Better security docs") {
		t.Error("la palabra suelta no es una sección")
	}
}

// github responde como la API de releases y cuenta las consultas.
func github(t *testing.T, tag, cuerpo string, estado int) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		if r.Header.Get("User-Agent") == "" || r.Header.Get("Accept") != "application/vnd.github+json" {
			t.Errorf("cabeceras: %v", r.Header)
		}
		if estado != http.StatusOK {
			w.WriteHeader(estado)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"tag_name": tag, "html_url": "https://github.com/antoniojosev/amnesia/releases/tag/" + tag,
			"body": cuerpo, "published_at": "2026-12-21T20:56:21Z",
		})
	}))
	t.Cleanup(srv.Close)
	return srv, &n
}

func TestConsultarGuardaYAvisa(t *testing.T) {
	srv, _ := github(t, "v0.2.0", "### Security\n- arreglos", http.StatusOK)
	ruta := filepath.Join(t.TempDir(), "actualizacion.json")
	c := &Comprobador{Actual: "v0.1.1", Activa: true, Ruta: ruta, API: srv.URL}
	if e := c.Estado(); !e.Activa || e.Hay || e.Ultima != "" {
		t.Fatalf("sin consultar no se sabe nada: %+v", e)
	}
	if err := c.Consultar(context.Background()); err != nil {
		t.Fatal(err)
	}
	e := c.Estado()
	if !e.Hay || e.Ultima != "v0.2.0" || !e.Seguridad || e.URL == "" || e.Comprobada.IsZero() {
		t.Fatalf("estado: %+v", e)
	}
	// Otro comprobador (otro arranque) lo lee del disco sin consultar.
	otro := &Comprobador{Actual: "v0.1.1", Activa: true, Ruta: ruta, API: "http://127.0.0.1:1"}
	if e := otro.Estado(); !e.Hay || e.Ultima != "v0.2.0" {
		t.Fatalf("tras reiniciar: %+v", e)
	}
	if fi, err := os.Stat(ruta); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("archivo de caché: %v %v", fi, err)
	}
}

func TestMismaVersionNoAvisaNiDeSeguridad(t *testing.T) {
	srv, _ := github(t, "v0.1.1", "### Security\n- arreglos", http.StatusOK)
	c := &Comprobador{Actual: "v0.1.1", Activa: true, API: srv.URL}
	if err := c.Consultar(context.Background()); err != nil {
		t.Fatal(err)
	}
	if e := c.Estado(); e.Hay || e.Seguridad || e.Ultima != "v0.1.1" {
		t.Fatalf("al día: %+v", e)
	}
}

func TestSinReleasesNoEsUnError(t *testing.T) {
	srv, _ := github(t, "", "", http.StatusNotFound)
	c := &Comprobador{Actual: "v0.1.1", Activa: true, API: srv.URL}
	if err := c.Consultar(context.Background()); err != nil {
		t.Fatal(err)
	}
	if e := c.Estado(); e.Hay || e.Ultima != "" {
		t.Fatalf("sin releases: %+v", e)
	}
}

func TestErroresDeGitHub(t *testing.T) {
	srv, _ := github(t, "", "", http.StatusForbidden) // límite de la API
	c := &Comprobador{Actual: "v0.1.1", Activa: true, API: srv.URL}
	if err := c.Consultar(context.Background()); err == nil {
		t.Fatal("un 403 es un error (se reintenta)")
	}
	malo, _ := github(t, "nightly", "", http.StatusOK)
	c = &Comprobador{Actual: "v0.1.1", Activa: true, API: malo.URL}
	if err := c.Consultar(context.Background()); err == nil {
		t.Fatal("una etiqueta que no es versión no se guarda")
	}
	if e := c.Estado(); e.Ultima != "" {
		t.Fatalf("nada guardado: %+v", e)
	}
}

func TestURLQueNoEsDeGitHubSeDescarta(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"tag_name": "v9.0.0", "html_url": "https://evil.example/x"})
	}))
	defer srv.Close()
	c := &Comprobador{Actual: "v0.1.1", Activa: true, API: srv.URL}
	if err := c.Consultar(context.Background()); err != nil {
		t.Fatal(err)
	}
	if e := c.Estado(); e.URL != "" || !e.Hay {
		t.Fatalf("la interfaz solo enlaza a github.com: %+v", e)
	}
}

func TestApagadoOSinVersionNoConsulta(t *testing.T) {
	for _, c := range []*Comprobador{
		{Actual: "v0.1.1", Activa: false},
		{Actual: "dev", Activa: true},
		{Actual: "6d2b5fb-dirty", Activa: true},
	} {
		srv, n := github(t, "v0.2.0", "", http.StatusOK)
		c.API, c.Espera = srv.URL, time.Millisecond
		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		c.Correr(ctx) // vuelve enseguida
		cancel()
		if n.Load() != 0 || c.Estado().Activa {
			t.Errorf("%+v consultó %d veces o se dice activo", c, n.Load())
		}
	}
}

func TestCorrerRespetaLaCacheReciente(t *testing.T) {
	srv, n := github(t, "v0.2.0", "", http.StatusOK)
	ruta := filepath.Join(t.TempDir(), "actualizacion.json")
	ahora := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	b, _ := json.Marshal(visto{Tag: "v0.1.1", Comprobada: ahora.Add(-time.Hour)})
	if err := os.WriteFile(ruta, b, 0o600); err != nil {
		t.Fatal(err)
	}
	c := &Comprobador{Actual: "v0.1.1", Activa: true, Ruta: ruta, API: srv.URL, Espera: time.Millisecond, Ahora: func() time.Time { return ahora }}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	c.Correr(ctx)
	if n.Load() != 0 {
		t.Fatalf("consultado hace una hora: no se vuelve a preguntar (%d)", n.Load())
	}
}

func TestCorrerConsultaSiLaCacheEsVieja(t *testing.T) {
	srv, n := github(t, "v0.2.0", "", http.StatusOK)
	c := &Comprobador{Actual: "v0.1.1", Activa: true, API: srv.URL, Espera: time.Millisecond}
	ctx, cancel := context.WithCancel(context.Background())
	hecho := make(chan struct{})
	go func() { c.Correr(ctx); close(hecho) }()
	for i := 0; i < 200 && n.Load() == 0; i++ {
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	<-hecho
	if n.Load() != 1 || !c.Estado().Hay {
		t.Fatalf("una consulta y aviso: %d %+v", n.Load(), c.Estado())
	}
}

func TestManejador(t *testing.T) {
	srv, _ := github(t, "v0.2.0", "", http.StatusOK)
	c := &Comprobador{Actual: "v0.1.1", Activa: true, API: srv.URL}
	_ = c.Consultar(context.Background())
	rec := httptest.NewRecorder()
	c.Manejador().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/actualizacion", nil))
	var e map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &e); err != nil {
		t.Fatal(err)
	}
	if e["hay"] != true || e["ultima"] != "v0.2.0" || e["actual"] != "v0.1.1" || e["activa"] != true {
		t.Fatalf("JSON: %v", e)
	}
}
