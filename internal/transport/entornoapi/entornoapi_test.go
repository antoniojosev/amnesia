package entornoapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/entorno/contratos/fakes"
	"github.com/antoniojosev/amnesia/internal/hub"
	"github.com/antoniojosev/amnesia/internal/transport/terminalesapi"
	"github.com/antoniojosev/amnesia/internal/workspace"
)

func montar(t *testing.T, d *fakes.Descubrir) (*httptest.Server, *hub.Hub) {
	t.Helper()
	ctx := context.Background()
	h, err := hub.Abrir(ctx, hub.NewMemStore())
	if err != nil {
		t.Fatal(err)
	}
	svc := app.NuevoServicio(h)
	yo := domain.Autor{Tipo: domain.AutorPersona, ID: "olga"}
	if _, err := svc.NuevoTablero(ctx, "per", "PER", "Personal", []string{"olga"}, yo); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CrearTarjeta(ctx, "per", yo, app.NuevaTarjeta{Titulo: "una"}); err != nil {
		t.Fatal(err)
	}
	if err := svc.Campo(ctx, "per", "PER-001", yo, "repos", []domain.RepoTrabajo{{Repo: "api", Worktree: "mi-host:/wt/api"}}); err != nil {
		t.Fatal(err)
	}
	tr := &app.Trabajo{
		Svc: svc, Reloj: func() time.Time { return time.Date(2026, 10, 12, 9, 0, 0, 0, time.UTC) },
		PuertoDe: func(string) int { return 4301 },
	}
	if d != nil { // un *fakes.Descubrir nil dentro de la interfaz no es nil
		tr.Descubrir = d
	}
	tr.UsarWorkspaces([]workspace.Workspace{{Nombre: "personal", Host: "mi-host", Raiz: "/r", Tablero: workspace.Tablero{ID: "per", Prefijo: "PER"}}})
	mux := http.NewServeMux()
	Registrar(mux, tr)
	terminalesapi.Registrar(mux, tr)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv, h
}

func pedir(t *testing.T, srv *httptest.Server, ruta string, salida any) int {
	t.Helper()
	res, err := http.Get(srv.URL + ruta)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if salida != nil {
		if err := json.NewDecoder(res.Body).Decode(salida); err != nil {
			t.Fatal(err)
		}
	}
	return res.StatusCode
}

func TestEntornoDeLaTarjeta(t *testing.T) {
	d := &fakes.Descubrir{Resultado: []domain.Miembro{
		{Tipo: "proceso", PID: 700, Nombre: "node", Comando: "node server.js", Puertos: []int{5173, 9229}, HTML: true, Paginas: []domain.Pagina{{Puerto: 5173, Titulo: "Mi app"}}, Origen: "terminal"},
		{Tipo: "contenedor", Contenedor: "abc", Nombre: "db", Puertos: []int{15432}, Origen: "etiqueta"},
	}}
	srv, _ := montar(t, d)
	// La ruta del hito y la que sigue la forma del resto de la API devuelven lo mismo.
	for _, ruta := range []string{"/api/tarjetas/per/PER-001/entorno", "/api/tableros/per/tarjetas/PER-001/entorno"} {
		var en domain.Entorno
		if c := pedir(t, srv, ruta, &en); c != 200 {
			t.Fatalf("%s: %d", ruta, c)
		}
		if en.Estado != domain.EntornoObservado || len(en.Observados) != 2 || en.Workspace != "personal" || en.Repo != "api" {
			t.Fatalf("%s: %+v", ruta, en)
		}
		if en.App == nil || en.App.Puerto != 5173 || en.App.URL != "http://localhost:5173" {
			t.Fatalf("la app principal es el primer HTML: %+v", en.App)
		}
		if !en.UltimaActiv.Equal(time.Date(2026, 10, 12, 9, 0, 0, 0, time.UTC)) {
			t.Fatalf("última actividad: %v", en.UltimaActiv)
		}
	}
	// La búsqueda arma bien lo que es de la tarjeta.
	b := d.Busquedas[0]
	if !slices.Equal(b.Worktrees, []string{"/wt/api"}) || b.Etiqueta != "PER-001" || !slices.Equal(b.Puertos, []int{4301}) || !slices.Contains(b.Excluir, os.Getpid()) {
		t.Fatalf("búsqueda: %+v", b)
	}
	// El dueño (lo que un gestor de procesos como pm usa para atribuir) es amnesia/<workspace>/<tarjeta>.
	if b.Dueño != "amnesia/personal/PER-001" {
		t.Fatalf("dueño de la búsqueda: %q", b.Dueño)
	}
}

