package entornoapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/antoniojosev/amnesia/internal/adapters/docker"
	"github.com/antoniojosev/amnesia/internal/adapters/docker/falso"
	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/entorno/datos"
	"github.com/antoniojosev/amnesia/internal/entorno/manifiesto"
	"github.com/antoniojosev/amnesia/internal/entorno/nivel"
	"github.com/antoniojosev/amnesia/internal/entorno/snapshots"
	_ "modernc.org/sqlite"
)

const rutaSnapshots = rutaEntorno + "/snapshots"

type mundoSnap struct {
	*mundo
	api2 *httptest.Server
	vol  *falso.Volumenes
	de   *app.DatosEntorno
	sn   *app.SnapshotsEntorno
}

// montarSnapshots agrega al mundo de prueba las copias de datos: volúmenes de
// Docker en memoria, el explorador de datos y las rutas.
func montarSnapshots(t *testing.T, m *mundo, cfg snapshots.Config) *mundoSnap {
	t.Helper()
	ms := &mundoSnap{mundo: m, vol: falso.NuevoVolumenes()}
	ms.de = &app.DatosEntorno{Trabajo: m.tr, Datos: &datos.Gestor{}}
	t.Cleanup(ms.de.Datos.Cerrar)
	ms.sn = &app.SnapshotsEntorno{Trabajo: m.tr, Entornos: m.ents, Datos: ms.de, Snapshots: &snapshots.Gestor{Docker: ms.vol, Config: cfg}}
	mux := m.mux()
	RegistrarSnapshots(mux, ms.sn)
	ms.api2 = httptest.NewServer(mux)
	t.Cleanup(ms.api2.Close)
	return ms
}

