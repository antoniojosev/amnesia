package app

import (
	"context"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/hub"
)

var (
	olga    = domain.Autor{Tipo: domain.AutorPersona, ID: "olga"}
	mateo   = domain.Autor{Tipo: domain.AutorPersona, ID: "mateo"}
	agenteA = domain.Autor{Tipo: domain.AutorAgente, ID: "s1", Persona: "olga"}
)

const notionV1 = `Descripción
Mostrar en el mapa solo los usuarios del mismo estado.

Criterios de aceptación
- [ ] Filtra por estado del usuario
- [ ] Si no hay estado, radio de 2 km
`

const notionV2 = `Descripción
Mostrar en el mapa solo los usuarios del mismo estado.

Criterios de aceptación
- [ ] Filtra por estado del usuario
- [ ] Si no hay estado, radio de 5 km
- [ ] Exportar la lista a CSV
`

func servicio(t *testing.T) (*Servicio, context.Context) {
	t.Helper()
	ctx := context.Background()
	h, err := hub.Abrir(ctx, hub.NewMemStore())
	if err != nil {
		t.Fatal(err)
	}
	s := NuevoServicio(h)
	if _, err := s.NuevoTablero(ctx, "ls", "ls", "Estudio", []string{"olga", "mateo"}, olga); err != nil {
		t.Fatal(err)
	}
	return s, ctx
}

func TestSepararSpec(t *testing.T) {
	q, h := domain.SepararSpec(notionV1)
	if q != "Mostrar en el mapa solo los usuarios del mismo estado." {
		t.Fatalf("qué: %q", q)
	}
	if len(domain.ParsearCasillas(h)) != 2 {
		t.Fatalf("hecho cuando: %q", h)
	}
	q, h = domain.SepararSpec("Arreglar login\n- [ ] no rompe sesión\n- [x] test")
	if q != "Arreglar login" || len(domain.ParsearCasillas(h)) != 2 {
		t.Fatalf("sin encabezados: %q / %q", q, h)
	}
	q, h = domain.SepararSpec("## Qué\nalgo\n## Hecho cuando\n- uno\n- dos")
	if q != "algo" || len(domain.ParsearCasillas(h)) != 2 {
		t.Fatalf("markdown: %q / %q", q, h)
	}
}

func TestPegarSpecVersionaSoloSiCambia(t *testing.T) {
	s, ctx := servicio(t)
	tj, err := s.CrearTarjeta(ctx, "ls", olga, NuevaTarjeta{Titulo: "Mapa por estado", Spec: notionV1, Origen: domain.Origen{Tipo: "notion", URL: "https://notion.so/x"}})
	if err != nil {
		t.Fatal(err)
	}
	if tj.ID != "LS-001" || len(tj.Spec) != 1 {
		t.Fatalf("tarjeta: %+v", tj)
	}
	r, err := s.PegarSpec(ctx, "ls", tj.ID, olga, notionV1, domain.Origen{}, "")
	if err != nil || r.Cambio || r.Version != 1 {
		t.Fatalf("pegar igual no versiona: %+v %v", r, err)
	}
	if err := s.Casilla(ctx, "ls", tj.ID, agenteA, 0, true); err != nil {
		t.Fatal(err)
	}
	r, err = s.PegarSpec(ctx, "ls", tj.ID, olga, notionV2, domain.Origen{}, "")
	if err != nil || !r.Cambio || r.Version != 2 || r.Añadidas != 2 || r.Quitadas != 1 {
		t.Fatalf("v2: %+v %v", r, err)
	}
	tj, _ = s.Tarjeta("ls", tj.ID)
	v2, _ := tj.SpecVigente()
	if !v2.HechoCuando[0].Marcada || v2.Origen.URL != "https://notion.so/x" {
		t.Fatalf("v2 debe arrastrar la marca y el origen: %+v", v2)
	}
	aviso := AvisoSpec(tj, 1)
	if !strings.Contains(aviso, "v1 a v2") || !strings.Contains(aviso, "pregúntalo") {
		t.Fatalf("aviso: %s", aviso)
	}
	if err := s.Motivo(ctx, "ls", tj.ID, agenteA, 2, ""); err != nil {
		t.Fatal(err)
	}
	tj, _ = s.Tarjeta("ls", tj.ID)
	if tj.Spec[1].Motivo != domain.MotivoDesconocido {
		t.Fatalf("motivo vacío = desconocido: %q", tj.Spec[1].Motivo)
	}
	if AvisoSpec(tj, 2) != "" {
		t.Fatal("sin cambios no hay aviso")
	}
}

