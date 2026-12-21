package mdexport

import (
	"context"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/hub"
)

var actualizar = flag.Bool("update", false, "regenera los golden files")

var (
	t0   = time.Date(2026, 10, 4, 9, 30, 0, 0, time.UTC)
	ana  = domain.Autor{Tipo: domain.AutorPersona, ID: "ana"}
	luis = domain.Autor{Tipo: domain.AutorPersona, ID: "luis"}
)

func tableroLS() domain.Tablero {
	return domain.Tablero{ID: "ls", Prefijo: "LS", Nombre: "Demo", Columnas: domain.ColumnasBase(), Personas: []string{"ana", "luis"}}
}

func tarjetaCompleta() domain.Tarjeta {
	return domain.Tarjeta{
		ID: "LS-007", Tablero: "ls", Titulo: "Filtrar el mapa: por estado", Estado: "revision",
		Responsable: "ana", Prioridad: "alta", Etiquetas: []string{"mapa", "contrato"},
		Origen: domain.Origen{Tipo: "import", URL: "md:BE-007"}, Tipo: domain.TipoTrabajo,
		Repos: []domain.RepoTrabajo{
			{Repo: "api-server", Rama: "feat/mapa", Base: "main", PRs: domain.PRs{QA: 12, Main: []int{15, 16}}},
			{Repo: "app-movil", Rama: "feat/mapa-ui", Base: "develop"},
		},
		Entorno:       domain.Entorno{Tipo: "docker", Slug: "ls-007", Estado: "listo"},
		Despliegue:    domain.Despliegue{QA: "2026-10-05"},
		SpecRefs:      []string{"F-02"},
		Relacionadas:  []domain.Relacion{{Tipo: "relacionada", Tarjeta: "LS-003"}},
		DependeDe:     []string{"LS-002"},
		Bloquea:       []string{"LS-009"},
		Bloqueada:     true,
		EsperaA:       []string{"luis"},
		DecisionesDEC: []string{"DEC-002"},
		Spec: []domain.SpecVersion{
			{Version: 1, Que: "Mostrar solo usuarios del mismo estado.", HechoCuando: []domain.Casilla{{Texto: "Filtra por estado"}}, Motivo: "primera versión", Ts: t0, Autor: ana},
			{Version: 2, Que: "Mostrar solo usuarios del mismo estado.\nSi no hay estado, radio de 5 km.", HechoCuando: []domain.Casilla{{Texto: "Filtra por estado", Marcada: true}, {Texto: "Radio de 5 km"}}, Ts: t0.Add(time.Hour), Autor: domain.Autor{Tipo: domain.AutorAgente, ID: "s1", Persona: "ana"}},
		},
		Bitacora: []domain.Entrada{
			{Ts: t0, Autor: ana, Texto: "creada"},
			{Ts: t0.Add(2 * time.Hour), Autor: domain.Autor{Tipo: domain.AutorCommit, ID: "abc1234"}, Texto: "feat: filtro\nsegunda línea"},
		},
		Decisiones: []domain.Decision{{Ts: t0, Autor: luis, Que: "Radio fijo", PorQue: "Más simple", Alternativas: []string{"Radio configurable", "Sin radio"}}},
		Problemas:  []domain.Entrada{{Ts: t0, Autor: ana, Texto: "falla con estado nulo"}},
		Sesiones:   []domain.SesionTarjeta{{Agente: "claude", ID: "s1", Host: "otro-host", Inicio: t0, Fin: t0.Add(time.Hour), Resultado: "terminada"}, {Agente: "claude", ID: "s2", Inicio: t0.Add(3 * time.Hour)}},
		Creada:     t0, Actualizada: t0.Add(3 * time.Hour),
	}
}

func tarjetaMinima() domain.Tarjeta {
	return domain.Tarjeta{ID: "LS-008", Tablero: "ls", Titulo: "Tarjeta vacía", Estado: "backlog", Creada: t0, Actualizada: t0}
}

