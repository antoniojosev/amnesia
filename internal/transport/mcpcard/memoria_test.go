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

	"github.com/antoniojosev/amnesia/internal/adapters/memstore"
	"github.com/antoniojosev/amnesia/internal/agente"
	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/hub"
	"github.com/antoniojosev/amnesia/internal/memoria"
)

// bancoMCP monta el servidor MCP con memoria y un tablero real, y da clientes por sesión.
type bancoMCP struct {
	t   *testing.T
	ctx context.Context
	svc *app.Servicio
	mem *memoria.Servicio
	reg *agente.Registro
	srv *httptest.Server
}

func nuevoBancoMCP(t *testing.T, conMemoria bool) *bancoMCP {
	t.Helper()
	ctx := context.Background()
	h, _ := hub.Abrir(ctx, hub.NewMemStore())
	svc := app.NuevoServicio(h)
	olga := domain.Autor{Tipo: domain.AutorPersona, ID: "olga"}
	if _, err := svc.NuevoTablero(ctx, "per", "PER", "Personal", []string{"olga"}, olga); err != nil {
		t.Fatal(err)
	}
	b := &bancoMCP{t: t, ctx: ctx, svc: svc, reg: agente.NuevoRegistro()}
	deps := Deps{Svc: svc, Contextos: app.Contextos{Svc: svc}, Sesiones: b.reg, Persona: "olga", Version: "test"}
	if conMemoria {
		al := &memstore.Almacenes{Dir: t.TempDir()}
		t.Cleanup(func() { _ = al.Cerrar() })
		b.mem = &memoria.Servicio{Almacenes: al, Reflejo: app.ReflejoHub{Svc: svc}}
		deps.Memoria = b.mem
	}
	mux := http.NewServeMux()
	mux.Handle("/mcp", Nuevo(deps))
	b.srv = httptest.NewServer(mux)
	t.Cleanup(b.srv.Close)
	return b
}

func (b *bancoMCP) tarjeta(titulo string) domain.Tarjeta {
	b.t.Helper()
	tj, err := b.svc.CrearTarjeta(b.ctx, "per", domain.Autor{Tipo: domain.AutorPersona, ID: "olga"},
		app.NuevaTarjeta{Titulo: titulo, Estado: "en-curso", Responsable: "olga", Spec: "Qué\nalgo\n\nHecho cuando\n- [ ] listo"})
	if err != nil {
		b.t.Fatal(err)
	}
	return tj
}

// sesion devuelve una función que llama herramientas como esa sesión.
func (b *bancoMCP) sesion(id string) func(nombre string, args map[string]any) (string, bool) {
	b.t.Helper()
	c, err := client.NewStreamableHttpClient(b.srv.URL+"/mcp", transport.WithHTTPHeaders(map[string]string{agente.CabeceraSesion: id}))
	if err != nil {
		b.t.Fatal(err)
	}
	if err := c.Start(b.ctx); err != nil {
		b.t.Fatal(err)
	}
	req := mcp.InitializeRequest{}
	req.Params.ProtocolVersion = mcp.LATEST_PROTOCOL_VERSION
	req.Params.ClientInfo = mcp.Implementation{Name: "test", Version: "0"}
	if _, err := c.Initialize(b.ctx, req); err != nil {
		b.t.Fatal(err)
	}
	return func(nombre string, args map[string]any) (string, bool) {
		b.t.Helper()
		r := mcp.CallToolRequest{}
		r.Params.Name, r.Params.Arguments = nombre, args
		res, err := c.CallTool(b.ctx, r)
		if err != nil {
			b.t.Fatalf("%s: %v", nombre, err)
		}
		var sb strings.Builder
		for _, x := range res.Content {
			if tc, ok := x.(mcp.TextContent); ok {
				sb.WriteString(tc.Text)
			}
		}
		return sb.String(), res.IsError
	}
}

func idDe(t *testing.T, respuesta string) string {
	t.Helper()
	_, resto, ok := strings.Cut(respuesta, "id ")
	if !ok {
		t.Fatalf("la respuesta no trae id: %q", respuesta)
	}
	id, _, _ := strings.Cut(resto, ")")
	id, _, _ = strings.Cut(id, ";")
	return strings.TrimSpace(id)
}

