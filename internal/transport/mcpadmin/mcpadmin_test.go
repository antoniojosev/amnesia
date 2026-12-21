package mcpadmin

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
)

// apiFalsa imita la API del daemon para un workspace con un repo sin registrar en
// disco y una tarjeta sin repo.
func apiFalsa(t *testing.T, autores *[]string) *httptest.Server {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /h/ubuntu-trabajo/api/tableros/nub/tarjetas/NUB-031", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"id":"NUB-031","titulo":"Mapa","estado":"progreso"}`))
	})
	mux.HandleFunc("GET /h/ubuntu-trabajo/api/workspaces", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`[{"nombre":"nimbo","raiz":"/home/a/nimbo","repos":["vitrina","bodega"],"contexto":[],"tablero":"nub"}]`))
	})
	mux.HandleFunc("GET /h/ubuntu-trabajo/api/workspaces/sugerir", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("raiz") != "/home/a/nimbo" {
			t.Errorf("raiz = %q", r.URL.Query().Get("raiz"))
		}
		_, _ = w.Write([]byte(`{"existe":true,"repos":["vitrina","brujula"]}`))
	})
	mux.HandleFunc("POST /h/ubuntu-trabajo/api/tableros/nub/tarjetas/NUB-031/campo", func(w http.ResponseWriter, r *http.Request) {
		*autores = append(*autores, r.Header.Get("X-Amnesia-Autor"))
		_, _ = w.Write([]byte(`{"ok":true,"avisos":[]}`))
	})
	s := httptest.NewServer(mux)
	t.Cleanup(s.Close)
	return s
}

func llamar(args map[string]any) mcp.CallToolRequest {
	var req mcp.CallToolRequest
	req.Params.Arguments = args
	return req
}

func TestDiagnosticarUsaElFoco(t *testing.T) {
	var autores []string
	s := apiFalsa(t, &autores)
	ui := NuevoEstadoUI()
	ui.FijarFoco(Foco{Vista: "card", Host: "ubuntu-trabajo", Tablero: "nub", Tarjeta: "NUB-031"})
	a := &admin{d: Deps{URL: s.URL, HostPropio: "ubuntu-24.04", Persona: "olga", UI: ui, Cliente: s.Client()}}

	req := llamar(map[string]any{})
	tab, _ := a.tablero(req)
	id, _ := a.tarjeta(req)
	v, err := a.diagnosticar(context.Background(), a.host(req), tab, id)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(v)
	txt := string(b)
	for _, want := range []string{"no tiene repo asignado", "no están en la raíz: bodega", "sin registrar en el workspace: brujula"} {
		if !strings.Contains(txt, want) {
			t.Errorf("falta %q en %s", want, txt)
		}
	}
}

