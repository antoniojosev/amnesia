package main

import (
	"context"
	"errors"
	"github.com/antoniojosev/amnesia/internal/actualizacion"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/antoniojosev/amnesia/internal/adapters/docker/falso"
	"github.com/antoniojosev/amnesia/internal/adapters/memstore"
	"github.com/antoniojosev/amnesia/internal/agente"
	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/canal"
	"github.com/antoniojosev/amnesia/internal/config"
	"github.com/antoniojosev/amnesia/internal/daemon"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/entorno/datos"
	"github.com/antoniojosev/amnesia/internal/entorno/inspector"
	"github.com/antoniojosev/amnesia/internal/entorno/lan"
	"github.com/antoniojosev/amnesia/internal/entorno/manifiesto"
	puertosentorno "github.com/antoniojosev/amnesia/internal/entorno/puertos"
	"github.com/antoniojosev/amnesia/internal/entorno/snapshots"
	"github.com/antoniojosev/amnesia/internal/hub"
	"github.com/antoniojosev/amnesia/internal/integraciones"
	"github.com/antoniojosev/amnesia/internal/orquestador"
	"github.com/antoniojosev/amnesia/internal/peers"
	"github.com/antoniojosev/amnesia/internal/pty"
	"github.com/antoniojosev/amnesia/internal/workspace"
	"github.com/antoniojosev/pm/client"
)

