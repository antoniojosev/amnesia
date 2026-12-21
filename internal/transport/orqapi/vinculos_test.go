package orqapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/acceso"
	"github.com/antoniojosev/amnesia/internal/orquestador"
	"github.com/antoniojosev/amnesia/internal/peers"
)

// peerFalso es un daemon con la guardia de verdad: /healthz y /api/workspaces.
func peerFalso(t *testing.T, host string) (*httptest.Server, *acceso.Concedidos) {
	t.Helper()
	conc, err := acceso.AbrirConcedidos(filepath.Join(t.TempDir(), "concedidos.json"))
	if err != nil {
		t.Fatal(err)
	}
	g := &acceso.Guardia{Token: strings.Repeat("p", 64), Concedidos: conc}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "host": host, "version": "v-peer"})
	})
	mux.HandleFunc("GET /api/workspaces", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("[]")) })
	srv := httptest.NewServer(g.Envolver(mux))
	t.Cleanup(srv.Close)
	return srv, conc
}

func codigoDe(t *testing.T, srv *httptest.Server, conc *acceso.Concedidos, host string) (string, acceso.Concedido) {
	t.Helper()
	token, v, err := conc.Crear("orq", acceso.AlcanceControl, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return acceso.Codigo{Host: host, URL: srv.URL, Token: token, Alcance: v.Alcance, Tipo: "linux"}.Codificar(), v
}

func apiVinculos(t *testing.T) (*Vinculos, http.Handler, *int) {
	t.Helper()
	reg, err := acceso.AbrirVinculos(filepath.Join(t.TempDir(), "vinculos.json"))
	if err != nil {
		t.Fatal(err)
	}
	avisos := 0
	v := &Vinculos{Registro: reg, HostPropio: "personal", URLPropia: "http://127.0.0.1:1", Revisar: func() { avisos++ }}
	mux := http.NewServeMux()
	v.Registrar(mux)
	return v, mux, &avisos
}

func v0(t *testing.T) *acceso.Vinculos {
	t.Helper()
	r, err := acceso.AbrirVinculos(filepath.Join(t.TempDir(), "vinculos.json"))
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func postar(h http.Handler, ruta, cuerpo string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, ruta, strings.NewReader(cuerpo))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestAgregarVinculoCompruebaYGuarda(t *testing.T) {
	srv, conc := peerFalso(t, "trabajo")
	v, h, avisos := apiVinculos(t)
	cod, _ := codigoDe(t, srv, conc, "trabajo")
	w := postar(h, "/api/acceso/vinculos", `{"codigo":"`+cod+`","etiqueta":"Empresa"}`)
	if w.Code != http.StatusCreated {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	x, ok := v.Registro.De("trabajo")
	if !ok || x.Etiqueta != "Empresa" || x.Tipo != "linux" || x.URL != srv.URL || *avisos != 1 {
		t.Fatalf("%+v %v avisos=%d", x, ok, *avisos)
	}
	// La lista no lleva tokens.
	r := httptest.NewRequest(http.MethodGet, "/api/acceso/vinculos", nil)
	rw := httptest.NewRecorder()
	h.ServeHTTP(rw, r)
	if strings.Contains(rw.Body.String(), x.Token) || !strings.Contains(rw.Body.String(), "trabajo") {
		t.Fatalf("lista: %s", rw.Body.String())
	}
}

func TestAgregarVinculoRechaza(t *testing.T) {
	srv, conc := peerFalso(t, "trabajo")
	_, h, _ := apiVinculos(t)

	// El código dice otro host del que responde.
	cod, _ := codigoDe(t, srv, conc, "otro")
	if w := postar(h, "/api/acceso/vinculos", `{"codigo":"`+cod+`"}`); w.Code != http.StatusBadGateway || !strings.Contains(w.Body.String(), "responde el host") {
		t.Fatalf("host cambiado: %d %s", w.Code, w.Body.String())
	}
	// Mismo nombre que este daemon.
	cod, _ = codigoDe(t, srv, conc, "personal")
	if w := postar(h, "/api/acceso/vinculos", `{"codigo":"`+cod+`"}`); w.Code != http.StatusConflict {
		t.Fatalf("mismo nombre: %d %s", w.Code, w.Body.String())
	}
	// Revocado antes de pegarlo.
	cod, c := codigoDe(t, srv, conc, "trabajo")
	if _, err := conc.Revocar(c.ID); err != nil {
		t.Fatal(err)
	}
	if w := postar(h, "/api/acceso/vinculos", `{"codigo":"`+cod+`"}`); w.Code != http.StatusBadGateway || !strings.Contains(w.Body.String(), "no reconoce") {
		t.Fatalf("revocado: %d %s", w.Code, w.Body.String())
	}
	// Pegado en el mismo daemon que lo dio: lo dice así, no como un choque de nombres.
	v2 := &Vinculos{Registro: v0(t), HostPropio: "trabajo", URLPropia: srv.URL}
	cod, _ = codigoDe(t, srv, conc, "trabajo")
	if _, _, codigo, err := v2.Agregar(context.Background(), cod, ""); codigo != http.StatusConflict || err == nil || !strings.Contains(err.Error(), "este mismo daemon") {
		t.Fatalf("mismo daemon: %d %v", codigo, err)
	}
	// Basura.
	if w := postar(h, "/api/acceso/vinculos", `{"codigo":"hola"}`); w.Code != http.StatusBadRequest {
		t.Fatalf("basura: %d", w.Code)
	}
}

func TestSugerenciasSoloLosNoVinculados(t *testing.T) {
	srv, conc := peerFalso(t, "trabajo")
	v, h, _ := apiVinculos(t)
	u, _ := url.Parse(srv.URL)
	p, _ := strconv.Atoi(u.Port())
	v.Puertos = []int{p}
	pedirSug := func() []Sugerencia {
		r := httptest.NewRequest(http.MethodGet, "/api/acceso/vinculos/sugerencias", nil)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		var out []Sugerencia
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return out
	}
	if s := pedirSug(); len(s) != 1 || s[0].Host != "trabajo" || s[0].Version != "v-peer" {
		t.Fatalf("antes de vincular: %+v", s)
	}
	cod, _ := codigoDe(t, srv, conc, "trabajo")
	if w := postar(h, "/api/acceso/vinculos", `{"codigo":"`+cod+`"}`); w.Code != http.StatusCreated {
		t.Fatal(w.Body.String())
	}
	if s := pedirSug(); len(s) != 0 {
		t.Fatalf("ya vinculado: %+v", s)
	}
}

// El proxy /h/<host>/ no deja salir la cookie ni el token de este daemon: pone
// el del vínculo y quién está detrás. Y un host vinculado sin anuncio en el
// directorio de peers se descubre igual.
func TestProxyCambiaLasCredencialesPorLasDelVinculo(t *testing.T) {
	var vistas http.Header
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" {
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "host": "trabajo"})
			return
		}
		vistas = r.Header.Clone()
		_, _ = w.Write([]byte("[]"))
	}))
	defer peer.Close()
	reg, _ := acceso.AbrirVinculos(filepath.Join(t.TempDir(), "vinculos.json"))
	tokenVinculo := strings.Repeat("v", 43)
	if err := reg.Guardar(acceso.Vinculo{Host: "trabajo", URL: peer.URL, Token: tokenVinculo, Alcance: acceso.AlcanceControl}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	o := &orquestador.Orquestador{Propio: peers.Anuncio{Host: "personal", URL: "http://127.0.0.1:1"}, Vinculos: reg, CadaDescubrir: 20 * time.Millisecond}
	go o.Correr(ctx)
	for i := 0; ; i++ {
		if _, ok := o.Anuncio("trabajo"); ok {
			break
		}
		if i > 200 {
			t.Fatal("no se descubrió el host vinculado")
		}
		time.Sleep(20 * time.Millisecond)
	}
	mux := http.NewServeMux()
	Registrar(mux, o, nil, nil)
	r := httptest.NewRequest(http.MethodGet, "/h/trabajo/api/workspaces", nil)
	r.Header.Set("Authorization", "Bearer token-propio-que-no-debe-salir")
	r.AddCookie(&http.Cookie{Name: acceso.NombreCookie, Value: "cookie-propia"})
	r = r.WithContext(acceso.ConQuien(r.Context(), acceso.Quien{Clase: acceso.ClasePersona, Origen: acceso.OrigenPersona}))
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	if got := vistas.Get("Authorization"); got != "Bearer "+tokenVinculo {
		t.Fatalf("Authorization en el peer: %q", got)
	}
	if vistas.Get("Cookie") != "" {
		t.Fatalf("la cookie salió hacia el peer: %q", vistas.Get("Cookie"))
	}
	if vistas.Get(acceso.CabeceraOrigen) != acceso.OrigenPersona {
		t.Fatalf("origen: %q", vistas.Get(acceso.CabeceraOrigen))
	}
}
