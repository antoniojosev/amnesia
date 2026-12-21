package cierre

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/adapters/memstore"
	"github.com/antoniojosev/amnesia/internal/agente"
	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/hub"
	"github.com/antoniojosev/amnesia/internal/memoria"
)

type ejecutorFalso struct {
	res     Resultado
	err     error
	visto   Entrada
	llamas  int
	modelos []string // el modelo de cada llamada
	// fallan es cuántas llamadas fallan antes de dar res.
	fallan int
}

func (e *ejecutorFalso) Ejecutar(_ context.Context, en Entrada) (Resultado, error) {
	e.llamas++
	e.visto = en
	e.modelos = append(e.modelos, en.Modelo)
	if e.llamas <= e.fallan {
		return Resultado{}, errors.New("el cierre no cumple el esquema: falta el resumen")
	}
	return e.res, e.err
}

type fuenteFalsa struct{}

func (fuenteFalsa) Entorno(workspace, tablero, _ string) (string, []string, string, error) {
	if workspace == "" && tablero == "per" {
		workspace = "personal"
	}
	if workspace == "" {
		return "", nil, "", errors.New("sin workspace")
	}
	return workspace, []string{"X=1"}, "haiku", nil
}
func (fuenteFalsa) Diff(context.Context, string, string) (string, error) {
	return "+func Filtrar(estado string) {}", nil
}

