package pmcliente

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/antoniojosev/pm/client"
)

func TestNuevoHablaConUnDaemonCompatible(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/version" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"version":"0.2.0","api":1}`))
	}))
	defer srv.Close()

	v, err := Nuevo(srv.URL + "/").Version(context.Background())
	if err != nil {
		t.Fatalf("Version: %v", err)
	}
	if v.API != client.APIVersion || v.Version != "0.2.0" {
		t.Fatalf("respuesta inesperada: %+v", v)
	}
}

func TestNuevoRechazaUnDaemonDeOtraGeneracion(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"version":"9.0.0","api":2}`))
	}))
	defer srv.Close()

	_, err := Nuevo(srv.URL).Leases.List(context.Background(), "")
	if !errors.Is(err, client.ErrIncompatible) {
		t.Fatalf("se esperaba ErrIncompatible, llegó %v", err)
	}
}

func TestNuevoSinDaemonDevuelveError(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close() // puerto cerrado: pm apagado

	if _, err := Nuevo(url).Version(context.Background()); err == nil {
		t.Fatal("con pm apagado se esperaba un error, no nil")
	}
}
