package distrosapi

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/antoniojosev/amnesia/internal/distros"
)

// wslMudo lista dos distros (Debian y docker-desktop) y contesta ok a todo lo demás.
type wslMudo struct{ falla error }

func (w wslMudo) Run(_ context.Context, _ io.Reader, args ...string) ([]byte, error) {
	if strings.Join(args, " ") == "-l -v" {
		return []byte("  NAME            STATE    VERSION\n* Debian          Running  2\n  docker-desktop  Running  2\n"), nil
	}
	return nil, w.falla
}

func pedir(t *testing.T, s *distros.Servicio, metodo, ruta string) *httptest.ResponseRecorder {
	t.Helper()
	mux := http.NewServeMux()
	Registrar(mux, s)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(metodo, ruta, nil))
	return rec
}

// Lo que la persona puede corregir es 422 y lo que falló en wsl.exe es 502: un
// binario de Linux que falta (ErrBinario), una distro que no vale (ErrDistro).
func TestInstalarResponde422AlFaltarElBinarioYAlNoValerLaDistro(t *testing.T) {
	sinBinario := &distros.Servicio{
		Runner:      wslMudo{},
		Binario:     func(string) (io.ReadCloser, error) { return nil, distros.ErrBinario },
		PuertoLibre: func(int) bool { return true },
	}
	rec := pedir(t, sinBinario, "POST", "/api/distros/Debian/instalar")
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "binario de amnesia") {
		t.Errorf("sin binario de Linux: %d %s, quiero 422", rec.Code, rec.Body)
	}
	for _, ruta := range []string{"/api/distros/Nada/instalar", "/api/distros/docker-desktop/instalar", "/api/distros/Nada/despertar", "/api/distros/Nada/reiniciar"} {
		if rec := pedir(t, sinBinario, "POST", ruta); rec.Code != http.StatusUnprocessableEntity {
			t.Errorf("POST %s: %d, quiero 422", ruta, rec.Code)
		}
	}
}

func TestDespertarQueFallaEnWslExeEs502(t *testing.T) {
	s := &distros.Servicio{Runner: wslMudo{falla: errors.New("0x8007019e")}}
	if rec := pedir(t, s, "POST", "/api/distros/Debian/despertar"); rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), "0x8007019e") {
		t.Errorf("wsl.exe falla: %d %s, quiero 502", rec.Code, rec.Body)
	}
}

func TestListarDistros(t *testing.T) {
	s := &distros.Servicio{Runner: wslMudo{}}
	rec := pedir(t, s, "GET", "/api/distros")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"Debian"`) || strings.Contains(rec.Body.String(), "docker") {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
}
