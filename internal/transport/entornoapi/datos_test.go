package entornoapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/entorno/datos"
	"github.com/antoniojosev/amnesia/internal/entorno/inspector"
	puertosentorno "github.com/antoniojosev/amnesia/internal/entorno/puertos"
	_ "modernc.org/sqlite"
)

const rutaDatos = rutaEntorno + "/datos"

type mundoDatos struct {
	*mundo
	dmn    *httptest.Server // el daemon: proxy del entorno o, si no lo atiende, la API
	gestor *datos.Gestor
	base   string // el archivo SQLite dentro del worktree
}

// montarDatos arma un daemon con el explorador de datos, el inspector y el
// proxy delante de una app de verdad que, al recibir POST /pedido, inserta una
// fila en la base SQLite del worktree: lo que el explorador debe ver cambiar.
func montarDatos(t *testing.T) *mundoDatos {
	t.Helper()
	m := montarMundo(t)
	base := filepath.Join(m.wt, "data", "app.db")
	if err := os.MkdirAll(filepath.Dir(base), 0o755); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", base)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	for _, s := range []string{
		`CREATE TABLE pedidos (id INTEGER PRIMARY KEY AUTOINCREMENT, producto TEXT)`,
		`INSERT INTO pedidos (producto) VALUES ('taza')`,
	} {
		if _, err := db.Exec(s); err != nil {
			t.Fatal(err)
		}
	}
	appSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" && r.URL.Path == "/pedido" {
			b, _ := io.ReadAll(r.Body)
			if _, err := db.Exec(`INSERT INTO pedidos (producto) VALUES (?)`, string(b)); err != nil {
				http.Error(w, err.Error(), 500)
				return
			}
			w.WriteHeader(http.StatusCreated)
			return
		}
		io.WriteString(w, "ok")
	}))
	t.Cleanup(appSrv.Close)
	puerto := appSrv.Listener.Addr().(*net.TCPAddr).Port

	insp, err := inspector.Abrir(inspector.Config{Ruta: filepath.Join(t.TempDir(), "inspector.db")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { insp.Cerrar() })
	px := &puertosentorno.Proxy{
		Destinos:   []puertosentorno.Destinos{puertosentorno.DestinosFunc(func(slug string) (int, bool) { return puerto, slug == "per-001" })},
		Inspeccion: insp,
	}
	insp.Proxy = px

	g := &datos.Gestor{}
	t.Cleanup(g.Cerrar)
	ie := &app.InspectorEntorno{Trabajo: m.tr, Inspector: insp}
	mux := m.mux()
	RegistrarInspector(mux, ie)
	RegistrarDatos(mux, &app.DatosEntorno{Trabajo: m.tr, Datos: g, Repetidor: ie})
	dmn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if px.Atiende(r) {
			px.ServeHTTP(w, r)
			return
		}
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(dmn.Close)
	return &mundoDatos{mundo: m, dmn: dmn, gestor: g, base: base}
}

func (m *mundoDatos) api(metodo, ruta, cuerpo string, v any) (int, string) {
	m.t.Helper()
	req, err := http.NewRequest(metodo, m.dmn.URL+ruta, strings.NewReader(cuerpo))
	if err != nil {
		m.t.Fatal(err)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		m.t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	if v != nil && res.StatusCode == 200 {
		if err := json.Unmarshal(b, v); err != nil {
			m.t.Fatalf("%s %s: %v: %s", metodo, ruta, err, b)
		}
	}
	return res.StatusCode, string(b)
}

func (m *mundoDatos) viaProxy(metodo, ruta, cuerpo string) int {
	m.t.Helper()
	req, _ := http.NewRequest(metodo, m.dmn.URL+ruta, strings.NewReader(cuerpo))
	req.Host = "per-001.localhost"
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		m.t.Fatal(err)
	}
	res.Body.Close()
	return res.StatusCode
}

