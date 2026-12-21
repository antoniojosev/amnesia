package mcpcard

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mark3labs/mcp-go/client"
	"github.com/mark3labs/mcp-go/client/transport"
	"github.com/mark3labs/mcp-go/mcp"

	"github.com/antoniojosev/amnesia/internal/agente"
	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/hub"
)

func TestHerramientasDeTarjeta(t *testing.T) {
	ctx := context.Background()
	h, _ := hub.Abrir(ctx, hub.NewMemStore())
	svc := app.NuevoServicio(h)
	olga := domain.Autor{Tipo: domain.AutorPersona, ID: "olga"}
	if _, err := svc.NuevoTablero(ctx, "per", "PER", "Personal", []string{"olga", "mateo"}, olga); err != nil {
		t.Fatal(err)
	}
	tj, _ := svc.CrearTarjeta(ctx, "per", olga, app.NuevaTarjeta{Titulo: "Mapa", Estado: "en-curso", Responsable: "olga", Spec: "Qué\nmapa\n\nHecho cuando\n- [ ] filtra\n- [ ] radio"})
	reg := agente.NuevoRegistro()
	reg.Registrar(agente.Sesion{ID: "s1", Tablero: "per", Tarjeta: tj.ID})
	reg.Registrar(agente.Sesion{ID: "suelta", Workspace: "personal"}) // sesión sin tarjeta

	mux := http.NewServeMux()
	mux.Handle("/mcp", Nuevo(Deps{Svc: svc, Contextos: app.Contextos{Svc: svc}, Sesiones: reg, Persona: "olga", Version: "test"}))
	srv := httptest.NewServer(mux)
	defer srv.Close()

	conectar := func(sesion string) *client.Client {
		c, err := client.NewStreamableHttpClient(srv.URL+"/mcp", transport.WithHTTPHeaders(map[string]string{agente.CabeceraSesion: sesion}))
		if err != nil {
			t.Fatal(err)
		}
		if err := c.Start(ctx); err != nil {
			t.Fatal(err)
		}
		req := mcp.InitializeRequest{}
		req.Params.ProtocolVersion = mcp.LATEST_PROTOCOL_VERSION
		req.Params.ClientInfo = mcp.Implementation{Name: "test", Version: "0"}
		if _, err := c.Initialize(ctx, req); err != nil {
			t.Fatal(err)
		}
		return c
	}
	llamar := func(c *client.Client, nombre string, args map[string]any) (string, bool) {
		req := mcp.CallToolRequest{}
		req.Params.Name, req.Params.Arguments = nombre, args
		res, err := c.CallTool(ctx, req)
		if err != nil {
			t.Fatalf("%s: %v", nombre, err)
		}
		var b strings.Builder
		for _, x := range res.Content {
			if tc, ok := x.(mcp.TextContent); ok {
				b.WriteString(tc.Text)
			}
		}
		return b.String(), res.IsError
	}

	c := conectar("s1")
	tools, err := c.ListTools(ctx, mcp.ListToolsRequest{})
	if err != nil || len(tools.Tools) != 19 { // card_*, spec_reason, subtask_create, mem_* e hilo_* (con thread_finish)
		t.Fatalf("herramientas: %v %d", err, len(tools.Tools))
	}
	if txt, e := llamar(c, "card_get", nil); e || !strings.Contains(txt, "1. [ ] filtra") {
		t.Fatalf("card_get: %s", txt)
	}
	llamar(c, "card_note", map[string]any{"texto": "capa de mapa lista"})
	llamar(c, "card_decide", map[string]any{"que": "filtrar por estado", "por_que": "DEC-032", "alternativas": []any{"radio fijo"}})
	llamar(c, "card_problem", map[string]any{"texto": "H3 no es jerárquico exacto"})
	if txt, e := llamar(c, "card_check", map[string]any{"numero": 1}); e {
		t.Fatalf("check: %s", txt)
	}
	if txt, e := llamar(c, "card_check", map[string]any{"numero": 9}); !e {
		t.Fatalf("casilla 9 no existe: %s", txt)
	}
	if txt, e := llamar(c, "card_status", map[string]any{"columna": "hecho"}); !e || !strings.Contains(txt, "persona") {
		t.Fatalf("el agente no lleva a hecho: %s", txt)
	}
	if txt, e := llamar(c, "card_status", map[string]any{"columna": "revision"}); e {
		t.Fatalf("a revisión sí: %s", txt)
	}

	got, _ := svc.Tarjeta("per", tj.ID)
	if got.Estado != "revision" || len(got.Bitacora) != 1 || len(got.Decisiones) != 1 || got.Decisiones[0].Alternativas[0] != "radio fijo" ||
		len(got.Problemas) != 1 || !got.Spec[0].HechoCuando[0].Marcada || got.Bitacora[0].Autor.Tipo != domain.AutorAgente || got.Bitacora[0].Autor.Persona != "olga" {
		t.Fatalf("tarjeta tras MCP: %+v", got)
	}

	// Una sesión desconocida no puede escribir en ninguna tarjeta.
	ajena := conectar("otra")
	if txt, e := llamar(ajena, "card_note", map[string]any{"texto": "x"}); !e || !strings.Contains(txt, "no la lanzó amnesia") {
		t.Fatalf("sesión ajena: %s", txt)
	}
	// Una sesión de amnesia sin tarjeta tampoco: el error lo explica en vez de tocar tarjeta alguna.
	suelta := conectar("suelta")
	if txt, e := llamar(suelta, "card_note", map[string]any{"texto": "x"}); !e || !strings.Contains(txt, "no tiene tarjeta") {
		t.Fatalf("sesión sin tarjeta: %s", txt)
	}
}