// El criterio del hito: el agente guarda una decisión sin tarjeta y la encuentra
// en la sesión siguiente. Y lo de un workspace no se ve desde otro.
func TestMemDecideSinTarjetaYMemSearchEnLaSesionSiguiente(t *testing.T) {
	b := nuevoBancoMCP(t, true)
	b.reg.Registrar(agente.Sesion{ID: "s1", Workspace: "personal", Repo: "api"})
	b.reg.Registrar(agente.Sesion{ID: "s2", Workspace: "personal", Repo: "api"})
	b.reg.Registrar(agente.Sesion{ID: "otra", Workspace: "empresa", Repo: "api"})

	s1 := b.sesion("s1")
	txt, e := s1("mem_decide", map[string]any{
		"que": "El webhook de pagos se procesa con una cola", "por_que": "Reintenta si el cobro falla; el proveedor no reintenta más de 3 veces",
		"tema": "Pagos/Webhook", "alternativas": []any{"procesarlo síncrono"},
	})
	if e || !strings.Contains(txt, "Guardado en la memoria (decision") || strings.Contains(txt, "tarjeta") {
		t.Fatalf("mem_decide: %v %s", e, txt)
	}
	id := idDe(t, txt)

	// Sesión siguiente (otra sesión, mismo workspace): lo encuentra.
	s2 := b.sesion("s2")
	txt, e = s2("mem_search", map[string]any{"q": "webhook pagos"})
	if e || !strings.Contains(txt, id) || !strings.Contains(txt, "El webhook de pagos se procesa con una cola") ||
		!strings.Contains(txt, "tema pagos/webhook") || !strings.Contains(txt, "repo api") {
		t.Fatalf("mem_search: %v %s", e, txt)
	}
	if txt, _ = s2("mem_search", map[string]any{"q": "webhook", "tipo": "decision", "repo": "api"}); !strings.Contains(txt, id) {
		t.Fatalf("con filtros: %s", txt)
	}
	if txt, _ = s2("mem_search", map[string]any{"q": "webhook", "tipo": "problema"}); !strings.Contains(txt, "Sin resultados") {
		t.Fatalf("otro tipo: %s", txt)
	}
	if txt, _ = s2("mem_search", map[string]any{"q": "webhook", "repo": "web"}); !strings.Contains(txt, "Sin resultados") {
		t.Fatalf("otro repo: %s", txt)
	}
	// Las alternativas son buscables.
	if txt, _ = s2("mem_search", map[string]any{"q": "síncrono"}); !strings.Contains(txt, id) {
		t.Fatalf("alternativas: %s", txt)
	}

	// mem_get da la entrada completa.
	txt, e = s2("mem_get", map[string]any{"id": id})
	for _, quiere := range []string{"# El webhook de pagos se procesa con una cola", "decision", "vigente", "autor agente:s1", "tema: pagos/webhook",
		"repo: api", "sesión: s1", "Reintenta si el cobro falla", "Alternativas descartadas: procesarlo síncrono"} {
		if e || !strings.Contains(txt, quiere) {
			t.Fatalf("mem_get no contiene %q: %v %s", quiere, e, txt)
		}
	}

	// Otro workspace no la ve ni por búsqueda ni por id.
	empresa := b.sesion("otra")
	if txt, _ = empresa("mem_search", map[string]any{"q": "webhook"}); !strings.Contains(txt, "Sin resultados") {
		t.Fatalf("aislamiento por workspace: %s", txt)
	}
	if txt, e = empresa("mem_get", map[string]any{"id": id}); !e || !strings.Contains(txt, "no hay una entrada") {
		t.Fatalf("mem_get cruzado: %v %s", e, txt)
	}
}

