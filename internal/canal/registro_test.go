package canal

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/adapters/memstore"
	"github.com/antoniojosev/amnesia/internal/domain"
)

func nuevoRegistro(t *testing.T) (*Registro, *time.Time) {
	t.Helper()
	al := &memstore.Almacenes{Dir: t.TempDir()}
	t.Cleanup(func() { _ = al.Cerrar() })
	ahora := time.Date(2026, 10, 20, 12, 0, 0, 0, time.UTC)
	return &Registro{Memoria: al, Reloj: func() time.Time { return ahora }}, &ahora
}

func bloque(t *testing.T, u ResumenUso, b Bloque) domain.ResumenBloque {
	t.Helper()
	for _, x := range u.Bloques {
		if x.Bloque == b {
			return x
		}
	}
	t.Fatalf("falta el bloque %s en %+v", b, u)
	return domain.ResumenBloque{}
}

func TestRegistroCuentaEntregasYUsos(t *testing.T) {
	r, ahora := nuevoRegistro(t)
	ctx := context.Background()
	desde := ahora.Add(-time.Hour)

	r.Entrega("acme", "s1", BloqueEntorno, 30)
	r.Entrega("acme", "s2", BloqueEntorno, 12)
	r.Entrega("acme", "s1", BloqueMemoria, 90)
	*ahora = ahora.Add(time.Minute)
	r.Uso("acme", "s1", BloqueEntorno, domain.UsoHerramienta)
	r.Uso("acme", "s1", BloqueEntorno, domain.UsoAviso)
	r.Uso("acme", "s3", BloqueRelevo, domain.UsoArchivo) // lo abrió sin que se le ofreciera

	u, err := r.Resumen(ctx, "acme", desde)
	if err != nil {
		t.Fatal(err)
	}
	if len(u.Bloques) != 4 || u.Workspace != "acme" {
		t.Fatalf("resumen: %+v", u)
	}
	e := bloque(t, u, BloqueEntorno)
	if e.Entregas != 2 || e.Sesiones != 2 || e.Tokens != 42 || e.UsosHerramienta != 1 || e.UsosAviso != 1 || e.UsosTotal != 2 || e.SesionesQueLoUsaron != 1 || e.UsosSinEntrega != 0 {
		t.Fatalf("entorno: %+v", e)
	}
	if m := bloque(t, u, BloqueMemoria); m.Entregas != 1 || m.Tokens != 90 || m.UsosTotal != 0 {
		t.Fatalf("memoria entregada y sin usar: %+v", m)
	}
	if v := bloque(t, u, BloqueRelevo); v.Entregas != 0 || v.UsosArchivo != 1 || v.UsosSinEntrega != 1 {
		t.Fatalf("relevo usado sin entrega: %+v", v)
	}
	if tm := bloque(t, u, BloqueTerminales); tm.Entregas != 0 || tm.UsosTotal != 0 {
		t.Fatalf("terminales sin nada: %+v", tm)
	}

	// El registro de un workspace no se mezcla con el de otro.
	if u2, err := r.Resumen(ctx, "otro", desde); err != nil || bloque(t, u2, BloqueEntorno).Entregas != 0 {
		t.Fatalf("otro workspace: %+v %v", u2, err)
	}
	// Lo anterior al período no cuenta.
	if u3, _ := r.Resumen(ctx, "acme", ahora.Add(time.Hour)); bloque(t, u3, BloqueEntorno).Entregas != 0 {
		t.Fatalf("fuera del período: %+v", u3)
	}
}

