package prapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/antoniojosev/amnesia/internal/adapters/gh"
	"github.com/antoniojosev/amnesia/internal/app"
)

// servicioFalso anota la última llamada y devuelve err si lo hay.
type servicioFalso struct {
	err      error
	obj      app.ObjetivoPR
	repo     string
	n        int
	accion   app.AccionPR
	crear    app.PeticionCrearPR
	edicion  app.EdicionPR
	fresco   bool
	listados int
}

func (s *servicioFalso) Listar(_ context.Context, o app.ObjetivoPR, fresco bool) ([]gh.Resumen, []string, error) {
	s.obj, s.fresco = o, fresco
	s.listados++
	return []gh.Resumen{{Repo: "api", Numero: 3}}, []string{"otro: el repo no está en este host"}, s.err
}

func (s *servicioFalso) Detalle(_ context.Context, o app.ObjetivoPR, repo string, n int, fresco bool) (gh.Detalle, error) {
	s.obj, s.repo, s.n, s.fresco = o, repo, n, fresco
	return gh.Detalle{Repo: repo, Numero: n}, s.err
}

func (s *servicioFalso) Log(_ context.Context, o app.ObjetivoPR, repo string, n int, job int64) (app.LogCheck, error) {
	s.obj, s.repo, s.n = o, repo, n
	return app.LogCheck{Lineas: []string{fmt.Sprint(job)}}, s.err
}

func (s *servicioFalso) Borrador(_ context.Context, o app.ObjetivoPR, repo string) (app.BorradorPR, error) {
	s.obj, s.repo = o, repo
	return app.BorradorPR{Titulo: "t"}, s.err
}

func (s *servicioFalso) Crear(_ context.Context, o app.ObjetivoPR, p app.PeticionCrearPR) (app.ResultadoPR, error) {
	s.obj, s.crear = o, p
	if s.err != nil {
		return app.ResultadoPR{}, s.err
	}
	return app.ResultadoPR{OK: true, Detalle: &gh.Detalle{Numero: 9}}, nil
}

func (s *servicioFalso) Accion(_ context.Context, o app.ObjetivoPR, repo string, n int, a app.AccionPR) (app.ResultadoPR, error) {
	s.obj, s.repo, s.n, s.accion = o, repo, n, a
	if s.err != nil {
		return app.ResultadoPR{}, s.err
	}
	return app.ResultadoPR{OK: true, Avisos: []string{"sin releer"}}, nil
}

func (s *servicioFalso) Editar(_ context.Context, o app.ObjetivoPR, repo string, n int, e app.EdicionPR) (app.ResultadoPR, error) {
	s.obj, s.repo, s.n, s.edicion = o, repo, n, e
	if s.err != nil {
		return app.ResultadoPR{}, s.err
	}
	return app.ResultadoPR{OK: true, Detalle: &gh.Detalle{Numero: n}}, nil
}

func montar(s Servicio) *http.ServeMux {
	mux := http.NewServeMux()
	Registrar(mux, s)
	mux.Handle("POST "+BaseTarjeta, CrearEnTarjeta(s)) // en el daemon lo monta httpapi
	return mux
}

type peticion struct {
	metodo, ruta, cuerpo string
	cabeceras            map[string]string
	remoto               string
}

func hacer(t *testing.T, mux http.Handler, p peticion) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(p.metodo, p.ruta, strings.NewReader(p.cuerpo))
	r.RemoteAddr = "127.0.0.1:50000"
	if p.remoto != "" {
		r.RemoteAddr = p.remoto
	}
	for k, v := range p.cabeceras {
		r.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	return w
}

const tj = "/api/tableros/nub/tarjetas/NUB-1/prs"
const hl = "/api/workspaces/nimbo/hilos/NUB-H01/prs"

