package memoriaapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/workspace"
)

// bancoHilos es el banco con repos declarados en los workspaces.
func bancoHilos(t *testing.T) *banco {
	t.Helper()
	b := nuevoBanco(t, true)
	b.tr.UsarWorkspaces([]workspace.Workspace{
		{Nombre: "personal", Host: "h", Raiz: t.TempDir(), Tablero: workspace.Tablero{ID: "per", Prefijo: "PER"},
			Repos: workspace.Repos{Gestionados: []string{"catalogo"}}},
		{Nombre: "empresa", Host: "h", Raiz: t.TempDir()},
	})
	return b
}

func (b *banco) decodificar(rec interface{ Bytes() []byte }, v any) {
	b.t.Helper()
	if err := json.Unmarshal(rec.Bytes(), v); err != nil {
		b.t.Fatalf("respuesta no es JSON: %v", err)
	}
}

func (b *banco) nuevoHilo(ws, cuerpo string) domain.Hilo {
	b.t.Helper()
	rec := b.pedir("POST", "/api/workspaces/"+ws+"/hilos", cuerpo)
	if rec.Code != http.StatusCreated {
		b.t.Fatalf("POST hilos %s = %d %s", cuerpo, rec.Code, rec.Body)
	}
	var h domain.Hilo
	b.decodificar(rec.Body, &h)
	return h
}

func (b *banco) sesion(id string, mutar ...func(*domain.Sesion)) {
	b.t.Helper()
	se := domain.Sesion{ID: id, Workspace: "personal", Herramienta: domain.HerramientaClaude, Origen: domain.OrigenAmnesia, Inicio: time.Now()}
	for _, m := range mutar {
		m(&se)
	}
	mem, err := b.tr.Memoria.De("personal")
	if err != nil {
		b.t.Fatal(err)
	}
	if err := mem.GuardarSesion(context.Background(), se); err != nil {
		b.t.Fatal(err)
	}
}

func TestHilosCrearListarYCerrar(t *testing.T) {
	b := bancoHilos(t)
	h := b.nuevoHilo("personal", `{"nombre":"Checkout del cliente","repos":["catalogo"]}`)
	if h.Estado != domain.HiloAbierto || h.Workspace != "personal" || len(h.Repos) != 1 {
		t.Fatalf("hilo: %+v", h)
	}
	b.nuevoHilo("personal", `{"nombre":"Notas sueltas"}`)

	for cuerpo, quiero := range map[string]int{
		`{"nombre":"  checkout del CLIENTE "}`:          http.StatusConflict,   // mismo nombre abierto
		`{"nombre":"   "}`:                              http.StatusBadRequest, // sin nombre
		`{"nombre":"x","repos":["core"]}`:               http.StatusBadRequest, // repo que el workspace no declara
		`no es json`:                                    http.StatusBadRequest,
		`{"nombre":"` + strings.Repeat("a", 200) + `"}`: http.StatusBadRequest, // nombre demasiado largo
	} {
		if rec := b.pedir("POST", "/api/workspaces/personal/hilos", cuerpo); rec.Code != quiero {
			t.Errorf("POST hilos %.40s = %d, quiero %d (%s)", cuerpo, rec.Code, quiero, rec.Body)
		}
	}
	if rec := b.pedir("POST", "/api/workspaces/nada/hilos", `{"nombre":"x"}`); rec.Code != http.StatusNotFound {
		t.Errorf("workspace desconocido = %d", rec.Code)
	}

	var lista []app.HiloVista
	rec := b.pedir("GET", "/api/workspaces/personal/hilos", "")
	b.decodificar(rec.Body, &lista)
	if rec.Code != 200 || len(lista) != 2 {
		t.Fatalf("lista: %d %s", rec.Code, rec.Body)
	}
	rec = b.pedir("GET", "/api/workspaces/personal/hilos?repo=catalogo&estado=abierto", "")
	b.decodificar(rec.Body, &lista)
	if len(lista) != 2 { // el de catalogo y el que no limita repos
		t.Fatalf("por repo: %+v", lista)
	}
	if rec := b.pedir("GET", "/api/workspaces/personal/hilos?estado=raro", ""); rec.Code != http.StatusBadRequest {
		t.Errorf("estado raro = %d", rec.Code)
	}
	if rec := b.pedir("GET", "/api/workspaces/empresa/hilos", ""); rec.Code != 200 || strings.TrimSpace(rec.Body.String()) != "[]" {
		t.Errorf("otro workspace no ve los hilos: %d %s", rec.Code, rec.Body)
	}

	rec = b.pedir("POST", "/api/workspaces/personal/hilos/"+h.ID+"/cerrar", "")
	var cerrado domain.Hilo
	b.decodificar(rec.Body, &cerrado)
	if rec.Code != 200 || cerrado.Estado != domain.HiloCerrado || cerrado.Cerrado.IsZero() {
		t.Fatalf("cerrar: %d %s", rec.Code, rec.Body)
	}
	if rec := b.pedir("POST", "/api/workspaces/personal/hilos/nada/cerrar", ""); rec.Code != http.StatusNotFound {
		t.Errorf("cerrar inexistente = %d", rec.Code)
	}
	rec = b.pedir("GET", "/api/workspaces/personal/hilos?estado=abierto", "")
	b.decodificar(rec.Body, &lista)
	if len(lista) != 1 {
		t.Fatalf("abiertos tras cerrar: %+v", lista)
	}
}

