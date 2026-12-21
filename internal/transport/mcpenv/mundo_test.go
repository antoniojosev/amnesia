package mcpenv

import (
	"bytes"
	"context"
	"database/sql"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mark3labs/mcp-go/client"
	"github.com/mark3labs/mcp-go/client/transport"
	"github.com/mark3labs/mcp-go/mcp"
	_ "modernc.org/sqlite"

	"github.com/antoniojosev/amnesia/internal/agente"
	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/entorno/datos"
	"github.com/antoniojosev/amnesia/internal/entorno/ejecutar"
	"github.com/antoniojosev/amnesia/internal/entorno/logs"
	"github.com/antoniojosev/amnesia/internal/entorno/manifiesto"
	"github.com/antoniojosev/amnesia/internal/entorno/nivel"
	puertosentorno "github.com/antoniojosev/amnesia/internal/entorno/puertos"
	"github.com/antoniojosev/amnesia/internal/entorno/snapshots"
	"github.com/antoniojosev/amnesia/internal/hub"
	"github.com/antoniojosev/amnesia/internal/integraciones"
	"github.com/antoniojosev/amnesia/internal/workspace"
)

// marcaApp es el argumento con el que el binario de pruebas se lanza a sí mismo
// como la app del entorno (ver TestAppDeEntorno).
const marcaApp = "app-de-entorno-amnesia"

// TestAppDeEntorno no es una prueba: es la app que los entornos de estas pruebas
// lanzan (el propio binario de pruebas con marcaApp). Escucha en PORT, escribe su
// actividad en stdout —que amnesia recoge como log del entorno— y, cuando algo
// falla, deja una marca en el worktree que el proveedor de errores de la prueba
// lee, como lo haría una herramienta de errores real. Sin marcaApp se salta.
func TestAppDeEntorno(t *testing.T) {
	if !slices.Contains(flag.Args(), marcaApp) {
		t.Skip("solo lo lanza el entorno de las pruebas")
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "ok") })
	mux.HandleFunc("/items", func(w http.ResponseWriter, r *http.Request) {
		fmt.Println("GET /items")
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `[{"id":1,"nombre":"taza"}]`)
	})
	mux.HandleFunc("/boom", func(w http.ResponseWriter, r *http.Request) {
		fmt.Println("ERROR: fallo al leer items: tabla inexistente")
		_ = os.WriteFile(filepath.Join(os.Getenv("AMNESIA_WORKTREE"), "boom.flag"), []byte("x"), 0o644)
		http.Error(w, "boom", http.StatusInternalServerError)
	})
	mux.HandleFunc("/echo", func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		fmt.Printf("%s /echo\n", r.Method)
		w.Header().Set("X-Content-Type-Visto", r.Header.Get("Content-Type"))
		w.Header().Set("X-Auth-Visto", r.Header.Get("Authorization"))
		w.Write(b)
	})
	// Sirve un archivo del worktree del entorno: así el contenido depende del código (de la rama).
	mux.HandleFunc("/archivo/", func(w http.ResponseWriter, r *http.Request) {
		nombre := filepath.Base(r.URL.Path)
		b, err := os.ReadFile(filepath.Join(os.Getenv("AMNESIA_WORKTREE"), nombre))
		if err != nil {
			http.NotFound(w, r)
			return
		}
		switch filepath.Ext(nombre) {
		case ".json":
			w.Header().Set("Content-Type", "application/json")
		case ".html":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
		}
		w.Write(b)
	})
	mux.HandleFunc("/redir", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/items", http.StatusFound) })
	mux.HandleFunc("/binario", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte{0xff, 0xfe, 0x00, 0x01}) })
	fmt.Println("servidor escuchando")
	_ = http.ListenAndServe("127.0.0.1:"+os.Getenv("PORT"), mux)
}

// proveedorErrores es un proveedor de errores por comando de verdad: el resumen
// tiene un error si la app dejó su marca en el worktree.
const proveedorErrores = `#!/bin/sh
cat > /dev/null
case "$1" in
  proyecto) echo '{"id":"p-1","dsn":"http://clave@127.0.0.1:1/1","panel":"http://127.0.0.1:1/p/1"}';;
  resumen)
    if [ -f "$AMNESIA_WORKTREE/boom.flag" ]; then
      echo '{"sin_resolver":1,"ultimos":[{"titulo":"tabla inexistente","veces":1,"ultima_vez":"2026-10-13T10:00:00Z","url":"http://127.0.0.1:1/p/1/i/1"}]}'
    else
      echo '{"sin_resolver":0,"ultimos":[]}'
    fi;;
  borrar) echo '{}';;
  *) exit 64;;
esac
`

