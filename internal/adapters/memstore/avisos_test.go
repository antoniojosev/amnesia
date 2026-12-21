package memstore

import (
	"context"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/domain"
)

func aviso(id, sesion, clave string, mutar ...func(*domain.AvisoCanal)) domain.AvisoCanal {
	a := domain.AvisoCanal{ID: id, Sesion: sesion, Tipo: domain.AvisoTipoSpec, Clave: clave,
		Prioridad: domain.PrioridadNormal, Resumen: "cambió " + clave, Ref: "ACME-1", Fecha: t0}
	for _, m := range mutar {
		m(&a)
	}
	return a
}

func TestAvisosGuardarYLeerPendientes(t *testing.T) {
	s, ctx := nuevo(t), context.Background()
	a := aviso("a1", "s1", "spec", func(a *domain.AvisoCanal) { a.Cuenta, a.Datos = 2, "v3" })
	if err := s.GuardarAvisoCanal(ctx, a); err != nil {
		t.Fatal(err)
	}
	if err := s.GuardarAvisoCanal(ctx, aviso("a2", "s1", "columna", func(a *domain.AvisoCanal) { a.Fecha = t0.Add(time.Minute) })); err != nil {
		t.Fatal(err)
	}
	if err := s.GuardarAvisoCanal(ctx, aviso("b1", "s2", "spec")); err != nil {
		t.Fatal(err)
	}
	ps, err := s.AvisosPendientes(ctx, "s1")
	if err != nil || len(ps) != 2 || ps[0].ID != "a1" || ps[1].ID != "a2" {
		t.Fatalf("pendientes de s1: %+v err=%v", ps, err)
	}
	if ps[0].Cuenta != 2 || ps[0].Datos != "v3" || ps[0].Ref != "ACME-1" || !ps[0].Fecha.Equal(t0) || ps[0].Prioridad != domain.PrioridadNormal {
		t.Fatalf("se guarda y se lee igual: %+v", ps[0])
	}
	if ps[1].Cuenta != 1 {
		t.Fatalf("sin cuenta se guarda 1: %+v", ps[1])
	}
	// Un aviso solo es de su sesión.
	if ps, _ := s.AvisosPendientes(ctx, "s3"); len(ps) != 0 {
		t.Fatalf("s3 no tiene avisos: %+v", ps)
	}
	// Reemplaza por id.
	a.Resumen = "otro texto"
	if err := s.GuardarAvisoCanal(ctx, a); err != nil {
		t.Fatal(err)
	}
	if ps, _ := s.AvisosPendientes(ctx, "s1"); len(ps) != 2 || ps[0].Resumen != "otro texto" {
		t.Fatalf("reemplazo: %+v", ps)
	}
}

func TestAvisosValidaAlGuardar(t *testing.T) {
	s, ctx := nuevo(t), context.Background()
	for nombre, a := range map[string]domain.AvisoCanal{
		"sin id":        aviso("", "s1", "spec"),
		"sin sesión":    aviso("a", "", "spec"),
		"sin clave":     aviso("a", "s1", ""),
		"sin resumen":   aviso("a", "s1", "spec", func(a *domain.AvisoCanal) { a.Resumen = " " }),
		"prioridad mal": aviso("a", "s1", "spec", func(a *domain.AvisoCanal) { a.Prioridad = "urgente" }),
	} {
		if err := s.GuardarAvisoCanal(ctx, a); err == nil {
			t.Errorf("%s debe rechazarse", nombre)
		}
	}
}

