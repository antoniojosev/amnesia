package entornoapi

import (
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

	"github.com/antoniojosev/amnesia/internal/adapters/docker"
	"github.com/antoniojosev/amnesia/internal/adapters/docker/falso"
	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/entorno/manifiesto"
	"github.com/antoniojosev/amnesia/internal/integraciones"
)

const (
	rutaCorreo        = rutaEntorno + "/correo"
	rutaCorreoTablero = rutaTablero + "/correo"
)

// mailpitFalso hace de Mailpit con un correo de prueba en la bandeja, y apunta
// lo que le llega.
type mailpitFalso struct {
	srv    *httptest.Server
	puerto int
	mu     sync.Mutex
	vistas []string
}

func nuevoMailpitFalso(t *testing.T) *mailpitFalso {
	t.Helper()
	m := &mailpitFalso{}
	m.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Como Mailpit con MP_UI_AUTH: sin la contraseña que solo conoce el daemon no responde.
		if u, c, ok := r.BasicAuth(); !ok || u+":"+c != falso.CredencialCorreo {
			w.Header().Set("WWW-Authenticate", `Basic realm="Mailpit"`)
			http.Error(w, "no autorizado", http.StatusUnauthorized)
			return
		}
		m.mu.Lock()
		m.vistas = append(m.vistas, r.Method+" "+r.URL.RequestURI())
		m.mu.Unlock()
		switch r.Method + " " + r.URL.Path {
		case "GET /api/v1/info":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"Version":"prueba","Messages":1}`)
		case "GET /api/v1/messages":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"total":1,"messages":[{"ID":"m1","Subject":"Bienvenido a la app","To":[{"Address":"ana@example.com"}]}]}`)
		case "GET /api/v1/message/m1/raw":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = io.WriteString(w, "Subject: Bienvenido a la app\r\n\r\nhola")
		case "GET /api/v1/message/m1/part/1":
			w.Header().Set("Content-Type", "text/html")
			_, _ = io.WriteString(w, `<html><script>fetch('/api/tarjetas')</script></html>`)
		case "GET /api/v1/message/redir":
			http.Redirect(w, r, "http://example.com/otro", http.StatusFound)
		case "GET /api/v1/message/roto":
			http.Error(w, "se rompió", http.StatusInternalServerError)
		case "DELETE /api/v1/messages":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = io.WriteString(w, "ok")
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(m.srv.Close)
	_, p, _ := net.SplitHostPort(strings.TrimPrefix(m.srv.URL, "http://"))
	m.puerto, _ = strconv.Atoi(p)
	return m
}

func (m *mailpitFalso) recibidas() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.vistas...)
}

// mundoCorreo es un mundo con secretos y atrapa-correos montados, con Docker falso.
type mundoCorreo struct {
	*mundoSecretos
	corr *app.CorreoEntorno
	dk   *falso.Correos
	mp   *mailpitFalso
}

func montarCorreoPrueba(t *testing.T, cfg integraciones.Config) *mundoCorreo {
	t.Helper()
	ms := montarSecretosPrueba(t, cfg, nil)
	mp := nuevoMailpitFalso(t)
	dk := falso.NuevoCorreos()
	dk.HTTP = mp.puerto
	c := &mundoCorreo{mundoSecretos: ms, dk: dk, mp: mp}
	c.corr = &app.CorreoEntorno{
		Trabajo: ms.tr, Docker: dk,
		Config: func(string) (integraciones.Config, error) { return *ms.cfg, nil },
	}
	ms.ents.Correo = c.corr
	ms.ents.AlApagar = c.corr.Apagar
	ms.ents.AlDestruir = c.corr.Olvidar
	ms.tr.CorreoDe = c.corr.CorreoDe
	ms.srv.Close()
	mux := ms.mux()
	RegistrarCorreo(mux, c.corr)
	ms.srv = httptest.NewServer(mux)
	return c
}

