package correo

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
)

func TestVariables(t *testing.T) {
	v := Variables(41025)
	if len(v) != 2 || v["SMTP_HOST"] != "127.0.0.1" || v["SMTP_PORT"] != "41025" {
		t.Fatalf("variables: %v", v)
	}
}

func TestPermitidaSoloLoQueNoSaleDelEquipo(t *testing.T) {
	ok := []struct{ metodo, ruta string }{
		{"GET", "info"}, {"GET", "messages"}, {"GET", "search"}, {"GET", "tags"},
		{"GET", "message/latest"}, {"GET", "message/AbC123_-"},
		{"GET", "message/abc/headers"}, {"GET", "message/abc/raw"},
		{"GET", "message/abc/part/2"}, {"GET", "message/abc/part/2/thumb"}, {"GET", "message/abc/part/img.png"},
		{"DELETE", "messages"}, {"DELETE", "search"},
	}
	for _, c := range ok {
		if !Permitida(c.metodo, c.ruta) {
			t.Errorf("%s %s debía pasar", c.metodo, c.ruta)
		}
	}
	no := []struct{ metodo, ruta string }{
		// Lo que haría salir un correo del equipo o salir a la red.
		{"POST", "send"}, {"GET", "send"},
		{"POST", "message/abc/release"}, {"GET", "message/abc/release"},
		{"GET", "message/abc/link-check"}, {"GET", "message/abc/sa-check"}, {"GET", "message/abc/html-check"},
		{"GET", "chaos"}, {"PUT", "chaos"}, {"GET", "webui"}, {"GET", "swagger.json"},
		// Escrituras que no son el borrado de la bandeja.
		{"PUT", "messages"}, {"POST", "messages"}, {"PUT", "message/abc"}, {"DELETE", "message/abc"}, {"DELETE", "tags"},
		{"PATCH", "messages"}, {"HEAD", "messages"}, {"OPTIONS", "messages"},
		// Rutas torcidas.
		{"GET", ""}, {"GET", "/messages"}, {"GET", "messages/"}, {"GET", "../info"}, {"GET", "message/../send"},
		{"GET", "message/a/b"}, {"GET", "message/a%2fb"}, {"GET", "message/a b"}, {"GET", "message/"},
		{"GET", "message/abc/part/"}, {"GET", "message/abc/part/../raw"}, {"GET", "message/abc/part/1/thumb/x"},
		{"GET", "message/" + strings.Repeat("a", 65)}, {"GET", "info\n"}, {"GET", "messages?x=1"}, {"GET", "messages#x"},
	}
	for _, c := range no {
		if Permitida(c.metodo, c.ruta) {
			t.Errorf("%s %q no debía pasar", c.metodo, c.ruta)
		}
	}
}

type visto struct {
	metodo, ruta, query, tipo, cuerpo string
	cabeceras                         http.Header
}

// mailpitFalso es un servidor en loopback que registra lo que le llega.
func mailpitFalso(t *testing.T, h func(w http.ResponseWriter, r *http.Request)) (int, func() []visto) {
	t.Helper()
	var mu sync.Mutex
	var vistos []visto
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		vistos = append(vistos, visto{r.Method, r.URL.Path, r.URL.RawQuery, r.Header.Get("Content-Type"), string(b), r.Header.Clone()})
		mu.Unlock()
		h(w, r)
	}))
	t.Cleanup(srv.Close)
	_, p, _ := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))
	puerto, _ := strconv.Atoi(p)
	return puerto, func() []visto {
		mu.Lock()
		defer mu.Unlock()
		return append([]visto(nil), vistos...)
	}
}

