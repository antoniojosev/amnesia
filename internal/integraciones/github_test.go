package integraciones

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/adapters/gh"
)

func TestGitHubPorWorkspaceConCache(t *testing.T) {
	var n atomic.Int32
	dirs := []string{}
	s := &Servicio{
		Detector: detectorSinNada(""),
		SesionGitHub: func(_ context.Context, dir string) (gh.Sesion, error) {
			n.Add(1)
			dirs = append(dirs, dir)
			if dir == "/home/ana/.config/gh-nimbo" {
				return gh.Sesion{Instalado: true, Cuentas: []gh.Cuenta{{Host: "github.com", Login: "olgar", Activa: true, Valida: true}}}, nil
			}
			return gh.Sesion{Instalado: true}, nil
		},
		GhConfigDir: func(ws string) string {
			if ws == "nimbo" {
				return "/home/ana/.config/gh-nimbo"
			}
			return ""
		},
		Workspace: func(string) (Config, bool) { return Config{}, true },
	}
	r, err := s.Respuesta(context.Background(), "nimbo", false)
	if err != nil {
		t.Fatal(err)
	}
	if r.GitHub == nil || r.GitHub.ConfigDir != "/home/ana/.config/gh-nimbo" || !r.GitHub.ConSesion() || len(r.GitHub.Pierde) == 0 {
		t.Fatalf("GitHub del workspace = %+v", r.GitHub)
	}
	if r.Integraciones.GitHub == nil || !r.Integraciones.GitHub.Disponible {
		t.Errorf("la fila de GitHub debe salir disponible: %+v", r.Integraciones.GitHub)
	}
	// El daemon (sin workspace) usa la configuración por defecto, que aquí no tiene sesión.
	r, _ = s.Respuesta(context.Background(), "", false)
	if r.GitHub.ConfigDir != "" || r.GitHub.ConSesion() || r.GitHub.Cuentas == nil {
		t.Errorf("GitHub del daemon = %+v", r.GitHub)
	}
	if f := r.Integraciones.GitHub; f.Disponible || !strings.Contains(f.Motivo, "gh auth login") {
		t.Errorf("sin sesión, la fila debe decir qué hacer: %+v", f)
	}
	// Vigente: no se vuelve a preguntar a gh.
	s.Respuesta(context.Background(), "nimbo", false)
	if n.Load() != 2 {
		t.Errorf("consultas a gh = %d (%v), se esperaban 2", n.Load(), dirs)
	}
	s.MinEntreSondeos = time.Nanosecond
	time.Sleep(time.Millisecond)
	s.Respuesta(context.Background(), "nimbo", true)
	if n.Load() != 3 {
		t.Errorf("«Probar de nuevo» debe volver a preguntar: consultas = %d", n.Load())
	}
}

func TestGitHubResumen(t *testing.T) {
	casos := []struct {
		g      GitHub
		dispo  bool
		motivo string
	}{
		{GitHub{}, false, "no está instalado"},
		{GitHub{Sesion: gh.Sesion{Instalado: true}}, false, "gh auth login"},
		{GitHub{Sesion: gh.Sesion{Instalado: true, Cuentas: []gh.Cuenta{{Host: "github.com", Error: "HTTP 401"}}}}, false, "token no sirve"},
		{GitHub{Sesion: gh.Sesion{Instalado: true}, Error: "sin red"}, false, "sin red"},
		{GitHub{Sesion: gh.Sesion{Instalado: true, Version: "2.108.0", Cuentas: []gh.Cuenta{{Valida: true}}}}, true, ""},
	}
	for _, c := range casos {
		e := c.g.Resumen()
		if e.Disponible != c.dispo || !strings.Contains(e.Motivo, c.motivo) {
			t.Errorf("Resumen(%+v) = %+v", c.g, e)
		}
	}
}

func TestGitHubSinSondeo(t *testing.T) {
	s := &Servicio{Detector: detectorSinNada("")}
	r, err := s.Respuesta(context.Background(), "", false)
	if err != nil || r.GitHub != nil || r.Integraciones.GitHub != nil {
		t.Errorf("sin SesionGitHub no se informa de GitHub: %+v %v", r.GitHub, err)
	}
	s.SesionGitHub = func(context.Context, string) (gh.Sesion, error) {
		return gh.Sesion{Instalado: true}, errors.New("timeout")
	}
	r, _ = s.Respuesta(context.Background(), "", false)
	if r.GitHub == nil || r.GitHub.Error != "timeout" {
		t.Errorf("el error de gh debe llegar a la respuesta: %+v", r.GitHub)
	}
}
