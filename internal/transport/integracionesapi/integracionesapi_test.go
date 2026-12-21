package integracionesapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"

	"github.com/antoniojosev/amnesia/internal/integraciones"
	"github.com/antoniojosev/pm/client"
)

func servicio(pmVivo bool, daemon integraciones.Config) *integraciones.Servicio {
	return &integraciones.Servicio{
		Daemon: daemon,
		Workspace: func(n string) (integraciones.Config, bool) {
			if n == "nimbo" {
				return integraciones.Config{
					Procesos: "pm",
					Secretos: integraciones.Secretos{Cargar: integraciones.Origen{Comando: integraciones.Comando{"doppler", "--token", "SUPERSECRETO"}}},
				}, true
			}
			return integraciones.Config{}, false
		},
		Detector: &integraciones.Detector{
			Getenv: func(string) string { return "" },
			Buscar: func(n string) (string, error) {
				if n == "kip" {
					return "/usr/bin/kip", nil
				}
				return "", exec.ErrNotFound
			},
			PM: func(context.Context, string) (client.VersionInfo, error) {
				if !pmVivo {
					return client.VersionInfo{}, errors.New("connection refused")
				}
				return client.VersionInfo{Version: "0.2.0", API: client.APIVersion}, nil
			},
			Docker:  func(context.Context) (string, error) { return "", errors.New("docker no está disponible") },
			Systemd: func(context.Context) integraciones.Estado { return integraciones.Estado{Motivo: "sin systemd"} },
		},
	}
}

func pedir(t *testing.T, s *integraciones.Servicio, ruta string) (int, string) {
	t.Helper()
	mux := http.NewServeMux()
	Registrar(mux, s)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", ruta, nil))
	return rec.Code, rec.Body.String()
}

func TestGetIntegracionesConPMApagado(t *testing.T) {
	codigo, cuerpo := pedir(t, servicio(false, integraciones.Config{}), "/api/integraciones")
	if codigo != 200 {
		t.Fatalf("con pm apagado la API responde 200, fue %d: %s", codigo, cuerpo)
	}
	var r struct {
		Plataforma    string `json:"plataforma"`
		Integraciones map[string]struct {
			Disponible bool   `json:"disponible"`
			Motivo     string `json:"motivo"`
		} `json:"integraciones"`
		Procesos struct{ Pedido, Efectivo string } `json:"procesos"`
	}
	if err := json.Unmarshal([]byte(cuerpo), &r); err != nil {
		t.Fatalf("%v: %s", err, cuerpo)
	}
	for _, n := range []string{"pm", "docker", "trapline", "kip", "caddy", "systemd"} {
		if _, ok := r.Integraciones[n]; !ok {
			t.Errorf("falta la integración %q en %s", n, cuerpo)
		}
	}
	if pm := r.Integraciones["pm"]; pm.Disponible || pm.Motivo == "" {
		t.Errorf("pm debe constar apagado con motivo: %+v", pm)
	}
	if !r.Integraciones["kip"].Disponible || r.Integraciones["trapline"].Disponible {
		t.Errorf("kip sí, trapline no: %+v", r.Integraciones)
	}
	if r.Procesos.Pedido != "auto" || r.Procesos.Efectivo != "propio" || r.Plataforma == "" {
		t.Errorf("%+v", r)
	}
}

func TestGetIntegracionesConPMVivo(t *testing.T) {
	_, cuerpo := pedir(t, servicio(true, integraciones.Config{}), "/api/integraciones?refrescar=1")
	var r struct {
		Integraciones struct {
			PM struct {
				Disponible bool   `json:"disponible"`
				Version    string `json:"version"`
			} `json:"pm"`
		} `json:"integraciones"`
		Procesos struct{ Efectivo string } `json:"procesos"`
	}
	if err := json.Unmarshal([]byte(cuerpo), &r); err != nil {
		t.Fatal(err)
	}
	if !r.Integraciones.PM.Disponible || r.Integraciones.PM.Version != "0.2.0" || r.Procesos.Efectivo != "pm" {
		t.Fatalf("%s", cuerpo)
	}
}

func TestConfigPorWorkspaceYSinFiltrarElComando(t *testing.T) {
	codigo, cuerpo := pedir(t, servicio(false, integraciones.Config{Procesos: "propio"}), "/api/integraciones?workspace=nimbo")
	if codigo != 200 {
		t.Fatalf("%d %s", codigo, cuerpo)
	}
	if strings.Contains(cuerpo, "SUPERSECRETO") || strings.Contains(cuerpo, "--token") {
		t.Fatalf("la API filtra el comando configurado: %s", cuerpo)
	}
	var r struct {
		Workspace string `json:"workspace"`
		Config    struct {
			Procesos string `json:"procesos"`
			Secretos map[string]struct {
				Tipo, Programa string
			} `json:"secretos"`
		} `json:"config"`
		Procesos struct{ Pedido, Efectivo, Motivo string } `json:"procesos"`
	}
	if err := json.Unmarshal([]byte(cuerpo), &r); err != nil {
		t.Fatal(err)
	}
	if r.Workspace != "nimbo" || r.Config.Procesos != "pm" || r.Config.Secretos["cargar"].Programa != "doppler" || r.Config.Secretos["cargar"].Tipo != "comando" {
		t.Fatalf("%s", cuerpo)
	}
	// el workspace pidió pm, pm está apagado: cae a lo propio y lo dice
	if r.Procesos.Efectivo != "propio" || r.Procesos.Motivo == "" {
		t.Fatalf("%+v", r.Procesos)
	}
}

func TestWorkspaceDesconocido404(t *testing.T) {
	codigo, cuerpo := pedir(t, servicio(false, integraciones.Config{}), "/api/integraciones?workspace=nada")
	if codigo != 404 || !strings.HasPrefix(cuerpo, `{"error":`) {
		t.Fatalf("%d %s", codigo, cuerpo)
	}
}

func TestSoloGET(t *testing.T) {
	mux := http.NewServeMux()
	Registrar(mux, servicio(false, integraciones.Config{}))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("POST", "/api/integraciones", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST = %d", rec.Code)
	}
}