// El mux completo del daemon (con orquestador y UI con su "/" comodín) no debe
// entrar en pánico por patrones en conflicto, y cada ruta debe llegar a su dueño.
func TestMuxCompletoSinConflictos(t *testing.T) {
	ctx := context.Background()
	st := hub.NewMemStore()
	h, err := hub.Abrir(ctx, st)
	if err != nil {
		t.Fatal(err)
	}
	svc := app.NuevoServicio(h)
	sesiones := agente.NuevoRegistro()
	tr := &app.Trabajo{Svc: svc, Sesiones: sesiones}
	tr.Terminales = pty.NuevoGestor(tr.AlCerrarTerminal)
	tr.UsarWorkspaces(nil)
	tr.Entornos = &app.Entornos{Trabajo: tr}
	rc := &agente.Receptor{Registro: sesiones, Contextos: app.Contextos{Svc: svc}, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	dist := fstest.MapFS{"dist/index.html": {Data: []byte("<html>ui</html>")}}

	insp, err := inspector.Abrir(inspector.Config{Ruta: filepath.Join(t.TempDir(), "inspector.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer insp.Cerrar()

	cnl := &canal.Canal{}
	defer cnl.Cerrar()
	mux := http.NewServeMux()
	func() {
		defer func() {
			if r := recover(); r != nil {
				t.Fatalf("el mux entra en pánico: %v", r)
			}
		}()
		registrarRutas(mux, depsRutas{
			Inspector: &app.InspectorEntorno{Trabajo: tr, Inspector: insp},
			Datos:     &app.DatosEntorno{Trabajo: tr, Datos: &datos.Gestor{}},
			Snapshots: &app.SnapshotsEntorno{Trabajo: tr, Snapshots: &snapshots.Gestor{}},
			Errores:   &app.ErroresEntorno{Trabajo: tr},
			Secretos:  &app.SecretosEntorno{Trabajo: tr},
			Red:       &app.RedEntorno{Trabajo: tr},
			Correo:    &app.CorreoEntorno{Trabajo: tr},
			Svc:       svc, Hub: h, Persona: "olga", Host: "h",
			Tableros: func() []string { ids, _ := st.Tableros(ctx); return ids },
			Trabajo:  tr, Limpieza: &app.Limpieza{Trabajo: tr, Entornos: tr.Entornos}, Logs: &app.LogsEntorno{Trabajo: tr, Entornos: tr.Entornos}, Integraciones: integracionesSinSondeo(), Manifiestos: &manifiesto.Servicio{Dir: t.TempDir(), Repo: tr.CarpetaRepo}, Workspaces: &app.Workspaces{Trabajo: tr, Dir: t.TempDir(), Home: t.TempDir(), Host: "h", Persona: "olga"}, Receptor: rc, Sesiones: sesiones, Dist: dist,
			Orq:   &orquestador.Orquestador{Propio: peers.Anuncio{Host: "h", URL: "http://127.0.0.1:1"}},
			Canal: cnl, Avisos: &app.Avisos{Trabajo: tr, Canal: cnl},
			Permisos:  app.NuevoPermisos(tr, time.Second, nil),
			PRs:       &app.DetectorPRs{Trabajo: tr},
			PRsGitHub: &app.PRsGitHub{Trabajo: tr},
			// Sin red: dev no consulta; la ruta responde el estado igual.
			Actualizacion: &actualizacion.Comprobador{Actual: "dev", Activa: true},
		})
	}()

	casos := []struct {
		metodo, ruta string
		quiero       int
	}{
		{"GET", "/api/tableros", 200},
		{"GET", "/api/actualizacion", 200},
		{"GET", "/api/diagnostico", 200},
		// Pestaña PR: tarjeta e hilo inexistentes son 404; sin gh, nunca 500.
		{"GET", "/api/tableros/nada/tarjetas/X-1/prs", 404},
		{"GET", "/api/workspaces/nada/hilos/H1/prs", 404},
		{"GET", "/api/tableros/nada/tarjetas/X-1/prs/borrador", 404},
		{"GET", "/api/workspaces", 200},
		{"GET", "/api/workspaces/sugerir?raiz=/no/existe", 400},
		{"GET", "/api/fs/carpetas", 200},
		{"GET", "/api/fs/carpetas?ruta=/no/existe", 400},
		{"POST", "/api/fs/carpetas", 400},
		{"POST", "/api/workspaces", 400},
		{"POST", "/api/workspaces/nada/repos", 400}, // cuerpo vacío: la ruta propia, no la comodín
		{"POST", "/api/distros/docker-desktop/instalar", 422},
		{"POST", "/api/distros/docker-desktop/despertar", 422}, // despertar y reiniciar una distro: la ruta propia
		{"POST", "/api/distros/docker-desktop/reiniciar", 422},
		{"POST", "/api/hosts/x/despertar", 404}, // un host sin anuncio, no la comodín /h/{host}
		{"GET", "/api/terminales", 200},
		{"GET", "/api/terminales?tarjeta=X", 200},
		{"POST", "/api/tableros/per/tarjetas/PER-001/shells", 404},  // sin workspace: la ruta propia, no la comodín
		{"GET", "/api/tableros/per/tarjetas/PER-001/archivos", 404}, // sin workspace: la ruta propia
		{"GET", "/api/tableros/per/tarjetas/PER-001/archivo?ruta=a", 404},
		{"PUT", "/api/tableros/per/tarjetas/PER-001/archivo?ruta=a", 404},
		{"POST", "/api/tableros/per/tarjetas/PER-001/archivo?ruta=a", 404},
		{"GET", "/api/tableros/per/tarjetas/PER-001/buscar?q=x", 404},
		{"GET", "/api/tarjetas/per/PER-001/entorno", 404},              // sin tablero: la ruta propia, no la comodín
		{"GET", "/api/tableros/per/tarjetas/PER-001/entorno", 404},     // la misma, con la forma del resto de la API
		{"POST", "/api/tarjetas/per/PER-001/entorno/up", 404},          // el ciclo del entorno: la ruta propia, no la comodín
		{"POST", "/api/tableros/per/tarjetas/PER-001/entorno/up", 404}, // la misma, con la forma del resto de la API
		{"POST", "/api/tarjetas/per/PER-001/entorno/down", 404},        //
		{"POST", "/api/tarjetas/per/PER-001/entorno/destroy", 404},     //
		{"POST", "/api/tarjetas/per/PER-001/entorno/accion", 400},      // cuerpo vacío: la ruta propia
		{"POST", "/api/tarjetas/per/PER-001/entorno/tests", 404},       // los tests de la tarjeta: la ruta propia, no la comodín
		{"POST", "/api/tableros/per/tarjetas/PER-001/entorno/tests", 404},
		{"GET", "/api/tarjetas/per/PER-001/entorno/base", 404}, // la base de comparación: la ruta propia, no la comodín
		{"GET", "/api/tableros/per/tarjetas/PER-001/entorno/base", 404},
		{"POST", "/api/tarjetas/per/PER-001/entorno/base/up", 404},
		{"POST", "/api/tableros/per/tarjetas/PER-001/entorno/base/up", 404},
		{"POST", "/api/tarjetas/per/PER-001/entorno/base/down", 404},
		{"POST", "/api/tarjetas/per/PER-001/entorno/base/destroy", 404},
		{"POST", "/api/tarjetas/per/PER-001/entorno/comparar", 400}, // cuerpo vacío: la ruta propia
		{"POST", "/api/tableros/per/tarjetas/PER-001/entorno/comparar", 400},
		{"GET", "/api/tarjetas/per/PER-001/entorno/ws", 404},          // sin tablero: antes del handshake
		{"GET", "/api/tableros/per/tarjetas/PER-001/entorno/ws", 404}, //
		{"GET", "/api/tarjetas/per/PER-001/entorno/logs", 404},        // los logs unificados: la ruta propia, no la comodín
		{"GET", "/api/tableros/per/tarjetas/PER-001/entorno/logs", 404},
		{"GET", "/api/tarjetas/per/PER-001/entorno/logs/buscar?q=x", 404},
		{"GET", "/api/tarjetas/per/PER-001/entorno/logs/buscar", 404}, // sin q: antes se comprueba la tarjeta
		{"GET", "/api/tarjetas/per/PER-001/entorno/logs?nivel=grave", 400},
		{"GET", "/api/tarjetas/per/PER-001/entorno/logs/ws", 404},
		{"GET", "/api/tarjetas/per/PER-001/entorno/inspector", 404}, // el inspector: la ruta propia, no la comodín
		{"GET", "/api/tableros/per/tarjetas/PER-001/entorno/inspector", 404},
		{"PUT", "/api/tarjetas/per/PER-001/entorno/inspector", 400},                // cuerpo vacío
		{"GET", "/api/tarjetas/per/PER-001/entorno/inspector/peticiones", 404},     // sin tablero
		{"GET", "/api/tarjetas/per/PER-001/entorno/inspector/peticiones?q=x", 404}, //
		{"GET", "/api/tarjetas/per/PER-001/entorno/inspector/peticiones?estado=x", 400},
		{"DELETE", "/api/tarjetas/per/PER-001/entorno/inspector/peticiones", 404},
		{"GET", "/api/tarjetas/per/PER-001/entorno/inspector/peticiones/1", 404},
		{"POST", "/api/tarjetas/per/PER-001/entorno/inspector/peticiones/1/repetir", 404},
		{"GET", "/api/tarjetas/per/PER-001/entorno/datos", 404}, // el explorador de datos: la ruta propia, no la comodín
		{"GET", "/api/tableros/per/tarjetas/PER-001/entorno/datos", 404},
		{"PUT", "/api/tarjetas/per/PER-001/entorno/datos", 400}, // cuerpo vacío
		{"PUT", "/api/tarjetas/per/PER-001/entorno/datos/conexiones/x", 400},
		{"DELETE", "/api/tarjetas/per/PER-001/entorno/datos/conexiones/x", 404},
		{"GET", "/api/tarjetas/per/PER-001/entorno/datos/conexiones/x/tablas", 404},
		{"GET", "/api/tarjetas/per/PER-001/entorno/datos/conexiones/x/tablas/t/filas", 404},
		{"POST", "/api/tarjetas/per/PER-001/entorno/datos/conexiones/x/consultar", 400}, // cuerpo vacío
		{"POST", "/api/tarjetas/per/PER-001/entorno/datos/conexiones/x/escribir", 400},
		{"POST", "/api/tarjetas/per/PER-001/entorno/datos/conexiones/x/fotos", 404},
		{"POST", "/api/tarjetas/per/PER-001/entorno/datos/conexiones/x/fotos/f/comparar", 404},
		{"POST", "/api/tarjetas/per/PER-001/entorno/datos/conexiones/x/alrededor", 404},
		{"GET", "/api/tarjetas/per/PER-001/entorno/datos/fotos", 404},
		{"GET", "/api/tarjetas/per/PER-001/entorno/datos/fotos/f", 404},
		{"GET", "/api/tarjetas/per/PER-001/entorno/snapshots", 404}, // las copias de datos: la ruta propia, no la comodín
		{"GET", "/api/tableros/per/tarjetas/PER-001/entorno/snapshots", 404},
		{"POST", "/api/tarjetas/per/PER-001/entorno/snapshots", 400}, // cuerpo vacío
		{"GET", "/api/tarjetas/per/PER-001/entorno/snapshots/abc", 404},
		{"POST", "/api/tarjetas/per/PER-001/entorno/snapshots/abc/restaurar", 404},
		{"DELETE", "/api/tarjetas/per/PER-001/entorno/snapshots/abc", 404},
		{"GET", "/api/tarjetas/per/PER-001/entorno/errores", 404}, // la herramienta de errores: la ruta propia, no la comodín
		{"GET", "/api/tableros/per/tarjetas/PER-001/entorno/errores", 404},
		{"POST", "/api/tarjetas/per/PER-001/entorno/errores", 404},
		{"DELETE", "/api/tarjetas/per/PER-001/entorno/errores", 404},
		{"GET", "/api/tarjetas/per/PER-001/entorno/secretos", 404}, // los secretos del entorno: la ruta propia, no la comodín
		{"GET", "/api/tableros/per/tarjetas/PER-001/entorno/secretos", 404},
		{"POST", "/api/tarjetas/per/PER-001/entorno/secretos/compartir", 404},
		{"POST", "/api/tableros/per/tarjetas/PER-001/entorno/secretos/compartir", 404},
		{"POST", "/api/tarjetas/per/PER-001/entorno/secretos/importar", 400}, // cuerpo vacío: la ruta propia
		{"POST", "/api/tableros/per/tarjetas/PER-001/entorno/secretos/importar", 400},
		{"GET", "/api/tarjetas/per/PER-001/entorno/red", 404}, // exponer en la red local: la ruta propia, no la comodín
		{"GET", "/api/tableros/per/tarjetas/PER-001/entorno/red", 404},
		{"POST", "/api/tarjetas/per/PER-001/entorno/red", 404},
		{"DELETE", "/api/tarjetas/per/PER-001/entorno/red", 404},
		{"GET", "/api/tarjetas/per/PER-001/entorno/red/qr.png", 404},
		{"GET", "/api/tableros/per/tarjetas/PER-001/entorno/red/qr.png", 404},
		{"GET", "/api/tarjetas/per/PER-001/entorno/correo", 404}, // el atrapa-correos: la ruta propia, no la comodín
		{"GET", "/api/tableros/per/tarjetas/PER-001/entorno/correo", 404},
		{"POST", "/api/tarjetas/per/PER-001/entorno/correo", 404},
		{"DELETE", "/api/tarjetas/per/PER-001/entorno/correo", 404},
		{"GET", "/api/tarjetas/per/PER-001/entorno/correo/api/v1/messages", 404}, // la bandeja: proxy a Mailpit
		{"GET", "/api/tableros/per/tarjetas/PER-001/entorno/correo/api/v1/message/abc/raw", 404},
		{"DELETE", "/api/tarjetas/per/PER-001/entorno/correo/api/v1/messages", 404},
		{"GET", "/api/workspaces/x/entornos/y/manifiesto", 404}, // workspace no cargado: la ruta propia, no la comodín
		{"PUT", "/api/workspaces/x/entornos/y/manifiesto", 400}, // cuerpo vacío: la ruta propia
		{"GET", "/api/entornos/huerfanos", 200},                 // los huérfanos: la ruta propia, no la comodín
		{"DELETE", "/api/entornos/huerfanos/x", 404},            // un id que no existe
		{"POST", "/api/entornos/limpieza", 200},                 // el barrido ahora
		{"GET", "/api/integraciones", 200},
		{"GET", "/api/integraciones?workspace=nada", 404},
		{"POST", "/api/integraciones", 405},
		{"GET", "/api/tableros/per/tarjetas/PER-001/git", 404},
		{"GET", "/api/tableros/per/tarjetas/PER-001/git/diff?ruta=a", 404},
		{"DELETE", "/api/terminales/nada", 404},
		{"GET", "/api/terminales/nada/destinos", 404}, // «Mandar a…»: la ruta propia, no la comodín
		{"POST", "/api/terminales/nada/mandar", 400},  // cuerpo vacío
		{"POST", "/api/terminales", 201},
		{"GET", "/api/sesiones", 200},
		{"GET", "/api/sesiones/x/avisos?pendientes=1", 404}, // los avisos del canal: la ruta propia, no la comodín
		{"GET", "/api/sesiones/x/avisos", 404},
		{"GET", "/api/sesiones/x/avisos/altas", 404},       // la entrega inmediata: la ruta propia, solo para sesiones del daemon
		{"POST", "/api/sesiones/x/avisos/entregados", 400}, // cuerpo vacío
		{"POST", "/hooks/terminal/avisos", 400},            // cuerpo vacío
		{"POST", "/hooks/terminal/archivo", 400},           // el archivo que OpenCode va a tocar: la ruta propia, no la comodín /hooks/{evento}
		{"POST", "/hooks/permiso", 400},                    // el hook de permisos: la ruta propia, no la comodín /hooks/{evento}
		{"GET", "/api/permisos", 200},                      // los permisos que decide la persona desde la interfaz
		{"GET", "/api/permisos?workspace=x&terminal=y", 200},
		{"POST", "/api/permisos/x/decision", 400}, // cuerpo vacío
		{"DELETE", "/api/permisos/reglas/x", 404},
		{"GET", "/api/sesiones?workspace=x&repo=y&estado=idle", 200},
		{"POST", "/api/sesiones", 400},                  // cuerpo vacío: la ruta propia
		{"POST", "/api/sesiones/x/retomar", 503},        // sin memoria en este daemon de prueba
		{"GET", "/api/workspaces/x/memoria", 404},       // workspace no cargado: la ruta propia
		{"POST", "/api/workspaces/x/memoria", 400},      // cuerpo vacío
		{"PATCH", "/api/workspaces/x/memoria/id", 400},  // cuerpo vacío
		{"GET", "/api/workspaces/x/memoria/temas", 404}, // no la toma {id}
		{"GET", "/api/workspaces/x/memoria/paquete", 404},
		{"GET", "/api/workspaces/x/memoria/config", 404},
		{"PUT", "/api/workspaces/x/memoria/config", 400}, // cuerpo vacío
		{"GET", "/api/workspaces/x/hilos", 404},          // hilos: no la toma ninguna comodín
		{"POST", "/api/workspaces/x/hilos", 400},         // cuerpo vacío
		{"GET", "/api/workspaces/x/hilos/sugerencia", 400},
		{"GET", "/api/workspaces/x/hilos/sugerencia?sesion=s", 404},
		{"POST", "/api/workspaces/x/hilos/h/cerrar", 404},
		{"POST", "/api/workspaces/x/hilos/h/tarjeta", 404},
		{"PUT", "/api/workspaces/x/sesiones/s/hilo", 400}, // cuerpo vacío
		{"POST", "/api/workspaces/x/sesiones/s/tarjeta", 404},
		{"POST", "/api/hilos/h/relevo", 503},                                // el relevo: la ruta propia (sin memoria en este daemon de prueba)
		{"POST", "/api/workspaces/x/hilos/h/relevo", 503},                   // ídem, con el workspace en la ruta
		{"POST", "/api/workspaces/x/hilos/h/seguir", 503},                   //
		{"POST", "/api/tableros/per/tarjetas/PER-001/relevo", 404},          // sin workspace: la ruta propia, no la comodín de las tarjetas
		{"POST", "/api/tableros/per/tarjetas/PER-001/seguir", 404},          //
		{"POST", "/api/tableros/per/tarjetas/PER-001/integrar", 404},        // integrar una subtarea: la ruta propia, no la comodín {accion}
		{"POST", "/api/tableros/per/tarjetas/PER-001/integrar/relevo", 404}, // pasar su conflicto a un agente
		{"GET", "/api/hosts", 200},
		{"GET", "/api/nada", 404}, // la UI no traga rutas de API
		{"GET", "/algo/del/cliente", 200},
	}
	for _, c := range casos {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(c.metodo, c.ruta, nil))
		if rec.Code != c.quiero {
			t.Errorf("%s %s = %d, quiero %d (%s)", c.metodo, c.ruta, rec.Code, c.quiero, rec.Body.String())
		}
		// Un 404 también lo da una ruta inexistente (/api/nada): las de memoria
		// se reconocen por el cuerpo JSON {"error": ...} de su propio handler.
		if strings.HasPrefix(c.ruta, "/api/workspaces/x/") && !strings.HasPrefix(rec.Body.String(), `{"error":`) {
			t.Errorf("%s %s no llegó al handler de memoria (cuerpo %q)", c.metodo, c.ruta, rec.Body.String())
		}
	}
	// Integrar es de personas: la ruta propia lo comprueba antes de mirar nada más
	// (la comodín {accion} no distingue autores).
	for _, ruta := range []string{"/api/tableros/per/tarjetas/PER-001/integrar", "/api/tableros/per/tarjetas/PER-001/integrar/relevo"} {
		r := httptest.NewRequest("POST", ruta, nil)
		r.Header.Set("X-Amnesia-Autor", "agente:s1:olga")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, r)
		if rec.Code != http.StatusForbidden {
			t.Errorf("POST %s como agente = %d, quiero 403 (%s)", ruta, rec.Code, rec.Body.String())
		}
	}
	tr.Terminales.TerminarTodas(0)
}

// La ruta del entorno cuelga del mux que el daemon sirve detrás de proteger: un
// Host que no es local ni está permitido no llega a ella (DNS rebinding).
func TestEntornoDetrasDeProteger(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	h, err := hub.Abrir(ctx, hub.NewMemStore())
	if err != nil {
		t.Fatal(err)
	}
	svc := app.NuevoServicio(h)
	tr := &app.Trabajo{Svc: svc, Sesiones: agente.NuevoRegistro()}
	tr.Terminales = pty.NuevoGestor(tr.AlCerrarTerminal)
	// Un workspace cargado y con memoria: así la petición llega de verdad al
	// handler y responde lo suyo (200/201/404 con su JSON), no un 404 de ruta ausente.
	tr.Memoria = &memstore.Almacenes{Dir: t.TempDir()}
	defer func() { _ = tr.Memoria.Cerrar() }()
	tr.UsarWorkspaces([]workspace.Workspace{{Nombre: "personal", Host: "h", Raiz: t.TempDir()}})
	defer tr.Terminales.TerminarTodas(0)
	rc := &agente.Receptor{Registro: tr.Sesiones, Contextos: app.Contextos{Svc: svc}, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}

	cfg := config.PorDefecto()
	cfg.Escuchar = "127.0.0.1:0"
	listo := make(chan string, 1)
	hecho := make(chan error, 1)
	go func() {
		hecho <- daemon.Ejecutar(ctx, cfg, config.Rutas(t.TempDir()), daemon.Opciones{
			Registradores: []daemon.Registrador{func(mux *http.ServeMux) {
				registrarRutas(mux, depsRutas{Svc: svc, Hub: h, Persona: "olga", Host: "h", Trabajo: tr, Receptor: rc, Sesiones: tr.Sesiones,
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

	pedir := func(host string) int {
		req, _ := http.NewRequest("GET", "http://"+addr+"/api/tarjetas/per/PER-001/entorno", nil)
		req.Host = host
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	if c := pedir("evil.example.com"); c != http.StatusMisdirectedRequest {
		t.Fatalf("un Host ajeno debe ser rechazado por proteger, fue %d", c)
	}
	if c := pedir(addr); c != http.StatusNotFound { // llega a la ruta: el tablero no existe
		t.Fatalf("un Host local llega al handler (404 por tablero inexistente), fue %d", c)
	}
}

// La salida de una terminal (que puede traer lo que el agente o la persona escribió)
// cuelga del mux del daemon detrás de proteger: un Host ajeno no la alcanza.
func TestSalidaDeTerminalDetrasDeProteger(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	h, err := hub.Abrir(ctx, hub.NewMemStore())
	if err != nil {
		t.Fatal(err)
	}
	svc := app.NuevoServicio(h)
	tr := &app.Trabajo{Svc: svc, Sesiones: agente.NuevoRegistro()}
	tr.Terminales = pty.NuevoGestor(tr.AlCerrarTerminal)
	defer tr.Terminales.TerminarTodas(0)
	rc := &agente.Receptor{Registro: tr.Sesiones, Contextos: app.Contextos{Svc: svc}, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}

	cfg := config.PorDefecto()
	cfg.Escuchar = "127.0.0.1:0"
	listo := make(chan string, 1)
	hecho := make(chan error, 1)
	go func() {
		hecho <- daemon.Ejecutar(ctx, cfg, config.Rutas(t.TempDir()), daemon.Opciones{
			Registradores: []daemon.Registrador{func(mux *http.ServeMux) {
				registrarRutas(mux, depsRutas{Svc: svc, Hub: h, Persona: "olga", Host: "h", Trabajo: tr, Receptor: rc, Sesiones: tr.Sesiones,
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
	pedir := func(host string) int {
		req, _ := http.NewRequest("GET", "http://"+addr+"/api/terminales/t1/salida?cuanto=fallo", nil)
		req.Host = host
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	if c := pedir("evil.example.com"); c != http.StatusMisdirectedRequest {
		t.Fatalf("un Host ajeno debe ser rechazado por proteger, fue %d", c)
	}
	if c := pedir(addr); c != http.StatusNotFound { // llega a la ruta: la terminal no existe
		t.Fatalf("un Host local llega al handler (404 por terminal inexistente), fue %d", c)
	}
}

// Las rutas de memoria cuelgan del mux que el daemon sirve detrás de proteger:
// un Host ajeno no las alcanza (DNS rebinding) y lo que escribe exige un Origin
// propio. Sin Origin (CLI, MCP) o con el propio pasa y llega al handler.
func TestMemoriaDetrasDeProteger(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	h, err := hub.Abrir(ctx, hub.NewMemStore())
	if err != nil {
		t.Fatal(err)
	}
	svc := app.NuevoServicio(h)
	tr := &app.Trabajo{Svc: svc, Sesiones: agente.NuevoRegistro()}
	tr.Terminales = pty.NuevoGestor(tr.AlCerrarTerminal)
	// Un workspace cargado y con memoria: así la petición llega de verdad al
	// handler y responde lo suyo (200/201/404 con su JSON), no un 404 de ruta ausente.
	tr.Memoria = &memstore.Almacenes{Dir: t.TempDir()}
	defer func() { _ = tr.Memoria.Cerrar() }()
	tr.UsarWorkspaces([]workspace.Workspace{{Nombre: "personal", Host: "h", Raiz: t.TempDir()}})
	defer tr.Terminales.TerminarTodas(0)
	rc := &agente.Receptor{Registro: tr.Sesiones, Contextos: app.Contextos{Svc: svc}, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}

	cfg := config.PorDefecto()
	cfg.Escuchar = "127.0.0.1:0"
	listo := make(chan string, 1)
	hecho := make(chan error, 1)
	go func() {
		hecho <- daemon.Ejecutar(ctx, cfg, config.Rutas(t.TempDir()), daemon.Opciones{
			Registradores: []daemon.Registrador{func(mux *http.ServeMux) {
				registrarRutas(mux, depsRutas{Svc: svc, Hub: h, Persona: "olga", Host: "h", Trabajo: tr, Receptor: rc, Sesiones: tr.Sesiones,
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

	pedir := func(metodo, ruta, host, origen string) (int, string) {
		req, _ := http.NewRequest(metodo, "http://"+addr+ruta, strings.NewReader(`{"titulo":"x"}`))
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
		cuerpo, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(cuerpo)
	}
	// quiero es lo que responde el handler de memoria con el workspace cargado:
	// un código exacto y, si es de error, su JSON {"error": ...} (una ruta
	// ausente también da 404, pero con otro cuerpo).
	rutas := []struct {
		metodo, ruta string
		quiero       int
	}{
		{"GET", "/api/workspaces/personal/memoria", http.StatusOK},
		{"GET", "/api/workspaces/personal/memoria/temas", http.StatusOK},
		{"GET", "/api/workspaces/personal/memoria/paquete", http.StatusOK},
		{"GET", "/api/workspaces/personal/memoria/config", http.StatusOK},
		{"GET", "/api/workspaces/personal/hilos", http.StatusOK},
		{"GET", "/api/workspaces/personal/hilos/sugerencia?sesion=s", http.StatusNotFound}, // la sesión no existe
		// Lo que escribe, de aquí en adelante:
		{"POST", "/api/workspaces/personal/memoria", http.StatusCreated},
		{"PATCH", "/api/workspaces/personal/memoria/abc", http.StatusBadRequest},  // sin estado en el cuerpo
		{"PUT", "/api/workspaces/personal/memoria/config", http.StatusBadRequest}, // «titulo» no es un campo de la config
		{"POST", "/api/workspaces/personal/hilos", http.StatusBadRequest},         // «nombre» vacío
		{"POST", "/api/workspaces/personal/hilos/h/cerrar", http.StatusNotFound},
		{"POST", "/api/workspaces/personal/hilos/h/tarjeta", http.StatusBadRequest},    // el workspace no tiene tablero
		{"PUT", "/api/workspaces/personal/sesiones/s/hilo", http.StatusNotFound},       // la sesión no existe
		{"POST", "/api/workspaces/personal/sesiones/s/tarjeta", http.StatusBadRequest}, // el workspace no tiene tablero
		// El relevo y «seguir con…» lanzan procesos y escriben archivos: también detrás de proteger.
		{"POST", "/api/hilos/h/relevo", http.StatusNotFound},
		{"POST", "/api/workspaces/personal/hilos/h/relevo", http.StatusNotFound},
		{"POST", "/api/workspaces/personal/hilos/h/seguir", http.StatusNotFound},
		{"POST", "/api/tableros/per/tarjetas/PER-001/relevo", http.StatusNotFound}, // el workspace no tiene tablero
		{"POST", "/api/tableros/per/tarjetas/PER-001/seguir", http.StatusNotFound},
		// Integrar una subtarea hace un merge en el worktree de la madre.
		{"POST", "/api/tableros/per/tarjetas/PER-001/integrar", http.StatusNotFound},
		{"POST", "/api/tableros/per/tarjetas/PER-001/integrar/relevo", http.StatusNotFound},
	}
	for _, r := range rutas {
		if c, _ := pedir(r.metodo, r.ruta, "evil.example.com", ""); c != http.StatusMisdirectedRequest {
			t.Errorf("%s %s con Host ajeno = %d, quiero 421", r.metodo, r.ruta, c)
		}
		c, cuerpo := pedir(r.metodo, r.ruta, "", "")
		if c != r.quiero {
			t.Errorf("%s %s sin Origin debe llegar al handler: %d, quiero %d (%s)", r.metodo, r.ruta, c, r.quiero, cuerpo)
		}
		if r.quiero >= 400 && !strings.HasPrefix(cuerpo, `{"error":`) {
			t.Errorf("%s %s: el cuerpo no es el del handler de memoria: %q", r.metodo, r.ruta, cuerpo)
		}
	}
	for _, r := range rutas[6:] { // lo que escribe
		if c, _ := pedir(r.metodo, r.ruta, "", "https://evil.example.com"); c != http.StatusForbidden {
			t.Errorf("%s %s con Origen ajeno = %d, quiero 403", r.metodo, r.ruta, c)
		}
		if c, _ := pedir(r.metodo, r.ruta, "", "http://amnesia.localhost"); c != r.quiero {
			t.Errorf("%s %s con el Origin propio debe llegar al handler: %d, quiero %d", r.metodo, r.ruta, c, r.quiero)
		}
	}
}

// «Mandar a…» (listar destinos y mandar la salida de una terminal a una sesión) cuelga del mux
// que el daemon sirve detrás de proteger: un Host ajeno no lo alcanza (DNS rebinding, que
// leería las terminales y llenaría de texto a un agente) y mandar exige un Origin propio.
// Lo rechazado no deja nada en el canal; sin Origin (CLI) o con el propio, llega y manda.
func TestMandarDetrasDeProteger(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	h, err := hub.Abrir(ctx, hub.NewMemStore())
	if err != nil {
		t.Fatal(err)
	}
	svc := app.NuevoServicio(h)
	tr := &app.Trabajo{Svc: svc, Sesiones: agente.NuevoRegistro()}
	tr.Terminales = pty.NuevoGestor(tr.AlCerrarTerminal)
	tr.Memoria = &memstore.Almacenes{Dir: t.TempDir()}
	defer func() { _ = tr.Memoria.Cerrar() }()
	raiz := t.TempDir()
	tr.UsarWorkspaces([]workspace.Workspace{{Nombre: "personal", Host: "h", Raiz: raiz}})
	defer tr.Terminales.TerminarTodas(0)
	avisos, err := app.NuevoCanal(tr, h, canal.Presupuesto{})
	if err != nil {
		t.Fatal(err)
	}
	defer avisos.Canal.Cerrar()
	env := []string{"PATH=" + os.Getenv("PATH"), "TERM=xterm-256color"}
	for id, cmd := range map[string][]string{"sh-1": {"bash", "--norc", "--noprofile", "-c", `printf 'hola desde la terminal\r\n'; sleep 60`}, "ses-term": {"sleep", "60"}} {
		if _, err := tr.Terminales.Crear(pty.Opciones{ID: id, Dir: raiz, Cmd: cmd, Env: env}); err != nil {
			t.Fatal(err)
		}
	}
	tr.Sesiones.Registrar(agente.Sesion{ID: "s1", Agente: "claude", Workspace: "personal", Terminal: "ses-term"})
	rc := &agente.Receptor{Registro: tr.Sesiones, Contextos: app.Contextos{Svc: svc}, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Avisos: avisos}

	cfg := config.PorDefecto()
	cfg.Escuchar = "127.0.0.1:0"
	listo := make(chan string, 1)
	hecho := make(chan error, 1)
	go func() {
		hecho <- daemon.Ejecutar(ctx, cfg, config.Rutas(t.TempDir()), daemon.Opciones{
			Registradores: []daemon.Registrador{func(mux *http.ServeMux) {
				registrarRutas(mux, depsRutas{Svc: svc, Hub: h, Persona: "ana", Host: "h", Trabajo: tr, Receptor: rc, Sesiones: tr.Sesiones,
					Canal: avisos.Canal, Avisos: avisos,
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
	const mandar = `{"destino":"s1","cuanto":"pantalla"}`
	if c, _ := pedir("GET", "/api/terminales/sh-1/destinos", "", "evil.example.com", ""); c != http.StatusMisdirectedRequest {
		t.Fatalf("GET destinos con un Host ajeno = %d, quiero 421", c)
	}
	if c, _ := pedir("POST", "/api/terminales/sh-1/mandar", mandar, "evil.example.com", ""); c != http.StatusMisdirectedRequest {
		t.Fatalf("POST mandar con un Host ajeno = %d, quiero 421", c)
	}
	if c, _ := pedir("POST", "/api/terminales/sh-1/mandar", mandar, "", "https://evil.example.com"); c != http.StatusForbidden {
		t.Fatalf("POST mandar con un Origin ajeno = %d, quiero 403", c)
	}
	// Lo rechazado no mandó nada: el canal ni siquiera sigue a la sesión.
	if c, _ := pedir("GET", "/api/sesiones/s1/avisos?pendientes=1", "", "", ""); c != http.StatusNotFound {
		t.Fatalf("tras lo rechazado la sesión no debe tener avisos (404), fue %d", c)
	}
	if c, b := pedir("GET", "/api/terminales/sh-1/destinos", "", "", ""); c != http.StatusOK || !strings.Contains(b, `"id":"s1"`) {
		t.Fatalf("un Host local llega al handler y lista el destino: %d %s", c, b)
	}
	for _, origen := range []string{"", "http://amnesia.localhost"} {
		if c, b := pedir("POST", "/api/terminales/sh-1/mandar", mandar, "", origen); c != http.StatusOK || !strings.Contains(b, `"destino":{"id":"s1"`) {
			t.Fatalf("mandar con Origin %q debe llegar al handler: %d %s", origen, c, b)
		}
	}
	if c, b := pedir("GET", "/api/sesiones/s1/avisos?pendientes=1", "", "", ""); c != http.StatusOK || strings.Count(b, `"tipo":"mandado"`) != 1 || !strings.Contains(b, "hola desde la terminal") {
		t.Fatalf("lo aceptado llegó a la sesión, una vez (el segundo sustituye al primero): %d %s", c, b)
	}
}

// Los avisos por sesión y el hook de los agentes abiertos a mano cuelgan del mux
// que el daemon sirve detrás de proteger: un Host ajeno no los alcanza (DNS
// rebinding, que leería lo que cambia en las tarjetas) y lo que escribe exige un
// Origin propio. Sin Origin (CLI, hooks) o con el propio pasa y llega al handler.
func TestCanalDetrasDeProteger(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	h, err := hub.Abrir(ctx, hub.NewMemStore())
	if err != nil {
		t.Fatal(err)
	}
	svc := app.NuevoServicio(h)
	tr := &app.Trabajo{Svc: svc, Sesiones: agente.NuevoRegistro()}
	tr.Terminales = pty.NuevoGestor(tr.AlCerrarTerminal)
	tr.Memoria = &memstore.Almacenes{Dir: t.TempDir()}
	defer func() { _ = tr.Memoria.Cerrar() }()
	tr.UsarWorkspaces([]workspace.Workspace{{Nombre: "personal", Host: "h", Raiz: t.TempDir()}})
	defer tr.Terminales.TerminarTodas(0)
	avisos, err := app.NuevoCanal(tr, h, canal.Presupuesto{})
	if err != nil {
		t.Fatal(err)
	}
	defer avisos.Canal.Cerrar()
	rc := &agente.Receptor{Registro: tr.Sesiones, Contextos: app.Contextos{Svc: svc}, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Avisos: avisos}

	cfg := config.PorDefecto()
	cfg.Escuchar = "127.0.0.1:0"
	listo := make(chan string, 1)
	hecho := make(chan error, 1)
	go func() {
		hecho <- daemon.Ejecutar(ctx, cfg, config.Rutas(t.TempDir()), daemon.Opciones{
			Registradores: []daemon.Registrador{func(mux *http.ServeMux) {
				registrarRutas(mux, depsRutas{Svc: svc, Hub: h, Persona: "ana", Host: "h", Trabajo: tr, Receptor: rc, Sesiones: tr.Sesiones,
					Canal: avisos.Canal, Avisos: avisos,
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
	// quiero es lo que responde el handler del canal: la sesión no existe (404 con
	// su JSON), el cuerpo es inválido (400) o el hook calla (200 con {}).
	rutas := []struct {
		metodo, ruta, cuerpo string
		quiero               int
		escribe              bool
	}{
		{"GET", "/api/sesiones/s1/avisos?pendientes=1", "", http.StatusNotFound, false},
		{"GET", "/api/sesiones/s1/avisos", "", http.StatusNotFound, false},
		{"GET", "/api/sesiones/s1/avisos/altas", "", http.StatusNotFound, false},
		{"POST", "/api/sesiones/s1/avisos/entregados", `{"ids":["a"]}`, http.StatusNotFound, true},
		{"POST", "/api/sesiones/s1/avisos/entregados", `{`, http.StatusBadRequest, true},
		{"POST", "/hooks/terminal/avisos", `{"terminal":"t","cwd":"/nada"}`, http.StatusOK, true},
		{"POST", "/hooks/terminal/archivo", `{"terminal":"t","cwd":"/nada","ruta":"a.go"}`, http.StatusOK, true},
	}
	for _, r := range rutas {
		if c, _ := pedir(r.metodo, r.ruta, r.cuerpo, "evil.example.com", ""); c != http.StatusMisdirectedRequest {
			t.Errorf("%s %s con Host ajeno = %d, quiero 421", r.metodo, r.ruta, c)
		}
		c, cuerpo := pedir(r.metodo, r.ruta, r.cuerpo, "", "")
		if c != r.quiero {
			t.Errorf("%s %s sin Origin debe llegar al handler: %d, quiero %d (%s)", r.metodo, r.ruta, c, r.quiero, cuerpo)
		}
		if r.quiero >= 400 && !strings.HasPrefix(cuerpo, `{"error":`) {
			t.Errorf("%s %s: el cuerpo no es el del handler del canal: %q", r.metodo, r.ruta, cuerpo)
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

	// El flujo de altas es un GET que gasta avisos: proteger lo deja pasar, pero
	// el handler rechaza lo que venga de una página (Origin o Sec-Fetch-Site ajeno).
	altas := func(cabecera, valor string) int {
		req, _ := http.NewRequest("GET", "http://"+addr+"/api/sesiones/s1/avisos/altas", nil)
		req.Header.Set(cabecera, valor)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	for _, c := range []struct {
		cabecera, valor string
		quiero          int
	}{
		{"Origin", "https://evil.example.com", http.StatusForbidden},
		{"Origin", "null", http.StatusForbidden},
		{"Sec-Fetch-Site", "cross-site", http.StatusForbidden},
		{"Sec-Fetch-Site", "same-site", http.StatusForbidden},
		{"Sec-Fetch-Site", "none", http.StatusNotFound},
		{"Sec-Fetch-Site", "same-origin", http.StatusNotFound},
	} {
		if got := altas(c.cabecera, c.valor); got != c.quiero {
			t.Errorf("altas con %s: %s = %d, quiero %d", c.cabecera, c.valor, got, c.quiero)
		}
	}
}

// El atrapa-correos y su bandeja cuelgan del mux que el daemon sirve detrás de
// proteger: un Host ajeno no los alcanza (DNS rebinding, que leería los correos
// del entorno) y lo que escribe (activar, retirar, vaciar la bandeja) exige un
// Origin propio. Con una bandeja de verdad detrás, un correo de prueba se lee.
func TestCorreoDetrasDeProteger(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	h, err := hub.Abrir(ctx, hub.NewMemStore())
	if err != nil {
		t.Fatal(err)
	}
	svc := app.NuevoServicio(h)
	yo := domain.Autor{Tipo: domain.AutorPersona, ID: "olga"}
	if _, err := svc.NuevoTablero(ctx, "per", "PER", "Personal", []string{"olga"}, yo); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CrearTarjeta(ctx, "per", yo, app.NuevaTarjeta{Titulo: "una"}); err != nil {
		t.Fatal(err)
	}
	tr := &app.Trabajo{Svc: svc, Sesiones: agente.NuevoRegistro()}
	tr.Terminales = pty.NuevoGestor(tr.AlCerrarTerminal)
	tr.UsarWorkspaces([]workspace.Workspace{{Nombre: "personal", Host: "h", Raiz: t.TempDir(), Tablero: workspace.Tablero{ID: "per", Prefijo: "PER"}}})
	defer tr.Terminales.TerminarTodas(0)
	rc := &agente.Receptor{Registro: tr.Sesiones, Contextos: app.Contextos{Svc: svc}, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}

	// Un Mailpit de mentira con un correo, detrás de un Docker de mentira.
	mailpit := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /api/v1/info":
			_, _ = io.WriteString(w, `{}`)
		case "GET /api/v1/messages":
			_, _ = io.WriteString(w, `{"messages":[{"Subject":"Bienvenido"}]}`)
		case "DELETE /api/v1/messages":
			_, _ = io.WriteString(w, `ok`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer mailpit.Close()
	_, p, _ := net.SplitHostPort(strings.TrimPrefix(mailpit.URL, "http://"))
	dk := falso.NuevoCorreos()
	dk.HTTP, _ = strconv.Atoi(p)
	correo := &app.CorreoEntorno{Trabajo: tr, Docker: dk}

	cfg := config.PorDefecto()
	cfg.Escuchar = "127.0.0.1:0"
	listo := make(chan string, 1)
	hecho := make(chan error, 1)
	go func() {
		hecho <- daemon.Ejecutar(ctx, cfg, config.Rutas(t.TempDir()), daemon.Opciones{
			Registradores: []daemon.Registrador{func(mux *http.ServeMux) {
				registrarRutas(mux, depsRutas{Svc: svc, Hub: h, Persona: "olga", Host: "h", Trabajo: tr, Receptor: rc, Sesiones: tr.Sesiones, Correo: correo,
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

	pedir := func(metodo, ruta, host, origen string) (int, string) {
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
		defer res.Body.Close()
		cuerpo, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(cuerpo)
	}
	const base = "/api/tarjetas/per/PER-001/entorno/correo"
	// Activarlo (escribe: con el Origin propio) para que la bandeja tenga algo detrás.
	if c, _ := pedir("POST", base, "", "https://evil.example.com"); c != http.StatusForbidden {
		t.Fatalf("POST con Origin ajeno = %d, quiero 403", c)
	}
	if len(dk.Nombres()) != 0 {
		t.Fatal("un Origin ajeno no activa nada")
	}
	if c, cuerpo := pedir("POST", base, "", "http://amnesia.localhost"); c != http.StatusOK {
		t.Fatalf("POST con el Origin propio: %d %s", c, cuerpo)
	}
	lecturas := []string{base, base + "/api/v1/messages", base + "/api/v1/info"}
	for _, ruta := range lecturas {
		if c, _ := pedir("GET", ruta, "evil.example.com", ""); c != http.StatusMisdirectedRequest {
			t.Errorf("GET %s con Host ajeno = %d, quiero 421", ruta, c)
		}
	}
	if c, cuerpo := pedir("GET", base+"/api/v1/messages", "", ""); c != http.StatusOK || !strings.Contains(cuerpo, "Bienvenido") {
		t.Fatalf("la bandeja con Host local: %d %s", c, cuerpo)
	}
	// Lo que escribe: vaciar la bandeja y retirar.
	for _, ruta := range []string{base + "/api/v1/messages", base} {
		if c, _ := pedir("DELETE", ruta, "evil.example.com", ""); c != http.StatusMisdirectedRequest {
			t.Errorf("DELETE %s con Host ajeno = %d, quiero 421", ruta, c)
		}
		if c, _ := pedir("DELETE", ruta, "", "https://evil.example.com"); c != http.StatusForbidden {
			t.Errorf("DELETE %s con Origin ajeno = %d, quiero 403", ruta, c)
		}
	}
	if len(dk.Nombres()) != 1 {
		t.Fatal("ni el Host ni el Origin ajenos retiraron el atrapa-correos")
	}
	if c, cuerpo := pedir("DELETE", base+"/api/v1/messages", "", "http://amnesia.localhost"); c != http.StatusOK || cuerpo != "ok" {
		t.Fatalf("vaciar con el Origin propio: %d %s", c, cuerpo)
	}
	if c, _ := pedir("DELETE", base, "", "http://amnesia.localhost"); c != http.StatusOK || len(dk.Nombres()) != 0 {
		t.Fatalf("retirar con el Origin propio: %d %v", c, dk.Nombres())
	}
}

// integracionesSinSondeo es un Servicio cuya detección no toca la máquina:
// ni red, ni Docker, ni systemd, ni el PATH.
func integracionesSinSondeo() *integraciones.Servicio {
	return &integraciones.Servicio{Detector: &integraciones.Detector{
		Getenv: func(string) string { return "" },
		Buscar: func(string) (string, error) { return "", errors.New("no está") },
		PM: func(context.Context, string) (client.VersionInfo, error) {
			return client.VersionInfo{}, errors.New("apagado")
		},
		Docker:  func(context.Context) (string, error) { return "", errors.New("sin docker") },
		Systemd: func(context.Context) integraciones.Estado { return integraciones.Estado{Motivo: "sin systemd"} },
	}}
}

// GET /api/integraciones cuelga del mux que el daemon sirve detrás de proteger:
// un Host ajeno no la alcanza (DNS rebinding), uno local sí, y con todo apagado
// responde igual.
func TestIntegracionesDetrasDeProteger(t *testing.T) {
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
				registrarRutas(mux, depsRutas{Svc: svc, Hub: h, Persona: "olga", Host: "h", Trabajo: tr, Receptor: rc, Sesiones: tr.Sesiones,
					Integraciones: integracionesSinSondeo(),
					Tableros:      func() []string { return nil }, Dist: fstest.MapFS{"dist/index.html": {Data: []byte("ui")}}})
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

	pedir := func(host string) (int, string) {
		req, _ := http.NewRequest("GET", "http://"+addr+"/api/integraciones", nil)
		req.Host = host
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b)
	}
	if c, _ := pedir("evil.example.com"); c != http.StatusMisdirectedRequest {
		t.Fatalf("un Host ajeno debe ser rechazado por proteger, fue %d", c)
	}
	c, cuerpo := pedir(addr)
	if c != http.StatusOK || !strings.Contains(cuerpo, `"pm":{"disponible":false`) {
		t.Fatalf("un Host local llega al handler y dice que pm está apagado: %d %s", c, cuerpo)
	}
}

// GET y PUT /api/workspaces/{ws}/entornos/{repo}/manifiesto cuelgan del mux que
// el daemon sirve detrás de proteger: un Host ajeno no las alcanza (DNS
// rebinding), el PUT exige un Origin propio, y con uno local se llega al
// handler y se guarda el manifiesto propio del workspace.
func TestManifiestoDetrasDeProteger(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	h, err := hub.Abrir(ctx, hub.NewMemStore())
	if err != nil {
		t.Fatal(err)
	}
	svc := app.NuevoServicio(h)
	tr := &app.Trabajo{Svc: svc, Sesiones: agente.NuevoRegistro()}
	tr.Terminales = pty.NuevoGestor(tr.AlCerrarTerminal)
	raiz := t.TempDir()
	if err := os.MkdirAll(filepath.Join(raiz, "api"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(raiz, "api", "go.mod"), []byte("module x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(raiz, "api", "main.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	tr.UsarWorkspaces([]workspace.Workspace{{Nombre: "empresa", Host: "h", Raiz: raiz, Repos: workspace.Repos{Gestionados: []string{"api"}}}})
	defer tr.Terminales.TerminarTodas(0)
	rc := &agente.Receptor{Registro: tr.Sesiones, Contextos: app.Contextos{Svc: svc}, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	dirWS := t.TempDir()

	cfg := config.PorDefecto()
	cfg.Escuchar = "127.0.0.1:0"
	listo := make(chan string, 1)
	hecho := make(chan error, 1)
	go func() {
		hecho <- daemon.Ejecutar(ctx, cfg, config.Rutas(t.TempDir()), daemon.Opciones{
			Registradores: []daemon.Registrador{func(mux *http.ServeMux) {
				registrarRutas(mux, depsRutas{Svc: svc, Hub: h, Persona: "olga", Host: "h", Trabajo: tr, Receptor: rc, Sesiones: tr.Sesiones,
					Manifiestos: &manifiesto.Servicio{Dir: dirWS, Repo: tr.CarpetaRepo},
					Tableros:    func() []string { return nil }, Dist: fstest.MapFS{"dist/index.html": {Data: []byte("ui")}}})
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

	pedir := func(metodo, host, origen, cuerpo string) (int, string) {
		req, _ := http.NewRequest(metodo, "http://"+addr+"/api/workspaces/empresa/entornos/api/manifiesto", strings.NewReader(cuerpo))
		req.Host = host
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
	const cuerpo = `{"nivel":1,"comando":"go run ./cmd/x"}`
	if c, _ := pedir("GET", "evil.example.com", "", ""); c != http.StatusMisdirectedRequest {
		t.Fatalf("GET con un Host ajeno debe rechazarlo proteger, fue %d", c)
	}
	if c, _ := pedir("PUT", "evil.example.com", "", cuerpo); c != http.StatusMisdirectedRequest {
		t.Fatalf("PUT con un Host ajeno debe rechazarlo proteger, fue %d", c)
	}
	if c, _ := pedir("PUT", addr, "http://evil.example.com", cuerpo); c != http.StatusForbidden {
		t.Fatalf("PUT desde un Origin ajeno debe rechazarlo proteger, fue %d", c)
	}
	if _, err := os.Stat(filepath.Join(dirWS, "empresa")); !os.IsNotExist(err) {
		t.Fatal("un PUT rechazado no debe escribir nada")
	}
	c, b := pedir("GET", addr, "", "")
	if c != http.StatusOK || !strings.Contains(b, `"comando":"go run ."`) {
		t.Fatalf("un Host local llega al handler y da el borrador: %d %s", c, b)
	}
	c, b = pedir("PUT", addr, "http://"+addr, cuerpo)
	if c != http.StatusOK || !strings.Contains(b, `"origen":"propio"`) {
		t.Fatalf("un PUT con Origin propio guarda: %d %s", c, b)
	}
	if _, err := os.Stat(filepath.Join(dirWS, "empresa", "entornos", "api.yaml")); err != nil {
		t.Fatal(err)
	}
}

// El ciclo de vida del entorno cuelga del mux que el daemon sirve detrás de
// proteger: un Host ajeno no lo alcanza (DNS rebinding), y arrancar, apagar,
// destruir o pedir una acción exigen un Origin propio (si viene de un navegador).
// Sin Origin (CLI, MCP) o con el propio pasa y llega al handler.
func TestCicloDelEntornoDetrasDeProteger(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	h, err := hub.Abrir(ctx, hub.NewMemStore())
	if err != nil {
		t.Fatal(err)
	}
	svc := app.NuevoServicio(h)
	tr := &app.Trabajo{Svc: svc, Sesiones: agente.NuevoRegistro()}
	tr.Terminales = pty.NuevoGestor(tr.AlCerrarTerminal)
	tr.UsarWorkspaces(nil)
	tr.Entornos = &app.Entornos{Trabajo: tr}
	defer tr.Terminales.TerminarTodas(0)
	rc := &agente.Receptor{Registro: tr.Sesiones, Contextos: app.Contextos{Svc: svc}, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}

	cfg := config.PorDefecto()
	cfg.Escuchar = "127.0.0.1:0"
	listo := make(chan string, 1)
	hecho := make(chan error, 1)
	go func() {
		hecho <- daemon.Ejecutar(ctx, cfg, config.Rutas(t.TempDir()), daemon.Opciones{
			Registradores: []daemon.Registrador{func(mux *http.ServeMux) {
				registrarRutas(mux, depsRutas{Svc: svc, Hub: h, Persona: "olga", Host: "h", Trabajo: tr, Receptor: rc, Sesiones: tr.Sesiones,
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

	pedir := func(metodo, verbo, host, origen string) int {
		req, _ := http.NewRequest(metodo, "http://"+addr+"/api/tarjetas/per/PER-001/entorno/"+verbo, strings.NewReader(`{"nombre":"x"}`))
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
	for _, verbo := range []string{"up", "down", "destroy", "accion", "tests"} {
		if c := pedir("POST", verbo, "evil.example.com", ""); c != http.StatusMisdirectedRequest {
			t.Errorf("%s: un Host ajeno debe ser rechazado por proteger, fue %d", verbo, c)
		}
		if c := pedir("POST", verbo, "", "https://evil.example.com"); c != http.StatusForbidden {
			t.Errorf("%s: un Origin ajeno no puede escribir, fue %d", verbo, c)
		}
		if c := pedir("POST", verbo, "", "http://localhost:5173"); c != http.StatusForbidden { // otra app local, tampoco
			t.Errorf("%s: otra app local no puede escribir, fue %d", verbo, c)
		}
		// Sin Origin (CLI) o con el de la interfaz llega al handler: el tablero no existe.
		// (el cuerpo de la prueba trae un campo que up, down, destroy y tests no admiten: 400; accion: 404 por el tablero)
		for _, origen := range []string{"", "http://amnesia.localhost:9810"} {
			if c := pedir("POST", verbo, "", origen); c != http.StatusBadRequest && c != http.StatusNotFound {
				t.Errorf("%s con Origin %q llega al handler (400 o 404), fue %d", verbo, origen, c)
			}
		}
	}
	// El WebSocket del estado: Host ajeno rechazado; Host local llega al handler (404, sin tablero).
	ws := func(host string) int {
		req, _ := http.NewRequest("GET", "http://"+addr+"/api/tarjetas/per/PER-001/entorno/ws", nil)
		req.Host = host
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	if c := ws("evil.example.com"); c != http.StatusMisdirectedRequest {
		t.Errorf("ws: un Host ajeno debe ser rechazado por proteger, fue %d", c)
	}
	if c := ws(addr); c != http.StatusNotFound {
		t.Errorf("ws: un Host local llega al handler (404 por tablero inexistente), fue %d", c)
	}
}

// Los logs del entorno cuelgan del mux que el daemon sirve detrás de proteger:
// un Host ajeno (DNS rebinding) no los lee, ni por HTTP ni por WebSocket; un
// Host local llega al handler (aquí, 404 por tablero inexistente).
func TestLogsDelEntornoDetrasDeProteger(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	h, err := hub.Abrir(ctx, hub.NewMemStore())
	if err != nil {
		t.Fatal(err)
	}
	svc := app.NuevoServicio(h)
	tr := &app.Trabajo{Svc: svc, Sesiones: agente.NuevoRegistro()}
	tr.Terminales = pty.NuevoGestor(tr.AlCerrarTerminal)
	tr.UsarWorkspaces(nil)
	tr.Entornos = &app.Entornos{Trabajo: tr}
	defer tr.Terminales.TerminarTodas(0)
	logsEntorno := &app.LogsEntorno{Trabajo: tr, Entornos: tr.Entornos}
	defer logsEntorno.Cerrar()
	rc := &agente.Receptor{Registro: tr.Sesiones, Contextos: app.Contextos{Svc: svc}, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}

	cfg := config.PorDefecto()
	cfg.Escuchar = "127.0.0.1:0"
	listo := make(chan string, 1)
	hecho := make(chan error, 1)
	go func() {
		hecho <- daemon.Ejecutar(ctx, cfg, config.Rutas(t.TempDir()), daemon.Opciones{
			Registradores: []daemon.Registrador{func(mux *http.ServeMux) {
				registrarRutas(mux, depsRutas{Svc: svc, Hub: h, Persona: "olga", Host: "h", Trabajo: tr, Logs: logsEntorno, Receptor: rc, Sesiones: tr.Sesiones,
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
	pedir := func(ruta, host string) int {
		req, _ := http.NewRequest("GET", "http://"+addr+"/api/tarjetas/per/PER-001/entorno/"+ruta, nil)
		if host != "" {
			req.Host = host
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	for _, ruta := range []string{"logs", "logs/buscar?q=500", "logs/ws"} {
		if c := pedir(ruta, "evil.example.com"); c != http.StatusMisdirectedRequest {
			t.Errorf("%s: un Host ajeno debe ser rechazado por proteger, fue %d", ruta, c)
		}
		if c := pedir(ruta, addr); c != http.StatusNotFound {
			t.Errorf("%s: un Host local llega al handler (404 por tablero inexistente), fue %d", ruta, c)
		}
	}
}

// El inspector y el receptor de webhooks, montados como en serve: la API del
// inspector detrás de proteger (Host local; en lo que escribe, Origin propio) y
// el receptor atendido por el proxy del daemon solo hacia un entorno que existe.
func TestInspectorYWebhooksDetrasDeProteger(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	h, err := hub.Abrir(ctx, hub.NewMemStore())
	if err != nil {
		t.Fatal(err)
	}
	svc := app.NuevoServicio(h)
	yo := domain.Autor{Tipo: domain.AutorPersona, ID: "olga"}
	if _, err := svc.NuevoTablero(ctx, "per", "PER", "Personal", []string{"olga"}, yo); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CrearTarjeta(ctx, "per", yo, app.NuevaTarjeta{Titulo: "una"}); err != nil {
		t.Fatal(err)
	}
	tr := &app.Trabajo{Svc: svc, Sesiones: agente.NuevoRegistro(), URLDaemon: "http://127.0.0.1:9810"}
	tr.Terminales = pty.NuevoGestor(tr.AlCerrarTerminal)
	tr.UsarWorkspaces(nil)
	tr.Entornos = &app.Entornos{Trabajo: tr}
	defer tr.Terminales.TerminarTodas(0)
	rc := &agente.Receptor{Registro: tr.Sesiones, Contextos: app.Contextos{Svc: svc}, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}

	rutas := config.Rutas(t.TempDir())
	app1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "app") }))
	defer app1.Close()
	puerto := app1.Listener.Addr().(*net.TCPAddr).Port
	proxy := &puertosentorno.Proxy{Destinos: []puertosentorno.Destinos{puertosentorno.DestinosFunc(func(s string) (int, bool) { return puerto, s == "per-001" })}}
	ie := abrirInspector(rutas, tr, proxy)
	if ie == nil {
		t.Fatal("el inspector debe abrirse")
	}
	defer ie.Inspector.Cerrar()

	cfg := config.PorDefecto()
	cfg.Escuchar = "127.0.0.1:0"
	listo := make(chan string, 1)
	hecho := make(chan error, 1)
	go func() {
		hecho <- daemon.Ejecutar(ctx, cfg, rutas, daemon.Opciones{
			Proxy: proxy,
			Registradores: []daemon.Registrador{func(mux *http.ServeMux) {
				registrarRutas(mux, depsRutas{Svc: svc, Hub: h, Persona: "olga", Host: "h", Trabajo: tr, Inspector: ie, Receptor: rc, Sesiones: tr.Sesiones,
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
	pedir := func(metodo, ruta, host, origen, cuerpo string) int {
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
		res.Body.Close()
		return res.StatusCode
	}
	base := "/api/tarjetas/per/PER-001/entorno/inspector"
	for _, c := range []struct{ metodo, ruta, cuerpo string }{
		{"GET", base, ""},
		{"PUT", base, `{"activo":true}`},
		{"GET", base + "/peticiones", ""},
		{"DELETE", base + "/peticiones", ""},
		{"GET", base + "/peticiones/1", ""},
		{"POST", base + "/peticiones/1/repetir", ""},
	} {
		if got := pedir(c.metodo, c.ruta, "evil.example.com", "", c.cuerpo); got != http.StatusMisdirectedRequest {
			t.Errorf("%s %s: un Host ajeno debe ser rechazado por proteger, fue %d", c.metodo, c.ruta, got)
		}
		if c.metodo == "GET" {
			continue
		}
		if got := pedir(c.metodo, c.ruta, addr, "http://evil.example.com", c.cuerpo); got != http.StatusForbidden {
			t.Errorf("%s %s: un Origin ajeno debe ser rechazado, fue %d", c.metodo, c.ruta, got)
		}
		if got := pedir(c.metodo, c.ruta, addr, "http://localhost:5173", c.cuerpo); got != http.StatusForbidden {
			t.Errorf("%s %s: otra app local no es un origen propio, fue %d", c.metodo, c.ruta, got)
		}
		if got := pedir(c.metodo, c.ruta, addr, "http://amnesia.localhost:9810", c.cuerpo); got == http.StatusForbidden || got == http.StatusMisdirectedRequest {
			t.Errorf("%s %s: el origen propio llega al handler, fue %d", c.metodo, c.ruta, got)
		}
	}
	// El receptor de webhooks: Host propio del entorno o prefijo; un entorno que no existe, 404.
	if got := pedir("POST", "/e/per-001/_amnesia/webhooks/stripe", addr, "", "{}"); got != 200 {
		t.Errorf("webhook por prefijo: %d", got)
	}
	if got := pedir("POST", "/_amnesia/webhooks/stripe", "per-001.localhost", "", "{}"); got != 200 {
		t.Errorf("webhook por host, sin Origin (un servidor): %d", got)
	}
	// El Enrutador está fuera de la regla de Origin de proteger: el receptor la aplica él.
	for _, origen := range []string{"http://pagina-ajena.example", "http://localhost:5173", "null"} {
		if got := pedir("POST", "/_amnesia/webhooks/stripe", "per-001.localhost", origen, "{}"); got != http.StatusForbidden {
			t.Errorf("webhook con Origin %q: un navegador de otra página no escribe en el receptor, fue %d", origen, got)
		}
	}
	if got := pedir("POST", "/e/per-001/_amnesia/webhooks/stripe", addr, "http://pagina-ajena.example", "{}"); got != http.StatusForbidden {
		t.Errorf("webhook por prefijo con Origin ajeno: %d", got)
	}
	if got := pedir("POST", "/e/otro/_amnesia/webhooks/stripe", addr, "", "{}"); got != 404 {
		t.Errorf("un entorno que no existe no recibe webhooks: %d", got)
	}
	if got := pedir("POST", "/_amnesia/webhooks/stripe", "evil.example.com", "", "{}"); got != http.StatusMisdirectedRequest {
		t.Errorf("un Host ajeno no llega al receptor: %d", got)
	}
}

// El explorador de datos, montado como en serve: detrás de proteger (Host local
// o permitido y, en lo que escribe, Origin propio). Nada de esto abre excepción.
func TestDatosDetrasDeProteger(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	h, err := hub.Abrir(ctx, hub.NewMemStore())
	if err != nil {
		t.Fatal(err)
	}
	svc := app.NuevoServicio(h)
	yo := domain.Autor{Tipo: domain.AutorPersona, ID: "olga"}
	if _, err := svc.NuevoTablero(ctx, "per", "PER", "Personal", []string{"olga"}, yo); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CrearTarjeta(ctx, "per", yo, app.NuevaTarjeta{Titulo: "una"}); err != nil {
		t.Fatal(err)
	}
	tr := &app.Trabajo{Svc: svc, Sesiones: agente.NuevoRegistro(), URLDaemon: "http://127.0.0.1:9810"}
	tr.Terminales = pty.NuevoGestor(tr.AlCerrarTerminal)
	tr.UsarWorkspaces(nil)
	defer tr.Terminales.TerminarTodas(0)
	rc := &agente.Receptor{Registro: tr.Sesiones, Contextos: app.Contextos{Svc: svc}, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	de := &app.DatosEntorno{Trabajo: tr, Datos: &datos.Gestor{}}
	defer de.Datos.Cerrar()

	cfg := config.PorDefecto()
	cfg.Escuchar = "127.0.0.1:0"
	listo := make(chan string, 1)
	hecho := make(chan error, 1)
	go func() {
		hecho <- daemon.Ejecutar(ctx, cfg, config.Rutas(t.TempDir()), daemon.Opciones{
			Registradores: []daemon.Registrador{func(mux *http.ServeMux) {
				registrarRutas(mux, depsRutas{Svc: svc, Hub: h, Persona: "olga", Host: "h", Trabajo: tr, Datos: de, Receptor: rc, Sesiones: tr.Sesiones,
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
	pedir := func(metodo, ruta, host, origen, cuerpo string) int {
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
		res.Body.Close()
		return res.StatusCode
	}
	base := "/api/tarjetas/per/PER-001/entorno/datos"
	for _, c := range []struct{ metodo, ruta, cuerpo string }{
		{"GET", base, ""},
		{"PUT", base, `{"escritura":true}`},
		{"PUT", base + "/conexiones/x", `{"driver":"sqlite","ruta":"a.db"}`},
		{"DELETE", base + "/conexiones/x", ""},
		{"GET", base + "/conexiones/x/tablas", ""},
		{"POST", base + "/conexiones/x/consultar", `{"sql":"SELECT 1"}`},
		{"POST", base + "/conexiones/x/escribir", `{"sql":"DELETE FROM t"}`},
		{"POST", base + "/conexiones/x/fotos", ""},
		{"POST", base + "/conexiones/x/alrededor", ""},
		{"GET", base + "/fotos", ""},
	} {
		if got := pedir(c.metodo, c.ruta, "evil.example.com", "", c.cuerpo); got != http.StatusMisdirectedRequest {
			t.Errorf("%s %s: un Host ajeno debe ser rechazado por proteger, fue %d", c.metodo, c.ruta, got)
		}
		if c.metodo == "GET" {
			continue
		}
		if got := pedir(c.metodo, c.ruta, addr, "http://evil.example.com", c.cuerpo); got != http.StatusForbidden {
			t.Errorf("%s %s: un Origin ajeno debe ser rechazado, fue %d", c.metodo, c.ruta, got)
		}
		if got := pedir(c.metodo, c.ruta, addr, "http://localhost:5173", c.cuerpo); got != http.StatusForbidden {
			t.Errorf("%s %s: otra app local no es un origen propio, fue %d", c.metodo, c.ruta, got)
		}
		// Lo rechazado no tuvo efecto: ni la escritura se activó ni se registró nada.
		if st, err := de.Estado("per", "PER-001"); err != nil || st.Escritura || len(st.Conexiones) != 0 {
			t.Fatalf("%s %s: lo rechazado tuvo efecto: %v %+v", c.metodo, c.ruta, err, st)
		}
		if got := pedir(c.metodo, c.ruta, addr, "http://amnesia.localhost:9810", c.cuerpo); got == http.StatusForbidden || got == http.StatusMisdirectedRequest {
			t.Errorf("%s %s: el origen propio llega al handler, fue %d", c.metodo, c.ruta, got)
		}
		de.ActivarEscritura("per", "PER-001", false) // deja el entorno como estaba para el caso siguiente
	}
}

// Las copias de datos, montadas como en serve: detrás de proteger (Host local o
// permitido y, en lo que escribe, Origin propio). Nada de esto abre excepción.
func TestSnapshotsDetrasDeProteger(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	h, err := hub.Abrir(ctx, hub.NewMemStore())
	if err != nil {
		t.Fatal(err)
	}
	svc := app.NuevoServicio(h)
	yo := domain.Autor{Tipo: domain.AutorPersona, ID: "olga"}
	if _, err := svc.NuevoTablero(ctx, "per", "PER", "Personal", []string{"olga"}, yo); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CrearTarjeta(ctx, "per", yo, app.NuevaTarjeta{Titulo: "una"}); err != nil {
		t.Fatal(err)
	}
	tr := &app.Trabajo{Svc: svc, Sesiones: agente.NuevoRegistro(), URLDaemon: "http://127.0.0.1:9810"}
	tr.Terminales = pty.NuevoGestor(tr.AlCerrarTerminal)
	tr.UsarWorkspaces(nil)
	defer tr.Terminales.TerminarTodas(0)
	rc := &agente.Receptor{Registro: tr.Sesiones, Contextos: app.Contextos{Svc: svc}, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	sn := &app.SnapshotsEntorno{Trabajo: tr, Snapshots: &snapshots.Gestor{}}

	cfg := config.PorDefecto()
	cfg.Escuchar = "127.0.0.1:0"
	listo := make(chan string, 1)
	hecho := make(chan error, 1)
	go func() {
		hecho <- daemon.Ejecutar(ctx, cfg, config.Rutas(t.TempDir()), daemon.Opciones{
			Registradores: []daemon.Registrador{func(mux *http.ServeMux) {
				registrarRutas(mux, depsRutas{Svc: svc, Hub: h, Persona: "olga", Host: "h", Trabajo: tr, Snapshots: sn, Receptor: rc, Sesiones: tr.Sesiones,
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
	pedir := func(metodo, ruta, host, origen, cuerpo string) int {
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
		res.Body.Close()
		return res.StatusCode
	}
	base := "/api/tarjetas/per/PER-001/entorno/snapshots"
	for _, c := range []struct{ metodo, ruta, cuerpo string }{
		{"GET", base, ""},
		{"POST", base, `{"tipo":"carpeta","ruta":"data"}`},
		{"GET", base + "/abc", ""},
		{"POST", base + "/abc/restaurar", ""},
		{"DELETE", base + "/abc", ""},
	} {
		if got := pedir(c.metodo, c.ruta, "evil.example.com", "", c.cuerpo); got != http.StatusMisdirectedRequest {
			t.Errorf("%s %s: un Host ajeno debe ser rechazado por proteger, fue %d", c.metodo, c.ruta, got)
		}
		if c.metodo == "GET" {
			continue
		}
		if got := pedir(c.metodo, c.ruta, addr, "http://evil.example.com", c.cuerpo); got != http.StatusForbidden {
			t.Errorf("%s %s: un Origin ajeno debe ser rechazado, fue %d", c.metodo, c.ruta, got)
		}
		if got := pedir(c.metodo, c.ruta, addr, "http://localhost:5173", c.cuerpo); got != http.StatusForbidden {
			t.Errorf("%s %s: otra app local no es un origen propio, fue %d", c.metodo, c.ruta, got)
		}
		if got := pedir(c.metodo, c.ruta, addr, "http://amnesia.localhost:9810", c.cuerpo); got == http.StatusForbidden || got == http.StatusMisdirectedRequest {
			t.Errorf("%s %s: el origen propio llega al handler, fue %d", c.metodo, c.ruta, got)
		}
	}
}

// La herramienta de errores y los secretos del entorno, montados como en serve: detrás de proteger (Host local o
// permitido y, en lo que escribe, Origin propio). Nada de esto abre excepción.
func TestErroresDetrasDeProteger(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	h, err := hub.Abrir(ctx, hub.NewMemStore())
	if err != nil {
		t.Fatal(err)
	}
	svc := app.NuevoServicio(h)
	yo := domain.Autor{Tipo: domain.AutorPersona, ID: "olga"}
	if _, err := svc.NuevoTablero(ctx, "per", "PER", "Personal", []string{"olga"}, yo); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CrearTarjeta(ctx, "per", yo, app.NuevaTarjeta{Titulo: "una"}); err != nil {
		t.Fatal(err)
	}
	tr := &app.Trabajo{Svc: svc, Sesiones: agente.NuevoRegistro(), URLDaemon: "http://127.0.0.1:9810"}
	tr.Terminales = pty.NuevoGestor(tr.AlCerrarTerminal)
	tr.UsarWorkspaces(nil)
	defer tr.Terminales.TerminarTodas(0)
	rc := &agente.Receptor{Registro: tr.Sesiones, Contextos: app.Contextos{Svc: svc}, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	er := &app.ErroresEntorno{Trabajo: tr}

	cfg := config.PorDefecto()
	cfg.Escuchar = "127.0.0.1:0"
	listo := make(chan string, 1)
	hecho := make(chan error, 1)
	go func() {
		hecho <- daemon.Ejecutar(ctx, cfg, config.Rutas(t.TempDir()), daemon.Opciones{
			Registradores: []daemon.Registrador{func(mux *http.ServeMux) {
				registrarRutas(mux, depsRutas{Svc: svc, Hub: h, Persona: "olga", Host: "h", Trabajo: tr, Errores: er, Secretos: &app.SecretosEntorno{Trabajo: tr}, Red: &app.RedEntorno{Trabajo: tr, Gestor: &lan.Gestor{}, Permitida: true}, Receptor: rc, Sesiones: tr.Sesiones,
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
	pedir := func(metodo, ruta, host, origen, cuerpo string) int {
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
		res.Body.Close()
		return res.StatusCode
	}
	base := "/api/tarjetas/per/PER-001/entorno/errores"
	for _, c := range []struct{ metodo, ruta, cuerpo string }{
		{"GET", base, ""},
		{"POST", base, ""},
		{"DELETE", base, ""},
		// Los secretos del entorno (E3.2): mismas reglas, y compartir o importar escriben.
		{"GET", "/api/tarjetas/per/PER-001/entorno/secretos", ""},
		{"POST", "/api/tarjetas/per/PER-001/entorno/secretos/compartir", ""},
		{"POST", "/api/tarjetas/per/PER-001/entorno/secretos/importar", `{"enlace":"https://x/s/a#b"}`},
		// Exponer en la red local (E3.4): mismas reglas; POST y DELETE escriben y el QR lleva el token.
		{"GET", "/api/tarjetas/per/PER-001/entorno/red", ""},
		{"POST", "/api/tarjetas/per/PER-001/entorno/red", ""},
		{"DELETE", "/api/tarjetas/per/PER-001/entorno/red", ""},
		{"GET", "/api/tarjetas/per/PER-001/entorno/red/qr.png", ""},
	} {
		if got := pedir(c.metodo, c.ruta, "evil.example.com", "", c.cuerpo); got != http.StatusMisdirectedRequest {
			t.Errorf("%s %s: un Host ajeno debe ser rechazado por proteger, fue %d", c.metodo, c.ruta, got)
		}
		if c.metodo == "GET" {
			continue
		}
		if got := pedir(c.metodo, c.ruta, addr, "http://evil.example.com", c.cuerpo); got != http.StatusForbidden {
			t.Errorf("%s %s: un Origin ajeno debe ser rechazado, fue %d", c.metodo, c.ruta, got)
		}
		if got := pedir(c.metodo, c.ruta, addr, "http://localhost:5173", c.cuerpo); got != http.StatusForbidden {
			t.Errorf("%s %s: otra app local no es un origen propio, fue %d", c.metodo, c.ruta, got)
		}
		if got := pedir(c.metodo, c.ruta, addr, "http://amnesia.localhost:9810", c.cuerpo); got == http.StatusForbidden || got == http.StatusMisdirectedRequest {
			t.Errorf("%s %s: el origen propio llega al handler, fue %d", c.metodo, c.ruta, got)
		}
	}
}

// La comparación contra la base cuelga del mux que el daemon sirve detrás de
// proteger: un Host ajeno no la alcanza (DNS rebinding) y lo que levanta, apaga o
// pide exige un Origin propio. Con Origin propio (o sin Origin: CLI, MCP) llega
// al handler.
func TestCompararDetrasDeProteger(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	h, err := hub.Abrir(ctx, hub.NewMemStore())
	if err != nil {
		t.Fatal(err)
	}
	svc := app.NuevoServicio(h)
	yo := domain.Autor{Tipo: domain.AutorPersona, ID: "olga"}
	if _, err := svc.NuevoTablero(ctx, "per", "PER", "Personal", []string{"olga"}, yo); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CrearTarjeta(ctx, "per", yo, app.NuevaTarjeta{Titulo: "una"}); err != nil {
		t.Fatal(err)
	}
	tr := &app.Trabajo{Svc: svc, Sesiones: agente.NuevoRegistro()}
	tr.Terminales = pty.NuevoGestor(tr.AlCerrarTerminal)
	tr.UsarWorkspaces([]workspace.Workspace{{Nombre: "personal", Host: "h", Raiz: t.TempDir(), Tablero: workspace.Tablero{ID: "per", Prefijo: "PER"}}})
	tr.Entornos = &app.Entornos{Trabajo: tr}
	defer tr.Terminales.TerminarTodas(0)
	rc := &agente.Receptor{Registro: tr.Sesiones, Contextos: app.Contextos{Svc: svc}, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}

	cfg := config.PorDefecto()
	cfg.Escuchar = "127.0.0.1:0"
	listo := make(chan string, 1)
	hecho := make(chan error, 1)
	go func() {
		hecho <- daemon.Ejecutar(ctx, cfg, config.Rutas(t.TempDir()), daemon.Opciones{
			Registradores: []daemon.Registrador{func(mux *http.ServeMux) {
				registrarRutas(mux, depsRutas{Svc: svc, Hub: h, Persona: "olga", Host: "h", Trabajo: tr, Receptor: rc, Sesiones: tr.Sesiones,
					Tableros: func() []string { return []string{"per"} }, Dist: fstest.MapFS{"dist/index.html": {Data: []byte("ui")}}})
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

	pedir := func(metodo, ruta, cuerpo, host, origen string) int {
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
		res.Body.Close()
		return res.StatusCode
	}
	for _, r := range []struct {
		metodo, ruta, cuerpo string
		escribe              bool
		quiero               int
	}{
		{"GET", "/api/tarjetas/per/PER-001/entorno/base", "", false, http.StatusOK},
		{"POST", "/api/tarjetas/per/PER-001/entorno/base/up", "", true, http.StatusServiceUnavailable}, // sin git en este daemon
		{"POST", "/api/tarjetas/per/PER-001/entorno/base/down", "", true, http.StatusOK},
		{"POST", "/api/tarjetas/per/PER-001/entorno/base/destroy", "", true, http.StatusOK},
		{"POST", "/api/tarjetas/per/PER-001/entorno/comparar", `{"ruta":"/x"}`, true, http.StatusConflict}, // el entorno de la tarjeta no está arriba
		{"POST", "/api/tableros/per/tarjetas/PER-001/entorno/comparar", `{"ruta":"/x"}`, true, http.StatusConflict},
	} {
		if c := pedir(r.metodo, r.ruta, r.cuerpo, "evil.example.com", ""); c != http.StatusMisdirectedRequest {
			t.Errorf("%s %s con Host ajeno = %d, quiero 421", r.metodo, r.ruta, c)
		}
		if c := pedir(r.metodo, r.ruta, r.cuerpo, "", ""); c != r.quiero {
			t.Errorf("%s %s sin Origin debe llegar al handler: %d, quiero %d", r.metodo, r.ruta, c, r.quiero)
		}
		if !r.escribe {
			continue
		}
		if c := pedir(r.metodo, r.ruta, r.cuerpo, "", "https://evil.example.com"); c != http.StatusForbidden {
			t.Errorf("%s %s con Origen ajeno = %d, quiero 403", r.metodo, r.ruta, c)
		}
		if c := pedir(r.metodo, r.ruta, r.cuerpo, "", "http://amnesia.localhost"); c != r.quiero {
			t.Errorf("%s %s con el Origin propio debe llegar al handler: %d, quiero %d", r.metodo, r.ruta, c, r.quiero)
		}
	}
}
