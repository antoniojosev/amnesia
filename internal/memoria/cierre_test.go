package memoria

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/antoniojosev/amnesia/internal/domain"
)

func turnosDePrueba(n int, largo int) []domain.Turno {
	var ts []domain.Turno
	for i := 1; i <= n; i++ {
		ts = append(ts, domain.Turno{
			Sesion: "s1", N: i,
			Prompt:    fmt.Sprintf("PROMPT%02d %s", i, strings.Repeat("p", largo)),
			Respuesta: fmt.Sprintf("RESPUESTA%02d %s", i, strings.Repeat("r", largo)),
		})
	}
	return ts
}

func TestResumirTurnosTodoCabeSeMandaEntero(t *testing.T) {
	ts := turnosDePrueba(3, 20)
	ts[1].Archivos = []string{"a.go", "b.go"}
	got := ResumirTurnos(ts, 40<<10)
	for _, quiero := range []string{"## Turno 1", "PROMPT02", "RESPUESTA03", "Archivos: a.go, b.go"} {
		if !strings.Contains(got, quiero) {
			t.Errorf("falta %q en:\n%s", quiero, got)
		}
	}
	if strings.Contains(got, "intermedios") {
		t.Errorf("no hay nada que comprimir:\n%s", got)
	}
	if ResumirTurnos(nil, 100) != "" || ResumirTurnos(ts, 0) != "" {
		t.Error("sin turnos o sin presupuesto no hay resumen")
	}
}

func TestResumirTurnosSesionLargaConservaCabezaYColaYComprimeElMedio(t *testing.T) {
	ts := turnosDePrueba(30, 3000) // ≈ 180 KB en bruto
	const presupuesto = 40 << 10
	got := ResumirTurnos(ts, presupuesto)
	if len(got) > presupuesto {
		t.Fatalf("supera el presupuesto: %d > %d", len(got), presupuesto)
	}
	if !utf8.ValidString(got) {
		t.Fatal("cortó un carácter por la mitad")
	}
	// Cabeza y cola con respuesta; el medio, solo lo que pidió la persona.
	for _, n := range []int{1, 2, 3, 26, 27, 28, 29, 30} {
		if !strings.Contains(got, fmt.Sprintf("RESPUESTA%02d", n)) {
			t.Errorf("el turno %d debe ir completo", n)
		}
	}
	for _, n := range []int{4, 10, 20, 25} {
		if strings.Contains(got, fmt.Sprintf("RESPUESTA%02d", n)) {
			t.Errorf("el turno %d es del medio: sin respuesta", n)
		}
		if !strings.Contains(got, fmt.Sprintf("%d. PROMPT%02d", n, n)) {
			t.Errorf("el turno %d debe aparecer como línea", n)
		}
	}
	if !strings.Contains(got, "Turnos intermedios") {
		t.Error("falta el rótulo del medio")
	}
}

func TestResumirTurnosOmiteTurnosDelMedioSiNoCaben(t *testing.T) {
	ts := turnosDePrueba(400, 200)
	got := ResumirTurnos(ts, 8<<10)
	if len(got) > 8<<10 {
		t.Fatalf("supera el presupuesto: %d", len(got))
	}
	if !strings.Contains(got, "turnos más omitidos") {
		t.Errorf("debe avisar los omitidos:\n%s", got[:min(len(got), 600)])
	}
	if !strings.Contains(got, "RESPUESTA400") || !strings.Contains(got, "RESPUESTA01") {
		t.Error("primer y último turno completos")
	}
}

func TestResumirTurnosNuncaSuperaElPresupuestoNiPartePalabrasMultibyte(t *testing.T) {
	var ts []domain.Turno
	for i := 1; i <= 12; i++ {
		ts = append(ts, domain.Turno{Sesion: "s", N: i, Prompt: strings.Repeat("ñandú ", 400), Respuesta: strings.Repeat("áéíóú ", 400)})
	}
	for _, p := range []int{200, 1000, 5000, 20000} {
		got := ResumirTurnos(ts, p)
		if len(got) > p || !utf8.ValidString(got) {
			t.Errorf("presupuesto %d: %d bytes, válido=%v", p, len(got), utf8.ValidString(got))
		}
	}
}

