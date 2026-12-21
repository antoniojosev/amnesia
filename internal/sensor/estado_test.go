package sensor

import (
	"encoding/base64"
	"strings"
	"sync"
	"testing"
	"time"
)

type reloj struct {
	mu sync.Mutex
	t  time.Time
}

func (r *reloj) ahora() time.Time { r.mu.Lock(); defer r.mu.Unlock(); return r.t }
func (r *reloj) avanzar(d time.Duration) {
	r.mu.Lock()
	r.t = r.t.Add(d)
	r.mu.Unlock()
}

func nuevoDePrueba(umbral time.Duration) (*Sensor, *reloj) {
	r := &reloj{t: time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)}
	s := Nuevo(umbral)
	s.ahora = r.ahora
	return s, r
}

// veDosSondeos simula que el mismo grupo ajeno a la shell se ve en dos sondeos
// seguidos: lo que hace falta para que cuente como un comando nuevo.
func veDosSondeos(s *Sensor, pgid int, nombre string, base int) {
	s.PrimerPlano(pgid, nombre, base, true)
	s.PrimerPlano(pgid, nombre, base, true)
}

func osc7501(campos string) []byte { return []byte("\x1b]7501;" + campos + "\x1b\\") }

func TestEstadoAgentePor7501(t *testing.T) {
	s, r := nuevoDePrueba(0)
	msg := base64.StdEncoding.EncodeToString([]byte("approve Write: nota.txt\x1b[31m"))
	pasos := []struct {
		in      string
		agente  string
		motivo  string
		detalle string
	}{
		{"state=idle:app=claude-code", "idle", "", ""},
		{"state=working:app=claude-code", "working", "", ""},
		{"state=blocked:app=claude-code:kind=permission:msg=" + msg, "blocked", "permission", "approve Write: nota.txt[31m"},
		{"state=done:app=claude-code", "done", "", ""},
		{"state=clear", "", "", ""},
	}
	var desde time.Time
	for _, p := range pasos {
		r.avanzar(time.Second)
		s.Alimentar(osc7501(p.in))
		e := s.Estado()
		if e.Agente != p.agente || e.Motivo != p.motivo || e.Detalle != p.detalle {
			t.Fatalf("%s: %+v", p.in, e)
		}
		if !e.Desde.After(desde) {
			t.Fatalf("Desde no avanzó en %s", p.in)
		}
		desde = e.Desde
	}
	// Un informe igual no cambia Desde.
	s.Alimentar(osc7501("state=working:app=x"))
	d := s.Estado().Desde
	r.avanzar(time.Minute)
	s.Alimentar(osc7501("state=working:app=x"))
	if !s.Estado().Desde.Equal(d) {
		t.Fatal("un informe repetido movió Desde")
	}
	// Un estado desconocido se ignora.
	s.Alimentar(osc7501("state=inventado"))
	if s.Estado().Agente != "working" {
		t.Fatalf("estado desconocido aceptado: %+v", s.Estado())
	}
}

func TestDetalleSeRecortaYLimpia(t *testing.T) {
	s, _ := nuevoDePrueba(0)
	largo := base64.StdEncoding.EncodeToString([]byte(strings.Repeat("é", 500)))
	s.Alimentar(osc7501("state=blocked:msg=" + largo))
	d := s.Estado().Detalle
	if n := len([]rune(d)); n != maxDetalle+1 || !strings.HasSuffix(d, "…") {
		t.Fatalf("detalle: %d runas", n)
	}
}

func TestResponderSoloALaConsulta7501(t *testing.T) {
	s, _ := nuevoDePrueba(0)
	var dado []string
	s.Responder = func(b []byte) { dado = append(dado, string(b)) }
	// DA1, DA2, DSR, CPR, colores, XTVERSION, teclado kitty, DECRQM: ninguno.
	s.Alimentar([]byte("\x1b[c\x1b[0c\x1b[>c\x1b[=c\x1b[5n\x1b[6n\x1b]10;?\x07\x1b]11;?\x1b\\\x1b]4;1;?\x07\x1b[>0q\x1b[?u\x1b[?2026$p\x1b[14t\x1b]66;?\x07"))
	if len(dado) != 0 {
		t.Fatalf("el daemon respondió a otras consultas: %q", dado)
	}
	s.Alimentar([]byte("\x1b]7501;?\x1b\\"))
	if len(dado) != 1 || dado[0] != "\x1b]7501;?\x1b\\" {
		t.Fatalf("respuesta a 7501: %q", dado)
	}
}

