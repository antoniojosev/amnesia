package memoriaapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/adapters/memstore"
	"github.com/antoniojosev/amnesia/internal/agente"
	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/hub"
	"github.com/antoniojosev/amnesia/internal/memoria"
	"github.com/antoniojosev/amnesia/internal/workspace"
)

type banco struct {
	t   *testing.T
	tr  *app.Trabajo
	mux *http.ServeMux
	tj  domain.Tarjeta
}

func nuevoBanco(t *testing.T, conMemoria bool) *banco {
	t.Helper()
	ctx := context.Background()
	h, err := hub.Abrir(ctx, hub.NewMemStore())
	if err != nil {
		t.Fatal(err)
	}
	svc := app.NuevoServicio(h)
	olga := domain.Autor{Tipo: domain.AutorPersona, ID: "olga"}
	if _, err := svc.NuevoTablero(ctx, "per", "PER", "Personal", []string{"olga"}, olga); err != nil {
		t.Fatal(err)
	}
	tj, err := svc.CrearTarjeta(ctx, "per", olga, app.NuevaTarjeta{Titulo: "Mapa", Estado: "en-curso", Responsable: "olga", Spec: "Qué\\nmapa"})
	if err != nil {
		t.Fatal(err)
	}
	tr := &app.Trabajo{Svc: svc, Sesiones: agente.NuevoRegistro()}
	if conMemoria {
		tr.Memoria = &memstore.Almacenes{Dir: t.TempDir()}
		t.Cleanup(func() { _ = tr.Memoria.Cerrar() })
	}
	tr.UsarWorkspaces([]workspace.Workspace{
		{Nombre: "personal", Host: "h", Raiz: t.TempDir(), Tablero: workspace.Tablero{ID: "per"}, Repos: workspace.Repos{Gestionados: []string{"app"}}},
		{Nombre: "empresa", Host: "h", Raiz: t.TempDir()},
	})
	mux := http.NewServeMux()
	Registrar(mux, tr, "olga")
	return &banco{t: t, tr: tr, mux: mux, tj: tj}
}

func (b *banco) pedir(metodo, ruta, cuerpo string) *httptest.ResponseRecorder {
	b.t.Helper()
	var r *http.Request
	if cuerpo == "" {
		r = httptest.NewRequest(metodo, ruta, nil)
	} else {
		r = httptest.NewRequest(metodo, ruta, strings.NewReader(cuerpo))
	}
	rec := httptest.NewRecorder()
	b.mux.ServeHTTP(rec, r)
	return rec
}

func (b *banco) crear(ws, cuerpo string) RespuestaObservacion {
	b.t.Helper()
	time.Sleep(2 * time.Millisecond) // las fechas son de milisegundo: así el orden por fecha es el de creación
	rec := b.pedir("POST", "/api/workspaces/"+ws+"/memoria", cuerpo)
	if rec.Code != http.StatusCreated {
		b.t.Fatalf("POST %s = %d %s", cuerpo, rec.Code, rec.Body)
	}
	var out RespuestaObservacion
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		b.t.Fatal(err)
	}
	return out
}

func (b *banco) listar(ruta string) []Resultado {
	b.t.Helper()
	rec := b.pedir("GET", ruta, "")
	if rec.Code != http.StatusOK {
		b.t.Fatalf("GET %s = %d %s", ruta, rec.Code, rec.Body)
	}
	var out []Resultado
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		b.t.Fatal(err)
	}
	return out
}

func titulos(rs []Resultado) []string {
	out := []string{}
	for _, r := range rs {
		out = append(out, r.Titulo)
	}
	return out
}

