package orqapi

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/agente"
	"github.com/antoniojosev/amnesia/internal/orquestador"
	"github.com/antoniojosev/amnesia/internal/transport/httpapi"
)

func idsMesa(fs []FilaMesa) string {
	var ids []string
	for _, f := range fs {
		id := "?"
		if f.Agente != nil {
			id = f.Agente.ID
		} else if f.Tarjeta != nil {
			id = f.Tarjeta.ID
		}
		ids = append(ids, id)
	}
	return strings.Join(ids, ",")
}

func TestMesaPorSesiones(t *testing.T) {
	ahora := time.Date(2026, 10, 12, 15, 0, 0, 0, time.Local)
	t0 := ahora.Add(-time.Hour)
	h := orquestador.Host{
		Host: "ubuntu", Estado: orquestador.Despierto,
		Tableros: []orquestador.Tablero{{
			TableroResumen: httpapi.TableroResumen{ID: "per", Nombre: "Personal"},
			Tarjetas: []httpapi.TarjetaResumen{
				{ID: "PER-001", Titulo: "con sesión", Estado: "en-curso", Actualizada: t0},
				{ID: "PER-002", Titulo: "hecha hoy", Estado: "hecho", Actualizada: ahora.Add(-time.Minute)},
				{ID: "PER-003", Titulo: "hecha ayer", Estado: "hecho", Actualizada: ahora.Add(-48 * time.Hour)},
				{ID: "PER-004", Titulo: "sin sesión", Estado: "backlog", Actualizada: t0},
			},
		}},
		Sesiones: []agente.Sesion{
			// Dos sesiones de la misma tarjeta: cuenta la más reciente.
			{ID: "vieja", Tablero: "per", Tarjeta: "PER-001", Estado: agente.Idle, Desde: t0.Add(-time.Hour)},
			{ID: "nueva", Tablero: "per", Tarjeta: "PER-001", Estado: agente.Trabajando, Desde: t0},
			// Sin tarjeta: cada una es una fila, ubicada por workspace y repo.
			{ID: "suelta-trabaja", Workspace: "personal", Repo: "catalogo", Estado: agente.Trabajando, Desde: t0.Add(time.Minute)},
			{ID: "suelta-pide", Workspace: "personal", Estado: agente.TeNecesita, Motivo: "permiso", Desde: t0},
			{ID: "suelta-falla", Workspace: "nimbo", Estado: agente.Fallo, Desde: t0},
			{ID: "suelta-idle", Workspace: "personal", Estado: agente.Idle, Desde: t0},
			{ID: "suelta-preparando", Workspace: "personal", Estado: agente.Preparando, Desde: t0},
			{ID: "suelta-terminada", Workspace: "personal", Estado: agente.Terminada, Desde: t0}, // no pide nada: no sale
			// De una tarjeta que esta foto no tiene: se ve igual, sin la tarjeta.
			{ID: "huerfana", Tablero: "otro", Tarjeta: "X-9", Workspace: "x", Estado: agente.Idle, Desde: t0},
		},
	}
	m := ArmarMesa([]orquestador.Host{h}, ahora)

	if got := idsMesa(m.TeNecesitan); got != "suelta-pide,suelta-falla" && got != "suelta-falla,suelta-pide" {
		t.Errorf("te necesitan: %s", got)
	}
	if got := idsMesa(m.Trabajando); got != "suelta-trabaja,nueva,suelta-preparando" && got != "suelta-trabaja,suelta-preparando,nueva" {
		t.Errorf("trabajando (la más reciente primero): %s", got)
	}
	if got := idsMesa(m.Idle); !strings.Contains(got, "suelta-idle") || !strings.Contains(got, "huerfana") || strings.Contains(got, "vieja") {
		t.Errorf("idle: %s", got)
	}
	if got := idsMesa(m.HechoHoy); got != "PER-002" {
		t.Errorf("hecho hoy: %s", got)
	}
	for _, c := range [][]FilaMesa{m.TeNecesitan, m.Trabajando, m.Idle} {
		for _, f := range c {
			if f.Agente == nil {
				t.Fatalf("toda fila de estado lleva su agente: %+v", f)
			}
			sinTarjeta := f.Agente.Tarjeta == ""
			if sinTarjeta && (f.Tarjeta != nil || f.Tablero != "") {
				t.Errorf("la sesión %s no tiene tarjeta: %+v", f.Agente.ID, f)
			}
			if sinTarjeta && f.Workspace == "" {
				t.Errorf("la sesión %s debe llevar su workspace: %+v", f.Agente.ID, f)
			}
		}
	}
	for _, f := range m.Trabajando {
		if f.Agente.ID == "nueva" && (f.Tarjeta == nil || f.Tarjeta.ID != "PER-001" || f.Tablero != "per") {
			t.Errorf("una sesión con tarjeta lleva su tarjeta: %+v", f)
		}
	}
	if m.Contadores["te_necesitan"] != 2 || m.Contadores["trabajando"] != 3 || m.Contadores["idle"] != 2 || m.Contadores["hecho_hoy"] != 1 {
		t.Errorf("contadores: %v", m.Contadores)
	}

	// El JSON de una sesión sin tarjeta no trae "tarjeta" (la UI la distingue por su ausencia).
	b, _ := json.Marshal(m.TeNecesitan[0])
	var claves map[string]json.RawMessage
	_ = json.Unmarshal(b, &claves)
	if _, hay := claves["tarjeta"]; hay || claves["workspace"] == nil || claves["agente"] == nil {
		t.Errorf("sin tarjeta no se serializa la tarjeta y sí el workspace y el agente: %s", b)
	}
}

func TestMesaHostDormidoEnGris(t *testing.T) {
	ahora := time.Now()
	h := orquestador.Host{Host: "empresa", Estado: orquestador.Dormido, Visto: ahora.Add(-time.Hour),
		Sesiones: []agente.Sesion{{ID: "s", Workspace: "nimbo", Estado: agente.Idle, Desde: ahora}}}
	m := ArmarMesa([]orquestador.Host{h}, ahora)
	if len(m.Idle) != 1 || !m.Idle[0].Gris || m.Idle[0].Workspace != "nimbo" {
		t.Fatalf("%+v", m.Idle)
	}
}