func TestComandoPorPrimerPlano(t *testing.T) {
	s, r := nuevoDePrueba(30 * time.Second)
	// La shell libre no es un comando.
	s.PrimerPlano(100, "bash", 100, true)
	if e := s.Estado(); e.Comando != "" || e.Fase != "" {
		t.Fatalf("shell libre: %+v", e)
	}
	r.avanzar(time.Second)
	s.PrimerPlano(200, "sleep", 100, true)
	if e := s.Estado(); e.Comando != "" || e.Fase != "" {
		t.Fatalf("un solo sondeo no abre un comando: %+v", e)
	}
	s.PrimerPlano(200, "sleep", 100, true)
	e := s.Estado()
	if e.Comando != "sleep" || e.Fase != FaseCorriendo || e.Largo {
		t.Fatalf("corriendo: %+v", e)
	}
	r.avanzar(31 * time.Second)
	s.PrimerPlano(200, "sleep", 100, true)
	if !s.Estado().Largo {
		t.Fatal("pasado el umbral debe ser largo")
	}
	s.PrimerPlano(100, "bash", 100, true)
	e = s.Estado()
	if e.Comando != "sleep" || e.Fase != FaseTermino || !e.Largo || e.Codigo != nil {
		t.Fatalf("terminó: %+v", e)
	}
	// Uno corto no es largo.
	veDosSondeos(s, 300, "ls", 100)
	r.avanzar(time.Second)
	s.PrimerPlano(100, "bash", 100, true)
	if e := s.Estado(); e.Comando != "ls" || e.Largo || e.Fase != FaseTermino {
		t.Fatalf("corto: %+v", e)
	}
	// Si no se puede averiguar, no cambia nada.
	antes := s.Estado()
	s.PrimerPlano(0, "", 100, false)
	if s.Estado() != antes {
		t.Fatal("ok=false modificó el estado")
	}
}

func TestMarcas133(t *testing.T) {
	s, r := nuevoDePrueba(0)
	s.Alimentar([]byte("\x1b]133;A\x07\x1b]133;B\x07"))
	if e := s.Estado(); e.Fase != "" {
		t.Fatalf("prompt: %+v", e)
	}
	s.Alimentar([]byte("\x1b]133;C\x07"))
	if e := s.Estado(); e.Fase != FaseCorriendo {
		t.Fatalf("C: %+v", e)
	}
	// El sondeo pone el nombre; el D de la shell, el código.
	s.PrimerPlano(200, "make", 100, true)
	r.avanzar(2 * time.Second)
	s.Alimentar([]byte("\x1b]133;D;2\x07"))
	e := s.Estado()
	if e.Comando != "make" || e.Fase != FaseTermino || e.Codigo == nil || *e.Codigo != 2 {
		t.Fatalf("D: %+v", e)
	}
	// El sondeo aún ve el grupo viejo en primer plano: no lo reabre.
	s.PrimerPlano(200, "make", 100, true)
	if s.Estado().Fase != FaseTermino {
		t.Fatalf("el sondeo reabrió el comando terminado: %+v", s.Estado())
	}
	s.PrimerPlano(100, "bash", 100, true)
	// Un comando corto que el sondeo no vio, solo por 133.
	s.Alimentar([]byte("\x1b]133;C\x07\x1b]133;D;0\x07"))
	if e := s.Estado(); e.Fase != FaseTermino || e.Codigo == nil || *e.Codigo != 0 {
		t.Fatalf("C+D: %+v", e)
	}
}

func TestAgenteQueSaleSinAvisar(t *testing.T) {
	s, _ := nuevoDePrueba(0)
	veDosSondeos(s, 200, "claude", 100)
	s.Alimentar(osc7501("state=working:app=claude-code"))
	if e := s.Estado(); e.Agente != "working" || e.Comando != "claude" {
		t.Fatalf("%+v", e)
	}
	s.PrimerPlano(100, "bash", 100, true) // la shell recupera la terminal
	if e := s.Estado(); e.Agente != "" || e.Fase != FaseTermino {
		t.Fatalf("el agente debía quedar sin estado: %+v", e)
	}
}

func TestSuscripcionEntregaLoUltimo(t *testing.T) {
	s, _ := nuevoDePrueba(0)
	ch, soltar := s.Suscribir()
	s.Alimentar(osc7501("state=idle"))
	s.Alimentar(osc7501("state=working"))
	s.Alimentar(osc7501("state=done")) // nadie drenó: se queda con el último
	select {
	case e := <-ch:
		if e.Agente != "done" {
			t.Fatalf("llegó %+v", e)
		}
	default:
		t.Fatal("no llegó nada")
	}
	select {
	case e := <-ch:
		t.Fatalf("sobra %+v", e)
	default:
	}
	soltar()
	s.Alimentar(osc7501("state=idle"))
	select {
	case e := <-ch:
		t.Fatalf("tras soltar llegó %+v", e)
	default:
	}
}