func (c *mundoCorreo) pedir(metodo, ruta string) (int, http.Header, string) {
	c.t.Helper()
	req, _ := http.NewRequest(metodo, c.srv.URL+ruta, nil)
	res, err := (&http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}).Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, res.Header, string(b)
}

func (c *mundoCorreo) estadoCorreo() app.RespuestaCorreo {
	c.t.Helper()
	cod, _, cuerpo := c.pedir("GET", rutaCorreo)
	if cod != 200 {
		c.t.Fatalf("GET correo: %d %s", cod, cuerpo)
	}
	return decodificar[app.RespuestaCorreo](c.t, cuerpo)
}

func activo(v bool) integraciones.Config {
	return integraciones.Config{Correo: integraciones.Correo{Activo: &v}}
}

// comandoSMTP lanza un proceso que escribe lo que recibió de SMTP en su log.
func (c *mundoCorreo) comandoSMTP() {
	c.t.Helper()
	c.manifiesto(manifiesto.Manifiesto{
		Nivel:   manifiesto.NivelProceso,
		Comando: `sh -c 'echo "smtp=[$SMTP_HOST:$SMTP_PORT] user=[$SMTP_USER]"; exec sleep 300'`,
	})
}

// El criterio del hito: con el atrapa-correos configurado, up levanta el sidecar
// y el proceso recibe SMTP_HOST y SMTP_PORT; el correo que llega aparece en la
// bandeja por la API de amnesia; down lo quita.
func TestCorreoDelEntornoDeExtremoAExtremo(t *testing.T) {
	c := montarCorreoPrueba(t, activo(true))
	c.dk.SMTP = 41025
	c.comandoSMTP()
	c.up()
	esperarEnArchivo(t, filepath.Join(c.dirEstado(), "proceso.log"), "smtp=[127.0.0.1:41025] user=[]")

	// El entorno de la tarjeta lo dice, sin llamar a Docker.
	en := c.get(rutaEntorno)
	if en.Correo == nil || !en.Correo.Activo || en.Correo.SMTPPuerto != 41025 || en.Correo.SMTPHost != "127.0.0.1" {
		t.Fatalf("correo en el entorno: %+v", en.Correo)
	}

	for _, base := range []string{rutaCorreo, rutaCorreoTablero} { // las dos formas de ruta responden lo mismo
		cod, _, cuerpo := c.pedir("GET", base)
		r := decodificar[app.RespuestaCorreo](t, cuerpo)
		if cod != 200 || !r.Activo || !r.Disponible || r.SMTPPuerto != 41025 || r.Variables["SMTP_PORT"] != "41025" ||
			!strings.HasSuffix(r.API, "/entorno/correo/api/v1") {
			t.Fatalf("GET %s: %d %s", base, cod, cuerpo)
		}
		// El correo de prueba está en la bandeja, por la API de amnesia.
		cod, h, lista := c.pedir("GET", r.API+"/messages?limit=5")
		if cod != 200 || !strings.Contains(lista, "Bienvenido a la app") || !strings.HasPrefix(h.Get("Content-Type"), "application/json") {
			t.Fatalf("la bandeja: %d %s", cod, lista)
		}
	}

	// down: el atrapa-correos se va con el entorno.
	if cod, _, cuerpo := c.post(rutaEntorno+"/down", ""); cod != 200 {
		t.Fatalf("down: %d %s", cod, cuerpo)
	}
	if n := c.dk.Nombres(); len(n) != 0 {
		t.Fatalf("down debía quitar el atrapa-correos: %v", n)
	}
	if en := c.get(rutaEntorno); en.Correo != nil {
		t.Fatalf("apagado no tiene correo: %+v", en.Correo)
	}
	if r := c.estadoCorreo(); r.Activo || r.Ayuda == "" {
		t.Fatalf("tras down: %+v", r)
	}
	if cod, _, _ := c.pedir("GET", rutaCorreo+"/api/v1/messages"); cod != http.StatusNotFound {
		t.Fatalf("la bandeja sin atrapa-correos es 404: %d", cod)
	}
}

