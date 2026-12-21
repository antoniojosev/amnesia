package app

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// Un fragmento («#f») no viaja al servidor: se rechaza en vez de colarse dentro
// de la query («/x?a=1#f» llegaba como una query «a=1#f»).
func TestRutaDeAppRechazaElFragmento(t *testing.T) {
	for _, r := range []string{"/x#f", "/x?a=1#f", "/#"} {
		if _, err := rutaDeApp(r); !errors.Is(err, ErrSolicitudEntorno) || !strings.Contains(err.Error(), "#") {
			t.Errorf("%q debía rechazarse por el fragmento: %v", r, err)
		}
	}
	for r, quiero := range map[string]string{"/x?a=1": "/x?a=1", " /api/items ": "/api/items", "/a%23b": "/a%23b"} {
		if got, err := rutaDeApp(r); err != nil || got != quiero {
			t.Errorf("%q: %q %v, quería %q", r, got, err, quiero)
		}
	}
}

func destinoDe(srv *httptest.Server) destinoPeticion {
	return destinoPeticion{Base: srv.URL, Host: "x.localhost"}
}

// Si el plazo se agota leyendo el cuerpo, lo que llegó se devuelve marcado como
// cortado: un cuerpo parcial no puede pasar por completo.
func TestPedirAMarcaTruncadoSiSeAgotaElPlazoLeyendoElCuerpo(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("primera mitad"))
		w.(http.Flusher).Flush()
		<-r.Context().Done() // el resto no llega nunca
	}))
	defer srv.Close()
	ctx, cancelar := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancelar()
	r, err := pedirA(ctx, destinoDe(srv), http.MethodGet, "/lento", SolicitudEntorno{})
	if err != nil {
		t.Fatal(err)
	}
	if r.Estado != 200 || r.Cuerpo != "primera mitad" || !r.Truncado {
		t.Fatalf("un cuerpo a medias debía venir con Truncado: %+v", r)
	}
}

// Una respuesta completa no se marca.
func TestPedirANoMarcaTruncadoUnaRespuestaCompleta(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok")) }))
	defer srv.Close()
	r, err := pedirA(context.Background(), destinoDe(srv), http.MethodGet, "/", SolicitudEntorno{})
	if err != nil || r.Truncado || r.Cuerpo != "ok" {
		t.Fatalf("%+v %v", r, err)
	}
}