// El título sale por la API y el WS: lo que parece un secreto va tachado.
func TestTituloTachado(t *testing.T) {
	s, _ := nuevoDePrueba(0)
	s.Alimentar([]byte("\x1b]2;curl -H 'Authorization: Bearer abcdefghijkl' x\x07"))
	if got := s.Estado().Titulo; strings.Contains(got, "abcdefghijkl") || !strings.Contains(got, marcaTachado) {
		t.Fatalf("título sin tachar: %q", got)
	}
}

func TestCampanaYTitulo(t *testing.T) {
	s, r := nuevoDePrueba(0)
	ch, _ := s.Suscribir()
	s.Alimentar([]byte("\x1b]0;✳ Claude Code\x07"))
	if s.Estado().Titulo != "✳ Claude Code" {
		t.Fatalf("%+v", s.Estado())
	}
	select {
	case <-ch:
		t.Fatal("un cambio de título no debe avisar (cambia a cada rato)")
	default:
	}
	s.Alimentar([]byte("\x07"))
	<-ch
	if s.Estado().Campana.IsZero() {
		t.Fatal("sin campana")
	}
	s.Alimentar([]byte("\x07\x07"))
	select {
	case <-ch:
		t.Fatal("campanas seguidas deben agruparse")
	default:
	}
	r.avanzar(2 * time.Second)
	s.Alimentar([]byte("\x07"))
	<-ch
}

// Un subproceso efímero de la shell (el gancho del prompt) toma el primer plano un
// instante tras un comando largo: no debe pisar «make terminó, largo, con error».
func TestBlipDeLaShellNoPisaElComandoTerminado(t *testing.T) {
	s, r := nuevoDePrueba(30 * time.Second)
	s.Alimentar([]byte("\x1b]133;C\x07"))
	s.PrimerPlano(200, "make", 100, true)
	r.avanzar(40 * time.Second)
	s.PrimerPlano(200, "make", 100, true)
	s.Alimentar([]byte("\x1b]133;D;2\x07"))
	s.PrimerPlano(100, "zsh", 100, true) // la shell vuelve
	antes := s.Estado()
	if antes.Comando != "make" || !antes.Largo || antes.Codigo == nil || *antes.Codigo != 2 {
		t.Fatalf("antes del blip: %+v", antes)
	}
	r.avanzar(time.Second)
	s.PrimerPlano(300, "zsh", 100, true) // el gancho, visto en un solo sondeo
	s.PrimerPlano(100, "zsh", 100, true)
	if e := s.Estado(); e.Comando != "make" || !e.Largo || e.Codigo == nil || *e.Codigo != 2 || e.Fase != FaseTermino || !e.Desde.Equal(antes.Desde) {
		t.Fatalf("el blip pisó el comando terminado: %+v", e)
	}
	// Dos sondeos seguidos del mismo grupo sí son un comando nuevo.
	veDosSondeos(s, 400, "sleep", 100)
	if e := s.Estado(); e.Comando != "sleep" || e.Fase != FaseCorriendo || e.Codigo != nil {
		t.Fatalf("comando nuevo: %+v", e)
	}
	// Grupos distintos en sondeos seguidos no suman.
	s.PrimerPlano(100, "zsh", 100, true)
	s.PrimerPlano(500, "a", 100, true)
	s.PrimerPlano(600, "b", 100, true)
	if e := s.Estado(); e.Comando != "sleep" || e.Fase != FaseTermino {
		t.Fatalf("grupos distintos no son un comando: %+v", e)
	}
}

// La respuesta a la consulta 7501 tiene un límite de frecuencia: una consulta que
// vuelve en la salida justo tras la respuesta (un eco) no se contesta otra vez.
func TestRespuestaA7501ConLimiteDeFrecuencia(t *testing.T) {
	s, r := nuevoDePrueba(0)
	n := 0
	s.Responder = func([]byte) { n++ }
	consulta := []byte("\x1b]7501;?\x1b\\")
	for i := 0; i < 50; i++ {
		s.Alimentar(consulta)
		r.avanzar(time.Millisecond)
	}
	if n != 1 {
		t.Fatalf("50 consultas en 50 ms dieron %d respuestas", n)
	}
	r.avanzar(entreRespuestas)
	s.Alimentar(consulta)
	if n != 2 {
		t.Fatalf("pasado el límite debe volver a contestar: %d", n)
	}
}

