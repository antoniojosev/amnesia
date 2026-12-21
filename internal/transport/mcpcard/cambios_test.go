package mcpcard

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mark3labs/mcp-go/client"
	"github.com/mark3labs/mcp-go/client/transport"
	"github.com/mark3labs/mcp-go/mcp"

	"github.com/antoniojosev/amnesia/internal/agente"
	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/hub"
)

type cambiosFalsos struct {
	sesion agente.Sesion
	desde  time.Time
	avisos []domain.AvisoCanal
}

func (c *cambiosFalsos) Cambios(_ context.Context, s agente.Sesion, desde time.Time) ([]domain.AvisoCanal, error) {
	c.sesion, c.desde = s, desde
	return c.avisos, nil
}

func llamadaMCP(t *testing.T, srvURL, sesion, herramienta string, args map[string]any) (string, bool) {
	t.Helper()
	ctx := context.Background()
	c, err := client.NewStreamableHttpClient(srvURL+"/mcp", transport.WithHTTPHeaders(map[string]string{agente.CabeceraSesion: sesion}))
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
	r := mcp.CallToolRequest{}
	r.Params.Name, r.Params.Arguments = herramienta, args
	res, err := c.CallTool(ctx, r)
	if err != nil {
		t.Fatalf("%s: %v", herramienta, err)
	}
	var b strings.Builder
	for _, x := range res.Content {
		if tc, ok := x.(mcp.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	return b.String(), res.IsError
}

func TestContextoCambiosListaLosAvisosDeLaSesion(t *testing.T) {
	ctx := context.Background()
	h, _ := hub.Abrir(ctx, hub.NewMemStore())
	reg := agente.NuevoRegistro()
	reg.Registrar(agente.Sesion{ID: "s1", Tablero: "per", Tarjeta: "PER-001", Workspace: "personal"})
	t0 := time.Date(2026, 10, 20, 10, 0, 0, 0, time.Local)
	falso := &cambiosFalsos{avisos: []domain.AvisoCanal{
		{ID: "a", Prioridad: domain.PrioridadAlta, Resumen: "PER-001 pasó a «Revisión».", Fecha: t0, Entregado: t0},
		{ID: "b", Prioridad: domain.PrioridadNormal, Resumen: "La spec cambió (ahora v3).", Fecha: t0.Add(time.Minute), Entregado: t0.Add(time.Minute), Resumido: true, Cuenta: 2},
		{ID: "c", Prioridad: domain.PrioridadInfo, Resumen: "Nota de otro agente.", Fecha: t0.Add(2 * time.Minute)},
	}}
	mux := http.NewServeMux()
	mux.Handle("/mcp", Nuevo(Deps{Svc: app.NuevoServicio(h), Contextos: app.Contextos{}, Sesiones: reg, Persona: "ana", Version: "test", Avisos: falso}))
	srv := httptest.NewServer(mux)
	defer srv.Close()

	txt, esError := llamadaMCP(t, srv.URL, "s1", "context_changes", map[string]any{"desde": "2h"})
	if esError {
		t.Fatalf("context_changes: %s", txt)
	}
	for _, quiero := range []string{"[alta] PER-001 pasó a «Revisión». (ya te lo dije)", "[normal] La spec cambió (ahora v3). (te llegó resumido) — agrupa 2 cambios", "[info] Nota de otro agente. (nuevo)"} {
		if !strings.Contains(txt, quiero) {
			t.Errorf("falta %q en:\n%s", quiero, txt)
		}
	}
	if falso.sesion.ID != "s1" || falso.sesion.Tarjeta != "PER-001" {
		t.Fatalf("pide los cambios de la sesión de la cabecera: %+v", falso.sesion)
	}
	if d := time.Since(falso.desde); d < 2*time.Hour-time.Minute || d > 2*time.Hour+time.Minute {
		t.Fatalf("desde = hace 2 h: %v", d)
	}

	// Sin «desde» mira la última hora; un instante RFC 3339 vale.
	llamadaMCP(t, srv.URL, "s1", "context_changes", nil)
	if d := time.Since(falso.desde); d < time.Hour-time.Minute || d > time.Hour+time.Minute {
		t.Fatalf("por omisión, la última hora: %v", d)
	}
	llamadaMCP(t, srv.URL, "s1", "context_changes", map[string]any{"desde": "2026-10-20T10:00:00Z"})
	if !falso.desde.Equal(time.Date(2026, 10, 20, 10, 0, 0, 0, time.UTC)) {
		t.Fatalf("instante: %v", falso.desde)
	}
	// Un «desde» que no se entiende lo explica; una sesión que amnesia no lanzó no tiene avisos.
	if txt, e := llamadaMCP(t, srv.URL, "s1", "context_changes", map[string]any{"desde": "ayer"}); !e || !strings.Contains(txt, "RFC 3339") {
		t.Fatalf("desde inválido: %v %s", e, txt)
	}
	if txt, e := llamadaMCP(t, srv.URL, "ajena", "context_changes", nil); !e || !strings.Contains(txt, "no la lanzó amnesia") {
		t.Fatalf("sesión ajena: %v %s", e, txt)
	}
	// Sin cambios lo dice.
	falso.avisos = nil
	if txt, e := llamadaMCP(t, srv.URL, "s1", "context_changes", nil); e || !strings.HasPrefix(txt, "Nada cambió desde") {
		t.Fatalf("sin cambios: %v %s", e, txt)
	}
}

// Sin canal, la herramienta no se ofrece.
func TestContextoCambiosNoSeOfreceSinCanal(t *testing.T) {
	ctx := context.Background()
	h, _ := hub.Abrir(ctx, hub.NewMemStore())
	reg := agente.NuevoRegistro()
	reg.Registrar(agente.Sesion{ID: "s1"})
	mux := http.NewServeMux()
	mux.Handle("/mcp", Nuevo(Deps{Svc: app.NuevoServicio(h), Sesiones: reg, Version: "test"}))
	srv := httptest.NewServer(mux)
	defer srv.Close()
	c, _ := client.NewStreamableHttpClient(srv.URL + "/mcp")
	if err := c.Start(ctx); err != nil {
		t.Fatal(err)
	}
	req := mcp.InitializeRequest{}
	req.Params.ProtocolVersion = mcp.LATEST_PROTOCOL_VERSION
	req.Params.ClientInfo = mcp.Implementation{Name: "test", Version: "0"}
	if _, err := c.Initialize(ctx, req); err != nil {
		t.Fatal(err)
	}
	tools, err := c.ListTools(ctx, mcp.ListToolsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	for _, tl := range tools.Tools {
		if tl.Name == "context_changes" {
			t.Fatal("sin canal no debe ofrecerse context_changes")
		}
	}
}

func TestTextoCambiosRecortaLoMuyLargo(t *testing.T) {
	var as []domain.AvisoCanal
	for i := 0; i < maxCambios+5; i++ {
		as = append(as, domain.AvisoCanal{Prioridad: domain.PrioridadInfo, Resumen: "x", Fecha: time.Now()})
	}
	txt := textoCambios(as, time.Now())
	if !strings.Contains(txt, "hay 5 más antiguos") || strings.Count(txt, "\n- ") != maxCambios {
		t.Fatalf("%s", txt)
	}
}
