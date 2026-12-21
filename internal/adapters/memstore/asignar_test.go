package memstore

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/domain"
)

func TestAsignarHiloLlevaLasObservacionesDeLaSesion(t *testing.T) {
	ctx := context.Background()
	s := nuevo(t)
	for _, id := range []string{"a", "b"} {
		if err := s.GuardarSesion(ctx, ses(id)); err != nil {
			t.Fatal(err)
		}
	}
	oa := guardar(t, s, obs("de a", func(o *domain.Observacion) { o.Sesion = "a" }))
	ob := guardar(t, s, obs("de b", func(o *domain.Observacion) { o.Sesion = "b" }))

	se, n, err := s.AsignarHilo(ctx, "a", "checkout-1", time.Now())
	if err != nil || n != 1 || se.Hilo != "checkout-1" || se.ID != "a" {
		t.Fatalf("asignar: %+v %d %v", se, n, err)
	}
	if got, _ := s.Observacion(ctx, oa.ID); got.Hilo != "checkout-1" {
		t.Errorf("la observación de la sesión va al hilo: %+v", got)
	}
	if got, _ := s.Observacion(ctx, ob.ID); got.Hilo != "" {
		t.Errorf("la de otra sesión no se toca: %+v", got)
	}
	// Asignar al mismo hilo otra vez no cambia nada.
	if _, n, err := s.AsignarHilo(ctx, "a", "checkout-1", time.Now()); err != nil || n != 0 {
		t.Errorf("reasignar igual: %d %v", n, err)
	}
	// Vacío la saca del hilo, y a sus observaciones también.
	if se, n, err := s.AsignarHilo(ctx, "a", "", time.Now()); err != nil || n != 1 || se.Hilo != "" {
		t.Errorf("quitar: %+v %d %v", se, n, err)
	}
	if _, _, err := s.AsignarHilo(ctx, "no-existe", "x", time.Now()); !errors.Is(err, ErrNoEncontrado) {
		t.Errorf("sesión inexistente: %v", err)
	}
	// No pisa el fin ni el cierre de la sesión.
	_ = s.FijarCierre(ctx, "b", domain.CierreHecho, "listo")
	if se, _, _ := s.AsignarHilo(ctx, "b", "x", time.Now()); se.Cierre != domain.CierreHecho || se.Resumen != "listo" {
		t.Errorf("asignar conserva el cierre: %+v", se)
	}
}

func TestAsignarTarjetaDeUnHilo(t *testing.T) {
	ctx := context.Background()
	s := nuevo(t)
	enHilo := func(o *domain.Observacion) { o.Hilo = "h1" }
	_ = s.GuardarSesion(ctx, ses("s1", func(x *domain.Sesion) { x.Hilo = "h1" }))
	_ = s.GuardarSesion(ctx, ses("s2", func(x *domain.Sesion) { x.Hilo = "h1" }))
	_ = s.GuardarSesion(ctx, ses("s3", func(x *domain.Sesion) { x.Hilo = "h1"; x.Tablero, x.Tarjeta = "ls", "LS-9" })) // ya tiene tarjeta
	_ = s.GuardarSesion(ctx, ses("ajena", func(x *domain.Sesion) { x.Hilo = "h2" }))
	o1 := guardar(t, s, obs("del hilo", enHilo))
	o2 := guardar(t, s, obs("de una sesión del hilo sin hilo propio", func(o *domain.Observacion) { o.Sesion = "s2" }))
	o3 := guardar(t, s, obs("ya con tarjeta", enHilo, func(o *domain.Observacion) { o.Tarjeta = "LS-9" }))
	o4 := guardar(t, s, obs("de otro hilo", func(o *domain.Observacion) { o.Hilo = "h2"; o.Sesion = "ajena" }))

	tr, err := s.AsignarTarjeta(ctx, OrigenTarjeta{Hilo: "h1"}, "ls", "LS-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(tr.Sesiones) != 2 {
		t.Fatalf("solo las sesiones del hilo sin tarjeta: %+v", tr.Sesiones)
	}
	for _, se := range tr.Sesiones {
		if se.Tablero != "ls" || se.Tarjeta != "LS-1" || se.Validar() != nil {
			t.Errorf("sesión mal colgada: %+v", se)
		}
	}
	if len(tr.Observaciones) != 2 {
		t.Fatalf("la del hilo y la de su sesión: %+v", tr.Observaciones)
	}
	for _, id := range []string{o1.ID, o2.ID} {
		if got, _ := s.Observacion(ctx, id); got.Tarjeta != "LS-1" {
			t.Errorf("%s debía colgar de LS-1: %+v", id, got)
		}
	}
	if got, _ := s.Observacion(ctx, o3.ID); got.Tarjeta != "LS-9" {
		t.Errorf("lo que ya tiene tarjeta no se toca: %+v", got)
	}
	if got, _ := s.Observacion(ctx, o4.ID); got.Tarjeta != "" {
		t.Errorf("lo de otro hilo no se toca: %+v", got)
	}
	if got, _ := s.Sesion(ctx, "s3"); got.Tarjeta != "LS-9" {
		t.Errorf("la sesión con tarjeta se queda con la suya: %+v", got)
	}
}

func TestAsignarTarjetaDeUnaSesionYValidaciones(t *testing.T) {
	ctx := context.Background()
	s := nuevo(t)
	_ = s.GuardarSesion(ctx, ses("s1"))
	_ = s.GuardarSesion(ctx, ses("s2"))
	o1 := guardar(t, s, obs("de s1", func(o *domain.Observacion) { o.Sesion = "s1" }))
	o2 := guardar(t, s, obs("de s2", func(o *domain.Observacion) { o.Sesion = "s2" }))

	tr, err := s.AsignarTarjeta(ctx, OrigenTarjeta{Sesion: "s1"}, "ls", "LS-2")
	if err != nil || len(tr.Sesiones) != 1 || len(tr.Observaciones) != 1 || tr.Observaciones[0].ID != o1.ID {
		t.Fatalf("una sesión: %+v %v", tr, err)
	}
	if got, _ := s.Observacion(ctx, o2.ID); got.Tarjeta != "" {
		t.Errorf("otra sesión no se toca: %+v", got)
	}
	// Repetir no encuentra nada que traspasar.
	if tr, err := s.AsignarTarjeta(ctx, OrigenTarjeta{Sesion: "s1"}, "ls", "LS-3"); err != nil || len(tr.Sesiones)+len(tr.Observaciones) != 0 {
		t.Errorf("ya colgada: %+v %v", tr, err)
	}
	for _, malo := range []struct {
		o        OrigenTarjeta
		tab, tar string
	}{
		{OrigenTarjeta{}, "ls", "LS-1"},
		{OrigenTarjeta{Hilo: "h", Sesion: "s"}, "ls", "LS-1"},
		{OrigenTarjeta{Hilo: "h"}, "", "LS-1"},
		{OrigenTarjeta{Hilo: "h"}, "ls", ""},
	} {
		if _, err := s.AsignarTarjeta(ctx, malo.o, malo.tab, malo.tar); !errors.Is(err, domain.ErrMemoriaInvalida) {
			t.Errorf("%+v debía ser inválido: %v", malo, err)
		}
	}
}
