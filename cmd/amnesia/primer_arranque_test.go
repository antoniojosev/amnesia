package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"testing"

	"github.com/antoniojosev/amnesia/internal/config"
)

func TestPrimerArranqueConOtroUsuarioEnElEquipo(t *testing.T) {
	t.Setenv("WSL_DISTRO_NAME", "")
	otro := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"ok":true,"host":"maquina"}`))
	}))
	defer otro.Close()
	dir := strings.TrimPrefix(otro.URL, "http://")
	home := t.TempDir()
	cfg := config.PorDefecto()
	cfg.Host, cfg.Escuchar = "maquina", dir
	nuevo, err := primerArranque(home, cfg)
	if err != nil {
		t.Fatal(err)
	}
	u, _ := user.Current()
	if nuevo.Escuchar == dir || nuevo.Host != nombreHost("maquina-"+u.Username) {
		t.Fatalf("%+v", nuevo)
	}
	b, err := os.ReadFile(filepath.Join(home, "config.yaml"))
	if err != nil || !strings.Contains(string(b), "listen: "+nuevo.Escuchar) || !strings.Contains(string(b), "host: "+nuevo.Host) {
		t.Fatalf("config.yaml: %q %v", b, err)
	}
	// Con config.yaml no se toca nada.
	otraVez, err := primerArranque(home, cfg)
	if err != nil || otraVez.Escuchar != dir {
		t.Fatalf("con config: %+v %v", otraVez, err)
	}
}
