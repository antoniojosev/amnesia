package mcpcard

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/antoniojosev/amnesia/internal/agente"
	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/hub"
)

// subtask_create crea una tarjeta hija de la del agente (por defecto) o de una de
// sus subtareas, con la spec que da, y la anota en la bitácora de la madre. Una
// tarjeta ajena no vale, y una sesión sin tarjeta no tiene dónde colgarla.
func TestCrearSubtareaPorMCP(t *testing.T) {
	ctx := context.Background()
	h, _ := hub.Abrir(ctx, hub.NewMemStore())
	svc := app.NuevoServicio(h)
	olga := domain.Autor{Tipo: domain.AutorPersona, ID: "olga"}
	if _, err := svc.NuevoTablero(ctx, "per", "PER", "Personal", []string{"olga"}, olga); err != nil {
		t.Fatal(err)
	}
	madre, _ := svc.CrearTarjeta(ctx, "per", olga, app.NuevaTarjeta{Titulo: "Mapa"})
	ajena, _ := svc.CrearTarjeta(ctx, "per", olga, app.NuevaTarjeta{Titulo: "Login"})
	reg := agente.NuevoRegistro()
	reg.Registrar(agente.Sesion{ID: "s1", Tablero: "per", Tarjeta: madre.ID})
	reg.Registrar(agente.Sesion{ID: "suelta", Workspace: "personal"})

	mux := http.NewServeMux()
	mux.Handle("/mcp", Nuevo(Deps{Svc: svc, Contextos: app.Contextos{Svc: svc}, Sesiones: reg, Persona: "olga", Version: "test"}))
	srv := httptest.NewServer(mux)
	defer srv.Close()

	// Por defecto, hija de la tarjeta de la sesión.
	txt, esError := llamadaMCP(t, srv.URL, "s1", "subtask_create", map[string]any{
		"titulo": "Endpoint de estados",
		"spec":   "Qué\nel endpoint\n\nHecho cuando\n- [ ] responde 200",
	})
	if esError || !strings.Contains(txt, "PER-003") || !strings.Contains(txt, madre.ID) {
		t.Fatalf("subtask_create (error=%v): %s", esError, txt)
	}
	hija, err := svc.Tarjeta("per", "PER-003")
	if err != nil || hija.Padre != madre.ID || hija.Titulo != "Endpoint de estados" || len(hija.Spec) != 1 || len(hija.Spec[0].HechoCuando) != 1 {
		t.Fatalf("hija creada por MCP: %v %+v", err, hija)
	}
	if hija.Responsable != "" || hija.Estado != "backlog" {
		t.Fatalf("la hija nace sin responsable en la columna inicial: %+v", hija)
	}
	m, _ := svc.Tarjeta("per", madre.ID)
	if len(m.Bitacora) != 1 || !strings.Contains(m.Bitacora[0].Texto, "PER-003") || m.Bitacora[0].Autor.Tipo != domain.AutorAgente {
		t.Fatalf("la madre anota la subtarea: %+v", m.Bitacora)
	}

	// Una subtarea de una subtarea suya, con «padre» explícito.
	if txt, e := llamadaMCP(t, srv.URL, "s1", "subtask_create", map[string]any{"titulo": "Test", "padre": hija.ID}); e {
		t.Fatalf("subtarea de una subtarea suya: %s", txt)
	}
	if nieta, _ := svc.Tarjeta("per", "PER-004"); nieta.Padre != hija.ID {
		t.Fatalf("nieta: %+v", nieta)
	}

	// Lo ajeno no: ni una tarjeta que no es suya ni una que no existe.
	for _, padre := range []string{ajena.ID, "PER-099"} {
		txt, e := llamadaMCP(t, srv.URL, "s1", "subtask_create", map[string]any{"titulo": "x", "padre": padre})
		if !e || !strings.Contains(txt, "propia tarjeta") {
			t.Fatalf("padre %s debía rechazarse (error=%v): %s", padre, e, txt)
		}
	}
	if ts, _ := svc.Tarjetas("per"); len(ts) != 4 {
		t.Fatalf("los rechazos no crean tarjetas: %d", len(ts))
	}
	if txt, e := llamadaMCP(t, srv.URL, "s1", "subtask_create", map[string]any{"titulo": "  "}); !e {
		t.Fatalf("sin título: %s", txt)
	}
	// Una sesión sin tarjeta no tiene madre posible; una desconocida, menos.
	if txt, e := llamadaMCP(t, srv.URL, "suelta", "subtask_create", map[string]any{"titulo": "x"}); !e || !strings.Contains(txt, "no tiene tarjeta") {
		t.Fatalf("sesión sin tarjeta: %s", txt)
	}
	if txt, e := llamadaMCP(t, srv.URL, "otra", "subtask_create", map[string]any{"titulo": "x"}); !e || !strings.Contains(txt, "no la lanzó amnesia") {
		t.Fatalf("sesión desconocida: %s", txt)
	}
}