func TestPostGetYBusqueda(t *testing.T) {
	b := nuevoBanco(t, true)
	n := b.crear("personal", `{"titulo":"Un hallazgo","texto":"el webhook reintenta","repo":"api"}`)
	o := n.Observacion
	if o.Tipo != domain.ObsNota || o.Autor != "persona" || o.Estado != domain.ObsVigente || o.Workspace != "personal" || o.Repo != "api" || o.ID == "" {
		t.Fatalf("por omisión nota de la persona: %+v", o)
	}
	b.crear("personal", `{"tipo":"decision","titulo":"Webhook con cola","texto":"reintentos","tema":"Pagos/Webhook","repo":"api"}`)
	b.crear("personal", `{"tipo":"problema","titulo":"Sandbox cae los lunes","repo":"web"}`)
	b.crear("empresa", `{"titulo":"Webhook secreto de la empresa"}`)

	if got := titulos(b.listar("/api/workspaces/personal/memoria")); len(got) != 3 || got[0] != "Sandbox cae los lunes" {
		t.Fatalf("listado sin q: lo más reciente primero y solo del workspace: %v", got)
	}
	rs := b.listar("/api/workspaces/personal/memoria?q=webhook")
	if len(rs) != 2 || rs[0].Titulo != "Webhook con cola" || rs[0].Rank >= 0 {
		t.Fatalf("búsqueda: %v %v", titulos(rs), rs)
	}
	for nombre, c := range map[string]struct {
		query  string
		quiero []string
	}{
		"tipo":         {"?tipo=problema", []string{"Sandbox cae los lunes"}},
		"varios tipos": {"?tipo=problema,decision", []string{"Sandbox cae los lunes", "Webhook con cola"}},
		"repo":         {"?repo=web", []string{"Sandbox cae los lunes"}},
		"tema":         {"?tema=pagos/webhook", []string{"Webhook con cola"}},
		"q y repo":     {"?q=webhook&repo=api", []string{"Webhook con cola", "Un hallazgo"}},
		"límite":       {"?limite=1", []string{"Sandbox cae los lunes"}},
		"estado":       {"?estado=archivada", []string{}},
		"desde futuro": {"?desde=2999-01-01", []string{}},
		"hasta pasado": {"?hasta=2000-01-01", []string{}},
		"hoy completo": {"?desde=" + time.Now().UTC().Format("2006-01-02") + "&hasta=" + time.Now().UTC().Format("2006-01-02"), []string{"Sandbox cae los lunes", "Webhook con cola", "Un hallazgo"}},
	} {
		got := titulos(b.listar("/api/workspaces/personal/memoria" + c.query))
		if strings.Join(got, "|") != strings.Join(c.quiero, "|") {
			t.Errorf("%s: %v, quiero %v", nombre, got, c.quiero)
		}
	}
	for _, malo := range []string{"?tipo=chisme", "?estado=rara", "?desde=ayer", "?hasta=x", "?limite=-1", "?limite=x", "?desde=2026-02-01&hasta=2026-01-01"} {
		if rec := b.pedir("GET", "/api/workspaces/personal/memoria"+malo, ""); rec.Code != http.StatusBadRequest {
			t.Errorf("%s = %d, quiero 400", malo, rec.Code)
		}
	}
}

func TestPostValidaciones(t *testing.T) {
	b := nuevoBanco(t, true)
	casos := []struct {
		nombre, ws, cuerpo string
		quiero             int
	}{
		{"sin título", "personal", `{"texto":"x"}`, 400},
		{"tipo inválido", "personal", `{"tipo":"chisme","titulo":"x"}`, 400},
		{"cuerpo roto", "personal", `{`, 400},
		{"workspace desconocido", "nada", `{"titulo":"x"}`, 404},
		{"workspace que no sirve de carpeta", "..%2Fx", `{"titulo":"x"}`, 404},
		{"tarjeta inexistente", "personal", `{"titulo":"x","tarjeta":"PER-999"}`, 404},
		{"tarjeta sin tablero", "empresa", `{"titulo":"x","tarjeta":"PER-1"}`, 400},
		{"hilo inexistente", "personal", `{"titulo":"x","hilo":"h1"}`, 400},
		{"tema enorme", "personal", `{"titulo":"x","tema":"` + strings.Repeat("a", 200) + `"}`, 400},
	}
	for _, c := range casos {
		if rec := b.pedir("POST", "/api/workspaces/"+c.ws+"/memoria", c.cuerpo); rec.Code != c.quiero {
			t.Errorf("%s = %d (%s), quiero %d", c.nombre, rec.Code, rec.Body, c.quiero)
		}
	}
	if rs := b.listar("/api/workspaces/personal/memoria"); len(rs) != 0 {
		t.Fatalf("ninguna petición inválida debe haber escrito: %v", titulos(rs))
	}
	// Un workspace no cargado no crea carpeta de memoria.
	if b.tr.Memoria.Existe("nada") {
		t.Fatal("no debe crearse la memoria de un workspace desconocido")
	}

	sin := nuevoBanco(t, false)
	if rec := sin.pedir("GET", "/api/workspaces/personal/memoria", ""); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("sin memoria = %d, quiero 503", rec.Code)
	}
}