// Nadie real recibe el correo: si el .env del workspace trae un SMTP de verdad,
// el entorno con atrapa-correos recibe el de prueba; sin atrapa-correos, el del .env.
func TestCorreoPisaElSMTPRealDelEnv(t *testing.T) {
	c := montarCorreoPrueba(t, activo(true))
	c.dk.SMTP = 41030
	c.env("SMTP_HOST=smtp.real.example\nSMTP_PORT=587\nSMTP_USER=ana\n")
	c.comandoSMTP()
	c.up()
	log := filepath.Join(c.dirEstado(), "proceso.log")
	esperarEnArchivo(t, log, "smtp=[127.0.0.1:41030]")
	b, _ := os.ReadFile(log)
	if strings.Contains(string(b), "smtp.real.example") || strings.Contains(string(b), ":587") {
		t.Fatalf("el SMTP real del .env llegó al proceso: %s", b)
	}
	// Lo demás del .env sí llega.
	esperarEnArchivo(t, log, "user=[ana]")

	// Control: sin atrapa-correos, el .env manda como siempre.
	if cod, _, cuerpo := c.post(rutaEntorno+"/destroy", ""); cod != 200 {
		t.Fatalf("destroy: %d %s", cod, cuerpo)
	}
	*c.cfg = activo(false)
	c.up()
	esperarEnArchivo(t, filepath.Join(c.dirEstado(), "proceso.log"), "smtp=[smtp.real.example:587]")
	if len(c.dk.Nombres()) != 0 {
		t.Fatalf("sin configurar no se levanta nada: %v", c.dk.Nombres())
	}
}

// Sin atrapa-correos configurado el entorno arranca como siempre: ni contenedor
// ni variables.
func TestCorreoNoArrancaSiNoSePide(t *testing.T) {
	c := montarCorreoPrueba(t, integraciones.Config{})
	c.comandoSMTP()
	c.up()
	esperarEnArchivo(t, filepath.Join(c.dirEstado(), "proceso.log"), "smtp=[:] user=[]")
	if len(c.dk.Nombres()) != 0 || len(c.dk.Llamadas()) != 0 {
		t.Fatalf("no debía tocar Docker: %v", c.dk.Llamadas())
	}
	r := c.estadoCorreo()
	if r.Configurado || r.Activo || !r.Disponible || r.Ayuda == "" {
		t.Fatalf("estado: %+v", r)
	}
}

// Sin Docker: la API lo dice con el motivo y cómo arreglarlo, y el entorno
// arranca igual, sin las variables.
func TestCorreoSinDockerNoDisponibleConMotivo(t *testing.T) {
	c := montarCorreoPrueba(t, activo(true))
	c.dk.Motivo = "no se encontró el comando docker en el PATH"
	c.comandoSMTP()
	c.up() // aunque falte Docker, el entorno arranca
	esperarEnArchivo(t, filepath.Join(c.dirEstado(), "proceso.log"), "smtp=[:]")

	cod, _, cuerpo := c.pedir("GET", rutaCorreo)
	r := decodificar[app.RespuestaCorreo](t, cuerpo)
	if cod != 200 || r.Disponible || r.Activo || r.Motivo != "no se encontró el comando docker en el PATH" || !strings.Contains(r.Ayuda, "Docker") || !r.Configurado {
		t.Fatalf("GET: %d %s", cod, cuerpo)
	}
	cod, _, cuerpo = c.pedir("POST", rutaCorreo)
	var e map[string]any
	_ = json.Unmarshal([]byte(cuerpo), &e)
	if cod != http.StatusServiceUnavailable || e["disponible"] != false || !strings.Contains(e["motivo"].(string), "docker") || e["ayuda"] == "" {
		t.Fatalf("POST sin Docker: %d %s", cod, cuerpo)
	}
	if en := c.get(rutaEntorno); en.Correo != nil || (en.Estado != domain.EntornoListo && en.Estado != domain.EntornoArrancando) {
		t.Fatalf("el entorno sigue su curso: %+v", en)
	}
}

