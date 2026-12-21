package entornoapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/adapters/docker"
	"github.com/antoniojosev/amnesia/internal/adapters/docker/falso"
	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/entorno/inspector"
	"github.com/antoniojosev/amnesia/internal/entorno/manifiesto"
	puertosentorno "github.com/antoniojosev/amnesia/internal/entorno/puertos"
)

const rutaInspector = rutaEntorno + "/inspector"

// mundoInspector es un mundo con el proxy del daemon y el inspector delante de
// una app de verdad (un eco), y las rutas del inspector montadas.
type mundoInspector struct {
	*mundo
	insp *inspector.Inspector
	dmn  *httptest.Server // «el daemon»: proxy del entorno o, si no lo atiende, el mux de la API
}

func montarInspector(t *testing.T) *mundoInspector {
	t.Helper()
	m := montarMundo(t)
	appSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "text/plain")
		w.WriteHeader(http.StatusAccepted)
		fmt.Fprintf(w, "%s %s body=%s", r.Method, r.URL.RequestURI(), b)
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

	mux := m.mux()
	RegistrarInspector(mux, &app.InspectorEntorno{Trabajo: m.tr, Inspector: insp})
	dmn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if px.Atiende(r) {
			px.ServeHTTP(w, r)
			return
		}
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(dmn.Close)
	return &mundoInspector{mundo: m, insp: insp, dmn: dmn}
}

