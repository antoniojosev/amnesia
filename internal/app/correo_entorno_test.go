package app

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/adapters/docker"
	"github.com/antoniojosev/amnesia/internal/adapters/docker/falso"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/entorno/correo"
	"github.com/antoniojosev/amnesia/internal/entorno/readiness"
	"github.com/antoniojosev/amnesia/internal/integraciones"
	"github.com/antoniojosev/amnesia/internal/workspace"
)

// mailpitDePrueba hace de Mailpit: responde info y messages y registra lo que le llega.
type mailpitDePrueba struct {
	srv    *httptest.Server
	puerto int
	mu     sync.Mutex
	rutas  []string
	sinAut int // peticiones rechazadas por no traer la credencial de la bandeja
}

func nuevoMailpit(t *testing.T) *mailpitDePrueba {
	t.Helper()
	m := &mailpitDePrueba{}
	m.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Como Mailpit con MP_UI_AUTH: sin la contraseña del daemon no responde nada.
		u, c, ok := r.BasicAuth()
		if !ok || u+":"+c != falso.CredencialCorreo {
			m.mu.Lock()
			m.sinAut++
			m.mu.Unlock()
			w.Header().Set("WWW-Authenticate", `Basic realm="Mailpit"`)
			http.Error(w, "no autorizado", http.StatusUnauthorized)
			return
		}
		m.mu.Lock()
		m.rutas = append(m.rutas, r.Method+" "+r.URL.RequestURI())
		m.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/info":
			_, _ = io.WriteString(w, `{"Version":"prueba"}`)
		case "/api/v1/messages":
			_, _ = io.WriteString(w, `{"total":1,"messages":[{"ID":"m1","Subject":"Bienvenido"}]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(m.srv.Close)
	_, p, _ := net.SplitHostPort(strings.TrimPrefix(m.srv.URL, "http://"))
	m.puerto, _ = strconv.Atoi(p)
	return m
}

func (m *mailpitDePrueba) vistas() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.rutas...)
}

type correoDePrueba struct {
	*entornoPaquete
	svc *CorreoEntorno
	dk  *falso.Correos
	mp  *mailpitDePrueba
	cfg *integraciones.Config
}

func nuevoCorreoPrueba(t *testing.T) *correoDePrueba {
	t.Helper()
	e := nuevoEntornoPaquete(t)
	mp := nuevoMailpit(t)
	dk := falso.NuevoCorreos()
	dk.HTTP = mp.puerto
	cfg := &integraciones.Config{}
	svc := &CorreoEntorno{
		Trabajo: e.tr, Docker: dk, Espera: 300 * time.Millisecond,
		Config: func(string) (integraciones.Config, error) { return *cfg, nil },
	}
	return &correoDePrueba{entornoPaquete: e, svc: svc, dk: dk, mp: mp, cfg: cfg}
}

func (c *correoDePrueba) nombre() string { return NombreCorreo("personal", "ls", c.tj.ID) }

func (c *correoDePrueba) plan() plan {
	ws, _ := c.tr.Workspace("ls")
	return plan{ws: ws, tj: c.tj, slug: strings.ToLower(c.tj.ID)}
}

func TestNombreCorreoEsValidoYUnico(t *testing.T) {
	re := regexp.MustCompile(`^amnesia-correo-[A-Za-z0-9_.-]{1,200}$`)
	vistos := map[string]string{}
	for _, c := range [][3]string{
		{"personal", "ls", "LS-001"}, {"personal", "a-b", "c"}, {"personal", "a", "b-c"}, {"personal", "per sonal", "X 1"},
		{"personal", "../x", "..\\y"}, {"personal", "ñandú", "ÁÉ-1"}, {"personal", "ls", "ls-001"},
		{"personal", strings.Repeat("t", 300), strings.Repeat("u", 300)},
		// El mismo tablero y tarjeta en otro workspace (otro amnesia, mismo Docker) es otro contenedor.
		{"empresa", "ls", "LS-001"}, {"a-b", "c", "d"}, {"a", "b-c", "d"}, {"ñandú", "ls", "LS-001"}, {"nandu", "ls", "LS-001"},
		{strings.Repeat("w", 300), "ls", "LS-001"},
	} {
		n := NombreCorreo(c[0], c[1], c[2])
		if !re.MatchString(n) {
			t.Errorf("%q no es un nombre de contenedor válido para %v", n, c)
		}
		if otro, ya := vistos[n]; ya {
			t.Errorf("%v y %s comparten nombre %q", c, otro, n)
		}
		vistos[n] = c[0] + "/" + c[1] + "/" + c[2]
	}
	if NombreCorreo("personal", "ls", "LS-001") != NombreCorreo("personal", "ls", "LS-001") {
		t.Error("el nombre es estable")
	}
}

func TestCorreoSinDocker(t *testing.T) {
	c := nuevoCorreoPrueba(t)
	c.svc.Docker = nil
	r, err := c.svc.Estado(c.ctx, "ls", c.tj.ID)
	if err != nil || r.Disponible || r.Activo || r.Motivo == "" || r.Ayuda == "" {
		t.Fatalf("daemon sin Docker: %+v %v", r, err)
	}
	if _, err := c.svc.Activar(c.ctx, "ls", c.tj.ID); !errors.Is(err, ErrCorreoNoDisponible) {
		t.Fatalf("activar sin Docker: %v", err)
	}
	// Sin el servicio (nil) tampoco falla nada.
	var nada *CorreoEntorno
	if nada.CorreoDe("ls", "X") != nil || nada.Variables(c.ctx, "ls", c.plan()) != nil || nada.disponible() {
		t.Fatal("un servicio nil no hace nada")
	}
}

func TestCorreoDockerSinDaemonDiceElMotivo(t *testing.T) {
	c := nuevoCorreoPrueba(t)
	c.dk.Motivo = "el daemon de Docker no responde"
	r, err := c.svc.Estado(c.ctx, "ls", c.tj.ID)
	if err != nil || r.Disponible || r.Activo || r.Motivo != "el daemon de Docker no responde" || !strings.Contains(r.Ayuda, "Docker") {
		t.Fatalf("estado: %+v %v", r, err)
	}
	r, err = c.svc.Activar(c.ctx, "ls", c.tj.ID)
	if !errors.Is(err, ErrCorreoNoDisponible) || !strings.Contains(err.Error(), "el daemon de Docker no responde") || r.Activo || r.Ayuda == "" {
		t.Fatalf("activar: %+v %v", r, err)
	}
	if n := c.dk.Nombres(); len(n) != 0 {
		t.Fatalf("sin Docker no se levanta nada: %v", n)
	}
	if c.svc.CorreoDe("ls", c.tj.ID) != nil {
		t.Fatal("sin atrapa-correos no hay proyección")
	}
}

func TestActivarLevantaYDaLasVariables(t *testing.T) {
	c := nuevoCorreoPrueba(t)
	c.dk.SMTP = 41025
	r, err := c.svc.Activar(c.ctx, "ls", c.tj.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !r.Disponible || !r.Activo || r.SMTPHost != "127.0.0.1" || r.SMTPPuerto != 41025 ||
		r.Variables["SMTP_HOST"] != "127.0.0.1" || r.Variables["SMTP_PORT"] != "41025" ||
		r.Imagen != docker.ImagenCorreo {
		t.Fatalf("respuesta: %+v", r)
	}
	ords := c.dk.Ordenes()
	if len(ords) != 1 || ords[0].Nombre != c.nombre() || ords[0].Entorno != "ls/"+c.tj.ID || ords[0].Workspace != "personal" || ords[0].Imagen != docker.ImagenCorreo {
		t.Fatalf("órdenes: %+v", ords)
	}
	// La proyección del entorno lo dice, sin llamar a Docker.
	antes := len(c.dk.Llamadas())
	p := c.svc.CorreoDe("ls", c.tj.ID)
	if p == nil || !p.Activo || p.SMTPPuerto != 41025 || p.SMTPHost != "127.0.0.1" {
		t.Fatalf("proyección: %+v", p)
	}
	if len(c.dk.Llamadas()) != antes {
		t.Fatal("CorreoDe no debe tocar Docker")
	}
	// Activar otra vez adopta el mismo, sin crear otro.
	r2, err := c.svc.Activar(c.ctx, "ls", c.tj.ID)
	if err != nil || r2.SMTPPuerto != 41025 || len(c.dk.Ordenes()) != 1 {
		t.Fatalf("idempotente: %+v %v órdenes=%d", r2, err, len(c.dk.Ordenes()))
	}
	// Una tarjeta que no existe es un error y no levanta nada.
	if _, err := c.svc.Activar(c.ctx, "ls", "LS-999"); !errors.Is(err, domain.ErrTarjetaNoExiste) {
		t.Fatalf("tarjeta inexistente: %v", err)
	}
	if len(c.dk.Ordenes()) != 1 {
		t.Fatal("no se levanta nada para una tarjeta inexistente")
	}
}

func TestActivarConLaImagenConfigurada(t *testing.T) {
	c := nuevoCorreoPrueba(t)
	c.cfg.Correo.Imagen = "registro.local:5000/eq/mailpit:v1"
	r, err := c.svc.Activar(c.ctx, "ls", c.tj.ID)
	if err != nil || r.Imagen != "registro.local:5000/eq/mailpit:v1" {
		t.Fatalf("%+v %v", r, err)
	}
	if o := c.dk.Ordenes(); len(o) != 1 || o[0].Imagen != "registro.local:5000/eq/mailpit:v1" {
		t.Fatalf("órdenes: %+v", o)
	}
}

func TestActivarSiMailpitNoRespondeNoDejaElContenedor(t *testing.T) {
	c := nuevoCorreoPrueba(t)
	c.mp.srv.Close() // nadie escucha en el puerto HTTP del contenedor
	_, err := c.svc.Activar(c.ctx, "ls", c.tj.ID)
	if !errors.Is(err, ErrCorreoArranque) {
		t.Fatalf("activar: %v", err)
	}
	if n := c.dk.Nombres(); len(n) != 0 {
		t.Fatalf("un contenedor sin Mailpit que responda se quita: %v", n)
	}
	if c.svc.CorreoDe("ls", c.tj.ID) != nil {
		t.Fatal("y no queda como activo")
	}
}

func TestActivarSiDockerNoPuedeLevantarlo(t *testing.T) {
	c := nuevoCorreoPrueba(t)
	c.dk.ErrLevantar = errors.New("docker run: pull access denied")
	r, err := c.svc.Activar(c.ctx, "ls", c.tj.ID)
	if !errors.Is(err, ErrCorreoArranque) || !strings.Contains(r.Motivo, "pull access denied") || r.Activo {
		t.Fatalf("%+v %v", r, err)
	}
	// El motivo queda para quien pregunte después.
	e, err := c.svc.Estado(c.ctx, "ls", c.tj.ID)
	if err != nil || e.Activo || !e.Disponible || !strings.Contains(e.Motivo, "pull access denied") {
		t.Fatalf("estado: %+v %v", e, err)
	}
	// Y se reintenta: la siguiente vez sale bien y el motivo desaparece.
	if _, err := c.svc.Activar(c.ctx, "ls", c.tj.ID); err != nil {
		t.Fatal(err)
	}
	if e, _ := c.svc.Estado(c.ctx, "ls", c.tj.ID); !e.Activo || e.Motivo != "" {
		t.Fatalf("tras reintentar: %+v", e)
	}
}

func TestEstadoReadoptaElQueDejoUnDaemonAnterior(t *testing.T) {
	c := nuevoCorreoPrueba(t)
	c.dk.Agregar(docker.OrdenCorreo{Nombre: c.nombre(), Entorno: "ls/" + c.tj.ID, Workspace: "personal"})
	if c.svc.CorreoDe("ls", c.tj.ID) != nil {
		t.Fatal("un daemon recién arrancado no lo sabe")
	}
	r, err := c.svc.Estado(c.ctx, "ls", c.tj.ID)
	if err != nil || !r.Activo || !r.Disponible || r.SMTPPuerto == 0 {
		t.Fatalf("estado: %+v %v", r, err)
	}
	if c.svc.CorreoDe("ls", c.tj.ID) == nil {
		t.Fatal("tras preguntar lo conoce")
	}
	// Si desaparece (se quitó por fuera), el estado también lo dice.
	_ = c.dk.QuitarCorreo(c.ctx, c.nombre())
	if r, _ := c.svc.Estado(c.ctx, "ls", c.tj.ID); r.Activo || c.svc.CorreoDe("ls", c.tj.ID) != nil || r.Ayuda == "" {
		t.Fatalf("tras quitarlo: %+v", r)
	}
}

func TestRetirarEsIdempotenteYActuaSinTarjeta(t *testing.T) {
	c := nuevoCorreoPrueba(t)
	if _, err := c.svc.Activar(c.ctx, "ls", c.tj.ID); err != nil {
		t.Fatal(err)
	}
	r, err := c.svc.Retirar(c.ctx, "ls", c.tj.ID)
	if err != nil || r.Activo || len(c.dk.Nombres()) != 0 || c.svc.CorreoDe("ls", c.tj.ID) != nil {
		t.Fatalf("retirar: %+v %v %v", r, err, c.dk.Nombres())
	}
	if _, err := c.svc.Retirar(c.ctx, "ls", c.tj.ID); err != nil {
		t.Fatalf("retirar dos veces: %v", err)
	}
	// Sin tarjeta y sin contenedor: 404. Con contenedor huérfano: se quita igual.
	if _, err := c.svc.Retirar(c.ctx, "ls", "GONE-1"); !errors.Is(err, domain.ErrTarjetaNoExiste) {
		t.Fatalf("tarjeta inexistente sin atrapa-correos: %v", err)
	}
	c.dk.Agregar(docker.OrdenCorreo{Nombre: NombreCorreo("personal", "ls", "GONE-1"), Entorno: "ls/GONE-1", Workspace: "personal"})
	if _, err := c.svc.Retirar(c.ctx, "ls", "GONE-1"); err != nil || len(c.dk.Nombres()) != 0 {
		t.Fatalf("retirar el huérfano: %v %v", err, c.dk.Nombres())
	}
	if _, err := c.svc.Retirar(c.ctx, "nada", "X-1"); err == nil {
		t.Fatal("tablero inexistente sin atrapa-correos debe fallar")
	}
}

func TestRetirarSiDockerFallaDiceElMotivo(t *testing.T) {
	c := nuevoCorreoPrueba(t)
	if _, err := c.svc.Activar(c.ctx, "ls", c.tj.ID); err != nil {
		t.Fatal(err)
	}
	c.dk.ErrQuitar = errors.New("docker rm: permission denied")
	r, err := c.svc.Retirar(c.ctx, "ls", c.tj.ID)
	if !errors.Is(err, ErrCorreoNoDisponible) || !strings.Contains(r.Motivo, "permission denied") || !r.Activo {
		t.Fatalf("%+v %v", r, err)
	}
	if c.svc.CorreoDe("ls", c.tj.ID) == nil {
		t.Fatal("si no se pudo quitar, sigue en marcha y se sabe")
	}
}

func TestApagarQuitaElAtrapaCorreos(t *testing.T) {
	c := nuevoCorreoPrueba(t)
	if _, err := c.svc.Activar(c.ctx, "ls", c.tj.ID); err != nil {
		t.Fatal(err)
	}
	c.svc.Apagar("ls", c.tj.ID)
	if len(c.dk.Nombres()) != 0 || c.svc.CorreoDe("ls", c.tj.ID) != nil {
		t.Fatalf("Apagar lo quita: %v", c.dk.Nombres())
	}
	// Apagar sin nada, o sin Docker, no hace nada ni falla.
	c.svc.Apagar("ls", c.tj.ID)
	c.svc.Docker = nil
	c.svc.Apagar("ls", c.tj.ID)
	(&CorreoEntorno{}).Apagar("ls", c.tj.ID)
}

func TestBarrerHuerfanosQuitaLoSinTarjetaYReadoptaElResto(t *testing.T) {
	c := nuevoCorreoPrueba(t)
	vivo := c.dk.Agregar(docker.OrdenCorreo{Nombre: c.nombre(), Entorno: "ls/" + c.tj.ID, Workspace: "personal"})
	c.dk.Agregar(docker.OrdenCorreo{Nombre: NombreCorreo("personal", "ls", "GONE-1"), Entorno: "ls/GONE-1", Workspace: "personal"})
	// Uno cuyo nombre no es el que amnesia le pondría a esa tarjeta no se toca.
	c.dk.Agregar(docker.OrdenCorreo{Nombre: "amnesia-correo-ajeno", Entorno: "ls/GONE-2", Workspace: "personal"})
	if n := c.svc.BarrerHuerfanos(); n != 1 {
		t.Fatalf("barrió %d, quería 1", n)
	}
	quedan := strings.Join(c.dk.Nombres(), ",")
	if !strings.Contains(quedan, c.nombre()) || !strings.Contains(quedan, "amnesia-correo-ajeno") || strings.Contains(quedan, "GONE-1") || len(c.dk.Nombres()) != 2 {
		t.Fatalf("quedan: %v", c.dk.Nombres())
	}
	p := c.svc.CorreoDe("ls", c.tj.ID)
	if p == nil || p.SMTPPuerto != vivo.SMTP {
		t.Fatalf("el de una tarjeta que existe se readopta: %+v", p)
	}
	if n := c.svc.BarrerHuerfanos(); n != 0 {
		t.Fatalf("segundo barrido: %d", n)
	}
	// Un fallo de Docker no quita nada.
	c.svc.Docker = nil
	if n := c.svc.BarrerHuerfanos(); n != 0 {
		t.Fatalf("sin Docker: %d", n)
	}
}

// Docker puede ser compartido por varios amnesia (distros de WSL con Docker
// Desktop, varios usuarios): lo que no es de los workspaces de este daemon no
// sobra, aunque su tarjeta o su tablero no existan aquí.
func TestBarrerHuerfanosNoTocaLoDeOtroWorkspace(t *testing.T) {
	c := nuevoCorreoPrueba(t)
	ajenos := []docker.OrdenCorreo{
		// Workspace que este daemon no tiene, con un tablero y una tarjeta que aquí no existen.
		{Nombre: NombreCorreo("otro-amnesia", "x", "X-1"), Entorno: "x/X-1", Workspace: "otro-amnesia"},
		// Workspace que este daemon no tiene, con el mismo tablero y una tarjeta que aquí no existe.
		{Nombre: NombreCorreo("otro-amnesia", "ls", "LS-777"), Entorno: "ls/LS-777", Workspace: "otro-amnesia"},
		// Un workspace de este daemon, pero con un tablero que no es el suyo.
		{Nombre: NombreCorreo("personal", "nada", "X-1"), Entorno: "nada/X-1", Workspace: "personal"},
		// El tablero y el workspace son nuestros, pero el nombre no sale de ellos (de otro workspace con ese mismo contenedor).
		{Nombre: NombreCorreo("empresa", "ls", "LS-888"), Entorno: "ls/LS-888", Workspace: "personal"},
		// Uno sin workspace (versión anterior o ajeno): no hay de quién sea.
		{Nombre: NombreCorreo("", "ls", "LS-999"), Entorno: "ls/LS-999", Workspace: ""},
	}
	for _, o := range ajenos {
		c.dk.Agregar(o)
	}
	propio := docker.OrdenCorreo{Nombre: NombreCorreo("personal", "ls", "GONE-1"), Entorno: "ls/GONE-1", Workspace: "personal"}
	c.dk.Agregar(propio)

	if n := c.svc.BarrerHuerfanos(); n != 1 {
		t.Fatalf("solo debía quitar el nuestro sin tarjeta, quitó %d: %v", n, c.dk.Nombres())
	}
	quedan := strings.Join(c.dk.Nombres(), ",")
	for _, o := range ajenos {
		if !strings.Contains(quedan, o.Nombre) {
			t.Errorf("el barrido quitó %q (%s, workspace %q), que no es de este daemon", o.Nombre, o.Entorno, o.Workspace)
		}
	}
	if strings.Contains(quedan, propio.Nombre) {
		t.Errorf("el nuestro sin tarjeta debía quitarse: %v", c.dk.Nombres())
	}
	for _, l := range c.dk.Llamadas() {
		if strings.HasPrefix(l, "quitar ") && l != "quitar "+propio.Nombre {
			t.Errorf("llamada a docker que toca otro contenedor: %q", l)
		}
	}
}

// Dos daemons (o workspaces) con el mismo id de tablero y de tarjeta no comparten
// contenedor: activar uno no adopta el del otro y retirar uno no quita el del otro.
func TestMismoTableroYTarjetaEnOtroWorkspaceNoSeMezcla(t *testing.T) {
	c := nuevoCorreoPrueba(t)
	ajeno := docker.OrdenCorreo{Nombre: NombreCorreo("otro-amnesia", "ls", c.tj.ID), Entorno: "ls/" + c.tj.ID, Workspace: "otro-amnesia"}
	sc := c.dk.Agregar(ajeno)
	if ajeno.Nombre == c.nombre() {
		t.Fatal("el nombre debe depender del workspace")
	}
	r, err := c.svc.Activar(c.ctx, "ls", c.tj.ID)
	if err != nil || r.SMTPPuerto == sc.SMTP || len(c.dk.Nombres()) != 2 {
		t.Fatalf("no adopta el del otro: %+v %v %v", r, err, c.dk.Nombres())
	}
	if _, err := c.svc.Retirar(c.ctx, "ls", c.tj.ID); err != nil {
		t.Fatal(err)
	}
	if n := c.dk.Nombres(); len(n) != 1 || n[0] != ajeno.Nombre {
		t.Fatalf("retirar el nuestro deja el del otro: %v", n)
	}
	// Retirar con una tarjeta que no existe tampoco alcanza al del otro workspace.
	c.dk.Agregar(docker.OrdenCorreo{Nombre: NombreCorreo("otro-amnesia", "ls", "LS-555"), Entorno: "ls/LS-555", Workspace: "otro-amnesia"})
	if _, err := c.svc.Retirar(c.ctx, "ls", "LS-555"); !errors.Is(err, domain.ErrTarjetaNoExiste) {
		t.Fatalf("sin tarjeta ni contenedor propio: %v", err)
	}
	if len(c.dk.Nombres()) != 2 {
		t.Fatalf("lo del otro workspace sigue: %v", c.dk.Nombres())
	}
	c.svc.Apagar("ls", c.tj.ID)
	if len(c.dk.Nombres()) != 2 {
		t.Fatalf("apagar el entorno no quita el del otro: %v", c.dk.Nombres())
	}
}

func TestSinWorkspaceNoHayAtrapaCorreos(t *testing.T) {
	c := nuevoCorreoPrueba(t)
	c.tr.UsarWorkspaces(nil) // el tablero ya no tiene workspace en este daemon
	if _, err := c.svc.Activar(c.ctx, "ls", c.tj.ID); !errors.Is(err, ErrSinWorkspace) {
		t.Fatalf("activar: %v", err)
	}
	if _, err := c.svc.Estado(c.ctx, "ls", c.tj.ID); !errors.Is(err, ErrSinWorkspace) {
		t.Fatalf("estado: %v", err)
	}
	c.svc.Apagar("ls", c.tj.ID) // no toca nada
	if n := c.svc.BarrerHuerfanos(); n != 0 {
		t.Fatalf("sin workspaces el barrido no es de nadie: %d", n)
	}
	if len(c.dk.Ordenes()) != 0 {
		t.Fatal("no se levanta nada sin workspace")
	}
}

// Activar con POST se recuerda a través de down: el up siguiente lo levanta e
// inyecta SMTP_*. Solo destroy, DELETE o la tarjeta desaparecida lo sueltan.
func TestActivarSeRecuerdaATravesDeDownYSeSueltaConDestroy(t *testing.T) {
	c := nuevoCorreoPrueba(t)
	if _, err := c.svc.Activar(c.ctx, "ls", c.tj.ID); err != nil {
		t.Fatal(err)
	}
	// down: el contenedor se va...
	c.svc.Apagar("ls", c.tj.ID)
	if len(c.dk.Nombres()) != 0 || c.svc.CorreoDe("ls", c.tj.ID) != nil {
		t.Fatalf("down quita el contenedor: %v", c.dk.Nombres())
	}
	// ...y el up siguiente lo vuelve a levantar y le da las variables, sin configuración.
	c.dk.SMTP = 41030
	if v := c.svc.Variables(c.ctx, "ls", c.plan()); v["SMTP_HOST"] != "127.0.0.1" || v["SMTP_PORT"] != "41030" {
		t.Fatalf("tras down, el up inyecta SMTP_*: %v", v)
	}
	if len(c.dk.Nombres()) != 1 {
		t.Fatalf("y el contenedor está: %v", c.dk.Nombres())
	}
	// destroy lo suelta: el down de destroy quita el contenedor y Olvidar la activación.
	c.svc.Apagar("ls", c.tj.ID)
	c.svc.Olvidar("ls", c.tj.ID)
	if v := c.svc.Variables(c.ctx, "ls", c.plan()); v != nil || len(c.dk.Nombres()) != 0 {
		t.Fatalf("tras destroy no hay atrapa-correos: %v %v", v, c.dk.Nombres())
	}
	// DELETE también.
	if _, err := c.svc.Activar(c.ctx, "ls", c.tj.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := c.svc.Retirar(c.ctx, "ls", c.tj.ID); err != nil {
		t.Fatal(err)
	}
	if v := c.svc.Variables(c.ctx, "ls", c.plan()); v != nil || len(c.dk.Nombres()) != 0 {
		t.Fatalf("tras DELETE no hay atrapa-correos: %v %v", v, c.dk.Nombres())
	}
	// Y el barrido de una tarjeta que desapareció.
	if _, err := c.svc.Activar(c.ctx, "ls", c.tj.ID); err != nil {
		t.Fatal(err)
	}
	c.svc.Olvidar("ls", c.tj.ID)
	if c.svc.desea("ls/" + c.tj.ID) {
		t.Fatal("Olvidar suelta la activación")
	}
	(*CorreoEntorno)(nil).Olvidar("ls", c.tj.ID) // sin servicio no hace nada
}

// Un POST que no consigue arrancar no deja una intención que el up reintente a ciegas.
func TestActivarFallidoNoDejaActivacionRecordada(t *testing.T) {
	c := nuevoCorreoPrueba(t)
	c.dk.ErrLevantar = errors.New("docker run: sin red")
	if _, err := c.svc.Activar(c.ctx, "ls", c.tj.ID); err == nil {
		t.Fatal("debía fallar")
	}
	if c.svc.desea("ls/" + c.tj.ID) {
		t.Fatal("no se recuerda lo que no arrancó")
	}
}

type corridaFalsa struct{ e string }

func (c corridaFalsa) Estado() readiness.Resultado { return readiness.Resultado{Estado: c.e} }
func (c corridaFalsa) Esperar(context.Context) (readiness.Resultado, error) {
	return c.Estado(), nil
}
func (c corridaFalsa) Parar(context.Context) error { return nil }

// Activar con el entorno corriendo no sirve a la app hasta el siguiente up: la
// respuesta lo dice, y no lo repite si el entorno ya recibió las variables.
func TestActivarAvisaSiElEntornoYaCorre(t *testing.T) {
	c := nuevoCorreoPrueba(t)
	ents := &Entornos{Trabajo: c.tr}
	c.tr.Entornos = ents
	clave := "ls/" + c.tj.ID
	// Sin entorno en marcha: sin aviso.
	if r, err := c.svc.Activar(c.ctx, "ls", c.tj.ID); err != nil || r.Aviso != "" {
		t.Fatalf("entorno apagado: %+v %v", r, err)
	}
	c.svc.Apagar("ls", c.tj.ID)
	// Con el entorno corriendo: aviso.
	ents.poner(&entrada{clave: clave, tablero: "ls", tarjeta: c.tj.ID, corrida: corridaFalsa{readiness.Listo}})
	r, err := c.svc.Activar(c.ctx, "ls", c.tj.ID)
	if err != nil || !strings.Contains(r.Aviso, "down") || !strings.Contains(r.Aviso, "up") {
		t.Fatalf("entorno corriendo: %+v %v", r, err)
	}
	// Otra vez, con el atrapa-correos ya conocido: el entorno ya lo recibió, sin aviso.
	if r, _ := c.svc.Activar(c.ctx, "ls", c.tj.ID); r.Aviso != "" {
		t.Fatalf("ya activo: %+v", r)
	}
	// Un entorno caído no cuenta como en marcha.
	c.svc.Apagar("ls", c.tj.ID)
	ents.poner(&entrada{clave: clave, tablero: "ls", tarjeta: c.tj.ID, corrida: corridaFalsa{readiness.Caido}})
	if r, _ := c.svc.Activar(c.ctx, "ls", c.tj.ID); r.Aviso != "" {
		t.Fatalf("entorno caído: %+v", r)
	}
}

// Con integraciones.correo.activo el entorno arrancó con SMTP_*, aunque el daemon
// se haya reiniciado y no recuerde el atrapa-correos: un POST no debe pedir un
// down + up que no hace falta. Si el último intento de arrancarlo falló, el
// entorno corre sin las variables y el aviso sí vale.
func TestActivarNoAvisaSiLaConfiguracionYaLoArrancabaConElEntorno(t *testing.T) {
	c := nuevoCorreoPrueba(t)
	ents := &Entornos{Trabajo: c.tr}
	c.tr.Entornos = ents
	clave := "ls/" + c.tj.ID
	si := true
	c.cfg.Correo.Activo = &si
	ents.poner(&entrada{clave: clave, tablero: "ls", tarjeta: c.tj.ID, corrida: corridaFalsa{readiness.Listo}})
	// El atrapa-correos lo levantó el up con SMTP_*; el daemon recién reiniciado no
	// recuerda nada de él, pero el contenedor sigue en Docker.
	c.dk.Agregar(docker.OrdenCorreo{Nombre: c.nombre(), Entorno: clave, Workspace: "personal"})
	if _, ok := c.svc.activo(clave); ok {
		t.Fatal("el servicio de prueba no debía conocer el atrapa-correos")
	}
	if r, err := c.svc.Activar(c.ctx, "ls", c.tj.ID); err != nil || r.Aviso != "" {
		t.Fatalf("configurado y corriendo: aviso falso %+v %v", r, err)
	}
	// El último intento del up falló: el entorno no recibió las variables.
	c.svc.Apagar("ls", c.tj.ID)
	c.svc.anotarFallo(clave, "docker run: sin red")
	if r, err := c.svc.Activar(c.ctx, "ls", c.tj.ID); err != nil || !strings.Contains(r.Aviso, "down") {
		t.Fatalf("tras un fallo del up el aviso sí vale: %+v %v", r, err)
	}
}

// Con correo.activo, Retirar borra el contenedor: el Activar siguiente levanta uno
// nuevo (otro puerto) que el entorno que ya corre no conoce. El aviso sí vale.
func TestActivarAvisaTrasRetirarAunqueLaConfiguracionLoArranque(t *testing.T) {
	c := nuevoCorreoPrueba(t)
	ents := &Entornos{Trabajo: c.tr}
	c.tr.Entornos = ents
	clave := "ls/" + c.tj.ID
	si := true
	c.cfg.Correo.Activo = &si
	ents.poner(&entrada{clave: clave, tablero: "ls", tarjeta: c.tj.ID, corrida: corridaFalsa{readiness.Listo}})
	c.dk.Agregar(docker.OrdenCorreo{Nombre: c.nombre(), Entorno: clave, Workspace: "personal"})
	if _, err := c.svc.Retirar(c.ctx, "ls", c.tj.ID); err != nil {
		t.Fatal(err)
	}
	r, err := c.svc.Activar(c.ctx, "ls", c.tj.ID)
	if err != nil || !strings.Contains(r.Aviso, "down") || !strings.Contains(r.Aviso, "up") {
		t.Fatalf("tras Retirar el entorno no tiene el SMTP nuevo, falta el aviso: %+v %v", r, err)
	}
}

// Si correo.activo se activa en la configuración con el entorno ya arrancado (sin
// SMTP_* porque entonces no estaba activo y no hay contenedor), el POST avisa.
func TestActivarAvisaSiLaConfiguracionSeActivoTrasElUp(t *testing.T) {
	c := nuevoCorreoPrueba(t)
	ents := &Entornos{Trabajo: c.tr}
	c.tr.Entornos = ents
	clave := "ls/" + c.tj.ID
	ents.poner(&entrada{clave: clave, tablero: "ls", tarjeta: c.tj.ID, corrida: corridaFalsa{readiness.Listo}})
	si := true
	c.cfg.Correo.Activo = &si
	r, err := c.svc.Activar(c.ctx, "ls", c.tj.ID)
	if err != nil || !strings.Contains(r.Aviso, "down") || !strings.Contains(r.Aviso, "up") {
		t.Fatalf("configuración activada tras el up, falta el aviso: %+v %v", r, err)
	}
}

// La bandeja de Mailpit pide contraseña (la que solo conoce el daemon): sin ella,
// como una página web que llegara al puerto de loopback, no se lee nada; el proxy
// de amnesia sí la lleva.
func TestBandejaLlevaLaCredencialDeMailpit(t *testing.T) {
	c := nuevoCorreoPrueba(t)
	if _, err := c.svc.Activar(c.ctx, "ls", c.tj.ID); err != nil {
		t.Fatal(err)
	}
	if c.mp.sinAut != 0 {
		t.Fatalf("amnesia debía hablar con Mailpit con credencial: %d rechazos", c.mp.sinAut)
	}
	if r, err := c.svc.Bandeja(c.ctx, "ls", c.tj.ID, correo.Peticion{Metodo: "GET", Ruta: "messages"}); err != nil || r.Estado != 200 {
		t.Fatalf("por el proxy: %+v %v", r, err)
	}
	res, err := http.Get(c.mp.srv.URL + "/api/v1/messages")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("directo al puerto, sin contraseña: %d", res.StatusCode)
	}
}

func TestVariablesSoloConConfiguracionOActivacion(t *testing.T) {
	c := nuevoCorreoPrueba(t)
	// Ni configurado ni activado: no levanta nada (es opt-in, un contenedor).
	if v := c.svc.Variables(c.ctx, "ls", c.plan()); v != nil || len(c.dk.Nombres()) != 0 {
		t.Fatalf("por defecto no hay atrapa-correos: %v %v", v, c.dk.Nombres())
	}
	// Configurado: levanta y devuelve SMTP_*.
	si := true
	c.cfg.Correo.Activo = &si
	c.dk.SMTP = 41026
	v := c.svc.Variables(c.ctx, "ls", c.plan())
	if v["SMTP_HOST"] != "127.0.0.1" || v["SMTP_PORT"] != "41026" || len(v) != 2 {
		t.Fatalf("variables: %v", v)
	}
	// Otra vez: adopta el mismo.
	if v2 := c.svc.Variables(c.ctx, "ls", c.plan()); v2["SMTP_PORT"] != "41026" || len(c.dk.Ordenes()) != 1 {
		t.Fatalf("idempotente: %v", v2)
	}
	// Activado a mano sin configuración: también se inyecta.
	c.svc.Apagar("ls", c.tj.ID)
	no := false
	c.cfg.Correo.Activo = &no
	if v := c.svc.Variables(c.ctx, "ls", c.plan()); v != nil {
		t.Fatalf("apagado en la configuración: %v", v)
	}
	if _, err := c.svc.Activar(c.ctx, "ls", c.tj.ID); err != nil {
		t.Fatal(err)
	}
	if v := c.svc.Variables(c.ctx, "ls", c.plan()); v["SMTP_PORT"] == "" {
		t.Fatalf("activado a mano: %v", v)
	}
}

func TestVariablesNuncaImpidenArrancar(t *testing.T) {
	c := nuevoCorreoPrueba(t)
	si := true
	c.cfg.Correo.Activo = &si
	c.dk.Motivo = "Docker no responde (prueba)"
	if v := c.svc.Variables(c.ctx, "ls", c.plan()); v != nil {
		t.Fatalf("sin Docker no hay variables: %v", v)
	}
	c.dk.Motivo = ""
	c.dk.ErrLevantar = errors.New("no hay imagen")
	if v := c.svc.Variables(c.ctx, "ls", c.plan()); v != nil {
		t.Fatalf("si no arranca no hay variables: %v", v)
	}
	r, _ := c.svc.Estado(c.ctx, "ls", c.tj.ID)
	if r.Activo || !strings.Contains(r.Motivo, "no hay imagen") || !r.Configurado {
		t.Fatalf("el motivo queda visible: %+v", r)
	}
}

func TestBandejaPasaSoloLoPermitido(t *testing.T) {
	c := nuevoCorreoPrueba(t)
	// Sin atrapa-correos: 404, no un error de red.
	_, err := c.svc.Bandeja(c.ctx, "ls", c.tj.ID, correo.Peticion{Metodo: "GET", Ruta: "messages"})
	if !errors.Is(err, ErrCorreoNoActivo) {
		t.Fatalf("sin atrapa-correos: %v", err)
	}
	if _, err := c.svc.Activar(c.ctx, "ls", c.tj.ID); err != nil {
		t.Fatal(err)
	}
	antes := len(c.mp.vistas())
	r, err := c.svc.Bandeja(c.ctx, "ls", c.tj.ID, correo.Peticion{Metodo: "GET", Ruta: "messages", Query: url.Values{"limit": {"3"}}})
	if err != nil || r.Estado != 200 || !strings.Contains(string(r.Cuerpo), "Bienvenido") {
		t.Fatalf("bandeja: %+v %v", r, err)
	}
	if v := c.mp.vistas()[antes:]; len(v) != 1 || v[0] != "GET /api/v1/messages?limit=3" {
		t.Fatalf("lo que llegó a Mailpit: %v", v)
	}
	// Reenviar a un SMTP real, enviar o comprobar enlaces: no llega a Mailpit.
	antes = len(c.mp.vistas())
	for _, p := range []correo.Peticion{
		{Metodo: "POST", Ruta: "message/m1/release"}, {Metodo: "GET", Ruta: "message/m1/release"},
		{Metodo: "POST", Ruta: "send"}, {Metodo: "GET", Ruta: "message/m1/link-check"},
	} {
		if _, err := c.svc.Bandeja(c.ctx, "ls", c.tj.ID, p); !errors.Is(err, ErrCorreoPeticion) {
			t.Errorf("%s %s: %v", p.Metodo, p.Ruta, err)
		}
	}
	if n := len(c.mp.vistas()) - antes; n != 0 {
		t.Fatalf("lo no permitido llegó a Mailpit: %d peticiones", n)
	}
	if _, err := c.svc.Bandeja(c.ctx, "ls", "LS-999", correo.Peticion{Metodo: "GET", Ruta: "messages"}); !errors.Is(err, domain.ErrTarjetaNoExiste) {
		t.Fatalf("tarjeta inexistente: %v", err)
	}
}

func TestBandejaReadoptaYSeRecuperaSiMailpitCae(t *testing.T) {
	c := nuevoCorreoPrueba(t)
	c.dk.Agregar(docker.OrdenCorreo{Nombre: c.nombre(), Entorno: "ls/" + c.tj.ID, Workspace: "personal"})
	// Lo dejó un daemon anterior: la bandeja lo encuentra sin que nadie lo active.
	if r, err := c.svc.Bandeja(c.ctx, "ls", c.tj.ID, correo.Peticion{Metodo: "GET", Ruta: "messages"}); err != nil || r.Estado != 200 {
		t.Fatalf("readopción: %+v %v", r, err)
	}
	// Mailpit deja de escuchar: error de la bandeja, y se olvida el puerto muerto.
	c.mp.srv.Close()
	if _, err := c.svc.Bandeja(c.ctx, "ls", c.tj.ID, correo.Peticion{Metodo: "GET", Ruta: "messages"}); !errors.Is(err, ErrCorreoBandeja) {
		t.Fatalf("Mailpit caído: %v", err)
	}
	if c.svc.CorreoDe("ls", c.tj.ID) != nil {
		t.Fatal("tras fallar no se insiste con el puerto muerto")
	}
}

func TestConfigDelWorkspaceMandaSobreElDelDaemon(t *testing.T) {
	c := nuevoCorreoPrueba(t)
	si, no := true, false
	var pedido string
	c.svc.Config = func(ws string) (integraciones.Config, error) {
		pedido = ws
		if ws == "personal" {
			return integraciones.Combinar(integraciones.Config{Correo: integraciones.Correo{Activo: &si}}, integraciones.Config{Correo: integraciones.Correo{Activo: &no}}), nil
		}
		return integraciones.Config{}, errors.New("no existe")
	}
	if v := c.svc.Variables(c.ctx, "ls", c.plan()); v != nil || pedido != "personal" {
		t.Fatalf("el workspace lo apaga: %v (pidió %q)", v, pedido)
	}
	// Un error al leer la configuración se trata como «sin configurar».
	pl := c.plan()
	pl.ws = workspace.Workspace{Nombre: "otro"}
	if v := c.svc.Variables(c.ctx, "ls", pl); v != nil {
		t.Fatalf("configuración ilegible: %v", v)
	}
}

// Apagar un entorno en un equipo sin Docker es lo normal: no avisa de nada.
func TestApagarSinDockerNoHaceRuido(t *testing.T) {
	c := nuevoCorreoPrueba(t)
	var logs strings.Builder
	c.svc.Log = slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelInfo}))
	c.dk.ErrQuitar = &docker.SinDocker{Motivo: "no se encontró el comando docker en el PATH"}
	c.svc.Apagar("ls", c.tj.ID)
	if logs.Len() != 0 {
		t.Fatalf("sin Docker no hay nada que avisar: %s", logs.String())
	}
	// Otro fallo sí se registra, sin citar nada del contenedor.
	c.dk.ErrQuitar = errors.New("docker rm: permission denied")
	c.svc.Apagar("ls", c.tj.ID)
	if !strings.Contains(logs.String(), "level=WARN") || !strings.Contains(logs.String(), "permission denied") {
		t.Fatalf("un fallo real se registra: %q", logs.String())
	}
}