// alrededorResp es la respuesta de POST …/alrededor tal como la lee un cliente.
type alrededorResp struct {
	Antes, Despues datos.Foto
	Diferencia     datos.Diferencia
	Repeticion     *inspector.Repeticion
	ErrPeticion    string `json:"error_peticion"`
}

func (m *mundoDatos) conectar() {
	m.t.Helper()
	var info datos.Info
	if c, b := m.api("PUT", rutaDatos+"/conexiones/app", `{"driver":"sqlite","ruta":"data/app.db"}`, &info); c != 200 {
		m.t.Fatalf("registrar: %d %s", c, b)
	}
}

func TestDatosFlujoCompletoPorAPI(t *testing.T) {
	m := montarDatos(t)

	var st datos.Estado
	if c, _ := m.api("GET", rutaDatos, "", &st); c != 200 || st.Escritura || len(st.Conexiones) != 0 || st.Conexiones == nil {
		t.Fatalf("estado inicial: %d %+v", c, st)
	}

	var info datos.Info
	if c, b := m.api("PUT", rutaDatos+"/conexiones/app", `{"driver":"sqlite","ruta":"data/app.db"}`, &info); c != 200 ||
		info.Nombre != "app" || info.Driver != "sqlite" || info.Destino != "data/app.db" || info.SoloLectura {
		t.Fatalf("registrar: %d %s", c, b)
	}
	if strings.Contains(info.Destino, m.wt) {
		t.Fatal("el destino es la ruta relativa, no la absoluta del equipo")
	}
	// Las dos formas de ruta responden lo mismo.
	for _, base := range []string{rutaDatos, rutaTablero + "/datos"} {
		st = datos.Estado{}
		if c, _ := m.api("GET", base, "", &st); c != 200 || len(st.Conexiones) != 1 {
			t.Fatalf("%s: %d %+v", base, c, st)
		}
	}

	var ts struct{ Tablas []datos.Tabla }
	if c, b := m.api("GET", rutaDatos+"/conexiones/app/tablas", "", &ts); c != 200 || len(ts.Tablas) < 1 || ts.Tablas[0].Nombre != "pedidos" {
		t.Fatalf("%d %s", c, b)
	}
	var fil datos.Resultado
	if c, b := m.api("GET", rutaDatos+"/conexiones/app/tablas/pedidos/filas?limite=5", "", &fil); c != 200 || len(fil.Filas) != 1 {
		t.Fatalf("%d %s", c, b)
	}
	if c, _ := m.api("GET", rutaDatos+"/conexiones/app/tablas/nada/filas", "", nil); c != 404 {
		t.Fatalf("tabla inexistente: %d", c)
	}
	if c, _ := m.api("GET", rutaDatos+"/conexiones/app/tablas/pedidos/filas?limite=x", "", nil); c != 400 {
		t.Fatalf("limite inválido: %d", c)
	}

	var res datos.Resultado
	if c, b := m.api("POST", rutaDatos+"/conexiones/app/consultar", `{"sql":"SELECT id, producto FROM pedidos"}`, &res); c != 200 ||
		len(res.Filas) != 1 || res.Filas[0][1] != "taza" {
		t.Fatalf("%d %s", c, b)
	}

	// Un UPDATE por «consultar» lo rechaza la base (422 con su mensaje), con la escritura apagada…
	c, b := m.api("POST", rutaDatos+"/conexiones/app/consultar", `{"sql":"UPDATE pedidos SET producto='x'"}`, nil)
	if c != 422 || !strings.Contains(b, "readonly") {
		t.Fatalf("el UPDATE falla en la base: %d %s", c, b)
	}
	// …y también con ella activada: «consultar» nunca escribe.
	if c, _ := m.api("PUT", rutaDatos, `{"escritura":true}`, &st); c != 200 || !st.Escritura {
		t.Fatalf("%d %+v", c, st)
	}
	if c, b = m.api("POST", rutaDatos+"/conexiones/app/consultar", `{"sql":"UPDATE pedidos SET producto='x'"}`, nil); c != 422 {
		t.Fatalf("%d %s", c, b)
	}
	m.api("PUT", rutaDatos, `{"escritura":false}`, &st)

	// Escribir: apagada, 409; activada, 428 con el código y luego 200.
	upd := `{"sql":"UPDATE pedidos SET producto='plato' WHERE id=1"}`
	if c, b = m.api("POST", rutaDatos+"/conexiones/app/escribir", upd, nil); c != 409 {
		t.Fatalf("con la escritura apagada: %d %s", c, b)
	}
	m.api("PUT", rutaDatos, `{"escritura":true}`, &st)
	c, b = m.api("POST", rutaDatos+"/conexiones/app/escribir", upd, nil)
	var pend struct {
		Requiere     bool   `json:"requiere_confirmacion"`
		Confirmacion string `json:"confirmacion"`
		Sentencia    string `json:"sentencia"`
	}
	if c != 428 {
		t.Fatalf("sin confirmación: %d %s", c, b)
	}
	json.Unmarshal([]byte(b), &pend)
	if !pend.Requiere || pend.Confirmacion == "" || pend.Sentencia != "UPDATE pedidos SET producto='plato' WHERE id=1" {
		t.Fatalf("%s", b)
	}
	if c, b = m.api("POST", rutaDatos+"/conexiones/app/escribir", `{"sql":"DELETE FROM pedidos","confirmacion":"`+pend.Confirmacion+`"}`, nil); c != 409 {
		t.Fatalf("el código es de otra sentencia: %d %s", c, b)
	}
	c, b = m.api("POST", rutaDatos+"/conexiones/app/escribir", upd, nil)
	json.Unmarshal([]byte(b), &pend)
	var w datos.Escritura
	if c, b = m.api("POST", rutaDatos+"/conexiones/app/escribir", `{"sql":"UPDATE pedidos SET producto='plato' WHERE id=1","confirmacion":"`+pend.Confirmacion+`"}`, &w); c != 200 || w.FilasAfectadas != 1 {
		t.Fatalf("%d %s", c, b)
	}
	m.api("POST", rutaDatos+"/conexiones/app/consultar", `{"sql":"SELECT producto FROM pedidos WHERE id=1"}`, &res)
	if res.Filas[0][0] != "plato" {
		t.Fatalf("la escritura confirmada se aplicó: %+v", res)
	}

	// Quitar.
	if c, _ := m.api("DELETE", rutaDatos+"/conexiones/app", "", &st); c != 200 || len(st.Conexiones) != 0 {
		t.Fatalf("%d %+v", c, st)
	}
	if c, _ := m.api("DELETE", rutaDatos+"/conexiones/app", "", nil); c != 404 {
		t.Fatalf("%d", c)
	}
	if c, _ := m.api("POST", rutaDatos+"/conexiones/app/consultar", `{"sql":"SELECT 1"}`, nil); c != 404 {
		t.Fatalf("%d", c)
	}
}

