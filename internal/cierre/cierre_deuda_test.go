package cierre

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/agente"
	"github.com/antoniojosev/amnesia/internal/domain"
)

// Deuda de M1.5: los reintentos del tablero no gastan los del modelo. Con el
// workspace caído en los dos primeros intentos, la primera llamada real al
// modelo sale con Haiku (no con Sonnet) y un fallo suyo todavía se reintenta.
func TestReintentosDelTableroNoGastanLosDelModelo(t *testing.T) {
	ej := &ejecutorFalso{res: resultadoV2(), fallan: 1}
	ej.res.HiloSugerido = ""
	w, _, reg, _ := montar(t, ej)
	f := &fuenteIntermitente{caida: true}
	w.Fuente = f
	sesionEnMemoria(t, w, domain.Sesion{ID: "libre", Workspace: "personal", Repo: "catalogo"}, "hola")
	registrarEn(reg, agente.Sesion{ID: "libre", Workspace: "personal", Repo: "catalogo"}, agente.Idle)
	_ = w.Cola.Encolar(Trabajo{Sesion: "libre", Workspace: "personal", Repo: "catalogo"}, time.Now())

	paso := func(i int) Trabajo {
		t.Helper()
		ts, _ := w.Cola.Tomar(time.Now().Add(24*time.Hour*time.Duration(i)), 1)
		if len(ts) != 1 {
			t.Fatalf("paso %d: sin trabajo", i)
		}
		w.procesar(context.Background(), ts[0])
		return ts[0]
	}
	paso(1) // workspace caído
	paso(2) // workspace caído
	f.caida = false
	paso(3) // el modelo falla por primera vez
	l, _ := w.Cola.Listar("", "", 1)
	if l[0].Estado != Pendiente || l[0].Intentos != 1 || l[0].IntentosTablero != 2 {
		t.Fatalf("un fallo del modelo tras dos del tablero se reintenta: %+v", l[0])
	}
	paso(4) // segundo intento del modelo, ya con éxito
	if got := strings.Join(ej.modelos, ","); got != "haiku,haiku" {
		t.Fatalf("modelos por llamada: %s (el primer y segundo intento del modelo son Haiku)", got)
	}
	l, _ = w.Cola.Listar("", "", 1)
	if l[0].Estado != Hecho {
		t.Fatalf("cola: %+v", l[0])
	}
}

// La cola vieja (sin la columna intentos_tablero) se migra sin perder trabajos.
func TestColaSinIntentosTableroSeMigra(t *testing.T) {
	ruta := filepath.Join(t.TempDir(), "q.db")
	c, err := Abrir(ruta)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.db.Exec(`ALTER TABLE cierres DROP COLUMN intentos_tablero`); err != nil {
		t.Fatal(err)
	}
	_ = c.Encolar(Trabajo{Sesion: "s", Worktree: "/x"}, time.Now())
	c.Cerrar()
	c, err = Abrir(ruta)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Cerrar()
	l, err := c.Listar("", "", 5)
	if err != nil || len(l) != 1 || l[0].IntentosTablero != 0 {
		t.Fatalf("la cola migrada conserva el trabajo: %+v %v", l, err)
	}
}

// ejecutorQueEspera avisa de que entró y espera a liberar (o, si respeta el
// contexto, a que lo cancelen). Anota cuándo terminó de verdad.
type ejecutorQueEspera struct {
	entro      chan struct{}
	liberar    chan struct{}
	respeta    bool
	terminado  atomic.Bool
	sync.Mutex // protege entro contra un segundo cierre
}

func (e *ejecutorQueEspera) Ejecutar(ctx context.Context, _ Entrada) (Resultado, error) {
	e.Lock()
	select {
	case <-e.entro:
	default:
		close(e.entro)
	}
	e.Unlock()
	defer e.terminado.Store(true)
	if e.respeta {
		select {
		case <-ctx.Done():
			return Resultado{}, ctx.Err()
		case <-e.liberar:
		}
		return Resultado{}, errors.New("liberado")
	}
	<-e.liberar
	return Resultado{}, errors.New("liberado")
}

func workerConCierreEnCurso(t *testing.T, ej Ejecutor) *Worker {
	t.Helper()
	w, _, reg, _ := montar(t, nil)
	w.Ejecutor = ej
	w.Intervalo = 5 * time.Millisecond
	sesionEnMemoria(t, w, domain.Sesion{ID: "libre", Workspace: "personal", Repo: "catalogo"}, "hola")
	registrarEn(reg, agente.Sesion{ID: "libre", Workspace: "personal", Repo: "catalogo"}, agente.Idle)
	_ = w.Cola.Encolar(Trabajo{Sesion: "libre", Workspace: "personal", Repo: "catalogo"}, time.Now())
	return w
}

// Deuda de M1.5: al apagar, quien llama espera a que el worker termine el cierre
// en curso antes de cerrar la memoria, y ese cierre interrumpido no gasta un
// intento: vuelve a pendiente para el siguiente arranque.
func TestPararEsperaAlCierreEnCursoYNoGastaUnIntento(t *testing.T) {
	ej := &ejecutorQueEspera{entro: make(chan struct{}), liberar: make(chan struct{}), respeta: true}
	w := workerConCierreEnCurso(t, ej)
	parar := w.Lanzar(context.Background())
	select {
	case <-ej.entro:
	case <-time.After(5 * time.Second):
		t.Fatal("el worker no tomó el cierre")
	}
	if !parar(5 * time.Second) {
		t.Fatal("el worker debía parar dentro del plazo")
	}
	if !ej.terminado.Load() {
		t.Fatal("parar volvió antes de que el cierre en curso terminara")
	}
	l, _ := w.Cola.Listar("", "", 1)
	if l[0].Estado != Pendiente || l[0].Intentos != 0 {
		t.Fatalf("lo interrumpido por el apagado queda pendiente y sin gastar intento: %+v", l[0])
	}
}

// Si el cierre en curso no responde al apagado, parar no cuelga el daemon: vence
// su plazo y lo dice.
func TestPararNoEsperaParaSiempre(t *testing.T) {
	ej := &ejecutorQueEspera{entro: make(chan struct{}), liberar: make(chan struct{})}
	defer close(ej.liberar)
	w := workerConCierreEnCurso(t, ej)
	parar := w.Lanzar(context.Background())
	<-ej.entro
	ini := time.Now()
	if parar(50 * time.Millisecond) {
		t.Fatal("el cierre sigue colgado: no puede haber parado")
	}
	if d := time.Since(ini); d > 2*time.Second {
		t.Fatalf("parar tardó %v", d)
	}
}