func (m *mundoSnap) pedir(metodo, ruta, cuerpo string, v any) (int, string) {
	m.t.Helper()
	req, err := http.NewRequest(metodo, m.api2.URL+ruta, strings.NewReader(cuerpo))
	if err != nil {
		m.t.Fatal(err)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		m.t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	if v != nil && res.StatusCode >= 200 && res.StatusCode < 300 {
		if err := json.Unmarshal(b, v); err != nil {
			m.t.Fatalf("%s %s: %v: %s", metodo, ruta, err, b)
		}
	}
	return res.StatusCode, string(b)
}

func (m *mundoSnap) estado() app.EstadoSnapshots {
	m.t.Helper()
	var st app.EstadoSnapshots
	if c, cuerpo := m.pedir("GET", rutaSnapshots, "", &st); c != 200 {
		m.t.Fatalf("GET snapshots: %d %s", c, cuerpo)
	}
	return st
}

func ejecutarSQL(t *testing.T, ruta string, qs ...string) {
	t.Helper()
	db, err := sql.Open("sqlite", ruta)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, q := range qs {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
}

func escribirArchivo(t *testing.T, ruta, c string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(ruta), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ruta, []byte(c), 0o644); err != nil {
		t.Fatal(err)
	}
}

func leerArchivo(t *testing.T, ruta string) string {
	t.Helper()
	b, err := os.ReadFile(ruta)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// Guardar, romper, volver, repetir por la API, con una carpeta real del worktree
// que lleva una base SQLite que el explorador de datos tiene abierta.
func TestSnapshotsCarpetaPorAPI(t *testing.T) {
	ctx := context.Background()
	m := montarSnapshots(t, montarMundo(t), snapshots.Config{MaxPorEntorno: 2})
	base := filepath.Join(m.wt, "data", "app.db")
	if err := os.MkdirAll(filepath.Dir(base), 0o755); err != nil {
		t.Fatal(err)
	}
	ejecutarSQL(t, base, `CREATE TABLE t (id INTEGER PRIMARY KEY, v TEXT)`, `INSERT INTO t (v) VALUES ('a'),('b'),('c')`)
	escribirArchivo(t, filepath.Join(m.wt, "data", "files", "a.txt"), "original")
	escribirArchivo(t, filepath.Join(m.wt, "codigo.go"), "package x")
	if _, err := m.de.Registrar(ctx, "per", "PER-001", "app", app.PeticionConexion{Driver: "sqlite", Ruta: "data/app.db"}); err != nil {
		t.Fatal(err)
	}
	filas := func() string {
		res, err := m.de.Consultar(ctx, "per", "PER-001", "app", "SELECT count(*) FROM t", datos.OpcionesConsulta{})
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(strings.Trim(toS(res.Filas[0][0]), `"`))
	}
	if filas() != "3" {
		t.Fatalf("filas iniciales: %s", filas())
	}

	// Estado inicial: sin copias, con la base SQLite como fuente y el tope a la vista.
	st := m.estado()
	if st.Snapshots == nil || len(st.Snapshots) != 0 || st.Uso.MaxCopias != 2 || st.Docker.Consultado {
		t.Fatalf("estado inicial: %+v", st)
	}
	var vista bool
	for _, f := range st.Fuentes {
		if f.Tipo == "archivo" && f.Nombre == "data/app.db" && f.Disponible {
			vista = true
		}
	}
	if !vista {
		t.Fatalf("la base SQLite del explorador es una fuente: %+v", st.Fuentes)
	}

	var sn domain.Snapshot
	c, cuerpo := m.pedir("POST", rutaSnapshots, `{"tipo":"carpeta","ruta":"data","nombre":"antes de romper"}`, &sn)
	if c != 201 || sn.ID == "" || sn.Tipo != "carpeta" || sn.Fuente != "data" || sn.Nombre != "antes de romper" || sn.Bytes <= 0 {
		t.Fatalf("guardar: %d %s", c, cuerpo)
	}
	// Por la otra forma de ruta de la API se ve lo mismo.
	var otra app.EstadoSnapshots
	if c, _ := m.pedir("GET", "/api/tableros/per/tarjetas/PER-001/entorno/snapshots", "", &otra); c != 200 || len(otra.Snapshots) != 1 || otra.Snapshots[0].ID != sn.ID {
		t.Fatalf("ruta de tableros: %d %+v", c, otra)
	}

	for ronda := 1; ronda <= 2; ronda++ {
		ejecutarSQL(t, base, `DELETE FROM t`, `INSERT INTO t (v) VALUES ('roto')`)
		escribirArchivo(t, filepath.Join(m.wt, "data", "files", "a.txt"), "roto")
		escribirArchivo(t, filepath.Join(m.wt, "data", "files", "basura.txt"), "x")
		var res snapshots.Restauracion
		if c, cuerpo := m.pedir("POST", rutaSnapshots+"/"+sn.ID+"/restaurar", "", &res); c != 200 || res.Snapshot.ID != sn.ID {
			t.Fatalf("ronda %d restaurar: %d %s", ronda, c, cuerpo)
		}
		if got := leerArchivo(t, filepath.Join(m.wt, "data", "files", "a.txt")); got != "original" {
			t.Errorf("ronda %d: a.txt = %q", ronda, got)
		}
		if _, err := os.Stat(filepath.Join(m.wt, "data", "files", "basura.txt")); err == nil {
			t.Errorf("ronda %d: la basura debió irse", ronda)
		}
		// El explorador ve la base restaurada (se reabrió la conexión), no el archivo viejo.
		if got := filas(); got != "3" {
			t.Errorf("ronda %d: el explorador ve %s filas, quería 3", ronda, got)
		}
		if got := leerArchivo(t, filepath.Join(m.wt, "codigo.go")); got != "package x" {
			t.Errorf("lo de fuera no se toca: %q", got)
		}
	}

	// Una copia y su detalle; ids que no existen o con rutas.
	var uno domain.Snapshot
	if c, _ := m.pedir("GET", rutaSnapshots+"/"+sn.ID, "", &uno); c != 200 || uno.ID != sn.ID {
		t.Errorf("detalle: %d %+v", c, uno)
	}
	for _, id := range []string{"000000000000", "..%2F..%2Fetc%2Fpasswd", "x"} {
		if c, _ := m.pedir("GET", rutaSnapshots+"/"+id, "", nil); c != 404 {
			t.Errorf("GET %s: %d", id, c)
		}
		if c, _ := m.pedir("POST", rutaSnapshots+"/"+id+"/restaurar", "", nil); c != 404 {
			t.Errorf("restaurar %s: %d", id, c)
		}
		if c, _ := m.pedir("DELETE", rutaSnapshots+"/"+id, "", nil); c != 404 {
			t.Errorf("DELETE %s: %d", id, c)
		}
	}

	// El tope: con 2 copias de máximo, la tercera es 409 y lo dice.
	if c, _ := m.pedir("POST", rutaSnapshots, `{"tipo":"carpeta","ruta":"data"}`, nil); c != 201 {
		t.Fatalf("segunda copia: %d", c)
	}
	c, cuerpo = m.pedir("POST", rutaSnapshots, `{"tipo":"carpeta","ruta":"data"}`, nil)
	var er struct {
		Error string
		Tope  bool
	}
	json.Unmarshal([]byte(cuerpo), &er)
	if c != http.StatusConflict || !er.Tope || !strings.Contains(er.Error, "snapshots.max_por_entorno") {
		t.Fatalf("tope: %d %s", c, cuerpo)
	}
	// Borrar la primera da sitio; la respuesta es el estado nuevo.
	var tras app.EstadoSnapshots
	if c, _ := m.pedir("DELETE", rutaSnapshots+"/"+sn.ID, "", &tras); c != 200 || len(tras.Snapshots) != 1 || tras.Uso.CopiasLibres != 1 {
		t.Fatalf("borrar: %d %+v", c, tras)
	}
	if c, _ := m.pedir("POST", rutaSnapshots, `{"tipo":"carpeta","ruta":"data"}`, nil); c != 201 {
		t.Fatalf("tras borrar cabe otra: %d", c)
	}
}

// Una base SQLite en modo WAL que el explorador de datos tiene abierta (de solo
// lectura: no puede hacer el checkpoint del -wal). La app rompe los datos y se
// cierra, dejando un -wal rancio; volver a la copia no debe re-aplicarlo.
func TestSnapshotsArchivoSQLiteWALPorAPI(t *testing.T) {
	ctx := context.Background()
	m := montarSnapshots(t, montarMundo(t), snapshots.Config{})
	base := filepath.Join(m.wt, "data", "app.db")
	if err := os.MkdirAll(filepath.Dir(base), 0o755); err != nil {
		t.Fatal(err)
	}
	ejecutarSQL(t, base, `PRAGMA journal_mode=WAL`, `CREATE TABLE t (id INTEGER PRIMARY KEY, v TEXT)`, `INSERT INTO t (v) VALUES ('a'),('b'),('c')`)
	if _, err := m.de.Registrar(ctx, "per", "PER-001", "app", app.PeticionConexion{Driver: "sqlite", Ruta: "data/app.db"}); err != nil {
		t.Fatal(err)
	}
	filas := func() string {
		res, err := m.de.Consultar(ctx, "per", "PER-001", "app", "SELECT count(*) FROM t", datos.OpcionesConsulta{})
		if err != nil {
			t.Fatalf("el explorador no responde: %v", err)
		}
		return strings.Trim(toS(res.Filas[0][0]), `"`)
	}
	if filas() != "3" {
		t.Fatalf("filas iniciales: %s", filas())
	}
	var sn domain.Snapshot
	if c, cuerpo := m.pedir("POST", rutaSnapshots, `{"tipo":"carpeta","ruta":"data/app.db"}`, &sn); c != 201 || sn.Tipo != "archivo" {
		t.Fatalf("guardar: %d %s", c, cuerpo)
	}
	for ronda := 1; ronda <= 2; ronda++ {
		// La app abre la base, la rompe y se cierra; el explorador sigue leyendo.
		ejecutarSQL(t, base, `PRAGMA journal_mode=WAL`, `PRAGMA wal_autocheckpoint=0`, `DELETE FROM t`, `INSERT INTO t (v) VALUES ('roto')`)
		if filas() != "1" {
			t.Fatalf("ronda %d: la prueba no rompió la base: %s filas", ronda, filas())
		}
		if c, cuerpo := m.pedir("POST", rutaSnapshots+"/"+sn.ID+"/restaurar", "", nil); c != 200 {
			t.Fatalf("ronda %d restaurar: %d %s", ronda, c, cuerpo)
		}
		if got := filas(); got != "3" {
			t.Errorf("ronda %d: el explorador ve %s filas tras volver, quería 3", ronda, got)
		}
		db, err := sql.Open("sqlite", "file:"+base+"?mode=ro")
		if err != nil {
			t.Fatal(err)
		}
		var n int
		err = db.QueryRow(`SELECT count(*) FROM t`).Scan(&n)
		db.Close()
		if err != nil || n != 3 {
			t.Errorf("ronda %d: una conexión nueva ve %d filas (%v), quería 3", ronda, n, err)
		}
	}
}

func toS(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func TestSnapshotsPeticionesInvalidas(t *testing.T) {
	m := montarSnapshots(t, montarMundo(t), snapshots.Config{})
	escribirArchivo(t, filepath.Join(m.wt, "data", "a"), "1")
	for _, c := range []struct {
		metodo, ruta, cuerpo string
		quiero               int
	}{
		{"POST", rutaSnapshots, ``, 400},                                              // cuerpo vacío
		{"POST", rutaSnapshots, `{"tipo":"carpeta"`, 400},                             // JSON roto
		{"POST", rutaSnapshots, `{"tipo":"carpeta","ruta":"data","extra":1}`, 400},    // campo desconocido
		{"POST", rutaSnapshots, `{"tipo":"carpeta"}`, 400},                            // falta ruta
		{"POST", rutaSnapshots, `{"tipo":"carpeta","ruta":".."}`, 400},                // sale del worktree
		{"POST", rutaSnapshots, `{"tipo":"carpeta","ruta":"/etc"}`, 400},              // absoluta
		{"POST", rutaSnapshots, `{"tipo":"carpeta","ruta":".git"}`, 400},              // .git
		{"POST", rutaSnapshots, `{"tipo":"carpeta","ruta":"no-existe"}`, 400},         // no existe
		{"POST", rutaSnapshots, `{"tipo":"base","ruta":"data"}`, 400},                 // tipo desconocido
		{"POST", rutaSnapshots, `{"tipo":"volumen","volumen":"cualquiera"}`, 400},     // sin compose no hay volúmenes
		{"GET", "/api/tarjetas/per/PER-999/entorno/snapshots", ``, 404},               // tarjeta inexistente
		{"POST", "/api/tarjetas/nada/PER-001/entorno/snapshots", `{"tipo":"x"}`, 404}, // tablero inexistente
	} {
		if got, cuerpo := m.pedir(c.metodo, c.ruta, c.cuerpo, nil); got != c.quiero {
			t.Errorf("%s %s %s: %d (quería %d): %s", c.metodo, c.ruta, c.cuerpo, got, c.quiero, cuerpo)
		}
	}
	if st := m.estado(); len(st.Snapshots) != 0 {
		t.Errorf("nada de lo inválido deja copias: %+v", st.Snapshots)
	}
}

// Entorno compose de verdad (Docker de pega): volúmenes del proyecto, uno
// externo deshabilitado con motivo, guardar/romper/volver/repetir con el
// entorno apagado y destroy que se lleva las copias.
func TestSnapshotsVolumenPorAPI(t *testing.T) {
	m := montarMundo(t)
	dk := falso.NuevoDocker()
	m.dk = dk
	m.ents.Cerrar()
	m.ents = m.nuevosEntornos()
	m.tr.Entornos = m.ents
	m.srv.Close()
	m.srv = httptest.NewServer(m.mux())
	ms := montarSnapshots(t, m, snapshots.Config{})

	proyecto := nivel.NombreProyecto("personal", "per-001")
	pg := proyecto + "_pgdata"
	ms.vol.PonerVolumen(pg, map[string]string{"PG_VERSION": "16", "base/1": "tablas"})
	ms.vol.PonerVolumen("compartido", map[string]string{"x": "de otro proyecto"})
	ms.vol.PonerProyecto(proyecto, docker.Montajes{
		Volumenes: []docker.VolumenProyecto{{Nombre: pg, Driver: "local", Servicios: []string{"db"}}},
		Ajenos:    []docker.MontajeAjeno{{Tipo: "volume", Origen: "compartido", Destino: "/shared", Servicio: "db"}},
	})

	escribirArchivo(t, filepath.Join(m.wt, "compose.yaml"), composePrueba)
	m.manifiesto(manifiesto.Manifiesto{Nivel: manifiesto.NivelCompose, Compose: manifiesto.Lista{"compose.yaml"}})
	if c, en, cuerpo := m.post(rutaEntorno+"/up", `{"esperar":true}`); c != 200 || en.Estado != domain.EntornoListo {
		t.Fatalf("up: %d %s", c, cuerpo)
	}

	st := ms.estado()
	if !st.Docker.Consultado || !st.Docker.Disponible || !st.EnMarcha {
		t.Fatalf("estado con el entorno arriba: %+v", st)
	}
	por := map[string]bool{}
	motivos := map[string]string{}
	for _, f := range st.Fuentes {
		por[f.Tipo+"|"+f.Nombre] = f.Disponible
		motivos[f.Tipo+"|"+f.Nombre] = f.Motivo
	}
	if !por["volumen|"+pg] || por["volumen|compartido"] || motivos["volumen|compartido"] == "" {
		t.Fatalf("fuentes: %+v", st.Fuentes)
	}

	// Los datos externos no se copian: 409 con la marca para que la UI lo deshabilite.
	c, cuerpo := ms.pedir("POST", rutaSnapshots, `{"tipo":"volumen","volumen":"compartido"}`, nil)
	if c != http.StatusConflict || !strings.Contains(cuerpo, `"deshabilitada":true`) || !strings.Contains(cuerpo, "externo") {
		t.Fatalf("externo: %d %s", c, cuerpo)
	}
	// Un volumen que no es de nadie del entorno: 400.
	if c, _ := ms.pedir("POST", rutaSnapshots, `{"tipo":"volumen","volumen":"otro-proyecto_db"}`, nil); c != 400 {
		t.Errorf("ajeno: %d", c)
	}

	// Guardar con el entorno arriba se permite y se anota; volver, no (el volumen está en uso).
	ms.vol.PonerEnUso(pg, proyecto+"-db-1")
	var sn domain.Snapshot
	if c, cuerpo := ms.pedir("POST", rutaSnapshots, `{"tipo":"volumen","volumen":"`+pg+`","nombre":"datos buenos"}`, &sn); c != 201 || !sn.EnMarcha || sn.Tipo != "volumen" || sn.Fuente != pg {
		t.Fatalf("guardar volumen: %d %s", c, cuerpo)
	}
	ms.vol.PonerVolumen(pg, map[string]string{"PG_VERSION": "16", "base/1": "ROTO"})
	if c, cuerpo := ms.pedir("POST", rutaSnapshots+"/"+sn.ID+"/restaurar", "", nil); c != http.StatusConflict || !strings.Contains(cuerpo, proyecto+"-db-1") {
		t.Fatalf("restaurar en uso: %d %s", c, cuerpo)
	}
	if got := ms.vol.Archivos(pg)["base/1"]; got != "ROTO" {
		t.Fatalf("un volumen en uso no se toca: %q", got)
	}

	// Apagado el entorno (down conserva los volúmenes), se vuelve las veces que haga falta.
	if c, en, cuerpo := m.post(rutaEntorno+"/down", ""); c != 200 || en.Estado != domain.EntornoApagado {
		t.Fatalf("down: %d %s", c, cuerpo)
	}
	ms.vol.PonerEnUso(pg)
	for ronda := 1; ronda <= 2; ronda++ {
		ms.vol.PonerVolumen(pg, map[string]string{"basura": "x"})
		if c, cuerpo := ms.pedir("POST", rutaSnapshots+"/"+sn.ID+"/restaurar", "", nil); c != 200 {
			t.Fatalf("ronda %d: %d %s", ronda, c, cuerpo)
		}
		got := ms.vol.Archivos(pg)
		if len(got) != 2 || got["PG_VERSION"] != "16" || got["base/1"] != "tablas" {
			t.Errorf("ronda %d: %v", ronda, got)
		}
	}
	// Apagado también se ven los volúmenes (siguen ahí).
	if st := ms.estado(); len(st.Snapshots) != 1 || st.EnMarcha || !st.Docker.Disponible {
		t.Errorf("estado apagado: %+v", st)
	}

	// Sin Docker: 503 con el motivo, y el estado lo declara sin romper.
	ms.vol.Motivo = "el daemon de Docker no responde"
	if c, cuerpo := ms.pedir("POST", rutaSnapshots+"/"+sn.ID+"/restaurar", "", nil); c != http.StatusServiceUnavailable || !strings.Contains(cuerpo, "no responde") {
		t.Errorf("sin docker: %d %s", c, cuerpo)
	}
	if st := ms.estado(); st.Docker.Disponible || st.Docker.Motivo == "" || len(st.Snapshots) != 1 {
		t.Errorf("estado sin docker: %+v", st)
	}
	ms.vol.Motivo = ""

	// Destroy se lleva las copias con el resto de lo que amnesia guardó del entorno.
	dirCopias := filepath.Join(m.estados, "personal", "per-001", "snapshots")
	if _, err := os.Stat(dirCopias); err != nil {
		t.Fatalf("las copias viven en el estado del entorno: %v", err)
	}
	if c, _, cuerpo := m.post(rutaEntorno+"/destroy", ""); c != 200 {
		t.Fatalf("destroy: %d %s", c, cuerpo)
	}
	if _, err := os.Stat(dirCopias); err == nil {
		t.Errorf("destroy debía borrar las copias")
	}
	if st := ms.estado(); len(st.Snapshots) != 0 {
		t.Errorf("tras destroy: %+v", st.Snapshots)
	}
}

// Un -journal caliente (la app a mitad de una escritura, o el rastro de una que
// se cayó) rechaza guardar: choca con el estado del entorno, no es un fallo del
// servidor (409), y el mensaje dice cómo salir.
func TestSnapshotsJournalCalienteEs409(t *testing.T) {
	m := montarSnapshots(t, montarMundo(t), snapshots.Config{})
	base := filepath.Join(m.wt, "data", "app.db")
	if err := os.MkdirAll(filepath.Dir(base), 0o755); err != nil {
		t.Fatal(err)
	}
	ejecutarSQL(t, base, `CREATE TABLE t (id INTEGER PRIMARY KEY)`, `INSERT INTO t DEFAULT VALUES`)
	escribirArchivo(t, base+"-journal", "\xd9\xd5\x05\xf9\x20\xa1\x63\xd7"+strings.Repeat("\x00", 504))
	c, cuerpo := m.pedir("POST", rutaSnapshots, `{"tipo":"carpeta","ruta":"data/app.db"}`, nil)
	if c != http.StatusConflict {
		t.Fatalf("guardar con -journal caliente: %d (quería 409): %s", c, cuerpo)
	}
	if !strings.Contains(cuerpo, "-journal") || !strings.Contains(cuerpo, "SQLite") {
		t.Errorf("el mensaje no explica cómo salir: %s", cuerpo)
	}
	if st := m.estado(); len(st.Snapshots) != 0 {
		t.Errorf("un rechazo no deja copias: %+v", st.Snapshots)
	}
}

// Los errores de «cambió durante la copia» son 409, nunca 500.
func TestCodigoSnapshotsCambioEs409(t *testing.T) {
	for _, err := range []error{snapshots.ErrCambio, snapshots.ErrJournal, fmt.Errorf("guardando: %w", snapshots.ErrJournal)} {
		if got := codigoSnapshots(err); got != http.StatusConflict {
			t.Errorf("%v: %d (quería 409)", err, got)
		}
	}
}
