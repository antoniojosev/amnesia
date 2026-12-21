package app

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/adapters/docker/falso"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/entorno/manifiesto"
)

// publicarEntorno deja registrado en la tarjeta un entorno compose en ese estado,
// sin corrida detrás (como lo deja un down que ya terminó o un daemon que se reinició).
func (m *mundoTests) publicarEntorno(estado string) {
	m.t.Helper()
	m.en.publicar("ls", m.tj.ID, domain.Entorno{
		Tipo: "compose", Slug: strings.ToLower(m.tj.ID), Estado: estado, Workspace: "personal", Repo: "api",
	})
}

// esperarCerrojo da tiempo a que la operación lanzada se detenga en el cerrojo de
// la tarjeta, ya con la tarjeta leída. Una espera corta solo puede dejar pasar
// la prueba sin demostrar nada, nunca hacerla fallar.
func esperarCerrojo() { time.Sleep(200 * time.Millisecond) }

// Un destroy que espera el cerrojo mientras un down termina decide con la tarjeta
// de después del down, no con la que leyó antes: el compose ya estaba apagado y su
// worktree borrado, así que lo destruye por el nombre de su proyecto en vez de fallar
// con «sin worktree».
func TestDestroyRelaeLaTarjetaTrasElCerrojo(t *testing.T) {
	m := montarMundoTests(t, nil, false)
	dk := falso.NuevoDocker()
	m.en.Docker = dk
	m.publicarEntorno(domain.EntornoListo)
	if err := os.RemoveAll(m.wt); err != nil {
		t.Fatal(err)
	}

	suelta := m.en.bloquear(claveEntorno("ls", m.tj.ID))
	res := make(chan error, 1)
	var en domain.Entorno
	go func() {
		var err error
		en, err = m.en.Destroy(m.ctx, "ls", m.tj.ID)
		res <- err
	}()
	esperarCerrojo()
	// Mientras tanto «llega» el down: el entorno queda apagado.
	m.publicarEntorno(domain.EntornoApagado)
	suelta()

	select {
	case err := <-res:
		if err != nil {
			t.Fatalf("destroy debía ver el entorno apagado y destruirlo, falló: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("destroy no terminó")
	}
	if en.Estado != domain.EntornoVacio {
		t.Fatalf("el entorno destruido debía quedar vacío: %+v", en)
	}
	baja := false
	for _, ll := range dk.Llamadas() {
		if ll.Verbo == "down" && ll.Volumenes {
			baja = true
		}
	}
	if !baja {
		t.Fatal("destroy debía bajar el proyecto con sus volúmenes")
	}
}

// Igual con up: tras esperar el cerrojo no trata como huérfano en marcha un
// entorno que un down acaba de apagar (no baja un proyecto que ya está abajo).
func TestUpRelaeLaTarjetaTrasElCerrojo(t *testing.T) {
	m := montarMundoTests(t, nil, false)
	dk := falso.NuevoDocker()
	m.en.Docker = dk
	m.man.mu.Lock()
	m.man.m = manifiesto.Manifiesto{Nivel: manifiesto.NivelObservar}
	m.man.mu.Unlock()
	m.publicarEntorno(domain.EntornoListo)

	suelta := m.en.bloquear(claveEntorno("ls", m.tj.ID))
	res := make(chan error, 1)
	go func() {
		_, err := m.en.Up(m.ctx, PeticionEntorno{Tablero: "ls", Tarjeta: m.tj.ID})
		res <- err
	}()
	esperarCerrojo()
	m.publicarEntorno(domain.EntornoApagado)
	suelta()

	select {
	case err := <-res:
		// El manifiesto es de nivel 0: up no tiene qué arrancar, pero llega a decirlo
		// sin haber detenido un huérfano que ya no existía.
		if !errors.Is(err, ErrEntornoSinManifiesto) {
			t.Fatalf("up: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("up no terminó")
	}
	for _, ll := range dk.Llamadas() {
		if ll.Verbo == "down" {
			t.Fatalf("up trató como huérfano en marcha lo que ya estaba apagado: %+v", dk.Llamadas())
		}
	}
}

// Down de una tarjeta que no existe da el error de tarjeta que no existe, no uno
// de entorno. Es la primera lectura de apagarEntorno, antes del cerrojo. La rama
// de la relectura tras el cerrojo (una tarjeta que desaparece mientras se espera)
// no se puede ejercitar desde aquí: el hub no tiene ningún evento que borre una
// tarjeta, así que ninguna prueba puede hacerla desaparecer a mitad de camino.
func TestDownDeUnaTarjetaInexistenteDaNoExiste(t *testing.T) {
	m := montarMundoTests(t, nil, false)
	if _, err := m.en.Down(m.ctx, "ls", "LS-999"); !errors.Is(err, domain.ErrTarjetaNoExiste) {
		t.Fatalf("down de una tarjeta inexistente: %v", err)
	}
}

// sinCorrida arma el slug como armar y lo valida: con un id que no sirve de nombre
// de entorno no borra nada (ni la carpeta <Dir>/<workspace>/<slug> a la que
// apuntaría, ni un proyecto de Docker).
func TestSinCorridaValidaElSlugAntesDeBorrar(t *testing.T) {
	m := montarMundoTests(t, nil, false)
	dk := falso.NuevoDocker()
	m.en.Docker = dk
	// <Dir>/personal/../x es <Dir>/x: una carpeta que no es de ningún entorno.
	ajena := filepath.Join(m.en.Dir, "x")
	if err := os.MkdirAll(ajena, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ajena, "dato"), []byte("mío"), 0o644); err != nil {
		t.Fatal(err)
	}
	tj := m.tj
	tj.ID = "../X"
	tj.Entorno = domain.Entorno{Tipo: "compose", Estado: domain.EntornoApagado}

	_, err := m.en.sinCorrida(m.ctx, "ls", tj, true)
	if !errors.Is(err, ErrEntornoPeticion) {
		t.Fatalf("un id que no sirve de nombre de entorno debía ser un error de petición: %v", err)
	}
	if _, err := os.Stat(filepath.Join(ajena, "dato")); err != nil {
		t.Fatalf("se borró lo que no era un entorno: %v", err)
	}
	if got := dk.Llamadas(); len(got) != 0 {
		t.Fatalf("no debía tocar Docker: %+v", got)
	}
}

// La búsqueda de lo que corre una tarjeta lleva su workspace además del slug: dos
// workspaces con el mismo slug no se adoptan los procesos entre sí.
func TestBusquedaDeLlevaElWorkspaceDelEntorno(t *testing.T) {
	m := montarMundoTests(t, nil, false)
	tj := m.tj
	tj.Entorno.Slug = "ls-001"
	b := m.tr.busquedaDe("ls", tj)
	if b.Entorno != "ls-001" || b.Workspace != "personal" {
		t.Fatalf("la búsqueda debía llevar el slug y el workspace: %+v", b)
	}
}