func TestCorreoActivarYRetirarPorLaAPI(t *testing.T) {
	c := montarCorreoPrueba(t, integraciones.Config{})
	for _, base := range []string{rutaCorreo, rutaCorreoTablero} {
		cod, _, cuerpo := c.pedir("POST", base)
		r := decodificar[app.RespuestaCorreo](t, cuerpo)
		if cod != 200 || !r.Activo || r.SMTPPuerto == 0 || r.API == "" || len(c.dk.Nombres()) != 1 {
			t.Fatalf("POST %s: %d %s", base, cod, cuerpo)
		}
		cod, _, cuerpo = c.pedir("DELETE", base)
		r = decodificar[app.RespuestaCorreo](t, cuerpo)
		if cod != 200 || r.Activo || r.API != "" || len(c.dk.Nombres()) != 0 {
			t.Fatalf("DELETE %s: %d %s", base, cod, cuerpo)
		}
		if cod, _, _ := c.pedir("DELETE", base); cod != 200 {
			t.Fatalf("DELETE es idempotente: %d", cod)
		}
	}
	for _, ruta := range []string{"/api/tarjetas/per/PER-999/entorno/correo", "/api/tarjetas/nada/PER-001/entorno/correo"} {
		for _, metodo := range []string{"GET", "POST", "DELETE"} {
			if cod, _, _ := c.pedir(metodo, ruta); cod != http.StatusNotFound {
				t.Errorf("%s %s: %d, quiero 404", metodo, ruta, cod)
			}
		}
	}
	// Un cuerpo con campos desconocidos al activar es un error de quien pide.
	req, _ := http.NewRequest("POST", c.srv.URL+rutaCorreo, strings.NewReader(`{"imagen":"x"}`))
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("POST con campos: %d", res.StatusCode)
	}
}

// El proxy pasa la lista cerrada y nada más: lo que haría salir un correo del
// equipo no llega a Mailpit.
func TestCorreoBandejaSoloPasaLoPermitido(t *testing.T) {
	c := montarCorreoPrueba(t, integraciones.Config{})
	if cod, _, _ := c.pedir("POST", rutaCorreo); cod != 200 {
		t.Fatalf("activar: %d", cod)
	}
	api := rutaCorreo + "/api/v1"
	antes := len(c.mp.recibidas())
	// Reenviar un mensaje a un SMTP real, enviar uno, comprobar enlaces y demás:
	// 403 (o 405 con un método que no existe) y nada llega a Mailpit.
	for _, p := range []struct{ metodo, ruta string }{
		{"GET", "/message/m1/release"}, {"POST", "/message/m1/release"}, {"PUT", "/message/m1/release"},
		{"POST", "/send"}, {"GET", "/send"}, {"GET", "/message/m1/link-check"}, {"GET", "/message/m1/sa-check"},
		{"GET", "/chaos"}, {"POST", "/messages"}, {"PUT", "/messages"}, {"DELETE", "/message/m1"}, {"DELETE", "/tags"},
		{"GET", "/"}, {"GET", "/message/m1/raw/extra"},
		{"GET", "/message/../send"}, {"GET", "/message/%2e%2e/send"}, {"GET", "/message/m1/..%2frelease"},
	} {
		cod, _, cuerpo := c.pedir(p.metodo, api+p.ruta)
		if cod == http.StatusOK || cod == http.StatusNoContent {
			t.Errorf("%s %s pasó: %d %s", p.metodo, p.ruta, cod, cuerpo)
		}
	}
	if n := len(c.mp.recibidas()) - antes; n != 0 {
		t.Fatalf("lo no permitido llegó a Mailpit: %v", c.mp.recibidas()[antes:])
	}
	for _, v := range c.mp.recibidas() {
		if strings.Contains(v, "release") || strings.Contains(v, "send") || strings.Contains(v, "link-check") {
			t.Fatalf("Mailpit vio %q", v)
		}
	}
	// Y lo permitido sí.
	if cod, _, _ := c.pedir("GET", api+"/messages"); cod != 200 {
		t.Fatalf("messages: %d", cod)
	}
	if cod, _, cuerpo := c.pedir("DELETE", api+"/messages"); cod != 200 || cuerpo != "ok" {
		t.Fatalf("vaciar la bandeja: %d %s", cod, cuerpo)
	}
	// 404 de Mailpit se pasa; un fallo suyo es 502 de la bandeja.
	if cod, _, _ := c.pedir("GET", api+"/message/nada"); cod != http.StatusNotFound {
		t.Fatalf("mensaje inexistente: %d", cod)
	}
	if cod, _, _ := c.pedir("GET", api+"/message/roto"); cod != http.StatusBadGateway {
		t.Fatalf("fallo de Mailpit: %d", cod)
	}
	// Una redirección de Mailpit no se sigue ni se reenvía a medias (un 302 sin
	// Location no dice nada a quien pide): es un fallo de la bandeja, 502.
	if cod, h, _ := c.pedir("GET", api+"/message/redir"); cod != http.StatusBadGateway || h.Get("Location") != "" {
		t.Fatalf("redirección de Mailpit: %d Location=%q", cod, h.Get("Location"))
	}
}

