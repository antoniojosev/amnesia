package app

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/entorno/comparar"
)

// visto es lo que un servidor de la prueba recibió de la petición.
type visto struct {
	metodo, ruta, host, auth, tipo, cuerpo string
}

// servidor es un entorno de mentira: una app httptest que responde lo que se le
// diga y apunta lo que recibió.
type servidor struct {
	*httptest.Server
	mu     sync.Mutex
	vistos []visto
}

func nuevoServidor(t *testing.T, h http.HandlerFunc) *servidor {
	t.Helper()
	s := &servidor{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		s.mu.Lock()
		s.vistos = append(s.vistos, visto{r.Method, r.URL.RequestURI(), r.Host, r.Header.Get("Authorization"), r.Header.Get("Content-Type"), string(b)})
		s.mu.Unlock()
		h(w, r)
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *servidor) destino(host string) destinoPeticion {
	return destinoPeticion{Base: s.URL, Host: host}
}

func respuestaJSON(cuerpo string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, cuerpo)
	}
}

// Dos servidores, la misma petición a cada uno y el diff de lo que respondieron.
func TestCompararDestinosDosServidoresJSON(t *testing.T) {
	main := nuevoServidor(t, respuestaJSON(`{"total":2,"items":[{"id":1,"nombre":"taza"}],"version":"1"}`))
	rama := nuevoServidor(t, respuestaJSON(`{"total":3,"items":[{"id":1,"nombre":"taza"},{"id":2,"nombre":"vaso"}],"version":"2","nuevo":true}`))

	sol := SolicitudEntorno{
		Metodo: "post", Ruta: "/api/items?orden=id", Cuerpo: `{"filtro":"x"}`,
		Cabeceras: map[string]string{"Authorization": "Bearer t0k3n", "Content-Type": "application/json"},
	}
	c, err := compararDestinos(context.Background(), main.destino("nub-144-base.localhost:9810"), rama.destino("nub-144.localhost:9810"), sol, comparar.Opciones{})
	if err != nil {
		t.Fatal(err)
	}

	// La misma petición llegó a los dos, cada uno con el Host de su entorno.
	if len(main.vistos) != 1 || len(rama.vistos) != 1 {
		t.Fatalf("cada servidor recibe una petición: %d y %d", len(main.vistos), len(rama.vistos))
	}
	b, r := main.vistos[0], rama.vistos[0]
	if b.metodo != "POST" || b.ruta != "/api/items?orden=id" || b.cuerpo != `{"filtro":"x"}` || b.auth != "Bearer t0k3n" || b.tipo != "application/json" {
		t.Fatalf("la base recibió otra cosa: %+v", b)
	}
	if b.host != "nub-144-base.localhost:9810" || r.host != "nub-144.localhost:9810" {
		t.Fatalf("hosts: base %q, rama %q", b.host, r.host)
	}
	b.host, r.host = "", ""
	if b != r {
		t.Fatalf("no es la misma petición:\nbase %+v\nrama %+v", b, r)
	}

	if c.Metodo != "POST" || c.Ruta != "/api/items?orden=id" {
		t.Fatalf("petición normalizada: %s %s", c.Metodo, c.Ruta)
	}
	if c.Igual || c.Formato != comparar.FormatoJSON || !c.EstadoIgual {
		t.Fatalf("%+v", c.Resultado)
	}
	quiere := map[string]string{"$.total": comparar.DifCambiado, "$.items[1]": comparar.DifSoloRama, "$.version": comparar.DifCambiado, "$.nuevo": comparar.DifSoloRama}
	if len(c.Diferencias) != len(quiere) {
		t.Fatalf("diferencias: %+v", c.Diferencias)
	}
	for _, d := range c.Diferencias {
		if quiere[d.Ruta] != d.Tipo {
			t.Errorf("diferencia inesperada: %+v", d)
		}
	}
	if c.RespuestaBase.Estado != 200 || c.RespuestaRama.Estado != 200 || c.RespuestaBase.CuerpoTam == 0 {
		t.Fatalf("resúmenes: %+v %+v", c.RespuestaBase, c.RespuestaRama)
	}
}

