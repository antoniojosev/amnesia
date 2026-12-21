package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/config"
)

type arranque struct {
	cancel context.CancelFunc
	done   chan error
	addr   string
}

func arrancar(t *testing.T, home string, reg ...Registrador) (*arranque, error) {
	t.Helper()
	cfg := config.PorDefecto()
	cfg.Escuchar = "127.0.0.1:0"
	ctx, cancel := context.WithCancel(context.Background())
	a := &arranque{cancel: cancel, done: make(chan error, 1)}
	listo := make(chan string, 1)
	go func() {
		a.done <- Ejecutar(ctx, cfg, config.Rutas(home), Opciones{Registradores: reg, Listo: func(s string) { listo <- s }})
	}()
	select {
	case a.addr = <-listo:
		return a, nil
	case err := <-a.done:
		cancel()
		return nil, err
	case <-time.After(5 * time.Second):
		cancel()
		t.Fatal("timeout arrancando")
	}
	return nil, nil
}

func (a *arranque) parar(t *testing.T) {
	t.Helper()
	a.cancel()
	select {
	case err := <-a.done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(7 * time.Second):
		t.Fatal("el apagado no terminó")
	}
}

func TestCicloCompleto(t *testing.T) {
	home := t.TempDir()
	a, err := arrancar(t, home, func(m *http.ServeMux) {
		m.HandleFunc("GET /extra", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) })
	})
	if err != nil {
		t.Fatal(err)
	}

	resp, err := http.Get("http://" + a.addr + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	var body map[string]any
	json.NewDecoder(resp.Body).Decode(&body)
	resp.Body.Close()
	if resp.StatusCode != 200 || body["ok"] != true || body["host"] == "" || body["version"] == nil || body["inicio"] == nil {
		t.Fatalf("healthz: %d %v", resp.StatusCode, body)
	}
	if r, _ := http.Get("http://" + a.addr + "/extra"); r == nil || r.StatusCode != 204 {
		t.Fatal("ruta registrada no responde")
	}
	if _, err := os.Stat(filepath.Join(home, "run", "amnesia.pid")); err != nil {
		t.Fatal("falta pid")
	}

	// segundo daemon sobre el mismo home: falla por lock
	if _, err := arrancar(t, home); !errors.Is(err, ErrYaHayDaemon) {
		t.Fatalf("esperaba ErrYaHayDaemon, got %v", err)
	}
	// el fallo no debe haber borrado el pid del primero
	if _, err := os.Stat(filepath.Join(home, "run", "amnesia.pid")); err != nil {
		t.Fatal("el segundo daemon borró el pid del primero")
	}

	a.parar(t)
	if _, err := os.Stat(filepath.Join(home, "run", "amnesia.pid")); !os.IsNotExist(err) {
		t.Fatal("pid no borrado")
	}

	// tercero arranca: el lock quedó libre
	c, err := arrancar(t, home)
	if err != nil {
		t.Fatalf("tercero debía arrancar: %v", err)
	}
	c.parar(t)
}