func TestFlujoYContexto(t *testing.T) {
	s, ctx := servicio(t)
	tj, _ := s.CrearTarjeta(ctx, "ls", olga, NuevaTarjeta{Titulo: "Mapa", Responsable: "olga", Spec: notionV1})
	must(t, s.Campo(ctx, "ls", tj.ID, agenteA, "repos", []domain.RepoTrabajo{{Repo: "estudio-server", Rama: "feat/mapa", Base: "main"}}))
	if _, err := s.Mover(ctx, "ls", tj.ID, olga, "en-curso"); err != nil {
		t.Fatal(err)
	}
	must(t, s.Decidir(ctx, "ls", tj.ID, agenteA, domain.PayloadDecision{Que: "filtrar por estado y no por radio", PorQue: "DEC-032"}))
	must(t, s.Problema(ctx, "ls", tj.ID, agenteA, "el índice H3 no es jerárquico exacto"))
	must(t, s.Nota(ctx, "ls", tj.ID, agenteA, "capa de mapa lista"))
	must(t, s.Bloquear(ctx, "ls", tj.ID, olga, true, []string{"LS-011"}))
	if err := s.Decidir(ctx, "ls", tj.ID, agenteA, domain.PayloadDecision{Que: "x"}); err == nil {
		t.Fatal("decisión sin por qué debe fallar")
	}

	tj, _ = s.Tarjeta("ls", tj.ID)
	tab := domain.Tablero{Nombre: "Estudio", Columnas: domain.ColumnasBase()}
	c := ContextoTarjeta(tj, tab, 0)
	for _, quiere := range []string{"LS-001: Mapa", "En curso", "BLOQUEADA", "feat/mapa", "spec v1", "1. [ ] Filtra por estado", "DEC-032", "H3", "capa de mapa lista", "a hecho la lleva una persona"} {
		if !strings.Contains(c, quiere) {
			t.Errorf("contexto sin %q:\n%s", quiere, c)
		}
	}

	if _, err := s.Mover(ctx, "ls", tj.ID, agenteA, "revision"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Mover(ctx, "ls", tj.ID, olga, "hecho"); err == nil {
		t.Fatal("el responsable no acepta su propia revisión")
	}
	avisos, err := s.Mover(ctx, "ls", tj.ID, mateo, "hecho")
	if err != nil || len(avisos) != 1 {
		t.Fatalf("mateo acepta con aviso de casillas: %v %v", avisos, err)
	}
}

func TestContextoRecortaSinRomperUTF8(t *testing.T) {
	tj := domain.Tarjeta{ID: "LS-1", Titulo: "x"}
	tj.Spec = []domain.SpecVersion{{Version: 1, Que: strings.Repeat("ñandú ", 2000)}}
	c := ContextoTarjeta(tj, domain.Tablero{Columnas: domain.ColumnasBase()}, LimiteContexto)
	if !utf8.ValidString(c) || !strings.Contains(c, "recortado") || utf8.RuneCountInString(c) > LimiteContexto {
		t.Fatalf("recorte inválido (%d caracteres)", utf8.RuneCountInString(c))
	}
}

func TestDiffLineas(t *testing.T) {
	a, q := DiffLineas("a\nb\nc", "a\nc\nd\ne")
	if a != 2 || q != 1 {
		t.Fatalf("+%d -%d", a, q)
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