func TestRegistroIgnoraLoQueNoEsRegistrable(t *testing.T) {
	r, ahora := nuevoRegistro(t)
	r.Entrega("acme", "s1", BloqueEntorno, 0)                         // no se dijo nada
	r.Entrega("acme", "s1", "inventado", 10)                          // bloque que no existe
	r.Entrega("acme", "", BloqueEntorno, 10)                          // sin sesión
	r.Entrega("", "s1", BloqueEntorno, 10)                            // sin workspace
	r.Uso("acme", "s1", BloqueEntorno, domain.UsoNinguno)             // un uso sin forma no es un uso
	r.Uso("acme", "s1", BloqueEntorno, domain.UsoBloque("telepatia")) // forma desconocida
	u, err := r.Resumen(context.Background(), "acme", ahora.Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range u.Bloques {
		if x.Entregas+x.UsosTotal != 0 {
			t.Fatalf("no debía anotarse nada: %+v", u)
		}
	}
}

func TestRegistroNilNoHaceNadaYNoFalla(t *testing.T) {
	var r *Registro
	r.Entrega("acme", "s1", BloqueEntorno, 10)
	r.Uso("acme", "s1", BloqueEntorno, domain.UsoHerramienta)
	if _, err := r.Resumen(context.Background(), "acme", time.Time{}); err == nil {
		t.Fatal("sin memoria el resumen debe avisar")
	}
	if _, err := (&Registro{}).Resumen(context.Background(), "acme", time.Time{}); err == nil {
		t.Fatal("sin memoria el resumen debe avisar")
	}
}

func TestRegistroBorraLoQuePasoDeLaRetencion(t *testing.T) {
	r, ahora := nuevoRegistro(t)
	r.Entrega("acme", "viejo", BloqueEntorno, 5)
	*ahora = ahora.Add(Retencion + time.Hour)
	// Otro Registro sobre la misma memoria (otra ejecución del daemon) limpia al primer uso.
	r2 := &Registro{Memoria: r.Memoria, Reloj: r.Reloj}
	r2.Entrega("acme", "nuevo", BloqueEntorno, 7)
	mem, _ := r.Memoria.De("acme")
	if filas, _ := mem.BloquesContextoDe(context.Background(), "viejo"); len(filas) != 0 {
		t.Fatalf("lo viejo se borra: %+v", filas)
	}
	if filas, _ := mem.BloquesContextoDe(context.Background(), "nuevo"); len(filas) != 1 {
		t.Fatalf("lo nuevo queda: %+v", filas)
	}
}

func TestResumenUsoTexto(t *testing.T) {
	r, ahora := nuevoRegistro(t)
	vacio, _ := r.Resumen(context.Background(), "acme", ahora.Add(-time.Hour))
	if txt := vacio.Texto(); !strings.Contains(txt, `"acme"`) || !strings.Contains(txt, "Todavía no se entregó ni se usó") {
		t.Fatalf("vacío:\n%s", txt)
	}
	r.Entrega("acme", "s1", BloqueEntorno, 30)
	r.Entrega("acme", "s2", BloqueEntorno, 12)
	r.Uso("acme", "s1", BloqueEntorno, domain.UsoHerramienta)
	r.Uso("acme", "s9", BloqueMemoria, domain.UsoHerramienta)
	u, _ := r.Resumen(context.Background(), "acme", ahora.Add(-time.Hour))
	txt := u.Texto()
	for _, quiero := range []string{
		"entorno", "2 entregas (42 tokens) a 2 sesiones", "1 uso (herramienta 1)", "lo usaron 1 de 2",
		"memoria     sin entregas · 1 uso (herramienta 1) · 1 uso sin entrega previa", "terminales  sin entregas ni usos",
	} {
		if !strings.Contains(txt, quiero) {
			t.Errorf("falta %q en:\n%s", quiero, txt)
		}
	}
}

func TestBloqueDeHerramienta(t *testing.T) {
	for nombre, quiero := range map[string]Bloque{
		"mcp__amnesia-env__env_status":  BloqueEntorno,
		"mcp__amnesia-env__env_logs":    BloqueEntorno,
		"mcp__amnesia-env__env_tests":   BloqueEntorno,
		"mcp__amnesia-env__env_errors":  BloqueEntorno,
		"mcp__amnesia-env__env_request": BloqueEntorno,
		"mcp__amnesia__terminal_list":   BloqueTerminales,
		"mcp__amnesia__terminal_output": BloqueTerminales,
		"mcp__amnesia__mem_search":      BloqueMemoria,
		"mcp__amnesia__mem_get":         BloqueMemoria,
		"mcp__amnesia__mem_timeline":    BloqueMemoria,
	} {
		if b, ok := BloqueDeHerramienta(nombre); !ok || b != quiero {
			t.Errorf("%s = %q %v, quiero %s", nombre, b, ok, quiero)
		}
	}
	for _, no := range []string{
		"mcp__amnesia__mem_note", "mcp__amnesia__mem_decide", "mcp__amnesia__context_changes", "mcp__amnesia__card_get",
		"mcp__amnesia-env__env_up", "mcp__amnesia-env__env_down", "mcp__amnesia-env__env_action",
		"mcp__amnesia-env__env_snapshot", "mcp__amnesia-env__env_restore", "mcp__amnesia-env__env_",
		"mcp__otro__env_status", "env_status", "Read", "", "mcp__amnesia-env__",
	} {
		if b, ok := BloqueDeHerramienta(no); ok {
			t.Errorf("%q no es un bloque: %q", no, b)
		}
	}
}

func TestBloqueDeArchivo(t *testing.T) {
	for ruta, quiero := range map[string]bool{
		"/home/ana/.amnesia/relevos/abc123.md": true,
		`C:\Users\ana\relevos\abc.md`:          true,
		"relevos/x.md":                         true,
		"relevos/x.txt":                        false,
		"/repo/docs/relevos.md":                false,
		"/repo/docs/relevos/sub/x.md":          false,
		"":                                     false,
	} {
		if _, ok := BloqueDeArchivo(ruta); ok != quiero {
			t.Errorf("BloqueDeArchivo(%q) = %v, quiero %v", ruta, ok, quiero)
		}
	}
}

func TestBloqueDeAvisoYTokensPorBloque(t *testing.T) {
	avisos := []Aviso{
		{Tipo: domain.AvisoTipoEntorno, Clave: "entorno", Prioridad: domain.PrioridadAlta, Resumen: "El entorno cayó. Mira env_status."},
		{Tipo: domain.AvisoTipoTerminal, Clave: "terminal:t1", Prioridad: domain.PrioridadInfo, Resumen: "La terminal t1 está bloqueada."},
		{Tipo: domain.AvisoTipoDecision, Clave: "hilo-decision:o1", Prioridad: domain.PrioridadNormal, Resumen: "Decisión en el hilo: usar cola."},
		{Tipo: domain.AvisoTipoDecision, Clave: "decision:7", Prioridad: domain.PrioridadNormal, Resumen: "Decisión en la tarjeta."},
		{Tipo: domain.AvisoTipoSpec, Clave: "spec", Prioridad: domain.PrioridadNormal, Resumen: "La spec cambió."},
	}
	quiero := []struct {
		b  Bloque
		ok bool
	}{{BloqueEntorno, true}, {BloqueTerminales, true}, {BloqueMemoria, true}, {"", false}, {"", false}}
	for i, a := range avisos {
		if b, ok := BloqueDeAviso(a); ok != quiero[i].ok || b != quiero[i].b {
			t.Errorf("aviso %d: %q %v", i, b, ok)
		}
	}
	tk := TokensPorBloque(avisos)
	if len(tk) != 3 || tk[BloqueEntorno] != Tokens(Linea(avisos[0])) || tk[BloqueTerminales] <= 0 || tk[BloqueMemoria] <= 0 {
		t.Fatalf("tokens por bloque: %+v", tk)
	}
}