// La bandeja de Mailpit exige la contraseña del daemon: amnesia la lleva en su
// proxy y no la entrega nunca a quien pide, ni en la respuesta ni en sus cabeceras.
func TestCorreoNoFiltraLaContrasenaDeLaBandeja(t *testing.T) {
	c := montarCorreoPrueba(t, integraciones.Config{})
	cod, h, cuerpo := c.pedir("POST", rutaCorreo)
	if cod != 200 {
		t.Fatalf("activar: %d %s", cod, cuerpo)
	}
	secreto := strings.TrimPrefix(falso.CredencialCorreo, "amnesia:")
	cod2, h2, lista := c.pedir("GET", rutaCorreo+"/api/v1/messages")
	if cod2 != 200 || !strings.Contains(lista, "Bienvenido") {
		t.Fatalf("la bandeja con credencial: %d %s", cod2, lista)
	}
	for _, v := range []string{cuerpo, lista, fmt.Sprint(h), fmt.Sprint(h2)} {
		if strings.Contains(v, secreto) || strings.Contains(strings.ToLower(v), "panel") {
			t.Fatalf("filtra la credencial o anuncia el panel directo: %q", v)
		}
	}
	if estado := c.estadoCorreo(); !estado.Activo {
		t.Fatalf("estado: %+v", estado)
	}
}

// Activar con POST con el entorno corriendo avisa que la app no lo recibe hasta
// down + up, y esa activación sobrevive al down: el up siguiente inyecta SMTP_*.
func TestCorreoActivadoPorPOSTLlegaTrasDownYUp(t *testing.T) {
	c := montarCorreoPrueba(t, integraciones.Config{})
	c.dk.SMTP = 41040
	c.comandoSMTP()
	c.up()
	log := filepath.Join(c.dirEstado(), "proceso.log")
	esperarEnArchivo(t, log, "smtp=[:]")

	cod, _, cuerpo := c.pedir("POST", rutaCorreo)
	r := decodificar[app.RespuestaCorreo](t, cuerpo)
	if cod != 200 || !r.Activo || !strings.Contains(r.Aviso, "down") {
		t.Fatalf("POST con el entorno corriendo debe avisar: %d %s", cod, cuerpo)
	}
	// up no relanza lo que ya corre: sigue sin variables.
	c.up()
	if b, _ := os.ReadFile(log); strings.Contains(string(b), "41040") {
		t.Fatalf("up no relanza: %s", b)
	}
	if cod, _, cuerpo := c.post(rutaEntorno+"/down", ""); cod != 200 {
		t.Fatalf("down: %d %s", cod, cuerpo)
	}
	if len(c.dk.Nombres()) != 0 {
		t.Fatalf("down quita el contenedor: %v", c.dk.Nombres())
	}
	c.up()
	esperarEnArchivo(t, filepath.Join(c.dirEstado(), "proceso.log"), "smtp=[127.0.0.1:41040]")
	if len(c.dk.Nombres()) != 1 {
		t.Fatalf("el up siguiente lo levantó: %v", c.dk.Nombres())
	}
	// destroy suelta la activación: el entorno siguiente arranca sin atrapa-correos.
	if cod, _, cuerpo := c.post(rutaEntorno+"/destroy", ""); cod != 200 {
		t.Fatalf("destroy: %d %s", cod, cuerpo)
	}
	c.up()
	esperarEnArchivo(t, filepath.Join(c.dirEstado(), "proceso.log"), "smtp=[:]")
	if len(c.dk.Nombres()) != 0 {
		t.Fatalf("tras destroy no hay atrapa-correos: %v", c.dk.Nombres())
	}
}