func TestResumenTurnosYAuxiliaresDelCierre(t *testing.T) {
	s, ctx := nuevoServicio(t), context.Background()
	for i := 1; i <= 3; i++ {
		_, _, _ = s.RegistrarTurno(ctx, "personal", "s1", fmt.Sprintf("pedido %d", i))
		_, _, _ = s.CompletarTurno(ctx, "personal", "s1", fmt.Sprintf("hecho %d", i))
	}
	r, err := s.ResumenTurnos(ctx, "personal", "s1", 4096)
	if err != nil || !strings.Contains(r, "pedido 2") || !strings.Contains(r, "hecho 3") {
		t.Fatalf("resumen: %q %v", r, err)
	}
	if r, _ := s.ResumenTurnos(ctx, "personal", "otra", 4096); r != "" {
		t.Fatalf("sesión sin turnos: %q", r)
	}

	mem, _ := s.Almacenes.De("personal")
	_ = mem.GuardarSesion(ctx, domain.Sesion{ID: "s1", Workspace: "personal", Herramienta: domain.HerramientaClaude, Origen: domain.OrigenAmnesia, Inicio: s.ahora()})
	if ok, err := s.ParaCerrar(ctx, "personal", "s1"); err != nil || !ok {
		t.Fatalf("con turnos y sin cierre espera cierre: %v %v", ok, err)
	}
	if ok, _ := s.ParaCerrar(ctx, "personal", "desconocida"); ok {
		t.Fatal("una sesión que la memoria no conoce no se cierra")
	}
	if err := s.FijarCierre(ctx, "personal", "s1", domain.CierrePendiente, ""); err != nil {
		t.Fatal(err)
	}
	if ok, _ := s.ParaCerrar(ctx, "personal", "s1"); ok {
		t.Fatal("con cierre pendiente no se vuelve a pedir")
	}
	if err := s.FijarCierre(ctx, "personal", "nada", domain.CierreHecho, "x"); err != nil {
		t.Fatalf("sesión desconocida no es error: %v", err)
	}

	_ = mem.GuardarHilo(ctx, domain.Hilo{ID: "h1", Workspace: "personal", Nombre: "checkout", Repos: []string{"catalogo"}, Estado: domain.HiloAbierto, Creado: s.ahora()})
	_ = mem.GuardarHilo(ctx, domain.Hilo{ID: "h2", Workspace: "personal", Nombre: "otro repo", Repos: []string{"api"}, Estado: domain.HiloAbierto, Creado: s.ahora()})
	_ = mem.GuardarHilo(ctx, domain.Hilo{ID: "h3", Workspace: "personal", Nombre: "general", Estado: domain.HiloAbierto, Creado: s.ahora()})
	_ = mem.GuardarHilo(ctx, domain.Hilo{ID: "h4", Workspace: "personal", Nombre: "viejo", Estado: domain.HiloCerrado, Creado: s.ahora(), Cerrado: s.ahora()})
	hs, err := s.HilosAbiertos(ctx, "personal", "catalogo")
	if err != nil || len(hs) != 2 {
		t.Fatalf("hilos del repo (h1 y el general): %+v %v", hs, err)
	}
	if hs, _ := s.HilosAbiertos(ctx, "personal", ""); len(hs) != 3 {
		t.Fatalf("sin repo, todos los abiertos: %+v", hs)
	}

	if err := s.SugerirHilo(ctx, "personal", "s1", "h1"); err != nil {
		t.Fatal(err)
	}
	if v, ok, _ := mem.Meta(ctx, ClaveHiloSugerido("s1")); !ok || v != "h1" {
		t.Fatalf("sugerencia: %q %v", v, ok)
	}
}

// Una sesión con un cierre hecho que siguió conversando sin tocar código se
// vuelve a cerrar al terminar; si el cierre ya cubre todos sus turnos, no.
func TestParaCerrarTrasUnCierreAMitadDeCamino(t *testing.T) {
	s, ctx := nuevoServicio(t), context.Background()
	mem, _ := s.Almacenes.De("personal")
	_ = mem.GuardarSesion(ctx, domain.Sesion{ID: "s1", Workspace: "personal", Herramienta: domain.HerramientaClaude, Origen: domain.OrigenAmnesia, Inicio: s.ahora()})
	for _, p := range []string{"uno", "dos"} {
		_, _, _ = s.RegistrarTurno(ctx, "personal", "s1", p)
		_, _, _ = s.CompletarTurno(ctx, "personal", "s1", "ok "+p)
	}
	texto, ultimo, err := s.TurnosParaCierre(ctx, "personal", "s1", 4096)
	if err != nil || ultimo != 2 || !strings.Contains(texto, "dos") {
		t.Fatalf("turnos para el cierre: %q %d %v", texto, ultimo, err)
	}
	if _, u, _ := s.TurnosParaCierre(ctx, "personal", "nada", 100); u != 0 {
		t.Fatalf("sin turnos, último 0: %d", u)
	}

	// Cierre hecho sin anotar hasta dónde llegó (de antes de llevar la nota): se da por completo.
	_ = s.FijarCierre(ctx, "personal", "s1", domain.CierreHecho, "resumen")
	if ok, _ := s.ParaCerrar(ctx, "personal", "s1"); ok {
		t.Fatal("un cierre hecho sin nota de cobertura no se repite")
	}
	// Con la nota al día, tampoco.
	if err := s.MarcarCierreCubre(ctx, "personal", "s1", ultimo); err != nil {
		t.Fatal(err)
	}
	if ok, _ := s.ParaCerrar(ctx, "personal", "s1"); ok {
		t.Fatal("el cierre cubre el último turno")
	}
	// Siguió conversando: hay turnos que el resumen no vio.
	_, _, _ = s.RegistrarTurno(ctx, "personal", "s1", "tres")
	if ok, err := s.ParaCerrar(ctx, "personal", "s1"); err != nil || !ok {
		t.Fatalf("turnos posteriores al cierre: %v %v", ok, err)
	}
	// Un cierre fallido no se reintenta solo.
	_ = s.FijarCierre(ctx, "personal", "s1", domain.CierreFallido, "")
	if ok, _ := s.ParaCerrar(ctx, "personal", "s1"); ok {
		t.Fatal("un cierre fallido no se vuelve a pedir")
	}
}
