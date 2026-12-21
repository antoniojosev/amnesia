package app

import (
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/adapters/memstore"
)

// Parar el daemon con una sesión viva (su terminal sigue abierta) deja la
// sesión cerrada en la memoria: Apagar espera el aviso de salida de la terminal
// antes de cerrar la base. Se relee con un Almacenes nuevo sobre la misma
// carpeta, que solo ve lo que quedó escrito.
func TestApagarCierraLaSesionVivaAntesDeCerrarLaMemoria(t *testing.T) {
	e := nuevoEntornoSesiones(t)
	res, err := e.tr.NuevaSesion(e.ctx, PeticionSesion{Workspace: "personal", Repo: "catalogo", Autor: olga})
	if err != nil {
		t.Fatal(err)
	}
	leerLanzamiento(t, e.repo) // el agente falso ya corrió; la terminal sigue viva con su shell
	if ts := e.tr.Terminales.Listar(); len(ts) != 1 || !ts[0].Viva {
		t.Fatalf("la terminal de la sesión debe seguir viva: %+v", ts)
	}
	mem, _ := e.tr.Memoria.De("personal")
	if se, err := mem.Sesion(e.ctx, res.Sesion.ID); err != nil || !se.Fin.IsZero() {
		t.Fatalf("antes de apagar la sesión no tiene fin: %v %+v", err, se)
	}

	e.tr.Apagar(2 * time.Second)

	releida := &memstore.Almacenes{Dir: e.tr.Memoria.Dir}
	defer releida.Cerrar()
	mem, err = releida.De("personal")
	if err != nil {
		t.Fatal(err)
	}
	se, err := mem.Sesion(e.ctx, res.Sesion.ID)
	if err != nil {
		t.Fatal(err)
	}
	if se.Fin.IsZero() || se.Resultado == "" {
		t.Fatalf("la sesión viva debía quedar cerrada en la memoria al apagar: %+v", se)
	}
}