func TestPedirPasaLoPermitidoYSoloLoPermitido(t *testing.T) {
	puerto, vistos := mailpitFalso(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, _ = io.WriteString(w, `{"messages":[{"ID":"abc","Subject":"hola"}]}`)
	})
	b := Bandeja{Puerto: puerto}
	r, err := b.Pedir(context.Background(), Peticion{
		Metodo: "GET", Ruta: "messages",
		Query: url.Values{"limit": {"5"}, "start": {"0"}, "token": {"secreto"}, "x": {"y"}},
	})
	if err != nil || r.Estado != 200 || !strings.Contains(string(r.Cuerpo), `"hola"`) || r.Descarga {
		t.Fatalf("respuesta: %+v err=%v", r, err)
	}
	if !strings.HasPrefix(r.Tipo, "application/json") {
		t.Fatalf("tipo: %q", r.Tipo)
	}
	vs := vistos()
	if len(vs) != 1 || vs[0].ruta != "/api/v1/messages" {
		t.Fatalf("lo que llegó: %+v", vs)
	}
	q, _ := url.ParseQuery(vs[0].query)
	if q.Get("limit") != "5" || q.Get("start") != "0" || q.Has("token") || q.Has("x") {
		t.Fatalf("solo pasan los parámetros conocidos: %q", vs[0].query)
	}

	// Una ruta fuera de la lista no llega a Mailpit.
	for _, p := range []Peticion{
		{Metodo: "POST", Ruta: "send", Cuerpo: []byte(`{}`)},
		{Metodo: "GET", Ruta: "message/abc/release"},
		{Metodo: "GET", Ruta: "message/abc/link-check"},
	} {
		if _, err := b.Pedir(context.Background(), p); !errors.Is(err, ErrNoPermitida) {
			t.Errorf("%s %s: %v", p.Metodo, p.Ruta, err)
		}
	}
	if n := len(vistos()); n != 1 {
		t.Fatalf("lo no permitido no debe tocar a Mailpit: %d peticiones", n)
	}
}

func TestPedirNoReenviaCabecerasDeQuienPide(t *testing.T) {
	puerto, vistos := mailpitFalso(t, func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, `{}`) })
	// El tipo del cuerpo es lo único que se pone, y solo con cuerpo.
	if _, err := (Bandeja{Puerto: puerto}).Pedir(context.Background(), Peticion{Metodo: "DELETE", Ruta: "messages", Cuerpo: []byte(`{"IDs":["a"]}`)}); err != nil {
		t.Fatal(err)
	}
	if _, err := (Bandeja{Puerto: puerto}).Pedir(context.Background(), Peticion{Metodo: "GET", Ruta: "info"}); err != nil {
		t.Fatal(err)
	}
	vs := vistos()
	if len(vs) != 2 || vs[0].metodo != "DELETE" || vs[0].cuerpo != `{"IDs":["a"]}` || vs[0].tipo != "application/json" {
		t.Fatalf("borrado: %+v", vs)
	}
	if vs[1].tipo != "" || vs[1].cuerpo != "" {
		t.Fatalf("un GET no lleva cuerpo: %+v", vs[1])
	}
	for _, v := range vs {
		for _, h := range []string{"Cookie", "Authorization", "Origin", "X-Forwarded-For"} {
			if v.cabeceras.Get(h) != "" {
				t.Errorf("no debe viajar %s", h)
			}
		}
	}
}

// Con la contraseña del atrapa-correos, el proxy se identifica con autenticación
// básica; la credencial es la del daemon, nunca la de quien pide.
func TestPedirSeIdentificaConLaCredencialDelDaemon(t *testing.T) {
	puerto, vistos := mailpitFalso(t, func(w http.ResponseWriter, r *http.Request) {
		if u, c, ok := r.BasicAuth(); !ok || u != "amnesia" || c != "clave:con:dos-puntos" {
			http.Error(w, "no autorizado", http.StatusUnauthorized)
			return
		}
		_, _ = io.WriteString(w, `{}`)
	})
	if err := (Bandeja{Puerto: puerto, Credencial: "amnesia:clave:con:dos-puntos"}).Lista(context.Background()); err != nil {
		t.Fatalf("con la credencial: %v", err)
	}
	if err := (Bandeja{Puerto: puerto}).Lista(context.Background()); err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("sin credencial Mailpit no responde: %v", err)
	}
	if err := (Bandeja{Puerto: puerto, Credencial: "amnesia:otra"}).Lista(context.Background()); err == nil {
		t.Fatal("con otra credencial tampoco")
	}
	if n := len(vistos()); n != 3 {
		t.Fatalf("peticiones: %d", n)
	}
}

