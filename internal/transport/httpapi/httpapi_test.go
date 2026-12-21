package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/diffstat"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/hub"
)

func servidor(t *testing.T) *httptest.Server {
	t.Helper()
	st := hub.NewMemStore()
	h, err := hub.Abrir(context.Background(), st)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	Registrar(mux, Dependencias{
		Servicio: app.NuevoServicio(h), Hub: h, Persona: "olga",
		Tableros: func() []string { ids, _ := st.Tableros(context.Background()); return ids },
	})
	s := httptest.NewServer(mux)
	t.Cleanup(s.Close)
	return s
}

func llamar(t *testing.T, s *httptest.Server, metodo, ruta, autor string, cuerpo any, salida any) int {
	t.Helper()
	var rd bytes.Reader
	if cuerpo != nil {
		b, _ := json.Marshal(cuerpo)
		rd = *bytes.NewReader(b)
	}
	req, _ := http.NewRequest(metodo, s.URL+ruta, &rd)
	if autor != "" {
		req.Header.Set(CabeceraAutor, autor)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if salida != nil {
		if err := json.NewDecoder(resp.Body).Decode(salida); err != nil {
			t.Fatalf("%s %s: %v", metodo, ruta, err)
		}
	}
	return resp.StatusCode
}

func esperar(t *testing.T, got, want int) {
	t.Helper()
	if got != want {
		t.Fatalf("estado %d, quería %d", got, want)
	}
}

func crearTablero(t *testing.T, s *httptest.Server) {
	t.Helper()
	esperar(t, llamar(t, s, "POST", "/api/tableros", "", NuevoTableroReq{ID: "per", Prefijo: "PER", Nombre: "Personal", Personas: []string{"olga", "mateo"}}, nil), 201)
}

func TestFlujoCompleto(t *testing.T) {
	s := servidor(t)
	crearTablero(t, s)
	esperar(t, llamar(t, s, "POST", "/api/tableros", "", NuevoTableroReq{ID: "per", Prefijo: "PER", Personas: []string{"a"}}, nil), 409)
	esperar(t, llamar(t, s, "POST", "/api/tableros", "", NuevoTableroReq{ID: "x", Prefijo: "mal!", Personas: []string{"a"}}, nil), 400)

	var ts []TableroResumen
	esperar(t, llamar(t, s, "GET", "/api/tableros", "", nil, &ts), 200)
	if len(ts) != 1 || ts[0].ID != "per" || ts[0].Cursor != 1 {
		t.Fatalf("tableros: %+v", ts)
	}
	var det TableroDetalle
	esperar(t, llamar(t, s, "GET", "/api/tableros/per", "", nil, &det), 200)
	if len(det.Columnas) == 0 || det.Cursor != 1 {
		t.Fatalf("detalle: %+v", det)
	}
	esperar(t, llamar(t, s, "GET", "/api/tableros/nada", "", nil, nil), 404)

	var tj domain.Tarjeta
	esperar(t, llamar(t, s, "POST", "/api/tableros/per/tarjetas", "", NuevaTarjetaReq{
		Titulo: "Primera", Spec: "Hacer X\n\nHecho cuando\n- [ ] uno\n- [ ] dos", Origen: domain.Origen{Tipo: "notion", URL: "http://n"},
	}, &tj), 201)
	if tj.ID != "PER-001" || len(tj.Spec) != 1 || tj.CasillasPendientes() != 2 {
		t.Fatalf("tarjeta: %+v", tj)
	}
	esperar(t, llamar(t, s, "POST", "/api/tableros/per/tarjetas", "", NuevaTarjetaReq{Titulo: " "}, nil), 400)
	var r Respuesta
	ruta := "/api/tableros/per/tarjetas/PER-001/"
	// Spec igual: sin cambios; spec distinta: v2.
	esperar(t, llamar(t, s, "POST", ruta+"spec", "", SpecReq{Texto: "Hacer X\n\nHecho cuando\n- [ ] uno\n- [ ] dos"}, &r), 200)
	if r.Spec == nil || r.Spec.Cambio {
		t.Fatalf("debía ser sin cambios: %+v", r.Spec)
	}
	esperar(t, llamar(t, s, "POST", ruta+"spec", "", SpecReq{Texto: "Hacer X bien\n\nHecho cuando\n- [ ] uno\n- [ ] tres\n- [ ] cuatro", Motivo: "alcance"}, &r), 200)
	if r.Spec == nil || !r.Spec.Cambio || r.Spec.Version != 2 || r.Spec.Anadidas == 0 {
		t.Fatalf("spec v2: %+v", r.Spec)
	}
	esperar(t, llamar(t, s, "POST", ruta+"motivo", "", MotivoReq{Version: 1, Motivo: "inicial"}, nil), 200)
	esperar(t, llamar(t, s, "POST", ruta+"motivo", "", MotivoReq{Version: 9, Motivo: "x"}, nil), 422)
	esperar(t, llamar(t, s, "POST", ruta+"nota", "", TextoReq{Texto: "hola"}, nil), 200)
	esperar(t, llamar(t, s, "POST", ruta+"nota", "", TextoReq{Texto: " "}, nil), 400)
	esperar(t, llamar(t, s, "POST", ruta+"problema", "", TextoReq{Texto: "roto"}, nil), 200)
	esperar(t, llamar(t, s, "POST", ruta+"decision", "", DecisionReq{Que: "a", PorQue: "b", Alternativas: []string{"c"}}, nil), 200)
	esperar(t, llamar(t, s, "POST", ruta+"decision", "", DecisionReq{Que: "a"}, nil), 400)
	esperar(t, llamar(t, s, "POST", ruta+"casilla", "", CasillaReq{Indice: 0}, nil), 200)
	esperar(t, llamar(t, s, "POST", ruta+"casilla", "", CasillaReq{Indice: 99}, nil), 422)
	esperar(t, llamar(t, s, "POST", ruta+"bloquear", "", BloquearReq{EsperaA: []string{"mateo"}}, nil), 200)
	esperar(t, llamar(t, s, "POST", ruta+"campo", "", CampoReq{Campo: "prioridad", Valor: json.RawMessage(`"alta"`)}, nil), 200)
	esperar(t, llamar(t, s, "POST", ruta+"campo", "", CampoReq{Campo: "estado", Valor: json.RawMessage(`"x"`)}, nil), 422)
	esperar(t, llamar(t, s, "POST", ruta+"magia", "", TextoReq{Texto: "x"}, nil), 404)
	esperar(t, llamar(t, s, "POST", "/api/tableros/per/tarjetas/PER-009/nota", "", TextoReq{Texto: "x"}, nil), 404)

	esperar(t, llamar(t, s, "POST", ruta+"mover", "", MoverReq{A: "en-curso"}, &r), 200)
	esperar(t, llamar(t, s, "POST", ruta+"mover", "", MoverReq{A: "en-curso"}, nil), 422)
	esperar(t, llamar(t, s, "POST", ruta+"mover", "", MoverReq{A: "nube"}, nil), 422)
	// Regla: a hecho sin pasar por revisión por un agente -> 422.
	esperar(t, llamar(t, s, "POST", ruta+"mover", "agente:s1:olga", MoverReq{A: "hecho"}, nil), 422)
	esperar(t, llamar(t, s, "POST", ruta+"mover", "", MoverReq{A: "revision"}, nil), 200)
	// Revisión propia: el responsable no está fijado; lo acepta otra persona y avisa por las casillas.
	esperar(t, llamar(t, s, "POST", ruta+"mover", "persona:mateo", MoverReq{A: "hecho"}, &r), 200)
	if len(r.Avisos) != 1 || !strings.Contains(string(r.Avisos[0]), "casilla") {
		t.Fatalf("avisos: %v", r.Avisos)
	}

	var lista []TarjetaResumen
	esperar(t, llamar(t, s, "GET", "/api/tableros/per/tarjetas", "", nil, &lista), 200)
	if len(lista) != 1 || lista[0].Estado != "hecho" || !lista[0].Bloqueada || lista[0].SpecVersion != 2 || lista[0].CasillasPendientes != 2 {
		t.Fatalf("lista: %+v", lista)
	}
	var full domain.Tarjeta
	esperar(t, llamar(t, s, "GET", "/api/tableros/per/tarjetas/PER-001", "", nil, &full), 200)
	if len(full.Decisiones) != 1 || len(full.Problemas) != 1 || full.Prioridad != "alta" {
		t.Fatalf("completa: %+v", full)
	}
}

func TestAutorInvalidoYSinPersona(t *testing.T) {
	s := servidor(t)
	crearTablero(t, s)
	esperar(t, llamar(t, s, "POST", "/api/tableros/per/tarjetas", "robot", NuevaTarjetaReq{Titulo: "x"}, nil), 400)
	esperar(t, llamar(t, s, "POST", "/api/tableros/per/tarjetas", "persona:intruso", NuevaTarjetaReq{Titulo: "x", Responsable: "intruso"}, nil), 422)

	// Cuerpo grande -> 413.
	big := strings.Repeat("a", MaxCuerpo+10)
	esperar(t, llamar(t, s, "POST", "/api/tableros/per/tarjetas", "", NuevaTarjetaReq{Titulo: big}, nil), 413)
	// Campo desconocido -> 400.
	req, _ := http.NewRequest("POST", s.URL+"/api/tableros/per/tarjetas", strings.NewReader(`{"titulo":"x","zzz":1}`))
	resp, _ := http.DefaultClient.Do(req)
	resp.Body.Close()
	esperar(t, resp.StatusCode, 400)
}

func TestWebSocketDesdeCursor(t *testing.T) {
	s := servidor(t)
	crearTablero(t, s)
	llamar(t, s, "POST", "/api/tableros/per/tarjetas", "", NuevaTarjetaReq{Titulo: "uno"}, nil) // seq 2
	llamar(t, s, "POST", "/api/tableros/per/tarjetas", "", NuevaTarjetaReq{Titulo: "dos"}, nil) // seq 3

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	url := "ws" + strings.TrimPrefix(s.URL, "http") + "/api/tableros/per/ws?desde=1"
	c, _, err := websocket.Dial(ctx, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()

	leerEv := func() domain.Evento {
		_, b, err := c.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var ev domain.Evento
		if err := json.Unmarshal(b, &ev); err != nil {
			t.Fatal(err)
		}
		return ev
	}
	for _, seq := range []uint64{2, 3} {
		if ev := leerEv(); ev.Seq != seq || ev.Tipo != domain.EvTarjetaCreada {
			t.Fatalf("esperaba seq %d, llegó %+v", seq, ev)
		}
	}
	// Evento nuevo en vivo.
	llamar(t, s, "POST", "/api/tableros/per/tarjetas/PER-001/nota", "", TextoReq{Texto: "en vivo"}, nil)
	if ev := leerEv(); ev.Seq != 4 || ev.Tipo != domain.EvBitacora {
		t.Fatalf("en vivo: %+v", ev)
	}
	// Tablero inexistente: 404 antes del upgrade.
	_, resp, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(s.URL, "http")+"/api/tableros/nada/ws", nil)
	if err == nil || resp == nil || resp.StatusCode != 404 {
		t.Fatalf("esperaba 404, err=%v resp=%v", err, resp)
	}
	// Origen ajeno rechazado.
	_, resp, err = websocket.Dial(ctx, url, &websocket.DialOptions{HTTPHeader: http.Header{"Origin": {"https://evil.example"}}})
	if err == nil || resp == nil || resp.StatusCode != 403 {
		t.Fatalf("origen ajeno debía dar 403, err=%v", err)
	}
	// Origen loopback aceptado.
	c2, _, err := websocket.Dial(ctx, url, &websocket.DialOptions{HTTPHeader: http.Header{"Origin": {"http://localhost:5173"}}})
	if err != nil {
		t.Fatalf("loopback debía aceptarse: %v", err)
	}
	c2.CloseNow()
}

func TestCrearTarjetaConIDFijo(t *testing.T) {
	s := servidor(t)
	crearTablero(t, s)
	var fija domain.Tarjeta
	esperar(t, llamar(t, s, "POST", "/api/tableros/per/tarjetas", "", NuevaTarjetaReq{ID: "BE-007", Titulo: "fija"}, &fija), 201)
	if fija.ID != "BE-007" {
		t.Fatalf("id fijo: %+v", fija)
	}
	esperar(t, llamar(t, s, "POST", "/api/tableros/per/tarjetas", "", NuevaTarjetaReq{ID: "BE-007", Titulo: "dup"}, nil), 409)
	esperar(t, llamar(t, s, "POST", "/api/tableros/per/tarjetas", "", NuevaTarjetaReq{ID: "mal", Titulo: "x"}, nil), 400)
}

func TestResumenTarjetaEnriquecido(t *testing.T) {
	ctx := context.Background()
	st := hub.NewMemStore()
	h, err := hub.Abrir(ctx, st)
	if err != nil {
		t.Fatal(err)
	}
	svc := app.NuevoServicio(h)
	yo := domain.Autor{Tipo: domain.AutorPersona, ID: "olga"}
	if _, err := svc.NuevoTablero(ctx, "per", "PER", "Personal", []string{"olga"}, yo); err != nil {
		t.Fatal(err)
	}
	conWt, err := svc.CrearTarjeta(ctx, "per", yo, app.NuevaTarjeta{Titulo: "con worktree", Prioridad: "alta", Etiquetas: []string{"be"}, Spec: "# Qué\nx\n\n## Hecho cuando\n- [x] a\n- [ ] b\n- [ ] c\n"})
	if err != nil {
		t.Fatal(err)
	}
	ajena, _ := svc.CrearTarjeta(ctx, "per", yo, app.NuevaTarjeta{Titulo: "otro host"})
	vacia, _ := svc.CrearTarjeta(ctx, "per", yo, app.NuevaTarjeta{Titulo: "sin repos"})
	if err := svc.Campo(ctx, "per", conWt.ID, yo, "repos", []domain.RepoTrabajo{
		{Repo: "viejo", Rama: "x"},
		{Repo: "api", Rama: "per-001", Base: "main", Worktree: "mi-host:/wt/api"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := svc.Campo(ctx, "per", ajena.ID, yo, "repos", []domain.RepoTrabajo{{Repo: "api", Worktree: "otro:/wt/x"}}); err != nil {
		t.Fatal(err)
	}
	var pedidos []string
	mux := http.NewServeMux()
	Registrar(mux, Dependencias{
		Servicio: svc, Hub: h, Persona: "olga", Host: "mi-host",
		Tableros: func() []string { ids, _ := st.Tableros(ctx); return ids },
		Diff: func(wt, base string) (diffstat.Stat, bool) {
			pedidos = append(pedidos, wt+"@"+base)
			return diffstat.Stat{Anadidas: 5, Quitadas: 2, Archivos: 3}, true
		},
		Puertos: func() map[string]int { return map[string]int{conWt.ID: 4301} },
	})
	s := httptest.NewServer(mux)
	defer s.Close()

	var lista []TarjetaResumen
	esperar(t, llamar(t, s, "GET", "/api/tableros/per/tarjetas", "", nil, &lista), 200)
	por := map[string]TarjetaResumen{}
	for _, r := range lista {
		por[r.ID] = r
	}
	r := por[conWt.ID]
	if r.Repo != "api" || r.Rama != "per-001" || r.Base != "main" || r.Puerto != 4301 ||
		r.CasillasTotal != 3 || r.CasillasPendientes != 2 || r.Prioridad != "alta" || len(r.Etiquetas) != 1 {
		t.Fatalf("resumen: %+v", r)
	}
	if r.Diff == nil || *r.Diff != (diffstat.Stat{Anadidas: 5, Quitadas: 2, Archivos: 3}) {
		t.Fatalf("diff: %+v", r.Diff)
	}
	if len(pedidos) != 1 || pedidos[0] != "/wt/api@main" {
		t.Fatalf("solo se mide el worktree de este host: %v", pedidos)
	}
	if o := por[ajena.ID]; o.Diff != nil || o.Repo != "api" || o.Puerto != 0 {
		t.Fatalf("otro host: %+v", o)
	}
	if v := por[vacia.ID]; v.Diff != nil || v.Repo != "" || v.CasillasTotal != 0 {
		t.Fatalf("sin repos: %+v", v)
	}
	// El JSON lleva "diff": null y los nombres exactos.
	res, _ := http.Get(s.URL + "/api/tableros/per/tarjetas")
	var crudo []map[string]json.RawMessage
	json.NewDecoder(res.Body).Decode(&crudo)
	res.Body.Close()
	for _, c := range crudo {
		for _, k := range []string{"diff", "puerto", "casillas_total"} {
			if _, ok := c[k]; !ok {
				t.Fatalf("falta %q en %v", k, c)
			}
		}
	}
}

// Las subtareas: se crean con «padre», la lista cuenta las hijas (y las hechas), el
// detalle de la madre las trae en «hijas» sin perder nada de la tarjeta, y los
// ciclos o una madre que no existe se rechazan con 422.
func TestSubtareasEnLaAPIDeTarjetas(t *testing.T) {
	s := servidor(t)
	crearTablero(t, s)
	var madre, hija, otra domain.Tarjeta
	esperar(t, llamar(t, s, "POST", "/api/tableros/per/tarjetas", "", NuevaTarjetaReq{Titulo: "Madre"}, &madre), 201)
	esperar(t, llamar(t, s, "POST", "/api/tableros/per/tarjetas", "", NuevaTarjetaReq{Titulo: "Hija", Padre: madre.ID}, &hija), 201)
	esperar(t, llamar(t, s, "POST", "/api/tableros/per/tarjetas", "", NuevaTarjetaReq{Titulo: "Otra hija", Padre: madre.ID}, &otra), 201)
	if hija.Padre != madre.ID {
		t.Fatalf("la hija nace con su madre: %+v", hija)
	}
	esperar(t, llamar(t, s, "POST", "/api/tableros/per/tarjetas", "", NuevaTarjetaReq{Titulo: "Huérfana", Padre: "PER-099"}, nil), 422)

	// Ciclos y madres que no existen, por la acción «padre».
	esperar(t, llamar(t, s, "POST", "/api/tableros/per/tarjetas/"+madre.ID+"/padre", "", PadreReq{Padre: hija.ID}, nil), 422)
	esperar(t, llamar(t, s, "POST", "/api/tableros/per/tarjetas/"+madre.ID+"/padre", "", PadreReq{Padre: madre.ID}, nil), 422)
	esperar(t, llamar(t, s, "POST", "/api/tableros/per/tarjetas/"+hija.ID+"/padre", "", PadreReq{Padre: "PER-099"}, nil), 422)

	// Una hija pasa a hecho: la lista de la madre lo cuenta.
	esperar(t, llamar(t, s, "POST", "/api/tableros/per/tarjetas/"+otra.ID+"/mover", "", MoverReq{A: "hecho"}, nil), 200)
	var lista []TarjetaResumen
	esperar(t, llamar(t, s, "GET", "/api/tableros/per/tarjetas", "", nil, &lista), 200)
	por := map[string]TarjetaResumen{}
	for _, r := range lista {
		por[r.ID] = r
	}
	if por[madre.ID].Hijas != 2 || por[madre.ID].HijasHechas != 1 || por[hija.ID].Padre != madre.ID || por[hija.ID].Hijas != 0 {
		t.Fatalf("lista: madre %+v hija %+v", por[madre.ID], por[hija.ID])
	}

	// El detalle de la madre trae sus hijas y conserva el resto de la tarjeta.
	var detalle struct {
		ID     string     `json:"id"`
		Titulo string     `json:"titulo"`
		Hijas  []app.Hija `json:"hijas"`
		Padre  string     `json:"padre"`
		Spec   []struct{} `json:"spec"`
	}
	esperar(t, llamar(t, s, "GET", "/api/tableros/per/tarjetas/"+madre.ID, "", nil, &detalle), 200)
	if detalle.ID != madre.ID || detalle.Titulo != "Madre" || len(detalle.Hijas) != 2 || detalle.Hijas[0].ID != hija.ID || detalle.Hijas[1].ID != otra.ID || !detalle.Hijas[1].Hecha || detalle.Hijas[0].Hecha {
		t.Fatalf("detalle de la madre: %+v", detalle)
	}
	// La hija no tiene hijas: su detalle no trae la clave.
	var crudo map[string]json.RawMessage
	esperar(t, llamar(t, s, "GET", "/api/tableros/per/tarjetas/"+hija.ID, "", nil, &crudo), 200)
	if _, hay := crudo["hijas"]; hay || string(crudo["padre"]) != `"`+madre.ID+`"` {
		t.Fatalf("detalle de una hija: %v", crudo)
	}

	// Quitar la madre la deja de primer nivel.
	esperar(t, llamar(t, s, "POST", "/api/tableros/per/tarjetas/"+hija.ID+"/padre", "", PadreReq{}, nil), 200)
	var sinMadre map[string]json.RawMessage
	esperar(t, llamar(t, s, "GET", "/api/tableros/per/tarjetas/"+hija.ID, "", nil, &sinMadre), 200)
	if _, hay := sinMadre["padre"]; hay {
		t.Fatalf("sin madre: %v", sinMadre["padre"])
	}
}

// Con datos en vivo (Dependencias.Hijas) el detalle de la madre los lleva tal cual.
func TestDetalleDeLaMadreUsaLosDatosEnVivoDeLasHijas(t *testing.T) {
	st := hub.NewMemStore()
	h, _ := hub.Abrir(context.Background(), st)
	svc := app.NuevoServicio(h)
	mux := http.NewServeMux()
	Registrar(mux, Dependencias{
		Servicio: svc, Hub: h, Persona: "olga",
		Tableros: func() []string { ids, _ := st.Tableros(context.Background()); return ids },
		Hijas: func(tablero, padre string) ([]app.Hija, error) {
			return []app.Hija{{ID: "PER-002", Agente: "trabajando", Archivos: []string{"a.go"}}}, nil
		},
	})
	s := httptest.NewServer(mux)
	defer s.Close()
	crearTablero(t, s)
	var madre domain.Tarjeta
	esperar(t, llamar(t, s, "POST", "/api/tableros/per/tarjetas", "", NuevaTarjetaReq{Titulo: "Madre"}, &madre), 201)
	var d struct {
		Hijas []app.Hija `json:"hijas"`
	}
	esperar(t, llamar(t, s, "GET", "/api/tableros/per/tarjetas/"+madre.ID, "", nil, &d), 200)
	if len(d.Hijas) != 1 || d.Hijas[0].Agente != "trabajando" || d.Hijas[0].Archivos[0] != "a.go" {
		t.Fatalf("hijas en vivo: %+v", d.Hijas)
	}
}

// prsFalso registra lo que el transporte le pide.
type prsFalso struct {
	pedidas []string
	err     error
}

func (p *prsFalso) Pedir(tablero string, tj domain.Tarjeta) {
	p.pedidas = append(p.pedidas, tablero+"/"+tj.ID)
}

func (p *prsFalso) Refrescar(_ context.Context, tablero, id string) (app.ResultadoPRs, error) {
	return app.ResultadoPRs{Consultado: true, Avisos: []string{tablero + "/" + id}}, p.err
}

func TestPRsAlVerYRefrescar(t *testing.T) {
	st := hub.NewMemStore()
	h, _ := hub.Abrir(context.Background(), st)
	svc := app.NuevoServicio(h)
	yo := domain.Autor{Tipo: domain.AutorPersona, ID: "ana"}
	svc.NuevoTablero(context.Background(), "nub", "NUB", "Nimbo", []string{"ana"}, yo)
	tj, _ := svc.CrearTarjeta(context.Background(), "nub", yo, app.NuevaTarjeta{Titulo: "x"})
	det := &prsFalso{}
	mux := http.NewServeMux()
	Registrar(mux, Dependencias{Servicio: svc, Hub: h, Persona: "ana", PRs: det,
		Tableros: func() []string { ids, _ := st.Tableros(context.Background()); return ids }})
	s := httptest.NewServer(mux)
	defer s.Close()

	if c := llamar(t, s, "GET", "/api/tableros/nub/tarjetas/"+tj.ID, "", nil, nil); c != 200 || len(det.pedidas) != 1 || det.pedidas[0] != "nub/"+tj.ID {
		t.Fatalf("GET %d pedidas %v", c, det.pedidas)
	}
	var res app.ResultadoPRs
	if c := llamar(t, s, "POST", "/api/tableros/nub/tarjetas/"+tj.ID+"/prs", "", struct{}{}, &res); c != 200 || !res.Consultado || res.Avisos[0] != "nub/"+tj.ID {
		t.Fatalf("POST %d %+v", c, res)
	}
	det.err = app.ErrSinWorkspace
	if c := llamar(t, s, "POST", "/api/tableros/nub/tarjetas/"+tj.ID+"/prs", "", struct{}{}, nil); c != 404 {
		t.Fatalf("sin workspace: %d", c)
	}
	// Sin detector, «prs» no es una acción: 404 como en un daemon antiguo.
	if c := llamar(t, servidor(t), "POST", "/api/tableros/nub/tarjetas/NUB-1/prs", "persona:olga", struct{}{}, nil); c != 404 {
		t.Fatalf("sin detector: %d", c)
	}
}

func TestPRsCrearEstadoYAvisoPorWebSocket(t *testing.T) {
	st := hub.NewMemStore()
	h, _ := hub.Abrir(context.Background(), st)
	svc := app.NuevoServicio(h)
	yo := domain.Autor{Tipo: domain.AutorPersona, ID: "ana"}
	svc.NuevoTablero(context.Background(), "nub", "NUB", "Nimbo", []string{"ana"}, yo)
	tj, _ := svc.CrearTarjeta(context.Background(), "nub", yo, app.NuevaTarjeta{Titulo: "x"})
	var creado string
	avisos := make(chan struct{}, 1)
	mux := http.NewServeMux()
	Registrar(mux, Dependencias{Servicio: svc, Hub: h, Persona: "ana", PRs: &prsFalso{},
		Tableros: func() []string { ids, _ := st.Tableros(context.Background()); return ids },
		CrearPR: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var b struct{ Titulo string }
			json.NewDecoder(r.Body).Decode(&b)
			creado = b.Titulo
			w.WriteHeader(http.StatusCreated)
		}),
		EstadoPR: func(tab, id string) *app.EstadoPR {
			if tab == "nub" && id == tj.ID {
				return &app.EstadoPR{Numero: 7, Estado: "abierto", Checks: "falla", Decision: "pendiente"}
			}
			return nil
		},
		AvisosPR: func(string) (<-chan struct{}, func()) { return avisos, func() {} },
	})
	s := httptest.NewServer(mux)
	defer s.Close()

	// {} sigue siendo el refresco; un cuerpo de creación va a CrearPR.
	var res app.ResultadoPRs
	if c := llamar(t, s, "POST", "/api/tableros/nub/tarjetas/"+tj.ID+"/prs", "", struct{}{}, &res); c != 200 || !res.Consultado {
		t.Fatalf("refresco %d", c)
	}
	if c := llamar(t, s, "POST", "/api/tableros/nub/tarjetas/"+tj.ID+"/prs/refrescar", "", nil, &res); c != 200 || !res.Consultado {
		t.Fatalf("refrescar %d", c)
	}
	if c := llamar(t, s, "POST", "/api/tableros/nub/tarjetas/"+tj.ID+"/prs", "", map[string]string{"repo": "api", "titulo": "Nuevo"}, nil); c != 201 || creado != "Nuevo" {
		t.Fatalf("crear %d %q", c, creado)
	}
	var ts []TarjetaResumen
	if c := llamar(t, s, "GET", "/api/tableros/nub/tarjetas", "", nil, &ts); c != 200 || len(ts) != 1 || ts[0].PREstado == nil || ts[0].PREstado.Checks != "falla" {
		t.Fatalf("lista %d %+v", c, ts)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(s.URL, "http")+"/api/tableros/nub/ws?desde=1000", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	avisos <- struct{}{}
	_, b, err := c.Read(ctx)
	if err != nil || string(b) != `{"tipo":"pr_estado"}` {
		t.Fatalf("ws: %q %v", b, err)
	}
}

// Grupo: se fija al crear o con la acción, sale en el resumen y en el
// resultado; un id raro se rechaza; vacío saca la tarjeta del grupo.
func TestGrupoYResultadoDeTarjeta(t *testing.T) {
	s := servidor(t)
	crearTablero(t, s)
	var tj domain.Tarjeta
	esperar(t, llamar(t, s, "POST", "/api/tableros/per/tarjetas", "", NuevaTarjetaReq{Titulo: "api nueva", Origen: domain.Origen{Tipo: "manual"},
		Grupo: &domain.Grupo{ID: "prima-v2", Titulo: "Prima v2"}}, &tj), 201)
	if tj.Grupo == nil || tj.Grupo.ID != "prima-v2" {
		t.Fatalf("grupo al crear: %+v", tj.Grupo)
	}
	var otra domain.Tarjeta
	esperar(t, llamar(t, s, "POST", "/api/tableros/per/tarjetas", "", NuevaTarjetaReq{Titulo: "web", Origen: domain.Origen{Tipo: "manual"}}, &otra), 201)
	esperar(t, llamar(t, s, "POST", "/api/tableros/per/tarjetas/"+otra.ID+"/grupo", "", GrupoReq{ID: "Prima V2!"}, nil), 422)
	esperar(t, llamar(t, s, "POST", "/api/tableros/per/tarjetas/"+otra.ID+"/grupo", "", GrupoReq{ID: "prima-v2"}, nil), 200)
	var lista []TarjetaResumen
	esperar(t, llamar(t, s, "GET", "/api/tableros/per/tarjetas", "", nil, &lista), 200)
	en := 0
	for _, r := range lista {
		if r.Grupo != nil && r.Grupo.ID == "prima-v2" {
			en++
		}
	}
	if en != 2 {
		t.Fatalf("en el grupo: %d", en)
	}
	esperar(t, llamar(t, s, "POST", "/api/tableros/per/tarjetas/"+tj.ID+"/nota", "", TextoReq{Texto: "listo el endpoint"}, nil), 200)
	var res ResultadoTarjeta
	esperar(t, llamar(t, s, "GET", "/api/tableros/per/tarjetas/"+tj.ID+"/resultado", "", nil, &res), 200)
	if res.Grupo == nil || len(res.Ultimo) == 0 || res.Ultimo[len(res.Ultimo)-1].Texto != "listo el endpoint" {
		t.Fatalf("resultado: %+v", res)
	}
	esperar(t, llamar(t, s, "POST", "/api/tableros/per/tarjetas/"+otra.ID+"/grupo", "", GrupoReq{ID: ""}, nil), 200)
	res = ResultadoTarjeta{}
	esperar(t, llamar(t, s, "GET", "/api/tableros/per/tarjetas/"+otra.ID+"/resultado", "", nil, &res), 200)
	if res.Grupo != nil {
		t.Fatalf("no salió del grupo: %+v", res.Grupo)
	}
}