// El antes y el después de una petición: se repite una petición guardada del
// inspector por el proxy y se ve lo que cambió en la base.
func TestDatosAntesYDespuesDeUnaPeticion(t *testing.T) {
	m := montarDatos(t)
	m.conectar()
	m.api("PUT", rutaEntorno+"/inspector", `{"activo":true}`, nil)
	if c := m.viaProxy("POST", "/pedido", "silla"); c != 201 {
		t.Fatalf("la app: %d", c)
	}
	var pg inspector.Pagina
	m.api("GET", rutaEntorno+"/inspector/peticiones?origen=proxy", "", &pg)
	if len(pg.Peticiones) != 1 {
		t.Fatalf("%+v", pg)
	}
	n := pg.Peticiones[0].ID

	body := `{"consultas":["SELECT id, producto FROM pedidos ORDER BY id"],"repetir":` + strconv.FormatInt(n, 10) + `}`
	var r alrededorResp
	if c, b := m.api("POST", rutaDatos+"/conexiones/app/alrededor", body, &r); c != 200 {
		t.Fatalf("%d %s", c, b)
	}
	if r.Repeticion == nil || r.Repeticion.Estado != 201 || r.ErrPeticion != "" {
		t.Fatalf("la repetición: %+v", r)
	}
	if len(r.Diferencia.Conteos) != 1 || r.Diferencia.Conteos[0].Tabla != "pedidos" || r.Diferencia.Conteos[0].Delta != 1 {
		t.Fatalf("la petición agregó un pedido: %+v", r.Diferencia)
	}
	if len(r.Diferencia.Consultas) != 1 || len(r.Diferencia.Consultas[0].Agregadas) != 1 || r.Diferencia.Consultas[0].Agregadas[0][1] != "silla" {
		t.Fatalf("la fila nueva: %+v", r.Diferencia.Consultas)
	}

	// Foto guardada, petición «a mano» y comparar.
	var f datos.Foto
	if c, b := m.api("POST", rutaDatos+"/conexiones/app/fotos", `{"consultas":["SELECT count(*) FROM pedidos"]}`, &f); c != 200 || f.ID == "" {
		t.Fatalf("%d %s", c, b)
	}
	m.viaProxy("POST", "/pedido", "mesa")
	var cmp datos.Comparada
	if c, b := m.api("POST", rutaDatos+"/conexiones/app/fotos/"+f.ID+"/comparar", "", &cmp); c != 200 || cmp.Diferencia.SinCambios {
		t.Fatalf("%d %s", c, b)
	}
	var lista struct{ Fotos []datos.Foto }
	if c, _ := m.api("GET", rutaDatos+"/fotos", "", &lista); c != 200 || len(lista.Fotos) != 1 {
		t.Fatalf("%d %+v", c, lista)
	}
	if c, _ := m.api("GET", rutaDatos+"/fotos/"+f.ID, "", &f); c != 200 {
		t.Fatalf("%d", c)
	}
	if c, _ := m.api("GET", rutaDatos+"/fotos/nada", "", nil); c != 404 {
		t.Fatalf("%d", c)
	}

	// Sin cuerpo: antes y después de nada.
	r = alrededorResp{}
	if c, b := m.api("POST", rutaDatos+"/conexiones/app/alrededor", "", &r); c != 200 || !r.Diferencia.SinCambios || r.Repeticion != nil {
		t.Fatalf("%d %s", c, b)
	}
	// Una petición del inspector que no existe: se dice, pero las fotos se toman.
	r = alrededorResp{}
	if c, b := m.api("POST", rutaDatos+"/conexiones/app/alrededor", `{"repetir":9999}`, &r); c != 200 || r.ErrPeticion == "" {
		t.Fatalf("%d %s", c, b)
	}
	if c, _ := m.api("POST", rutaDatos+"/conexiones/app/alrededor", `{"repetir":-3}`, nil); c != 400 {
		t.Fatalf("%d", c)
	}
	if c, _ := m.api("POST", rutaDatos+"/conexiones/app/alrededor", `{"espera_ms":-1}`, nil); c != 400 {
		t.Fatalf("%d", c)
	}
	if c, _ := m.api("POST", rutaDatos+"/conexiones/app/alrededor", `{"espera_ms":999999}`, nil); c != 400 {
		t.Fatalf("%d", c)
	}
}

