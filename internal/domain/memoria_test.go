package domain

import (
	"errors"
	"testing"
	"time"
)

var t0 = time.Date(2026, 10, 12, 9, 0, 0, 0, time.UTC)

func sesionValida() Sesion {
	return Sesion{ID: "s1", Workspace: "personal", Herramienta: HerramientaClaude, Origen: OrigenAmnesia, Inicio: t0}
}

func TestSesionValidar(t *testing.T) {
	if err := sesionValida().Validar(); err != nil {
		t.Fatalf("sesión válida: %v", err)
	}
	casos := map[string]func(*Sesion){
		"sin id":              func(s *Sesion) { s.ID = " " },
		"sin workspace":       func(s *Sesion) { s.Workspace = "" },
		"herramienta rara":    func(s *Sesion) { s.Herramienta = "vim" },
		"origen raro":         func(s *Sesion) { s.Origen = "" },
		"cierre raro":         func(s *Sesion) { s.Cierre = "quizá" },
		"tarjeta sin tablero": func(s *Sesion) { s.Tarjeta = "NUB-1" },
		"fin antes de inicio": func(s *Sesion) { s.Fin = t0.Add(-time.Minute) },
	}
	for nombre, mutar := range casos {
		s := sesionValida()
		mutar(&s)
		if err := s.Validar(); !errors.Is(err, ErrMemoriaInvalida) {
			t.Errorf("%s: esperaba ErrMemoriaInvalida, obtuve %v", nombre, err)
		}
	}
	// Sin tarjeta ni hilo es una sesión perfectamente válida (R1); con tarjeta, también.
	s := sesionValida()
	s.Tablero, s.Tarjeta, s.Fin, s.Cierre = "nub", "NUB-144", t0.Add(time.Hour), CierreFallido
	if err := s.Validar(); err != nil || s.Viva() {
		t.Fatalf("sesión con tarjeta terminada: err=%v viva=%v", err, s.Viva())
	}
}

func TestTurnoValidar(t *testing.T) {
	if err := (Turno{Sesion: "s1", N: 1}).Validar(); err != nil {
		t.Fatal(err)
	}
	if (Turno{N: 1}).Validar() == nil || (Turno{Sesion: "s1", N: 0}).Validar() == nil {
		t.Fatal("el turno necesita sesión y N ≥ 1")
	}
}

func TestObservacionNormalizarYValidar(t *testing.T) {
	o := Observacion{Workspace: "personal", Autor: AutorObsCierre, Tipo: ObsDecision, Titulo: "  Usar Binance Pay ", Texto: "\nPor comisión.\n", Tema: " Pagos / Webhook "}
	o.Normalizar(t0)
	if o.ID == "" || o.Estado != ObsVigente || !o.TS.Equal(t0) {
		t.Fatalf("valores por omisión: %+v", o)
	}
	if o.Titulo != "Usar Binance Pay" || o.Texto != "Por comisión." || o.Tema != "pagos/webhook" {
		t.Fatalf("normalización: %+v", o)
	}
	if err := o.Validar(); err != nil {
		t.Fatal(err)
	}
	// Lo ya fijado no se pisa.
	fija := Observacion{ID: "x", Estado: ObsArchivada, TS: t0.Add(time.Hour)}
	fija.Normalizar(t0)
	if fija.ID != "x" || fija.Estado != ObsArchivada || !fija.TS.Equal(t0.Add(time.Hour)) {
		t.Fatalf("Normalizar pisó valores fijados: %+v", fija)
	}

	casos := map[string]func(*Observacion){
		"sin workspace":     func(o *Observacion) { o.Workspace = "" },
		"autor vacío":       func(o *Observacion) { o.Autor = "" },
		"autor inventado":   func(o *Observacion) { o.Autor = "robot" },
		"agente sin sesión": func(o *Observacion) { o.Autor = "agente:" },
		"tipo raro":         func(o *Observacion) { o.Tipo = "chisme" },
		"estado raro":       func(o *Observacion) { o.Estado = "borrada" },
		"sin título":        func(o *Observacion) { o.Titulo = "" },
		"se reemplaza sola": func(o *Observacion) { o.Reemplaza = o.ID },
	}
	for nombre, mutar := range casos {
		x := o
		mutar(&x)
		if err := x.Validar(); !errors.Is(err, ErrMemoriaInvalida) {
			t.Errorf("%s: esperaba ErrMemoriaInvalida, obtuve %v", nombre, err)
		}
	}
	for _, a := range []string{AutorObsPersona, AutorObsCierre, AutorObsCommit, AutorObsImport, AutorObsAgente("s1")} {
		if !AutorObsValido(a) {
			t.Errorf("autor %q debería ser válido", a)
		}
	}
	if AutorObsAgente("abc") != "agente:abc" {
		t.Fatal("formato del autor agente")
	}
}