func TestMemReemplazoPorTemaYMemTimeline(t *testing.T) {
	b := nuevoBancoMCP(t, true)
	b.reg.Registrar(agente.Sesion{ID: "s1", Workspace: "personal", Repo: "api"})
	s1 := b.sesion("s1")

	v1, _ := s1("mem_decide", map[string]any{"que": "Webhook síncrono", "por_que": "simple", "tema": "pagos/webhook"})
	v2, _ := s1("mem_decide", map[string]any{"que": "Webhook con cola", "por_que": "reintentos", "tema": "pagos/webhook"})
	if !strings.Contains(v2, "reemplaza a 1 anterior") {
		t.Fatalf("v2: %s", v2)
	}
	txt, _ := s1("mem_search", map[string]any{"q": "webhook"})
	if strings.Contains(txt, "Webhook síncrono") || !strings.Contains(txt, "Webhook con cola") {
		t.Fatalf("por omisión solo las vigentes: %s", txt)
	}
	txt, _ = s1("mem_search", map[string]any{"q": "webhook", "incluir_antiguas": true})
	if !strings.Contains(txt, "Webhook síncrono") || !strings.Contains(txt, "(reemplazada)") {
		t.Fatalf("con incluir_antiguas sale la historia: %s", txt)
	}
	if txt, _ = s1("mem_get", map[string]any{"id": idDe(t, v2)}); !strings.Contains(txt, "reemplaza a: "+idDe(t, v1)) {
		t.Fatalf("la cadena: %s", txt)
	}

	// Convención, problema y nota: cada tipo con su efecto.
	if txt, e := s1("mem_convention", map[string]any{"texto": "Las ramas se llaman tipo/slug", "tema": "ramas"}); e || !strings.Contains(txt, "convencion") {
		t.Fatalf("mem_convention: %v %s", e, txt)
	}
	if txt, e := s1("mem_problem", map[string]any{"texto": "El sandbox del proveedor cae los lunes\nVer logs"}); e || !strings.Contains(txt, "problema") {
		t.Fatalf("mem_problem: %v %s", e, txt)
	}
	if txt, e := s1("mem_note", map[string]any{"texto": "La tabla pagos tiene un índice parcial", "titulo": "Índice parcial en pagos"}); e || !strings.Contains(txt, "nota") {
		t.Fatalf("mem_note: %v %s", e, txt)
	}
	txt, _ = s1("mem_search", map[string]any{"q": "sandbox"})
	if !strings.Contains(txt, "El sandbox del proveedor cae los lunes — El sandbox del proveedor cae los lunes Ver logs") {
		t.Fatalf("el título sale de la primera línea y el texto queda completo: %s", txt)
	}

	// mem_timeline: cronológico, con las reemplazadas, acotado al repo de la sesión.
	txt, e := s1("mem_timeline", nil)
	if e {
		t.Fatalf("mem_timeline: %s", txt)
	}
	orden := []string{"Webhook síncrono", "Webhook con cola", "Las ramas se llaman tipo/slug", "El sandbox del proveedor", "Índice parcial en pagos"}
	prev := -1
	for _, q := range orden {
		i := strings.Index(txt, q)
		if i < 0 || i < prev {
			t.Fatalf("timeline fuera de orden en %q: %s", q, txt)
		}
		prev = i
	}
	if txt, _ = s1("mem_timeline", map[string]any{"repo": "web"}); !strings.Contains(txt, "No hay nada") {
		t.Fatalf("filtro por repo: %s", txt)
	}
	if txt, _ = s1("mem_timeline", map[string]any{"desde": "2999-01-01"}); !strings.Contains(txt, "No hay nada") {
		t.Fatalf("filtro desde: %s", txt)
	}
	if txt, e = s1("mem_timeline", map[string]any{"desde": "ayer"}); !e || !strings.Contains(txt, "fecha") {
		t.Fatalf("fecha inválida: %v %s", e, txt)
	}
}

func TestMemValidacionesYSesionesSinMemoria(t *testing.T) {
	b := nuevoBancoMCP(t, true)
	b.reg.Registrar(agente.Sesion{ID: "s1", Workspace: "personal"})
	b.reg.Registrar(agente.Sesion{ID: "sinws"})
	s1 := b.sesion("s1")
	for nombre, args := range map[string]map[string]any{
		"mem_decide":     {"que": "x", "por_que": " "},
		"mem_note":       {"texto": "  "},
		"mem_search":     {"q": " "},
		"mem_get":        {"id": "no-existe"},
		"mem_problem":    {"texto": ""},
		"mem_convention": {"texto": "  "},
	} {
		if txt, e := s1(nombre, args); !e {
			t.Errorf("%s con %v debería fallar: %s", nombre, args, txt)
		}
	}
	if txt, e := s1("mem_search", map[string]any{"q": "x", "tipo": "chisme"}); !e || !strings.Contains(txt, "no válido") {
		t.Errorf("tipo inválido: %s", txt)
	}

	if txt, e := b.sesion("desconocida")("mem_search", map[string]any{"q": "x"}); !e || !strings.Contains(txt, "no la lanzó amnesia") {
		t.Errorf("sesión ajena: %s", txt)
	}
	if txt, e := b.sesion("sinws")("mem_note", map[string]any{"texto": "x"}); !e || !strings.Contains(txt, "no tiene workspace") {
		t.Errorf("sesión sin workspace: %s", txt)
	}

	sin := nuevoBancoMCP(t, false)
	sin.reg.Registrar(agente.Sesion{ID: "s1", Workspace: "personal"})
	if txt, e := sin.sesion("s1")("mem_note", map[string]any{"texto": "x"}); !e || !strings.Contains(txt, "no tiene memoria") {
		t.Errorf("host sin memoria: %s", txt)
	}
}

