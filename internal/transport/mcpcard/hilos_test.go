package mcpcard

import (
	"strings"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/agente"
	"github.com/antoniojosev/amnesia/internal/domain"
)

// sesionEnMemoria da de alta la sesión también en la memoria, como hace amnesia al lanzarla.
func (b *bancoMCP) sesionEnMemoria(id, ws, repo string) {
	b.t.Helper()
	mem, err := b.mem.Almacenes.De(ws)
	if err != nil {
		b.t.Fatal(err)
	}
	se := domain.Sesion{ID: id, Workspace: ws, Repo: repo, Herramienta: domain.HerramientaClaude, Origen: domain.OrigenAmnesia, Inicio: time.Now()}
	if err := mem.GuardarSesion(b.ctx, se); err != nil {
		b.t.Fatal(err)
	}
	b.reg.Registrar(agente.Sesion{ID: id, Workspace: ws, Repo: repo})
}

func TestHiloListYHiloSet(t *testing.T) {
	b := nuevoBancoMCP(t, true)
	checkout, err := b.mem.CrearHilo(b.ctx, "personal", "Checkout del cliente", []string{"api"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.mem.CrearHilo(b.ctx, "personal", "Del repo web", []string{"web"}); err != nil { // no aplica a api
		t.Fatal(err)
	}
	cerrado, _ := b.mem.CrearHilo(b.ctx, "personal", "Viejo", nil)
	_, _ = b.mem.CerrarHilo(b.ctx, "personal", cerrado.ID)
	ajeno, _ := b.mem.CrearHilo(b.ctx, "empresa", "De la empresa", nil)
	b.sesionEnMemoria("s1", "personal", "api")
	s1 := b.sesion("s1")

	// Sin hilo: lista los abiertos del repo, sin los de otro repo, cerrados ni de otro workspace.
	txt, e := s1("thread_list", nil)
	if e || !strings.Contains(txt, "no está en ningún hilo") || !strings.Contains(txt, checkout.ID) || !strings.Contains(txt, "Checkout del cliente") {
		t.Fatalf("thread_list: %v %s", e, txt)
	}
	for _, no := range []string{"Del repo web", "Viejo", ajeno.ID} {
		if strings.Contains(txt, no) {
			t.Errorf("thread_list no debía mostrar %q:\n%s", no, txt)
		}
	}

	// Lo que la sesión ya guardó pasa al hilo cuando se pone en él.
	guardado, _ := s1("mem_note", map[string]any{"texto": "Se armó el carrito del checkout"})
	obsID := idDe(t, guardado)
	txt, e = s1("thread_set", map[string]any{"hilo": "checkout del CLIENTE"}) // por nombre
	if e || !strings.Contains(txt, checkout.ID) || !strings.Contains(txt, "Checkout del cliente") {
		t.Fatalf("thread_set: %v %s", e, txt)
	}
	if o, err := b.mem.Observacion(b.ctx, "personal", obsID); err != nil || o.Hilo != checkout.ID {
		t.Fatalf("lo ya guardado pasa al hilo: %+v %v", o, err)
	}
	if v, _ := b.reg.Obtener("s1"); v.Hilo != checkout.ID {
		t.Fatalf("el registro vivo lleva el hilo: %+v", v)
	}
	// Lo que guarda desde ahora ya lleva el hilo.
	guardado, _ = s1("mem_decide", map[string]any{"que": "Cobrar al confirmar", "por_que": "evita cobros dobles"})
	if o, _ := b.mem.Observacion(b.ctx, "personal", idDe(t, guardado)); o.Hilo != checkout.ID {
		t.Fatalf("lo nuevo lleva el hilo: %+v", o)
	}
	txt, _ = s1("thread_list", nil)
	if !strings.Contains(txt, "está en el hilo «Checkout del cliente»") || !strings.Contains(txt, "← esta sesión") {
		t.Fatalf("thread_list con hilo: %s", txt)
	}

	// Sacarla del hilo.
	txt, e = s1("thread_set", map[string]any{"hilo": "Ninguno"})
	if e || !strings.Contains(txt, "ya no está en ningún hilo") {
		t.Fatalf("quitar: %v %s", e, txt)
	}
	if v, _ := b.reg.Obtener("s1"); v.Hilo != "" {
		t.Fatalf("el registro vivo pierde el hilo: %+v", v)
	}
}

func TestHiloSetRechazaLoQueNoVale(t *testing.T) {
	b := nuevoBancoMCP(t, true)
	cerrado, _ := b.mem.CrearHilo(b.ctx, "personal", "Viejo", nil)
	_, _ = b.mem.CerrarHilo(b.ctx, "personal", cerrado.ID)
	ajeno, _ := b.mem.CrearHilo(b.ctx, "empresa", "De la empresa", nil)
	b.sesionEnMemoria("s1", "personal", "api")
	s1 := b.sesion("s1")

	for nombre, c := range map[string]struct{ hilo, quiero string }{
		"inexistente": {"nada", "no hay un hilo"},
		"cerrado":     {cerrado.ID, "cerrado"},
		"de otro ws":  {ajeno.ID, "no hay un hilo"},
		"vacío":       {"  ", "indica el hilo"},
	} {
		txt, e := s1("thread_set", map[string]any{"hilo": c.hilo})
		if !e || !strings.Contains(txt, c.quiero) {
			t.Errorf("%s: %v %s", nombre, e, txt)
		}
	}
	if txt, e := s1("thread_set", nil); !e {
		t.Errorf("sin argumento debía ser error: %s", txt)
	}
	// Sin cambios: la sesión sigue sin hilo.
	if id, _, _ := b.mem.HiloDeSesion(b.ctx, "personal", "s1"); id != "" {
		t.Errorf("la sesión no debía cambiar: %q", id)
	}
}

func TestHiloListSugiereLosQueSeParecen(t *testing.T) {
	b := nuevoBancoMCP(t, true)
	checkout, _ := b.mem.CrearHilo(b.ctx, "personal", "Checkout", []string{"api"})
	b.mem.CrearHilo(b.ctx, "personal", "Llaves de la API", []string{"api"})
	b.sesionEnMemoria("s1", "personal", "api")
	if _, _, err := b.mem.RegistrarTurno(b.ctx, "personal", "s1", "arreglemos el checkout: el botón de pagar no responde"); err != nil {
		t.Fatal(err)
	}
	txt, e := b.sesion("s1")("thread_list", nil)
	if e || !strings.Contains(txt, "Se parecen a lo que has trabajado") || !strings.Contains(txt, "- "+checkout.ID+" «Checkout»") {
		t.Fatalf("sugerencia: %v %s", e, txt)
	}
}

func TestHiloSinMemoria(t *testing.T) {
	b := nuevoBancoMCP(t, false)
	b.reg.Registrar(agente.Sesion{ID: "s1", Workspace: "personal"})
	s1 := b.sesion("s1")
	for _, tool := range []string{"thread_list", "thread_set"} {
		if txt, e := s1(tool, map[string]any{"hilo": "x"}); !e || !strings.Contains(txt, "no tiene memoria") {
			t.Errorf("%s sin memoria: %v %s", tool, e, txt)
		}
	}
	// Una sesión que amnesia no lanzó tampoco tiene hilos.
	if txt, e := nuevoBancoMCP(t, true).sesion("desconocida")("thread_list", nil); !e || !strings.Contains(txt, "no la lanzó amnesia") {
		t.Errorf("sesión desconocida: %v %s", e, txt)
	}
}

// Toda sesión suelta tiene un hilo creado solo, que nace vacío: mem_timeline sin
// filtro no debe quedarse sin el historial del repo por eso.
func TestMemTimelineDeUnaSesionConHiloAutoVeLoDelRepo(t *testing.T) {
	b := nuevoBancoMCP(t, true)
	b.reg.Registrar(agente.Sesion{ID: "vieja", Workspace: "personal", Repo: "api"})
	if txt, e := b.sesion("vieja")("mem_decide", map[string]any{"que": "Las cuentas se validan con un token", "por_que": "evita sesiones robadas"}); e {
		t.Fatal(txt)
	}

	b.sesionEnMemoria("s1", "personal", "api")
	a, err := b.mem.AsegurarHilo(b.ctx, "personal", "s1")
	if err != nil || !a.Creado {
		t.Fatalf("asegurar: %+v %v", a, err)
	}
	b.reg.Registrar(agente.Sesion{ID: "s1", Workspace: "personal", Repo: "api", Hilo: a.Hilo.ID})
	s1 := b.sesion("s1")

	txt, e := s1("mem_timeline", nil)
	if e || !strings.Contains(txt, "Las cuentas se validan con un token") {
		t.Fatalf("mem_timeline de la sesión con hilo auto debe traer lo del repo: %v %q", e, txt)
	}
	// Lo que guarda la propia sesión también aparece.
	if _, e := s1("mem_note", map[string]any{"texto": "Nota de la sesión nueva"}); e {
		t.Fatal("mem_note")
	}
	if txt, _ = s1("mem_timeline", nil); !strings.Contains(txt, "Nota de la sesión nueva") || !strings.Contains(txt, "Las cuentas se validan") {
		t.Fatalf("timeline con lo propio y lo del repo: %q", txt)
	}

	// Con una segunda sesión en el hilo ya no es «solo de la sesión»: acota a lo suyo.
	b.sesionEnMemoria("s2", "personal", "api")
	if txt, e := b.sesion("s2")("thread_set", map[string]any{"hilo": a.Hilo.ID}); e {
		t.Fatal(txt)
	}
	if txt, _ = s1("mem_timeline", nil); strings.Contains(txt, "Las cuentas se validan") || !strings.Contains(txt, "Nota de la sesión nueva") {
		t.Fatalf("con dos sesiones el hilo acota: %q", txt)
	}
}

func TestHiloTerminar(t *testing.T) {
	b := nuevoBancoMCP(t, true)
	h, err := b.mem.CrearHilo(b.ctx, "personal", "Checkout", nil)
	if err != nil {
		t.Fatal(err)
	}
	b.sesionEnMemoria("s1", "personal", "api")
	s1 := b.sesion("s1")

	// Sin hilo no hay nada que terminar.
	if txt, e := s1("thread_finish", nil); e || !strings.Contains(txt, "no está en ningún hilo") {
		t.Fatalf("sin hilo: %v %s", e, txt)
	}
	if _, e := s1("thread_set", map[string]any{"hilo": h.ID}); e {
		t.Fatal("thread_set")
	}
	txt, e := s1("thread_finish", nil)
	if e || !strings.Contains(txt, "quedó terminado") {
		t.Fatalf("thread_finish: %v %s", e, txt)
	}
	if got, _ := b.mem.Hilo(b.ctx, "personal", h.ID); got.Estado != domain.HiloTerminado {
		t.Fatalf("estado: %+v", got)
	}
	// Confirmado por la persona: el agente ya no lo cambia.
	if _, err := b.mem.ConfirmarHilo(b.ctx, "personal", h.ID); err != nil {
		t.Fatal(err)
	}
	if txt, e := s1("thread_finish", nil); e || !strings.Contains(txt, "ya está confirmado") {
		t.Fatalf("sobre uno confirmado: %v %s", e, txt)
	}
	if got, _ := b.mem.Hilo(b.ctx, "personal", h.ID); got.Estado != domain.HiloConfirmado {
		t.Fatalf("sigue confirmado: %+v", got)
	}
}