func montar(t *testing.T, ej *ejecutorFalso) (*Worker, *app.Servicio, *agente.Registro, string) {
	t.Helper()
	ctx := context.Background()
	h, _ := hub.Abrir(ctx, hub.NewMemStore())
	svc := app.NuevoServicio(h)
	olga := domain.Autor{Tipo: domain.AutorPersona, ID: "olga"}
	_, _ = svc.NuevoTablero(ctx, "per", "PER", "Personal", []string{"olga"}, olga)
	tj, _ := svc.CrearTarjeta(ctx, "per", olga, app.NuevaTarjeta{Titulo: "Mapa", Spec: "Qué\nmapa\n\nHecho cuando\n- [ ] filtra por estado\n- [ ] radio"})
	_ = svc.Decidir(ctx, "per", tj.ID, olga, domain.PayloadDecision{Que: "Usar H3", PorQue: "DEC-012"})
	cola, err := Abrir(filepath.Join(t.TempDir(), "amnesia.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cola.Cerrar() })
	reg := agente.NuevoRegistro()
	reg.Registrar(agente.Sesion{ID: "s1", Tablero: "per", Tarjeta: tj.ID, Worktree: "/wt", Workspace: "personal", Repo: "mapa"})
	alm := &memstore.Almacenes{Dir: t.TempDir()}
	t.Cleanup(func() { _ = alm.Cerrar() })
	mem := &memoria.Servicio{Almacenes: alm, Reflejo: app.ReflejoHub{Svc: svc}}
	w := &Worker{Cola: cola, Svc: svc, Memoria: mem, Sesiones: reg, Ejecutor: ej, Fuente: fuenteFalsa{}, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Debounce: time.Hour}
	return w, svc, reg, tj.ID
}

// sesionEnMemoria da de alta la sesión en la memoria del workspace, con sus turnos.
func sesionEnMemoria(t *testing.T, w *Worker, se domain.Sesion, turnos ...string) {
	t.Helper()
	ctx := context.Background()
	if se.Herramienta == "" {
		se.Herramienta, se.Origen, se.Inicio = domain.HerramientaClaude, domain.OrigenAmnesia, time.Now()
	}
	mem, err := w.Memoria.Almacenes.De(se.Workspace)
	if err != nil {
		t.Fatal(err)
	}
	if err := mem.GuardarSesion(ctx, se); err != nil {
		t.Fatal(err)
	}
	for _, p := range turnos {
		if _, _, err := w.Memoria.RegistrarTurno(ctx, se.Workspace, se.ID, p); err != nil {
			t.Fatal(err)
		}
		if _, _, err := w.Memoria.CompletarTurno(ctx, se.Workspace, se.ID, "listo: "+p); err != nil {
			t.Fatal(err)
		}
	}
}

func TestCierreEscribeSinDuplicar(t *testing.T) {
	ej := &ejecutorFalso{}
	ej.res.Bitacora = []string{"Añadido filtro por estado"}
	ej.res.Decisiones = append(ej.res.Decisiones,
		Decision{Que: "usar  h3", PorQue: "repetida", Tema: "mapa/indice"},
		Decision{Que: "Filtrar en SQL", PorQue: "menos datos", Tema: "nuevo:mapa/filtros", Alternativas: []string{"filtrar en Go"}})
	ej.res.Problemas = []string{"falta índice"}
	ej.res.CasillasCumplidas = []int{1, 7}
	ej.res.Resumen = "Filtro hecho; falta el radio."
	w, svc, reg, id := montar(t, ej)

	// Sin tocar código no se encola.
	s, _ := reg.Obtener("s1")
	w.AlParar(s)
	if l, _ := w.Cola.Listar("", "", 10); len(l) != 0 {
		t.Fatal("sin Tocado no hay cierre")
	}
	reg.Actualizar("s1", func(x *agente.Sesion) { x.Tocado, x.UltimoMsg, x.Estado = true, "Hecho el filtro.", agente.Terminada })
	s, _ = reg.Obtener("s1")
	w.AlParar(s)
	if s2, _ := reg.Obtener("s1"); s2.Tocado {
		t.Fatal("tras encolar, Tocado se reinicia")
	}
	ts, err := w.Cola.Tomar(time.Now(), 5)
	if err != nil || len(ts) != 1 {
		t.Fatalf("SessionEnd encola para ya: %v %d", err, len(ts))
	}
	w.procesar(context.Background(), ts[0])

	if !strings.Contains(ej.visto.Tarjeta, "1. [ ] filtra por estado") || !strings.Contains(ej.visto.Tarjeta, "no las repitas") || ej.visto.UltimoMsg != "Hecho el filtro." || ej.visto.Modelo != "haiku" {
		t.Fatalf("entrada al modelo: %+v", ej.visto)
	}
	tj, _ := svc.Tarjeta("per", id)
	if len(tj.Bitacora) != 1 || len(tj.Decisiones) != 2 || len(tj.Problemas) != 1 || !tj.Spec[0].HechoCuando[0].Marcada || tj.Spec[0].HechoCuando[1].Marcada || tj.Cierre != domain.CierreHecho {
		t.Fatalf("tarjeta tras cierre: bit %d dec %d prob %d cierre %q", len(tj.Bitacora), len(tj.Decisiones), len(tj.Problemas), tj.Cierre)
	}
	if l, _ := w.Cola.Listar("per", id, 5); l[0].Estado != Hecho {
		t.Fatalf("estado en cola: %+v", l[0])
	}
}

func TestCierreReintentaYFalla(t *testing.T) {
	ej := &ejecutorFalso{err: errors.New("sin red")}
	w, svc, reg, id := montar(t, ej)
	reg.Actualizar("s1", func(x *agente.Sesion) { x.Tocado = true })
	s, _ := reg.Obtener("s1")
	if err := w.Cola.Encolar(Trabajo{Sesion: s.ID, Tablero: s.Tablero, Tarjeta: s.Tarjeta, Worktree: "/wt"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		ts, _ := w.Cola.Tomar(time.Now().Add(time.Hour*time.Duration(i+1)), 1)
		if len(ts) != 1 {
			t.Fatalf("intento %d: sin trabajo", i)
		}
		w.procesar(context.Background(), ts[0])
	}
	if ej.llamas != 3 {
		t.Fatalf("llamadas %d", ej.llamas)
	}
	tj, _ := svc.Tarjeta("per", id)
	if tj.Cierre != domain.CierreFallido {
		t.Fatalf("tras 3 fallos el cierre falla: %q", tj.Cierre)
	}
}

func TestSesionActivaPospone(t *testing.T) {
	ej := &ejecutorFalso{}
	w, _, reg, _ := montar(t, ej)
	reg.Actualizar("s1", func(x *agente.Sesion) { x.Estado = agente.Trabajando })
	_ = w.Cola.Encolar(Trabajo{Sesion: "s1", Tablero: "per", Tarjeta: "PER-001", Worktree: "/wt"}, time.Now())
	ts, _ := w.Cola.Tomar(time.Now(), 1)
	w.procesar(context.Background(), ts[0])
	if ej.llamas != 0 {
		t.Fatal("no se cierra una sesión que trabaja")
	}
	l, _ := w.Cola.Listar("", "", 5)
	if l[0].Estado != Pendiente || l[0].Intentos != 0 {
		t.Fatalf("pospuesto sin gastar intento: %+v", l[0])
	}
	// Encolar otra vez no duplica: pospone el pendiente.
	_ = w.Cola.Encolar(Trabajo{Sesion: "s1", Tablero: "per", Tarjeta: "PER-001", Worktree: "/wt", UltimoMsg: "nuevo"}, time.Now())
	if l, _ := w.Cola.Listar("", "", 5); len(l) != 1 {
		t.Fatalf("un pendiente por sesión: %d", len(l))
	}
}
