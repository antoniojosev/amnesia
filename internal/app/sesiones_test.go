package app

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/adapters/memstore"
	"github.com/antoniojosev/amnesia/internal/agente"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/pty"
	"github.com/antoniojosev/amnesia/internal/workspace"
)

// claudeFalso es un "claude" que anota cómo lo lanzaron en su carpeta de trabajo
// (AMNESIA_WORKTREE) y sale: así se comprueba la línea de comando, el cwd y el
// entorno sin una sesión real. El rename atómico evita leer un archivo a medias.
const claudeFalso = `#!/bin/sh
d="$AMNESIA_WORKTREE"
{ for a in "$@"; do printf '%s\n' "$a"; done; } > "$d/.args.tmp"
{ printf 'cwd=%s\n' "$(pwd -P)"; printf 'config=%s\n' "$CLAUDE_CONFIG_DIR"; printf 'sesion=%s\n' "$AMNESIA_SESSION"; printf 'ws=%s\n' "$AMNESIA_WORKSPACE"; printf 'tarjeta=%s\n' "$AMNESIA_CARD"; printf 'ctx=%s\n' "$AMNESIA_CONTEXT"; printf 'ctxmd=%s\n' "$CLAUDE_CODE_ADDITIONAL_DIRECTORIES_CLAUDE_MD"; } > "$d/.env.tmp"
mv "$d/.env.tmp" "$d/.env"
mv "$d/.args.tmp" "$d/.args"
exit 0
`

type entornoSesiones struct {
	tr   *Trabajo
	ws   workspace.Workspace
	repo string // ruta real del repo de prueba
	ctx  context.Context
}