// El explorador solo abre archivos SQLite que están dentro del worktree de la
// tarjeta, con la misma regla de las demás superficies de archivos.
func TestDatosSoloAbreArchivosDelWorktree(t *testing.T) {
	m := montarDatos(t)
	fuera := filepath.Join(t.TempDir(), "ajena.db")
	db, _ := sql.Open("sqlite", fuera)
	db.Exec(`CREATE TABLE secretos (a text)`)
	db.Close()
	if err := os.Symlink(fuera, filepath.Join(m.wt, "enlace.db")); err != nil {
		t.Skip("sin symlinks:", err)
	}
	if err := os.MkdirAll(filepath.Join(m.wt, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(m.wt, ".git", "x.db"), nil, 0o644)

	for _, ruta := range []string{fuera, "../ajena.db", "data/../../ajena.db", "enlace.db", ".git/x.db", "data/no_existe.db", "data", ""} {
		cuerpo, _ := json.Marshal(map[string]string{"driver": "sqlite", "ruta": ruta})
		if c, b := m.api("PUT", rutaDatos+"/conexiones/x", string(cuerpo), nil); c != 400 {
			t.Errorf("la ruta %q debe ser 400, fue %d %s", ruta, c, b)
		}
	}
	// SQLite no admite DSN, y postgres/mysql no admiten ruta.
	for _, cuerpo := range []string{
		`{"driver":"sqlite","ruta":"data/app.db","dsn":"x"}`,
		`{"driver":"postgres","ruta":"data/app.db"}`,
		`{"driver":"postgres"}`,
		`{"driver":"oracle","dsn":"x"}`,
		`{"driver":"sqlite","ruta":"data/app.db","extra":1}`,
		`{`,
		``,
	} {
		if c, _ := m.api("PUT", rutaDatos+"/conexiones/x", cuerpo, nil); c != 400 {
			t.Errorf("%q: %d", cuerpo, c)
		}
	}
	if c, _ := m.api("PUT", rutaDatos+"/conexiones/Mayúsculas", `{"driver":"sqlite","ruta":"data/app.db"}`, nil); c != 400 {
		t.Errorf("nombre inválido: %d", c)
	}
	if st := m.gestor.Estado("per/per-001"); len(st.Conexiones) != 0 {
		t.Fatalf("ninguna de esas se registró: %+v", st)
	}
}

// El DSN llega solo en el PUT de la conexión y no vuelve a salir: ni en las
// respuestas de error ni en el estado.
func TestDatosElDSNNoVuelveASalir(t *testing.T) {
	m := montarDatos(t)
	for _, dsn := range []string{
		"postgres://usuario:secretisima@127.0.0.1:1/app?sslmode=disable&connect_timeout=2", // no hay a quién llegar
		"postgres://usuario:secretisima@db.ejemplo.com/app",                                // ajena
		"postgres://usuario:secretisima@/app?host=%2Fno%2Fexiste",                          // socket que no está
		"esto no es un dsn: secretisima",
	} {
		cuerpo, _ := json.Marshal(map[string]string{"driver": "postgres", "dsn": dsn})
		c, b := m.api("PUT", rutaDatos+"/conexiones/pg", string(cuerpo), nil)
		if c != 502 && c != 400 {
			t.Errorf("%s: %d %s", dsn, c, b)
		}
		if strings.Contains(b, "secretisima") {
			t.Errorf("la respuesta de error lleva la contraseña: %s", b)
		}
	}
	cuerpo, _ := json.Marshal(map[string]string{"driver": "mysql", "dsn": "usuario:secretisima@tcp(127.0.0.1:1)/app"})
	if c, b := m.api("PUT", rutaDatos+"/conexiones/my", string(cuerpo), nil); c != 502 || strings.Contains(b, "secretisima") {
		t.Errorf("%d %s", c, b)
	}
	if c, b := m.api("PUT", rutaDatos+"/conexiones/my", `{"driver":"mysql","dsn":"u:secretisima@tcp(db.ejemplo.com:3306)/app"}`, nil); c != 400 || strings.Contains(b, "secretisima") {
		t.Errorf("una base ajena sin permiso: %d %s", c, b)
	}
	_, b := m.api("GET", rutaDatos, "", nil)
	if strings.Contains(b, "secretisima") {
		t.Fatalf("el estado lleva la contraseña: %s", b)
	}
}

func TestDatosErroresDeRuta(t *testing.T) {
	m := montarDatos(t)
	m.conectar()
	for _, c := range []struct {
		metodo, ruta, cuerpo string
		quiero               int
	}{
		{"GET", "/api/tarjetas/per/PER-999/entorno/datos", "", 404},
		{"GET", "/api/tarjetas/nada/PER-001/entorno/datos", "", 404},
		{"PUT", "/api/tarjetas/per/PER-999/entorno/datos", `{"escritura":true}`, 404},
		{"PUT", rutaDatos, `{}`, 400},
		{"PUT", rutaDatos, `{"escritura":"si"}`, 400},
		{"POST", rutaDatos + "/conexiones/app/consultar", ``, 400},
		{"POST", rutaDatos + "/conexiones/app/consultar", `{"sql":""}`, 400},
		{"POST", rutaDatos + "/conexiones/app/consultar", `{"sql":"SELECT 1","limite":999999}`, 400},
		{"POST", rutaDatos + "/conexiones/app/consultar", `{"sql":"SELECT 1","plazo_ms":999999}`, 400},
		{"POST", rutaDatos + "/conexiones/app/consultar", `{"sql":"SELEC 1"}`, 422},
		{"POST", rutaDatos + "/conexiones/nada/consultar", `{"sql":"SELECT 1"}`, 404},
		{"POST", rutaDatos + "/conexiones/app/escribir", `{"sql":""}`, 400},
		{"POST", rutaDatos + "/conexiones/nada/escribir", `{"sql":"DELETE FROM pedidos"}`, 404},
		{"POST", rutaDatos + "/conexiones/app/fotos", `{"consultas":[""]}`, 400},
		{"POST", rutaDatos + "/conexiones/app/fotos/nada/comparar", ``, 404},
		{"GET", rutaDatos + "/conexiones/nada/tablas", ``, 404},
	} {
		if got, b := m.api(c.metodo, c.ruta, c.cuerpo, nil); got != c.quiero {
			t.Errorf("%s %s %s: %d (quiero %d) %s", c.metodo, c.ruta, c.cuerpo, got, c.quiero, b)
		}
	}
	// Una tarjeta destruida suelta todo lo suyo.
	m.api("PUT", rutaDatos, `{"escritura":true}`, nil)
	(&app.DatosEntorno{Trabajo: m.tr, Datos: m.gestor}).Olvidar("per", "PER-001")
	var st datos.Estado
	if c, _ := m.api("GET", rutaDatos, "", &st); c != 200 || st.Escritura || len(st.Conexiones) != 0 {
		t.Fatalf("%d %+v", c, st)
	}
}

func TestDatosSinGestorEsNoDisponible(t *testing.T) {
	m := montarMundo(t)
	mux := m.mux()
	RegistrarDatos(mux, &app.DatosEntorno{Trabajo: m.tr})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	res, err := http.Get(srv.URL + rutaDatos)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("%d", res.StatusCode)
	}
}