func TestEntornoVacioYErrores(t *testing.T) {
	srv, _ := montar(t, &fakes.Descubrir{})
	var en domain.Entorno
	if c := pedir(t, srv, "/api/tarjetas/per/PER-001/entorno", &en); c != 200 || en.Estado != domain.EntornoVacio || en.App != nil {
		t.Fatalf("toda tarjeta tiene entorno, aunque vacío: %d %+v", c, en)
	}
	if c := pedir(t, srv, "/api/tarjetas/per/PER-999/entorno", nil); c != 404 {
		t.Fatalf("tarjeta inexistente: %d", c)
	}
	if c := pedir(t, srv, "/api/tarjetas/nada/PER-001/entorno", nil); c != 404 {
		t.Fatalf("tablero inexistente: %d", c)
	}
	// Un descubrimiento que falla no tumba la consulta: la tarjeta queda vacía y se dice por qué.
	srv, _ = montar(t, &fakes.Descubrir{Err: os.ErrPermission})
	en = domain.Entorno{}
	if c := pedir(t, srv, "/api/tarjetas/per/PER-001/entorno", &en); c != 200 || en.Estado != domain.EntornoVacio || len(en.Avisos) != 1 {
		t.Fatalf("%d %+v", c, en)
	}
	// Sin descubrimiento configurado, también.
	srv, _ = montar(t, nil)
	en = domain.Entorno{}
	if c := pedir(t, srv, "/api/tarjetas/per/PER-001/entorno", &en); c != 200 || en.Estado != domain.EntornoVacio || len(en.Avisos) != 1 {
		t.Fatalf("%d %+v", c, en)
	}
}

// GET …/interfaces conserva su ruta y la forma que lee web/src/lib/interfaces.ts:
// {interfaces: [{url, puerto, titulo, proceso, origen}]}.
func TestInterfacesConservaLaFormaDeRespuesta(t *testing.T) {
	d := &fakes.Descubrir{Resultado: []domain.Miembro{
		{Tipo: "proceso", PID: 1, Nombre: "vite", Puertos: []int{5173}, HTML: true, Paginas: []domain.Pagina{{Puerto: 5173, Titulo: "Vite"}}, Origen: "terminal"},
		{Tipo: "proceso", PID: 2, Nombre: "python3", Puertos: []int{8000}, HTML: true, Paginas: []domain.Pagina{{Puerto: 8000}}, Origen: "worktree"},
		{Tipo: "proceso", PID: 3, Nombre: "hijo", Puertos: []int{8000}, HTML: true, Paginas: []domain.Pagina{{Puerto: 8000}}, Origen: "puerto"},
		{Tipo: "proceso", PID: 4, Nombre: "api", Puertos: []int{3000}, Origen: "terminal"}, // no HTML: no es interfaz
	}}
	srv, _ := montar(t, d)
	var crudo map[string][]map[string]any
	if c := pedir(t, srv, "/api/tableros/per/tarjetas/PER-001/interfaces", &crudo); c != 200 {
		t.Fatalf("%d", c)
	}
	got := crudo["interfaces"]
	if len(got) != 2 {
		t.Fatalf("%+v", got)
	}
	a, b := got[0], got[1]
	if a["url"] != "http://localhost:5173" || a["puerto"] != float64(5173) || a["titulo"] != "Vite" || a["proceso"] != "vite" || a["origen"] != "terminal" {
		t.Fatalf("primera: %+v", a)
	}
	if b["url"] != "http://localhost:8000" || b["proceso"] != "python3" || b["origen"] != "carpeta" {
		t.Fatalf("la carpeta gana al puerto y el origen worktree sale como «carpeta»: %+v", b)
	}
	if _, hay := b["titulo"]; hay {
		t.Fatalf("sin título no se emite el campo: %+v", b)
	}
}

func TestInterfacesSinNadaDevuelveListaVacia(t *testing.T) {
	srv, _ := montar(t, &fakes.Descubrir{})
	res, err := http.Get(srv.URL + "/api/tableros/per/tarjetas/PER-001/interfaces")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var b map[string]json.RawMessage
	json.NewDecoder(res.Body).Decode(&b)
	if string(b["interfaces"]) != "[]" {
		t.Fatalf("la UI espera una lista, no null: %s", b["interfaces"])
	}
}

// El entorno registrado en el log (evento entorno.cambiado) se conserva y se
// completa con lo observado; la URL registrada va primero en las interfaces.
func TestEntornoRegistradoSeCombinaConLoObservado(t *testing.T) {
	d := &fakes.Descubrir{Resultado: []domain.Miembro{
		{Tipo: "proceso", PID: 9, Nombre: "vite", Puertos: []int{5173}, HTML: true, Paginas: []domain.Pagina{{Puerto: 5173}}, Origen: "terminal"},
	}}
	srv, h := montar(t, d)
	ev, err := domain.NuevoEvento("per", domain.EvEntornoCambiado, "PER-001", domain.Autor{Tipo: domain.AutorSistema, ID: "amnesia"},
		domain.PayloadEntorno{Entorno: domain.Entorno{Tipo: "docker", Slug: "per-001", URL: "http://per-001.localhost", Estado: domain.EntornoListo}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.Publicar(context.Background(), ev); err != nil {
		t.Fatal(err)
	}
	var en domain.Entorno
	pedir(t, srv, "/api/tarjetas/per/PER-001/entorno", &en)
	if en.Slug != "per-001" || en.URL != "http://per-001.localhost" || en.Estado != domain.EntornoListo || len(en.Observados) != 1 {
		t.Fatalf("lo registrado no se pierde ni su estado lo pisa lo observado: %+v", en)
	}
	var is map[string][]map[string]any
	pedir(t, srv, "/api/tableros/per/tarjetas/PER-001/interfaces", &is)
	if len(is["interfaces"]) != 2 || is["interfaces"][0]["origen"] != "entorno" || is["interfaces"][0]["titulo"] != "per-001" || is["interfaces"][1]["puerto"] != float64(5173) {
		t.Fatalf("%+v", is)
	}
}
