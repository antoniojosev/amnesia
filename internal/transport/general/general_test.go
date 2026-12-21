package general

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/antoniojosev/amnesia/internal/acceso"
)

type resolverFalso map[string]string // workspace → nivel; tablero = minúsculas del workspace

func (r resolverFalso) NivelDeWorkspace(n string) (string, bool) { v, ok := r[n]; return v, ok }
func (r resolverFalso) NivelDeTablero(t string) (string, string, bool) {
	v, ok := r[t]
	return v, t, ok
}

func montar(t *testing.T) http.Handler {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(`{"ok":true}`)) })
	mux.HandleFunc("GET /api/workspaces", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`[{"nombre":"abierto"},{"nombre":"oculto"},{"nombre":"mirar"}]`))
	})
	return Envolver(mux, resolverFalso{"abierto": "full", "oculto": "none", "mirar": "view", "delegar": "delegate"})
}

func pedir(h http.Handler, metodo, ruta string, q acceso.Quien) *httptest.ResponseRecorder {
	r := httptest.NewRequest(metodo, ruta, strings.NewReader("{}"))
	r = r.WithContext(acceso.ConQuien(r.Context(), q))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

var agente = acceso.Quien{Clase: acceso.ClaseLocal, Origen: acceso.OrigenAgenteGeneral}
var persona = acceso.Quien{Clase: acceso.ClasePersona, Origen: acceso.OrigenPersona}

func TestLaPersonaNoQuedaLimitada(t *testing.T) {
	h := montar(t)
	for _, ruta := range []string{"/api/workspaces/oculto/codigo/buscar", "/api/terminales/sh-1", "/api/acceso/concedidos"} {
		if w := pedir(h, "GET", ruta, persona); w.Code != http.StatusOK {
			t.Fatalf("%s: %d", ruta, w.Code)
		}
	}
}

func TestNivelesParaElAsistente(t *testing.T) {
	h := montar(t)
	casos := []struct {
		metodo, ruta string
		quiero       int
	}{
		{"GET", "/api/workspaces/abierto/codigo/buscar", 200},
		{"POST", "/api/tableros/abierto/tarjetas/X-1/trabajar", 200},
		{"GET", "/api/workspaces/oculto/codigo/buscar", 403},
		{"GET", "/api/tableros/oculto", 403},
		{"GET", "/api/tableros/mirar/tarjetas/X-1", 200},
		{"GET", "/api/tableros/mirar/ws", 200},
		{"GET", "/api/tableros/mirar/tarjetas/X-1/archivos", 403},
		{"POST", "/api/tableros/mirar/tarjetas", 403},
		{"GET", "/api/workspaces/mirar/memoria", 403},
		{"POST", "/api/tableros/delegar/tarjetas", 200},
		{"POST", "/api/tableros/delegar/tarjetas/X-1/trabajar", 200},
		{"GET", "/api/tableros/delegar/tarjetas/X-1/resultado", 200},
		{"GET", "/api/tableros/delegar/tarjetas/X-1/git", 403},
		{"POST", "/api/tableros/delegar/tarjetas/X-1/terminales", 403},
		{"GET", "/api/workspaces/delegar/codigo/archivo", 403},
		{"PUT", "/api/tableros/delegar/tarjetas/X-1/archivo", 403},
		{"POST", "/api/tableros/delegar/tarjetas/X-1/ejecutar", 403},
		{"POST", "/api/tableros/delegar/tarjetas/X-1/prs", 403},
		{"POST", "/api/tableros/delegar/tarjetas/X-1/grupo", 200},
		{"POST", "/api/tableros/delegar/tarjetas/X-1/seguir", 200},
		// Siempre prohibido, aunque el workspace sea full.
		{"PATCH", "/api/workspaces/abierto/config", 403},
		{"PATCH", "/api/config", 403},
		{"POST", "/api/acceso/concedidos", 403},
		{"POST", "/api/daemon/reiniciar", 403},
		// Sin workspace: solo lo que no lee contenido.
		{"GET", "/api/mesa", 200},
		{"GET", "/api/terminales", 403},
		{"POST", "/api/terminales", 403},
		// El proxy lo decide el host dueño.
		{"GET", "/h/otro/api/workspaces/x/codigo/buscar", 200},
		// Un workspace desconocido lo responde el handler (sin distinguir de «no te dejo»).
		{"GET", "/api/workspaces/nadie/codigo/buscar", 200},
	}
	for _, c := range casos {
		if w := pedir(h, c.metodo, c.ruta, agente); w.Code != c.quiero {
			t.Errorf("%s %s: %d, quiero %d (%s)", c.metodo, c.ruta, w.Code, c.quiero, w.Body.String())
		}
	}
}

func TestListaSinOcultosParaElAsistente(t *testing.T) {
	h := montar(t)
	var lista []map[string]string
	_ = json.Unmarshal(pedir(h, "GET", "/api/workspaces", agente).Body.Bytes(), &lista)
	if len(lista) != 2 || lista[0]["nombre"] != "abierto" || lista[1]["nombre"] != "mirar" {
		t.Fatalf("asistente: %v", lista)
	}
	_ = json.Unmarshal(pedir(h, "GET", "/api/workspaces", persona).Body.Bytes(), &lista)
	if len(lista) != 3 {
		t.Fatalf("persona: %v", lista)
	}
}
