package ui

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

func TestUI(t *testing.T) {
	fsys := fstest.MapFS{
		"dist/index.html":    {Data: []byte("<html>app</html>")},
		"dist/assets/a-1.js": {Data: []byte("js")},
	}
	mux := http.NewServeMux()
	// Los patrones del daemon que conviven con la UI no deben chocar (panic).
	mux.HandleFunc("/h/{host}/{resto...}", func(http.ResponseWriter, *http.Request) {})
	mux.Handle("/mcp", http.NotFoundHandler())
	mux.HandleFunc("GET /api/tableros", func(http.ResponseWriter, *http.Request) {})
	if err := Registrar(mux, fsys); err != nil {
		t.Fatal(err)
	}
	casos := []struct {
		ruta, contiene string
		codigo         int
	}{
		{"/", "app", 200},
		{"/tablero/nub", "app", 200}, // navegación del cliente
		{"/assets/a-1.js", "js", 200},
		{"/api/no-existe", "", 404},
		{"/api/tableros", "", 200},
	}
	for _, c := range casos {
		rr := httptest.NewRecorder()
		mux.ServeHTTP(rr, httptest.NewRequest("GET", c.ruta, nil))
		if rr.Code != c.codigo || !strings.Contains(rr.Body.String(), c.contiene) {
			t.Errorf("%s: %d %q", c.ruta, rr.Code, rr.Body.String())
		}
	}
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, httptest.NewRequest("GET", "/assets/a-1.js", nil))
	if !strings.Contains(rr.Header().Get("Cache-Control"), "immutable") {
		t.Error("assets sin caché inmutable")
	}
}