// api hace una petición a la API del daemon y devuelve el estado y el cuerpo.
func (m *mundoInspector) api(metodo, ruta, cuerpo string) (int, []byte) {
	m.t.Helper()
	var body io.Reader
	if cuerpo != "" {
		body = strings.NewReader(cuerpo)
	}
	req, err := http.NewRequest(metodo, m.dmn.URL+ruta, body)
	if err != nil {
		m.t.Fatal(err)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		m.t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, b
}

func (m *mundoInspector) apiJSON(metodo, ruta, cuerpo string, v any) int {
	m.t.Helper()
	c, b := m.api(metodo, ruta, cuerpo)
	if v != nil && c == 200 {
		if err := json.Unmarshal(b, v); err != nil {
			m.t.Fatalf("%s %s: %v: %s", metodo, ruta, err, b)
		}
	}
	return c
}

// viaProxy hace una petición a la app del entorno por <slug>.localhost.
func (m *mundoInspector) viaProxy(metodo, ruta string, cab map[string]string, cuerpo string) (int, string) {
	m.t.Helper()
	req, _ := http.NewRequest(metodo, m.dmn.URL+ruta, strings.NewReader(cuerpo))
	req.Host = "per-001.localhost"
	for k, v := range cab {
		req.Header.Set(k, v)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		m.t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(b)
}

func TestInspectorFlujoCompletoPorAPI(t *testing.T) {
	m := montarInspector(t)
	for _, base := range []string{rutaEntorno, rutaTablero} { // las dos formas de ruta responden lo mismo
		var st app.EstadoInspector
		if c := m.apiJSON("GET", base+"/inspector", "", &st); c != 200 || st.Activo || st.Total != 0 || st.MaxCuerpo != inspector.MaxCuerpo {
			t.Fatalf("estado inicial: %d %+v", c, st)
		}
		if st.WebhooksURL != "http://127.0.0.1:9810/e/per-001/_amnesia/webhooks" {
			t.Fatalf("la dirección del receptor: %q", st.WebhooksURL)
		}
	}

	// Apagado, no guarda.
	m.viaProxy("GET", "/antes", nil, "")
	var pg inspector.Pagina
	if c := m.apiJSON("GET", rutaInspector+"/peticiones", "", &pg); c != 200 || len(pg.Peticiones) != 0 {
		t.Fatalf("apagado no guarda: %d %+v", c, pg)
	}

	var st app.EstadoInspector
	if c := m.apiJSON("PUT", rutaInspector, `{"activo":true}`, &st); c != 200 || !st.Activo {
		t.Fatalf("activar: %d %+v", c, st)
	}
	if c, cuerpo := m.viaProxy("POST", "/api/pedidos?token=abc&n=1", map[string]string{"Authorization": "Bearer real", "Content-Type": "application/json"}, `{"x":1}`); c != 202 || !strings.Contains(cuerpo, `body={"x":1}`) {
		t.Fatalf("la app responde por el proxy: %d %s", c, cuerpo)
	}
	m.viaProxy("GET", "/otra", nil, "")

	if c := m.apiJSON("GET", rutaTablero+"/inspector/peticiones?limite=1", "", &pg); c != 200 || len(pg.Peticiones) != 1 || pg.Siguiente == 0 || pg.Peticiones[0].Ruta != "/otra" {
		t.Fatalf("lista paginada: %d %+v", c, pg)
	}
	var post inspector.Pagina
	if c := m.apiJSON("GET", rutaInspector+"/peticiones?metodo=post&estado=2xx&q=pedidos", "", &post); c != 200 || len(post.Peticiones) != 1 {
		t.Fatalf("filtros: %d %+v", c, post)
	}
	if strings.Contains(post.Peticiones[0].Ruta, "abc") {
		t.Fatalf("el token de la consulta sale tapado: %q", post.Peticiones[0].Ruta)
	}

	var d inspector.Detalle
	id := post.Peticiones[0].ID
	if c := m.apiJSON("GET", fmt.Sprintf("%s/peticiones/%d", rutaTablero+"/inspector", id), "", &d); c != 200 {
		t.Fatalf("detalle: %d", c)
	}
	if d.ReqCuerpo.Texto != `{"x":1}` || d.RespCuerpo.Texto != `POST /api/pedidos?token=abc&n=1 body={"x":1}` || d.Estado != 202 {
		t.Fatalf("detalle: %+v", d)
	}
	if d.ReqCabeceras.Get("Authorization") != "Bearer ••••••" {
		t.Fatalf("la API enmascara las cabeceras sensibles: %v", d.ReqCabeceras)
	}

	// Repetir da la misma respuesta (y llevó el token real a la app).
	var rep inspector.Repeticion
	if c := m.apiJSON("POST", fmt.Sprintf("%s/peticiones/%d/repetir", rutaInspector, id), "", &rep); c != 200 {
		t.Fatalf("repetir: %d", c)
	}
	if !rep.Igual || rep.Estado != 202 || rep.RepetidaDe != id || rep.RespCuerpo.Texto != d.RespCuerpo.Texto {
		t.Fatalf("repetir da la misma respuesta: %+v", rep)
	}
	var rd inspector.Detalle
	m.apiJSON("GET", fmt.Sprintf("%s/peticiones/%d", rutaInspector, rep.ID), "", &rd)
	if rd.Origen != inspector.OrigenRepetida {
		t.Fatalf("la repetición queda guardada: %+v", rd)
	}

	// Limpiar.
	var borr map[string]int64
	if c := m.apiJSON("DELETE", rutaInspector+"/peticiones", "", &borr); c != 200 || borr["borradas"] != 3 {
		t.Fatalf("limpiar: %d %v", c, borr)
	}
	m.apiJSON("GET", rutaInspector, "", &st)
	if st.Total != 0 || !st.Activo {
		t.Fatalf("%+v", st)
	}
	// Apagar.
	if c := m.apiJSON("PUT", rutaInspector, `{"activo":false}`, &st); c != 200 || st.Activo {
		t.Fatalf("apagar: %d %+v", c, st)
	}
}

func TestInspectorWebhooksPorAPI(t *testing.T) {
	m := montarInspector(t)
	// El receptor, por prefijo (la forma de la URL que reciben los entornos).
	c, b := m.api("POST", "/e/per-001/_amnesia/webhooks/stripe", `{"evento":"pago"}`)
	if c != 200 || !strings.Contains(string(b), `"recibido":true`) {
		t.Fatalf("el receptor responde: %d %s", c, b)
	}
	var pg inspector.Pagina
	if c := m.apiJSON("GET", rutaInspector+"/peticiones?origen=webhook", "", &pg); c != 200 || len(pg.Peticiones) != 1 || pg.Peticiones[0].Webhook != "stripe" {
		t.Fatalf("%d %+v", c, pg)
	}
	id := pg.Peticiones[0].ID
	// Sin ruta de reenvío, 400; con ruta, llega a la app.
	if c, _ := m.api("POST", fmt.Sprintf("%s/peticiones/%d/repetir", rutaInspector, id), ""); c != 400 {
		t.Fatalf("sin ruta: %d", c)
	}
	var rep inspector.Repeticion
	if c := m.apiJSON("POST", fmt.Sprintf("%s/peticiones/%d/repetir", rutaInspector, id), `{"ruta":"/hooks/stripe"}`, &rep); c != 200 {
		t.Fatalf("reenviar: %d", c)
	}
	if rep.Estado != 202 || rep.RespCuerpo.Texto != `POST /hooks/stripe body={"evento":"pago"}` {
		t.Fatalf("%+v", rep)
	}
	if c, _ := m.api("POST", fmt.Sprintf("%s/peticiones/%d/repetir", rutaInspector, id), `{"ruta":"/_amnesia/webhooks/otro"}`); c != 400 {
		t.Fatalf("la ruta de amnesia no es de la app: %d", c)
	}
}

func TestInspectorErroresDeLaAPI(t *testing.T) {
	m := montarInspector(t)
	casos := []struct {
		metodo, ruta, cuerpo string
		quiero               int
	}{
		{"GET", "/api/tarjetas/per/NO-999/entorno/inspector", "", 404},
		{"GET", "/api/tarjetas/nada/PER-001/entorno/inspector", "", 404},
		{"PUT", rutaInspector, `{}`, 400},
		{"PUT", rutaInspector, `{"activo":"si"}`, 400},
		{"PUT", rutaInspector, `{"activo":true,"otro":1}`, 400},
		{"PUT", rutaInspector, ``, 400},
		{"GET", rutaInspector + "/peticiones?limite=0", "", 400},
		{"GET", rutaInspector + "/peticiones?antes=x", "", 400},
		{"GET", rutaInspector + "/peticiones?metodo=GET%3BDROP", "", 400},
		{"GET", rutaInspector + "/peticiones?estado=abc", "", 400},
		{"GET", rutaInspector + "/peticiones?estado=600", "", 400},
		{"GET", rutaInspector + "/peticiones?origen=otro", "", 400},
		{"GET", rutaInspector + "/peticiones/abc", "", 400},
		{"GET", rutaInspector + "/peticiones/0", "", 400},
		{"GET", rutaInspector + "/peticiones/777", "", 404},
		{"POST", rutaInspector + "/peticiones/777/repetir", "", 404},
		{"POST", rutaInspector + "/peticiones/777/repetir", `{"mal":1}`, 400},
		{"GET", "/api/tarjetas/per/NO-999/entorno/inspector/peticiones", "", 404},
	}
	for _, c := range casos {
		if got, b := m.api(c.metodo, c.ruta, c.cuerpo); got != c.quiero {
			t.Errorf("%s %s %q: %d (%s), quiero %d", c.metodo, c.ruta, c.cuerpo, got, b, c.quiero)
		}
	}
}

func TestInspectorRepetirConCuerpoTruncadoEs409(t *testing.T) {
	m := montarInspector(t)
	m.apiJSON("PUT", rutaInspector, `{"activo":true}`, nil)
	m.viaProxy("POST", "/grande", nil, strings.Repeat("a", inspector.MaxCuerpo+1))
	var pg inspector.Pagina
	m.apiJSON("GET", rutaInspector+"/peticiones", "", &pg)
	if len(pg.Peticiones) != 1 {
		t.Fatalf("%+v", pg)
	}
	var d inspector.Detalle
	m.apiJSON("GET", fmt.Sprintf("%s/peticiones/%d", rutaInspector, pg.Peticiones[0].ID), "", &d)
	if d.Repetible || !d.ReqCuerpo.Truncado {
		t.Fatalf("%+v", d)
	}
	if c, _ := m.api("POST", fmt.Sprintf("%s/peticiones/%d/repetir", rutaInspector, pg.Peticiones[0].ID), ""); c != 409 {
		t.Fatalf("repetir con el cuerpo truncado: %d", c)
	}
}

// Las cabeceras que se aportan al repetir se validan antes de enviar nada.
func TestInspectorRepetirValidaLasCabecerasAportadas(t *testing.T) {
	m := montarInspector(t)
	m.apiJSON("PUT", rutaInspector, `{"activo":true}`, nil)
	m.viaProxy("GET", "/a", map[string]string{"Authorization": "Bearer real"}, "")
	var pg inspector.Pagina
	m.apiJSON("GET", rutaInspector+"/peticiones", "", &pg)
	repetir := fmt.Sprintf("%s/peticiones/%d/repetir", rutaInspector, pg.Peticiones[0].ID)
	for _, mala := range []string{
		`{"cabeceras":{"X A":"v"}}`,
		`{"cabeceras":{"X-A":"v\r\nX-B: w"}}`,
	} {
		if c, b := m.api("POST", repetir, mala); c != 400 {
			t.Errorf("%s: %d %s", mala, c, b)
		}
	}
	var rep inspector.Repeticion
	if c := m.apiJSON("POST", repetir, `{"cabeceras":{"Authorization":"Bearer otro"}}`, &rep); c != 200 || !rep.Igual || len(rep.CabecerasOmitidas) != 0 {
		t.Fatalf("repetir con una cabecera aportada: %d %+v", c, rep)
	}
}

func TestInspectorUnEntornoSinPuertoNoSeRepite(t *testing.T) {
	m := montarInspector(t)
	m.apiJSON("PUT", rutaInspector, `{"activo":true}`, nil)
	m.viaProxy("GET", "/a", nil, "")
	var pg inspector.Pagina
	m.apiJSON("GET", rutaInspector+"/peticiones", "", &pg)
	m.insp.Proxy = &puertosentorno.Proxy{} // el entorno ya no tiene destino
	if c, _ := m.api("POST", fmt.Sprintf("%s/peticiones/%d/repetir", rutaInspector, pg.Peticiones[0].ID), ""); c != 409 {
		t.Fatalf("sin destino: %d", c)
	}
}

// El entorno que amnesia lanza recibe la dirección del receptor de webhooks como
// variable, sea proceso o receta; apagado el receptor, no.
func TestWebhooksURLSeInyectaEnProcesoYReceta(t *testing.T) {
	const esperada = "http://127.0.0.1:9810/e/per-001/_amnesia/webhooks"
	for _, activo := range []bool{true, false} {
		t.Run(fmt.Sprintf("proceso webhooks=%v", activo), func(t *testing.T) {
			m := montarMundo(t)
			m.ents.Webhooks = activo
			m.manifiesto(manifiesto.Manifiesto{
				Nivel:   manifiesto.NivelProceso,
				Comando: `sh -c 'echo "webhooks=[$AMNESIA_WEBHOOKS_URL]"; exec sleep 300'`,
			})
			if c, _, cuerpo := m.post(rutaEntorno+"/up", `{"esperar":false}`); c != 200 {
				t.Fatalf("up: %d %s", c, cuerpo)
			}
			quiero := "webhooks=[]"
			if activo {
				quiero = "webhooks=[" + esperada + "]"
			}
			esperarEnArchivo(t, filepath.Join(m.dirEstado(), "proceso.log"), quiero)
		})
		t.Run(fmt.Sprintf("receta webhooks=%v", activo), func(t *testing.T) {
			m := montarMundo(t)
			m.ents.Webhooks = activo
			script := "#!/bin/sh\ncase \"$1\" in\n up) echo \"webhooks=[$AMNESIA_WEBHOOKS_URL]\";;\n status) exit 3;;\nesac\n"
			if err := os.WriteFile(filepath.Join(m.wt, "receta.sh"), []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}
			m.receta(nil)
			if c, _, cuerpo := m.post(rutaEntorno+"/up", `{"esperar":false}`); c != 200 {
				t.Fatalf("up: %d %s", c, cuerpo)
			}
			quiero := "webhooks=[]"
			if activo {
				quiero = "webhooks=[" + esperada + "]"
			}
			esperarEnArchivo(t, filepath.Join(m.dirEstado(), "receta.log"), quiero)
		})
	}
}

// dockerCapturaEnv es un Docker que anota el Env con el que se levanta cada proyecto.
type dockerCapturaEnv struct {
	docker.Motor
	mu   sync.Mutex
	envs [][]string
}

func (d *dockerCapturaEnv) Up(ctx context.Context, o docker.Orden, servicios []string) error {
	d.mu.Lock()
	d.envs = append(d.envs, slices.Clone(o.Env))
	d.mu.Unlock()
	return d.Motor.Up(ctx, o, servicios)
}

func (d *dockerCapturaEnv) visto() [][]string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.envs)
}