func TestHilosAsignarYSugerencia(t *testing.T) {
	b := bancoHilos(t)
	h := b.nuevoHilo("personal", `{"nombre":"Checkout","repos":["catalogo"]}`)
	b.sesion("s1", func(se *domain.Sesion) {
		se.Repo, se.Resumen, se.Cierre = "catalogo", "Se arregló el checkout.", domain.CierreHecho
	})

	// Sugerencia: el hilo aparece entre las candidatas, y todavía no hay una guardada.
	var sg app.SugerenciaHilo
	rec := b.pedir("GET", "/api/workspaces/personal/hilos/sugerencia?sesion=s1", "")
	b.decodificar(rec.Body, &sg)
	if rec.Code != 200 || sg.Guardada != nil || len(sg.Candidatas) != 1 || sg.Candidatas[0].Hilo.ID != h.ID {
		t.Fatalf("sugerencia: %d %s", rec.Code, rec.Body)
	}
	if rec := b.pedir("GET", "/api/workspaces/personal/hilos/sugerencia", ""); rec.Code != http.StatusBadRequest {
		t.Errorf("sin sesión = %d", rec.Code)
	}
	if rec := b.pedir("GET", "/api/workspaces/personal/hilos/sugerencia?sesion=nada", ""); rec.Code != http.StatusNotFound {
		t.Errorf("sesión inexistente = %d", rec.Code)
	}

	// Asignar por nombre; la respuesta trae la sesión y el hilo.
	rec = b.pedir("PUT", "/api/workspaces/personal/sesiones/s1/hilo", `{"hilo":"checkout"}`)
	var as RespuestaAsignarHilo
	b.decodificar(rec.Body, &as)
	if rec.Code != 200 || as.Sesion.Hilo != h.ID || as.Hilo == nil || as.Hilo.ID != h.ID {
		t.Fatalf("asignar: %d %s", rec.Code, rec.Body)
	}
	// Ya con hilo, no hay más sugerencias.
	rec = b.pedir("GET", "/api/workspaces/personal/hilos/sugerencia?sesion=s1", "")
	b.decodificar(rec.Body, &sg)
	if len(sg.Candidatas) != 0 || sg.Guardada != nil || !strings.Contains(rec.Body.String(), `"candidatas":[]`) {
		t.Fatalf("con hilo no se sugiere: %s", rec.Body)
	}
	// Quitarla.
	rec = b.pedir("PUT", "/api/workspaces/personal/sesiones/s1/hilo", `{"hilo":""}`)
	as = RespuestaAsignarHilo{}
	b.decodificar(rec.Body, &as)
	if rec.Code != 200 || as.Sesion.Hilo != "" || as.Hilo != nil || strings.Contains(rec.Body.String(), `"hilo":{`) {
		t.Fatalf("quitar: %d %s", rec.Code, rec.Body)
	}
	// Errores.
	for _, c := range []struct {
		ruta, cuerpo string
		quiero       int
	}{
		{"/api/workspaces/personal/sesiones/s1/hilo", `{"hilo":"nada"}`, http.StatusNotFound},
		{"/api/workspaces/personal/sesiones/nada/hilo", `{"hilo":"checkout"}`, http.StatusNotFound},
		{"/api/workspaces/personal/sesiones/s1/hilo", `no es json`, http.StatusBadRequest},
	} {
		if rec := b.pedir("PUT", c.ruta, c.cuerpo); rec.Code != c.quiero {
			t.Errorf("PUT %s %s = %d, quiero %d (%s)", c.ruta, c.cuerpo, rec.Code, c.quiero, rec.Body)
		}
	}
	b.pedir("POST", "/api/workspaces/personal/hilos/"+h.ID+"/cerrar", "")
	if rec := b.pedir("PUT", "/api/workspaces/personal/sesiones/s1/hilo", `{"hilo":"`+h.ID+`"}`); rec.Code != http.StatusConflict {
		t.Errorf("hilo cerrado = %d (%s)", rec.Code, rec.Body)
	}
}