func TestAccionLlevaAutorAgente(t *testing.T) {
	var autores []string
	s := apiFalsa(t, &autores)
	ui := NuevoEstadoUI()
	ui.FijarFoco(Foco{Host: "ubuntu-trabajo", Tablero: "nub", Tarjeta: "NUB-031"})
	a := &admin{d: Deps{URL: s.URL, HostPropio: "ubuntu-24.04", Persona: "olga", UI: ui, Cliente: s.Client()}}
	ctx := context.WithValue(context.Background(), claveSesion{}, "ses-1")
	req := llamar(map[string]any{"campo": "repos", "valor_json": `[{"repo":"vitrina"}]`})
	if _, err := a.accion(ctx, req, "campo", func() (any, error) {
		return map[string]any{"campo": "repos", "valor": json.RawMessage(`[{"repo":"vitrina"}]`)}, nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(autores) != 1 || autores[0] != "agente:ses-1:olga" {
		t.Fatalf("autores = %v", autores)
	}
}

func TestFocoYNavegacionPorSSE(t *testing.T) {
	ui := NuevoEstadoUI()
	mux := http.NewServeMux()
	RegistrarUI(mux, ui)
	s := httptest.NewServer(mux)
	defer s.Close()

	req, _ := http.NewRequest("PUT", s.URL+"/api/ui/foco", strings.NewReader(`{"vista":"board","host":"h","tablero":"nub"}`))
	if res, err := http.DefaultClient.Do(req); err != nil || res.StatusCode != 204 {
		t.Fatalf("PUT foco: %v %v", res, err)
	}
	if f := ui.Foco(); f.Tablero != "nub" || f.Actualizado.IsZero() {
		t.Fatalf("foco = %+v", f)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	sreq, _ := http.NewRequestWithContext(ctx, "GET", s.URL+"/api/ui/eventos", nil)
	sreq.Header.Set("Accept", "text/event-stream")
	res, err := http.DefaultClient.Do(sreq)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	for ui.Conectadas() == 0 {
		time.Sleep(5 * time.Millisecond)
	}
	if n := ui.Navegar(Navegacion{Vista: "card", Host: "h", Tablero: "nub", Tarjeta: "NUB-1"}); n != 1 {
		t.Fatalf("enviadas = %d", n)
	}
	sc := bufio.NewScanner(res.Body)
	for sc.Scan() {
		if l := sc.Text(); strings.HasPrefix(l, "data: ") {
			if !strings.Contains(l, `"tarjeta":"NUB-1"`) {
				t.Fatalf("evento = %s", l)
			}
			return
		}
	}
	t.Fatal("sin evento")
}

// ws_search reparte la búsqueda por los workspaces de todos los hosts, cada uno
// por su daemon, y los que no dejan leer código salen en «omitidos».
func TestBuscarEnTodosLosWorkspaces(t *testing.T) {
	var origenes, auth []string
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/hosts", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`[{"host":"casa","estado":"despierto"},{"host":"trabajo","estado":"despierto"},{"host":"viejo","estado":"dormido"}]`))
	})
	mux.HandleFunc("GET /api/workspaces", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`[{"nombre":"propio","general_access":"full"}]`))
	})
	mux.HandleFunc("GET /h/trabajo/api/workspaces", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`[{"nombre":"nimbo","general_access":"delegate"},{"nombre":"abierto","general_access":"full"}]`))
	})
	buscar := func(repo string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			origenes = append(origenes, r.Header.Get("X-Amnesia-Origen"))
			auth = append(auth, r.Header.Get("Authorization"))
			if r.URL.Query().Get("q") != "calcularPrima" {
				t.Errorf("q = %q", r.URL.Query().Get("q"))
			}
			_, _ = w.Write([]byte(`[{"repo":"` + repo + `","ruta":"src/a.go","linea":3,"texto":"calcularPrima()"}]`))
		}
	}
	mux.HandleFunc("GET /api/workspaces/propio/codigo/buscar", buscar("web"))
	mux.HandleFunc("GET /h/trabajo/api/workspaces/abierto/codigo/buscar", buscar("api"))
	s := httptest.NewServer(mux)
	t.Cleanup(s.Close)
	a := &admin{d: Deps{URL: s.URL, HostPropio: "casa", Persona: "olga", UI: NuevoEstadoUI(), Cliente: s.Client(), Token: "tok"}}
	v, err := a.wsSearch(context.Background(), llamar(map[string]any{"query": "calcularPrima"}))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(v)
	txt := string(b)
	for _, want := range []string{`"workspace":"propio"`, `"workspace":"abierto"`, `"host":"trabajo"`, `nimbo`, `solo deja delegar`} {
		if !strings.Contains(txt, want) {
			t.Errorf("falta %q en %s", want, txt)
		}
	}
	if strings.Contains(txt, `"workspace":"nimbo","repo"`) {
		t.Errorf("buscó en un workspace que solo deja delegar: %s", txt)
	}
	for i := range origenes {
		if origenes[i] != "agente-general" || auth[i] != "Bearer tok" {
			t.Errorf("cabeceras: origen %q auth %q", origenes[i], auth[i])
		}
	}
}