func nuevoEntornoSesiones(t *testing.T) *entornoSesiones {
	t.Helper()
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte(claudeFalso), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	raiz, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	repo := filepath.Join(raiz, "catalogo")
	if err := os.Mkdir(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"init", "-q", "-b", "main"},
		{"-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "--allow-empty", "-m", "x"},
	} {
		if out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	if err := os.Mkdir(filepath.Join(repo, "web"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(raiz, "notas"), 0o755); err != nil {
		t.Fatal(err)
	}

	svc, ctx := servicio(t) // tablero "ls"
	tr := &Trabajo{
		Svc: svc, Sesiones: agente.NuevoRegistro(), Binario: "true", URLDaemon: "http://127.0.0.1:1",
		DirRun: t.TempDir(), Memoria: &memstore.Almacenes{Dir: t.TempDir()},
		ConfigMCP: func(url, sesion string) map[string]any { return map[string]any{"mcpServers": map[string]any{}} },
	}
	tr.Terminales = pty.NuevoGestor(tr.AlCerrarTerminal)
	ws := workspace.Workspace{
		Nombre: "personal", Host: "h", Raiz: raiz,
		Repos:     workspace.Repos{Gestionados: []string{"catalogo"}},
		Identidad: workspace.Identidad{ClaudeConfigDir: t.TempDir()},
		Tablero:   workspace.Tablero{ID: "ls", Prefijo: "LS"},
	}
	tr.UsarWorkspaces([]workspace.Workspace{ws})
	t.Cleanup(func() { _ = tr.Memoria.Cerrar() }) // corre después de matar las terminales
	t.Cleanup(func() {
		tr.Terminales.TerminarTodas(time.Second)
		// El aviso de salida de cada terminal es asíncrono: se espera a que todas
		// las sesiones queden cerradas antes de cerrar la memoria.
		for limite := time.Now().Add(5 * time.Second); time.Now().Before(limite); time.Sleep(10 * time.Millisecond) {
			todas := true
			for _, s := range tr.Sesiones.Listar() {
				todas = todas && (s.Estado == agente.Terminada || s.Estado == agente.Fallo)
			}
			if todas {
				break
			}
		}
		time.Sleep(100 * time.Millisecond)
	})
	return &entornoSesiones{tr: tr, ws: ws, repo: repo, ctx: ctx}
}

// leerLanzamiento espera a que el claude falso anote cómo lo lanzaron.
func leerLanzamiento(t *testing.T, dir string) (args []string, env map[string]string) {
	t.Helper()
	limite := time.Now().Add(10 * time.Second)
	for {
		a, errA := os.ReadFile(filepath.Join(dir, ".args"))
		e, errE := os.ReadFile(filepath.Join(dir, ".env"))
		if errA == nil && errE == nil {
			env = map[string]string{}
			for _, l := range strings.Split(strings.TrimSpace(string(e)), "\n") {
				k, v, _ := strings.Cut(l, "=")
				env[k] = v
			}
			return strings.Split(strings.TrimSpace(string(a)), "\n"), env
		}
		if time.Now().After(limite) {
			t.Fatalf("claude no arrancó en %s", dir)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func valorDe(args []string, opcion string) string {
	for i, a := range args {
		if a == opcion && i+1 < len(args) {
			return args[i+1]
		}
	}
	return ""
}

func limpiarLanzamiento(dir string) {
	_ = os.Remove(filepath.Join(dir, ".args"))
	_ = os.Remove(filepath.Join(dir, ".env"))
}

func TestNuevaSesionSinTarjeta(t *testing.T) {
	e := nuevoEntornoSesiones(t)
	res, err := e.tr.NuevaSesion(e.ctx, PeticionSesion{Workspace: "personal", Repo: "catalogo", Autor: olga})
	if err != nil {
		t.Fatal(err)
	}
	se := res.Sesion
	if len(se.ID) != 36 || se.Tarjeta != "" || se.Tablero != "" {
		t.Fatalf("la sesión es sin tarjeta y con id de claude: %+v", se)
	}
	if se.Workspace != "personal" || se.Repo != "catalogo" || se.Dir != e.repo || se.Rama != "main" ||
		se.Herramienta != domain.HerramientaClaude || se.Origen != domain.OrigenAmnesia ||
		se.ConfigDir != e.ws.Identidad.ClaudeConfigDir || se.Host != "h" || se.Inicio.IsZero() || !se.Viva() {
		t.Fatalf("sesión: %+v", se)
	}
	if res.Terminal != IDTerminalSesion(se.ID) || !strings.HasPrefix(res.Terminal, "ses-") || res.Modelo != "opusplan" || res.Retomada || res.Existia {
		t.Fatalf("resultado: %+v", res)
	}

	args, env := leerLanzamiento(t, e.repo)
	if valorDe(args, "--session-id") != se.ID {
		t.Errorf("--session-id: %v", args)
	}
	if valorDe(args, "--model") != "opusplan" {
		t.Errorf("--model por defecto debe ser opusplan: %v", args)
	}
	if valorDe(args, "--settings") == "" || valorDe(args, "--mcp-config") == "" {
		t.Errorf("faltan --settings o --mcp-config: %v", args)
	}
	for _, a := range args {
		if a == "--resume" {
			t.Errorf("una sesión nueva no se retoma: %v", args)
		}
	}
	if env["cwd"] != e.repo || env["config"] != e.ws.Identidad.ClaudeConfigDir || env["sesion"] != se.ID || env["ws"] != "personal" || env["tarjeta"] != "" {
		t.Errorf("entorno: %v", env)
	}

	// Memoria del workspace.
	mem, _ := e.tr.Memoria.De("personal")
	g, err := mem.Sesion(e.ctx, se.ID)
	if err != nil || g.Repo != "catalogo" || g.Terminal != res.Terminal || g.Tarjeta != "" {
		t.Fatalf("memoria: %v %+v", err, g)
	}
	// Registro vivo (lo que ve la Mesa).
	s, ok := e.tr.Sesiones.Obtener(se.ID)
	if !ok || s.Workspace != "personal" || s.Repo != "catalogo" || s.Tarjeta != "" || s.Terminal != res.Terminal || s.Worktree != e.repo {
		t.Fatalf("registro: %v %+v", ok, s)
	}
	// Se ve en el listado, sin tarjeta, y los filtros funcionan.
	ls, err := e.tr.ListarSesiones(e.ctx, FiltroSesiones{Workspace: "personal", Repo: "catalogo"})
	if err != nil || len(ls) != 1 || ls[0].ID != se.ID || ls[0].Estado != agente.Preparando || ls[0].Tarjeta != "" {
		t.Fatalf("listado: %v %+v", err, ls)
	}
	for _, f := range []FiltroSesiones{{Repo: "otro"}, {Workspace: "nimbo"}, {Hilo: "h1"}, {Tarjeta: "LS-001"}, {Estado: "idle"}} {
		if ls, _ := e.tr.ListarSesiones(e.ctx, f); len(ls) != 0 {
			t.Errorf("filtro %+v no debía devolver nada: %+v", f, ls)
		}
	}
	// Sin tarjeta no se publica nada en el hub.
	if ts, _ := e.tr.Svc.hub.Tarjetas("ls"); len(ts) != 0 {
		t.Errorf("el hub no debía tocarse: %+v", ts)
	}
}

func TestNuevaSesionModeloDelWorkspaceYOverride(t *testing.T) {
	e := nuevoEntornoSesiones(t)
	ws := e.ws
	ws.Modelo = "sonnet"
	e.tr.UsarWorkspaces([]workspace.Workspace{ws})

	a := filepath.Join(e.repo, "web")
	res, err := e.tr.NuevaSesion(e.ctx, PeticionSesion{Workspace: "personal", Repo: "catalogo", Dir: "web"})
	if err != nil {
		t.Fatal(err)
	}
	args, env := leerLanzamiento(t, a)
	if valorDe(args, "--model") != "sonnet" || res.Modelo != "sonnet" {
		t.Errorf("el modelo del workspace: %v / %q", args, res.Modelo)
	}
	if env["cwd"] != a || res.Sesion.Dir != a {
		t.Errorf("dir relativa al repo: %v / %q", env, res.Sesion.Dir)
	}

	limpiarLanzamiento(a)
	res, err = e.tr.NuevaSesion(e.ctx, PeticionSesion{Workspace: "personal", Dir: a, Modelo: "opus"})
	if err != nil {
		t.Fatal(err)
	}
	args, _ = leerLanzamiento(t, a)
	if valorDe(args, "--model") != "opus" || res.Modelo != "opus" {
		t.Errorf("el override gana: %v / %q", args, res.Modelo)
	}
	if res.Sesion.Repo != "catalogo" {
		t.Errorf("el repo se deduce de la carpeta: %q", res.Sesion.Repo)
	}
}

func TestNuevaSesionConTarjeta(t *testing.T) {
	e := nuevoEntornoSesiones(t)
	tj, err := e.tr.Svc.CrearTarjeta(e.ctx, "ls", olga, NuevaTarjeta{Titulo: "algo"})
	if err != nil {
		t.Fatal(err)
	}
	res, err := e.tr.NuevaSesion(e.ctx, PeticionSesion{Workspace: "personal", Repo: "catalogo", Tarjeta: tj.ID, Autor: olga})
	if err != nil {
		t.Fatal(err)
	}
	if res.Sesion.Tarjeta != tj.ID || res.Sesion.Tablero != "ls" || res.Agente.Tarjeta != tj.ID || res.Agente.Tablero != "ls" {
		t.Fatalf("debe colgar de la tarjeta: %+v", res)
	}
	_, env := leerLanzamiento(t, e.repo)
	if env["tarjeta"] != tj.ID {
		t.Errorf("AMNESIA_CARD: %v", env)
	}
	got, _ := e.tr.Svc.Tarjeta("ls", tj.ID)
	if len(got.Sesiones) != 1 || got.Sesiones[0].ID != res.Sesion.ID {
		t.Fatalf("sesion.iniciada en el hub: %+v", got.Sesiones)
	}
	if len(e.tr.Objetivos()) != 1 {
		t.Errorf("el worktree de una sesión con tarjeta se vigila: %+v", e.tr.Objetivos())
	}
}

func TestNuevaSesionPeticionesInvalidas(t *testing.T) {
	e := nuevoEntornoSesiones(t)
	mem, _ := e.tr.Memoria.De("personal")
	if err := mem.GuardarHilo(e.ctx, domain.Hilo{ID: "h-cerrado", Workspace: "personal", Nombre: "viejo", Estado: domain.HiloCerrado}); err != nil {
		t.Fatal(err)
	}
	if err := mem.GuardarHilo(e.ctx, domain.Hilo{ID: "h-otro", Workspace: "nimbo", Nombre: "ajeno", Estado: domain.HiloAbierto}); err != nil {
		t.Fatal(err)
	}
	casos := []struct {
		nombre string
		p      PeticionSesion
		quiero error
	}{
		{"workspace desconocido", PeticionSesion{Workspace: "nada"}, ErrWorkspaceDesconocido},
		{"repo no declarado", PeticionSesion{Workspace: "personal", Repo: "otro"}, ErrPeticionSesion},
		{"repo con ruta", PeticionSesion{Workspace: "personal", Repo: "../x"}, ErrPeticionSesion},
		{"dir fuera del repo", PeticionSesion{Workspace: "personal", Repo: "catalogo", Dir: ".."}, ErrPeticionSesion},
		{"dir inexistente", PeticionSesion{Workspace: "personal", Repo: "catalogo", Dir: "nada"}, ErrDirInvalido},
		{"modelo con opción", PeticionSesion{Workspace: "personal", Modelo: "--x"}, ErrPeticionSesion},
		{"tablero sin tarjeta", PeticionSesion{Workspace: "personal", Tablero: "ls"}, ErrPeticionSesion},
		{"tablero ajeno", PeticionSesion{Workspace: "personal", Tablero: "otro", Tarjeta: "X-1"}, ErrPeticionSesion},
		{"tarjeta inexistente", PeticionSesion{Workspace: "personal", Tarjeta: "LS-999"}, domain.ErrTarjetaNoExiste},
		{"hilo inexistente", PeticionSesion{Workspace: "personal", Hilo: "nada"}, ErrPeticionSesion},
		{"hilo cerrado", PeticionSesion{Workspace: "personal", Hilo: "h-cerrado"}, ErrPeticionSesion},
		{"hilo de otro workspace", PeticionSesion{Workspace: "personal", Hilo: "h-otro"}, ErrPeticionSesion},
	}
	for _, c := range casos {
		if _, err := e.tr.NuevaSesion(e.ctx, c.p); !errors.Is(err, c.quiero) {
			t.Errorf("%s: %v, quiero %v", c.nombre, err, c.quiero)
		}
	}
	if ls, _ := e.tr.ListarSesiones(e.ctx, FiltroSesiones{}); len(ls) != 0 {
		t.Errorf("una petición inválida no deja sesiones: %+v", ls)
	}

	sin := &Trabajo{Svc: e.tr.Svc, Sesiones: agente.NuevoRegistro()}
	sin.UsarWorkspaces([]workspace.Workspace{e.ws})
	if _, err := sin.NuevaSesion(e.ctx, PeticionSesion{Workspace: "personal"}); !errors.Is(err, ErrSinMemoria) {
		t.Errorf("sin memoria: %v", err)
	}
	if _, err := sin.Retomar(e.ctx, "x", "", olga); !errors.Is(err, ErrSinMemoria) {
		t.Errorf("retomar sin memoria: %v", err)
	}
}

func TestNuevaSesionConHilo(t *testing.T) {
	e := nuevoEntornoSesiones(t)
	mem, _ := e.tr.Memoria.De("personal")
	if err := mem.GuardarHilo(e.ctx, domain.Hilo{ID: "checkout", Workspace: "personal", Nombre: "checkout", Estado: domain.HiloAbierto}); err != nil {
		t.Fatal(err)
	}
	res, err := e.tr.NuevaSesion(e.ctx, PeticionSesion{Workspace: "personal", Repo: "catalogo", Hilo: "checkout"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Sesion.Hilo != "checkout" || res.Agente.Hilo != "checkout" {
		t.Fatalf("hilo: %+v", res)
	}
	if ls, _ := e.tr.ListarSesiones(e.ctx, FiltroSesiones{Hilo: "checkout"}); len(ls) != 1 {
		t.Errorf("filtro por hilo: %+v", ls)
	}
}

// El hilo puede pedirse por su nombre (así lo escribe la persona): la sesión
// queda asignada a su id, que sale del hilo creado con CrearHilo.
func TestNuevaSesionConHiloPorNombre(t *testing.T) {
	e := nuevoEntornoSesiones(t)
	h, err := e.tr.CrearHilo(e.ctx, PeticionHilo{Workspace: "personal", Nombre: "Checkout del cliente", Repos: []string{"catalogo"}})
	if err != nil {
		t.Fatal(err)
	}
	res, err := e.tr.NuevaSesion(e.ctx, PeticionSesion{Workspace: "personal", Repo: "catalogo", Hilo: "checkout DEL cliente"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Sesion.Hilo != h.ID || res.Agente.Hilo != h.ID {
		t.Fatalf("la sesión lleva el id del hilo, no el nombre: %+v", res)
	}
}

func TestRetomarSesion(t *testing.T) {
	e := nuevoEntornoSesiones(t)
	res, err := e.tr.NuevaSesion(e.ctx, PeticionSesion{Workspace: "personal", Repo: "catalogo"})
	if err != nil {
		t.Fatal(err)
	}
	id := res.Sesion.ID
	leerLanzamiento(t, e.repo)

	// Viva: devuelve la misma terminal.
	if r, err := e.tr.Retomar(e.ctx, id, "", olga); !errors.Is(err, ErrSesionNoRetomable) {
		t.Fatalf("sin conversación guardada no se retoma: %v %+v", err, r)
	}
	transcripto := filepath.Join(e.ws.Identidad.ClaudeConfigDir, "projects", "-x", id+".jsonl")
	if err := os.MkdirAll(filepath.Dir(transcripto), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(transcripto, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	r, err := e.tr.Retomar(e.ctx, id, "", olga)
	if err != nil || !r.Existia || r.Terminal != res.Terminal {
		t.Fatalf("la terminal sigue viva: %v %+v", err, r)
	}

	// Se cierra la terminal: la memoria anota el fin.
	if err := e.tr.CerrarTerminal(res.Terminal, true); err != nil {
		t.Fatal(err)
	}
	mem, _ := e.tr.Memoria.De("personal")
	var cerrada domain.Sesion
	for limite := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if cerrada, _ = mem.Sesion(e.ctx, id); !cerrada.Fin.IsZero() {
			break
		}
		if time.Now().After(limite) {
			t.Fatal("la memoria no anotó el fin de la sesión")
		}
	}
	if cerrada.Resultado == "" {
		t.Error("falta el resultado")
	}
	if ls, _ := e.tr.ListarSesiones(e.ctx, FiltroSesiones{}); len(ls) != 1 || (ls[0].Estado != agente.Fallo && ls[0].Estado != agente.Terminada) {
		t.Fatalf("una sesión cerrada se lista como terminada o fallida: %+v", ls)
	}

	// Retomar: --resume, mismo id, misma carpeta, modelo del workspace; se reabre.
	limpiarLanzamiento(e.repo)
	r, err = e.tr.Retomar(e.ctx, id, "sonnet", olga)
	if err != nil {
		t.Fatal(err)
	}
	if !r.Retomada || r.Existia || r.Sesion.ID != id || r.Modelo != "sonnet" {
		t.Fatalf("resultado: %+v", r)
	}
	args, env := leerLanzamiento(t, e.repo)
	if valorDe(args, "--resume") != id || valorDe(args, "--model") != "sonnet" {
		t.Errorf("args: %v", args)
	}
	for _, a := range args {
		if a == "--session-id" {
			t.Errorf("--resume y --session-id no van juntos: %v", args)
		}
	}
	if env["cwd"] != e.repo || env["config"] != e.ws.Identidad.ClaudeConfigDir || env["sesion"] != id {
		t.Errorf("entorno: %v", env)
	}
	reabierta, _ := mem.Sesion(e.ctx, id)
	if !reabierta.Fin.IsZero() || reabierta.Resultado != "" || !reabierta.Inicio.Equal(cerrada.Inicio) {
		t.Errorf("se reabre con el inicio original: %+v (antes %+v)", reabierta, cerrada)
	}

	if _, err := e.tr.Retomar(e.ctx, "no-existe", "", olga); !errors.Is(err, ErrSesionNoExiste) {
		t.Errorf("sesión desconocida: %v", err)
	}
	if _, err := e.tr.Retomar(e.ctx, id, "--x", olga); !errors.Is(err, ErrPeticionSesion) {
		t.Errorf("modelo inválido: %v", err)
	}
}

func TestRetomarNoSoloClaude(t *testing.T) {
	e := nuevoEntornoSesiones(t)
	mem, _ := e.tr.Memoria.De("personal")
	se := domain.Sesion{ID: "cx-1", Workspace: "personal", Herramienta: domain.HerramientaCodex, Origen: domain.OrigenExterna, Inicio: time.Now()}
	if err := mem.GuardarSesion(e.ctx, se); err != nil {
		t.Fatal(err)
	}
	if _, err := e.tr.Retomar(e.ctx, "cx-1", "", olga); !errors.Is(err, ErrSesionNoRetomable) {
		t.Fatalf("%v", err)
	}
}

func TestListarSesionesSoloEnRegistroYOrden(t *testing.T) {
	svc, ctx := servicio(t)
	tr := &Trabajo{Svc: svc, Sesiones: agente.NuevoRegistro()} // sin memoria
	ws := workspace.Workspace{Nombre: "personal", Tablero: workspace.Tablero{ID: "ls"}}
	tr.UsarWorkspaces([]workspace.Workspace{ws})
	tr.Sesiones.Registrar(agente.Sesion{ID: "a", Agente: "claude", Workspace: "personal", Repo: "r1"})
	tr.Sesiones.Registrar(agente.Sesion{ID: "b", Agente: "claude", Tablero: "ls", Tarjeta: "LS-001"}) // el workspace sale del tablero
	tr.Sesiones.Actualizar("b", func(s *agente.Sesion) { s.Estado = agente.TeNecesita; s.Motivo = "permiso" })

	ls, err := tr.ListarSesiones(ctx, FiltroSesiones{})
	if err != nil || len(ls) != 2 {
		t.Fatalf("%v %+v", err, ls)
	}
	if ls[0].ID != "b" || ls[0].Estado != agente.TeNecesita || ls[0].Motivo != "permiso" || ls[0].Workspace != "personal" {
		t.Errorf("las que te necesitan primero: %+v", ls)
	}
	if ls, _ = tr.ListarSesiones(ctx, FiltroSesiones{Repo: "r1"}); len(ls) != 1 || ls[0].ID != "a" {
		t.Errorf("filtro por repo: %+v", ls)
	}
	if ls, _ = tr.ListarSesiones(ctx, FiltroSesiones{Estado: "te-necesita"}); len(ls) != 1 || ls[0].ID != "b" {
		t.Errorf("filtro por estado: %+v", ls)
	}
	if ls, _ = tr.ListarSesiones(ctx, FiltroSesiones{Limite: 1}); len(ls) != 1 {
		t.Errorf("límite: %+v", ls)
	}
}

func TestObjetivosIgnoraSesionesSinTablero(t *testing.T) {
	tr := &Trabajo{Sesiones: agente.NuevoRegistro()}
	tr.Sesiones.Registrar(agente.Sesion{ID: "a", Worktree: "/x", Workspace: "personal"})
	tr.Sesiones.Registrar(agente.Sesion{ID: "b", Worktree: "/y", Tablero: "ls", Tarjeta: "LS-001"})
	if o := tr.Objetivos(); len(o) != 1 || o[0].Worktree != "/y" {
		t.Fatalf("%+v", o)
	}
}

func TestContextosSinTarjeta(t *testing.T) {
	s, _ := servicio(t)
	c := Contextos{Svc: s}
	if txt, v, err := c.Tarjeta("ls", ""); txt != "" || v != 0 || err != nil {
		t.Errorf("Tarjeta sin tarjeta: %q %d %v", txt, v, err)
	}
	if txt, v, err := c.Inicio(agente.Sesion{ID: "s", Tablero: "ls"}); txt != "" || v != 0 || err != nil {
		t.Errorf("Inicio sin tarjeta ni memoria: %q %d %v", txt, v, err)
	}
	if txt := c.Sugerencia(agente.Sesion{ID: "s", Workspace: "personal"}, "lo que sea"); txt != "" {
		t.Errorf("Sugerencia sin memoria: %q", txt)
	}
	if txt, v := c.AvisoSpec("ls", "", 3); txt != "" || v != 3 {
		t.Errorf("AvisoSpec sin tarjeta: %q %d", txt, v)
	}
}

func TestResolverDirSesion(t *testing.T) {
	raiz, _ := filepath.EvalSymlinks(t.TempDir())
	fuera, _ := filepath.EvalSymlinks(t.TempDir())
	for _, d := range []string{"api/src", "web", "docs", "api/.claude/worktrees/x"} {
		if err := os.MkdirAll(filepath.Join(raiz, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(raiz, "api", "f.txt"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(fuera, filepath.Join(raiz, "api", "escape")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(raiz, "api", "src"), filepath.Join(raiz, "api", "adentro")); err != nil {
		t.Fatal(err)
	}
	ws := workspace.Workspace{Nombre: "w", Raiz: raiz, Repos: workspace.Repos{Gestionados: []string{"api", "web"}, Contexto: []string{"docs"}}}

	ok := []struct{ repo, dir, wantRepo, wantDir string }{
		{"", "", "", raiz},
		{"api", "", "api", raiz + "/api"},
		{"docs", "", "docs", raiz + "/docs"}, // un repo de contexto también vale
		{"api", "src", "api", raiz + "/api/src"},
		{"api", raiz + "/api/src", "api", raiz + "/api/src"}, // absoluta dentro del repo
		{"api", "adentro", "api", raiz + "/api/src"},         // symlink que se queda dentro
		{"api", ".claude/worktrees/x", "api", raiz + "/api/.claude/worktrees/x"},
		{"", raiz + "/api/src", "api", raiz + "/api/src"}, // el repo se deduce
		{"", raiz + "/web", "web", raiz + "/web"},
		{"", raiz, "", raiz},
	}
	for _, c := range ok {
		r, d, err := ResolverDirSesion(ws, c.repo, c.dir)
		if err != nil || r != c.wantRepo || d != c.wantDir {
			t.Errorf("(%q,%q) = (%q,%q,%v), quiero (%q,%q)", c.repo, c.dir, r, d, err, c.wantRepo, c.wantDir)
		}
	}
	mal := []struct {
		repo, dir string
		quiero    error
	}{
		{"nada", "", ErrPeticionSesion},      // no declarado
		{"../x", "", ErrPeticionSesion},      // nombre con ruta
		{"api/src", "", ErrPeticionSesion},   // nombre con separador
		{"api", "..", ErrPeticionSesion},     // sube fuera del repo
		{"api", "../web", ErrPeticionSesion}, // a otro repo
		{"api", "escape", ErrPeticionSesion}, // symlink hacia fuera
		{"api", fuera, ErrPeticionSesion},    // absoluta fuera
		{"", fuera, ErrPeticionSesion},       // absoluta fuera de la raíz
		{"api", "no-existe", ErrDirInvalido}, // no existe
		{"api", "f.txt", ErrDirInvalido},     // no es carpeta
		{"api", "src/../../web", ErrPeticionSesion},
	}
	for _, c := range mal {
		if _, _, err := ResolverDirSesion(ws, c.repo, c.dir); !errors.Is(err, c.quiero) {
			t.Errorf("(%q,%q): %v, quiero %v", c.repo, c.dir, err, c.quiero)
		}
	}
}

func TestIDTerminalSesion(t *testing.T) {
	if got := IDTerminalSesion("3f2a9c10-1111-4222-8333-444455556666"); got != "ses-3f2a9c10" {
		t.Errorf("%q", got)
	}
	if got := IDTerminalSesion("../Ab"); got != "ses-ab" {
		t.Errorf("se sanea: %q", got)
	}
	if got := IDTerminalSesion("---"); got != "ses-x" {
		t.Errorf("vacío tras sanear: %q", got)
	}
}

// preparadorFalso usa la carpeta del repo como worktree de la tarjeta.
type preparadorFalso struct{ dir string }

func (p preparadorFalso) Preparar(_ context.Context, _ workspace.Workspace, _, _, _, _, _, _, _ string) (workspace.Resultado, error) {
	return workspace.Resultado{Rama: "main", Base: "main", Worktree: p.dir}, nil
}

func (p preparadorFalso) Retomar(_ context.Context, _ workspace.Workspace, _, _, _ string) (workspace.Resultado, error) {
	return workspace.Resultado{Rama: "main", Worktree: p.dir}, nil
}

// fijarModeloTarjeta publica el campo "modelo" de la tarjeta por el hub, como lo hace
// POST .../campo o `amnesia card model`.
func fijarModeloTarjeta(t *testing.T, e *entornoSesiones, id, modelo string) {
	t.Helper()
	if err := e.tr.Svc.Campo(e.ctx, "ls", id, olga, "modelo", modelo); err != nil {
		t.Fatalf("fijar modelo %q: %v", modelo, err)
	}
}

// El modelo de una sesión se resuelve por prioridad: petición > tarjeta > workspace > opusplan.
func TestModeloPorPrioridadPeticionTarjetaWorkspace(t *testing.T) {
	e := nuevoEntornoSesiones(t)
	e.tr.Preparador = preparadorFalso{dir: e.repo}
	tj, err := e.tr.Svc.CrearTarjeta(e.ctx, "ls", olga, NuevaTarjeta{Titulo: "algo"})
	if err != nil {
		t.Fatal(err)
	}
	// Una terminal por intento: se cierra y se limpia lo que dejó el claude falso.
	nueva := func(p PeticionSesion) (ResultadoSesion, []string) {
		t.Helper()
		limpiarLanzamiento(e.repo)
		p.Workspace, p.Repo, p.Autor = "personal", "catalogo", olga
		res, err := e.tr.NuevaSesion(e.ctx, p)
		if err != nil {
			t.Fatal(err)
		}
		args, _ := leerLanzamiento(t, e.repo)
		return res, args
	}

	// 1. Sin nada fijado: opusplan, con o sin tarjeta.
	if res, args := nueva(PeticionSesion{Tarjeta: tj.ID}); res.Modelo != "opusplan" || valorDe(args, "--model") != "opusplan" {
		t.Errorf("por defecto opusplan: %q %v", res.Modelo, args)
	}
	// 2. El workspace fija el suyo.
	ws := e.ws
	ws.Modelo = "sonnet"
	e.tr.UsarWorkspaces([]workspace.Workspace{ws})
	if res, args := nueva(PeticionSesion{Tarjeta: tj.ID}); res.Modelo != "sonnet" || valorDe(args, "--model") != "sonnet" {
		t.Errorf("el del workspace: %q %v", res.Modelo, args)
	}
	// 3. La tarjeta gana sobre el workspace.
	fijarModeloTarjeta(t, e, tj.ID, "haiku")
	if res, args := nueva(PeticionSesion{Tarjeta: tj.ID}); res.Modelo != "haiku" || valorDe(args, "--model") != "haiku" {
		t.Errorf("el de la tarjeta gana al del workspace: %q %v", res.Modelo, args)
	}
	// 4. La petición gana sobre la tarjeta.
	if res, args := nueva(PeticionSesion{Tarjeta: tj.ID, Modelo: "opus"}); res.Modelo != "opus" || valorDe(args, "--model") != "opus" {
		t.Errorf("la petición gana a la tarjeta: %q %v", res.Modelo, args)
	}
	// 5. Una sesión sin tarjeta no hereda el modelo de ninguna.
	if res, args := nueva(PeticionSesion{}); res.Modelo != "sonnet" || valorDe(args, "--model") != "sonnet" {
		t.Errorf("sin tarjeta manda el workspace: %q %v", res.Modelo, args)
	}
	// 6. Quitar el modelo de la tarjeta devuelve al del workspace.
	fijarModeloTarjeta(t, e, tj.ID, "")
	if res, _ := nueva(PeticionSesion{Tarjeta: tj.ID}); res.Modelo != "sonnet" {
		t.Errorf("sin modelo en la tarjeta: %q", res.Modelo)
	}
}

func TestModeloDeLaTarjetaEnTrabajar(t *testing.T) {
	e := nuevoEntornoSesiones(t)
	e.tr.Preparador = preparadorFalso{dir: e.repo}
	tj, _ := e.tr.Svc.CrearTarjeta(e.ctx, "ls", olga, NuevaTarjeta{Titulo: "algo"})
	fijarModeloTarjeta(t, e, tj.ID, "haiku")

	// Trabajar: el de la tarjeta; --modelo lo pisa.
	res, err := e.tr.Trabajar(e.ctx, PeticionTrabajo{Tablero: "ls", Tarjeta: tj.ID, Repo: "catalogo", Autor: olga})
	if err != nil {
		t.Fatal(err)
	}
	args, _ := leerLanzamiento(t, e.repo)
	if valorDe(args, "--model") != "haiku" {
		t.Fatalf("Trabajar usa el modelo de la tarjeta: %v", args)
	}
	if err := e.tr.CerrarTerminal(res.Terminal, true); err != nil {
		t.Fatal(err)
	}
	for limite := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if s, ok := e.tr.Sesiones.Obtener(res.Sesion.ID); ok && (s.Estado == agente.Terminada || s.Estado == agente.Fallo) {
			break
		}
		if time.Now().After(limite) {
			t.Fatal("la sesión no terminó")
		}
	}
	limpiarLanzamiento(e.repo)
	if _, err := e.tr.Trabajar(e.ctx, PeticionTrabajo{Tablero: "ls", Tarjeta: tj.ID, Repo: "catalogo", Modelo: "opus", Autor: olga}); err != nil {
		t.Fatal(err)
	}
	if args, _ := leerLanzamiento(t, e.repo); valorDe(args, "--model") != "opus" {
		t.Errorf("--modelo gana a la tarjeta: %v", args)
	}

	// Una sesión nueva que cuelga de la tarjeta también usa su modelo.
	se, err := e.tr.NuevaSesion(e.ctx, PeticionSesion{Workspace: "personal", Repo: "catalogo", Tarjeta: tj.ID, Autor: olga})
	if err != nil {
		t.Fatal(err)
	}
	if se.Modelo != "haiku" {
		t.Fatalf("nueva sesión de la tarjeta: %q", se.Modelo)
	}
}

func TestRetomarConModeloDeLaTarjeta(t *testing.T) {
	e := nuevoEntornoSesiones(t)
	tj, _ := e.tr.Svc.CrearTarjeta(e.ctx, "ls", olga, NuevaTarjeta{Titulo: "algo"})
	res, err := e.tr.NuevaSesion(e.ctx, PeticionSesion{Workspace: "personal", Repo: "catalogo", Tarjeta: tj.ID, Autor: olga})
	if err != nil {
		t.Fatal(err)
	}
	id := res.Sesion.ID
	leerLanzamiento(t, e.repo)
	transcripto := filepath.Join(e.ws.Identidad.ClaudeConfigDir, "projects", "-x", id+".jsonl")
	if err := os.MkdirAll(filepath.Dir(transcripto), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(transcripto, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := e.tr.CerrarTerminal(res.Terminal, true); err != nil {
		t.Fatal(err)
	}
	for limite := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if s, ok := e.tr.Sesiones.Obtener(id); ok && (s.Estado == agente.Terminada || s.Estado == agente.Fallo) {
			break
		}
		if time.Now().After(limite) {
			t.Fatal("la sesión no terminó")
		}
	}
	fijarModeloTarjeta(t, e, tj.ID, "haiku")
	limpiarLanzamiento(e.repo)
	r, err := e.tr.Retomar(e.ctx, id, "", olga)
	if err != nil || r.Modelo != "haiku" {
		t.Fatalf("retomar usa el de la tarjeta: %v %+v", err, r)
	}
	if args, _ := leerLanzamiento(t, e.repo); valorDe(args, "--resume") != id || valorDe(args, "--model") != "haiku" {
		t.Errorf("args: %v", args)
	}
}

func TestModeloDeTarjetaInvalidoSeRechazaYSeIgnora(t *testing.T) {
	e := nuevoEntornoSesiones(t)
	tj, _ := e.tr.Svc.CrearTarjeta(e.ctx, "ls", olga, NuevaTarjeta{Titulo: "algo"})
	for _, malo := range []string{"--dangerously-skip-permissions", "con espacio", "-x"} {
		if err := e.tr.Svc.Campo(e.ctx, "ls", tj.ID, olga, "modelo", malo); err == nil {
			t.Errorf("el modelo %q no debía aceptarse", malo)
		}
	}
	// Un valor ya guardado que no sea válido (evento viejo o importado) nunca llega a claude.
	if got := modeloDeTarjeta(domain.Tarjeta{Modelo: "--mal"}); got != "" {
		t.Errorf("modelo inválido de la tarjeta: %q", got)
	}
	if got := modeloDeTarjeta(domain.Tarjeta{Modelo: "sonnet"}); got != "sonnet" {
		t.Errorf("modelo válido: %q", got)
	}
}

// El listado distingue las sesiones en curso del historial: este va después,
// como «terminada» con su resultado, y no se cuela entre las que te necesitan.
func TestListarSesionesHistorialDespuesDeLasVivas(t *testing.T) {
	e := nuevoEntornoSesiones(t)
	mem, _ := e.tr.Memoria.De("personal")
	base := time.Now().Add(-time.Hour)
	// Historial: una falló hace mucho, otra terminó bien.
	for i, r := range []string{"falló", "terminada"} {
		se := domain.Sesion{ID: "vieja-" + r, Workspace: "personal", Repo: "catalogo", Dir: e.repo, Herramienta: domain.HerramientaClaude,
			Origen: domain.OrigenAmnesia, Inicio: base.Add(time.Duration(i) * time.Minute), Fin: base.Add(time.Duration(i)*time.Minute + time.Second), Resultado: r}
		if err := mem.GuardarSesion(e.ctx, se); err != nil {
			t.Fatal(err)
		}
	}
	res, err := e.tr.NuevaSesion(e.ctx, PeticionSesion{Workspace: "personal", Repo: "catalogo"})
	if err != nil {
		t.Fatal(err)
	}
	ls, err := e.tr.ListarSesiones(e.ctx, FiltroSesiones{})
	if err != nil || len(ls) != 3 {
		t.Fatalf("%v %+v", err, ls)
	}
	if ls[0].ID != res.Sesion.ID || !ls[0].EnCurso {
		t.Errorf("la viva primero: %+v", ls[0])
	}
	if ls[1].ID != "vieja-terminada" || ls[2].ID != "vieja-falló" {
		t.Errorf("historial por inicio, la más reciente primero: %s %s", ls[1].ID, ls[2].ID)
	}
	for _, h := range ls[1:] {
		if h.EnCurso || h.Estado != agente.Terminada {
			t.Errorf("el historial es «terminada», no en curso: %+v", h)
		}
	}
	if ls[2].Resultado != "falló" {
		t.Errorf("cómo acabó se ve en Resultado: %+v", ls[2])
	}
	// Un fallo antiguo ya no sale como estado «falló».
	if f, _ := e.tr.ListarSesiones(e.ctx, FiltroSesiones{Estado: "falló"}); len(f) != 0 {
		t.Errorf("--estado falló no incluye el historial: %+v", f)
	}
	if v, _ := e.tr.ListarSesiones(e.ctx, FiltroSesiones{SoloVivas: true}); len(v) != 1 || v[0].ID != res.Sesion.ID {
		t.Errorf("solo vivas: %+v", v)
	}
	if h, _ := e.tr.ListarSesiones(e.ctx, FiltroSesiones{Estado: "terminada"}); len(h) != 2 {
		t.Errorf("--estado terminada: el historial, no la viva: %+v", h)
	}
}

// El filtro de estado se aplica antes del límite: una viva no se pierde por tener
// más historial que el límite.
func TestListarSesionesFiltroDeEstadoAntesDelLimite(t *testing.T) {
	e := nuevoEntornoSesiones(t)
	mem, _ := e.tr.Memoria.De("personal")
	base := time.Now().Add(-time.Hour)
	for i := 0; i < 8; i++ {
		se := domain.Sesion{ID: "h" + string(rune('a'+i)), Workspace: "personal", Dir: e.repo, Herramienta: domain.HerramientaClaude,
			Origen: domain.OrigenAmnesia, Inicio: base.Add(time.Duration(i+1) * time.Minute), Fin: base.Add(time.Duration(i+1)*time.Minute + time.Second), Resultado: "terminada"}
		if err := mem.GuardarSesion(e.ctx, se); err != nil {
			t.Fatal(err)
		}
	}
	// La viva es la más antigua: con límite 3 y sin filtrar antes se perdería.
	viva := domain.Sesion{ID: "viva", Workspace: "personal", Dir: e.repo, Herramienta: domain.HerramientaClaude, Origen: domain.OrigenAmnesia, Inicio: base}
	if err := mem.GuardarSesion(e.ctx, viva); err != nil {
		t.Fatal(err)
	}
	e.tr.Sesiones.Registrar(agente.Sesion{ID: "viva", Agente: "claude", Workspace: "personal", Terminal: "ses-viva", Worktree: e.repo})
	e.tr.Sesiones.Actualizar("viva", func(s *agente.Sesion) { s.Estado = agente.Trabajando })

	if ls, _ := e.tr.ListarSesiones(e.ctx, FiltroSesiones{Estado: "trabajando", Limite: 3}); len(ls) != 1 || ls[0].ID != "viva" {
		t.Errorf("la viva entra aunque haya más historial que el límite: %+v", ls)
	}
	ls, _ := e.tr.ListarSesiones(e.ctx, FiltroSesiones{Limite: 3})
	if len(ls) != 3 || ls[0].ID != "viva" {
		t.Errorf("sin filtro: las vivas primero y el total no pasa del límite: %+v", ls)
	}
	if ls, _ = e.tr.ListarSesiones(e.ctx, FiltroSesiones{Estado: "terminada", Limite: 3}); len(ls) != 3 || ls[0].ID != "hh" {
		t.Errorf("terminada con límite: las 3 más recientes: %+v", ls)
	}
}

// Los campos de agente.Sesion que leían los clientes de /api/sesiones siguen en el JSON.
func TestSesionVistaConservaLosCamposDeAgente(t *testing.T) {
	e := nuevoEntornoSesiones(t)
	res, err := e.tr.NuevaSesion(e.ctx, PeticionSesion{Workspace: "personal", Repo: "catalogo"})
	if err != nil {
		t.Fatal(err)
	}
	e.tr.Sesiones.Actualizar(res.Sesion.ID, func(s *agente.Sesion) {
		s.Estado = agente.Idle
		s.UltimoMsg = "hecho"
		s.Tocado = true
		s.SpecVista = 2
	})
	ls, _ := e.tr.ListarSesiones(e.ctx, FiltroSesiones{})
	b, err := json.Marshal(ls[0])
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	for _, campo := range []string{"id", "agente", "tablero", "tarjeta", "terminal", "worktree", "workspace", "repo", "estado", "desde", "spec_vista", "ultimo_mensaje", "tocado", "viva"} {
		if _, ok := m[campo]; !ok && campo != "tablero" && campo != "tarjeta" { // vacíos se omiten en domain.Sesion
			t.Errorf("falta el campo %q en %s", campo, b)
		}
	}
	if m["agente"] != "claude" || m["worktree"] != e.repo || m["ultimo_mensaje"] != "hecho" || m["tocado"] != true || m["spec_vista"] != float64(2) || m["viva"] != true {
		t.Errorf("valores: %s", b)
	}
	// Se lee como agente.Sesion, como hace `amnesia term ls` con un daemon de otra versión.
	var a agente.Sesion
	if err := json.Unmarshal(b, &a); err != nil || a.Worktree != e.repo || a.Estado != agente.Idle || a.Terminal != res.Terminal {
		t.Errorf("como agente.Sesion: %v %+v", err, a)
	}
}

func TestSesionesHeredanLaCarpetaDeContexto(t *testing.T) {
	e := nuevoEntornoSesiones(t)
	carpeta := filepath.Join(e.ws.Raiz, "notas")
	ws := e.ws
	ws.Contexto = workspace.Contexto{Carpeta: carpeta}
	e.tr.UsarWorkspaces([]workspace.Workspace{ws})

	// Sesión en un repo: la carpeta llega por --add-dir, con su línea y su entorno.
	res, err := e.tr.NuevaSesion(e.ctx, PeticionSesion{Workspace: "personal", Repo: "catalogo", Autor: olga})
	if err != nil {
		t.Fatal(err)
	}
	args, env := leerLanzamiento(t, e.repo)
	if valorDe(args, "--add-dir") != carpeta || !strings.Contains(valorDe(args, "--append-system-prompt"), carpeta) {
		t.Fatalf("args: %v", args)
	}
	if env["ctx"] != carpeta || env["ctxmd"] != "1" {
		t.Fatalf("entorno: %v", env)
	}
	if b, _ := os.ReadFile(valorDe(args, "--settings")); strings.Contains(string(b), "autoMemoryDirectory") {
		t.Fatalf("sin memoria compartida no se cambia la memoria: %s", b)
	}
	_ = res
	limpiarLanzamiento(e.repo)

	// Sesión del workspace (sin repo ni carpeta): abre en la carpeta de contexto,
	// con la memoria compartida si está encendida.
	ws.Contexto.MemoriaCompartida = true
	e.tr.UsarWorkspaces([]workspace.Workspace{ws})
	res, err = e.tr.NuevaSesion(e.ctx, PeticionSesion{Workspace: "personal", Autor: olga})
	if err != nil {
		t.Fatal(err)
	}
	args, env = leerLanzamiento(t, carpeta)
	if env["cwd"] != carpeta || res.Sesion.Dir != carpeta || res.Sesion.Repo != "" {
		t.Fatalf("la sesión del workspace abre en la carpeta de contexto: %v %+v", env, res.Sesion)
	}
	var cfg map[string]any
	b, _ := os.ReadFile(valorDe(args, "--settings"))
	if err := json.Unmarshal(b, &cfg); err != nil || cfg["autoMemoryDirectory"] != ws.MemoriaContexto() || ws.MemoriaContexto() == "" {
		t.Fatalf("memoria compartida: %v %s", err, b)
	}
	limpiarLanzamiento(carpeta)

	// Una tarjeta puede apagarla.
	tj, err := e.tr.Svc.CrearTarjeta(e.ctx, "ls", olga, NuevaTarjeta{Titulo: "sin contexto"})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.tr.Svc.Campo(e.ctx, "ls", tj.ID, olga, "sin_contexto", true); err != nil {
		t.Fatal(err)
	}
	if _, err := e.tr.NuevaSesion(e.ctx, PeticionSesion{Workspace: "personal", Repo: "catalogo", Tarjeta: tj.ID, Autor: olga}); err != nil {
		t.Fatal(err)
	}
	args, env = leerLanzamiento(t, e.repo)
	if valorDe(args, "--add-dir") != "" || env["ctx"] != "" || env["ctxmd"] != "" {
		t.Fatalf("la tarjeta apagó el contexto: %v %v", args, env)
	}
	if b, _ := os.ReadFile(valorDe(args, "--settings")); strings.Contains(string(b), "autoMemoryDirectory") {
		t.Fatalf("tampoco la memoria compartida: %s", b)
	}
}
