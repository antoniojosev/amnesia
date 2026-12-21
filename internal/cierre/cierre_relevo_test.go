package cierre

import (
	"context"
	"errors"
	"testing"

	"github.com/antoniojosev/amnesia/internal/agente"
	"github.com/antoniojosev/amnesia/internal/domain"
)

// fuenteConRelevo es una Fuente que además sabe armar el relevo de una sesión.
type fuenteConRelevo struct {
	fuenteFalsa
	pedidos [][2]string
	err     error
}

func (f *fuenteConRelevo) ArmarRelevoDeSesion(_ context.Context, workspace, sesion string) error {
	f.pedidos = append(f.pedidos, [2]string{workspace, sesion})
	return f.err
}

func cierreConRelevo(t *testing.T, estado agente.Estado, f *fuenteConRelevo, ej *ejecutorFalso) *Worker {
	t.Helper()
	w, _, reg, tarjeta := montar(t, ej)
	w.Fuente = f
	sesionEnMemoria(t, w, domain.Sesion{ID: "s1", Workspace: "personal", Repo: "mapa", Tablero: "per", Tarjeta: tarjeta}, "arma el mapa")
	reg.Actualizar("s1", func(s *agente.Sesion) { s.Estado = estado })
	procesarSesion(t, w, Trabajo{Sesion: "s1", Workspace: "personal", Repo: "mapa", Tablero: "per", Tarjeta: tarjeta, Worktree: "/wt"})
	return w
}

// Al terminar una sesión, el trabajador de cierre deja armado su relevo (después del
// cierre, con lo que este acaba de escribir).
func TestCierreArmaElRelevoDeLaSesionTerminada(t *testing.T) {
	f := &fuenteConRelevo{}
	cierreConRelevo(t, agente.Terminada, f, &ejecutorFalso{res: Resultado{Resumen: "Se armó el mapa."}})
	if len(f.pedidos) != 1 || f.pedidos[0] != [2]string{"personal", "s1"} {
		t.Fatalf("relevo pedido: %v", f.pedidos)
	}
}

// Una sesión que solo hizo una pausa (Stop entre mensajes) no arma relevo: el
// relevo es para quien la siga.
func TestCierreNoArmaElRelevoDeUnaSesionEnMarcha(t *testing.T) {
	for _, estado := range []agente.Estado{agente.Idle, agente.Preparando} {
		f := &fuenteConRelevo{}
		cierreConRelevo(t, estado, f, &ejecutorFalso{res: Resultado{Resumen: "Se armó el mapa."}})
		if len(f.pedidos) != 0 {
			t.Errorf("%s: una sesión en marcha no deja relevo: %v", estado, f.pedidos)
		}
	}
}

// Un relevo que falla no hace fallar el cierre; un cierre que falla no arma relevo.
func TestUnRelevoQueFallaNoDetieneElCierre(t *testing.T) {
	f := &fuenteConRelevo{err: errors.New("disco lleno")}
	w := cierreConRelevo(t, agente.Terminada, f, &ejecutorFalso{res: Resultado{Resumen: "Se armó el mapa."}})
	if len(f.pedidos) != 1 {
		t.Fatalf("debía intentarse: %v", f.pedidos)
	}
	if x, _ := w.Memoria.Almacenes.De("personal"); x == nil {
		t.Fatal("memoria")
	} else if se, _ := x.Sesion(context.Background(), "s1"); se.Cierre != domain.CierreHecho {
		t.Errorf("el cierre debía quedar hecho: %+v", se)
	}

	f2 := &fuenteConRelevo{}
	cierreConRelevo(t, agente.Terminada, f2, &ejecutorFalso{err: errors.New("el modelo no contesta")})
	if len(f2.pedidos) != 0 {
		t.Errorf("sin cierre no hay relevo: %v", f2.pedidos)
	}
}

// Una Fuente que no sabe armar relevos (la de antes) no estorba.
func TestCierreSinArmadorDeRelevoSigueFuncionando(t *testing.T) {
	w, _, reg, tarjeta := montar(t, &ejecutorFalso{res: Resultado{Resumen: "Se armó el mapa."}})
	sesionEnMemoria(t, w, domain.Sesion{ID: "s1", Workspace: "personal", Repo: "mapa", Tablero: "per", Tarjeta: tarjeta}, "arma el mapa")
	reg.Actualizar("s1", func(s *agente.Sesion) { s.Estado = agente.Terminada })
	procesarSesion(t, w, Trabajo{Sesion: "s1", Workspace: "personal", Repo: "mapa", Tablero: "per", Tarjeta: tarjeta, Worktree: "/wt"})
}
