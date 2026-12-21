package memstore

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/domain"
)

func decision(titulo, tema, repo string, dias int) domain.Observacion {
	return obs(titulo, func(o *domain.Observacion) {
		o.Tipo, o.Tema, o.Repo, o.TS = domain.ObsDecision, tema, repo, t0.AddDate(0, 0, dias)
	})
}

func TestGuardarConReemplazoMarcaLaAnteriorYEncadena(t *testing.T) {
	ctx := context.Background()
	s := nuevo(t)
	v1, ids, err := s.GuardarObservacionConReemplazo(ctx, decision("Webhook síncrono", "Pagos/Webhook", "api", 0))
	if err != nil || len(ids) != 0 || v1.Reemplaza != "" || v1.Tema != "pagos/webhook" {
		t.Fatalf("la primera no reemplaza nada: %+v %v %v", v1, ids, err)
	}
	otroRepo, _, _ := s.GuardarObservacionConReemplazo(ctx, decision("Webhook en web", "pagos/webhook", "web", 1))
	nota := guardar(t, s, obs("nota con el mismo tema", func(o *domain.Observacion) { o.Tema, o.Repo = "pagos/webhook", "api" }))

	v2, ids, err := s.GuardarObservacionConReemplazo(ctx, decision("Webhook con cola", "pagos/webhook", "api", 2))
	if err != nil || !reflect.DeepEqual(ids, []string{v1.ID}) || v2.Reemplaza != v1.ID {
		t.Fatalf("v2: %+v ids=%v err=%v", v2, ids, err)
	}
	if got, _ := s.Observacion(ctx, v1.ID); got.Estado != domain.ObsReemplazada {
		t.Fatalf("v1 debe quedar reemplazada: %+v", got)
	}
	for _, id := range []string{otroRepo.ID, nota.ID, v2.ID} {
		if got, _ := s.Observacion(ctx, id); got.Estado != domain.ObsVigente {
			t.Fatalf("%s no debe tocarse: %+v", id, got)
		}
	}

	// Las vigentes por tema: la v2 sola (más la de otro repo). La reemplazada sigue buscable sin filtro.
	rs, _ := s.Buscar(ctx, Consulta{Workspace: "personal", Tema: "Pagos/Webhook", Repo: "api", Tipos: []domain.TipoObs{domain.ObsDecision}, Estados: []domain.EstadoObs{domain.ObsVigente}})
	if got := titulos(rs); !reflect.DeepEqual(got, []string{"Webhook con cola"}) {
		t.Fatalf("vigentes: %v", got)
	}
	if rs, _ := s.Buscar(ctx, Consulta{Workspace: "personal", Q: "síncrono"}); len(rs) != 1 {
		t.Fatalf("la reemplazada sigue en el índice: %v", titulos(rs))
	}
	if cheq, err := s.lec.Query(`INSERT INTO observaciones_fts(observaciones_fts) VALUES('integrity-check')`); err != nil {
		t.Fatalf("índice descuadrado tras el reemplazo: %v", err)
	} else {
		_ = cheq.Close()
	}
}

func TestGuardarConReemplazoInvalidaNoEscribeNada(t *testing.T) {
	ctx := context.Background()
	s := nuevo(t)
	v1, _, _ := s.GuardarObservacionConReemplazo(ctx, decision("v1", "t", "", 0))
	malo := decision("", "t", "", 1) // sin título
	if _, _, err := s.GuardarObservacionConReemplazo(ctx, malo); err == nil {
		t.Fatal("una observación inválida se rechaza")
	}
	if got, _ := s.Observacion(ctx, v1.ID); got.Estado != domain.ObsVigente {
		t.Fatalf("v1 sigue vigente: %+v", got)
	}
}

func TestGuardarConReemplazoNoAnulaUnaPosterior(t *testing.T) {
	ctx := context.Background()
	s := nuevo(t)
	nueva, _, _ := s.GuardarObservacionConReemplazo(ctx, decision("de octubre", "t", "", 20))
	vieja, ids, err := s.GuardarObservacionConReemplazo(ctx, decision("de septiembre (import)", "t", "", 0))
	if err != nil || len(ids) != 0 || vieja.Reemplaza != "" {
		t.Fatalf("%+v %v %v", vieja, ids, err)
	}
	if got, _ := s.Observacion(ctx, nueva.ID); got.Estado != domain.ObsVigente {
		t.Fatalf("la más nueva sigue vigente: %+v", got)
	}
}

func TestAsegurarTemaNoPisaLaDescripcionYListaObservacionesConTema(t *testing.T) {
	ctx := context.Background()
	s := nuevo(t)
	if err := s.GuardarTema(ctx, "personal", "pagos", "Cobros"); err != nil {
		t.Fatal(err)
	}
	if err := s.AsegurarTema(ctx, "personal", "Pagos"); err != nil {
		t.Fatal(err)
	}
	if err := s.AsegurarTema(ctx, "personal", "auth"); err != nil {
		t.Fatal(err)
	}
	got, _ := s.Temas(ctx, "personal")
	if want := []Tema{{"auth", ""}, {"pagos", "Cobros"}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("temas: %+v", got)
	}
	if s.AsegurarTema(ctx, "personal", "  ") == nil {
		t.Fatal("tema vacío se rechaza")
	}

	guardar(t, s, obs("b", func(o *domain.Observacion) { o.Tema, o.TS = "x", t0.Add(2*time.Hour) }))
	guardar(t, s, obs("a", func(o *domain.Observacion) { o.Tema, o.TS = "x", t0 }))
	guardar(t, s, obs("sin tema"))
	guardar(t, s, obs("otro ws", func(o *domain.Observacion) { o.Workspace, o.Tema = "otro", "x" }))
	cs, err := s.ObservacionesConTema(ctx, "personal")
	if err != nil || !reflect.DeepEqual([]string{cs[0].Titulo, cs[1].Titulo}, []string{"a", "b"}) || len(cs) != 2 {
		t.Fatalf("con tema, de la más antigua a la más reciente: %+v err=%v", cs, err)
	}
}

// Con la misma fecha (milisegundo) gana la última en guardarse, no un id al azar.
func TestMismaFechaDesempataPorOrdenDeGuardado(t *testing.T) {
	ctx := context.Background()
	s := nuevo(t)
	for _, ti := range []string{"primera", "segunda", "tercera"} {
		guardar(t, s, obs(ti, func(o *domain.Observacion) { o.Tema = "x" })) // todas con t0
	}
	rs, _ := s.Buscar(ctx, Consulta{Workspace: "personal"})
	if got := titulos(rs); !reflect.DeepEqual(got, []string{"tercera", "segunda", "primera"}) {
		t.Fatalf("listado: %v", got)
	}
	cs, _ := s.ObservacionesConTema(ctx, "personal")
	if cs[0].Titulo != "primera" || cs[2].Titulo != "tercera" {
		t.Fatalf("con tema: %v", cs)
	}
}