// card_note, card_decide y card_problem escriben doble: en la memoria del
// workspace (ligadas a la tarjeta, la sesión y el repo) y en el tablero.
func TestCardEscribeDobleEnMemoriaYTablero(t *testing.T) {
	b := nuevoBancoMCP(t, true)
	tj := b.tarjeta("Mapa")
	b.reg.Registrar(agente.Sesion{ID: "s1", Workspace: "personal", Repo: "api", Tablero: "per", Tarjeta: tj.ID})
	s1 := b.sesion("s1")

	for _, c := range []struct {
		herr string
		args map[string]any
	}{
		{"card_note", map[string]any{"texto": "capa de mapa lista"}},
		{"card_decide", map[string]any{"que": "filtrar por estado", "por_que": "DEC-032", "alternativas": []any{"radio fijo"}}},
		{"card_problem", map[string]any{"texto": "H3 no es jerárquico exacto"}},
	} {
		if txt, e := s1(c.herr, c.args); e {
			t.Fatalf("%s: %s", c.herr, txt)
		}
	}

	// Tablero: igual que siempre, con las alternativas y el autor agente.
	got, _ := b.svc.Tarjeta("per", tj.ID)
	if len(got.Bitacora) != 1 || got.Bitacora[0].Texto != "capa de mapa lista" || got.Bitacora[0].Autor.Tipo != domain.AutorAgente || got.Bitacora[0].Autor.Persona != "olga" ||
		len(got.Decisiones) != 1 || got.Decisiones[0].Que != "filtrar por estado" || got.Decisiones[0].PorQue != "DEC-032" ||
		len(got.Decisiones[0].Alternativas) != 1 || got.Decisiones[0].Alternativas[0] != "radio fijo" ||
		len(got.Problemas) != 1 || got.Problemas[0].Texto != "H3 no es jerárquico exacto" {
		t.Fatalf("tarjeta: %+v", got)
	}

	// Memoria: las tres, con sus vínculos.
	rs, err := b.mem.Buscar(b.ctx, "personal", memstore.Consulta{Tarjeta: tj.ID})
	if err != nil || len(rs) != 3 {
		t.Fatalf("memoria: %d %v", len(rs), err)
	}
	porTipo := map[domain.TipoObs]domain.Observacion{}
	for _, r := range rs {
		porTipo[r.Observacion.Tipo] = r.Observacion
		o := r.Observacion
		if o.Tarjeta != tj.ID || o.Sesion != "s1" || o.Repo != "api" || o.Autor != "agente:s1" || o.Workspace != "personal" {
			t.Fatalf("vínculos: %+v", o)
		}
	}
	if o := porTipo[domain.ObsNota]; o.Titulo != "capa de mapa lista" || o.Texto != "" {
		t.Fatalf("nota: %+v", o)
	}
	if o := porTipo[domain.ObsDecision]; o.Titulo != "filtrar por estado" || !strings.Contains(o.Texto, "DEC-032") || !strings.Contains(o.Texto, "radio fijo") {
		t.Fatalf("decisión: %+v", o)
	}
	if o := porTipo[domain.ObsProblema]; o.Titulo != "H3 no es jerárquico exacto" {
		t.Fatalf("problema: %+v", o)
	}

	// Y la memoria la encuentra otra sesión, con o sin tarjeta.
	b.reg.Registrar(agente.Sesion{ID: "s2", Workspace: "personal"})
	if txt, _ := b.sesion("s2")("mem_search", map[string]any{"q": "estado", "tipo": "decision"}); !strings.Contains(txt, "filtrar por estado") || !strings.Contains(txt, tj.ID) {
		t.Fatalf("otra sesión: %s", txt)
	}

	// mem_note en una sesión con tarjeta también llega al tablero; una convención no (no tiene equivalente).
	if txt, e := s1("mem_note", map[string]any{"texto": "nota por mem"}); e || !strings.Contains(txt, "También quedó en tu tarjeta") {
		t.Fatalf("mem_note con tarjeta: %v %s", e, txt)
	}
	if txt, e := s1("mem_convention", map[string]any{"texto": "regla"}); e || strings.Contains(txt, "tarjeta") {
		t.Fatalf("mem_convention: %v %s", e, txt)
	}
	got, _ = b.svc.Tarjeta("per", tj.ID)
	if len(got.Bitacora) != 2 || got.Bitacora[1].Texto != "nota por mem" {
		t.Fatalf("bitácora: %+v", got.Bitacora)
	}
}