// mundo es un daemon de prueba con lo que el agente toca: hub con una tarjeta con
// worktree, los entornos de verdad (procesos reales), el proxy, los logs, los
// errores, los datos y las copias, y el servidor MCP amnesia-env sobre HTTP.
type mundo struct {
	t         *testing.T
	srv       *httptest.Server // el daemon: proxy de entornos o, si no, el MCP
	tr        *app.Trabajo
	ents      *app.Entornos
	sesiones  *agente.Registro
	manifs    *manifiesto.Servicio
	datos     *app.DatosEntorno
	snapshots *app.SnapshotsEntorno
	ej        *ejecutar.Ejecutor
	wt        string // el worktree de la tarjeta
	deps      Deps
}

func montarMundo(t *testing.T) *mundo {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("las pruebas lanzan procesos con sh")
	}
	for _, p := range []string{"sh", "sleep"} {
		if _, err := exec.LookPath(p); err != nil {
			t.Skip("falta " + p)
		}
	}
	ctx := context.Background()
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
	if _, err := svc.CrearTarjeta(ctx, "per", yo, app.NuevaTarjeta{Titulo: "sin worktree"}); err != nil {
		t.Fatal(err)
	}
	raiz := t.TempDir()
	raizPrueba := filepath.Dir(raiz) // carpeta temporal de toda la prueba: ahí trabajan sus apps
	if err := os.MkdirAll(filepath.Join(raiz, "api"), 0o755); err != nil {
		t.Fatal(err)
	}
	wt := t.TempDir()
	if err := svc.Campo(ctx, "per", "PER-001", yo, "repos", []domain.RepoTrabajo{{Repo: "api", Rama: "x", Worktree: "mi-host:" + wt}}); err != nil {
		t.Fatal(err)
	}

	m := &mundo{t: t, wt: wt, sesiones: agente.NuevoRegistro()}
	m.tr = &app.Trabajo{Svc: svc}
	m.tr.UsarWorkspaces([]workspace.Workspace{{
		Nombre: "personal", Host: "mi-host", Raiz: raiz,
		Repos:   workspace.Repos{Gestionados: []string{"api"}},
		Tablero: workspace.Tablero{ID: "per", Prefijo: "PER"},
	}})
	puertos := puertosentorno.Nuevo(puertosentorno.Config{})
	m.tr.Puertos = puertos
	m.manifs = &manifiesto.Servicio{Dir: t.TempDir(), Repo: m.tr.CarpetaRepo}
	m.ej, err = ejecutar.Nuevo(ejecutar.Config{
		Dir: t.TempDir(), Gracia: 300 * time.Millisecond,
		Capacidades: &ejecutar.Capacidades{Motivo: "prueba sin systemd"},
	})
	if err != nil {
		t.Fatal(err)
	}
	m.ents = &app.Entornos{
		Trabajo: m.tr, Manifiestos: m.manifs, Proceso: nivel.NuevoProceso(m.ej), Receta: nivel.NuevaReceta(nil),
		Ejecutar: m.ej, Dir: t.TempDir(), PasoTests: 10 * time.Millisecond, Tope: 8 * time.Second,
	}
	m.tr.Entornos = m.ents

	// Errores: un proveedor por comando que lee lo que la app deja en el worktree.
	script := filepath.Join(t.TempDir(), "errores.sh")
	if err := os.WriteFile(script, []byte(proveedorErrores), 0o755); err != nil {
		t.Fatal(err)
	}
	errores := &app.ErroresEntorno{
		Trabajo: m.tr, Dir: t.TempDir(),
		Config: func(string) (integraciones.Config, error) {
			return integraciones.Config{Errores: integraciones.Origen{Comando: integraciones.Comando{script}}}, nil
		},
	}
	m.ents.Errores = errores
	m.tr.ErroresDe = errores.ErroresDe

	losLogs := &app.LogsEntorno{
		Trabajo: m.tr, Entornos: m.ents,
		Config: logs.Config{Sondeo: 10 * time.Millisecond, Reposo: -1, Reconexion: 10 * time.Millisecond},
	}
	t.Cleanup(losLogs.Cerrar)
	m.datos = &app.DatosEntorno{Trabajo: m.tr, Datos: &datos.Gestor{}}
	t.Cleanup(m.datos.Datos.Cerrar)
	m.snapshots = &app.SnapshotsEntorno{Trabajo: m.tr, Entornos: m.ents, Datos: m.datos, Snapshots: &snapshots.Gestor{Config: snapshots.Config{MaxPorEntorno: 3}}}
	m.ents.AlDestruir = func(tablero, tarjeta string) {
		losLogs.Olvidar(tablero, tarjeta)
		m.datos.Olvidar(tablero, tarjeta)
		m.snapshots.Olvidar(tablero, tarjeta)
		errores.Olvidar(tablero, tarjeta)
	}

	m.deps = Deps{
		Trabajo: m.tr, Logs: losLogs, Datos: m.datos, Snapshots: m.snapshots, Errores: errores,
		Sesiones: m.sesiones, Version: "test",
	}
	m.sesiones.Registrar(agente.Sesion{ID: "s1", Tablero: "per", Tarjeta: "PER-001", Workspace: "personal"})
	m.sesiones.Registrar(agente.Sesion{ID: "suelta", Workspace: "personal"})
	m.sesiones.Registrar(agente.Sesion{ID: "sin-wt", Tablero: "per", Tarjeta: "PER-002", Workspace: "personal"})

	m.arrancarDaemon(puertos)
	t.Cleanup(func() {
		m.srv.Close()
		// La base de «comparar contra la base» tiene su propio dueño (tarjeta + SufijoBase):
		// hay que pararla aparte o su app sobrevive a la prueba, porque los entornos
		// están hechos para sobrevivir al daemon y readoptarse.
		for _, tarjeta := range []string{"PER-001", "PER-001" + app.SufijoBase} {
			_ = m.ej.PararDueño(context.Background(), puertosentorno.Dueño("personal", tarjeta))
		}
		m.ents.Cerrar()
		sinAppsVivas(t, raizPrueba)
	})
	return m
}

