package entornoapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/entorno/lan"
	"github.com/antoniojosev/amnesia/internal/entorno/manifiesto"
	"github.com/coder/websocket"
)

const (
	rutaRed        = rutaEntorno + "/red"
	rutaRedTablero = rutaTablero + "/red"
)

// mundoRed es un mundo con la exposición en la red local montada; escucha en
// loopback porque en la máquina de pruebas no hay por qué haber red local.
type mundoRed struct {
	*mundo
	red *app.RedEntorno
}

func montarRedPrueba(t *testing.T, permitida bool) *mundoRed {
	t.Helper()
	m := montarMundo(t)
	g := &lan.Gestor{IP: func() (string, error) { return "127.0.0.1", nil }}
	red := &app.RedEntorno{Trabajo: m.tr, Gestor: g, Permitida: permitida}
	m.ents.AlApagar = red.Apagar
	m.tr.RedDe = red.RedDe
	t.Cleanup(red.Cerrar)
	mr := &mundoRed{mundo: m, red: red}
	m.srv.Close()
	m.srv = httptest.NewServer(mr.mux())
	return mr
}

func (m *mundoRed) mux() *http.ServeMux {
	mux := m.mundo.mux()
	RegistrarRed(mux, m.red)
	return mux
}

// pedirRed hace la petición y devuelve estado y cuerpo.
func (m *mundoRed) pedirRed(metodo, ruta string) (int, []byte) {
	m.t.Helper()
	req, _ := http.NewRequest(metodo, m.srv.URL+ruta, nil)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		m.t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, b
}

func (m *mundoRed) respuestaRed(metodo, ruta string) (int, app.RespuestaRed, string) {
	m.t.Helper()
	c, b := m.pedirRed(metodo, ruta)
	var r app.RespuestaRed
	if c == 200 {
		if err := json.Unmarshal(b, &r); err != nil {
			m.t.Fatalf("%s %s: %v: %s", metodo, ruta, err, b)
		}
	}
	return c, r, string(b)
}

// levantarApp lanza el entorno de la tarjeta y deja en su puerto una app de
// verdad (un eco), como la que correría el comando del manifiesto.
func (m *mundoRed) levantarApp() (puerto int, ecos *int) {
	m.t.Helper()
	ecos = new(int)
	puerto = m.levantarAppCon(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*ecos++
		fmt.Fprintf(w, "backend %s", r.URL.RequestURI())
	}))
	return puerto, ecos
}

// levantarAppCon es levantarApp con la app que se quiera en el puerto del entorno.
func (m *mundoRed) levantarAppCon(h http.Handler) (puerto int) {
	m.t.Helper()
	m.manifiesto(manifiesto.Manifiesto{Nivel: manifiesto.NivelProceso, Comando: `sh -c 'exec sleep 300'`})
	c, en, cuerpo := m.post(rutaEntorno+"/up", "")
	if c != 200 || en.App == nil {
		m.t.Fatalf("up: %d %s", c, cuerpo)
	}
	puerto = en.App.Puerto
	l, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", puerto))
	if err != nil {
		m.t.Fatalf("el puerto %d de la app debía estar libre: %v", puerto, err)
	}
	srv := &http.Server{Handler: h}
	go srv.Serve(l)
	m.t.Cleanup(func() { srv.Close() })
	return puerto
}

func texto(t *testing.T, res *http.Response) string {
	t.Helper()
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return string(b)
}

// Sin permitir_red no se expone nada: POST es 403 con cómo activarlo, y no se
// abre ningún listener.
func TestRedSinPermitirRed(t *testing.T) {
	m := montarRedPrueba(t, false)
	m.levantarApp()
	for _, base := range []string{rutaRed, rutaRedTablero} { // las dos formas de ruta responden lo mismo
		c, cuerpo := m.pedirRed("POST", base)
		var e map[string]any
		_ = json.Unmarshal(cuerpo, &e)
		if c != http.StatusForbidden || e["permitida"] != false || !strings.Contains(fmt.Sprint(e["ayuda"]), "allow_network: true") {
			t.Fatalf("POST %s sin permitir_red: %d %s", base, c, cuerpo)
		}
		c2, r, cuerpo2 := m.respuestaRed("GET", base)
		if c2 != 200 || r.Permitida || r.Activa || r.URL != "" || r.Motivo == "" || r.Ayuda == "" {
			t.Fatalf("GET %s: %d %s", base, c2, cuerpo2)
		}
	}
	if c, _ := m.pedirRed("GET", rutaRed+"/qr.png"); c != http.StatusNotFound {
		t.Errorf("qr sin exposición: %d", c)
	}
	if en := m.get(rutaEntorno); en.Red != nil {
		t.Errorf("sin exposición no hay red en el entorno: %+v", en.Red)
	}
}