func TestListaConAvisosEnCabeceraOObjeto(t *testing.T) {
	s := &servicioFalso{}
	mux := montar(s)
	w := hacer(t, mux, peticion{metodo: "GET", ruta: tj + "?fresco=1"})
	var prs []gh.Resumen
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &prs) != nil || len(prs) != 1 || !s.fresco || s.obj.Tarjeta != "NUB-1" {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	var avisos []string
	crudo, _ := url.QueryUnescape(w.Header().Get(CabeceraAvisos))
	if json.Unmarshal([]byte(crudo), &avisos) != nil || len(avisos) != 1 {
		t.Fatalf("cabecera %q", w.Header().Get(CabeceraAvisos))
	}
	w = hacer(t, mux, peticion{metodo: "GET", ruta: hl + "?avisos=1"})
	var obj struct {
		PRs    []gh.Resumen `json:"prs"`
		Avisos []string     `json:"avisos"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &obj) != nil || len(obj.PRs) != 1 || len(obj.Avisos) != 1 || s.obj.Hilo != "NUB-H01" || s.obj.Workspace != "nimbo" {
		t.Fatalf("%d %s %+v", w.Code, w.Body, s.obj)
	}
}

func TestEscriturasSoloDeUnaPersonaEnEsteEquipo(t *testing.T) {
	cuerpos := map[string]string{
		"POST " + tj:                                   `{"repo":"api","titulo":"t"}`,
		"POST " + hl:                                   `{"repo":"api","titulo":"t"}`,
		"POST " + tj + "/api/3/fusionar":               `{"metodo":"squash"}`,
		"POST " + hl + "/api/3/cerrar":                 `{}`,
		"POST " + tj + "/api/3/hilos/PRRT_1/responder": `{"cuerpo":"x"}`,
		"PATCH " + tj + "/api/3":                       `{"titulo":"x"}`,
	}
	for ruta, cuerpo := range cuerpos {
		m, r, _ := strings.Cut(ruta, " ")
		casos := []struct {
			nombre string
			p      peticion
			codigo int
		}{
			{"agente", peticion{cabeceras: map[string]string{"X-Amnesia-Autor": "agente:s1:ana"}}, 403},
			{"desde la red", peticion{remoto: "192.168.1.20:4000"}, 403},
			{"reenviado desde la red", peticion{cabeceras: map[string]string{"X-Forwarded-For": "192.168.1.20"}}, 403},
			{"Forwarded", peticion{cabeceras: map[string]string{"Forwarded": "for=127.0.0.1"}}, 403},
			{"reenviado por un peer local", peticion{cabeceras: map[string]string{"X-Forwarded-For": "127.0.0.1"}}, 0},
			{"persona", peticion{cabeceras: map[string]string{"X-Amnesia-Autor": "persona:ana"}}, 0},
		}
		for _, c := range casos {
			s := &servicioFalso{}
			c.p.metodo, c.p.ruta, c.p.cuerpo = m, r, cuerpo
			w := hacer(t, montar(s), c.p)
			if c.codigo != 0 && w.Code != c.codigo {
				t.Errorf("%s %s: %d %s", ruta, c.nombre, w.Code, w.Body)
			}
			if c.codigo == 0 && w.Code >= 300 {
				t.Errorf("%s %s: %d %s", ruta, c.nombre, w.Code, w.Body)
			}
		}
	}
}

func TestCuerposYCodigos(t *testing.T) {
	casos := []struct {
		nombre string
		p      peticion
		err    error
		codigo int
		comp   func(*servicioFalso) bool
	}{
		{"crear", peticion{metodo: "POST", ruta: tj, cuerpo: `{"repo":"api","titulo":"t","cuerpo":"c","base":"main","borrador":true}`}, nil, 201,
			func(s *servicioFalso) bool { return s.crear.Borrador && s.crear.Base == "main" }},
		{"crear campo desconocido", peticion{metodo: "POST", ruta: tj, cuerpo: `{"repo":"api","titulo":"t","draft":true}`}, nil, 400, nil},
		{"refresco del hilo con {}", peticion{metodo: "POST", ruta: hl, cuerpo: `{}`}, nil, 200,
			func(s *servicioFalso) bool { return s.listados == 1 && s.fresco }},
		{"refrescar hilo", peticion{metodo: "POST", ruta: hl + "/refrescar"}, nil, 200, func(s *servicioFalso) bool { return s.fresco }},
		{"fusionar", peticion{metodo: "POST", ruta: tj + "/api/3/fusionar", cuerpo: `{"metodo":"rebase","borrar_rama":true,"auto":true}`}, nil, 200,
			func(s *servicioFalso) bool {
				return s.accion.Tipo == gh.OpFusionar && s.accion.Metodo == "rebase" && s.accion.BorrarRama && s.accion.Auto && s.n == 3 && s.repo == "api"
			}},
		{"fusionar campo desconocido", peticion{metodo: "POST", ruta: tj + "/api/3/fusionar", cuerpo: `{"admin":true}`}, nil, 400, nil},
		{"listo con cuerpo vacío", peticion{metodo: "POST", ruta: tj + "/api/3/listo"}, nil, 200, func(s *servicioFalso) bool { return s.accion.Tipo == gh.OpListo }},
		{"reejecutar", peticion{metodo: "POST", ruta: tj + "/api/3/reejecutar", cuerpo: `{"solo_fallidos":true,"run_id":111}`}, nil, 200,
			func(s *servicioFalso) bool { return s.accion.SoloFallidos && s.accion.RunID == 111 }},
		{"revision", peticion{metodo: "POST", ruta: tj + "/api/3/revision", cuerpo: `{"evento":"cambios","cuerpo":"falta"}`}, nil, 200,
			func(s *servicioFalso) bool { return s.accion.Evento == "cambios" && s.accion.Cuerpo == "falta" }},
		{"acción desconocida", peticion{metodo: "POST", ruta: tj + "/api/3/borrar-repo", cuerpo: `{}`}, nil, 404, nil},
		{"número inválido", peticion{metodo: "POST", ruta: tj + "/api/x/cerrar", cuerpo: `{}`}, nil, 400, nil},
		{"resolver sin valor", peticion{metodo: "POST", ruta: hl + "/api/3/hilos/PRRT_1/resolver", cuerpo: `{}`}, nil, 400, nil},
		{"resolver", peticion{metodo: "POST", ruta: hl + "/api/3/hilos/PRRT_1/resolver", cuerpo: `{"resuelto":false}`}, nil, 200,
			func(s *servicioFalso) bool {
				return s.accion.Tipo == gh.OpResolver && s.accion.Hilo == "PRRT_1" && !s.accion.Resuelto
			}},
		{"editar", peticion{metodo: "PATCH", ruta: tj + "/api/3", cuerpo: `{"labels_poner":["bug"],"revisores_poner":["luis"]}`}, nil, 200,
			func(s *servicioFalso) bool {
				return s.edicion.LabelsPoner[0] == "bug" && s.edicion.RevisoresPoner[0] == "luis"
			}},
		{"borrador", peticion{metodo: "GET", ruta: tj + "/borrador?repo=api"}, nil, 200, func(s *servicioFalso) bool { return s.repo == "api" }},
		{"detalle fresco", peticion{metodo: "GET", ruta: hl + "/api/3?fresco=1"}, nil, 200, func(s *servicioFalso) bool { return s.fresco && s.n == 3 }},
		{"log", peticion{metodo: "GET", ruta: tj + "/api/3/checks/222/log"}, nil, 200, nil},
		{"log job inválido", peticion{metodo: "GET", ruta: tj + "/api/3/checks/abc/log"}, nil, 400, nil},
		{"inválido → 400", peticion{metodo: "POST", ruta: tj + "/api/3/comentar", cuerpo: `{"cuerpo":""}`}, fmt.Errorf("%w: falta", app.ErrPRInvalido), 400, nil},
		{"no existe → 404", peticion{metodo: "GET", ruta: tj + "/api/3"}, fmt.Errorf("%w: no", app.ErrPRNoExiste), 404, nil},
		{"sin workspace → 404", peticion{metodo: "GET", ruta: tj}, app.ErrSinWorkspace, 404, nil},
		{"conflicto → 409", peticion{metodo: "POST", ruta: tj + "/api/3/listo"}, fmt.Errorf("%w: no es borrador", app.ErrPRConflicto), 409, nil},
		{"rechazo → 422", peticion{metodo: "POST", ruta: tj + "/api/3/cerrar"}, fmt.Errorf("%w: sin permiso", app.ErrPRRechazo), 422, nil},
	}
	for _, c := range casos {
		s := &servicioFalso{err: c.err}
		w := hacer(t, montar(s), c.p)
		if w.Code != c.codigo {
			t.Errorf("%s: %d %s", c.nombre, w.Code, w.Body)
			continue
		}
		if c.comp != nil && !c.comp(s) {
			t.Errorf("%s: llegó %+v", c.nombre, s)
		}
		if w.Code >= 400 && !strings.Contains(w.Body.String(), `"error"`) {
			t.Errorf("%s: error sin mensaje: %s", c.nombre, w.Body)
		}
	}
}

func TestEsRefresco(t *testing.T) {
	for cuerpo, want := range map[string]bool{"": true, " {} ": true, `{"repo":"a"}`: false, `[]`: false} {
		r := httptest.NewRequest("POST", "/", strings.NewReader(cuerpo))
		got, b, err := EsRefresco(httptest.NewRecorder(), r)
		if err != nil || got != want || string(b) != cuerpo {
			t.Errorf("%q → %v %q %v", cuerpo, got, b, err)
		}
	}
}
