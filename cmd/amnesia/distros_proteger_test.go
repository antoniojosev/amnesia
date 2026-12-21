package main

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/antoniojosev/amnesia/internal/agente"
	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/config"
	"github.com/antoniojosev/amnesia/internal/daemon"
	"github.com/antoniojosev/amnesia/internal/distros"
	"github.com/antoniojosev/amnesia/internal/hub"
	"github.com/antoniojosev/amnesia/internal/orquestador"
	"github.com/antoniojosev/amnesia/internal/peers"
	"github.com/antoniojosev/amnesia/internal/pty"
)

// wslQueAnota es un wsl.exe falso que lista una distro y anota si alguien le pidió algo más.
type wslQueAnota struct {
	mu    sync.Mutex
	args  []string
	otras int
}

func (w *wslQueAnota) Run(_ context.Context, _ io.Reader, args ...string) ([]byte, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	j := strings.Join(args, " ")
	w.args = append(w.args, j)
	if j == "-l -v" {
		return []byte("  NAME   STATE    VERSION\n* Debian Running  2\n"), nil
	}
	w.otras++
	return nil, nil
}

func (w *wslQueAnota) otrasLlamadas() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.otras
}

// Despertar, instalar y reiniciar distros cuelgan del mux del daemon, detrás de
// proteger como toda ruta: un Host ajeno (DNS rebinding) o un Origin ajeno (una
// página en el navegador) no llegan a wsl.exe.
func TestRutasDeDistrosDetrasDeProteger(t *testing.T) {
	wsl := &wslQueAnota{}
	dist := &distros.Servicio{
		Runner:      wsl,
		Binario:     func(string) (io.ReadCloser, error) { return io.NopCloser(strings.NewReader("BIN")), nil },
		PuertoLibre: func(int) bool { return true },
	}
	ctx, cancel := context.WithCancel(context.Background())
	h, err := hub.Abrir(ctx, hub.NewMemStore())
	if err != nil {
		t.Fatal(err)
	}
	svc := app.NuevoServicio(h)
	tr := &app.Trabajo{Svc: svc, Sesiones: agente.NuevoRegistro()}
	tr.Terminales = pty.NuevoGestor(tr.AlCerrarTerminal)
	tr.UsarWorkspaces(nil)
	defer tr.Terminales.TerminarTodas(0)
	rc := &agente.Receptor{Registro: tr.Sesiones, Contextos: app.Contextos{Svc: svc}, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}

	cfg := config.PorDefecto()
	cfg.Escuchar = "127.0.0.1:0"
	listo := make(chan string, 1)
	hecho := make(chan error, 1)
	go func() {
		hecho <- daemon.Ejecutar(ctx, cfg, config.Rutas(t.TempDir()), daemon.Opciones{
			Registradores: []daemon.Registrador{func(mux *http.ServeMux) {
				registrarRutas(mux, depsRutas{
					Svc: svc, Hub: h, Persona: "ana", Host: "h", Trabajo: tr, Receptor: rc, Sesiones: tr.Sesiones,
					Orq:      &orquestador.Orquestador{Propio: peers.Anuncio{Host: "h", URL: "http://127.0.0.1:1"}},
					Distros:  dist,
					Tableros: func() []string { return nil }, Dist: fstest.MapFS{"dist/index.html": {Data: []byte("ui")}},
				})
			}},
			Listo: func(a string) { listo <- a },
		})
	}()
	defer func() { cancel(); <-hecho }()
	var addr string
	select {
	case addr = <-listo:
	case err := <-hecho:
		t.Fatal(err)
	}

	pedir := func(metodo, ruta, host, origen string) int {
		req, _ := http.NewRequest(metodo, "http://"+addr+ruta, nil)
		if host != "" {
			req.Host = host
		}
		if origen != "" {
			req.Header.Set("Origin", origen)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	for _, ruta := range []string{"/api/distros/Debian/despertar", "/api/distros/Debian/instalar", "/api/distros/Debian/reiniciar"} {
		if c := pedir("POST", ruta, "evil.example.com", ""); c != http.StatusMisdirectedRequest {
			t.Errorf("POST %s con Host ajeno = %d, quiero 421", ruta, c)
		}
		if c := pedir("POST", ruta, "", "https://evil.example.com"); c != http.StatusForbidden {
			t.Errorf("POST %s con Origen ajeno = %d, quiero 403", ruta, c)
		}
	}
	if n := wsl.otrasLlamadas(); n != 0 {
		t.Fatalf("las peticiones rechazadas llegaron a wsl.exe (%d llamadas)", n)
	}
	if c := pedir("GET", "/api/distros", "evil.example.com", ""); c != http.StatusMisdirectedRequest {
		t.Errorf("GET /api/distros con Host ajeno = %d, quiero 421", c)
	}
	// Con el Origin propio llegan al handler y, ahora sí, a wsl.exe.
	if c := pedir("POST", "/api/distros/Debian/despertar", "", "http://amnesia.localhost"); c != http.StatusOK {
		t.Errorf("despertar con el Origin propio = %d", c)
	}
	if c := pedir("POST", "/api/distros/Debian/reiniciar", "", "http://amnesia.localhost"); c != http.StatusOK {
		t.Errorf("reiniciar con el Origin propio = %d", c)
	}
	if c := pedir("POST", "/api/distros/Debian/instalar", "", "http://amnesia.localhost"); c != http.StatusAccepted {
		t.Errorf("instalar con el Origin propio = %d", c)
	}
	if c := pedir("POST", "/api/distros/Nada/despertar", "", "http://amnesia.localhost"); c != http.StatusUnprocessableEntity {
		t.Errorf("distro inexistente = %d, quiero 422", c)
	}
	if wsl.otrasLlamadas() == 0 {
		t.Error("las peticiones válidas no llegaron a wsl.exe")
	}
}

// El propio orquestador va entre los conocidos aunque aún no haya descubierto
// nada: su puerto no lo puede repetir ninguna distro al instalarse.
func TestConocidosDeIncluyeAlPropioAntesDeDescubrir(t *testing.T) {
	o := &orquestador.Orquestador{Propio: peers.Anuncio{Host: "win-pc", URL: "http://127.0.0.1:9810"}}
	cs := conocidosDe(o)()
	if len(cs) != 1 || cs[0].Host != "win-pc" || cs[0].Puerto != 9810 {
		t.Fatalf("conocidos: %+v", cs)
	}
}