// El flujo completo: levantar el entorno, exponerlo, llegar al backend con el
// token, sin token 401, el QR, y apagar con el entorno.
func TestRedFlujoCompleto(t *testing.T) {
	m := montarRedPrueba(t, true)

	// Sin app en marcha no hay qué exponer.
	c, cuerpo := m.pedirRed("POST", rutaRed)
	if c != http.StatusConflict || !strings.Contains(string(cuerpo), "no hay una app en marcha") {
		t.Fatalf("sin app: %d %s", c, cuerpo)
	}
	if r := m.red.Gestor.Estado("per/PER-001"); r.Activa {
		t.Fatal("sin app no se abre ningún listener")
	}

	_, ecos := m.levantarApp()
	if c, r, cuerpo := m.respuestaRed("GET", rutaRed); c != 200 || !r.Permitida || r.Activa {
		t.Fatalf("antes de exponer: %d %s", c, cuerpo)
	}
	c, r, cuerpoJSON := m.respuestaRed("POST", rutaRed)
	if c != 200 || !r.Activa || r.IP != "127.0.0.1" || r.Puerto == 0 || !r.TokenPendiente || !strings.HasPrefix(r.URL, r.Direccion+"/?"+lan.ParamToken+"=") {
		t.Fatalf("POST: %d %s", c, cuerpoJSON)
	}
	if r.QR != rutaRed+"/qr.png" {
		t.Errorf("la ruta del QR: %q", r.QR)
	}
	if c, r2, _ := m.respuestaRed("GET", rutaRedTablero); c != 200 || r2.QR != rutaRedTablero+"/qr.png" || r2.URL != r.URL {
		t.Errorf("GET por tablero: %d %+v", c, r2)
	}

	// Sin token: 401, y el backend no se entera.
	res, err := http.Get(r.Direccion + "/api/datos")
	if err != nil {
		t.Fatal(err)
	}
	if res.StatusCode != http.StatusUnauthorized || *ecos != 0 {
		t.Fatalf("sin token: %d, el backend recibió %d", res.StatusCode, *ecos)
	}
	res.Body.Close()

	// El QR dibuja la URL con el token.
	c, qr := m.pedirRed("GET", rutaRed+"/qr.png")
	img, err := png.Decode(bytes.NewReader(qr))
	if c != 200 || err != nil || img.Bounds().Dx() != img.Bounds().Dy() {
		t.Fatalf("qr: %d %v", c, err)
	}
	if esperado, _ := lan.QRPNG(r.URL); !bytes.Equal(qr, esperado) {
		t.Error("el QR no es el de la URL con token")
	}

	// Con el token, llega al backend del entorno (como lo haría la app del teléfono).
	res, err = http.Get(r.URL)
	if err != nil {
		t.Fatal(err)
	}
	sesion := res.Header.Get(lan.CabeceraSesion)
	if got := texto(t, res); res.StatusCode != 200 || got != "backend /" || sesion == "" {
		t.Fatalf("con token: %d %q", res.StatusCode, got)
	}
	// El mismo token otra vez: 401. El QR ya no sirve.
	if res, _ := http.Get(r.URL); res.StatusCode != http.StatusUnauthorized {
		t.Errorf("token reutilizado: %d", res.StatusCode)
	}
	if c, _ := m.pedirRed("GET", rutaRed+"/qr.png"); c != http.StatusGone {
		t.Errorf("qr con el token gastado: %d", c)
	}
	if _, r2, _ := m.respuestaRed("GET", rutaRed); !r2.Activa || r2.TokenPendiente || r2.URL != "" || r2.Sesiones != 1 || r2.QR != "" {
		t.Errorf("tras gastar el token: %+v", r2)
	}
	// La proyección del entorno dice que está expuesto, sin token.
	en := m.get(rutaEntorno)
	if en.Red == nil || !en.Red.Activa || en.Red.Direccion != r.Direccion {
		t.Fatalf("entorno.red: %+v", en.Red)
	}
	if b, _ := json.Marshal(en); strings.Contains(string(b), lan.ParamToken) || strings.Contains(string(b), sesion) {
		t.Errorf("la proyección del entorno no lleva token: %s", b)
	}

	// Renovar da otro token para otro dispositivo.
	c, r3, cuerpoJSON := m.respuestaRed("POST", rutaRed)
	if c != 200 || r3.Puerto != r.Puerto || !r3.TokenPendiente || r3.URL == r.URL {
		t.Fatalf("renovar: %d %s", c, cuerpoJSON)
	}
	if c, _ := m.pedirRed("GET", rutaRed+"/qr.png"); c != 200 {
		t.Errorf("qr con token nuevo: %d", c)
	}

	// Se apaga con el entorno.
	if c, _, cuerpo := m.post(rutaEntorno+"/down", ""); c != 200 {
		t.Fatalf("down: %d %s", c, cuerpo)
	}
	if _, err := (&http.Client{Timeout: 2 * time.Second}).Get(r3.URL); err == nil {
		t.Error("el listener de la red local sigue abierto tras apagar el entorno")
	}
	if _, r4, _ := m.respuestaRed("GET", rutaRed); r4.Activa || r4.URL != "" {
		t.Errorf("tras down: %+v", r4)
	}
	if en := m.get(rutaEntorno); en.Red != nil {
		t.Errorf("tras down el entorno no está expuesto: %+v", en.Red)
	}
}

