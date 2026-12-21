package fakes

import (
	"context"
	"errors"
	"io"
	"testing"

	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/entorno/contratos"
)

var ctx = context.Background()

func TestDescubrirRegistraBusquedas(t *testing.T) {
	d := &Descubrir{Resultado: []domain.Miembro{{PID: 1}}}
	ms, err := d.Miembros(ctx, contratos.Busqueda{Etiqueta: "x"})
	if err != nil || len(ms) != 1 || d.Busquedas[0].Etiqueta != "x" {
		t.Fatalf("%v %v %v", ms, err, d.Busquedas)
	}
	ms[0].PID = 99 // no debe alterar el resultado guardado
	if d.Resultado[0].PID != 1 {
		t.Fatal("devolvió el mismo slice")
	}
	d.Err = errors.New("falla")
	if _, err := d.Miembros(ctx, contratos.Busqueda{}); err == nil {
		t.Fatal("quería el error")
	}
}

func TestEjecutarCicloDeVida(t *testing.T) {
	e := &Ejecutar{}
	u, err := e.Arrancar(ctx, contratos.Spec{Nombre: "web", Dueño: "amnesia/ws/PER-1"})
	if err != nil {
		t.Fatal(err)
	}
	if st, _ := e.Estado(ctx, u.ID); !st.Vivo {
		t.Fatal("debería estar vivo")
	}
	e.EscribirLog(u.ID, "hola mundo")
	r, _ := e.Logs(ctx, u.ID, 5)
	if b, _ := io.ReadAll(r); string(b) != "mundo" {
		t.Fatalf("log desde 5: %q", b)
	}
	if err := e.PararDueño(ctx, "amnesia/ws/PER-1"); err != nil {
		t.Fatal(err)
	}
	if st, _ := e.Estado(ctx, u.ID); st.Vivo {
		t.Fatal("PararDueño debía pararla")
	}
	if err := e.Parar(ctx, "nada"); !errors.Is(err, contratos.ErrNoEncontrado) {
		t.Fatalf("%v", err)
	}
}

func TestPuertosNuncaRepiteNiEntreDueños(t *testing.T) {
	p := &Puertos{Base: 30000}
	a, _ := p.Reservar(ctx, "a", 2, 30001)
	b, _ := p.Reservar(ctx, "b", 2, 30001) // el preferido ya está tomado
	vistos := map[int]bool{}
	for _, x := range append(a, b...) {
		if vistos[x] {
			t.Fatalf("repetido %d en %v %v", x, a, b)
		}
		vistos[x] = true
	}
	if a[0] != 30001 {
		t.Fatalf("debía dar el preferido: %v", a)
	}
	p.Liberar(ctx, "a")
	c, _ := p.Reservar(ctx, "c", 1, 30001)
	if c[0] != 30001 {
		t.Fatalf("liberado, vuelve a estar disponible: %v", c)
	}
	p.Publicar(ctx, "x.localhost", c[0])
	if p.Publicados["x.localhost"] != c[0] {
		t.Fatal("publicar")
	}
}

func TestErroresYSecretos(t *testing.T) {
	e := &Errores{Pendientes: map[string]contratos.ResumenErrores{"nub-1": {SinResolver: 2}}}
	if _, err := e.Resumen(ctx, "nub-1"); !errors.Is(err, contratos.ErrNoEncontrado) {
		t.Fatal("sin proyecto no hay resumen")
	}
	pr, _ := e.Proyecto(ctx, domain.Entorno{Slug: "nub-1"})
	if r, _ := e.Resumen(ctx, pr.ID); r.SinResolver != 2 {
		t.Fatalf("%+v", r)
	}
	if err := e.Borrar(ctx, pr.ID); err != nil {
		t.Fatal(err)
	}

	s := &Secretos{Vars: map[string]string{"K": "v"}}
	l, err := s.Compartir(ctx, map[string]string{"A": "1"}, contratos.OpcionesCompartir{})
	if err != nil {
		t.Fatal(err)
	}
	if v, _ := s.Traer(ctx, l.URL); v["A"] != "1" {
		t.Fatalf("%v", v)
	}
	s.NoCompartir = true
	if _, err := s.Compartir(ctx, nil, contratos.OpcionesCompartir{}); !errors.Is(err, contratos.ErrNoSoportado) {
		t.Fatalf("%v", err)
	}
	if v, _ := s.Cargar(ctx, contratos.Workspace{}); v["K"] != "v" {
		t.Fatalf("%v", v)
	}
}