func TestCardSinMemoriaSigueEscribiendoEnElTablero(t *testing.T) {
	b := nuevoBancoMCP(t, false)
	tj := b.tarjeta("Mapa")
	b.reg.Registrar(agente.Sesion{ID: "s1", Workspace: "personal", Tablero: "per", Tarjeta: tj.ID})
	s1 := b.sesion("s1")
	s1("card_note", map[string]any{"texto": "una nota\ncon dos líneas"})
	s1("card_decide", map[string]any{"que": "A", "por_que": "B"})
	s1("card_problem", map[string]any{"texto": "P"})
	got, _ := b.svc.Tarjeta("per", tj.ID)
	if len(got.Bitacora) != 1 || got.Bitacora[0].Texto != "una nota\ncon dos líneas" || len(got.Decisiones) != 1 || len(got.Problemas) != 1 {
		t.Fatalf("%+v", got)
	}
	if txt, e := s1("card_decide", map[string]any{"que": "A", "por_que": " "}); !e || !strings.Contains(txt, "qué y por qué") {
		t.Fatalf("decisión incompleta: %v %s", e, txt)
	}
}

// Una nota de varias líneas conserva el texto entero en la tarjeta y la memoria.
func TestCardNoteMultilineaConservaElTextoEnAmbos(t *testing.T) {
	b := nuevoBancoMCP(t, true)
	tj := b.tarjeta("Mapa")
	b.reg.Registrar(agente.Sesion{ID: "s1", Workspace: "personal", Tablero: "per", Tarjeta: tj.ID})
	b.sesion("s1")("card_note", map[string]any{"texto": "primera línea\nsegunda línea"})
	got, _ := b.svc.Tarjeta("per", tj.ID)
	if len(got.Bitacora) != 1 || got.Bitacora[0].Texto != "primera línea\nsegunda línea" {
		t.Fatalf("tarjeta: %+v", got.Bitacora)
	}
	rs, _ := b.mem.Buscar(b.ctx, "personal", memstore.Consulta{Tarjeta: tj.ID})
	if len(rs) != 1 || rs[0].Observacion.Titulo != "primera línea" || rs[0].Observacion.Texto != "primera línea\nsegunda línea" {
		t.Fatalf("memoria: %+v", rs)
	}
}

// Si el reflejo al tablero falla (la tarjeta ya no existe), la memoria conserva
// lo escrito y el agente recibe un éxito con aviso, no un error: un error
// invitaría a reintentar y duplicaría la observación en la memoria.
func TestCardConFalloDeReflejoAvisaSinPedirReintento(t *testing.T) {
	b := nuevoBancoMCP(t, true)
	b.reg.Registrar(agente.Sesion{ID: "s1", Workspace: "personal", Tablero: "per", Tarjeta: "PER-999"})
	for _, c := range []struct {
		herr string
		args map[string]any
	}{
		{"card_note", map[string]any{"texto": "algo"}},
		{"card_decide", map[string]any{"que": "A", "por_que": "B"}},
		{"card_problem", map[string]any{"texto": "P"}},
	} {
		txt, e := b.sesion("s1")(c.herr, c.args)
		if e || !strings.Contains(txt, "Guardado en la memoria, pero la tarjeta no se actualizó") || !strings.Contains(txt, "No lo reintentes") {
			t.Fatalf("%s: error=%v %s", c.herr, e, txt)
		}
	}
	rs, _ := b.mem.Buscar(b.ctx, "personal", memstore.Consulta{Tarjeta: "PER-999"})
	if len(rs) != 3 {
		t.Fatalf("la memoria conserva cada una una sola vez: %d", len(rs))
	}
}

