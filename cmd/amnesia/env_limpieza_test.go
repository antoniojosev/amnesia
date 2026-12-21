package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/entorno/limpieza"
)

func montarDaemonLimpieza(t *testing.T) (rutas *[]string, home string) {
	t.Helper()
	var vistas []string
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/entornos/huerfanos", func(w http.ResponseWriter, r *http.Request) {
		vistas = append(vistas, r.Method+" "+r.URL.Path)
		_ = json.NewEncoder(w).Encode(app.ListaHuerfanos{
			Huerfanos: []limpieza.Huerfano{
				{ID: "aaaa", Tipo: "arena", Workspace: "nimbo", Nombre: "vitrina-arena-1", Ruta: "/x/vitrina-arena-1", Origen: "ajeno"},
				{ID: "bbbb", Tipo: "estado", Workspace: "nimbo", Nombre: "nub-9", Origen: "amnesia", Borrable: true},
			},
			Avisos: []string{"No se revisaron los proyectos de Docker Compose: sin Docker."},
		})
	})
	mux.HandleFunc("DELETE /api/entornos/huerfanos/{id}", func(w http.ResponseWriter, r *http.Request) {
		vistas = append(vistas, r.Method+" "+r.URL.Path)
		if r.PathValue("id") == "aaaa" {
			w.WriteHeader(http.StatusConflict)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "amnesia no borra lo que no creó: vitrina-arena-1"})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"borrado": limpieza.Huerfano{ID: "bbbb", Tipo: "estado", Nombre: "nub-9"}})
	})
	mux.HandleFunc("POST /api/entornos/limpieza", func(w http.ResponseWriter, r *http.Request) {
		vistas = append(vistas, r.Method+" "+r.URL.Path)
		_ = json.NewEncoder(w).Encode(app.ResultadoBarrido{Revisadas: 3, Acciones: []app.AccionBarrido{
			{Workspace: "nimbo", Tarjeta: "NUB-1", Accion: domain.LimpiezaApagar, Estado: domain.EntornoApagado},
			{Workspace: "nimbo", Tarjeta: "NUB-2", Accion: domain.LimpiezaDestruir, Error: "Docker no responde"},
		}})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	home = t.TempDir()
	cfg := "host: h\nlisten: " + strings.TrimPrefix(srv.URL, "http://") + "\n"
	if err := os.WriteFile(filepath.Join(home, "config.yaml"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	return &vistas, home
}

func TestEnvHuerfanos(t *testing.T) {
	rutas, home := montarDaemonLimpieza(t)
	out, err := correr(t, home, "env", "huerfanos")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, quiero := range []string{"aaaa", "vitrina-arena-1", "[solo registro]", "/x/vitrina-arena-1", "bbbb", "nub-9", "[borrable]", "aviso: No se revisaron los proyectos de Docker Compose"} {
		if !strings.Contains(out, quiero) {
			t.Errorf("la salida no dice %q:\n%s", quiero, out)
		}
	}
	out, err = correr(t, home, "env", "orphans", "--json")
	var l app.ListaHuerfanos
	if err != nil || json.Unmarshal([]byte(out), &l) != nil || len(l.Huerfanos) != 2 {
		t.Fatalf("--json: %v\n%s", err, out)
	}
	if (*rutas)[0] != "GET /api/entornos/huerfanos" {
		t.Errorf("rutas: %v", *rutas)
	}
}

func TestEnvHuerfanosBorrar(t *testing.T) {
	rutas, home := montarDaemonLimpieza(t)
	out, err := correr(t, home, "env", "huerfanos", "borrar", "bbbb")
	if err != nil || !strings.Contains(out, "Borrado estado nub-9") {
		t.Fatalf("%v\n%s", err, out)
	}
	if got := (*rutas)[len(*rutas)-1]; got != "DELETE /api/entornos/huerfanos/bbbb" {
		t.Errorf("ruta: %s", got)
	}
	// Lo que amnesia no creó: el error del daemon llega tal cual.
	if _, err := correr(t, home, "env", "huerfanos", "borrar", "aaaa"); err == nil || !strings.Contains(err.Error(), "no borra lo que no creó") {
		t.Errorf("borrar una arena: %v", err)
	}
	if _, err := correr(t, home, "env", "huerfanos", "borrar"); err == nil {
		t.Error("falta el id")
	}
}

func TestEnvLimpiar(t *testing.T) {
	_, home := montarDaemonLimpieza(t)
	out, err := correr(t, home, "env", "limpiar")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, quiero := range []string{"Revisadas 3", "NUB-1 (nimbo): apagar -> apagado", "NUB-2 (nimbo): destruir: error: Docker no responde"} {
		if !strings.Contains(out, quiero) {
			t.Errorf("la salida no dice %q:\n%s", quiero, out)
		}
	}
}