// En compose la variable llega a la interpolación (${AMNESIA_WEBHOOKS_URL}) y
// solo con el receptor activo.
func TestWebhooksURLSeInyectaEnCompose(t *testing.T) {
	const esperada = "AMNESIA_WEBHOOKS_URL=http://127.0.0.1:9810/e/per-001/_amnesia/webhooks"
	for _, activo := range []bool{true, false} {
		t.Run(fmt.Sprintf("webhooks=%v", activo), func(t *testing.T) {
			m := montarMundo(t)
			dk := &dockerCapturaEnv{Motor: falso.NuevoDocker()}
			m.dk = dk
			m.ents.Cerrar()
			m.ents = m.nuevosEntornos()
			m.ents.Webhooks = activo
			m.tr.Entornos = m.ents
			m.srv.Close()
			m.srv = httptest.NewServer(m.mux())
			if err := os.WriteFile(filepath.Join(m.wt, "compose.yaml"), []byte(composePrueba), 0o644); err != nil {
				t.Fatal(err)
			}
			m.manifiesto(manifiesto.Manifiesto{Nivel: manifiesto.NivelCompose, Compose: manifiesto.Lista{"compose.yaml"}})
			if c, en, cuerpo := m.post(rutaEntorno+"/up", `{"esperar":true}`); c != 200 || en.Estado != domain.EntornoListo {
				t.Fatalf("up: %d %s", c, cuerpo)
			}
			envs := dk.visto()
			if len(envs) == 0 {
				t.Fatal("compose no se levantó")
			}
			for _, env := range envs {
				if slices.Contains(env, esperada) != activo {
					t.Fatalf("webhooks=%v: Env de compose %v", activo, env)
				}
			}
		})
	}
}

func esperarEnArchivo(t *testing.T, ruta, texto string) {
	t.Helper()
	fin := time.Now().Add(10 * time.Second)
	for {
		b, _ := os.ReadFile(ruta)
		if bytes.Contains(b, []byte(texto)) {
			return
		}
		if time.Now().After(fin) {
			t.Fatalf("%s no contiene %q: %q", ruta, texto, b)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
