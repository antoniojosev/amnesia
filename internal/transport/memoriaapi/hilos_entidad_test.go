package memoriaapi

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/antoniojosev/amnesia/internal/domain"
)

// hiloJSON es el hilo tal como lo lee la interfaz (los campos del contrato v2).
type hiloJSON struct {
	ID          string          `json:"id"`
	Numero      int             `json:"numero"`
	Clave       string          `json:"clave"`
	Estado      string          `json:"estado"`
	Repo        *string         `json:"repo"`
	Rama        *string         `json:"rama"`
	Diff        json.RawMessage `json:"diff"`
	PR          *int            `json:"pr"`
	Ultima      json.RawMessage `json:"ultima"`
	Terminal    *string         `json:"terminal"`
	Actualizado string          `json:"actualizado"`
	Sesiones    []struct {
		ID     string `json:"id"`
		Agente string `json:"agente"`
		Viva   bool   `json:"viva"`
	} `json:"sesiones_lista"`
}

func TestHiloComoEntidadPorHTTP(t *testing.T) {
	b := bancoHilos(t)
	h := b.nuevoHilo("personal", `{"nombre":"Checkout"}`)
	b.sesion("s1", func(se *domain.Sesion) { se.Hilo = h.ID })

	// La lista trae los campos nuevos, siempre presentes.
	var lista []hiloJSON
	rec := b.pedir("GET", "/api/workspaces/personal/hilos?abiertos=1", "")
	b.decodificar(rec.Body, &lista)
	if rec.Code != 200 || len(lista) != 1 {
		t.Fatalf("lista: %d %s", rec.Code, rec.Body)
	}
	x := lista[0]
	if x.Numero != 1 || x.Clave != "PER-H01" || x.Estado != "abierto" || x.Repo == nil || x.Rama == nil || x.PR == nil || x.Terminal == nil ||
		string(x.Diff) != "null" || x.Actualizado == "" {
		t.Fatalf("campos de la lista: %s", rec.Body)
	}
	if !strings.Contains(rec.Body.String(), `"ultima":null`) {
		t.Fatalf("sin sesiones cerradas ni vivas, ultima es null: %s", rec.Body)
	}

	// Detalle por id y por clave, con sus sesiones.
	for _, ref := range []string{h.ID, "PER-H01", "per-h01"} {
		var d hiloJSON
		rec := b.pedir("GET", "/api/workspaces/personal/hilos/"+ref, "")
		b.decodificar(rec.Body, &d)
		if rec.Code != 200 || d.ID != h.ID || len(d.Sesiones) != 1 || d.Sesiones[0].ID != "s1" || d.Sesiones[0].Viva {
			t.Fatalf("detalle %s: %d %s", ref, rec.Code, rec.Body)
		}
	}
	if rec := b.pedir("GET", "/api/workspaces/personal/hilos/PER-H99", ""); rec.Code != http.StatusNotFound {
		t.Errorf("clave que no existe = %d", rec.Code)
	}
	if rec := b.pedir("GET", "/api/workspaces/personal/hilos/sugerencia?sesion=s1", ""); rec.Code != 200 || strings.Contains(rec.Body.String(), `"clave"`) {
		t.Errorf("la ruta de sugerencia sigue siendo la suya: %d %s", rec.Code, rec.Body)
	}

	// Confirmar y reabrir.
	pasos := []struct{ ruta, estado string }{
		{"confirmar", "confirmado"},
		{"confirmar", "confirmado"}, // otra vez: no cambia
		{"reabrir", "abierto"},
	}
	for _, p := range pasos {
		var v hiloJSON
		rec := b.pedir("POST", "/api/workspaces/personal/hilos/PER-H01/"+p.ruta, "")
		b.decodificar(rec.Body, &v)
		if rec.Code != 200 || v.Estado != p.estado {
			t.Fatalf("%s: %d %s", p.ruta, rec.Code, rec.Body)
		}
	}
	if rec := b.pedir("POST", "/api/workspaces/personal/hilos/nada/reabrir", ""); rec.Code != http.StatusNotFound {
		t.Errorf("reabrir inexistente = %d", rec.Code)
	}

	// Semana: abiertos y terminados más lo reciente; no se combina con abiertos.
	rec = b.pedir("GET", "/api/workspaces/personal/hilos?semana=1", "")
	b.decodificar(rec.Body, &lista)
	if rec.Code != 200 || len(lista) != 1 {
		t.Fatalf("semana: %d %s", rec.Code, rec.Body)
	}
	if rec := b.pedir("GET", "/api/workspaces/personal/hilos?semana=1&abiertos=1", ""); rec.Code != http.StatusBadRequest {
		t.Errorf("semana con abiertos = %d", rec.Code)
	}
	if rec := b.pedir("GET", "/api/workspaces/personal/hilos?estado=cerrado", ""); rec.Code != 200 {
		t.Errorf("estado=cerrado (el nombre viejo) = %d", rec.Code)
	}

	// Rama propia de un hilo que no se trabaja en un repo: petición inválida.
	if rec := b.pedir("POST", "/api/workspaces/personal/hilos/PER-H01/rama", `{}`); rec.Code != http.StatusBadRequest {
		t.Errorf("rama sin repo = %d %s", rec.Code, rec.Body)
	}
	// Convertir con una rama que no existe.
	if rec := b.pedir("POST", "/api/workspaces/personal/hilos/PER-H01/tarjeta", `{"rama":"otra"}`); rec.Code != http.StatusBadRequest {
		t.Errorf("convertir con rama rara = %d %s", rec.Code, rec.Body)
	}
}

func TestAbrirHiloPorHTTPValida(t *testing.T) {
	b := bancoHilos(t)
	casos := []struct {
		cuerpo string
		quiero int
	}{
		{`{"repo":"catalogo","agente":"vim"}`, http.StatusBadRequest},
		{`{"repo":"otro","agente":"shell"}`, http.StatusBadRequest},
		{`{"repo":"../catalogo","agente":"shell"}`, http.StatusBadRequest},
		{`{"agente":"shell","rama":"propia"}`, http.StatusBadRequest},
		{`{"repo":"catalogo","agente":"shell","rama":"main"}`, http.StatusBadRequest},
		{`no es json`, http.StatusBadRequest},
		// Un daemon sin terminales no puede abrir nada.
		{`{"agente":"shell"}`, http.StatusNotImplemented},
	}
	for _, c := range casos {
		if rec := b.pedir("POST", "/api/workspaces/personal/hilos/abrir", c.cuerpo); rec.Code != c.quiero {
			t.Errorf("abrir %s = %d, quiero %d (%s)", c.cuerpo, rec.Code, c.quiero, rec.Body)
		}
	}
	if rec := b.pedir("POST", "/api/workspaces/nada/hilos/abrir", `{"agente":"shell"}`); rec.Code != http.StatusNotFound {
		t.Errorf("workspace desconocido = %d", rec.Code)
	}
	if rec := b.pedir("GET", "/api/workspaces/personal/hilos", ""); rec.Code != 200 || strings.TrimSpace(rec.Body.String()) != "[]" {
		t.Errorf("abrir fallido no deja hilos: %s", rec.Body)
	}
}
