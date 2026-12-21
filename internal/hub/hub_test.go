package hub

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/domain"
)

var (
	olga   = domain.Autor{Tipo: domain.AutorPersona, ID: "olga"}
	mateo  = domain.Autor{Tipo: domain.AutorPersona, ID: "mateo"}
	commit = domain.Autor{Tipo: domain.AutorCommit, ID: "abc", Persona: "olga"}
)

func nuevoHub(t *testing.T, s Store) *Hub {
	t.Helper()
	h, err := Abrir(context.Background(), s, ConHost("ubuntu-24.04"))
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func tablero() domain.Tablero {
	return domain.Tablero{ID: "ls", Prefijo: "LS", Nombre: "Estudio", Columnas: domain.ColumnasBase(), Personas: []string{"olga", "mateo"}}
}

func publicar(t *testing.T, h *Hub, tipo domain.TipoEvento, tarjeta string, autor domain.Autor, p any) Resultado {
	t.Helper()
	ev, err := domain.NuevoEvento("ls", tipo, tarjeta, autor, p)
	if err != nil {
		t.Fatal(err)
	}
	r, err := h.Publicar(context.Background(), ev)
	if err != nil {
		t.Fatalf("publicar %s: %v", tipo, err)
	}
	return r
}

func TestFlujoCompletoYReconstruccion(t *testing.T) {
	ctx := context.Background()
	s := NewMemStore()
	h := nuevoHub(t, s)
	if _, err := h.CrearTablero(ctx, tablero(), olga); err != nil {
		t.Fatal(err)
	}
	r := publicar(t, h, domain.EvTarjetaCreada, "", olga, domain.PayloadTarjetaCreada{
		Titulo: "Mapa", Responsable: "olga",
		Spec: &domain.SpecEntrada{Que: "mapa", HechoCuando: "- [ ] a\n- [ ] b"},
	})
	if r.Evento.Tarjeta != "LS-001" || r.Evento.Seq != 2 {
		t.Fatalf("id/seq inesperados: %s %d", r.Evento.Tarjeta, r.Evento.Seq)
	}
	r2 := publicar(t, h, domain.EvTarjetaCreada, "", mateo, domain.PayloadTarjetaCreada{Titulo: "Login"})
	if r2.Evento.Tarjeta != "LS-002" {
		t.Fatalf("correlativo: %s", r2.Evento.Tarjeta)
	}
	publicar(t, h, domain.EvEstadoCambiado, "LS-001", commit, domain.PayloadEstado{A: "en-curso"})
	publicar(t, h, domain.EvBitacora, "LS-001", commit, domain.PayloadTexto{Texto: "refs LS-001: capa de mapa"})
	publicar(t, h, domain.EvEstadoCambiado, "LS-001", olga, domain.PayloadEstado{A: "revision"})
	res := publicar(t, h, domain.EvEstadoCambiado, "LS-001", mateo, domain.PayloadEstado{A: "hecho"})
	if len(res.Avisos) != 1 {
		t.Fatalf("debería avisar de 2 casillas sin marcar: %v", res.Avisos)
	}

	// Regla rechazada no entra al log.
	ev, _ := domain.NuevoEvento("ls", domain.EvEstadoCambiado, "LS-002", commit, domain.PayloadEstado{A: "hecho"})
	if _, err := h.Publicar(ctx, ev); !errors.Is(err, domain.ErrSaltaRevision) {
		t.Fatalf("commit a hecho: %v", err)
	}

	antes, _ := h.Tarjetas("ls")
	_, cursor, _ := h.Tablero("ls")

	// Reabrir desde el mismo log reconstruye lo mismo.
	h2 := nuevoHub(t, s)
	despues, _ := h2.Tarjetas("ls")
	_, cursor2, _ := h2.Tablero("ls")
	if cursor != cursor2 || len(antes) != len(despues) {
		t.Fatalf("reconstrucción distinta: cursor %d/%d, tarjetas %d/%d", cursor, cursor2, len(antes), len(despues))
	}
	if despues[0].Estado != "hecho" || len(despues[0].Bitacora) != 1 {
		t.Fatalf("proyección reconstruida inesperada: %+v", despues[0])
	}
	// El siguiente correlativo sobrevive a la reconstrucción.
	ev3, _ := domain.NuevoEvento("ls", domain.EvTarjetaCreada, "", olga, domain.PayloadTarjetaCreada{Titulo: "Tercera"})
	r3, err := h2.Publicar(ctx, ev3)
	if err != nil || r3.Evento.Tarjeta != "LS-003" {
		t.Fatalf("correlativo tras reconstruir: %v %s", err, r3.Evento.Tarjeta)
	}
}

func TestSuscripcionDesdeCursorSinHuecos(t *testing.T) {
	ctx := context.Background()
	h := nuevoHub(t, NewMemStore())
	_, _ = h.CrearTablero(ctx, tablero(), olga)
	publicar(t, h, domain.EvTarjetaCreada, "", olga, domain.PayloadTarjetaCreada{Titulo: "uno"})

	sub, err := h.Suscribir(ctx, "ls", 1) // ya vio el tablero.creado
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Cancelar()

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 20; i++ {
			publicar(t, h, domain.EvBitacora, "LS-001", olga, domain.PayloadTexto{Texto: "x"})
		}
	}()
	var esperado uint64 = 2
	tope := time.After(2 * time.Second)
	for esperado <= 22 {
		select {
		case ev := <-sub.Eventos:
			if ev.Seq != esperado {
				t.Fatalf("seq %d, esperaba %d", ev.Seq, esperado)
			}
			esperado++
		case <-tope:
			t.Fatalf("timeout en seq %d", esperado)
		}
	}
	wg.Wait()
}