// Un hilo limitado a otro repo se rechaza con 400, igual que no se ofrece en la lista.
func TestHilosAsignarDeOtroRepoEs400(t *testing.T) {
	b := bancoHilos(t)
	h := b.nuevoHilo("personal", `{"nombre":"Checkout","repos":["catalogo"]}`)
	b.sesion("s1", func(se *domain.Sesion) { se.Repo = "otro" })
	rec := b.pedir("PUT", "/api/workspaces/personal/sesiones/s1/hilo", `{"hilo":"`+h.ID+`"}`)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `{"error":`) {
		t.Fatalf("hilo de otro repo = %d (%s)", rec.Code, rec.Body)
	}
	if id, _, _ := b.tr.ServicioMemoria().HiloDeSesion(context.Background(), "personal", "s1"); id != "" {
		t.Errorf("no se asignó: %q", id)
	}
}

// El cuerpo de «convertir en tarjeta» es opcional: sin Content-Length (chunked)
// y vacío vale igual que sin cuerpo, no es un 400.
func TestHilosConvertirConCuerpoVacioSinLongitud(t *testing.T) {
	b := bancoHilos(t)
	h := b.nuevoHilo("personal", `{"nombre":"Checkout del cliente"}`)
	r := httptest.NewRequest("POST", "/api/workspaces/personal/hilos/"+h.ID+"/tarjeta", io.NopCloser(strings.NewReader("")))
	r.ContentLength = -1
	rec := httptest.NewRecorder()
	b.mux.ServeHTTP(rec, r)
	if rec.Code != http.StatusCreated {
		t.Fatalf("cuerpo vacío en chunked = %d (%s)", rec.Code, rec.Body)
	}
	// Un cuerpo que no es JSON sigue siendo un 400.
	h2 := b.nuevoHilo("personal", `{"nombre":"Otro"}`)
	r = httptest.NewRequest("POST", "/api/workspaces/personal/hilos/"+h2.ID+"/tarjeta", io.NopCloser(strings.NewReader("no es json")))
	r.ContentLength = -1
	rec = httptest.NewRecorder()
	b.mux.ServeHTTP(rec, r)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("cuerpo inválido = %d (%s)", rec.Code, rec.Body)
	}
}