// sinAppsVivas falla la prueba si queda viva alguna app de entorno lanzada por
// este mundo (cwd dentro de raiz) y la mata para no dejar huérfanos. Solo Linux:
// lee /proc.
func sinAppsVivas(t *testing.T, raiz string) {
	t.Helper()
	if runtime.GOOS != "linux" {
		return
	}
	var vivas []int
	for limite := time.Now().Add(5 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		vivas = appsVivas(raiz)
		if len(vivas) == 0 || time.Now().After(limite) {
			break
		}
	}
	if len(vivas) == 0 {
		return
	}
	t.Errorf("quedaron apps de entorno vivas tras la prueba: %v", vivas)
	for _, pid := range vivas {
		if p, err := os.FindProcess(pid); err == nil {
			_ = p.Kill()
		}
	}
}

// appsVivas devuelve los PID de los procesos con marcaApp en su línea de comandos
// cuya carpeta de trabajo está dentro de raiz.
func appsVivas(raiz string) []int {
	entradas, err := os.ReadDir("/proc")
	if err != nil {
		return nil
	}
	var pids []int
	for _, e := range entradas {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		cmd, err := os.ReadFile(filepath.Join("/proc", e.Name(), "cmdline"))
		if err != nil || !bytes.Contains(cmd, []byte(marcaApp)) {
			continue
		}
		cwd, err := os.Readlink(filepath.Join("/proc", e.Name(), "cwd"))
		if err != nil || !strings.HasPrefix(cwd, raiz+string(filepath.Separator)) {
			continue
		}
		pids = append(pids, pid)
	}
	return pids
}

// arrancarDaemon monta el servidor HTTP: el proxy de entornos por delante y el
// MCP en su ruta, como en el daemon. Las peticiones de env_request salen por aquí.
func (m *mundo) arrancarDaemon(puertos *puertosentorno.Propio) {
	m.t.Helper()
	proxy := &puertosentorno.Proxy{Destinos: []puertosentorno.Destinos{puertos}}
	mux := http.NewServeMux()
	mux.Handle(Ruta, Nuevo(m.deps))
	m.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if proxy.Atiende(r) {
			proxy.ServeHTTP(w, r)
			return
		}
		mux.ServeHTTP(w, r)
	}))
	m.tr.URLDaemon = m.srv.URL
}

