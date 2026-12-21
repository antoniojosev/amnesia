package orqapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/distros"
	"github.com/antoniojosev/amnesia/internal/orquestador"
	"github.com/antoniojosev/amnesia/internal/peers"
)

// POST /api/hosts/{host}/despertar arranca la distro que el host anuncia, por el
// Despertador (en el producto, distros.Servicio.Despertar: wsl.exe -d <distro> --exec true).
func TestDespertarUnHostLlamaAlDespertadorConSuDistro(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	dir := t.TempDir()
	for _, a := range []peers.Anuncio{
		{Host: "debian", URL: "http://127.0.0.1:1", Distro: "Debian", Latido: time.Now()},
		{Host: "windows", URL: "http://127.0.0.1:2", Latido: time.Now()}, // sin distro: no hay qué despertar
	} {
		if err := peers.Escribir(dir, a); err != nil {
			t.Fatal(err)
		}
	}
	o := &orquestador.Orquestador{Dir: dir, Propio: peers.Anuncio{Host: "yo", URL: "http://127.0.0.1:3"}, CadaDescubrir: 20 * time.Millisecond}
	go o.Correr(ctx)
	for i := 0; ; i++ {
		_, a := o.Anuncio("debian")
		_, b := o.Anuncio("windows")
		if a && b {
			break
		}
		if i > 200 {
			t.Fatal("no se descubrieron los hosts")
		}
		time.Sleep(20 * time.Millisecond)
	}

	var mu sync.Mutex
	var pedidas []string
	fallo := error(nil)
	mux := http.NewServeMux()
	Registrar(mux, o, func(_ context.Context, distro string) error {
		mu.Lock()
		defer mu.Unlock()
		pedidas = append(pedidas, distro)
		return fallo
	}, nil)

	pedir := func(host string) int {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest("POST", "/api/hosts/"+host+"/despertar", nil))
		return rec.Code
	}
	if c := pedir("debian"); c != http.StatusOK {
		t.Errorf("debian: %d", c)
	}
	if c := pedir("windows"); c != http.StatusUnprocessableEntity {
		t.Errorf("host sin distro: %d, quiero 422", c)
	}
	if c := pedir("nadie"); c != http.StatusNotFound {
		t.Errorf("host desconocido: %d, quiero 404", c)
	}
	mu.Lock()
	fallo = errors.New("wsl.exe no arranca")
	mu.Unlock()
	if c := pedir("debian"); c != http.StatusBadGateway {
		t.Errorf("wsl.exe falla: %d, quiero 502", c)
	}
	// Lo que el despertador rechaza por validación (la distro anunciada ya no
	// existe, es docker-desktop o es la propia) es 422, no un fallo de wsl.exe.
	mu.Lock()
	fallo = fmt.Errorf("%w: %q no existe en WSL", distros.ErrDistro, "Debian")
	mu.Unlock()
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("POST", "/api/hosts/debian/despertar", nil))
	if rec.Code != http.StatusUnprocessableEntity || strings.Contains(rec.Body.String(), "wsl.exe:") || !strings.Contains(rec.Body.String(), "no existe en WSL") {
		t.Errorf("ErrDistro: %d %s, quiero 422 con el motivo", rec.Code, rec.Body)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(pedidas) != 3 || pedidas[0] != "Debian" || pedidas[1] != "Debian" || pedidas[2] != "Debian" {
		t.Fatalf("distros despertadas: %v", pedidas)
	}
}