func TestPostConTarjetaTambienVaAlTablero(t *testing.T) {
	b := nuevoBanco(t, true)
	n := b.crear("personal", `{"tipo":"decision","titulo":"Filtrar por estado","texto":"DEC-032","tarjeta":"`+b.tj.ID+`"}`)
	if !n.Reflejada || n.AvisoReflejo != "" || n.Observacion.Tarjeta != b.tj.ID {
		t.Fatalf("%+v", n)
	}
	got, _ := b.tr.Svc.Tarjeta("per", b.tj.ID)
	if len(got.Decisiones) != 1 || got.Decisiones[0].Que != "Filtrar por estado" || got.Decisiones[0].PorQue != "DEC-032" ||
		got.Decisiones[0].Autor.Tipo != domain.AutorPersona || got.Decisiones[0].Autor.ID != "olga" {
		t.Fatalf("tarjeta: %+v", got.Decisiones)
	}
	if rs := b.listar("/api/workspaces/personal/memoria?tarjeta=" + b.tj.ID); len(rs) != 1 {
		t.Fatalf("la bitácora de la tarjeta es un filtro: %v", titulos(rs))
	}
	// Una convención con tarjeta se guarda pero no tiene equivalente en el tablero.
	c := b.crear("personal", `{"tipo":"convencion","titulo":"Ramas tipo/slug","tarjeta":"`+b.tj.ID+`"}`)
	if c.Reflejada {
		t.Fatalf("una convención no se refleja: %+v", c)
	}
	// El autor puede venir por cabecera, como en el resto de la API.
	r := httptest.NewRequest("POST", "/api/workspaces/personal/memoria", strings.NewReader(`{"titulo":"x","tipo":"nota","tarjeta":"`+b.tj.ID+`"}`))
	r.Header.Set("X-Amnesia-Autor", "persona:mateo")
	rec := httptest.NewRecorder()
	b.mux.ServeHTTP(rec, r)
	got, _ = b.tr.Svc.Tarjeta("per", b.tj.ID)
	if rec.Code != http.StatusCreated || got.Bitacora[len(got.Bitacora)-1].Autor.ID != "mateo" {
		t.Fatalf("autor por cabecera: %d %+v", rec.Code, got.Bitacora)
	}
}

func TestPatchArchivaYRestaura(t *testing.T) {
	b := nuevoBanco(t, true)
	n := b.crear("personal", `{"titulo":"Usar Binance"}`)
	id := n.Observacion.ID
	ruta := "/api/workspaces/personal/memoria/" + id

	rec := b.pedir("PATCH", ruta, `{"estado":"archivada"}`)
	var o domain.Observacion
	_ = json.Unmarshal(rec.Body.Bytes(), &o)
	if rec.Code != http.StatusOK || o.Estado != domain.ObsArchivada {
		t.Fatalf("archivar: %d %s", rec.Code, rec.Body)
	}
	if rs := b.listar("/api/workspaces/personal/memoria?estado=vigente"); len(rs) != 0 {
		t.Fatalf("la archivada no sale entre las vigentes: %v", titulos(rs))
	}
	if rs := b.listar("/api/workspaces/personal/memoria?estado=archivada&q=binance"); len(rs) != 1 {
		t.Fatalf("pero sigue buscable: %v", titulos(rs))
	}
	if rec = b.pedir("PATCH", ruta, `{"estado":"vigente"}`); rec.Code != http.StatusOK {
		t.Fatalf("restaurar: %d %s", rec.Code, rec.Body)
	}
	if rs := b.listar("/api/workspaces/personal/memoria?estado=vigente"); len(rs) != 1 {
		t.Fatalf("restaurada: %v", titulos(rs))
	}
	for nombre, c := range map[string]struct {
		ws, id, cuerpo string
		quiero         int
	}{
		"reemplazada no se fija a mano": {"personal", id, `{"estado":"reemplazada"}`, 400},
		"estado raro":                   {"personal", id, `{"estado":"borrada"}`, 400},
		"sin estado":                    {"personal", id, `{}`, 400},
		"cuerpo roto":                   {"personal", id, `x`, 400},
		"id inexistente":                {"personal", "nada", `{"estado":"archivada"}`, 404},
		"otro workspace no la toca":     {"empresa", id, `{"estado":"archivada"}`, 404},
		"workspace desconocido":         {"nada", id, `{"estado":"archivada"}`, 404},
	} {
		if rec := b.pedir("PATCH", "/api/workspaces/"+c.ws+"/memoria/"+c.id, c.cuerpo); rec.Code != c.quiero {
			t.Errorf("%s = %d (%s), quiero %d", nombre, rec.Code, rec.Body, c.quiero)
		}
	}
	if rs := b.listar("/api/workspaces/personal/memoria?estado=vigente"); len(rs) != 1 {
		t.Fatalf("lo inválido no cambió nada: %v", titulos(rs))
	}
}