func TestCompararDestinosHTML(t *testing.T) {
	pagina := func(items ...string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			io.WriteString(w, "<html><body><h1>Tienda</h1><ul><li>"+strings.Join(items, "</li><li>")+"</li></ul></body></html>")
		}
	}
	main := nuevoServidor(t, pagina("taza", "plato"))
	rama := nuevoServidor(t, pagina("taza", "vaso"))
	c, err := compararDestinos(context.Background(), main.destino("a.localhost"), rama.destino("b.localhost"), SolicitudEntorno{Ruta: "/"}, comparar.Opciones{})
	if err != nil {
		t.Fatal(err)
	}
	if c.Igual || c.Formato != comparar.FormatoHTML || len(c.Trozos) != 1 {
		t.Fatalf("%+v", c.Resultado)
	}
	var quitada, anadida bool
	for _, l := range c.Trozos[0].Lineas {
		quitada = quitada || (l.Op == "-" && l.Texto == "<li>plato</li>")
		anadida = anadida || (l.Op == "+" && l.Texto == "<li>vaso</li>")
	}
	if !quitada || !anadida {
		t.Fatalf("debía mostrar plato → vaso: %+v", c.Trozos[0])
	}
}

func TestCompararDestinosIguales(t *testing.T) {
	h := respuestaJSON(`{"ok":true}`)
	c, err := compararDestinos(context.Background(), nuevoServidor(t, h).destino("a.localhost"), nuevoServidor(t, h).destino("b.localhost"), SolicitudEntorno{Ruta: "/salud"}, comparar.Opciones{})
	if err != nil || !c.Igual {
		t.Fatalf("%v %+v", err, c.Resultado)
	}
}

