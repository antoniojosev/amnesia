package app

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/agente"
	"github.com/antoniojosev/amnesia/internal/canal"
	"github.com/antoniojosev/amnesia/internal/domain"
)

func usoDe(t *testing.T, tr *Trabajo, ws string) map[domain.BloqueContexto]domain.ResumenBloque {
	t.Helper()
	u, err := tr.UsoDeContexto(t.Context(), ws, time.Now().Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	out := map[domain.BloqueContexto]domain.ResumenBloque{}
	for _, b := range u.Bloques {
		out[b.Bloque] = b
	}
	return out
}

// El contexto de arranque anota lo que entrega: la señal del entorno de la tarjeta
// (solo si hay algo que decir) y la memoria del workspace si tiene algo (sin contar
// la tarjeta, que no es un bloque, ni la línea de commits).
func TestInicioAnotaLaEntregaDelEntornoYDeLaMemoria(t *testing.T) {
	e := nuevoEntornoPaquete(t)
	e.tr.Entornos = &Entornos{Trabajo: e.tr}
	c := Contextos{Svc: e.tr.Svc, Trabajo: e.tr}
	ses := agente.Sesion{ID: "s1", Tablero: "ls", Tarjeta: e.tj.ID, Workspace: "personal"}

	if _, _, err := c.Inicio(ses); err != nil {
		t.Fatal(err)
	}
	if b := usoDe(t, e.tr, "personal")[domain.BloqueEntorno]; b.Entregas != 0 {
		t.Fatalf("un entorno sano no entrega nada: %+v", b)
	}
	if b := usoDe(t, e.tr, "personal")[domain.BloqueMemoria]; b.Entregas != 0 {
		t.Fatalf("sin memoria no hay entrega (la línea de commits no cuenta): %+v", b)
	}
	e.observar(t, "personal", domain.Observacion{Tipo: domain.ObsConvencion, Titulo: "Tests con tablas", Texto: "Los tests usan tablas."})
	if _, err := e.tr.Svc.publicar(e.ctx, "ls", domain.EvEntornoCambiado, e.tj.ID, agenteA, domain.PayloadEntorno{Entorno: domain.Entorno{
		Slug: "ls-001", Estado: domain.EntornoCaido, Motivo: "el proceso terminó"}}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.Inicio(ses); err != nil {
		t.Fatal(err)
	}
	u := usoDe(t, e.tr, "personal")
	if b := u[domain.BloqueEntorno]; b.Entregas != 1 || b.Tokens <= 0 || b.UsosTotal != 0 {
		t.Fatalf("entorno: %+v", b)
	}
	if b := u[domain.BloqueMemoria]; b.Entregas != 1 || b.Tokens <= 0 {
		t.Fatalf("memoria: %+v", b)
	}
	if b := u[domain.BloqueRelevo]; b.Entregas != 0 {
		t.Fatalf("relevo: %+v", b)
	}
	// Otro workspace, sin nada.
	if b := usoDe(t, e.tr, "empresa")[domain.BloqueEntorno]; b.Entregas != 0 {
		t.Fatalf("el registro es por workspace: %+v", b)
	}

	// Sin tarjeta no hay entorno que entregar, y sin entornos en el daemon tampoco.
	if _, _, err := c.Inicio(agente.Sesion{ID: "s2", Workspace: "personal"}); err != nil {
		t.Fatal(err)
	}
	if b := usoDe(t, e.tr, "personal")[domain.BloqueEntorno]; b.Entregas != 1 {
		t.Fatalf("una sesión sin tarjeta no recibe entorno: %+v", b)
	}
}

func TestAlUsarHerramientaAnotaElUsoDelBloque(t *testing.T) {
	e := nuevoEntornoPaquete(t)
	// Sin workspace en la sesión: se deduce del tablero.
	ses := agente.Sesion{ID: "s1", Tablero: "ls", Tarjeta: e.tj.ID}
	llamar := func(nombre string, entrada any) {
		b, _ := json.Marshal(entrada)
		e.tr.AlUsarHerramienta(ses, nombre, b)
	}
	llamar("mcp__amnesia-env__env_status", map[string]any{})
	llamar("mcp__amnesia__mem_search", map[string]any{"q": "x"})
	llamar("mcp__amnesia__mem_note", map[string]any{"titulo": "x"}) // escribir no es usar
	llamar("Read", map[string]any{"file_path": "/h/.amnesia/relevos/r1.md"})
	llamar("Read", map[string]any{"file_path": "/h/repo/README.md"})
	llamar("Read", "no es un objeto")
	llamar("Bash", map[string]any{"command": "ls"})
	llamar("", nil)

	u := usoDe(t, e.tr, "personal")
	if b := u[domain.BloqueEntorno]; b.UsosHerramienta != 1 || b.UsosSinEntrega != 1 {
		t.Fatalf("entorno: %+v", b)
	}
	if b := u[domain.BloqueMemoria]; b.UsosHerramienta != 1 || b.UsosTotal != 1 {
		t.Fatalf("memoria: %+v", b)
	}
	if b := u[domain.BloqueRelevo]; b.UsosArchivo != 1 || b.UsosTotal != 1 {
		t.Fatalf("relevo: %+v", b)
	}
	if b := u[domain.BloqueTerminales]; b.UsosTotal != 0 {
		t.Fatalf("terminales: %+v", b)
	}
	// Una sesión que no se sabe de qué workspace es no anota nada.
	e.tr.AlUsarHerramienta(agente.Sesion{ID: "suelta"}, "mcp__amnesia-env__env_status", nil)
	if b := usoDe(t, e.tr, "personal")[domain.BloqueEntorno]; b.UsosTotal != 1 {
		t.Fatalf("sesión sin workspace: %+v", b)
	}
}

func TestUsoDeContextoErroresYSinMemoria(t *testing.T) {
	e := nuevoEntornoPaquete(t)
	if _, err := e.tr.UsoDeContexto(t.Context(), "no-existe", time.Time{}); !errors.Is(err, ErrWorkspaceDesconocido) {
		t.Fatalf("workspace desconocido: %v", err)
	}
	sin := &Trabajo{Svc: e.tr.Svc}
	sin.UsarWorkspaces(nil)
	// Sin memoria no hay registro y nada falla hacia el agente.
	sin.AlUsarHerramienta(agente.Sesion{ID: "s", Workspace: "personal"}, "mcp__amnesia-env__env_status", nil)
	sin.registrarEntrega(agente.Sesion{ID: "s", Workspace: "personal"}, canal.BloqueEntorno, 10)
	var nulo *Trabajo
	nulo.registrarUso(agente.Sesion{ID: "s"}, canal.BloqueEntorno, domain.UsoHerramienta)
}