// Lo que sirve la bandeja es contenido de correos ajenos: no debe poder ejecutar
// nada en el origen de amnesia.
func TestCorreoBandejaNoEjecutaElContenidoDelCorreo(t *testing.T) {
	c := montarCorreoPrueba(t, integraciones.Config{})
	if cod, _, _ := c.pedir("POST", rutaCorreo); cod != 200 {
		t.Fatalf("activar: %d", cod)
	}
	api := rutaCorreo + "/api/v1"
	for _, ruta := range []string{"/messages", "/message/m1/raw", "/message/m1/part/1"} {
		cod, h, _ := c.pedir("GET", api+ruta)
		if cod != 200 {
			t.Fatalf("%s: %d", ruta, cod)
		}
		if !strings.Contains(h.Get("Content-Security-Policy"), "sandbox") || !strings.Contains(h.Get("Content-Security-Policy"), "default-src 'none'") {
			t.Errorf("%s sin CSP sandbox: %q", ruta, h.Get("Content-Security-Policy"))
		}
		if h.Get("X-Content-Type-Options") != "nosniff" || h.Get("Cache-Control") != "no-store" {
			t.Errorf("%s: nosniff/no-store: %v", ruta, h)
		}
	}
	// El original y las partes son descargas, no páginas.
	for ruta, quiero := range map[string]bool{"/messages": false, "/message/m1/raw": true, "/message/m1/part/1": true} {
		_, h, _ := c.pedir("GET", api+ruta)
		if got := h.Get("Content-Disposition") == "attachment"; got != quiero {
			t.Errorf("%s: attachment=%v, quiero %v", ruta, got, quiero)
		}
	}
}

// El atrapa-correos se retira también con destroy y con el barrido de una
// tarjeta que desapareció.
func TestCorreoSeRetiraConDestroyYConElBarrido(t *testing.T) {
	c := montarCorreoPrueba(t, activo(true))
	c.comandoSMTP()
	c.up()
	if len(c.dk.Nombres()) != 1 {
		t.Fatalf("up debía levantarlo: %v", c.dk.Nombres())
	}
	if cod, _, cuerpo := c.post(rutaEntorno+"/destroy", ""); cod != 200 {
		t.Fatalf("destroy: %d %s", cod, cuerpo)
	}
	if len(c.dk.Nombres()) != 0 {
		t.Fatalf("destroy debía quitarlo: %v", c.dk.Nombres())
	}
	// Uno huérfano (la tarjeta ya no existe) lo quita el barrido.
	if cod, _, _ := c.pedir("POST", "/api/tarjetas/per/PER-001/entorno/correo"); cod != 200 {
		t.Fatal("activar")
	}
	c.dk.Agregar(docker.OrdenCorreo{Nombre: app.NombreCorreo("personal", "per", "GONE-7"), Entorno: "per/GONE-7", Workspace: "personal"})
	if n := c.corr.BarrerHuerfanos(); n != 1 {
		t.Fatalf("barrido: %d", n)
	}
	if n := c.dk.Nombres(); len(n) != 1 {
		t.Fatalf("queda el de la tarjeta que existe: %v", n)
	}
}