func TestSuscriptorLentoSeCorta(t *testing.T) {
	ctx := context.Background()
	h := nuevoHub(t, NewMemStore())
	_, _ = h.CrearTablero(ctx, tablero(), olga)
	publicar(t, h, domain.EvTarjetaCreada, "", olga, domain.PayloadTarjetaCreada{Titulo: "uno"})
	sub, _ := h.Suscribir(ctx, "ls", 2)
	for i := 0; i < TamBufferSuscripcion+1; i++ {
		publicar(t, h, domain.EvBitacora, "LS-001", olga, domain.PayloadTexto{Texto: "x"})
	}
	n := 0
	for range sub.Eventos {
		n++
	}
	if !errors.Is(sub.Err(), ErrSuscriptorLento) || n != TamBufferSuscripcion {
		t.Fatalf("err=%v recibidos=%d", sub.Err(), n)
	}
}

func TestConfigNoQuitaColumnaOcupada(t *testing.T) {
	ctx := context.Background()
	h := nuevoHub(t, NewMemStore())
	_, _ = h.CrearTablero(ctx, tablero(), olga)
	publicar(t, h, domain.EvTarjetaCreada, "", olga, domain.PayloadTarjetaCreada{Titulo: "uno", Estado: "backlog"})
	nuevo := tablero()
	nuevo.Columnas = nuevo.Columnas[1:] // quita backlog
	ev, _ := domain.NuevoEvento("ls", domain.EvTableroConfigurado, "", olga, domain.PayloadTablero{Tablero: nuevo})
	if _, err := h.Publicar(ctx, ev); !errors.Is(err, ErrColumnaOcupada) {
		t.Fatalf("quitar backlog ocupado: %v", err)
	}
	conQA := tablero()
	conQA.Columnas = append(conQA.Columnas[:4], append([]domain.Columna{{ID: "qa", Nombre: "QA"}}, conQA.Columnas[4:]...)...)
	ev2, _ := domain.NuevoEvento("ls", domain.EvTableroConfigurado, "", olga, domain.PayloadTablero{Tablero: conQA})
	if _, err := h.Publicar(ctx, ev2); err != nil {
		t.Fatalf("añadir qa: %v", err)
	}
	def, _, _ := h.Tablero("ls")
	if def.Indice("qa") != 4 {
		t.Fatal("qa no quedó en su sitio")
	}
}

func TestLecturasSonCopias(t *testing.T) {
	ctx := context.Background()
	h := nuevoHub(t, NewMemStore())
	_, _ = h.CrearTablero(ctx, tablero(), olga)
	publicar(t, h, domain.EvTarjetaCreada, "", olga, domain.PayloadTarjetaCreada{Titulo: "uno", Etiquetas: []string{"a"}})
	tj, _ := h.Tarjeta("ls", "LS-001")
	tj.Etiquetas[0] = "mutada"
	otra, _ := h.Tarjeta("ls", "LS-001")
	if otra.Etiquetas[0] != "a" {
		t.Fatal("la lectura comparte memoria con el estado interno")
	}
}