// Sin worktree propio, lo que se ve es el checkout principal del repo, que es de
// solo lectura: sus bases se exploran pero nunca se escriben, ni activando la escritura.
func TestDatosDelCheckoutPrincipalSonSoloLectura(t *testing.T) {
	m := montarDatos(t)
	ctx := context.Background()
	yo := domain.Autor{Tipo: domain.AutorPersona, ID: "olga"}
	if err := m.tr.Svc.Campo(ctx, "per", "PER-001", yo, "repos", []domain.RepoTrabajo{{Repo: "api", Worktree: "mi-host:/no/existe"}}); err != nil {
		t.Fatal(err)
	}
	ws, _ := m.tr.WorkspacePorNombre("personal")
	db, err := sql.Open("sqlite", filepath.Join(ws.Raiz, "api", "main.db"))
	if err != nil {
		t.Fatal(err)
	}
	db.Exec(`CREATE TABLE t (a int)`)
	db.Close()

	var info datos.Info
	if c, b := m.api("PUT", rutaDatos+"/conexiones/main", `{"driver":"sqlite","ruta":"main.db"}`, &info); c != 200 || !info.SoloLectura {
		t.Fatalf("%d %s", c, b)
	}
	m.api("PUT", rutaDatos, `{"escritura":true}`, nil)
	if c, b := m.api("POST", rutaDatos+"/conexiones/main/escribir", `{"sql":"INSERT INTO t VALUES (1)"}`, nil); c != 409 || !strings.Contains(b, "solo lectura") {
		t.Fatalf("%d %s", c, b)
	}
	if c, _ := m.api("POST", rutaDatos+"/conexiones/main/consultar", `{"sql":"SELECT * FROM t"}`, nil); c != 200 {
		t.Fatalf("se puede leer: %d", c)
	}
}