func TestHilosConvertirEnTarjeta(t *testing.T) {
	b := bancoHilos(t)
	h := b.nuevoHilo("personal", `{"nombre":"Checkout del cliente"}`)
	b.sesion("s1", func(se *domain.Sesion) { se.Hilo = h.ID })
	b.crear("personal", `{"tipo":"nota","titulo":"Se armó el carrito","hilo":"`+h.ID+`"}`)

	rec := b.pedir("POST", "/api/workspaces/personal/hilos/"+h.ID+"/tarjeta", "")
	var res app.ResultadoConversion
	b.decodificar(rec.Body, &res)
	if rec.Code != http.StatusCreated || res.Tarjeta.ID == "" || res.Tarjeta.Titulo != "Checkout del cliente" || res.Sesiones != 1 || res.Observaciones != 1 {
		t.Fatalf("convertir: %d %s", rec.Code, rec.Body)
	}
	if len(res.Tarjeta.Bitacora) != 1 {
		t.Errorf("la nota llegó a la tarjeta: %+v", res.Tarjeta.Bitacora)
	}
	if rec := b.pedir("POST", "/api/workspaces/personal/hilos/"+h.ID+"/tarjeta", ""); rec.Code != http.StatusConflict {
		t.Errorf("convertir otra vez = %d (%s)", rec.Code, rec.Body)
	}
	if rec := b.pedir("POST", "/api/workspaces/personal/hilos/nada/tarjeta", `{"titulo":"x"}`); rec.Code != http.StatusNotFound {
		t.Errorf("hilo inexistente = %d", rec.Code)
	}

	// Una sesión, con título propio.
	b.sesion("s2")
	rec = b.pedir("POST", "/api/workspaces/personal/sesiones/s2/tarjeta", `{"titulo":"Probar el cupón"}`)
	b.decodificar(rec.Body, &res)
	if rec.Code != http.StatusCreated || res.Tarjeta.Titulo != "Probar el cupón" || res.Sesiones != 1 {
		t.Fatalf("sesión a tarjeta: %d %s", rec.Code, rec.Body)
	}
	if rec := b.pedir("POST", "/api/workspaces/personal/sesiones/s2/tarjeta", ""); rec.Code != http.StatusConflict {
		t.Errorf("la sesión ya cuelga de una tarjeta = %d", rec.Code)
	}
	if rec := b.pedir("POST", "/api/workspaces/personal/sesiones/nada/tarjeta", ""); rec.Code != http.StatusNotFound {
		t.Errorf("sesión inexistente = %d", rec.Code)
	}
	// Un workspace sin tablero no tiene dónde crear la tarjeta.
	h2 := b.nuevoHilo("empresa", `{"nombre":"Algo"}`)
	if rec := b.pedir("POST", "/api/workspaces/empresa/hilos/"+h2.ID+"/tarjeta", ""); rec.Code != http.StatusBadRequest {
		t.Errorf("sin tablero = %d (%s)", rec.Code, rec.Body)
	}
}

func TestHilosSinMemoria(t *testing.T) {
	b := nuevoBanco(t, false)
	for _, c := range []struct{ metodo, ruta, cuerpo string }{
		{"GET", "/api/workspaces/personal/hilos", ""},
		{"POST", "/api/workspaces/personal/hilos", `{"nombre":"x"}`},
		{"POST", "/api/workspaces/personal/hilos/h/cerrar", ""},
		{"GET", "/api/workspaces/personal/hilos/sugerencia?sesion=s", ""},
		{"PUT", "/api/workspaces/personal/sesiones/s/hilo", `{"hilo":"h"}`},
		{"POST", "/api/workspaces/personal/sesiones/s/tarjeta", ""},
	} {
		if rec := b.pedir(c.metodo, c.ruta, c.cuerpo); rec.Code != http.StatusServiceUnavailable {
			t.Errorf("%s %s sin memoria = %d, quiero 503 (%s)", c.metodo, c.ruta, rec.Code, rec.Body)
		}
	}
}

