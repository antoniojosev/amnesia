package integraciones

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/antoniojosev/pm/client"
)

// detectorSinNada es un host sin ninguna integración: nada en el PATH, sin
// Docker, sin systemd y con pm apagado en un puerto que no escucha nadie.
func detectorSinNada(urlPM string) *Detector {
	return &Detector{
		Getenv: func(k string) string {
			if k == "PM_DAEMON_URL" {
				return urlPM
			}
			return ""
		},
		Buscar: func(string) (string, error) { return "", exec.ErrNotFound },
		Docker: func(context.Context) (string, error) {
			return "", errors.New("docker no está disponible: no hay socket")
		},
		Systemd: func(context.Context) Estado { return Estado{Motivo: "este sistema no arrancó con systemd"} },
	}
}

// puertoCerrado devuelve la URL de un servidor que ya no escucha: pm apagado.
func puertoCerrado(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.NotFoundHandler())
	u := srv.URL
	srv.Close()
	return u
}

func TestConPMApagadoNadaFallaYLoDice(t *testing.T) {
	d := detectorSinNada(puertoCerrado(t)).Detectar(context.Background())
	if d.PM.Disponible {
		t.Fatal("pm no debe figurar disponible")
	}
	if !strings.Contains(d.PM.Motivo, "no responde") {
		t.Fatalf("el motivo debe explicar que pm no responde: %q", d.PM.Motivo)
	}
	if d.PM.URL == "" {
		t.Error("la URL consultada debe constar aunque pm esté apagado")
	}
	for nombre, e := range map[string]Estado{"docker": d.Docker, "trapline": d.Trapline, "kip": d.Kip, "caddy": d.Caddy, "systemd": d.Systemd} {
		if e.Disponible || e.Motivo == "" {
			t.Errorf("%s: debe constar no disponible con motivo: %+v", nombre, e)
		}
	}
	if d.Plataforma == "" || d.Detectado.IsZero() {
		t.Errorf("faltan plataforma o fecha: %+v", d)
	}
}

func pmFalso(t *testing.T, version string, api int) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/version" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"version":"` + version + `","api":` + itoa(api) + `}`))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func itoa(n int) string { return strconv.Itoa(n) }

func TestPMPorPMDaemonURL(t *testing.T) {
	srv := pmFalso(t, "0.2.0", client.APIVersion)
	d := detectorSinNada(srv.URL + "/").Detectar(context.Background())
	if !d.PM.Disponible || d.PM.Version != "0.2.0" || d.PM.Motivo != "" {
		t.Fatalf("pm debe detectarse: %+v", d.PM)
	}
	if d.PM.URL != srv.URL {
		t.Fatalf("URL = %q, quiero %q", d.PM.URL, srv.URL)
	}
}

func TestPMUsaElPuertoPorDefectoSinVariable(t *testing.T) {
	var url atomic.Value
	d := detectorSinNada("")
	d.PM = func(_ context.Context, u string) (client.VersionInfo, error) {
		url.Store(u)
		return client.VersionInfo{Version: "9.9.9", API: client.APIVersion}, nil
	}
	got := d.Detectar(context.Background())
	if url.Load() != "http://127.0.0.1:9797" || !got.PM.Disponible || got.PM.URL != "http://127.0.0.1:9797" {
		t.Fatalf("url = %v, %+v", url.Load(), got.PM)
	}
}

func TestPMDeOtraGeneracionDeAPI(t *testing.T) {
	srv := pmFalso(t, "9.0.0", client.APIVersion+1)
	d := detectorSinNada(srv.URL).Detectar(context.Background())
	if d.PM.Disponible || d.PM.Version != "9.0.0" || !strings.Contains(d.PM.Motivo, "otra generación") {
		t.Fatalf("%+v", d.PM)
	}
}

// Un pm anterior a v0.2 no tiene /api/v1/version y su panel responde HTML a
// cualquier ruta: el motivo debe decir eso, no «otra generación (0)».
func TestPMAnteriorALaV02ExplicaQueNoPublicaLaVersion(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<!doctype html><title>pm</title>"))
	}))
	t.Cleanup(srv.Close)
	d := detectorSinNada(srv.URL).Detectar(context.Background())
	m := d.PM.Motivo
	if d.PM.Disponible || !strings.Contains(m, "/api/v1/version") || !strings.Contains(m, "0.2") || !strings.Contains(m, "actualiza") {
		t.Fatalf("debe decir que ese pm no publica su versión y hay que actualizarlo: %+v", d.PM)
	}
	if strings.Contains(m, "otra generación") || strings.Contains(m, "(0;") {
		t.Fatalf("no debe presentarlo como otra generación de API: %q", m)
	}
}