// Fotos y «alrededor» admiten hasta 10 consultas de 64 KB: su cuerpo no se acota
// como el de las demás rutas del ciclo (16 KB).
func TestDatosFotosAdmitenSusConsultasGrandes(t *testing.T) {
	m := montarDatos(t)
	m.conectar()
	relleno := strings.Repeat("x", 20<<10)
	var qs []string
	for i := 0; i < 3; i++ {
		qs = append(qs, "SELECT id FROM pedidos /* "+relleno+" */")
	}
	cuerpo, _ := json.Marshal(map[string]any{"consultas": qs})
	if len(cuerpo) <= maxCuerpoCiclo {
		t.Fatalf("la prueba necesita un cuerpo mayor que el del ciclo: %d", len(cuerpo))
	}
	var f datos.Foto
	if c, b := m.api("POST", rutaDatos+"/conexiones/app/fotos", string(cuerpo), &f); c != 200 || len(f.Consultas) != 3 {
		t.Fatalf("foto: %d %.200s", c, b)
	}
	if c, b := m.api("POST", rutaDatos+"/conexiones/app/alrededor", string(cuerpo), nil); c != 200 {
		t.Fatalf("alrededor: %d %.200s", c, b)
	}
	// Pasado el tope calculado, 413/400 y no se lee sin límite.
	enorme, _ := json.Marshal(map[string]any{"consultas": []string{strings.Repeat("x", maxCuerpoFotos)}})
	if c, _ := m.api("POST", rutaDatos+"/conexiones/app/fotos", string(enorme), nil); c != 400 {
		t.Fatalf("un cuerpo enorme se rechaza: %d", c)
	}
}