// DELETE retira la exposición y es idempotente; destroy también la cierra.
func TestRedRetirarYDestruir(t *testing.T) {
	m := montarRedPrueba(t, true)
	m.levantarApp()
	_, r, _ := m.respuestaRed("POST", rutaRed)
	if c, r2, _ := m.respuestaRed("DELETE", rutaRed); c != 200 || r2.Activa {
		t.Fatalf("DELETE: %d %+v", c, r2)
	}
	if c, r2, _ := m.respuestaRed("DELETE", rutaRed); c != 200 || r2.Activa {
		t.Fatalf("DELETE repetido: %d %+v", c, r2)
	}
	if _, err := (&http.Client{Timeout: 2 * time.Second}).Get(r.URL); err == nil {
		t.Error("el listener sigue abierto tras DELETE")
	}
	// Otra vez expuesto, y destroy lo cierra.
	_, r, _ = m.respuestaRed("POST", rutaRed)
	if c, _, cuerpo := m.post(rutaEntorno+"/destroy", ""); c != 200 {
		t.Fatalf("destroy: %d %s", c, cuerpo)
	}
	if _, err := (&http.Client{Timeout: 2 * time.Second}).Get(r.URL); err == nil {
		t.Error("el listener sigue abierto tras destroy")
	}
}

// Nunca se expone el puerto del propio daemon, aunque el entorno lo declare como su app.
func TestRedNoExponeElPuertoDelDaemon(t *testing.T) {
	m := montarRedPrueba(t, true)
	puerto, _ := m.levantarApp()
	m.tr.URLDaemon = fmt.Sprintf("http://127.0.0.1:%d", puerto)
	c, cuerpo := m.pedirRed("POST", rutaRed)
	if c != http.StatusConflict || !strings.Contains(string(cuerpo), "propio daemon") {
		t.Fatalf("el puerto del daemon no se expone: %d %s", c, cuerpo)
	}
	if m.red.Gestor.Estado("per/PER-001").Activa {
		t.Error("no debe haber listener")
	}
}

// Sin IP de red local: 503 con cómo arreglarlo, sin abrir nada.
func TestRedSinIPDeRedLocal(t *testing.T) {
	m := montarRedPrueba(t, true)
	m.red.Gestor.IP = func() (string, error) { return "", lan.ErrSinIP }
	m.levantarApp()
	c, cuerpo := m.pedirRed("POST", rutaRed)
	var e map[string]any
	_ = json.Unmarshal(cuerpo, &e)
	if c != http.StatusServiceUnavailable || !strings.Contains(fmt.Sprint(e["ayuda"]), "ip_red") {
		t.Fatalf("sin IP: %d %s", c, cuerpo)
	}
}

// Una tarjeta que no existe es 404 en todas las rutas.
func TestRedTarjetaInexistente(t *testing.T) {
	m := montarRedPrueba(t, true)
	for _, c := range []struct{ metodo, ruta string }{
		{"GET", "/api/tarjetas/per/NO-999/entorno/red"},
		{"POST", "/api/tarjetas/per/NO-999/entorno/red"},
		{"DELETE", "/api/tarjetas/per/NO-999/entorno/red"},
		{"GET", "/api/tarjetas/per/NO-999/entorno/red/qr.png"},
		{"GET", "/api/tarjetas/nada/PER-001/entorno/red"},
	} {
		if got, _ := m.pedirRed(c.metodo, c.ruta); got != http.StatusNotFound {
			t.Errorf("%s %s: %d", c.metodo, c.ruta, got)
		}
	}
}

