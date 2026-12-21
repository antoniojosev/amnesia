package app

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/adapters/memstore"
	"github.com/antoniojosev/amnesia/internal/agente"
	"github.com/antoniojosev/amnesia/internal/canal"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/pty"
	"github.com/antoniojosev/amnesia/internal/workspace"
)

// mundoMandar es un Trabajo con canal (sobre memoria real), dos workspaces y terminales PTY reales.
func mundoMandar(t *testing.T) *Trabajo {
	t.Helper()
	tr := trabajoConTerminales(t)
	tr.Memoria = &memstore.Almacenes{Dir: t.TempDir()}
	t.Cleanup(func() { _ = tr.Memoria.Cerrar() })
	tr.UsarWorkspaces([]workspace.Workspace{
		{Nombre: "acme", Host: "h", Raiz: t.TempDir()},
		{Nombre: "otro", Host: "h", Raiz: t.TempDir()},
	})
	av, err := NuevoCanal(tr, nil, canal.Presupuesto{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(av.Canal.Cerrar)
	return tr
}

// sesionViva registra una sesión de claude con su terminal viva.
func sesionViva(t *testing.T, tr *Trabajo, id, ws, persona string, estado agente.Estado) {
	t.Helper()
	term := id + "-term"
	if _, err := tr.Terminales.Crear(pty.Opciones{ID: term, Workspace: ws, Persona: persona, Dir: t.TempDir(), Cmd: []string{"sleep", "60"}, Env: entornoPTY()}); err != nil {
		t.Fatal(err)
	}
	tr.Sesiones.Registrar(agente.Sesion{ID: id, Agente: "claude", Workspace: ws, Persona: persona, Terminal: term})
	tr.Sesiones.Actualizar(id, func(s *agente.Sesion) { s.Estado = estado })
}

func idsDe(ds []Destino) string {
	var ids []string
	for _, d := range ds {
		ids = append(ids, d.ID)
	}
	return strings.Join(ids, ",")
}

// Los destinos son las sesiones vivas del mismo workspace y de la misma persona, sin la propia terminal.
func TestDestinosSonLasSesionesVivasDelMismoWorkspaceYPersona(t *testing.T) {
	tr := mundoMandar(t)
	origen := terminalConGuion(t, tr, pty.Opciones{ID: "sh-1", Workspace: "acme", Persona: "ana"}, guionQueFalla())
	esperarComandoTerminado(t, origen)
	sesionViva(t, tr, "s-trabaja", "acme", "ana", agente.Trabajando)
	sesionViva(t, tr, "s-necesita", "acme", "ana", agente.TeNecesita)
	sesionViva(t, tr, "s-idle", "acme", "ana", agente.Idle)
	sesionViva(t, tr, "s-terminada", "acme", "ana", agente.Terminada)
	sesionViva(t, tr, "s-fallo", "acme", "ana", agente.Fallo)
	sesionViva(t, tr, "s-otro-ws", "otro", "ana", agente.Trabajando)
	sesionViva(t, tr, "s-de-luis", "acme", "luis", agente.Trabajando)
	// Una sesión cuya terminal ya murió tampoco sirve: nadie leería el aviso.
	sesionViva(t, tr, "s-sin-terminal", "acme", "ana", agente.Idle)
	if x, err := tr.Terminales.Obtener("s-sin-terminal-term"); err == nil {
		x.Terminar(time.Second)
		for tope := time.Now().Add(5 * time.Second); x.Info().Viva && time.Now().Before(tope); time.Sleep(10 * time.Millisecond) {
		}
	}
	// La sesión que corre en la propia terminal de origen no se ofrece a sí misma.
	tr.Sesiones.Registrar(agente.Sesion{ID: "s-propia", Agente: "claude", Workspace: "acme", Persona: "ana", Terminal: "sh-1"})
	tr.Sesiones.Actualizar("s-propia", func(s *agente.Sesion) { s.Estado = agente.Trabajando })

	ds, err := tr.DestinosDe("sh-1")
	if err != nil {
		t.Fatal(err)
	}
	// Las que te necesitan primero, luego por antigüedad.
	if idsDe(ds) != "s-necesita,s-trabaja,s-idle" {
		t.Fatalf("destinos: %s", idsDe(ds))
	}
	if d := ds[0]; d.Agente != "claude" || d.Estado != "te-necesita" || d.Terminal != "s-necesita-term" || d.Manual {
		t.Fatalf("un destino dice quién es: %+v", d)
	}
	if _, err := tr.DestinosDe("no-existe"); !errors.Is(err, pty.ErrNoExiste) {
		t.Fatalf("terminal inexistente: %v", err)
	}
}

func TestDestinosDeUnaShellSinWorkspaceNoHay(t *testing.T) {
	tr := mundoMandar(t)
	suelta := terminalConGuion(t, tr, pty.Opciones{ID: "sh-9"}, guionQueFalla())
	esperarComandoTerminado(t, suelta)
	sesionViva(t, tr, "s1", "acme", "", agente.Idle)
	if _, err := tr.DestinosDe("sh-9"); !errors.Is(err, ErrTerminalSinWorkspace) {
		t.Fatalf("una shell sin workspace no tiene a quién mandar: %v", err)
	}
	if _, err := tr.MandarSalida("sh-9", "s1", Cuanto{Modo: CuantoUltimo}); !errors.Is(err, ErrTerminalSinWorkspace) {
		t.Fatalf("tampoco manda: %v", err)
	}
}

// MandarSalida deja en la sesión elegida un aviso mandado con la salida recortada y sin secretos.
func TestMandarSalidaDejaUnAvisoMandadoSinSecretos(t *testing.T) {
	tr := mundoMandar(t)
	origen := terminalConGuion(t, tr, pty.Opciones{ID: "sh-1", Workspace: "acme", Persona: "ana"}, guionQueFalla())
	esperarComandoTerminado(t, origen)
	sesionViva(t, tr, "s1", "acme", "ana", agente.Trabajando)
	sesionViva(t, tr, "s2", "acme", "ana", agente.Idle)
	sesionViva(t, tr, "s-otro", "otro", "ana", agente.Idle)

	m, err := tr.MandarSalida("sh-1", "s1", Cuanto{Modo: CuantoFallo})
	if err != nil || m.Destino.ID != "s1" || m.Comandos != 1 || m.Cuanto != "fallo" {
		t.Fatalf("mandar: %+v %v", m, err)
	}
	e, err := tr.Avisos.Canal.Pendientes(context.Background(), "s1", canal.Opciones{})
	if err != nil || len(e.Completos) != 1 {
		t.Fatalf("pendientes de s1: %+v %v", e, err)
	}
	a := e.Completos[0]
	salida, ok := canal.Mandado(a)
	if !ok || a.Prioridad != domain.PrioridadNormal || a.Clave != "terminal:sh-1" {
		t.Fatalf("aviso: %+v", a)
	}
	for _, quiero := range []string{"undefined: calcular", "--- FAIL: TestTotales", "falló (código 2)", "GITHUB_TOKEN=••••••"} {
		if !strings.Contains(salida, quiero) {
			t.Errorf("falta %q en:\n%s", quiero, salida)
		}
	}
	if strings.Contains(salida, tokenDePrueba) || strings.Contains(e.Texto(""), tokenDePrueba) {
		t.Fatalf("el token llegó al aviso:\n%s", salida)
	}
	if !strings.Contains(a.Resumen, "Una persona te manda la salida de la terminal sh-1 (comando «") || !strings.Contains(a.Resumen, "make test") {
		t.Fatalf("resumen: %q", a.Resumen)
	}
	// Nadie más recibe nada: ni la otra sesión del workspace ni la de otro workspace.
	for _, otra := range []string{"s2", "s-otro"} {
		if _, ok := tr.Avisos.Canal.Alcance(otra); ok {
			if e, _ := tr.Avisos.Canal.Pendientes(context.Background(), otra, canal.Opciones{}); !e.Vacia() {
				t.Fatalf("%s no la eligió nadie: %+v", otra, e)
			}
		}
	}
	// Un destino fuera del workspace, que ya no vive o que no existe es el mismo error.
	for _, malo := range []string{"s-otro", "no-existe", "sh-1"} {
		if _, err := tr.MandarSalida("sh-1", malo, Cuanto{Modo: CuantoUltimo}); !errors.Is(err, ErrDestinoNoValido) {
			t.Errorf("destino %q: %v", malo, err)
		}
	}
	if _, ok := tr.Avisos.Canal.Alcance("s-otro"); ok {
		t.Fatal("un destino rechazado no debe quedar seguido por el canal")
	}
}

func TestMandarSalidaSinCanalOSinSalida(t *testing.T) {
	tr := mundoMandar(t)
	origen := terminalConGuion(t, tr, pty.Opciones{ID: "sh-1", Workspace: "acme", Persona: "ana"}, guionQuePasa)
	esperarComandoTerminado(t, origen)
	sesionViva(t, tr, "s1", "acme", "ana", agente.Idle)
	// Ningún comando falló: con cuanto=fallo no hay nada que mandar, y nada queda pendiente.
	if _, err := tr.MandarSalida("sh-1", "s1", Cuanto{Modo: CuantoFallo}); !errors.Is(err, ErrNadaQueMandar) {
		t.Fatalf("sin comando fallido: %v", err)
	}
	if _, ok := tr.Avisos.Canal.Alcance("s1"); ok {
		if e, _ := tr.Avisos.Canal.Pendientes(context.Background(), "s1", canal.Opciones{}); !e.Vacia() {
			t.Fatalf("no se manda lo vacío: %+v", e)
		}
	}
	if m, err := tr.MandarSalida("sh-1", "s1", Cuanto{Modo: CuantoUltimo}); err != nil || m.Comandos != 1 {
		t.Fatalf("el último comando (que fue bien) sí se puede mandar: %+v %v", m, err)
	}

	sin := trabajoConTerminales(t) // sin memoria ni canal
	if _, err := sin.MandarSalida("x", "y", Cuanto{Modo: CuantoUltimo}); !errors.Is(err, ErrSinCanalMandar) {
		t.Fatalf("sin canal: %v", err)
	}
}

// La Terminal general abre shells sin persona, y las sesiones que lanza amnesia llevan la persona del daemon
// (Trabajo.Persona): con una persona configurada, que es el uso normal, una shell suelta tiene que ver igualmente
// las sesiones de su workspace, y su persona efectiva es la del daemon.
func TestDestinosDeUnaShellSueltaConPersonaDelDaemon(t *testing.T) {
	tr := mundoMandar(t) // Trabajo.Persona = "ana"
	raiz, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	tr.UsarWorkspaces([]workspace.Workspace{{Nombre: "acme", Host: "h", Raiz: raiz}, {Nombre: "otro", Host: "h", Raiz: t.TempDir()}})
	sh, err := tr.AbrirShellAisladoCon(raiz, "")
	if err != nil {
		t.Fatal(err)
	}
	if sh.Persona != "" || sh.Workspace != "" {
		t.Fatalf("la shell de la Terminal general no lleva persona ni workspace: %+v", sh)
	}
	if p := tr.personaDe(sh); p != "ana" {
		t.Fatalf("su persona efectiva es la del daemon: %q", p)
	}
	sesionViva(t, tr, "s-acme", "acme", "ana", agente.Idle)
	sesionViva(t, tr, "s-otro-ws", "otro", "ana", agente.Idle)
	sesionViva(t, tr, "s-de-luis", "acme", "luis", agente.Idle)

	ds, err := tr.DestinosDe(sh.ID)
	if err != nil {
		t.Fatal(err)
	}
	if idsDe(ds) != "s-acme" {
		t.Fatalf("una shell suelta del workspace acme ve las sesiones vivas de su workspace y persona: %q", idsDe(ds))
	}
	if _, err := tr.MandarSalida(sh.ID, "s-acme", Cuanto{Modo: CuantoPantalla}); err != nil && !errors.Is(err, ErrNadaQueMandar) {
		t.Fatalf("mandar desde una shell suelta: %v", err)
	}

	// Al revés: una terminal de tarjeta (con persona) y una shell suelta (sin ella) son de la misma persona.
	if tr.personaDe(pty.Info{Persona: "ana"}) != tr.personaDe(pty.Info{}) {
		t.Fatal("una shell suelta y una de tarjeta son de la misma persona")
	}
	if tr.personaDe(pty.Info{Persona: "luis"}) == tr.personaDe(pty.Info{}) {
		t.Fatal("una terminal de otra persona sigue siendo de otra")
	}
}
