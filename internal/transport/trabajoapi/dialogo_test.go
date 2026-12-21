package trabajoapi

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/antoniojosev/amnesia/internal/dialogo"
)

type ejecutorFalso struct {
	salida string
	err    error
}

func (e ejecutorFalso) Ejecutar(context.Context, string) (string, error) { return e.salida, e.err }

func pedirElegir(t *testing.T, e ejecutorFalso, distro, cuerpo string) *httptest.ResponseRecorder {
	t.Helper()
	mux := http.NewServeMux()
	registrarElegirCarpeta(mux, &dialogo.Servicio{Ejecutor: e, Distro: distro, Home: t.TempDir()})
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("POST", "/api/fs/elegir-carpeta", strings.NewReader(cuerpo)))
	return rec
}

func TestElegirCarpetaHTTP(t *testing.T) {
	r := pedirElegir(t, ejecutorFalso{}, "Ubuntu", `{}`)
	if r.Code != 200 || !strings.Contains(r.Body.String(), `"cancelado":true`) {
		t.Fatal(r.Code, r.Body.String())
	}
	r = pedirElegir(t, ejecutorFalso{salida: `C:\x`}, "Ubuntu", ``)
	if r.Code != 400 || !strings.Contains(r.Body.String(), "carpeta de Windows") || strings.Contains(r.Body.String(), "ruta inválida:") {
		t.Fatal(r.Code, r.Body.String())
	}
	r = pedirElegir(t, ejecutorFalso{err: errors.New("x")}, "Ubuntu", `{}`)
	if r.Code != 501 || !strings.Contains(r.Body.String(), `"sin_dialogo":true`) {
		t.Fatal(r.Code, r.Body.String())
	}
	if r = pedirElegir(t, ejecutorFalso{}, "", `{}`); r.Code != 501 {
		t.Fatal(r.Code)
	}
	if r = pedirElegir(t, ejecutorFalso{}, "Ubuntu", `{`); r.Code != 400 {
		t.Fatal(r.Code)
	}
}