// appWebSocket es una app que hace eco por WebSocket.
func appWebSocket() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
		if err != nil {
			return
		}
		defer c.CloseNow()
		for {
			tipo, b, err := c.Read(r.Context())
			if err != nil || c.Write(r.Context(), tipo, b) != nil {
				return
			}
		}
	})
}

// «Se apaga con el entorno» incluye las conexiones ya abiertas: un down corta el
// WebSocket que pasaba por la red local, y lo corta de verdad (la lectura tiene
// su propio plazo corto: un error por plazo vencido no cuenta como corte).
func TestRedDownCortaLosWebSockets(t *testing.T) {
	m := montarRedPrueba(t, true)
	m.levantarAppCon(appWebSocket())
	_, r, cuerpo := m.respuestaRed("POST", rutaRed)
	if !r.Activa || r.URL == "" {
		t.Fatalf("POST: %s", cuerpo)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ws := "ws" + strings.TrimPrefix(r.Direccion, "http") + "/ws"
	if _, res, err := websocket.Dial(ctx, ws, nil); err == nil || res == nil || res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("sin token el handshake es 401: %v %v", err, res)
	}
	cab := http.Header{lan.CabeceraToken: {strings.SplitN(r.URL, "=", 2)[1]}}
	c, _, err := websocket.Dial(ctx, ws, &websocket.DialOptions{HTTPHeader: cab})
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	if err := c.Write(ctx, websocket.MessageText, []byte("hola")); err != nil {
		t.Fatal(err)
	}
	if _, b, err := c.Read(ctx); err != nil || string(b) != "hola" {
		t.Fatalf("eco: %q %v", b, err)
	}

	if cod, _, cuerpo := m.post(rutaEntorno+"/down", ""); cod != 200 {
		t.Fatalf("down: %d %s", cod, cuerpo)
	}
	corte, cancelCorte := context.WithTimeout(context.Background(), time.Second)
	defer cancelCorte()
	if _, _, err := c.Read(corte); err == nil {
		t.Error("llegó un mensaje en vez de cortarse")
	} else if errors.Is(err, context.DeadlineExceeded) || corte.Err() != nil {
		t.Errorf("el down no cortó el WebSocket abierto: %v", err)
	}
}

// DELETE cierra una exposición cuya tarjeta ya no existe, en vez de responder 404
// con el listener abierto.
func TestRedRetirarSiLaTarjetaDesaparecio(t *testing.T) {
	m := montarRedPrueba(t, true)
	puerto, _ := m.levantarApp()
	st, err := m.red.Gestor.Exponer("per/GONE-1", puerto)
	if err != nil {
		t.Fatal(err)
	}
	if c, r, cuerpo := m.respuestaRed("DELETE", "/api/tarjetas/per/GONE-1/entorno/red"); c != 200 || r.Activa {
		t.Fatalf("DELETE huérfana: %d %s", c, cuerpo)
	}
	if _, err := (&http.Client{Timeout: 2 * time.Second}).Get(st.Direccion); err == nil {
		t.Error("el listener sigue abierto")
	}
	if c, _ := m.pedirRed("DELETE", "/api/tarjetas/per/GONE-1/entorno/red"); c != http.StatusNotFound {
		t.Errorf("sin exposición, la tarjeta inexistente es 404: %d", c)
	}
}

// Si el entorno se apaga por un camino que no pasa por AlApagar, el barrido de
// huérfanas cierra la exposición.
func TestRedBarridoCierraLoQueQuedoSinEntorno(t *testing.T) {
	m := montarRedPrueba(t, true)
	m.levantarApp()
	_, r, _ := m.respuestaRed("POST", rutaRed)
	m.ents.AlApagar = nil
	if c, _, cuerpo := m.post(rutaEntorno+"/down", ""); c != 200 {
		t.Fatalf("down: %d %s", c, cuerpo)
	}
	if !m.red.Gestor.Estado("per/PER-001").Activa {
		t.Fatal("la preparación debía dejar la exposición abierta")
	}
	if n := m.red.BarrerHuerfanas(); n != 1 {
		t.Fatalf("barrió %d, quería 1", n)
	}
	if _, err := (&http.Client{Timeout: 2 * time.Second}).Get(r.Direccion); err == nil {
		t.Error("el listener sigue abierto")
	}
}