func TestTiposYEstadosObs(t *testing.T) {
	if len(TiposObs()) != 6 {
		t.Fatalf("tipos: %v", TiposObs())
	}
	for _, x := range TiposObs() {
		if !x.Valido() {
			t.Errorf("%q", x)
		}
	}
	if TipoObs("").Valido() || EstadoObs("").Valido() {
		t.Fatal("vacío no es válido")
	}
	for _, e := range []EstadoObs{ObsVigente, ObsReemplazada, ObsArchivada} {
		if !e.Valido() {
			t.Errorf("%q", e)
		}
	}
}

func TestNormalizarTema(t *testing.T) {
	for in, quiero := range map[string]string{
		"":                  "",
		"  ":                "",
		"Pagos":             "pagos",
		"pagos/webhook":     "pagos/webhook",
		" Pagos /  Webhook": "pagos/webhook",
		"/pagos/":           "pagos",
	} {
		if got := NormalizarTema(in); got != quiero {
			t.Errorf("NormalizarTema(%q) = %q, quería %q", in, got, quiero)
		}
	}
}

func TestHiloValidar(t *testing.T) {
	h := Hilo{ID: "h1", Workspace: "personal", Nombre: "checkout", Estado: HiloAbierto, Creado: t0}
	if err := h.Validar(); err != nil {
		t.Fatal(err)
	}
	h.Estado, h.Cerrado = HiloCerrado, t0.Add(time.Hour)
	if err := h.Validar(); err != nil {
		t.Fatal(err)
	}
	for nombre, mutar := range map[string]func(*Hilo){
		"sin id":             func(h *Hilo) { h.ID = "" },
		"sin workspace":      func(h *Hilo) { h.Workspace = "" },
		"sin nombre":         func(h *Hilo) { h.Nombre = " " },
		"estado raro":        func(h *Hilo) { h.Estado = "pausado" },
		"abierto con cierre": func(h *Hilo) { h.Estado = HiloAbierto },
	} {
		x := h
		mutar(&x)
		if err := x.Validar(); !errors.Is(err, ErrMemoriaInvalida) {
			t.Errorf("%s: %v", nombre, err)
		}
	}
}

func TestSesionDesdeTarjeta(t *testing.T) {
	tj := Tarjeta{ID: "LS-001", Tablero: "ls", Sesiones: []SesionTarjeta{
		{Agente: "claude", ID: "s1", Host: "ubuntu", Terminal: "t1", Inicio: t0, Fin: t0.Add(time.Hour), Resultado: "terminada"},
		{Agente: "aider", ID: "s2", Inicio: t0.Add(2 * time.Hour)},
	}}
	ss := SesionesDeTarjeta("personal", tj)
	if len(ss) != 2 {
		t.Fatalf("sesiones: %+v", ss)
	}
	a, b := ss[0], ss[1]
	if a.ID != "s1" || a.Workspace != "personal" || a.Tablero != "ls" || a.Tarjeta != "LS-001" || a.Host != "ubuntu" ||
		a.Terminal != "t1" || a.Herramienta != HerramientaClaude || a.Origen != OrigenAmnesia || a.Resultado != "terminada" ||
		!a.Inicio.Equal(t0) || !a.Fin.Equal(t0.Add(time.Hour)) {
		t.Fatalf("s1: %+v", a)
	}
	if b.Herramienta != HerramientaOtra || !b.Viva() {
		t.Fatalf("agente desconocido → otra, sin fin → viva: %+v", b)
	}
	for _, s := range ss {
		if err := s.Validar(); err != nil {
			t.Errorf("la sesión sembrada debe ser válida: %v", err)
		}
	}
}
