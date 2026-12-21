package domain

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// Un evento entorno.cambiado escrito antes de ampliar Entorno sigue leyéndose, y
// un Entorno que solo trae los cuatro campos de siempre no emite los nuevos.
func TestEntornoCompatibleConLaFormaAnterior(t *testing.T) {
	var p PayloadEntorno
	viejo := `{"entorno":{"tipo":"docker","slug":"ls-007","url":"http://x","estado":"creando"}}`
	if err := json.Unmarshal([]byte(viejo), &p); err != nil {
		t.Fatal(err)
	}
	if p.Entorno.Slug != "ls-007" || p.Entorno.Estado != "creando" || p.Entorno.App != nil || p.Entorno.Observados != nil {
		t.Fatalf("%+v", p.Entorno)
	}
	b, _ := json.Marshal(Entorno{Tipo: "docker", Slug: "ls-007", URL: "http://x", Estado: EntornoListo})
	if got := string(b); got != `{"tipo":"docker","slug":"ls-007","url":"http://x","estado":"listo"}` {
		t.Fatalf("no debe emitir campos vacíos: %s", got)
	}
}

func TestConObservados(t *testing.T) {
	ahora := time.Date(2026, 10, 12, 9, 0, 0, 0, time.UTC)
	web := func(p int) Miembro {
		return Miembro{Tipo: MiembroProceso, PID: p, Puertos: []int{p}, HTML: true, Paginas: []Pagina{{Puerto: p}}, Origen: OrigenTerminal}
	}

	vacio := Entorno{}.ConObservados(nil, ahora)
	if vacio.Estado != EntornoVacio || vacio.App != nil || !vacio.UltimaActiv.IsZero() {
		t.Fatalf("sin miembros: %+v", vacio)
	}

	e := Entorno{Estado: "creando"}.ConObservados([]Miembro{web(8000), web(5173), {Tipo: MiembroProceso, PID: 3, Origen: OrigenTerminal}}, ahora)
	if e.Estado != EntornoObservado || e.App == nil || e.App.Puerto != 5173 || e.App.URL != "http://localhost:5173" || !e.UltimaActiv.Equal(ahora) {
		t.Fatalf("con miembros: %+v", e)
	}

	// Lo que gobierna amnesia (listo, caído…) no lo pisa la observación, ni una app ya declarada.
	g := Entorno{Estado: EntornoListo, App: &App{Puerto: 3000, URL: "http://localhost:3000"}}.ConObservados([]Miembro{web(5173)}, ahora)
	if g.Estado != EntornoListo || g.App.Puerto != 3000 {
		t.Fatalf("no debe pisar lo declarado: %+v", g)
	}
	// ConObservados trabaja sobre una copia.
	base := Entorno{}
	base.ConObservados([]Miembro{web(1)}, ahora)
	if base.Observados != nil {
		t.Fatal("modificó el original")
	}
}

func TestOrdenarMiembros(t *testing.T) {
	ms := []Miembro{
		{Origen: OrigenPuerto, PID: 1}, {Origen: OrigenEtiqueta, Contenedor: "b"}, {Origen: OrigenWorktree, PID: 9},
		{Origen: OrigenTerminal, PID: 7}, {Origen: OrigenTerminal, PID: 2}, {Origen: OrigenEtiqueta, Contenedor: "a"},
		{Origen: OrigenDueno, PID: 3},
	}
	OrdenarMiembros(ms)
	var got []string
	for _, m := range ms {
		got = append(got, m.Origen)
	}
	if strings.Join(got, ",") != "terminal,terminal,worktree,etiqueta,etiqueta,puerto,dueno" || ms[0].PID != 2 || ms[3].Contenedor != "a" {
		t.Fatalf("%+v", ms)
	}
}

func TestMiembroConDuenoEnElJSON(t *testing.T) {
	// Lo que pm atribuye viaja con la forma «dueno» / «unidad»; sin atribución no aparece.
	b, _ := json.Marshal(Miembro{Tipo: MiembroProceso, PID: 1, Origen: OrigenDueno, Dueño: "amnesia.ws.T-1", Unidad: "api-t-1-ab"})
	for _, want := range []string{`"dueno":"amnesia.ws.T-1"`, `"unidad":"api-t-1-ab"`, `"origen":"dueno"`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("falta %s en %s", want, b)
		}
	}
	b, _ = json.Marshal(Miembro{Tipo: MiembroProceso, PID: 1, Origen: OrigenTerminal})
	if strings.Contains(string(b), "dueno") || strings.Contains(string(b), "unidad") {
		t.Errorf("sin atribución no deben aparecer: %s", b)
	}
}

// El motivo y las acciones son campos nuevos y opcionales: un evento viejo se
// lee igual y un Entorno sin ellos no los emite. El motivo de un entorno vacío
// no sobrevive a la observación (no hay nada de lo que dar razón).
func TestEntornoMotivoYAcciones(t *testing.T) {
	b, _ := json.Marshal(Entorno{Slug: "per-001", Estado: EntornoCaido, Motivo: "falta la base", Acciones: []string{"Sembrar"}})
	if got := string(b); got != `{"slug":"per-001","estado":"caido","motivo":"falta la base","acciones":["Sembrar"]}` {
		t.Fatalf("%s", got)
	}
	var viejo Entorno
	if err := json.Unmarshal([]byte(`{"slug":"x","estado":"listo"}`), &viejo); err != nil || viejo.Motivo != "" || viejo.Acciones != nil {
		t.Fatalf("%v %+v", err, viejo)
	}

	ahora := time.Date(2026, 10, 12, 9, 0, 0, 0, time.UTC)
	huerfano := Entorno{Estado: EntornoObservado, Motivo: "El daemon se reinició"}
	if e := huerfano.ConObservados(nil, ahora); e.Estado != EntornoVacio || e.Motivo != "" {
		t.Fatalf("sin nada corriendo no queda motivo: %+v", e)
	}
	if e := huerfano.ConObservados([]Miembro{{Tipo: MiembroProceso, PID: 1, Origen: OrigenWorktree}}, ahora); e.Estado != EntornoObservado || e.Motivo == "" {
		t.Fatalf("con algo corriendo se conserva: %+v", e)
	}
	if g := (Entorno{Estado: EntornoCaido, Motivo: "x"}).ConObservados(nil, ahora); g.Estado != EntornoCaido || g.Motivo != "x" {
		t.Fatalf("lo que gobierna amnesia no se toca: %+v", g)
	}
}

func TestEstadosDeAmnesia(t *testing.T) {
	for estado, quiero := range map[string][2]bool{
		"":                  {false, false},
		EntornoVacio:        {false, false},
		EntornoObservado:    {false, false},
		EntornoArrancando:   {true, true},
		EntornoListo:        {true, true},
		EntornoCaido:        {true, true},
		EntornoApagado:      {true, false},
		EntornoNoDisponible: {true, false},
	} {
		if got := EstadoDeAmnesia(estado); got != quiero[0] {
			t.Errorf("EstadoDeAmnesia(%q) = %v", estado, got)
		}
		if got := EstadoEnMarcha(estado); got != quiero[1] {
			t.Errorf("EstadoEnMarcha(%q) = %v", estado, got)
		}
	}
	if (Entorno{}).PuertosAsignados() != nil || len((Entorno{Puertos: &PuertosEntorno{Asignados: []int{1, 2}}}).PuertosAsignados()) != 2 {
		t.Error("PuertosAsignados")
	}
}