func TestAvisoPendientePorClave(t *testing.T) {
	s, ctx := nuevo(t), context.Background()
	_ = s.GuardarAvisoCanal(ctx, aviso("a1", "s1", "spec"))
	_ = s.GuardarAvisoCanal(ctx, aviso("a2", "s1", "columna"))
	if a, ok, err := s.AvisoPendientePorClave(ctx, "s1", "spec"); err != nil || !ok || a.ID != "a1" {
		t.Fatalf("%+v %v %v", a, ok, err)
	}
	if _, ok, _ := s.AvisoPendientePorClave(ctx, "s2", "spec"); ok {
		t.Fatal("otra sesión no ve el aviso")
	}
	if n, err := s.MarcarAvisosEntregados(ctx, "s1", []string{"a1"}, t0, false); err != nil || n != 1 {
		t.Fatalf("marcar: %d %v", n, err)
	}
	if _, ok, _ := s.AvisoPendientePorClave(ctx, "s1", "spec"); ok {
		t.Fatal("un aviso entregado ya no está pendiente")
	}
	if a, ok, _ := s.UltimoAvisoEntregadoPorClave(ctx, "s1", "spec"); !ok || a.ID != "a1" || a.Entregado.IsZero() {
		t.Fatalf("último entregado: %+v %v", a, ok)
	}
	_ = s.GuardarAvisoCanal(ctx, aviso("a2", "s1", "spec", func(a *domain.AvisoCanal) { a.Fecha = t0.Add(time.Minute) }))
	_, _ = s.MarcarAvisosEntregados(ctx, "s1", []string{"a2"}, t0.Add(time.Minute), true)
	if a, ok, _ := s.UltimoAvisoEntregadoPorClave(ctx, "s1", "spec"); !ok || a.ID != "a2" || !a.Resumido {
		t.Fatalf("uno resumido también cuenta como entregado: %+v %v", a, ok)
	}
}

func TestMarcarEntregadosSoloLoPendienteYDeLaSesion(t *testing.T) {
	s, ctx := nuevo(t), context.Background()
	_ = s.GuardarAvisoCanal(ctx, aviso("a1", "s1", "spec"))
	_ = s.GuardarAvisoCanal(ctx, aviso("b1", "s2", "spec"))
	// Los ids de otra sesión no se tocan.
	if n, _ := s.MarcarAvisosEntregados(ctx, "s1", []string{"b1", "no-existe"}, t0, false); n != 0 {
		t.Fatalf("no debe marcar lo ajeno: %d", n)
	}
	if ps, _ := s.AvisosPendientes(ctx, "s2"); len(ps) != 1 {
		t.Fatalf("el aviso de s2 sigue pendiente: %+v", ps)
	}
	if n, _ := s.MarcarAvisosEntregados(ctx, "s1", []string{"a1"}, t0, false); n != 1 {
		t.Fatalf("n=%d", n)
	}
	// Repetir no cambia nada (ni mueve la fecha de entrega).
	if n, _ := s.MarcarAvisosEntregados(ctx, "s1", []string{"a1"}, t0.Add(time.Hour), false); n != 0 {
		t.Fatalf("marcar dos veces: %d", n)
	}
	as, _ := s.AvisosDesde(ctx, "s1", t0, 0)
	if len(as) != 1 || !as[0].Entregado.Equal(t0) {
		t.Fatalf("%+v", as)
	}
	if n, err := s.MarcarAvisosEntregados(ctx, " ", []string{"a1"}, t0, false); err != nil || n != 0 {
		t.Fatalf("sesión vacía: %d %v", n, err)
	}
}

func TestContarEntregadosNoCuentaLosResumidos(t *testing.T) {
	s, ctx := nuevo(t), context.Background()
	for _, id := range []string{"a1", "a2", "a3", "a4"} {
		_ = s.GuardarAvisoCanal(ctx, aviso(id, "s1", id))
	}
	_, _ = s.MarcarAvisosEntregados(ctx, "s1", []string{"a1"}, t0, false)
	_, _ = s.MarcarAvisosEntregados(ctx, "s1", []string{"a2"}, t0.Add(30*time.Minute), false)
	_, _ = s.MarcarAvisosEntregados(ctx, "s1", []string{"a3"}, t0.Add(30*time.Minute), true) // resumido
	if n, err := s.ContarAvisosEntregados(ctx, "s1", t0); err != nil || n != 2 {
		t.Fatalf("desde el inicio: %d %v", n, err)
	}
	if n, _ := s.ContarAvisosEntregados(ctx, "s1", t0.Add(time.Minute)); n != 1 {
		t.Fatalf("lo anterior a la ventana no cuenta: %d", n)
	}
	if n, _ := s.ContarAvisosEntregados(ctx, "s2", t0); n != 0 {
		t.Fatalf("otra sesión: %d", n)
	}
}

