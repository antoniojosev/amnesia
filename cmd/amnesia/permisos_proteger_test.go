package main

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/coder/websocket"

	"github.com/antoniojosev/amnesia/internal/agente"
	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/config"
	"github.com/antoniojosev/amnesia/internal/daemon"
	"github.com/antoniojosev/amnesia/internal/hub"
	"github.com/antoniojosev/amnesia/internal/pty"
)

// Los permisos de los agentes cuelgan del mux que el daemon sirve detrás de
// proteger: un Host ajeno no los alcanza (DNS rebinding, que leería los comandos y
// diffs pendientes y los decidiría), lo que escribe exige un Origin propio (una
// página ajena en el navegador no puede aprobar un permiso) y el WebSocket de la
// interfaz solo acepta orígenes propios. Sin Origin (CLI, hooks) o con el propio pasa.
func TestPermisosDetrasDeProteger(t *testing.T) {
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
	permisos := app.NuevoPermisos(tr, 0, nil)
	rc := &agente.Receptor{Registro: tr.Sesiones, Contextos: app.Contextos{Svc: svc}, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Permisos: permisos}

	cfg := config.PorDefecto()
	cfg.Escuchar = "127.0.0.1:0"
	listo := make(chan string, 1)
	hecho := make(chan error, 1)
	go func() {
		hecho <- daemon.Ejecutar(ctx, cfg, config.Rutas(t.TempDir()), daemon.Opciones{
			Registradores: []daemon.Registrador{func(mux *http.ServeMux) {
				registrarRutas(mux, depsRutas{Svc: svc, Hub: h, Persona: "ana", Host: "h", Trabajo: tr, Receptor: rc, Sesiones: tr.Sesiones,
					Permisos: permisos,
					Tableros: func() []string { return nil }, Dist: fstest.MapFS{"dist/index.html": {Data: []byte("ui")}}})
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

	pedir := func(metodo, ruta, cuerpo, host, origen string) (int, string) {
		req, _ := http.NewRequest(metodo, "http://"+addr+ruta, strings.NewReader(cuerpo))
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
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b)
	}
	// quiero es lo que responde el handler de los permisos: la lista (200), un
	// cuerpo inválido (400), un permiso o una regla que no existe (404) o el hook
	// sin decisión (200).
	rutas := []struct {
		metodo, ruta, cuerpo string
		quiero               int
		escribe              bool
	}{
		{"GET", "/api/permisos", "", http.StatusOK, false},
		{"GET", "/api/permisos?workspace=x&terminal=y", "", http.StatusOK, false},
		{"POST", "/api/permisos/p1/decision", `{"decision":"aprobar"}`, http.StatusNotFound, true},
		{"POST", "/api/permisos/p1/decision", `{`, http.StatusBadRequest, true},
		{"DELETE", "/api/permisos/reglas/r1", "", http.StatusNotFound, true},
		{"POST", "/hooks/permiso", `{"sesion":"s1","herramienta":"Bash"}`, http.StatusOK, true},
		{"POST", "/hooks/permiso", `{`, http.StatusBadRequest, true},
	}
	for _, r := range rutas {
		if c, _ := pedir(r.metodo, r.ruta, r.cuerpo, "evil.example.com", ""); c != http.StatusMisdirectedRequest {
			t.Errorf("%s %s con Host ajeno = %d, quiero 421", r.metodo, r.ruta, c)
		}
		if c, _ := pedir(r.metodo, r.ruta, r.cuerpo, "", ""); c != r.quiero {
			t.Errorf("%s %s sin Origin debe llegar al handler: %d, quiero %d", r.metodo, r.ruta, c, r.quiero)
		}
		if !r.escribe {
			continue
		}
		if c, _ := pedir(r.metodo, r.ruta, r.cuerpo, "", "https://evil.example.com"); c != http.StatusForbidden {
			t.Errorf("%s %s con Origen ajeno = %d, quiero 403", r.metodo, r.ruta, c)
		}
		if c, _ := pedir(r.metodo, r.ruta, r.cuerpo, "", "http://amnesia.localhost"); c != r.quiero {
			t.Errorf("%s %s con el Origin propio debe llegar al handler: %d, quiero %d", r.metodo, r.ruta, c, r.quiero)
		}
	}

	// El WebSocket de la interfaz: un origen ajeno no entra; el propio sí, y cuenta como
	// interfaz conectada mientras esté abierto.
	ws := "ws://" + addr + "/api/permisos/ws"
	if _, _, err := websocket.Dial(ctx, ws, &websocket.DialOptions{HTTPHeader: http.Header{"Origin": {"https://evil.example.com"}}}); err == nil {
		t.Error("el WebSocket de permisos aceptó un origen ajeno")
	}
	if permisos.HayUI() {
		t.Error("un origen ajeno no cuenta como interfaz conectada")
	}
	conn, _, err := websocket.Dial(ctx, ws, &websocket.DialOptions{HTTPHeader: http.Header{"Origin": {"http://amnesia.localhost"}}})
	if err != nil {
		t.Fatalf("el origen propio debe entrar: %v", err)
	}
	defer conn.CloseNow()
	if _, _, err := conn.Read(ctx); err != nil {
		t.Fatalf("al conectar manda el estado: %v", err)
	}
	if !permisos.HayUI() {
		t.Error("con el WebSocket abierto hay interfaz conectada")
	}
}
