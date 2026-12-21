package daemon

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestProteger(t *testing.T) {
	h := proteger(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }), []string{"amnesia.miempresa.dev"})
	casos := []struct {
		metodo, host, origen, fetchSite string
		quiere                          int
	}{
		{"GET", "127.0.0.1:9810", "", "", 204},
		{"GET", "localhost:9810", "", "", 204},
		{"GET", "amnesia.localhost", "", "", 204},
		{"GET", "[::1]:9810", "", "", 204},
		{"GET", "192.168.1.5:9810", "", "", 204}, // permitir_red: IP literal
		{"GET", "amnesia.miempresa.dev", "", "", 204},
		{"GET", "rebind.example:9810", "", "", 421}, // DNS rebinding
		{"POST", "127.0.0.1:9810", "", "", 204},     // CLI, hooks, MCP
		{"POST", "localhost:9810", "http://localhost:9810", "", 204},
		{"POST", "amnesia.localhost", "http://amnesia.localhost", "", 204},
		{"POST", "127.0.0.1:9811", "http://amnesia.localhost", "", 204}, // proxy /h/ del orquestador
		{"POST", "192.168.1.5:9810", "http://192.168.1.5:9810", "", 204},
		{"POST", "127.0.0.1:9810", "https://amnesia.miempresa.dev", "", 204},
		{"POST", "127.0.0.1:9810", "https://sitio-malo.example", "", 403},
		{"POST", "127.0.0.1:9810", "http://localhost:5173", "", 403}, // otra app local
		{"POST", "127.0.0.1:9810", "http://foo.localhost", "", 403},
		{"POST", "127.0.0.1:9810", "http://203.0.113.5", "", 403},
		{"POST", "127.0.0.1:9810", "null", "", 403},
		{"DELETE", "127.0.0.1:9810", "", "cross-site", 403},
		{"PUT", "127.0.0.1:9810", "", "same-origin", 204},
	}
	for _, c := range casos {
		r := httptest.NewRequest(c.metodo, "/api/x", nil)
		r.Host = c.host
		if c.origen != "" {
			r.Header.Set("Origin", c.origen)
		}
		if c.fetchSite != "" {
			r.Header.Set("Sec-Fetch-Site", c.fetchSite)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != c.quiere {
			t.Errorf("%s host=%s origin=%s site=%s: %d, quería %d", c.metodo, c.host, c.origen, c.fetchSite, w.Code, c.quiere)
		}
	}
}