// La salida que una persona manda a propósito va fuera del presupuesto: no gasta la cuota de la hora.
func TestContarEntregadosNoCuentaLaSalidaMandada(t *testing.T) {
	s, ctx := nuevo(t), context.Background()
	_ = s.GuardarAvisoCanal(ctx, aviso("a1", "s1", "spec"))
	_ = s.GuardarAvisoCanal(ctx, aviso("m1", "s1", "terminal:sh-1", func(a *domain.AvisoCanal) {
		a.Tipo, a.Datos = domain.AvisoTipoMandado, `{"mandado":true,"salida":"$ make test"}`
	}))
	_, _ = s.MarcarAvisosEntregados(ctx, "s1", []string{"a1", "m1"}, t0, false)
	if n, err := s.ContarAvisosEntregados(ctx, "s1", t0); err != nil || n != 1 {
		t.Fatalf("solo el aviso normal gasta cuota: %d %v", n, err)
	}
	as, _ := s.AvisosDesde(ctx, "s1", t0, 0)
	var m domain.AvisoCanal
	for _, a := range as {
		if a.ID == "m1" {
			m = a
		}
	}
	if m.Tipo != domain.AvisoTipoMandado || m.Datos != `{"mandado":true,"salida":"$ make test"}` {
		t.Fatalf("el mandado se guarda y se lee igual: %+v", m)
	}
}

func TestDescartarYDesde(t *testing.T) {
	s, ctx := nuevo(t), context.Background()
	_ = s.GuardarAvisoCanal(ctx, aviso("a1", "s1", "spec"))
	_ = s.GuardarAvisoCanal(ctx, aviso("a2", "s1", "columna", func(a *domain.AvisoCanal) { a.Fecha = t0.Add(time.Hour) }))
	if n, _ := s.DescartarAvisos(ctx, "s1", []string{"a1"}); n != 1 {
		t.Fatalf("n=%d", n)
	}
	if ps, _ := s.AvisosPendientes(ctx, "s1"); len(ps) != 1 || ps[0].ID != "a2" {
		t.Fatalf("lo descartado ya no está pendiente: %+v", ps)
	}
	if as, _ := s.AvisosDesde(ctx, "s1", t0, 0); len(as) != 1 || as[0].ID != "a2" {
		t.Fatalf("el historial no trae lo descartado: %+v", as)
	}
	if as, _ := s.AvisosDesde(ctx, "s1", t0.Add(time.Minute), 0); len(as) != 1 {
		t.Fatalf("desde: %+v", as)
	}
	if as, _ := s.AvisosDesde(ctx, "s1", t0.Add(2*time.Hour), 0); len(as) != 0 {
		t.Fatalf("desde en el futuro: %+v", as)
	}
	if as, _ := s.AvisosDesde(ctx, "s1", t0, 1); len(as) != 1 || as[0].ID != "a2" {
		t.Fatalf("con límite, los más nuevos: %+v", as)
	}
	_ = s.GuardarAvisoCanal(ctx, aviso("a0", "s1", "viejo", func(a *domain.AvisoCanal) { a.Fecha = t0.Add(10 * time.Minute) }))
	_ = s.GuardarAvisoCanal(ctx, aviso("a3", "s1", "otro", func(a *domain.AvisoCanal) { a.Fecha = t0.Add(30 * time.Minute) }))
	if as, _ := s.AvisosDesde(ctx, "s1", t0, 2); len(as) != 2 || as[0].ID != "a3" || as[1].ID != "a2" {
		t.Fatalf("los más nuevos, del más antiguo al más nuevo: %+v", as)
	}
}

func TestPurgarAvisos(t *testing.T) {
	s, ctx := nuevo(t), context.Background()
	_ = s.GuardarAvisoCanal(ctx, aviso("viejo-entregado", "s1", "a"))
	_ = s.GuardarAvisoCanal(ctx, aviso("viejo-descartado", "s1", "b"))
	_ = s.GuardarAvisoCanal(ctx, aviso("viejo-pendiente", "s1", "c"))
	_ = s.GuardarAvisoCanal(ctx, aviso("nuevo", "s1", "d", func(a *domain.AvisoCanal) { a.Fecha = t0.Add(48 * time.Hour) }))
	_, _ = s.MarcarAvisosEntregados(ctx, "s1", []string{"viejo-entregado"}, t0, false)
	_, _ = s.DescartarAvisos(ctx, "s1", []string{"viejo-descartado"})
	n, err := s.PurgarAvisos(ctx, t0.Add(24*time.Hour))
	if err != nil || n != 3 {
		t.Fatalf("purgar: %d %v", n, err)
	}
	// El pendiente viejo también se va (su sesión pudo morir sin darse de baja); el nuevo se queda.
	if ps, _ := s.AvisosPendientes(ctx, "s1"); len(ps) != 1 || ps[0].ID != "nuevo" {
		t.Fatalf("solo debe quedar el aviso reciente: %+v", ps)
	}
}