// El archivo SQLite se vuelve a validar en cada apertura del pool: si, ya
// registrada la conexión, se cambia por un enlace a una base de fuera del
// worktree, ninguna conexión nueva del pool la abre.
func TestDatosUnEnlacePuestoDespuesNoLeeFueraDelWorktree(t *testing.T) {
	m := montarDatos(t)
	m.conectar()
	fuera := filepath.Join(t.TempDir(), "ajena.db")
	db, err := sql.Open("sqlite", fuera)
	if err != nil {
		t.Fatal(err)
	}
	db.Exec(`CREATE TABLE secretos (a text)`)
	db.Exec(`INSERT INTO secretos VALUES ('no-sales-del-worktree')`)
	db.Close()
	if err := os.Remove(m.base); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(fuera, m.base); err != nil {
		t.Skip("sin symlinks:", err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ { // varias a la vez: el pool abre conexiones nuevas
		wg.Add(1)
		go func() {
			defer wg.Done()
			c, b := m.api("POST", rutaDatos+"/conexiones/app/consultar", `{"sql":"SELECT a FROM secretos"}`, nil)
			if c == 200 || strings.Contains(b, "no-sales-del-worktree") {
				t.Errorf("leyó fuera del worktree: %d %s", c, b)
			}
		}()
	}
	wg.Wait()
}

// Una foto cuyo plazo venció a mitad (datos.Tomar la rechaza envolviendo el
// error del contexto) se responde 504, no 500 ni 200.
func TestUnaFotoConElPlazoVencidoSeResponde504(t *testing.T) {
	err := fmt.Errorf("la foto no terminó: %w", context.DeadlineExceeded)
	if got := codigoDatos(err); got != http.StatusGatewayTimeout {
		t.Fatalf("codigoDatos = %d, quería 504", got)
	}
}
