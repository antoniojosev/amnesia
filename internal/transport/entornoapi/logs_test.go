package entornoapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/antoniojosev/amnesia/internal/adapters/docker"
	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/entorno/logs"
	"github.com/antoniojosev/amnesia/internal/entorno/manifiesto"
)

// dockerLogsFalso lista un contenedor de la tarjeta y sirve su log.
type dockerLogsFalso struct {
	mu         sync.Mutex
	etiquetas  []string
	contenedor []docker.Contenedor
	log        string
	err        error
}

func (d *dockerLogsFalso) Contenedores(_ context.Context, etiquetas ...string) ([]docker.Contenedor, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.etiquetas = etiquetas
	return d.contenedor, d.err
}

func (d *dockerLogsFalso) Logs(_ context.Context, _ string, o docker.OpcionesLogs) (io.ReadCloser, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if o.Desde.IsZero() {
		return io.NopCloser(strings.NewReader(d.log)), nil
	}
	return io.NopCloser(strings.NewReader("")), nil
}

const idContenedor = "abcdef1234567890abcdef1234567890abcdef1234567890abcdef1234567890"

// mundoLogs es un mundo con un entorno de proceso arriba que ya imprimió tres líneas.
func mundoLogs(t *testing.T, dk *dockerLogsFalso) (*mundo, *app.LogsEntorno, *httptest.Server) {
	t.Helper()
	m := montarMundo(t)
	m.manifiesto(manifiesto.Manifiesto{
		Nivel:   manifiesto.NivelProceso,
		Comando: `sh -c 'echo "servidor escuchando"; echo "ERROR: no se pudo leer la cache"; echo "warn: respuesta lenta 500ms"; exec sleep 300'`,
		App:     &manifiesto.App{ListoLog: "servidor escuchando"},
	})
	if c, en, cuerpo := m.post(rutaEntorno+"/up", `{"esperar":true}`); c != 200 || en.Estado != domain.EntornoListo {
		t.Fatalf("up: %d %s", c, cuerpo)
	}
	l := &app.LogsEntorno{
		Trabajo: m.tr, Entornos: m.ents,
		Config: logs.Config{Sondeo: 10 * time.Millisecond, Reposo: -1, Reconexion: 10 * time.Millisecond},
	}
	if dk != nil {
		l.Docker = dk
	}
	t.Cleanup(l.Cerrar)
	m.ents.AlDestruir = l.Olvidar
	mux := m.mux()
	RegistrarLogs(mux, l)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return m, l, srv
}

func getJSON(t *testing.T, srv *httptest.Server, ruta string, v any) int {
	t.Helper()
	return pedir(t, srv, ruta, v)
}