func TestTemasConCadenasDeReemplazo(t *testing.T) {
	b := nuevoBanco(t, true)
	if rec := b.pedir("GET", "/api/workspaces/personal/memoria/temas", ""); rec.Code != 200 || strings.TrimSpace(rec.Body.String()) != "[]" {
		t.Fatalf("sin temas devuelve lista vacía: %d %s", rec.Code, rec.Body)
	}
	v1 := b.crear("personal", `{"tipo":"decision","titulo":"Webhook síncrono","tema":"pagos/webhook","repo":"api"}`).Observacion
	n2 := b.crear("personal", `{"tipo":"decision","titulo":"Webhook con cola","tema":"Pagos/Webhook","repo":"api"}`)
	b.crear("personal", `{"tipo":"convencion","titulo":"Ramas tipo/slug","tema":"ramas"}`)
	if len(n2.Reemplazadas) != 1 || n2.Reemplazadas[0] != v1.ID || n2.Observacion.Reemplaza != v1.ID {
		t.Fatalf("el POST informa qué reemplazó: %+v", n2)
	}

	rec := b.pedir("GET", "/api/workspaces/personal/memoria/temas", "")
	var ts []struct {
		Clave   string `json:"clave"`
		Cadenas []struct {
			Repo      string `json:"repo"`
			Tipo      string `json:"tipo"`
			Versiones []struct {
				ID, Titulo, Estado, Reemplaza string
			} `json:"versiones"`
		} `json:"cadenas"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &ts); err != nil || rec.Code != 200 {
		t.Fatalf("%d %s %v", rec.Code, rec.Body, err)
	}
	if len(ts) != 2 || ts[0].Clave != "pagos/webhook" || ts[1].Clave != "ramas" {
		t.Fatalf("temas: %+v", ts)
	}
	c := ts[0].Cadenas
	if len(c) != 1 || c[0].Repo != "api" || c[0].Tipo != "decision" || len(c[0].Versiones) != 2 ||
		c[0].Versiones[0].Titulo != "Webhook síncrono" || c[0].Versiones[0].Estado != "reemplazada" ||
		c[0].Versiones[1].Titulo != "Webhook con cola" || c[0].Versiones[1].Estado != "vigente" || c[0].Versiones[1].Reemplaza != v1.ID {
		t.Fatalf("cadena v1 → v2: %+v", c)
	}
	if rec := b.pedir("GET", "/api/workspaces/nada/memoria/temas", ""); rec.Code != 404 {
		t.Fatalf("workspace desconocido: %d", rec.Code)
	}
	// Otro workspace no ve los temas de este.
	if rec := b.pedir("GET", "/api/workspaces/empresa/memoria/temas", ""); strings.TrimSpace(rec.Body.String()) != "[]" {
		t.Fatalf("aislamiento: %s", rec.Body)
	}
}

// «reemplazada» solo la pone el reemplazo por tema: un PATCH no revive una
// observación reemplazada (quedarían dos decisiones vigentes del mismo tema),
// ni restaura una archivada si ya hay otra vigente.
func TestPatchNoReviveUnaReemplazada(t *testing.T) {
	b := nuevoBanco(t, true)
	v1 := b.crear("personal", `{"tipo":"decision","titulo":"v1","tema":"t","repo":"api"}`).Observacion
	v2 := b.crear("personal", `{"tipo":"decision","titulo":"v2","tema":"t","repo":"api"}`).Observacion
	ruta := func(id string) string { return "/api/workspaces/personal/memoria/" + id }

	for _, e := range []string{"vigente", "archivada"} {
		rec := b.pedir("PATCH", ruta(v1.ID), `{"estado":"`+e+`"}`)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "reemplazada") {
			t.Fatalf("PATCH %s sobre una reemplazada = %d %s, quiero 400", e, rec.Code, rec.Body)
		}
	}
	rs := b.listar("/api/workspaces/personal/memoria?tema=t&estado=vigente")
	if len(rs) != 1 || rs[0].ID != v2.ID {
		t.Fatalf("debe quedar una sola vigente (v2): %v", titulos(rs))
	}
	if rec := b.pedir("PATCH", ruta(v1.ID), `{"estado":"vigente"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("sigue sin revivir: %d", rec.Code)
	}

	// Archivar la vigente y restaurarla sí; con otra vigente en medio, no.
	if rec := b.pedir("PATCH", ruta(v2.ID), `{"estado":"archivada"}`); rec.Code != http.StatusOK {
		t.Fatalf("archivar v2: %d %s", rec.Code, rec.Body)
	}
	v3 := b.crear("personal", `{"tipo":"decision","titulo":"v3","tema":"t","repo":"api"}`).Observacion
	if rec := b.pedir("PATCH", ruta(v2.ID), `{"estado":"vigente"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("restaurar v2 con v3 vigente = %d %s, quiero 400", rec.Code, rec.Body)
	}
	if rs := b.listar("/api/workspaces/personal/memoria?tema=t&estado=vigente"); len(rs) != 1 || rs[0].ID != v3.ID {
		t.Fatalf("una sola vigente (v3): %v", titulos(rs))
	}
}

func (b *banco) json(metodo, ruta, cuerpo string, esperado int, destino any) {
	b.t.Helper()
	rec := b.pedir(metodo, ruta, cuerpo)
	if rec.Code != esperado {
		b.t.Fatalf("%s %s = %d (quiero %d) %s", metodo, ruta, rec.Code, esperado, rec.Body)
	}
	if destino != nil {
		if err := json.Unmarshal(rec.Body.Bytes(), destino); err != nil {
			b.t.Fatalf("%s: %v", rec.Body, err)
		}
	}
}

func TestConfigPorDefectoYPut(t *testing.T) {
	b := nuevoBanco(t, true)
	var c domain.ConfigMemoria
	b.json("GET", "/api/workspaces/personal/memoria/config", "", 200, &c)
	if c.PorMensaje != domain.MensajeConservador || c.PaqueteChars != 10000 || c.Commits != domain.CommitsInvisible {
		t.Fatalf("defectos: %+v", c)
	}
	b.json("PUT", "/api/workspaces/personal/memoria/config", `{"por_mensaje":"amplio","paquete_chars":4000,"commits":"visible"}`, 200, &c)
	if c.PorMensaje != domain.MensajeAmplio || c.PaqueteChars != 4000 || c.Commits != domain.CommitsVisible {
		t.Fatalf("PUT devuelve cómo queda: %+v", c)
	}
	var otra domain.ConfigMemoria
	b.json("GET", "/api/workspaces/personal/memoria/config", "", 200, &otra)
	if otra != c {
		t.Fatalf("GET lee lo guardado: %+v", otra)
	}
	// PUT reemplaza: lo omitido vuelve a su defecto.
	b.json("PUT", "/api/workspaces/personal/memoria/config", `{"por_mensaje":"apagado"}`, 200, &c)
	if c.PorMensaje != domain.MensajeApagado || c.PaqueteChars != 10000 || c.Commits != domain.CommitsInvisible {
		t.Fatalf("lo omitido vuelve al defecto: %+v", c)
	}
	// Es por workspace.
	b.json("GET", "/api/workspaces/empresa/memoria/config", "", 200, &otra)
	if otra.PorMensaje != domain.MensajeConservador {
		t.Fatalf("empresa: %+v", otra)
	}
}

func TestConfigValidaciones(t *testing.T) {
	b := nuevoBanco(t, true)
	for nombre, cuerpo := range map[string]string{
		"modo raro":       `{"por_mensaje":"ruidoso"}`,
		"chars de menos":  `{"paquete_chars":10}`,
		"chars de más":    `{"paquete_chars":99999999}`,
		"chars negativos": `{"paquete_chars":-1}`,
		"commits raro":    `{"commits":"a medias"}`,
		"campo ajeno":     `{"por_mensage":"apagado"}`,
		"tipo malo":       `{"paquete_chars":"mucho"}`,
		"no es json":      `{`,
		"vacío":           ``,
	} {
		rec := b.pedir("PUT", "/api/workspaces/personal/memoria/config", cuerpo) // «vacío» es una petición sin cuerpo
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s: %d %s", nombre, rec.Code, rec.Body)
		}
	}
	// Nada de eso pisó la configuración.
	var c domain.ConfigMemoria
	b.json("GET", "/api/workspaces/personal/memoria/config", "", 200, &c)
	if c.PaqueteChars != 10000 {
		t.Fatalf("un PUT inválido no guarda nada: %+v", c)
	}
	b.json("GET", "/api/workspaces/nadie/memoria/config", "", 404, nil)
	b.json("PUT", "/api/workspaces/nadie/memoria/config", `{}`, 404, nil)
	sin := nuevoBanco(t, false)
	sin.json("GET", "/api/workspaces/personal/memoria/config", "", 503, nil)
	sin.json("GET", "/api/workspaces/personal/memoria/paquete", "", 503, nil)
}

func TestPaquetePrevisualizaLoQueRecibiriaUnaSesion(t *testing.T) {
	b := nuevoBanco(t, true)
	b.crear("personal", `{"tipo":"convencion","titulo":"Tests con tablas","texto":"Los tests usan tablas.","repo":"api"}`)
	b.crear("personal", `{"tipo":"decision","titulo":"Webhook con cola","texto":"reintentos","tema":"pagos/webhook","repo":"api"}`)
	b.crear("empresa", `{"tipo":"convencion","titulo":"Secreto de la empresa","texto":"no cruza"}`)

	var p memoria.Paquete
	b.json("GET", "/api/workspaces/personal/memoria/paquete?repo=api", "", 200, &p)
	for _, quiere := range []string{"## Convenciones vigentes", "Los tests usan tablas.", "## Decisiones vigentes", "[pagos/webhook] Webhook con cola", "Commits: no escribas ids"} {
		if !strings.Contains(p.Texto, quiere) {
			t.Errorf("falta %q:\n%s", quiere, p.Texto)
		}
	}
	if strings.Contains(p.Texto, "Secreto de la empresa") {
		t.Fatalf("no cruza workspaces:\n%s", p.Texto)
	}
	if p.Presupuesto != 10000 || p.Chars != len([]rune(p.Texto)) || len(p.Secciones) != 5 || len(p.Observaciones) != 2 {
		t.Fatalf("metadatos: presupuesto=%d chars=%d secciones=%d observaciones=%v", p.Presupuesto, p.Chars, len(p.Secciones), p.Observaciones)
	}

	// Usa la config del workspace.
	b.json("PUT", "/api/workspaces/personal/memoria/config", `{"paquete_chars":1000,"commits":"visible"}`, 200, nil)
	b.json("GET", "/api/workspaces/personal/memoria/paquete?repo=api", "", 200, &p)
	if p.Presupuesto != 1000 || p.Chars > 1000 || !strings.Contains(p.Texto, "Commits: si trabajas una tarjeta") {
		t.Fatalf("config del workspace: %+v\n%s", p, p.Texto)
	}

	// Con una sesión real: toma su repo y su tarjeta.
	ms, _ := b.tr.Memoria.De("personal")
	se := domain.Sesion{ID: "s1", Workspace: "personal", Herramienta: domain.HerramientaClaude, Origen: domain.OrigenAmnesia, Repo: "api",
		Tablero: "per", Tarjeta: b.tj.ID, Inicio: time.Now()}
	if err := ms.GuardarSesion(context.Background(), se); err != nil {
		t.Fatal(err)
	}
	b.json("GET", "/api/workspaces/personal/memoria/paquete?sesion=s1", "", 200, &p)
	if !strings.Contains(p.Texto, "# Tarjeta "+b.tj.ID) || !strings.Contains(p.Texto, "Los tests usan tablas.") || len(p.Secciones) != 5 || p.Secciones[0].Items != 1 {
		t.Fatalf("de la sesión s1:\n%s", p.Texto)
	}
	if env, _ := ms.Enviadas(context.Background(), "s1"); len(env) != 0 {
		t.Fatalf("la previsualización no anota nada: %v", env)
	}
	b.json("GET", "/api/workspaces/personal/memoria/paquete?sesion=no-existe", "", 404, nil)
	b.json("GET", "/api/workspaces/empresa/memoria/paquete?sesion=s1", "", 404, nil)
	b.json("GET", "/api/workspaces/nadie/memoria/paquete", "", 404, nil)

	// Un paquete vacío sale con listas, no null.
	var crudo map[string]any
	b.json("GET", "/api/workspaces/empresa/memoria/paquete?repo=otro", "", 200, &crudo)
	if _, ok := crudo["observaciones"].([]any); !ok {
		t.Fatalf("observaciones es una lista: %v", crudo)
	}
}

// Las rutas nuevas no chocan con las anteriores ({id} de PATCH) y el método importa.
func TestRutasDeConfigYPaqueteNoChocanConElPatchPorId(t *testing.T) {
	b := nuevoBanco(t, true)
	n := b.crear("personal", `{"titulo":"x"}`)
	b.json("PATCH", "/api/workspaces/personal/memoria/"+n.Observacion.ID, `{"estado":"archivada"}`, 200, nil)
	b.json("PATCH", "/api/workspaces/personal/memoria/config", `{"estado":"archivada"}`, 404, nil) // «config» no es una observación
	if rec := b.pedir("POST", "/api/workspaces/personal/memoria/config", `{}`); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST a config: %d", rec.Code)
	}
	if rec := b.pedir("PUT", "/api/workspaces/personal/memoria/paquete", `{}`); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("PUT a paquete: %d", rec.Code)
	}
}

// ---- import de engram ----

const fixtureEngram = "../../adapters/engram/testdata/export-reducido.json"

func cuerpoImportEngram(t *testing.T, mapa string, simular bool, exportacion string) string {
	t.Helper()
	if exportacion == "" {
		b, err := os.ReadFile(fixtureEngram)
		if err != nil {
			t.Fatal(err)
		}
		exportacion = string(b)
	}
	s := `{"mapa":` + mapa + `,"exportacion":` + exportacion
	if simular {
		s += `,"simular":true`
	}
	return s + `}`
}

func TestImportarEngramPorHTTP(t *testing.T) {
	b := nuevoBanco(t, true)
	mapa := `{"mi-proyecto":{"workspace":"personal","repo":"app"},"servidor-audio":{"workspace":"empresa"}}`

	// Una simulación no escribe nada.
	rec := b.pedir("POST", "/api/memoria/importar/engram", cuerpoImportEngram(t, mapa, true, ""))
	if rec.Code != http.StatusOK {
		t.Fatalf("simulación: %d %s", rec.Code, rec.Body)
	}
	var sim memoria.InformeEngram
	if err := json.Unmarshal(rec.Body.Bytes(), &sim); err != nil {
		t.Fatal(err)
	}
	if !sim.Simulacion || sim.Observaciones.Nuevas == 0 {
		t.Fatalf("simulación: %+v", sim)
	}
	if rs := b.listar("/api/workspaces/personal/memoria"); len(rs) != 0 {
		t.Fatalf("la simulación escribió: %d", len(rs))
	}

	rec = b.pedir("POST", "/api/memoria/importar/engram", cuerpoImportEngram(t, mapa, false, ""))
	if rec.Code != http.StatusOK {
		t.Fatalf("import: %d %s", rec.Code, rec.Body)
	}
	var inf memoria.InformeEngram
	if err := json.Unmarshal(rec.Body.Bytes(), &inf); err != nil {
		t.Fatal(err)
	}
	// El mapa no cubre «sin proyecto» ni flutter: quedan fuera.
	if inf.Observaciones.Total != 14 || inf.Observaciones.Borradas != 1 || inf.Observaciones.Nuevas != 11 || inf.Observaciones.SinMapeo != 2 {
		t.Fatalf("informe: %+v", inf.Observaciones)
	}
	nombres := []string{}
	for _, p := range inf.SinMapeo {
		nombres = append(nombres, "«"+p.Proyecto+"»")
	}
	if strings.Join(nombres, ",") != "«»,«flutter»" {
		t.Fatalf("sin mapeo: %+v", inf.SinMapeo)
	}

	// Lo importado se encuentra por la búsqueda de siempre.
	rs := b.listar("/api/workspaces/personal/memoria?q=webhook")
	if len(rs) == 0 || rs[0].Autor != "import" || rs[0].Repo != "app" || rs[0].Tipo != domain.ObsDecision {
		t.Fatalf("buscar: %+v", rs)
	}
	if rs := b.listar("/api/workspaces/empresa/memoria"); len(rs) != 1 {
		t.Fatalf("empresa: %+v", rs)
	}

	// Repetirlo no duplica.
	rec = b.pedir("POST", "/api/memoria/importar/engram", cuerpoImportEngram(t, mapa, false, ""))
	var otra memoria.InformeEngram
	_ = json.Unmarshal(rec.Body.Bytes(), &otra)
	if rec.Code != http.StatusOK || otra.Observaciones.Nuevas != 0 || otra.Observaciones.Existentes != 11 || otra.Sesiones.Nuevas != 0 || otra.Prompts.Nuevas != 0 {
		t.Fatalf("reimport: %d %+v", rec.Code, otra)
	}
}

func TestImportarEngramPorHTTPRechazaPeticionesMalas(t *testing.T) {
	b := nuevoBanco(t, true)
	vacio := `{"sessions":[],"observations":[],"prompts":[]}`
	for nombre, c := range map[string]struct {
		cuerpo string
		codigo int
	}{
		"workspace que no existe": {cuerpoImportEngram(t, `{"x":{"workspace":"nada"}}`, false, vacio), http.StatusNotFound},
		"no es un export":         {cuerpoImportEngram(t, `{"x":{"workspace":"personal"}}`, false, `{"hola":1}`), http.StatusBadRequest},
		"sin mapa":                {cuerpoImportEngram(t, `{}`, false, vacio), http.StatusBadRequest},
		"cuerpo ilegible":         {`{"mapa":`, http.StatusBadRequest},
		"sin export":              {`{"mapa":{"x":{"workspace":"personal"}}}`, http.StatusBadRequest},
	} {
		if rec := b.pedir("POST", "/api/memoria/importar/engram", c.cuerpo); rec.Code != c.codigo {
			t.Errorf("%s: %d %s", nombre, rec.Code, rec.Body)
		}
	}
	// Con un workspace que falta no se escribe nada, aunque otro del mapa exista.
	mapa := `{"mi-proyecto":{"workspace":"personal"},"servidor-audio":{"workspace":"nada"}}`
	if rec := b.pedir("POST", "/api/memoria/importar/engram", cuerpoImportEngram(t, mapa, false, "")); rec.Code != http.StatusNotFound {
		t.Fatalf("mapa con workspace desconocido: %d %s", rec.Code, rec.Body)
	}
	if rs := b.listar("/api/workspaces/personal/memoria"); len(rs) != 0 {
		t.Fatalf("no debía escribirse nada: %d", len(rs))
	}
}

func TestImportarEngramPorHTTPSinMemoria(t *testing.T) {
	b := nuevoBanco(t, false)
	rec := b.pedir("POST", "/api/memoria/importar/engram", cuerpoImportEngram(t, `{"mi-proyecto":{"workspace":"personal"}}`, false, ""))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("sin memoria: %d %s", rec.Code, rec.Body)
	}
}

func TestDesdeUso(t *testing.T) {
	ahora := time.Date(2026, 10, 20, 12, 0, 0, 0, time.UTC)
	for entrada, quiero := range map[string]time.Time{
		"":                     ahora.Add(-7 * 24 * time.Hour),
		"24h":                  ahora.Add(-24 * time.Hour),
		"30m":                  ahora.Add(-30 * time.Minute),
		"7d":                   ahora.Add(-7 * 24 * time.Hour),
		"0d":                   ahora,
		"2026-10-01":           time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC),
		"2026-10-20T10:00:00Z": time.Date(2026, 10, 20, 10, 0, 0, 0, time.UTC),
	} {
		got, err := desdeUso(entrada, ahora)
		if err != nil || !got.Equal(quiero) {
			t.Errorf("%q = %v %v, quiero %v", entrada, got, err, quiero)
		}
	}
	for _, mal := range []string{"ayer", "-5m", "12", "xd", "99999d", "-3d"} {
		if _, err := desdeUso(mal, ahora); err == nil {
			t.Errorf("%q debe rechazarse", mal)
		}
	}
}
