package acceso

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCargarOCrearCreaUnaVezYCorrigePermisos(t *testing.T) {
	ruta := filepath.Join(t.TempDir(), "run", "token")
	a, err := CargarOCrear(ruta)
	if err != nil || len(a) != 64 {
		t.Fatalf("token %q, %v", a, err)
	}
	st, _ := os.Stat(ruta)
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("permisos %v", st.Mode().Perm())
	}
	b, err := CargarOCrear(ruta)
	if err != nil || b != a {
		t.Fatalf("segunda vez: %q %v", b, err)
	}
	if err := os.Chmod(ruta, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Leer(ruta); err != nil {
		t.Fatal(err)
	}
	if st, _ := os.Stat(ruta); st.Mode().Perm() != 0o600 {
		t.Fatalf("no corrigió los permisos: %v", st.Mode().Perm())
	}
	if err := os.WriteFile(ruta, []byte("corto\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Leer(ruta); err == nil {
		t.Fatal("un token corto debería fallar")
	}
}

func TestCookieFirmadaYCaduca(t *testing.T) {
	ahora := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	c := Cookie("secreto-del-daemon-0123456789abcdef", ahora.Add(time.Hour))
	if _, ok := CookieValida("secreto-del-daemon-0123456789abcdef", c, ahora); !ok {
		t.Fatal("la cookie recién firmada no vale")
	}
	if _, ok := CookieValida("otro-secreto-0123456789abcdef-xxxx", c, ahora); ok {
		t.Fatal("vale con otro token")
	}
	if _, ok := CookieValida("secreto-del-daemon-0123456789abcdef", c, ahora.Add(2*time.Hour)); ok {
		t.Fatal("vale caducada")
	}
	lejana := Cookie("secreto-del-daemon-0123456789abcdef", ahora.Add(10*DuracionCookie))
	if _, ok := CookieValida("secreto-del-daemon-0123456789abcdef", lejana, ahora); ok {
		t.Fatal("una caducidad más allá de la duración máxima no debe valer")
	}
	for _, mala := range []string{"", "x", "123.", ".abc", "abc.def"} {
		if _, ok := CookieValida("secreto-del-daemon-0123456789abcdef", mala, ahora); ok {
			t.Fatalf("%q vale", mala)
		}
	}
}

func TestBearer(t *testing.T) {
	casos := map[string]string{"Bearer abc": "abc", "bearer  abc ": "abc", "Basic abc": "", "": "", "Bearer": ""}
	for in, quiero := range casos {
		if got := Bearer(in); got != quiero {
			t.Errorf("Bearer(%q) = %q, quiero %q", in, got, quiero)
		}
	}
}

// guardiaDePrueba monta la guardia sobre un mux que responde quién llegó.
func guardiaDePrueba(t *testing.T, modo string) (*Guardia, http.Handler) {
	t.Helper()
	conc, err := AbrirConcedidos(filepath.Join(t.TempDir(), "concedidos.json"))
	if err != nil {
		t.Fatal(err)
	}
	g := &Guardia{Token: strings.Repeat("t", 64), Modo: modo, Concedidos: conc,
		Exento: func(r *http.Request) bool { return !strings.HasPrefix(r.URL.Path, "/api/") }}
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		q, _ := DeContexto(r.Context())
		_ = json.NewEncoder(w).Encode(map[string]string{
			"clase": string(q.Clase), "origen": q.Origen, "fwd": r.Header.Get("Forwarded"), "cab": r.Header.Get(CabeceraOrigen),
		})
	})
	(&API{Guardia: g, Host: "aqui", URL: "http://127.0.0.1:9811", Tipo: "linux"}).Registrar(mux)
	return g, g.Envolver(mux)
}

