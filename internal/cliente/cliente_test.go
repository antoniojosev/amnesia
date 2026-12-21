package cliente

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/hub"
	"github.com/antoniojosev/amnesia/internal/transport/httpapi"
)

func TestDaemonApagado(t *testing.T) {
	s := httptest.NewServer(http.NewServeMux())
	dir := strings.TrimPrefix(s.URL, "http://")
	s.Close()
	_, err := Nuevo(dir, "").Tableros(context.Background())
	var ap *ErrDaemonApagado
	if !errors.As(err, &ap) || !strings.Contains(err.Error(), "amnesia serve") {
		t.Fatalf("error inesperado: %v", err)
	}
}

func TestFlujoYFormato(t *testing.T) {
	st := hub.NewMemStore()
	h, _ := hub.Abrir(context.Background(), st)
	mux := http.NewServeMux()
	httpapi.Registrar(mux, httpapi.Dependencias{Servicio: app.NuevoServicio(h), Hub: h,
		Tableros: func() []string { ids, _ := st.Tableros(context.Background()); return ids }})
	s := httptest.NewServer(mux)
	defer s.Close()
	ctx := context.Background()
	c := Nuevo(strings.TrimPrefix(s.URL, "http://"), "persona:olga")

	// Sin persona por defecto y con autor en la cabecera.
	if _, err := c.NuevoTablero(ctx, httpapi.NuevoTableroReq{ID: "per", Prefijo: "PER", Personas: []string{"olga"}}); err != nil {
		t.Fatal(err)
	}
	_, err := c.NuevoTablero(ctx, httpapi.NuevoTableroReq{ID: "per", Prefijo: "PER", Personas: []string{"olga"}})
	var api *ErrAPI
	if !errors.As(err, &api) || api.Estado != 409 {
		t.Fatalf("esperaba 409: %v", err)
	}
	if _, err := c.NuevaTarjeta(ctx, "per", httpapi.NuevaTarjetaReq{Titulo: "T", Spec: "Qué\n\nHecho cuando\n- [ ] a"}); err != nil {
		t.Fatal(err)
	}
	r, err := c.Accion(ctx, "per", "PER-001", "spec", httpapi.SpecReq{Texto: "Qué más\n\nHecho cuando\n- [ ] a\n- [ ] b"})
	if err != nil || !strings.HasPrefix(ResumenSpec(r), "spec v2: +") {
		t.Fatalf("%v %q", err, ResumenSpec(r))
	}
	tj, _ := c.Tarjeta(ctx, "per", "PER-001")
	var b bytes.Buffer
	ImprimirTarjeta(&b, tj)
	for _, quiero := range []string{"Spec vigente (v2)", "[ ] b", "== Versiones ==", "v1", "v2"} {
		if !strings.Contains(b.String(), quiero) {
			t.Errorf("falta %q en:\n%s", quiero, b.String())
		}
	}
	ts, _ := c.Tarjetas(ctx, "per")
	b.Reset()
	ImprimirTarjetas(&b, ts)
	if !strings.Contains(b.String(), "PER-001") || !strings.Contains(b.String(), "v2") {
		t.Errorf("tabla: %s", b.String())
	}
}