func TestDetalleTachaSecretos(t *testing.T) {
	casos := []struct{ in, quiere string }{
		{"export TOKEN=abc123def456", "export TOKEN=" + marcaTachado},
		{"curl -H 'Authorization: Bearer abcdefgh12345678' https://x.test", "curl -H 'Authorization: " + marcaTachado + "' https://x.test"},
		{"deploy --api-key s3cr3tvalue --env prod", "deploy --api-key " + marcaTachado + " --env prod"},
		{"git push https://ghp_abcdefghijklmnopqrstuvwx@github.com/a/b", "git push https://" + marcaTachado + "@github.com/a/b"},
		{`DB_PASSWORD="con espacios" make`, "DB_PASSWORD=" + marcaTachado + " make"},
		{"npm run build --silent", "npm run build --silent"},
	}
	for _, c := range casos {
		s, _ := nuevoDePrueba(0)
		msg := base64.StdEncoding.EncodeToString([]byte(c.in))
		s.Alimentar(osc7501("state=blocked:kind=permission:msg=" + msg))
		if got := s.Estado().Detalle; got != c.quiere {
			t.Errorf("%q: quedó %q, quería %q", c.in, got, c.quiere)
		}
	}
}

func TestTacharCredencialesEnUrl(t *testing.T) {
	got := Tachar("postgres://app:hunter2@db.local:5432/app y https://ejemplo.com/a:b")
	if strings.Contains(got, "hunter2") || !strings.Contains(got, "postgres://app:"+marcaTachado+"@db.local") || !strings.Contains(got, "https://ejemplo.com/a:b") {
		t.Fatalf("%q", got)
	}
}

// recolector guarda las transiciones que entrega el sensor.
type recolector struct {
	mu  sync.Mutex
	trs []Transicion
}

func (r *recolector) alTransicion(t Transicion) { r.mu.Lock(); r.trs = append(r.trs, t); r.mu.Unlock() }
func (r *recolector) tomar() []Transicion {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := r.trs
	r.trs = nil
	return out
}

// Las marcas 133 entregan sus transiciones con el punto exacto del trozo en que
// ocurrieron, para que el anillo pueda cortar la salida de cada comando.
func TestTransicionesPorMarcas133ConPosicion(t *testing.T) {
	s, _ := nuevoDePrueba(0)
	r := &recolector{}
	s.AlTransicion = r.alTransicion
	trozo := "\x1b]133;B\x07make test\r\n\x1b]133;C\x07salida\x1b]133;D;2\x07"
	s.Alimentar([]byte(trozo))
	got := r.tomar()
	if len(got) != 3 {
		t.Fatalf("%+v", got)
	}
	// Cada marca se anota en el índice justo después de su secuencia.
	posB, posC := len("\x1b]133;B\x07"), len("\x1b]133;B\x07make test\r\n\x1b]133;C\x07")
	posD := len(trozo)
	if got[0].Tipo != TransEntrada || got[0].Pos != posB {
		t.Errorf("B: %+v (quería pos %d)", got[0], posB)
	}
	if got[1].Tipo != TransInicio || got[1].Pos != posC {
		t.Errorf("C: %+v (quería pos %d)", got[1], posC)
	}
	if got[2].Tipo != TransFin || got[2].Pos != posD || got[2].Codigo == nil || *got[2].Codigo != 2 {
		t.Errorf("D: %+v (quería pos %d código 2)", got[2], posD)
	}
	// Un trozo sin marcas no entrega nada.
	s.Alimentar([]byte("solo texto"))
	if got := r.tomar(); len(got) != 0 {
		t.Fatalf("%+v", got)
	}
}

// El sondeo del primer plano entrega inicio y fin sin posición (Pos -1) y el
// código nunca se inventa.
func TestTransicionesPorPrimerPlano(t *testing.T) {
	s, r := nuevoDePrueba(0)
	rec := &recolector{}
	s.AlTransicion = rec.alTransicion
	veDosSondeos(s, 200, "make", 100)
	r.avanzar(time.Second)
	s.PrimerPlano(100, "bash", 100, true)
	got := rec.tomar()
	if len(got) != 2 || got[0].Tipo != TransInicio || got[0].Pos != -1 || got[0].Nombre != "make" ||
		got[1].Tipo != TransFin || got[1].Pos != -1 || got[1].Codigo != nil {
		t.Fatalf("%+v", got)
	}
}

// Sin AlTransicion el sensor no acumula nada.
func TestSinAlTransicionNoSeAcumulaCola(t *testing.T) {
	s, _ := nuevoDePrueba(0)
	for i := 0; i < 100; i++ {
		s.Alimentar([]byte("\x1b]133;C\x07\x1b]133;D;0\x07"))
	}
	if len(s.cola) != 0 {
		t.Fatalf("cola de %d", len(s.cola))
	}
}