// esperarLineas espera a que el proceso haya impreso sus tres líneas y estén leídas.
func esperarLineas(t *testing.T, srv *httptest.Server, ruta string, n int) app.RespuestaLogs {
	t.Helper()
	fin := time.Now().Add(5 * time.Second)
	for {
		var r app.RespuestaLogs
		if c := getJSON(t, srv, ruta, &r); c != 200 {
			t.Fatalf("GET %s: %d", ruta, c)
		}
		if len(r.Lineas) >= n {
			return r
		}
		if time.Now().After(fin) {
			t.Fatalf("no llegaron %d líneas: %+v", n, r.Lineas)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestLogsDelEntornoConNivelesMiembrosYFiltros(t *testing.T) {
	m, _, srv := mundoLogs(t, nil)
	for _, base := range []string{rutaEntorno, rutaTablero} { // las dos formas de ruta responden lo mismo
		r := esperarLineas(t, srv, base+"/logs", 3)
		var textos []string
		for _, l := range r.Lineas {
			textos = append(textos, l.Texto)
			if l.Miembro != "per-001" || l.Seq == 0 {
				t.Fatalf("%+v", l)
			}
		}
		if got := strings.Join(textos, "|"); got != "servidor escuchando|ERROR: no se pudo leer la cache|warn: respuesta lenta 500ms" {
			t.Fatalf("%s", got)
		}
		if r.Lineas[0].Nivel != "" || r.Lineas[1].Nivel != logs.NivelError || r.Lineas[2].Nivel != logs.NivelAviso {
			t.Fatalf("niveles resaltados: %+v", r.Lineas)
		}
		if len(r.Miembros) != 1 || r.Miembros[0].Nombre != "per-001" || r.Miembros[0].Tipo != "proceso" || r.Miembros[0].Errores != 1 || r.Miembros[0].Avisos != 1 || r.Miembros[0].Lineas != 3 {
			t.Fatalf("miembros: %+v", r.Miembros)
		}
		if r.Ultimo != r.Lineas[2].Seq {
			t.Fatalf("último %d", r.Ultimo)
		}
	}

	var r app.RespuestaLogs
	getJSON(t, srv, rutaEntorno+"/logs?nivel=error", &r)
	if len(r.Lineas) != 1 || r.Lineas[0].Nivel != logs.NivelError {
		t.Fatalf("nivel=error: %+v", r.Lineas)
	}
	getJSON(t, srv, rutaEntorno+"/logs?nivel=aviso", &r)
	if len(r.Lineas) != 2 {
		t.Fatalf("nivel=aviso incluye errores: %+v", r.Lineas)
	}
	getJSON(t, srv, rutaEntorno+"/logs?miembro=otro", &r)
	if r.Lineas == nil || len(r.Lineas) != 0 {
		t.Fatalf("un miembro que no existe da lista vacía, no null: %+v", r.Lineas)
	}
	getJSON(t, srv, rutaEntorno+"/logs?limite=1", &r)
	if len(r.Lineas) != 1 || !strings.HasPrefix(r.Lineas[0].Texto, "warn") {
		t.Fatalf("limite=1 trae la última: %+v", r.Lineas)
	}
	var primera app.RespuestaLogs
	getJSON(t, srv, rutaEntorno+"/logs", &primera)
	getJSON(t, srv, rutaEntorno+"/logs?desde="+itoa(primera.Lineas[0].Seq), &r)
	if len(r.Lineas) != 2 || r.Lineas[0].Seq != primera.Lineas[1].Seq {
		t.Fatalf("desde: %+v", r.Lineas)
	}

	// Parámetros inválidos y rutas que no existen.
	for _, ruta := range []string{"/logs?nivel=grave", "/logs?desde=-1", "/logs?desde=x", "/logs?limite=0", "/logs?limite=x", "/logs/buscar", "/logs/buscar?q=a&nivel=grave", "/logs/buscar?q=a&limite=0", "/logs/ws?cola=0"} {
		if c := getJSON(t, srv, rutaEntorno+ruta, nil); c != http.StatusBadRequest {
			t.Errorf("%s: %d, quería 400", ruta, c)
		}
	}
	for _, ruta := range []string{"/api/tarjetas/per/PER-999/entorno/logs", "/api/tarjetas/per/PER-999/entorno/logs/buscar?q=x", "/api/tableros/nada/tarjetas/PER-001/entorno/logs"} {
		if c := getJSON(t, srv, ruta, nil); c != http.StatusNotFound {
			t.Errorf("%s: %d, quería 404", ruta, c)
		}
	}
	_ = m
}

// Si el anillo ya descartó líneas posteriores a «desde», la respuesta lo dice.
func TestLogsDelEntornoAvisaDelHuecoConDesde(t *testing.T) {
	_, l, srv := mundoLogs(t, nil)
	l.Config.Lineas = 1 // aún no se pidió nada: el anillo se crea con este tope y solo conserva la última línea
	fin := time.Now().Add(5 * time.Second)
	var r app.RespuestaLogs
	for r.Ultimo < 3 {
		if time.Now().After(fin) {
			t.Fatalf("no llegaron las tres líneas: %+v", r)
		}
		getJSON(t, srv, rutaEntorno+"/logs", &r)
		time.Sleep(20 * time.Millisecond)
	}
	if r.Hueco || r.Primero != 3 || len(r.Lineas) != 1 {
		t.Fatalf("la cola no es una lectura desde: %+v", r)
	}
	getJSON(t, srv, rutaEntorno+"/logs?desde=1", &r)
	if !r.Hueco || r.Primero != 3 || len(r.Lineas) != 1 || r.Lineas[0].Seq != 3 {
		t.Fatalf("falta la línea 2 y no se avisa: %+v", r)
	}
	var continua app.RespuestaLogs // otra variable: «hueco» se omite si es falso y el JSON no pisaría el valor anterior
	getJSON(t, srv, rutaEntorno+"/logs?desde=2", &continua)
	if continua.Hueco || len(continua.Lineas) != 1 {
		t.Fatalf("desde=2 es continuo con la 3: %+v", continua)
	}
}

func itoa(n uint64) string { return strconv.FormatUint(n, 10) }

func TestBuscarEnLosLogsDelEntorno(t *testing.T) {
	_, _, srv := mundoLogs(t, nil)
	esperarLineas(t, srv, rutaEntorno+"/logs", 3)

	var res logs.Resultado
	if c := getJSON(t, srv, rutaEntorno+"/logs/buscar?q=500", &res); c != 200 {
		t.Fatal(c)
	}
	if len(res.Coincidencias) != 1 || res.Coincidencias[0].Linea != 3 || res.Coincidencias[0].Nivel != logs.NivelAviso || res.Coincidencias[0].Miembro != "per-001" || res.Bytes == 0 {
		t.Fatalf("%+v", res)
	}
	// Por defecto no distingue mayúsculas; con sensible=1 sí.
	getJSON(t, srv, rutaEntorno+"/logs/buscar?q=ERROR", &res)
	if len(res.Coincidencias) != 1 {
		t.Fatalf("%+v", res)
	}
	getJSON(t, srv, rutaEntorno+"/logs/buscar?q=error", &res)
	if len(res.Coincidencias) != 1 {
		t.Fatalf("insensible: %+v", res)
	}
	getJSON(t, srv, rutaEntorno+"/logs/buscar?q=error&sensible=1", &res)
	if len(res.Coincidencias) != 0 {
		t.Fatalf("sensible: %+v", res)
	}
	getJSON(t, srv, rutaEntorno+"/logs/buscar?q=servidor&miembro=nadie", &res)
	if len(res.Coincidencias) != 0 || res.Coincidencias == nil {
		t.Fatalf("miembro ajeno: %+v", res)
	}
	getJSON(t, srv, rutaEntorno+"/logs/buscar?q=lenta&nivel=error", &res)
	if len(res.Coincidencias) != 0 {
		t.Fatalf("nivel: %+v", res)
	}
}

type msgWS = MensajeLogs

func dialLogs(t *testing.T, ctx context.Context, srv *httptest.Server, ruta string) *websocket.Conn {
	t.Helper()
	c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+ruta, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.CloseNow() })
	return c
}

func leerWS(t *testing.T, ctx context.Context, c *websocket.Conn) msgWS {
	t.Helper()
	_, b, err := c.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var m msgWS
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("%v: %s", err, b)
	}
	return m
}

