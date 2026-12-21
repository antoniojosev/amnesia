package gh

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
)

func ptr(s string) *string { return &s }

func TestArgs(t *testing.T) {
	R := []string{"-R", "acme/api"}
	con := func(a ...string) []string { return append(a, R...) }
	tabla := []struct {
		nombre string
		op     Operacion
		args   []string
	}{
		{"crear", Operacion{Tipo: OpCrear, Head: "fix/x", Base: "main", Titulo: "Arregla x", Cuerpo: "--draft no es opción"},
			[]string{"pr", "create", "--head=fix/x", "--base=main", "--title=Arregla x", "--body=--draft no es opción"}},
		{"crear borrador", Operacion{Tipo: OpCrear, Head: "fix/x", Base: "main", Titulo: "t", Borrador: true},
			[]string{"pr", "create", "--head=fix/x", "--base=main", "--title=t", "--body=", "--draft"}},
		{"fusionar squash", Operacion{Tipo: OpFusionar, Slug: "acme/api", Numero: 12, Metodo: "squash", BorrarRama: true},
			con("pr", "merge", "12", "--squash", "--delete-branch")},
		{"fusionar auto", Operacion{Tipo: OpFusionar, Slug: "acme/api", Numero: 12, Metodo: "rebase", Auto: true},
			con("pr", "merge", "12", "--rebase", "--auto")},
		{"cancelar auto", Operacion{Tipo: OpFusionar, Slug: "acme/api", Numero: 12, CancelarAuto: true},
			con("pr", "merge", "12", "--disable-auto")},
		{"listo", Operacion{Tipo: OpListo, Slug: "acme/api", Numero: 12}, con("pr", "ready", "12")},
		{"borrador", Operacion{Tipo: OpBorrador, Slug: "acme/api", Numero: 12}, con("pr", "ready", "12", "--undo")},
		{"actualizar rama", Operacion{Tipo: OpActualizarRama, Slug: "acme/api", Numero: 12},
			[]string{"api", "-X", "PUT", "repos/acme/api/pulls/12/update-branch"}},
		{"cerrar", Operacion{Tipo: OpCerrar, Slug: "acme/api", Numero: 12}, con("pr", "close", "12")},
		{"reabrir", Operacion{Tipo: OpReabrir, Slug: "acme/api", Numero: 12}, con("pr", "reopen", "12")},
		{"reejecutar fallidos", Operacion{Tipo: OpReejecutar, Slug: "acme/api", Numero: 12, RunID: 111, SoloFallidos: true},
			con("run", "rerun", "111", "--failed")},
		{"aprobar", Operacion{Tipo: OpRevision, Slug: "acme/api", Numero: 12, Evento: "aprobar"}, con("pr", "review", "12", "--approve")},
		{"pedir cambios", Operacion{Tipo: OpRevision, Slug: "acme/api", Numero: 12, Evento: "cambios", Cuerpo: "falta +58"},
			con("pr", "review", "12", "--request-changes", "--body=falta +58")},
		{"comentar", Operacion{Tipo: OpComentar, Slug: "acme/api", Numero: 12, Cuerpo: "$(rm -rf /)"},
			con("pr", "comment", "12", "--body=$(rm -rf /)")},
		{"responder", Operacion{Tipo: OpResponder, Slug: "acme/api", Numero: 12, Hilo: "PRRT_abc", Cuerpo: "@hecho"},
			[]string{"api", "graphql", "-f", "query=" + mutResponder, "-f", "id=PRRT_abc", "-f", "body=@hecho"}},
		{"resolver", Operacion{Tipo: OpResolver, Slug: "acme/api", Numero: 12, Hilo: "PRRT_abc", Resuelto: true},
			[]string{"api", "graphql", "-f", "query=" + mutResolver, "-f", "id=PRRT_abc"}},
		{"reabrir hilo", Operacion{Tipo: OpResolver, Slug: "acme/api", Numero: 12, Hilo: "PRRT_abc"},
			[]string{"api", "graphql", "-f", "query=" + mutReabrirHilo, "-f", "id=PRRT_abc"}},
		{"editar", Operacion{Tipo: OpEditar, Slug: "acme/api", Numero: 12, TituloNuevo: ptr("nuevo"), CuerpoNuevo: ptr(""),
			LabelsPoner: []string{"bug"}, LabelsQuitar: []string{"wip"}, RevisoresPoner: []string{"luis", "acme/backend"}, AsignadosPoner: []string{"ana"}},
			con("pr", "edit", "12", "--title=nuevo", "--body=", "--add-label=bug", "--remove-label=wip", "--add-reviewer=luis", "--add-reviewer=acme/backend", "--add-assignee=ana")},
	}
	for _, c := range tabla {
		got, err := Args(c.op)
		if err != nil || !slices.Equal(got, c.args) {
			t.Errorf("%s: %v (%v)\n se esperaba %v", c.nombre, got, err, c.args)
		}
	}
}

