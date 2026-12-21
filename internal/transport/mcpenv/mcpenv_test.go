package mcpenv

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"

	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/entorno/manifiesto"
	"github.com/antoniojosev/amnesia/internal/entorno/readiness"
)

// El criterio del hito: el agente, solo con llamadas MCP, levanta el entorno,
// le pide cosas a la app, lee sus logs, consulta sus errores y lo apaga, contra
// un proceso y un proxy de verdad.
func TestElAgenteLevantaPideLeeLogsConsultaErroresYApaga(t *testing.T) {
	m := montarMundo(t)
	m.manifiestoApp()
	a := m.agente("s1")

	tools, err := a.c.ListTools(context.Background(), mcp.ListToolsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	nombres := map[string]bool{}
	for _, tl := range tools.Tools {
		nombres[tl.Name] = true
	}
	for _, quiere := range []string{"env_up", "env_status", "env_url", "env_logs", "env_request", "env_compare", "env_sql", "env_snapshot", "env_restore", "env_errors", "env_tests", "env_action", "env_down"} {
		if !nombres[quiere] {
			t.Errorf("falta la herramienta %s: %v", quiere, nombres)
		}
	}
	if len(tools.Tools) != 13 {
		t.Errorf("herramientas: %d", len(tools.Tools))
	}

	// Antes de levantar, el entorno está vacío y la herramienta dice cómo seguir.
	if txt := a.ok("env_status", nil); !strings.Contains(txt, "vacio") || !strings.Contains(txt, "env_up") {
		t.Fatalf("env_status antes de levantar: %q", txt)
	}
	a.falla("env_url", nil, "no tiene una app con dirección")

	// Levantar: espera a que /health responda.
	txt := a.ok("env_up", nil)
	if !strings.Contains(txt, "Entorno per-001 (repo api): listo") || !strings.Contains(txt, "URL: http://per-001.localhost:") {
		t.Fatalf("env_up: %q", txt)
	}
	if txt := a.ok("env_url", nil); !strings.Contains(txt, "Estado: listo") || !strings.Contains(txt, "App directa: http://localhost:") {
		t.Fatalf("env_url: %q", txt)
	}

	// Pedir cosas a la app, por el proxy.
	txt = a.ok("env_request", map[string]any{"ruta": "/items"})
	if !strings.Contains(txt, "HTTP 200") || !strings.Contains(txt, `[{"id":1,"nombre":"taza"}]`) || !strings.Contains(txt, "Content-Type: application/json") {
		t.Fatalf("GET /items: %q", txt)
	}
	txt = a.ok("env_request", map[string]any{"ruta": "/boom"})
	if !strings.Contains(txt, "HTTP 500") {
		t.Fatalf("GET /boom: %q", txt)
	}

	// Logs: lo que la app imprimió, por nivel, desde una línea y buscando.
	var errLogs string
	espera(t, "el error de /boom en los logs", func() bool {
		errLogs = a.ok("env_logs", map[string]any{"nivel": "error"})
		return strings.Contains(errLogs, "ERROR: fallo al leer items: tabla inexistente")
	})
	if strings.Contains(errLogs, "GET /items") {
		t.Errorf("nivel=error no debe traer líneas normales: %q", errLogs)
	}
	todo := a.ok("env_logs", nil)
	if !strings.Contains(todo, "servidor escuchando") || !strings.Contains(todo, "GET /items") || !strings.Contains(todo, "[error]") {
		t.Fatalf("env_logs: %q", todo)
	}
	if txt := a.ok("env_logs", map[string]any{"buscar": "get /items"}); !strings.Contains(txt, "1 coincidencias") || !strings.Contains(txt, "GET /items") {
		t.Fatalf("env_logs buscar: %q", txt)
	}
	if txt := a.ok("env_logs", map[string]any{"buscar": "no-aparece-jamas"}); !strings.Contains(txt, "Sin coincidencias") {
		t.Fatalf("env_logs buscar sin resultado: %q", txt)
	}
	a.falla("env_logs", map[string]any{"nivel": "grave"}, "inválida")

	// «desde» deja solo lo nuevo.
	ultimo := ultimaLinea(t, todo)
	a.ok("env_request", map[string]any{"ruta": "/items"})
	var nuevo string
	espera(t, "la línea nueva", func() bool {
		nuevo = a.ok("env_logs", map[string]any{"desde": ultimo})
		return strings.Contains(nuevo, "GET /items")
	})
	if strings.Contains(nuevo, "servidor escuchando") {
		t.Errorf("desde repite líneas viejas: %q", nuevo)
	}

	// Errores: el proveedor ve lo que /boom dejó.
	txt = a.ok("env_errors", nil)
	for _, quiere := range []string{"Herramienta de errores: comando", "Errores sin resolver: 1", "tabla inexistente", "Panel: http://127.0.0.1:1/p/1"} {
		if !strings.Contains(txt, quiere) {
			t.Errorf("env_errors sin %q: %q", quiere, txt)
		}
	}
	if strings.Contains(txt, "clave@") {
		t.Errorf("env_errors no debe mostrar el DSN: %q", txt)
	}

	// Estado con el entorno arriba, y apagar.
	if txt := a.ok("env_status", nil); !strings.Contains(txt, ": listo") || !strings.Contains(txt, "Lanzado por amnesia: per-001 [proceso]") {
		t.Fatalf("env_status arriba: %q", txt)
	}
	txt = a.ok("env_down", nil)
	if !strings.Contains(txt, "Entorno apagado") || !strings.Contains(txt, "apagado") {
		t.Fatalf("env_down: %q", txt)
	}
	espera(t, "el entorno apagado", func() bool {
		en, err := m.tr.EntornoTarjeta(context.Background(), "per", "PER-001")
		return err == nil && en.Estado == domain.EntornoApagado && len(en.Lanzados) == 0
	})
	// Apagado, ya no hay a quién pedir.
	if txt, esErr := a.llamar("env_request", map[string]any{"ruta": "/items"}); !esErr && strings.Contains(txt, "HTTP 200") {
		t.Fatalf("la app sigue respondiendo tras env_down: %q", txt)
	}
	// Apagar de nuevo no falla.
	a.ok("env_down", nil)
}

func ultimaLinea(t *testing.T, texto string) float64 {
	t.Helper()
	const pista = "(última línea: "
	i := strings.LastIndex(texto, pista)
	if i < 0 {
		t.Fatalf("sin la última línea: %q", texto)
	}
	var n float64
	rest := texto[i+len(pista):]
	for _, c := range rest {
		if c < '0' || c > '9' {
			break
		}
		n = n*10 + float64(c-'0')
	}
	return n
}

func TestEnvRequestMetodosCuerposYCabeceras(t *testing.T) {
	m := montarMundo(t)
	m.manifiestoApp()
	a := m.agente("s1")
	a.ok("env_up", nil)

	// Un cuerpo JSON sin Content-Type se envía como JSON; las cabeceras propias llegan.
	txt := a.ok("env_request", map[string]any{
		"metodo": "post", "ruta": "/echo", "cuerpo": `{"a":1}`,
		"cabeceras": map[string]any{"Authorization": "Bearer abc"},
	})
	for _, quiere := range []string{"HTTP 200", `{"a":1}`, "X-Content-Type-Visto: application/json", "X-Auth-Visto: Bearer abc"} {
		if !strings.Contains(txt, quiere) {
			t.Errorf("POST /echo sin %q: %q", quiere, txt)
		}
	}
	// Con Content-Type propio manda el del agente.
	txt = a.ok("env_request", map[string]any{
		"metodo": "PUT", "ruta": "/echo", "cuerpo": `{"a":1}`, "cabeceras": map[string]any{"content-type": "text/plain"},
	})
	if !strings.Contains(txt, "X-Content-Type-Visto: text/plain") {
		t.Errorf("PUT con Content-Type propio: %q", txt)
	}
	// Una redirección se devuelve tal cual.
	txt = a.ok("env_request", map[string]any{"ruta": "/redir"})
	if !strings.Contains(txt, "HTTP 302") || !strings.Contains(txt, "Location: /items") {
		t.Errorf("redirección: %q", txt)
	}
	// Un cuerpo binario no se vuelca.
	if txt := a.ok("env_request", map[string]any{"ruta": "/binario"}); !strings.Contains(txt, "cuerpo binario, 4 bytes") {
		t.Errorf("binario: %q", txt)
	}
	// HEAD no trae cuerpo.
	if txt := a.ok("env_request", map[string]any{"metodo": "HEAD", "ruta": "/items"}); !strings.Contains(txt, "HTTP 200") || !strings.Contains(txt, "(sin cuerpo)") {
		t.Errorf("HEAD: %q", txt)
	}
	// Una ruta que la app no tiene es su 404, no un error de la herramienta.
	if txt := a.ok("env_request", map[string]any{"ruta": "/no-existe"}); !strings.Contains(txt, "HTTP 404") {
		t.Errorf("404: %q", txt)
	}
}

// env_request solo llega a la app de la propia tarjeta: nada de lo que el agente
// pase elige el destino.
func TestEnvRequestRechazaLoQueNoEsUnaRutaDeLaApp(t *testing.T) {
	m := montarMundo(t)
	m.manifiestoApp()
	a := m.agente("s1")
	a.ok("env_up", nil)

	for _, ruta := range []string{
		"http://127.0.0.1:9/x", "//otro-host/x", "items", "", "/con espacio", "/a\r\nHost: x", "\\\\host\\x", "ftp://x/y",
	} {
		a.falla("env_request", map[string]any{"ruta": ruta}, "")
	}
	a.falla("env_request", map[string]any{"ruta": "/items", "metodo": "CONNECT"}, "no admitido")
	a.falla("env_request", map[string]any{"ruta": "/items", "metodo": "TRACE"}, "no admitido")
	// El Host lo pone el transporte: no se puede redirigir a otro entorno ni a otro host.
	a.falla("env_request", map[string]any{"ruta": "/items", "cabeceras": map[string]any{"Host": "per-002.localhost"}}, "transporte")
	a.falla("env_request", map[string]any{"ruta": "/items", "cabeceras": map[string]any{"Content-Length": "5"}}, "transporte")
	a.falla("env_request", map[string]any{"ruta": "/items", "cabeceras": map[string]any{"X Mala": "1"}}, "no válido")
	a.falla("env_request", map[string]any{"ruta": "/items", "cabeceras": map[string]any{"X-Ok": "a\r\nX-Inyectada: 1"}}, "no válido")
	a.falla("env_request", map[string]any{"ruta": "/items", "cabeceras": map[string]any{"X-Num": 5}}, "debe ser texto")
	a.falla("env_request", map[string]any{"ruta": "/items", "cabeceras": "x"}, "objeto")
	a.falla("env_request", map[string]any{"ruta": "/echo", "metodo": "POST", "cuerpo": strings.Repeat("x", app.MaxCuerpoSolicitud+1)}, "pasa de")
}

// Sin el entorno en marcha, pedir a la app falla con el mensaje del proxy, sin tocar otra cosa.
func TestEnvRequestSinEntornoEnMarcha(t *testing.T) {
	m := montarMundo(t)
	m.manifiestoApp()
	a := m.agente("s1")
	txt, esErr := a.llamar("env_request", map[string]any{"ruta": "/items"})
	if esErr {
		t.Fatalf("un 404 del proxy es una respuesta, no un error: %q", txt)
	}
	if !strings.Contains(txt, "HTTP 404") {
		t.Fatalf("sin entorno: %q", txt)
	}
}

func TestEnvUpSinManifiestoOSinWorktreeExplicaPorQue(t *testing.T) {
	m := montarMundo(t)
	a := m.agente("s1")
	// Sin manifiesto: nivel 0.
	a.falla("env_up", nil, "no hay nada que arrancar")
	// Tarjeta sin worktree en este host.
	b := m.agente("sin-wt")
	b.falla("env_up", nil, "trabájala primero")
	// Un repo que la tarjeta no tiene.
	a.falla("env_up", map[string]any{"repo": "web"}, "no tiene worktree del repo")
}

func TestEnvAccionSoloLasDelManifiesto(t *testing.T) {
	m := montarMundo(t)
	m.manifiestoApp()
	a := m.agente("s1")
	// Sin el entorno en marcha, no hay acción posible.
	a.falla("env_action", map[string]any{"nombre": "sembrar"}, "")
	a.falla("env_action", nil, "nombre")
	a.ok("env_up", nil)
	// Un nivel proceso no declara acciones: ninguna se ejecuta, y el nombre nunca es un comando.
	a.falla("env_action", map[string]any{"nombre": "rm -rf /"}, "")
}

func TestEnvAccionEjecutaUnaAccionDeUnaReceta(t *testing.T) {
	m := montarMundo(t)
	m.escribir("receta.sh", `#!/bin/sh
D="$AMNESIA_WORKTREE/.estado"
mkdir -p "$D"
case "$1" in
  up) touch "$D/arriba"; echo up;;
  down) rm -f "$D/arriba"; echo down;;
  status) if [ -f "$D/arriba" ]; then echo listo; exit 0; fi; echo "apagado: nada"; exit 3;;
  logs) echo "log";;
  sembrar) echo sembrado > "$AMNESIA_WORKTREE/sembrado.txt";;
  *) exit 64;;
esac
`)
	if err := os.Chmod(filepath.Join(m.wt, "receta.sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := m.manifs.Guardar("personal", "api", manifiesto.Manifiesto{
		Nivel: manifiesto.NivelReceta, Receta: "receta.sh", Acciones: map[string]string{"sembrar": "sembrar"},
	}); err != nil {
		t.Fatal(err)
	}
	// El puerto de la receta «responde» sin red: esta prueba trata de las acciones.
	m.ents.Sondas = &readiness.Sondas{
		Puerto: func(context.Context, int) bool { return true },
		Salud:  func(context.Context, int, string) bool { return true },
	}
	a := m.agente("s1")
	txt := a.ok("env_up", nil)
	if !strings.Contains(txt, "Acciones (env_action): sembrar") {
		t.Fatalf("env_up debe listar las acciones: %q", txt)
	}
	if txt := a.ok("env_action", map[string]any{"nombre": "sembrar"}); !strings.Contains(txt, "Acción sembrar hecha") {
		t.Fatalf("env_action: %q", txt)
	}
	if got := strings.TrimSpace(m.leer("sembrado.txt")); got != "sembrado" {
		t.Fatalf("la acción no corrió: %q", got)
	}
	a.falla("env_action", map[string]any{"nombre": "borrar-todo"}, "")
	a.ok("env_down", nil)
}

func TestEnvTestsDevuelveElResumen(t *testing.T) {
	m := montarMundo(t)
	m.manifiestoApp()
	a := m.agente("s1")
	txt := a.ok("env_tests", nil)
	for _, quiere := range []string{"tests: 42 ok, 1 falló", "Estado: fallo", `miembro "tests"`} {
		if !strings.Contains(txt, quiere) {
			t.Errorf("env_tests sin %q: %q", quiere, txt)
		}
	}
	tj, err := m.tr.Svc.Tarjeta("per", "PER-001")
	if err != nil {
		t.Fatal(err)
	}
	var enBitacora bool
	for _, e := range tj.Bitacora {
		enBitacora = enBitacora || strings.HasPrefix(e.Texto, "tests: 42 ok, 1 falló")
	}
	if !enBitacora {
		t.Errorf("el resultado debe quedar en la bitácora: %+v", tj.Bitacora)
	}
	// La salida completa se lee con env_logs.
	if txt := a.ok("env_logs", map[string]any{"miembro": "tests"}); !strings.Contains(txt, "1 failed, 42 passed") {
		t.Errorf("env_logs de tests: %q", txt)
	}
}

func TestEnvSQLEsDeSoloLecturaYElegibleSinAmbiguedad(t *testing.T) {
	m := montarMundo(t)
	m.sqlite("data/app.db", `CREATE TABLE pedidos (id INTEGER PRIMARY KEY, producto TEXT)`, `INSERT INTO pedidos (producto) VALUES ('taza'), ('plato')`)
	a := m.agente("s1")

	// Sin bases registradas, lo dice y no se puede registrar desde aquí.
	a.falla("env_sql", map[string]any{"sentencia": "SELECT 1"}, "no tiene bases registradas")

	ctx := context.Background()
	if _, err := m.datos.Registrar(ctx, "per", "PER-001", "app", app.PeticionConexion{Driver: "sqlite", Ruta: "data/app.db"}); err != nil {
		t.Fatal(err)
	}
	txt := a.ok("env_sql", map[string]any{"sentencia": "SELECT id, producto FROM pedidos ORDER BY id"})
	for _, quiere := range []string{"app (solo lectura) · 2 filas", "id | producto", "1 | taza", "2 | plato"} {
		if !strings.Contains(txt, quiere) {
			t.Errorf("env_sql sin %q: %q", quiere, txt)
		}
	}
	if txt := a.ok("env_sql", map[string]any{"sentencia": "SELECT producto FROM pedidos", "conexion": "app", "limite": 1}); !strings.Contains(txt, "1 filas") || !strings.Contains(txt, "hay más filas") {
		t.Errorf("limite: %q", txt)
	}

	// La escritura falla en la base, no solo en amnesia, y no cambia nada.
	for _, w := range []string{
		"INSERT INTO pedidos (producto) VALUES ('x')", "UPDATE pedidos SET producto = 'x'", "DELETE FROM pedidos",
		"DROP TABLE pedidos", "CREATE TABLE z (a)", "ATTACH DATABASE 'otra.db' AS o",
	} {
		a.falla("env_sql", map[string]any{"sentencia": w}, "")
	}
	if txt := a.ok("env_sql", map[string]any{"sentencia": "SELECT count(*) AS n FROM pedidos"}); !strings.Contains(txt, "2") {
		t.Errorf("las escrituras no debían cambiar nada: %q", txt)
	}
	// No hay herramienta para activar la escritura, ni la sentencia la activa.
	st, _ := m.datos.Estado("per", "PER-001")
	if st.Escritura {
		t.Errorf("la escritura no debe activarse desde el agente")
	}

	// Con varias conexiones hay que elegir.
	m.sqlite("data/otra.db", `CREATE TABLE t (a)`)
	if _, err := m.datos.Registrar(ctx, "per", "PER-001", "otra", app.PeticionConexion{Driver: "sqlite", Ruta: "data/otra.db"}); err != nil {
		t.Fatal(err)
	}
	a.falla("env_sql", map[string]any{"sentencia": "SELECT 1"}, "hay varias conexiones (app, otra)")
	a.ok("env_sql", map[string]any{"sentencia": "SELECT count(*) FROM t", "conexion": "otra"})
	a.falla("env_sql", map[string]any{"sentencia": "SELECT 1", "conexion": "no-existe"}, "")
	a.falla("env_sql", map[string]any{"sentencia": "   ", "conexion": "app"}, "")
	a.falla("env_sql", nil, "sentencia")
}

// Guardar, romper, volver, repetir: lo que el agente hace para probar con datos de partida.
func TestEnvSnapshotYRestoreGuardanRompenYVuelven(t *testing.T) {
	m := montarMundo(t)
	m.escribir("data/files/a.txt", "original")
	m.sqlite("data/app.db", `CREATE TABLE t (id INTEGER PRIMARY KEY, v TEXT)`, `INSERT INTO t (v) VALUES ('a'), ('b'), ('c')`)
	if _, err := m.datos.Registrar(context.Background(), "per", "PER-001", "app", app.PeticionConexion{Driver: "sqlite", Ruta: "data/app.db"}); err != nil {
		t.Fatal(err)
	}
	a := m.agente("s1")

	// Sin argumentos lista: nada guardado, y qué se puede copiar.
	txt := a.ok("env_snapshot", nil)
	if !strings.Contains(txt, "Copias guardadas: ninguna") || !strings.Contains(txt, "archivo data/app.db") || !strings.Contains(txt, "Uso: 0 de 3 copias") {
		t.Fatalf("env_snapshot lista: %q", txt)
	}

	txt = a.ok("env_snapshot", map[string]any{"ruta": "data", "nombre": "antes de romper"})
	if !strings.Contains(txt, "guardada (carpeta data") {
		t.Fatalf("env_snapshot guarda: %q", txt)
	}
	id := idDeCopia(t, a.ok("env_snapshot", nil))

	// Romper: archivo y base.
	m.escribir("data/files/a.txt", "roto")
	m.sqlite("data/app.db", `DELETE FROM t`)
	if txt := a.ok("env_sql", map[string]any{"sentencia": "SELECT count(*) FROM t"}); !strings.Contains(txt, "0") {
		t.Fatalf("la base debía quedar rota: %q", txt)
	}

	// Sin id lista; con id vuelve.
	if txt := a.ok("env_restore", nil); !strings.Contains(txt, "Indica el «id»") || !strings.Contains(txt, id) {
		t.Fatalf("env_restore sin id: %q", txt)
	}
	if txt := a.ok("env_restore", map[string]any{"id": id}); !strings.Contains(txt, "Restaurada la copia "+id) {
		t.Fatalf("env_restore: %q", txt)
	}
	if got := m.leer("data/files/a.txt"); got != "original" {
		t.Fatalf("el archivo no volvió: %q", got)
	}
	// La conexión del explorador se reabrió sobre lo restaurado.
	if txt := a.ok("env_sql", map[string]any{"sentencia": "SELECT count(*) FROM t"}); !strings.Contains(txt, "3") {
		t.Fatalf("la base no volvió: %q", txt)
	}
	// Repetir: se rompe y se vuelve otra vez desde la misma copia.
	m.escribir("data/files/a.txt", "roto otra vez")
	a.ok("env_restore", map[string]any{"id": id})
	if got := m.leer("data/files/a.txt"); got != "original" {
		t.Fatalf("la segunda vuelta falló: %q", got)
	}

	// Errores claros.
	a.falla("env_restore", map[string]any{"id": "no-existe"}, "mira los ids con env_snapshot")
	a.falla("env_snapshot", map[string]any{"ruta": "data", "volumen": "pgdata"}, "no los dos")
	a.falla("env_snapshot", map[string]any{"ruta": "../fuera"}, "")
	a.falla("env_snapshot", map[string]any{"ruta": ".git"}, "")
	a.falla("env_snapshot", map[string]any{"volumen": "pgdata"}, "")
}

func idDeCopia(t *testing.T, listado string) string {
	t.Helper()
	i := strings.Index(listado, "- ")
	if i < 0 {
		t.Fatalf("sin copias: %q", listado)
	}
	return strings.Fields(listado[i+2:])[0]
}

// Una sesión que amnesia no lanzó, o que no tiene tarjeta, no toca ningún entorno.
func TestSesionesSinTarjetaNoTocanNingunEntorno(t *testing.T) {
	m := montarMundo(t)
	m.manifiestoApp()
	for sesion, quiere := range map[string]string{
		"ajena":  "no la lanzó amnesia",
		"":       "no la lanzó amnesia",
		"suelta": "no tiene tarjeta",
	} {
		a := m.agente(sesion)
		for _, herr := range []string{"env_up", "env_status", "env_url", "env_logs", "env_errors", "env_tests", "env_down", "env_snapshot", "env_restore"} {
			a.falla(herr, nil, quiere)
		}
		a.falla("env_request", map[string]any{"ruta": "/items"}, quiere)
		a.falla("env_sql", map[string]any{"sentencia": "SELECT 1"}, quiere)
		a.falla("env_action", map[string]any{"nombre": "x"}, quiere)
	}
	en, err := m.tr.EntornoTarjeta(context.Background(), "per", "PER-001")
	if err != nil || en.Estado != domain.EntornoVacio {
		t.Fatalf("ninguna llamada ajena debía levantar nada: %+v %v", en, err)
	}
}

// Un daemon que no monta una pieza deja sin servicio solo esa herramienta.
func TestHerramientasSinSuPiezaDicenQueNoEstanDisponibles(t *testing.T) {
	m := montarMundo(t)
	m.srv.Close()
	m.deps.Logs, m.deps.Datos, m.deps.Snapshots, m.deps.Errores = nil, nil, nil, nil
	m.tr.Entornos = nil
	m.arrancarDaemon(nil)
	// El proxy no se monta en este daemon: arrancarDaemon con nil puertos no es útil, pero estas herramientas no lo usan.
	a := m.agente("s1")
	for _, herr := range []string{"env_up", "env_tests", "env_down", "env_logs", "env_errors", "env_snapshot", "env_restore"} {
		a.falla(herr, nil, "no está disponible en este daemon")
	}
	a.falla("env_action", map[string]any{"nombre": "x"}, "no está disponible en este daemon")
	a.falla("env_sql", map[string]any{"sentencia": "SELECT 1"}, "no está disponible en este daemon")
	// Lo que solo necesita Trabajo sigue funcionando.
	if txt := a.ok("env_status", nil); !strings.Contains(txt, "vacio") {
		t.Fatalf("env_status: %q", txt)
	}
}

func TestConfigSesionApuntaAlServidorDelEntornoConLaSesion(t *testing.T) {
	cfg := ConfigSesion("http://127.0.0.1:9810/", "sesion-1")
	srv := cfg["mcpServers"].(map[string]any)[Nombre].(map[string]any)
	if srv["type"] != "http" || srv["url"] != "http://127.0.0.1:9810/mcp-env" {
		t.Fatalf("%v", srv)
	}
	if h := srv["headers"].(map[string]string); h["X-Amnesia-Sesion"] != "sesion-1" {
		t.Fatalf("%v", h)
	}
	if Nombre != "amnesia-env" || Ruta != "/mcp-env" {
		t.Fatalf("nombre %q ruta %q", Nombre, Ruta)
	}
}

func TestRecortarCortaEnUnCaracterCompleto(t *testing.T) {
	s := strings.Repeat("ñ", 100)
	r := recortar(s, 11) // 11 bytes caen en medio de una «ñ» de 2 bytes
	if !strings.HasPrefix(r, strings.Repeat("ñ", 5)) || strings.Contains(strings.SplitN(r, "\n", 2)[0], "�") {
		t.Fatalf("%q", r)
	}
	if recortar("corto", 100) != "corto" {
		t.Fatal("lo corto no se toca")
	}
}