func TestPMDaemonURLInvalida(t *testing.T) {
	for _, u := range []string{"no es url", "ftp://127.0.0.1:9797", "http://", "127.0.0.1:9797"} {
		d := detectorSinNada(u).Detectar(context.Background())
		if d.PM.Disponible || !strings.Contains(d.PM.Motivo, "PM_DAEMON_URL") {
			t.Errorf("%q: %+v", u, d.PM)
		}
	}
}

func TestPMNoMuestraCredencialesDeLaURL(t *testing.T) {
	d := detectorSinNada("http://usuario:SUPERSECRETO@127.0.0.1:1/ruta?token=OTRO").Detectar(context.Background())
	b := d.PM.URL + "|" + d.PM.Motivo
	if strings.Contains(b, "SUPERSECRETO") || strings.Contains(b, "OTRO") || strings.Contains(b, "usuario") {
		t.Fatalf("la URL de pm filtra credenciales: %q", b)
	}
}

func TestPMQueNoRespondeATiempo(t *testing.T) {
	lento := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
		}
	}))
	defer lento.Close()
	d := detectorSinNada(lento.URL)
	d.Espera = 100 * time.Millisecond
	ini := time.Now()
	got := d.Detectar(context.Background())
	if got.PM.Disponible || time.Since(ini) > 3*time.Second {
		t.Fatalf("un pm colgado no debe bloquear la detección: %+v (%s)", got.PM, time.Since(ini))
	}
}

func TestBinariosPorPATH(t *testing.T) {
	d := detectorSinNada(puertoCerrado(t))
	d.Buscar = func(n string) (string, error) {
		switch n {
		case "trapline", "kip", "caddy":
			return "/x/" + n, nil
		}
		return "", exec.ErrNotFound
	}
	got := d.Detectar(context.Background())
	if !got.Trapline.Disponible || !got.Kip.Disponible || !got.Caddy.Disponible {
		t.Fatalf("%+v", got)
	}
	if got.Trapline.Motivo != "" {
		t.Errorf("disponible no lleva motivo: %q", got.Trapline.Motivo)
	}
}

func TestDockerYSystemdInyectados(t *testing.T) {
	d := detectorSinNada(puertoCerrado(t))
	d.Docker = func(context.Context) (string, error) { return "/var/run/docker.sock", nil }
	d.Systemd = func(context.Context) Estado {
		return Estado{Disponible: true, Detalle: map[string]bool{"scope": true, "memoria": true, "cpu": false}, Motivo: "este systemd no delega el límite de CPU"}
	}
	got := d.Detectar(context.Background())
	if !got.Docker.Disponible || !got.Systemd.Disponible || got.Systemd.Detalle["cpu"] {
		t.Fatalf("%+v", got)
	}
}

func TestDockerNoDisponibleDiceQueEsOpcional(t *testing.T) {
	got := detectorSinNada(puertoCerrado(t)).Detectar(context.Background())
	if !strings.Contains(got.Docker.Motivo, "recomendado, no requerido") {
		t.Fatalf("%q", got.Docker.Motivo)
	}
}

// Sin inyección, el detector real tampoco debe fallar ni colgarse en esta máquina,
// sea cual sea lo que tenga instalado.
func TestDetectorRealNoFalla(t *testing.T) {
	t.Setenv("PM_DAEMON_URL", puertoCerrado(t))
	d := (&Detector{Espera: time.Second, EsperaSystemd: 5 * time.Second}).Detectar(context.Background())
	if d.Plataforma == "" || d.PM.Disponible {
		t.Fatalf("%+v", d)
	}
}

func TestProcesosEfectivos(t *testing.T) {
	vivo, apagado := Estado{Disponible: true}, Estado{}
	casos := []struct {
		pedido, efectivo string
		pm               Estado
		conMotivo        bool
	}{
		{"auto", "pm", vivo, false},
		{"auto", "propio", apagado, false},
		{"propio", "propio", vivo, false},
		{"propio", "propio", apagado, false},
		{"pm", "pm", vivo, false},
		{"pm", "propio", apagado, true}, // se pidió pm y no está: cae a lo propio y avisa
		{"", "pm", vivo, false},
	}
	for _, c := range casos {
		ef, motivo := Procesos(c.pedido, c.pm)
		if ef != c.efectivo || (motivo != "") != c.conMotivo {
			t.Errorf("Procesos(%q, %v) = %q, %q", c.pedido, c.pm.Disponible, ef, motivo)
		}
	}
}
