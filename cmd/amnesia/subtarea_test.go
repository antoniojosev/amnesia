package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/hub"
	"github.com/antoniojosev/amnesia/internal/transport/httpapi"
)

// `amnesia subtarea crear` y `ls` de punta a punta contra la API de verdad: la hija
// nace con su madre (con la spec que se da por stdin o fichero), la madre lo anota y
// la lista muestra las hijas y los archivos que dos de ellas tocan.
func TestCLISubtareaCrearYListar(t *testing.T) {
	ctx := context.Background()
	st := hub.NewMemStore()
	h, err := hub.Abrir(ctx, st)
	if err != nil {
		t.Fatal(err)
	}
	svc := app.NuevoServicio(h)
	yo := domain.Autor{Tipo: domain.AutorPersona, ID: "ana"}
	if _, err := svc.NuevoTablero(ctx, "acme", "ACME", "Acme", []string{"ana"}, yo); err != nil {
		t.Fatal(err)
	}
	madre, _ := svc.CrearTarjeta(ctx, "acme", yo, app.NuevaTarjeta{Titulo: "Checkout"})

	mux := http.NewServeMux()
	httpapi.Registrar(mux, httpapi.Dependencias{
		Servicio: svc, Hub: h, Persona: "ana",
		Tableros: func() []string { ids, _ := st.Tableros(ctx); return ids },
		Hijas: func(tablero, padre string) ([]app.Hija, error) {
			tab, _ := svc.Tablero(tablero)
			ts, _ := svc.Tarjetas(tablero)
			return app.ArmarHijas(tab, ts, padre, nil), nil
		},
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, "config.yaml"), []byte("host: h\nlisten: "+strings.TrimPrefix(srv.URL, "http://")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	spec := filepath.Join(t.TempDir(), "spec.md")
	if err := os.WriteFile(spec, []byte("Qué\nel carrito\n\nHecho cuando\n- [ ] suma"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := correr(t, home, "subtask", "new", "acme", madre.ID, "Carrito", "--spec-file", spec)
	if err != nil || !strings.Contains(out, "ACME-002 creada como subtarea de ACME-001") {
		t.Fatalf("crear: %v\n%s", err, out)
	}
	hija, _ := svc.Tarjeta("acme", "ACME-002")
	if hija.Padre != madre.ID || len(hija.Spec) != 1 || len(hija.Spec[0].HechoCuando) != 1 {
		t.Fatalf("hija: %+v", hija)
	}
	if m, _ := svc.Tarjeta("acme", madre.ID); len(m.Bitacora) != 1 {
		t.Fatalf("la madre anota la subtarea: %+v", m.Bitacora)
	}
	if out, err := correr(t, home, "subtask", "new", "acme", "ACME-099", "Huérfana"); err == nil {
		t.Fatalf("una madre que no existe debe fallar: %s", out)
	}

	out, err = correr(t, home, "subtask", "ls", "acme", madre.ID)
	if err != nil || !strings.Contains(out, "ACME-002") || !strings.Contains(out, "Carrito") {
		t.Fatalf("ls: %v\n%s", err, out)
	}
	if out, _ := correr(t, home, "subtask", "ls", "acme", "ACME-002"); !strings.Contains(out, "Sin subtareas") {
		t.Fatalf("una hija sin hijas: %s", out)
	}
	if out, _ := correr(t, home, "card", "show", "acme", "ACME-002"); !strings.Contains(out, "subtarea de: ACME-001") {
		t.Fatalf("card show indica la madre: %s", out)
	}
}