func pedirA(h http.Handler, metodo, ruta string, cabeceras map[string]string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	r := httptest.NewRequest(metodo, ruta, nil)
	for k, v := range cabeceras {
		r.Header.Set(k, v)
	}
	for _, c := range cookies {
		r.AddCookie(c)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func cuerpo(t *testing.T, w *httptest.ResponseRecorder) map[string]string {
	t.Helper()
	var m map[string]string
	if err := json.Unmarshal(w.Body.Bytes(), &m); err != nil {
		t.Fatalf("%d %s: %v", w.Code, w.Body.String(), err)
	}
	return m
}

func TestGuardiaExigeCredencial(t *testing.T) {
	g, h := guardiaDePrueba(t, ModoExigir)
	if w := pedirA(h, "GET", "/api/workspaces", nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("sin credencial: %d", w.Code)
	}
	if w := pedirA(h, "GET", "/api/workspaces", map[string]string{"Authorization": "Bearer malo-malo-malo-malo-malo-malo-malo-malo"}); w.Code != http.StatusUnauthorized {
		t.Fatalf("token malo: %d", w.Code)
	}
	// Exentos: /healthz, la interfaz y el canje.
	for _, ruta := range []string{"/healthz", "/", "/assets/x.js"} {
		if w := pedirA(h, "GET", ruta, nil); w.Code != http.StatusOK {
			t.Fatalf("%s exento: %d", ruta, w.Code)
		}
	}
	// Un POST a la interfaz no está exento.
	if w := pedirA(h, "POST", "/algo", nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("POST fuera de la API sin credencial: %d", w.Code)
	}
	w := pedirA(h, "GET", "/api/x", map[string]string{"Authorization": "Bearer " + g.Token, CabeceraOrigen: OrigenAgenteGeneral})
	if m := cuerpo(t, w); m["clase"] != "local" || m["origen"] != OrigenAgenteGeneral || m["cab"] != "" {
		t.Fatalf("local: %v", m)
	}
}

func TestGuardiaQuitaElOrigenDeQuienNoEsDeConfianza(t *testing.T) {
	g, h := guardiaDePrueba(t, ModoExigir)
	c := &http.Cookie{Name: NombreCookie, Value: Cookie(g.Token, time.Now().Add(time.Hour))}
	w := pedirA(h, "GET", "/api/x", map[string]string{CabeceraOrigen: OrigenAgenteGeneral}, c)
	if m := cuerpo(t, w); m["clase"] != "persona" || m["origen"] != OrigenPersona {
		t.Fatalf("la cookie no puede declararse agente: %v", m)
	}
}

func TestGuardiaPermisivaDejaPasarYMarcaAnonima(t *testing.T) {
	_, h := guardiaDePrueba(t, ModoPermisivo)
	w := pedirA(h, "GET", "/api/x", map[string]string{CabeceraOrigen: OrigenAgenteGeneral})
	if m := cuerpo(t, w); m["clase"] != "anonima" || m["origen"] != "" {
		t.Fatalf("%v", m)
	}
	// Ni en permisivo se gestiona el acceso sin credencial.
	if w := pedirA(h, "POST", "/api/acceso/codigo", nil); w.Code != http.StatusForbidden {
		t.Fatalf("código anónimo: %d", w.Code)
	}
}

func TestCodigoDeUnUsoDaCookie(t *testing.T) {
	g, h := guardiaDePrueba(t, ModoExigir)
	w := pedirA(h, "POST", "/api/acceso/codigo", map[string]string{"Authorization": "Bearer " + g.Token})
	if w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	var res struct{ Ruta string }
	_ = json.Unmarshal(w.Body.Bytes(), &res)
	w = pedirA(h, "GET", res.Ruta, nil)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/" {
		t.Fatalf("canje: %d %s", w.Code, w.Header().Get("Location"))
	}
	cookies := w.Result().Cookies()
	if len(cookies) != 1 || cookies[0].Name != NombreCookie || !cookies[0].HttpOnly || cookies[0].SameSite != http.SameSiteStrictMode {
		t.Fatalf("cookie: %+v", cookies)
	}
	if w := pedirA(h, "GET", "/api/x", nil, cookies[0]); w.Code != http.StatusOK {
		t.Fatalf("con la cookie: %d", w.Code)
	}
	// El código ya se usó.
	if w := pedirA(h, "GET", res.Ruta, nil); w.Code != http.StatusForbidden {
		t.Fatalf("segundo canje: %d", w.Code)
	}
	// Un destino fuera del daemon se ignora.
	w = pedirA(h, "POST", "/api/acceso/codigo", map[string]string{"Authorization": "Bearer " + g.Token})
	_ = json.Unmarshal(w.Body.Bytes(), &res)
	w = pedirA(h, "GET", res.Ruta+"&a=//malo.example", nil)
	if w.Header().Get("Location") != "/" {
		t.Fatalf("redirección abierta: %s", w.Header().Get("Location"))
	}
}

func TestCodigoCaduca(t *testing.T) {
	ahora := time.Now()
	g := &Guardia{Token: strings.Repeat("t", 64), Ahora: func() time.Time { return ahora }}
	c, err := g.NuevoCodigo()
	if err != nil {
		t.Fatal(err)
	}
	ahora = ahora.Add(DuracionCodigo + time.Second)
	if g.Canjear(c) {
		t.Fatal("canjeó un código caducado")
	}
}

func TestVinculoConcedidoYAlcance(t *testing.T) {
	g, h := guardiaDePrueba(t, ModoExigir)
	auth := map[string]string{"Authorization": "Bearer " + g.Token}
	w := pedirA(h, "POST", "/api/acceso/concedidos", auth)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("sin cuerpo: %d", w.Code)
	}
	r := httptest.NewRequest("POST", "/api/acceso/concedidos", strings.NewReader(`{"nombre":"orq","alcance":"view"}`))
	r.Header.Set("Authorization", "Bearer "+g.Token)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusCreated {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	var res struct {
		Codigo    string
		Concedido ConcedidoDTO
	}
	_ = json.Unmarshal(w.Body.Bytes(), &res)
	cod, err := DecodificarCodigo(res.Codigo)
	if err != nil || cod.Host != "aqui" || cod.Alcance != AlcanceVer || cod.URL != "http://127.0.0.1:9811" {
		t.Fatalf("%+v %v", cod, err)
	}
	vin := map[string]string{"Authorization": "Bearer " + cod.Token, CabeceraOrigen: OrigenAgenteGeneral}
	w = pedirA(h, "GET", "/api/tableros/acme/tarjetas", vin)
	if m := cuerpo(t, w); m["clase"] != "vinculo" || m["origen"] != OrigenAgenteGeneral || m["fwd"] != "for=vinculo" {
		t.Fatalf("vínculo: %v", m)
	}
	for _, ruta := range []string{"/api/terminales/sh-1/ws", "/api/workspaces/acme/memoria", "/api/tableros/acme/tarjetas/X-1/archivos"} {
		if w := pedirA(h, "GET", ruta, vin); w.Code != http.StatusForbidden {
			t.Fatalf("alcance view en %s: %d", ruta, w.Code)
		}
	}
	if w := pedirA(h, "POST", "/api/tableros/acme/tarjetas", vin); w.Code != http.StatusForbidden {
		t.Fatalf("alcance view escribe: %d", w.Code)
	}
	// Un vínculo nunca gestiona el acceso, ni con control.
	if w := pedirA(h, "GET", "/api/acceso/concedidos", vin); w.Code != http.StatusForbidden {
		t.Fatalf("vínculo lista concedidos: %d", w.Code)
	}
	// Revocar corta el vínculo.
	if w := pedirA(h, "DELETE", "/api/acceso/concedidos/"+res.Concedido.ID, auth); w.Code != http.StatusOK {
		t.Fatalf("revocar: %d %s", w.Code, w.Body.String())
	}
	if w := pedirA(h, "GET", "/api/tableros/acme/tarjetas", vin); w.Code != http.StatusUnauthorized {
		t.Fatalf("revocado: %d", w.Code)
	}
}

func TestConcedidosGuardaHuellasNoTokens(t *testing.T) {
	ruta := filepath.Join(t.TempDir(), "acceso", "concedidos.json")
	c, _ := AbrirConcedidos(ruta)
	token, v, err := c.Crear("orq", AlcanceControl, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(ruta)
	if strings.Contains(string(b), token) || !strings.Contains(string(b), v.Huella) {
		t.Fatal("el archivo debe llevar la huella, no el token")
	}
	if st, _ := os.Stat(ruta); st.Mode().Perm() != 0o600 {
		t.Fatalf("permisos %v", st.Mode().Perm())
	}
	otra, _ := AbrirConcedidos(ruta)
	if _, ok := otra.Validar(token, time.Now()); !ok {
		t.Fatal("no valida tras recargar")
	}
	if _, _, err := c.Crear("Mal Nombre", AlcanceControl, time.Now()); err == nil {
		t.Fatal("nombre inválido aceptado")
	}
	if _, _, err := c.Crear("orq", "todo", time.Now()); err == nil {
		t.Fatal("alcance inválido aceptado")
	}
}

func TestCodigoDeVinculoRechazaURLsAjenas(t *testing.T) {
	for _, u := range []string{"http://192.168.1.4:9810", "https://127.0.0.1:9810", "http://127.0.0.1", "http://ejemplo.com:80", "http://u@127.0.0.1:9810"} {
		c := Codigo{Host: "x", URL: u, Token: strings.Repeat("a", 40), Alcance: AlcanceControl}.Codificar()
		if _, err := DecodificarCodigo(c); err == nil {
			t.Errorf("%s aceptada", u)
		}
	}
	if _, err := DecodificarCodigo("hola"); err == nil {
		t.Error("texto cualquiera aceptado")
	}
}

func TestVinculosDelOrquestador(t *testing.T) {
	ruta := filepath.Join(t.TempDir(), "acceso", "vinculos.json")
	v, _ := AbrirVinculos(ruta)
	x := Vinculo{Host: "empresa", URL: "http://127.0.0.1:9811", Token: strings.Repeat("k", 40), Alcance: AlcanceControl}
	if err := v.Guardar(x); err != nil {
		t.Fatal(err)
	}
	if st, _ := os.Stat(ruta); st.Mode().Perm() != 0o600 {
		t.Fatalf("permisos %v", st.Mode().Perm())
	}
	if v.TokenPara("127.0.0.1:9811") != x.Token || v.TokenPara("127.0.0.1:9812") != "" {
		t.Fatal("TokenPara")
	}
	x.Alcance = AlcanceVer
	if err := v.Guardar(x); err != nil || len(v.Listar()) != 1 || v.Listar()[0].Alcance != AlcanceVer {
		t.Fatalf("reemplazar: %v %+v", err, v.Listar())
	}
	if _, err := v.Quitar("empresa"); err != nil || len(v.Listar()) != 0 {
		t.Fatal("quitar")
	}
	if err := v.Guardar(Vinculo{Host: "x", URL: "http://10.0.0.2:9810", Token: "t", Alcance: AlcanceControl}); err == nil {
		t.Fatal("URL no loopback aceptada")
	}
}