// manifiestoApp declara una app de verdad: el binario de pruebas como servidor.
func (m *mundo) manifiestoApp() {
	m.t.Helper()
	exe, err := os.Executable()
	if err != nil {
		m.t.Fatal(err)
	}
	if strings.ContainsAny(exe, " '\"\\") {
		m.t.Skip("la ruta del binario de pruebas tiene caracteres que el manifiesto interpretaría")
	}
	mf := manifiesto.Manifiesto{
		Nivel:   manifiesto.NivelProceso,
		Comando: exe + " -test.run=^TestAppDeEntorno$ " + marcaApp,
		App:     &manifiesto.App{Listo: "/health"},
		Tests:   `sh -c 'echo "Tests:       1 failed, 42 passed, 43 total"; exit 1'`,
	}
	if _, err := m.manifs.Guardar("personal", "api", mf); err != nil {
		m.t.Fatal(err)
	}
}

// agente es un cliente MCP como el de una sesión de Claude: habla con el
// servidor por HTTP con la cabecera de su sesión.
type agenteMCP struct {
	t *testing.T
	c *client.Client
}

func (m *mundo) agente(sesion string) *agenteMCP {
	m.t.Helper()
	ctx := context.Background()
	c, err := client.NewStreamableHttpClient(m.srv.URL+Ruta, transport.WithHTTPHeaders(map[string]string{agente.CabeceraSesion: sesion}))
	if err != nil {
		m.t.Fatal(err)
	}
	if err := c.Start(ctx); err != nil {
		m.t.Fatal(err)
	}
	m.t.Cleanup(func() { c.Close() })
	req := mcp.InitializeRequest{}
	req.Params.ProtocolVersion = mcp.LATEST_PROTOCOL_VERSION
	req.Params.ClientInfo = mcp.Implementation{Name: "test", Version: "0"}
	if _, err := c.Initialize(ctx, req); err != nil {
		m.t.Fatal(err)
	}
	return &agenteMCP{t: m.t, c: c}
}

// llamar invoca una herramienta y devuelve su texto y si fue un error.
func (a *agenteMCP) llamar(nombre string, args map[string]any) (string, bool) {
	a.t.Helper()
	req := mcp.CallToolRequest{}
	req.Params.Name, req.Params.Arguments = nombre, args
	res, err := a.c.CallTool(context.Background(), req)
	if err != nil {
		a.t.Fatalf("%s: %v", nombre, err)
	}
	var b strings.Builder
	for _, x := range res.Content {
		if tc, ok := x.(mcp.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	return b.String(), res.IsError
}

// ok llama a la herramienta y exige que no sea un error.
func (a *agenteMCP) ok(nombre string, args map[string]any) string {
	a.t.Helper()
	txt, esErr := a.llamar(nombre, args)
	if esErr {
		a.t.Fatalf("%s %v: error: %s", nombre, args, txt)
	}
	return txt
}

// falla llama a la herramienta y exige que sea un error que contiene quiere.
func (a *agenteMCP) falla(nombre string, args map[string]any, quiere string) string {
	a.t.Helper()
	txt, esErr := a.llamar(nombre, args)
	if !esErr || !strings.Contains(txt, quiere) {
		a.t.Fatalf("%s %v: debía fallar con %q: error=%v %q", nombre, args, quiere, esErr, txt)
	}
	return txt
}

// espera repite f hasta que devuelve true o pasa el plazo.
func espera(t *testing.T, que string, f func() bool) {
	t.Helper()
	fin := time.Now().Add(10 * time.Second)
	for !f() {
		if time.Now().After(fin) {
			t.Fatalf("no ocurrió a tiempo: %s", que)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func (m *mundo) escribir(rel, contenido string) {
	m.t.Helper()
	ruta := filepath.Join(m.wt, rel)
	if err := os.MkdirAll(filepath.Dir(ruta), 0o755); err != nil {
		m.t.Fatal(err)
	}
	if err := os.WriteFile(ruta, []byte(contenido), 0o644); err != nil {
		m.t.Fatal(err)
	}
}

func (m *mundo) leer(rel string) string {
	m.t.Helper()
	b, err := os.ReadFile(filepath.Join(m.wt, rel))
	if err != nil {
		m.t.Fatal(err)
	}
	return string(b)
}

func (m *mundo) sqlite(rel string, qs ...string) {
	m.t.Helper()
	ruta := filepath.Join(m.wt, rel)
	if err := os.MkdirAll(filepath.Dir(ruta), 0o755); err != nil {
		m.t.Fatal(err)
	}
	db, err := sql.Open("sqlite", ruta)
	if err != nil {
		m.t.Fatal(err)
	}
	defer db.Close()
	for _, q := range qs {
		if _, err := db.Exec(q); err != nil {
			m.t.Fatalf("%s: %v", q, err)
		}
	}
}