func TestArgsRechaza(t *testing.T) {
	largo := strings.Repeat("x", MaxCuerpo+1)
	tabla := []struct {
		nombre string
		op     Operacion
	}{
		{"tipo desconocido", Operacion{Tipo: "borrar-repo", Slug: "acme/api", Numero: 1}},
		{"sin número", Operacion{Tipo: OpCerrar, Slug: "acme/api"}},
		{"sin slug", Operacion{Tipo: OpCerrar, Numero: 1}},
		{"slug como opción", Operacion{Tipo: OpCerrar, Slug: "--repo=x", Numero: 1}},
		{"crear sin título", Operacion{Tipo: OpCrear, Head: "a", Base: "main"}},
		{"crear head opción", Operacion{Tipo: OpCrear, Head: "-x", Base: "main", Titulo: "t"}},
		{"crear base con espacio", Operacion{Tipo: OpCrear, Head: "a", Base: "ma in", Titulo: "t"}},
		{"crear cuerpo largo", Operacion{Tipo: OpCrear, Head: "a", Base: "main", Titulo: "t", Cuerpo: largo}},
		{"método raro", Operacion{Tipo: OpFusionar, Slug: "acme/api", Numero: 1, Metodo: "octopus"}},
		{"rerun sin run", Operacion{Tipo: OpReejecutar, Slug: "acme/api", Numero: 1}},
		{"revisión sin evento", Operacion{Tipo: OpRevision, Slug: "acme/api", Numero: 1}},
		{"cambios sin cuerpo", Operacion{Tipo: OpRevision, Slug: "acme/api", Numero: 1, Evento: "cambios"}},
		{"comentario vacío", Operacion{Tipo: OpComentar, Slug: "acme/api", Numero: 1, Cuerpo: "  "}},
		{"hilo raro", Operacion{Tipo: OpResponder, Slug: "acme/api", Hilo: "a b", Cuerpo: "x"}},
		{"editar nada", Operacion{Tipo: OpEditar, Slug: "acme/api", Numero: 1}},
		{"label con coma", Operacion{Tipo: OpEditar, Slug: "acme/api", Numero: 1, LabelsPoner: []string{"a,b"}}},
		{"revisor raro", Operacion{Tipo: OpEditar, Slug: "acme/api", Numero: 1, RevisoresPoner: []string{"--x"}}},
		{"asignado equipo", Operacion{Tipo: OpEditar, Slug: "acme/api", Numero: 1, AsignadosPoner: []string{"acme/backend"}}},
		{"título vacío", Operacion{Tipo: OpEditar, Slug: "acme/api", Numero: 1, TituloNuevo: ptr(" ")}},
	}
	for _, c := range tabla {
		if got, err := Args(c.op); err == nil || !errors.Is(err, ErrOperacion) {
			t.Errorf("%s: aceptado %v (err %v)", c.nombre, got, err)
		}
	}
}

func TestOperarDevuelveSalida(t *testing.T) {
	var args []string
	c := Cliente{Ejecutar: func(_ context.Context, _ string, _ []string, a ...string) ([]byte, error) {
		args = a
		return []byte("Creating pull request…\nhttps://github.com/acme/api/pull/77\n"), nil
	}}
	out, err := c.Operar(context.Background(), "/r", "", Operacion{Tipo: OpCrear, Head: "a", Base: "main", Titulo: "t"})
	if err != nil || NumeroDeURL(out) != 77 || args[1] != "create" {
		t.Fatalf("%q %v %v", out, err, args)
	}
	if NumeroDeURL("nada") != 0 {
		t.Fatal("número inventado")
	}
}