func TestCompararDestinosEstadoDistinto(t *testing.T) {
	main := nuevoServidor(t, respuestaJSON(`{"ok":true}`))
	rama := nuevoServidor(t, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"error":"boom"}`, http.StatusInternalServerError)
	})
	c, err := compararDestinos(context.Background(), main.destino("a.localhost"), rama.destino("b.localhost"), SolicitudEntorno{Ruta: "/x"}, comparar.Opciones{})
	if err != nil {
		t.Fatal(err)
	}
	if c.Igual || c.EstadoBase != 200 || c.EstadoRama != 500 || !strings.Contains(c.Resumen, "estado 200 en la base, 500 en la rama") {
		t.Fatalf("%+v", c.Resultado)
	}
}

// Una redirección no se sigue: es lo que respondió cada app, y la diferencia en
// Location se ve.
func TestCompararDestinosNoSigueRedirecciones(t *testing.T) {
	redir := func(a string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, a, http.StatusFound) }
	}
	c, err := compararDestinos(context.Background(), nuevoServidor(t, redir("/login")).destino("a.localhost"), nuevoServidor(t, redir("/entrar")).destino("b.localhost"), SolicitudEntorno{Ruta: "/privado"}, comparar.Opciones{})
	if err != nil {
		t.Fatal(err)
	}
	if c.EstadoBase != 302 || c.EstadoRama != 302 || len(c.Cabeceras) != 1 || c.Cabeceras[0].Nombre != "Location" || c.Cabeceras[0].Rama != "/entrar" {
		t.Fatalf("%+v", c.Resultado)
	}
}

func TestCompararDestinosIgnorarClaves(t *testing.T) {
	main := nuevoServidor(t, respuestaJSON(`{"id":1,"creado":"ayer"}`))
	rama := nuevoServidor(t, respuestaJSON(`{"id":1,"creado":"hoy"}`))
	c, err := compararDestinos(context.Background(), main.destino("a.localhost"), rama.destino("b.localhost"), SolicitudEntorno{Ruta: "/x"}, comparar.Opciones{Ignorar: []string{"creado"}})
	if err != nil || !c.Igual {
		t.Fatalf("%v %+v", err, c.Resultado)
	}
}

func TestCompararDestinosUnLadoNoResponde(t *testing.T) {
	vivo := nuevoServidor(t, respuestaJSON(`{}`))
	muerto := nuevoServidor(t, respuestaJSON(`{}`))
	muerto.Close()

	_, err := compararDestinos(context.Background(), muerto.destino("a.localhost"), vivo.destino("b.localhost"), SolicitudEntorno{Ruta: "/x"}, comparar.Opciones{})
	if err == nil || !strings.Contains(err.Error(), "la base no respondió") || !strings.Contains(err.Error(), "HTTP 200") {
		t.Fatalf("la base: %v", err)
	}
	_, err = compararDestinos(context.Background(), vivo.destino("a.localhost"), muerto.destino("b.localhost"), SolicitudEntorno{Ruta: "/x"}, comparar.Opciones{})
	if err == nil || !strings.Contains(err.Error(), "la rama no respondió") {
		t.Fatalf("la rama: %v", err)
	}
	_, err = compararDestinos(context.Background(), muerto.destino("a.localhost"), muerto.destino("b.localhost"), SolicitudEntorno{Ruta: "/x"}, comparar.Opciones{})
	if err == nil || !strings.Contains(err.Error(), "ninguno de los dos") {
		t.Fatalf("los dos: %v", err)
	}
	// El error no cita la ruta pedida (puede llevar parámetros sensibles).
	_, err = compararDestinos(context.Background(), muerto.destino("a.localhost"), vivo.destino("b.localhost"), SolicitudEntorno{Ruta: "/x?token=secreto"}, comparar.Opciones{})
	if err == nil || strings.Contains(err.Error(), "secreto") {
		t.Fatalf("el error no debe citar la consulta: %v", err)
	}
}

func TestCompararDestinosValidaLaPeticion(t *testing.T) {
	s := nuevoServidor(t, respuestaJSON(`{}`))
	casos := []SolicitudEntorno{
		{Ruta: "http://otro-host/x"},
		{Ruta: "x"},
		{Ruta: "/x", Metodo: "TRACE"},
		{Ruta: "/x", Cabeceras: map[string]string{"Host": "otro"}},
		{Ruta: "/x", Cabeceras: map[string]string{"X-A": "a\r\nX-B: b"}},
		{Ruta: "/x", Cuerpo: strings.Repeat("a", MaxCuerpoSolicitud+1)},
	}
	for _, c := range casos {
		if _, err := compararDestinos(context.Background(), s.destino("a.localhost"), s.destino("b.localhost"), c, comparar.Opciones{}); !errors.Is(err, ErrSolicitudEntorno) {
			t.Errorf("%+v: %v", c, err)
		}
	}
	if len(s.vistos) != 0 {
		t.Fatalf("una petición inválida no llega a ningún servidor: %d", len(s.vistos))
	}
}

func TestEnMarchaParaPedir(t *testing.T) {
	for _, e := range []string{domain.EntornoListo, domain.EntornoArrancando, domain.EntornoObservado} {
		if !enMarchaParaPedir(e) {
			t.Errorf("%q admite peticiones", e)
		}
	}
	for _, e := range []string{"", domain.EntornoVacio, domain.EntornoApagado, domain.EntornoCaido, domain.EntornoNoDisponible} {
		if enMarchaParaPedir(e) {
			t.Errorf("%q no admite peticiones", e)
		}
	}
}

func TestClaveDeLaBaseNoChocaConLaDeLaTarjeta(t *testing.T) {
	if claveBase("per", "PER-001") == claveEntorno("per", "PER-001") || !strings.HasPrefix(claveBase("per", "PER-001"), claveEntorno("per", "PER-001")) {
		t.Fatalf("clave de la base: %q", claveBase("per", "PER-001"))
	}
	pl := plan{tj: domain.Tarjeta{ID: "PER-001"}}
	if pl.clave("per") != claveEntorno("per", "PER-001") || pl.etiquetaTarjeta() != "PER-001" {
		t.Fatalf("el plan de la tarjeta: %q %q", pl.clave("per"), pl.etiquetaTarjeta())
	}
	pl.base = true
	if pl.clave("per") != claveBase("per", "PER-001") || pl.etiquetaTarjeta() != "PER-001"+SufijoBase {
		t.Fatalf("el plan de la base: %q %q", pl.clave("per"), pl.etiquetaTarjeta())
	}
}