func TestWebSocketDeLogsEnVivo(t *testing.T) {
	m, _, srv := mundoLogs(t, nil)
	esperarLineas(t, srv, rutaEntorno+"/logs", 3)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	c := dialLogs(t, ctx, srv, rutaEntorno+"/logs/ws?cola=2")
	ini := leerWS(t, ctx, c)
	if ini.Tipo != "inicio" || len(ini.Lineas) != 2 || ini.Lineas[1].Nivel != logs.NivelAviso || len(ini.Miembros) != 1 || ini.Ultimo != ini.Lineas[1].Seq {
		t.Fatalf("inicio: %+v", ini)
	}

	// Lo que el proceso escribe después llega por lotes, sin repetir lo anterior.
	en := m.get(rutaEntorno)
	logPath := en.Lanzados[0].Log
	f, err := os.OpenFile(logPath, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	f.WriteString("GET /x HTTP/1.1 500\nlinea normal\n")
	var got []logs.Linea
	for len(got) < 2 {
		msg := leerWS(t, ctx, c)
		if msg.Tipo == "lineas" {
			got = append(got, msg.Lineas...)
		}
	}
	if got[0].Seq != ini.Ultimo+1 || got[0].Nivel != logs.NivelError || got[1].Texto != "linea normal" {
		t.Fatalf("%+v", got)
	}

	// Filtro por miembro: otro miembro no recibe nada de este.
	c2 := dialLogs(t, ctx, srv, rutaEntorno+"/logs/ws?miembro=otro&cola=5")
	if ini := leerWS(t, ctx, c2); ini.Tipo != "inicio" || len(ini.Lineas) != 0 {
		t.Fatalf("%+v", ini)
	}
	f.WriteString("para nadie\n")
	lectura := make(chan msgWS, 1)
	go func() {
		_, b, err := c2.Read(ctx)
		if err == nil {
			var m msgWS
			json.Unmarshal(b, &m)
			lectura <- m
		}
	}()
	select {
	case msg := <-lectura:
		if msg.Tipo == "lineas" {
			t.Fatalf("el filtro por miembro dejó pasar líneas: %+v", msg)
		}
	case <-time.After(400 * time.Millisecond):
	}

	// Con nivel=error solo llegan errores.
	c3 := dialLogs(t, ctx, srv, rutaEntorno+"/logs/ws?nivel=error&cola=5")
	ini3 := leerWS(t, ctx, c3)
	if len(ini3.Lineas) != 2 { // el ERROR y el 500 de arriba
		t.Fatalf("%+v", ini3.Lineas)
	}
	f.WriteString("otra normal\nPANIC otra vez\n")
	for {
		msg := leerWS(t, ctx, c3)
		if msg.Tipo != "lineas" {
			continue
		}
		if len(msg.Lineas) != 1 || msg.Lineas[0].Texto != "PANIC otra vez" {
			t.Fatalf("%+v", msg.Lineas)
		}
		break
	}
}

func TestWebSocketDeLogsOrigenYTarjeta(t *testing.T) {
	_, _, srv := mundoLogs(t, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	u := "ws" + strings.TrimPrefix(srv.URL, "http") + rutaEntorno + "/logs/ws"
	_, res, err := websocket.Dial(ctx, u, &websocket.DialOptions{HTTPHeader: http.Header{"Origin": {"https://evil.example"}}})
	if err == nil || res == nil || res.StatusCode != http.StatusForbidden {
		t.Fatalf("un origen ajeno debe ser 403: %v %v", err, res)
	}
	_, res, err = websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+"/api/tarjetas/per/PER-999/entorno/logs/ws", nil)
	if err == nil || res == nil || res.StatusCode != http.StatusNotFound {
		t.Fatalf("una tarjeta que no existe debe ser 404: %v %v", err, res)
	}
	_, res, err = websocket.Dial(ctx, u+"?nivel=grave", nil)
	if err == nil || res == nil || res.StatusCode != http.StatusBadRequest {
		t.Fatalf("un nivel inválido debe ser 400: %v %v", err, res)
	}
}

func TestLogsDeContenedoresPorEtiquetaYFiltroPorMiembro(t *testing.T) {
	dk := &dockerLogsFalso{
		contenedor: []docker.Contenedor{{ID: idContenedor, Names: []string{"/per-001-db-1"}}},
		log:        "2026-10-12T10:00:00.000000001Z database system is ready\n2026-10-12T10:00:01.000000001Z ERROR: relation \"x\" does not exist\n",
	}
	_, _, srv := mundoLogs(t, dk)
	r := esperarLineas(t, srv, rutaEntorno+"/logs?miembro=per-001-db-1", 2)
	if r.Lineas[1].Nivel != logs.NivelError || r.Lineas[0].Hora.IsZero() {
		t.Fatalf("%+v", r.Lineas)
	}
	if len(r.Miembros) != 2 {
		t.Fatalf("el proceso y el contenedor: %+v", r.Miembros)
	}
	var db *logs.Miembro
	for i := range r.Miembros {
		if r.Miembros[i].Nombre == "per-001-db-1" {
			db = &r.Miembros[i]
		}
	}
	if db == nil || db.Origen != logs.FuenteDocker || db.Tipo != domain.MiembroContenedor || db.Errores != 1 {
		t.Fatalf("%+v", r.Miembros)
	}
	dk.mu.Lock()
	et := dk.etiquetas
	dk.mu.Unlock()
	if len(et) != 1 || et[0] != docker.EtiquetaTarjeta+"=PER-001" {
		t.Fatalf("solo los contenedores de la tarjeta: %v", et)
	}
	// Sin filtro se ven los dos miembros mezclados, y se busca en el contenedor.
	all := esperarLineas(t, srv, rutaEntorno+"/logs", 5)
	nombres := map[string]bool{}
	for _, l := range all.Lineas {
		nombres[l.Miembro] = true
	}
	if !nombres["per-001"] || !nombres["per-001-db-1"] {
		t.Fatalf("%v", nombres)
	}
	var res logs.Resultado
	getJSON(t, srv, rutaEntorno+"/logs/buscar?q=does+not+exist", &res)
	if len(res.Coincidencias) != 1 || res.Coincidencias[0].Miembro != "per-001-db-1" || res.Coincidencias[0].Linea != 0 {
		t.Fatalf("%+v", res)
	}
}

// Sin Docker un entorno de proceso sigue dando sus logs y no recibe avisos. El
// aviso de un entorno con compose y Docker caído se prueba en app
// (TestFuentesAvisaDeDockerSoloConCompose): por HTTP no hay forma de levantar
// un compose sin Docker.
func TestLogsSinDockerNoEsErrorEnEntornoDeProceso(t *testing.T) {
	dk := &dockerLogsFalso{err: &docker.SinDocker{Motivo: "Docker no responde (prueba)"}}
	_, _, srv := mundoLogs(t, dk)
	r := esperarLineas(t, srv, rutaEntorno+"/logs", 3)
	if len(r.Avisos) != 0 {
		t.Fatalf("un entorno de proceso no necesita Docker: %v", r.Avisos)
	}
}

// Solo se leen los *.log regulares de la carpeta de estado del entorno: un
// symlink dentro de ella no saca archivos de otro lado.
func TestLogsNoSiguenSymlinksNiSalenDeLaCarpetaDeEstado(t *testing.T) {
	m, _, srv := mundoLogs(t, nil)
	dir := filepath.Join(m.estados, "personal", "per-001")
	secreto := filepath.Join(t.TempDir(), "secreto.txt")
	if err := os.WriteFile(secreto, []byte("SECRETO-DE-OTRO-LADO\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secreto, filepath.Join(dir, "fuga.log")); err != nil {
		t.Skip("sin symlinks: " + err.Error())
	}
	esperarLineas(t, srv, rutaEntorno+"/logs", 3)
	var res logs.Resultado
	getJSON(t, srv, rutaEntorno+"/logs/buscar?q=SECRETO", &res)
	var r app.RespuestaLogs
	getJSON(t, srv, rutaEntorno+"/logs", &r)
	for _, l := range r.Lineas {
		if strings.Contains(l.Texto, "SECRETO") {
			t.Fatalf("se leyó un archivo de fuera: %+v", l)
		}
	}
	if len(res.Coincidencias) != 0 {
		t.Fatalf("se buscó en un archivo de fuera: %+v", res)
	}
	for _, mi := range r.Miembros {
		if mi.Nombre == "fuga" {
			t.Fatalf("el symlink no es un miembro: %+v", r.Miembros)
		}
	}
}

func TestLogsSigueDisponiblesTrasApagarYDesaparecenAlDestruir(t *testing.T) {
	m, _, srv := mundoLogs(t, nil)
	antes := esperarLineas(t, srv, rutaEntorno+"/logs", 3)
	if c, _, cuerpo := m.post(rutaEntorno+"/down", ""); c != 200 {
		t.Fatalf("down: %d %s", c, cuerpo)
	}
	// Apagado: el entorno ya no declara lanzados, pero sus logs siguen en disco y se
	// leen, con el mismo miembro y sin que el historial vuelva a entrar como nuevo.
	var r app.RespuestaLogs
	for i := 0; i < 6; i++ { // varias lecturas: cada una reevalúa las fuentes
		time.Sleep(40 * time.Millisecond)
		r = esperarLineas(t, srv, rutaEntorno+"/logs", 3)
	}
	if len(r.Lineas) != len(antes.Lineas) || r.Ultimo != antes.Ultimo {
		t.Fatalf("tras apagar el historial se repitió: antes %+v, después %+v", antes.Lineas, r.Lineas)
	}
	for i, l := range r.Lineas {
		if l != antes.Lineas[i] {
			t.Fatalf("la línea %d cambió tras apagar: %+v vs %+v", i, antes.Lineas[i], l)
		}
	}
	if len(r.Miembros) != 1 || r.Miembros[0].Nombre != "per-001" || r.Miembros[0].Lineas != 3 {
		t.Fatalf("el miembro cambió al apagar: %+v", r.Miembros)
	}
	var filtrado app.RespuestaLogs
	getJSON(t, srv, rutaEntorno+"/logs?miembro=per-001", &filtrado)
	if len(filtrado.Lineas) != 3 {
		t.Fatalf("el filtro por miembro tras apagar: %+v", filtrado.Lineas)
	}
	var res logs.Resultado
	getJSON(t, srv, rutaEntorno+"/logs/buscar?q=500ms", &res)
	if len(res.Coincidencias) != 1 {
		t.Fatalf("la búsqueda tras apagar: %+v", res)
	}
	if c, _, cuerpo := m.post(rutaEntorno+"/destroy", ""); c != 200 {
		t.Fatalf("destroy: %d %s", c, cuerpo)
	}
	var tras app.RespuestaLogs
	getJSON(t, srv, rutaEntorno+"/logs", &tras)
	if len(tras.Lineas) != 0 || len(tras.Miembros) != 0 {
		t.Fatalf("destroy borró los logs y la copia en memoria: %+v", tras)
	}
}