func TestPedirMarcaComoDescargaElContenidoDelCorreo(t *testing.T) {
	puerto, _ := mailpitFalso(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, `<script>alert(1)</script>`)
	})
	b := Bandeja{Puerto: puerto}
	for ruta, quiero := range map[string]bool{
		"message/abc": false, "message/abc/headers": false, "messages": false,
		"message/abc/raw": true, "message/abc/part/1": true, "message/abc/part/1/thumb": true,
	} {
		r, err := b.Pedir(context.Background(), Peticion{Metodo: "GET", Ruta: ruta})
		if err != nil || r.Descarga != quiero {
			t.Errorf("%s: descarga=%v (quiero %v) err=%v", ruta, r.Descarga, quiero, err)
		}
	}
}

func TestPedirNoSigueRedirecciones(t *testing.T) {
	ajeno, vistosAjeno := mailpitFalso(t, func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, "secreto") })
	puerto, _ := mailpitFalso(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://127.0.0.1:"+strconv.Itoa(ajeno)+"/otra-cosa", http.StatusFound)
	})
	r, err := (Bandeja{Puerto: puerto}).Pedir(context.Background(), Peticion{Metodo: "GET", Ruta: "info"})
	if err != nil || r.Estado != http.StatusFound {
		t.Fatalf("la redirección se devuelve tal cual: %+v %v", r, err)
	}
	if n := len(vistosAjeno()); n != 0 {
		t.Fatalf("no se debe seguir a otro destino: %d peticiones", n)
	}
}

func TestPedirPasaLosErroresDeMailpit(t *testing.T) {
	puerto, _ := mailpitFalso(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/message/nada" {
			http.Error(w, "no existe", http.StatusNotFound)
			return
		}
		http.Error(w, "roto", http.StatusInternalServerError)
	})
	b := Bandeja{Puerto: puerto}
	if r, err := b.Pedir(context.Background(), Peticion{Metodo: "GET", Ruta: "message/nada"}); err != nil || r.Estado != 404 {
		t.Fatalf("404: %+v %v", r, err)
	}
	if r, err := b.Pedir(context.Background(), Peticion{Metodo: "GET", Ruta: "info"}); err != nil || r.Estado != 500 {
		t.Fatalf("500: %+v %v", r, err)
	}
	if err := b.Lista(context.Background()); !errors.Is(err, ErrBandeja) {
		t.Fatalf("Lista con 500: %v", err)
	}
}

func TestPedirAcotaRespuestaYCuerpo(t *testing.T) {
	puerto, _ := mailpitFalso(t, func(w http.ResponseWriter, r *http.Request) {
		b := make([]byte, 1<<20)
		for i := 0; i <= MaxRespuesta>>20; i++ {
			if _, err := w.Write(b); err != nil {
				return
			}
		}
	})
	b := Bandeja{Puerto: puerto}
	if _, err := b.Pedir(context.Background(), Peticion{Metodo: "GET", Ruta: "messages"}); !errors.Is(err, ErrBandeja) {
		t.Fatalf("una respuesta enorme se rechaza: %v", err)
	}
	if _, err := b.Pedir(context.Background(), Peticion{Metodo: "DELETE", Ruta: "messages", Cuerpo: make([]byte, MaxCuerpo+1)}); !errors.Is(err, ErrNoPermitida) {
		t.Fatalf("un cuerpo enorme se rechaza: %v", err)
	}
	if _, err := b.Pedir(context.Background(), Peticion{Metodo: "GET", Ruta: "search", Query: url.Values{"query": {strings.Repeat("a", maxValorConsulta+1)}}}); !errors.Is(err, ErrNoPermitida) {
		t.Fatalf("un parámetro enorme se rechaza: %v", err)
	}
}

func TestPedirSinMailpitEsErrBandeja(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	puerto := l.Addr().(*net.TCPAddr).Port
	l.Close() // nadie escucha ya
	_, err = (Bandeja{Puerto: puerto}).Pedir(context.Background(), Peticion{Metodo: "GET", Ruta: "info"})
	if !errors.Is(err, ErrBandeja) {
		t.Fatalf("sin servidor: %v", err)
	}
	if _, err := (Bandeja{}).Pedir(context.Background(), Peticion{Metodo: "GET", Ruta: "info"}); !errors.Is(err, ErrBandeja) {
		t.Fatalf("sin puerto: %v", err)
	}
}

func TestPedirRespetaElContexto(t *testing.T) {
	puerto, _ := mailpitFalso(t, func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := (Bandeja{Puerto: puerto}).Pedir(ctx, Peticion{Metodo: "GET", Ruta: "info"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("contexto cancelado: %v", err)
	}
}