// GET …/hilos?abiertos=1 lista los hilos abiertos a la vista, con la carpeta y, en
// el que se creó solo para una sesión suelta, a qué hilo se propone unirlo; unirlo
// (PUT …/sesiones/{id}/hilo) deja un solo hilo.
func TestHilosAbiertosListaLosCreadosSolosYLaPropuestaDeUnion(t *testing.T) {
	b := bancoHilos(t)
	ctx := context.Background()
	m := b.tr.ServicioMemoria()
	b.sesion("s1", func(se *domain.Sesion) { se.Dir = "/work/acme/catalogo" })
	b.sesion("s2", func(se *domain.Sesion) { se.Dir = "/work/acme/catalogo" })
	a1, err := m.AsegurarHilo(ctx, "personal", "s1")
	if err != nil || !a1.Creado {
		t.Fatalf("hilo de s1: %+v %v", a1, err)
	}
	a2, err := m.AsegurarHilo(ctx, "personal", "s2")
	if err != nil || a2.Propuesto == nil {
		t.Fatalf("hilo de s2: %+v %v", a2, err)
	}

	// Un hilo cerrado no figura entre los abiertos.
	cerrado := b.nuevoHilo("personal", `{"nombre":"Ya terminado"}`)
	b.pedir("POST", "/api/workspaces/personal/hilos/"+cerrado.ID+"/cerrar", "")

	var lista []app.HiloVista
	rec := b.pedir("GET", "/api/workspaces/personal/hilos?abiertos=1", "")
	b.decodificar(rec.Body, &lista)
	if rec.Code != 200 || len(lista) != 2 {
		t.Fatalf("abiertos: %d %s", rec.Code, rec.Body)
	}
	for _, h := range lista {
		if h.Carpeta != "/work/acme/catalogo" || !h.Auto || h.Sesiones != 1 {
			t.Errorf("hilo: %+v", h)
		}
		if h.ID == a2.Hilo.ID && (h.Propuesta == nil || h.Propuesta.Hilo.ID != a1.Hilo.ID || h.Propuesta.Sesion != "s2") {
			t.Errorf("propuesta de unión: %+v", h.Propuesta)
		}
		if h.ID == a1.Hilo.ID && h.Propuesta != nil {
			t.Errorf("el primero no tiene a quién unirse: %+v", h.Propuesta)
		}
	}
	// abiertos=1 es el estado «abierto»: no se combina con otro.
	if rec := b.pedir("GET", "/api/workspaces/personal/hilos?abiertos=1&estado=cerrado", ""); rec.Code != http.StatusBadRequest {
		t.Errorf("abiertos con estado=cerrado = %d", rec.Code)
	}
	if rec := b.pedir("GET", "/api/workspaces/personal/hilos?abiertos=1&estado=abierto", ""); rec.Code != 200 {
		t.Errorf("abiertos con estado=abierto = %d", rec.Code)
	}
	// Otro workspace no los ve.
	if rec := b.pedir("GET", "/api/workspaces/empresa/hilos?abiertos=1", ""); rec.Code != 200 || strings.TrimSpace(rec.Body.String()) != "[]" {
		t.Errorf("otro workspace: %d %s", rec.Code, rec.Body)
	}

	// «Unir a…»: la API de siempre; queda un solo hilo.
	rec = b.pedir("PUT", "/api/workspaces/personal/sesiones/s2/hilo", `{"hilo":"`+a1.Hilo.ID+`"}`)
	if rec.Code != 200 {
		t.Fatalf("unir: %d %s", rec.Code, rec.Body)
	}
	rec = b.pedir("GET", "/api/workspaces/personal/hilos?abiertos=1", "")
	b.decodificar(rec.Body, &lista)
	if len(lista) != 1 || lista[0].ID != a1.Hilo.ID || lista[0].Sesiones != 2 {
		t.Fatalf("tras unir: %+v", lista)
	}
	if rec := b.pedir("GET", "/api/workspaces/personal/hilos?estado=archivado", ""); rec.Code != 200 || strings.TrimSpace(rec.Body.String()) != "[]" {
		t.Errorf("archivados: %d %s", rec.Code, rec.Body)
	}
}