func golden(t *testing.T, nombre string, got []byte) {
	t.Helper()
	ruta := filepath.Join("testdata", nombre)
	if *actualizar {
		if err := os.WriteFile(ruta, got, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(ruta)
	if err != nil {
		t.Fatal(err)
	}
	if string(want) != string(got) {
		t.Fatalf("%s difiere del golden (usa -update):\n%s", nombre, got)
	}
}

func TestRenderizarGolden(t *testing.T) {
	golden(t, "completa.golden.md", Renderizar(tarjetaCompleta(), tableroLS()))
	golden(t, "minima.golden.md", Renderizar(tarjetaMinima(), tableroLS()))
}

func TestRenderizarDeterminista(t *testing.T) {
	a := Renderizar(tarjetaCompleta(), tableroLS())
	for i := 0; i < 20; i++ {
		if string(Renderizar(tarjetaCompleta(), tableroLS())) != string(a) {
			t.Fatal("salida no determinista")
		}
	}
}

func TestEscribirSoloSiCambia(t *testing.T) {
	e := Exportador{Dir: t.TempDir()}
	tj, tab := tarjetaCompleta(), tableroLS()
	if err := e.Escribir(tj, tab); err != nil {
		t.Fatal(err)
	}
	ruta := e.Ruta("ls", "LS-007")
	viejo := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := os.Chtimes(ruta, viejo, viejo); err != nil {
		t.Fatal(err)
	}
	if err := e.Escribir(tj, tab); err != nil {
		t.Fatal(err)
	}
	st, _ := os.Stat(ruta)
	if !st.ModTime().Equal(viejo) {
		t.Fatal("reescribió un fichero idéntico")
	}
	tj.Titulo = "otro"
	if err := e.Escribir(tj, tab); err != nil {
		t.Fatal(err)
	}
	st, _ = os.Stat(ruta)
	if st.ModTime().Equal(viejo) {
		t.Fatal("no reescribió un fichero cambiado")
	}
	ents, _ := os.ReadDir(filepath.Dir(ruta))
	if len(ents) != 1 {
		t.Fatalf("quedaron temporales: %v", ents)
	}
}

func TestIDConSeparadorNoEscapa(t *testing.T) {
	e := Exportador{Dir: "/x"}
	if got := e.Ruta("ls", "../../etc"); got != "/x/ls/.._.._etc.md" {
		t.Fatalf("ruta = %s", got)
	}
}

func esperar(t *testing.T, cond func() bool) {
	t.Helper()
	fin := time.Now().Add(5 * time.Second)
	for time.Now().Before(fin) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("timeout esperando la condición")
}

func TestSeguirReescribeTarjetas(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h, err := hub.Abrir(ctx, hub.NewMemStore())
	if err != nil {
		t.Fatal(err)
	}
	pub := func(tipo domain.TipoEvento, tarjeta string, p any) {
		t.Helper()
		ev, err := domain.NuevoEvento("ls", tipo, tarjeta, ana, p)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := h.Publicar(ctx, ev); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := h.CrearTablero(ctx, tableroLS(), ana); err != nil {
		t.Fatal(err)
	}
	pub(domain.EvTarjetaCreada, "", domain.PayloadTarjetaCreada{Titulo: "Primera"})

	e := Exportador{Dir: t.TempDir()}
	hecho := make(chan error, 1)
	go func() { hecho <- e.Seguir(ctx, h, "ls") }()

	esperar(t, func() bool { _, err := os.Stat(e.Ruta("ls", "LS-001")); return err == nil })
	pub(domain.EvBitacora, "LS-001", domain.PayloadTexto{Texto: "una nota"})
	pub(domain.EvTarjetaCreada, "", domain.PayloadTarjetaCreada{Titulo: "Segunda"})
	esperar(t, func() bool {
		b, _ := os.ReadFile(e.Ruta("ls", "LS-001"))
		_, err := os.Stat(e.Ruta("ls", "LS-002"))
		return err == nil && strings.Contains(string(b), "una nota")
	})
	cancel()
	if err := <-hecho; err != nil {
		t.Fatalf("Seguir devolvió %v", err)
	}
}

// Una avalancha de eventos por encima del buffer corta la suscripción; Seguir
// debe reconectar desde su cursor sin perder tarjetas.
func TestSeguirSobreviveACorteporLento(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h, _ := hub.Abrir(ctx, hub.NewMemStore())
	if _, err := h.CrearTablero(ctx, tableroLS(), ana); err != nil {
		t.Fatal(err)
	}
	e := Exportador{Dir: t.TempDir()}
	hecho := make(chan error, 1)
	go func() { hecho <- e.Seguir(ctx, h, "ls") }()

	const n = hub.TamBufferSuscripcion*3 + 10
	for i := 0; i < n; i++ {
		ev, _ := domain.NuevoEvento("ls", domain.EvTarjetaCreada, "", ana, domain.PayloadTarjetaCreada{Titulo: "t"})
		if _, err := h.Publicar(ctx, ev); err != nil {
			t.Fatal(err)
		}
	}
	esperar(t, func() bool {
		ents, _ := os.ReadDir(filepath.Join(e.Dir, "ls"))
		return len(ents) == n
	})
	cancel()
	if err := <-hecho; err != nil {
		t.Fatalf("Seguir devolvió %v", err)
	}
}