// Una memoria sin Reflejo configurado no deja la tarjeta sin lo que el agente
// anota: card_* escribe directo en el tablero.
func TestCardMemoriaSinReflejoEscribeDirectoEnElTablero(t *testing.T) {
	b := nuevoBancoMCP(t, true)
	b.mem.Reflejo = nil
	tj := b.tarjeta("Mapa")
	b.reg.Registrar(agente.Sesion{ID: "s1", Workspace: "personal", Tablero: "per", Tarjeta: tj.ID})
	s1 := b.sesion("s1")
	for _, c := range []struct {
		herr string
		args map[string]any
	}{
		{"card_note", map[string]any{"texto": "una nota"}},
		{"card_decide", map[string]any{"que": "A", "por_que": "B", "alternativas": []any{"C"}}},
		{"card_problem", map[string]any{"texto": "P"}},
	} {
		if txt, e := s1(c.herr, c.args); e || strings.Contains(txt, "no se actualizó") {
			t.Fatalf("%s: %v %s", c.herr, e, txt)
		}
	}
	got, _ := b.svc.Tarjeta("per", tj.ID)
	if len(got.Bitacora) != 1 || len(got.Decisiones) != 1 || got.Decisiones[0].Alternativas[0] != "C" || len(got.Problemas) != 1 {
		t.Fatalf("tablero: %+v", got)
	}
	if rs, _ := b.mem.Buscar(b.ctx, "personal", memstore.Consulta{Tarjeta: tj.ID}); len(rs) != 3 {
		t.Fatalf("memoria: %d", len(rs))
	}
}

// El tablero no tiene tope: un «qué» de más de 200 caracteres y una nota de más
// de 8000 bytes llegan enteros, aunque la memoria guarde una versión recortada.
func TestCardTextosLargosLleganEnterosAlTablero(t *testing.T) {
	b := nuevoBancoMCP(t, true)
	tj := b.tarjeta("Mapa")
	b.reg.Registrar(agente.Sesion{ID: "s1", Workspace: "personal", Tablero: "per", Tarjeta: tj.ID})
	s1 := b.sesion("s1")
	que := strings.Repeat("ñ", 300)
	nota := strings.Repeat("0123456789", 900) // 9000 bytes
	problema := strings.Repeat("é", 5000)     // 10000 bytes
	for _, c := range []struct {
		herr string
		args map[string]any
	}{
		{"card_decide", map[string]any{"que": que, "por_que": "porque sí"}},
		{"card_note", map[string]any{"texto": nota}},
		{"card_problem", map[string]any{"texto": problema}},
	} {
		if txt, e := s1(c.herr, c.args); e {
			t.Fatalf("%s: %s", c.herr, txt)
		}
	}
	got, _ := b.svc.Tarjeta("per", tj.ID)
	if len(got.Decisiones) != 1 || got.Decisiones[0].Que != que || got.Decisiones[0].PorQue != "porque sí" {
		t.Fatalf("el «qué» llegó cortado: %d runas", len([]rune(got.Decisiones[0].Que)))
	}
	if len(got.Bitacora) != 1 || got.Bitacora[0].Texto != nota {
		t.Fatalf("la nota llegó cortada: %d bytes", len(got.Bitacora[0].Texto))
	}
	if len(got.Problemas) != 1 || got.Problemas[0].Texto != problema {
		t.Fatalf("el problema llegó cortado: %d bytes", len(got.Problemas[0].Texto))
	}
	// La memoria guarda lo recortado, con tope.
	rs, _ := b.mem.Buscar(b.ctx, "personal", memstore.Consulta{Tarjeta: tj.ID, Tipos: []domain.TipoObs{domain.ObsNota}})
	if len(rs) != 1 || len(rs[0].Observacion.Texto) > memoria.MaxTextoObs+len("…") {
		t.Fatalf("memoria: %+v", rs)
	}
}
