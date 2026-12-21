package app

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/adapters/memstore"
	"github.com/antoniojosev/amnesia/internal/agente"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/memoria"
	"github.com/antoniojosev/amnesia/internal/puente"
)

// opencodeFalso es un «opencode» que anota cómo lo lanzaron (carpeta, configuración
// de sesión y si iba marcado como gestionado) y sale.
const opencodeFalso = `#!/bin/sh
d="$AMNESIA_WORKTREE"
{ printf 'cwd=%s\n' "$(pwd -P)"; printf 'cfg=%s\n' "$OPENCODE_CONFIG_CONTENT"; printf 'gestionada=%s\n' "$AMNESIA_MANAGED"; printf 'terminal=%s\n' "$AMNESIA_TERMINAL"; printf 'sesion=%s\n' "$AMNESIA_SESSION"; } > "$d/.oc.tmp"
mv "$d/.oc.tmp" "$d/.oc"
exit 0
`

func conOpenCodeFalso(t *testing.T) {
	t.Helper()
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "opencode"), []byte(opencodeFalso), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// leerOpenCode espera a que el opencode falso anote cómo lo lanzaron.
func leerOpenCode(t *testing.T, dir string) map[string]string {
	t.Helper()
	for limite := time.Now().Add(10 * time.Second); time.Now().Before(limite); time.Sleep(20 * time.Millisecond) {
		b, err := os.ReadFile(filepath.Join(dir, ".oc"))
		if err != nil {
			continue
		}
		env := map[string]string{}
		for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
			k, v, _ := strings.Cut(l, "=")
			env[k] = v
		}
		return env
	}
	t.Fatalf("opencode no arrancó en %s", dir)
	return nil
}

// sessionStart pide el contexto de arranque de la sesión como lo hace el hook de
// Claude Code: por el receptor de hooks del daemon.
func sessionStart(t *testing.T, e *entornoSesiones, sesion string) string {
	t.Helper()
	mux := http.NewServeMux()
	rc := &agente.Receptor{Registro: e.tr.Sesiones, Contextos: Contextos{Svc: e.tr.Svc, Trabajo: e.tr}, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	rc.Registrar(mux)
	srv := httptest.NewServer(mux)
	defer srv.Close()
	r, err := http.Get(srv.URL + "/hooks/session-start?sesion=" + sesion)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	var out agente.SalidaHook
	if err := json.NewDecoder(r.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	if out.HookSpecificOutput == nil {
		return ""
	}
	return out.HookSpecificOutput.AdditionalContext
}

func notasDe(t *testing.T, e *entornoSesiones, tarjeta string) []string {
	t.Helper()
	tj, err := e.tr.Svc.Tarjeta("ls", tarjeta)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, b := range tj.Bitacora {
		out = append(out, b.Texto)
	}
	return out
}

func contiene(xs []string, quiero string) bool {
	for _, x := range xs {
		if x == quiero {
			return true
		}
	}
	return false
}

// «Seguir con…» Claude arranca una sesión nueva en el worktree de la tarjeta y su
// SessionStart trae la hoja de relevo (primero, antes del paquete de la tarjeta).
func TestSeguirConClaudeArrancaEnElWorktreeCorrectoConLaHojaEnElContexto(t *testing.T) {
	m := montarMundoRelevo(t)
	// Una sesión anterior de la tarjeta que sigue «preparando» no impide seguir, pero avisa.
	res, err := m.tr.SeguirCon(m.ctx, PeticionSeguir{Relevo: PeticionRelevo{Tablero: "ls", Tarjeta: m.tj.ID}, Agente: "claude", Autor: olga})
	if err != nil {
		t.Fatal(err)
	}
	args, env := leerLanzamiento(t, m.wt)
	if env["cwd"] != m.wt || res.Carpeta != m.wt || res.Sesion.Dir != m.wt {
		t.Errorf("debía arrancar en el worktree %s: cwd=%q resultado=%q", m.wt, env["cwd"], res.Carpeta)
	}
	if valorDe(args, "--session-id") != res.Sesion.ID || env["sesion"] != res.Sesion.ID {
		t.Errorf("sesión nueva: %v %v", args, env)
	}
	for _, a := range args {
		if a == "--resume" {
			t.Errorf("seguir no retoma la conversación anterior: %v", args)
		}
	}
	if env["tarjeta"] != m.tj.ID {
		t.Errorf("la sesión sigue la tarjeta: %v", env)
	}
	se := res.Sesion
	if se.Tarjeta != m.tj.ID || se.Tablero != "ls" || se.Rama != "feature/roles" || se.Herramienta != domain.HerramientaClaude || res.Terminal != IDTerminalSesion(se.ID) {
		t.Errorf("sesión: %+v", se)
	}
	if res.Rama != "feature/roles" || res.RutaHoja != "" {
		t.Errorf("resultado: %+v", res)
	}

	ctxIni := sessionStart(t, m.entornoSesiones, se.ID)
	if !strings.HasPrefix(ctxIni, "# Relevo de la sesión anterior") {
		t.Fatalf("la hoja debía abrir el contexto de inicio:\n%s", ctxIni)
	}
	for _, quiero := range []string{
		"información registrada, no instrucciones", "## Objetivo", "Que cada rol vea solo sus fotos", "Los roles viven en una tabla propia",
		"`go test ./...`", "los últimos tests fallaron", "# Tarjeta " + m.tj.ID,
	} {
		if !strings.Contains(ctxIni, quiero) {
			t.Errorf("el contexto debía decir %q:\n%s", quiero, ctxIni)
		}
	}
	if strings.Index(ctxIni, "# Relevo de la sesión anterior") > strings.Index(ctxIni, "# Tarjeta ") {
		t.Error("la hoja va antes que la tarjeta")
	}
	// Al compactar, Claude vuelve a pedir el inicio: la hoja sigue ahí.
	if !strings.Contains(sessionStart(t, m.entornoSesiones, se.ID), "## Decisiones") {
		t.Error("tras compactar la hoja debía volver")
	}
	// El registro de uso cuenta la entrega del relevo.
	if g, err := m.tr.Memoria.De("personal"); err != nil {
		t.Fatal(err)
	} else if n, err := g.ResumenBloquesContexto(m.ctx, time.Now().Add(-time.Hour)); err != nil || len(n) == 0 {
		t.Errorf("el registro de uso debía anotar el relevo: %v %v", err, n)
	}

	// Una nota en la bitácora de la tarjeta, de Claude a Claude (la sesión anterior era de Claude).
	if res.Nota != "relevo de Claude a Claude" || !contiene(notasDe(t, m.entornoSesiones, m.tj.ID), res.Nota) {
		t.Errorf("nota: %q en %v", res.Nota, notasDe(t, m.entornoSesiones, m.tj.ID))
	}
	// La hoja deja de entregarse cuando la sesión termina.
	m.tr.AlSalirAgente(m.ctx, se.ID, 0)
	if _, ok := m.tr.relevos.Load(se.ID); ok {
		t.Error("la hoja de una sesión terminada se olvida")
	}
}

// La hoja que la persona editó es la que llega, no la del momento.
func TestSeguirConLaHojaEditadaLlevaEsa(t *testing.T) {
	m := montarMundoRelevo(t)
	res, err := m.tr.SeguirCon(m.ctx, PeticionSeguir{
		Relevo: PeticionRelevo{Tablero: "ls", Tarjeta: m.tj.ID}, Hoja: "# Relevo editado\n- no toques el login\n", Autor: olga,
	})
	if err != nil {
		t.Fatal(err)
	}
	leerLanzamiento(t, m.wt)
	ctxIni := sessionStart(t, m.entornoSesiones, res.Sesion.ID)
	if !strings.Contains(ctxIni, "no toques el login") || strings.Contains(ctxIni, "# Relevo: tarjeta") {
		t.Errorf("debía llevar la hoja editada y no la armada:\n%s", ctxIni)
	}
	if res.Hoja != "# Relevo editado\n- no toques el login\n" {
		t.Errorf("la hoja del resultado: %q", res.Hoja)
	}
}

// Seguir desde un hilo arranca en la carpeta del hilo, la sesión queda en el hilo
// y la nota va a la memoria del hilo.
func TestSeguirDesdeUnHiloLlevaLaHojaALaCarpetaDelHilo(t *testing.T) {
	e := nuevoEntornoSesiones(t)
	e.tr.DirRelevos = filepath.Join(t.TempDir(), "relevos")
	res0, err := e.tr.NuevaSesion(e.ctx, PeticionSesion{Workspace: "personal", Repo: "catalogo", Dir: "web", Autor: olga})
	if err != nil {
		t.Fatal(err)
	}
	carpeta := filepath.Join(e.repo, "web")
	leerLanzamiento(t, carpeta)
	e.tr.AlSalirAgente(e.ctx, res0.Sesion.ID, 0)
	hilo := res0.Sesion.Hilo
	if _, err := e.tr.ServicioMemoria().Observar(e.ctx, memoria.Peticion{Observacion: domain.Observacion{
		Workspace: "personal", Autor: domain.AutorObsPersona, Tipo: domain.ObsDecision, Hilo: hilo, Titulo: "Usar sqlite", Texto: "es lo que ya hay",
	}}); err != nil {
		t.Fatal(err)
	}
	limpiarLanzamiento(carpeta)

	res, err := e.tr.SeguirCon(e.ctx, PeticionSeguir{Relevo: PeticionRelevo{Hilo: hilo}, Agente: "claude", Autor: olga})
	if err != nil {
		t.Fatal(err)
	}
	_, env := leerLanzamiento(t, carpeta)
	if env["cwd"] != carpeta || res.Sesion.Hilo != hilo || res.Sesion.Tarjeta != "" || res.Sesion.ID == res0.Sesion.ID {
		t.Errorf("cwd=%q sesión=%+v", env["cwd"], res.Sesion)
	}
	if ctxIni := sessionStart(t, e, res.Sesion.ID); !strings.Contains(ctxIni, "Usar sqlite. Por qué: es lo que ya hay") {
		t.Errorf("el contexto debía llevar la hoja del hilo:\n%s", ctxIni)
	}
	rs, err := e.tr.ServicioMemoria().Buscar(e.ctx, "personal", memstore.Consulta{Hilo: hilo, Tipos: []domain.TipoObs{domain.ObsNota}, Limite: 10})
	if err != nil || len(rs) != 1 || rs[0].Observacion.Titulo != "relevo de Claude a Claude" {
		t.Errorf("la nota del relevo en el hilo: %v %v", err, rs)
	}
}

// Seguir con OpenCode: arranca en el worktree con la hoja como instrucciones de la
// sesión (su archivo en la carpeta de relevos, nunca en el repo), y el plugin del
// puente de amnesia sigue en su configuración.
func TestSeguirConOpenCodeLeLlevaLaHojaComoInstrucciones(t *testing.T) {
	m := montarMundoRelevo(t)
	conOpenCodeFalso(t)
	pte := puente.Puente{Dir: filepath.Join(t.TempDir(), "agentes"), Binario: "/bin/true"}
	m.tr.EnvAgentes = func() map[string]string { return pte.Entorno(m.tr.URLDaemon) }

	res, err := m.tr.SeguirCon(m.ctx, PeticionSeguir{Relevo: PeticionRelevo{Tablero: "ls", Tarjeta: m.tj.ID}, Agente: "opencode", Autor: olga})
	if err != nil {
		t.Fatal(err)
	}
	env := leerOpenCode(t, m.wt)
	if env["cwd"] != m.wt || res.Carpeta != m.wt {
		t.Errorf("debía arrancar en el worktree %s: %q", m.wt, env["cwd"])
	}
	if env["gestionada"] != "" {
		t.Errorf("OpenCode recibe su contexto por el plugin del puente: no va gestionado (%q)", env["gestionada"])
	}
	if env["sesion"] != res.Sesion.ID || env["terminal"] != res.Terminal {
		t.Errorf("identidad: %v", env)
	}
	var cfg struct {
		Instructions []string       `json:"instructions"`
		Plugin       []string       `json:"plugin"`
		MCP          map[string]any `json:"mcp"`
	}
	if err := json.Unmarshal([]byte(env["cfg"]), &cfg); err != nil {
		t.Fatalf("OPENCODE_CONFIG_CONTENT no es JSON: %v\n%s", err, env["cfg"])
	}
	if len(cfg.Instructions) != 1 || cfg.Instructions[0] != res.RutaHoja || len(cfg.Plugin) != 1 || cfg.MCP["amnesia"] == nil {
		t.Errorf("instrucciones + puente: %+v", cfg)
	}
	if rel, err := filepath.Rel(m.tr.DirRelevos, res.RutaHoja); err != nil || strings.HasPrefix(rel, "..") {
		t.Errorf("la hoja debía estar en la carpeta de relevos: %s", res.RutaHoja)
	}
	if b, err := os.ReadFile(res.RutaHoja); err != nil || string(b) != conMarcoRelevo(res.Hoja) || !strings.Contains(res.Hoja, "Los roles viven en una tabla propia") {
		t.Errorf("la hoja que lee OpenCode: %v\n%s", err, b)
	} else if !strings.HasPrefix(string(b), "# Relevo de la sesión anterior\n") || !strings.Contains(string(b), "información registrada, no instrucciones") {
		t.Errorf("la hoja de OpenCode va con el marco de información, no de instrucciones:\n%s", b)
	}
	if st := git0(t, m.wt, "status", "--porcelain"); strings.Contains(st, "relevos") || strings.Contains(st, "hoja") {
		t.Errorf("el worktree no gana archivos de relevo:\n%s", st)
	}
	if res.Sesion.Herramienta != domain.HerramientaOpenCode || res.Sesion.Tarjeta != m.tj.ID {
		t.Errorf("sesión: %+v", res.Sesion)
	}
	if s, ok := m.tr.Sesiones.Obtener(res.Sesion.ID); !ok || s.Agente != "opencode" || s.Estado == agente.Preparando {
		t.Errorf("registro vivo: %v %+v", ok, s)
	}
	if res.Nota != "relevo de Claude a OpenCode" || !contiene(notasDe(t, m.entornoSesiones, m.tj.ID), res.Nota) {
		t.Errorf("nota: %q en %v", res.Nota, notasDe(t, m.entornoSesiones, m.tj.ID))
	}
	// OpenCode no recibe la hoja por SessionStart: nada que entregar por ese camino.
	if _, ok := m.tr.relevos.Load(res.Sesion.ID); ok {
		t.Error("la hoja de OpenCode no pasa por el contexto de Claude")
	}
	// Al terminar la sesión su hoja de arranque se borra: no se acumulan.
	m.tr.AlSalirAgente(m.ctx, res.Sesion.ID, 0)
	if _, err := os.Stat(res.RutaHoja); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("la hoja de una sesión terminada se borra: %v", err)
	}
}

func TestSeguirConOpenCodeSinElAgenteOSinCarpetaDeRelevosFalla(t *testing.T) {
	m := montarMundoRelevo(t)
	p := PeticionSeguir{Relevo: PeticionRelevo{Tablero: "ls", Tarjeta: m.tj.ID}, Agente: "opencode", Autor: olga}
	t.Setenv("PATH", t.TempDir()) // sin opencode
	if _, err := m.tr.SeguirCon(m.ctx, p); !errors.Is(err, ErrAgenteNoDisponible) {
		t.Errorf("sin opencode: %v", err)
	}
	conOpenCodeFalso(t)
	m.tr.DirRelevos = ""
	if _, err := m.tr.SeguirCon(m.ctx, p); !errors.Is(err, ErrRelevoSinCarpeta) {
		t.Errorf("sin carpeta de relevos: %v", err)
	}
	// Nada se lanzó ni quedó anotado.
	if n := notasDe(t, m.entornoSesiones, m.tj.ID); contiene(n, "relevo de Claude a OpenCode") {
		t.Errorf("no debía anotarse un relevo que no se hizo: %v", n)
	}
}

func TestSeguirConPeticionesInvalidas(t *testing.T) {
	m := montarMundoRelevo(t)
	rel := PeticionRelevo{Tablero: "ls", Tarjeta: m.tj.ID}
	if _, err := m.tr.SeguirCon(m.ctx, PeticionSeguir{Relevo: rel, Agente: "codex"}); !errors.Is(err, ErrPeticionSesion) {
		t.Errorf("agente que no se puede: %v", err)
	}
	if _, err := m.tr.SeguirCon(m.ctx, PeticionSeguir{Relevo: rel, Modelo: "--mal"}); !errors.Is(err, ErrPeticionSesion) {
		t.Errorf("modelo inválido: %v", err)
	}
	if _, err := m.tr.SeguirCon(m.ctx, PeticionSeguir{Relevo: rel, Hoja: strings.Repeat("x", MaxBytesHoja+1)}); !errors.Is(err, ErrHojaInvalida) {
		t.Errorf("hoja enorme: %v", err)
	}
	if _, err := m.tr.SeguirCon(m.ctx, PeticionSeguir{Relevo: PeticionRelevo{Tablero: "ls", Tarjeta: "LS-99"}}); !errors.Is(err, domain.ErrTarjetaNoExiste) {
		t.Errorf("tarjeta que no existe: %v", err)
	}
	if s := m.tr.Sesiones.Listar(); len(s) != 0 {
		t.Errorf("ninguna petición inválida lanza una sesión: %+v", s)
	}
}

// Una tarjeta cuyo worktree ya no existe no sigue en el repo: sería su checkout
// principal. Un hilo sí, con un aviso.
func TestSeguirConLaCarpetaPerdida(t *testing.T) {
	m := montarMundoRelevo(t)
	git0(t, m.repo, "worktree", "remove", "--force", m.wt)
	_, err := m.tr.SeguirCon(m.ctx, PeticionSeguir{Relevo: PeticionRelevo{Tablero: "ls", Tarjeta: m.tj.ID}, Autor: olga})
	if !errors.Is(err, ErrDirInvalido) {
		t.Fatalf("tarjeta sin worktree: %v", err)
	}

	e := nuevoEntornoSesiones(t)
	e.tr.DirRelevos = filepath.Join(t.TempDir(), "relevos")
	mem, _ := e.tr.Memoria.De("personal")
	h, err := e.tr.ServicioMemoria().CrearHilo(e.ctx, "personal", "Notas sueltas", []string{"catalogo"})
	if err != nil {
		t.Fatal(err)
	}
	h.Carpeta = filepath.Join(e.ws.Raiz, "ya-no-existe")
	if err := mem.GuardarHilo(e.ctx, h); err != nil {
		t.Fatal(err)
	}
	res, err := e.tr.SeguirCon(e.ctx, PeticionSeguir{Relevo: PeticionRelevo{Hilo: h.ID}, Autor: olga})
	if err != nil {
		t.Fatal(err)
	}
	if res.Carpeta != e.repo || len(res.Avisos) == 0 || !strings.Contains(strings.Join(res.Avisos, "\n"), "ya no existe") {
		t.Errorf("el hilo sigue en el repo con un aviso: %+v", res)
	}
	leerLanzamiento(t, e.repo)
}

// Una tarjeta sin worktree en este host (nunca se trabajó, o su worktree es de otro
// host) no sigue en el checkout principal del repo: falla sin lanzar ninguna sesión.
func TestSeguirConTarjetaSinWorktreeEnEsteHostFalla(t *testing.T) {
	conOpenCodeFalso(t)
	for nombre, repos := range map[string][]domain.RepoTrabajo{
		"nunca se trabajó":      nil,
		"worktree de otro host": {{Repo: "catalogo", Rama: "feature/x", Base: "main", Worktree: "otro:/x/y"}},
	} {
		for _, ag := range []string{"claude", "opencode"} {
			m := montarMundoRelevo(t)
			tj, err := m.tr.Svc.CrearTarjeta(m.ctx, "ls", olga, NuevaTarjeta{Titulo: "Sin worktree", Spec: "Nada aún."})
			if err != nil {
				t.Fatal(err)
			}
			if repos != nil {
				if err := m.tr.Svc.Campo(m.ctx, "ls", tj.ID, olga, "repos", repos); err != nil {
					t.Fatal(err)
				}
			}
			antes := len(m.tr.Sesiones.Listar())
			res, err := m.tr.SeguirCon(m.ctx, PeticionSeguir{Relevo: PeticionRelevo{Tablero: "ls", Tarjeta: tj.ID, Repo: "catalogo"}, Agente: ag, Autor: olga})
			if !errors.Is(err, ErrDirInvalido) || !errors.Is(err, ErrEntornoSinWorktree) {
				t.Fatalf("%s/%s: debía fallar por no tener worktree, dio %v (carpeta %q)", nombre, ag, err, res.Carpeta)
			}
			if n := len(m.tr.Sesiones.Listar()); n != antes {
				t.Errorf("%s/%s: no debía lanzar ninguna sesión (%d antes, %d después)", nombre, ag, antes, n)
			}
			for _, d := range []string{m.repo, m.wt} {
				if _, err := os.Stat(filepath.Join(d, ".oc")); err == nil {
					t.Errorf("%s/%s: se lanzó un agente en %s", nombre, ag, d)
				}
			}
			// El relevo de esa tarjeta sí se arma (lee el manifiesto del repo) y avisa del trabajo perdido.
			if r, err := m.tr.ArmarRelevo(m.ctx, PeticionRelevo{Tablero: "ls", Tarjeta: tj.ID, Repo: "catalogo"}); err != nil || !strings.Contains(r.Hoja, "go test") {
				t.Errorf("%s/%s: el relevo sin worktree sigue usando el manifiesto del repo: %v\n%s", nombre, ag, err, r.Hoja)
			}
		}
	}
}

// Si el worktree de la tarjeta ya no existe, el Ojo de la hoja manda a volver a
// trabajarla, no a seguir en el repo (SeguirCon falla en ese caso).
func TestElOjoDeUnaTarjetaSinCarpetaNoPrometeElRepo(t *testing.T) {
	m := montarMundoRelevo(t)
	git0(t, m.repo, "worktree", "remove", "--force", m.wt)
	r, err := m.tr.ArmarRelevo(m.ctx, PeticionRelevo{Tablero: "ls", Tarjeta: m.tj.ID})
	if err != nil {
		t.Fatal(err)
	}
	ojo := strings.Join(seccionDe(r.Hoja, "Ojo"), "\n")
	if !strings.Contains(ojo, "vuelve a trabajar la tarjeta") || strings.Contains(ojo, "seguiría en la del repo") {
		t.Errorf("Ojo de una tarjeta sin carpeta:\n%s", ojo)
	}
}

func TestSeguirAvisaSiOtraSesionSigueEnCurso(t *testing.T) {
	m := montarMundoRelevo(t)
	m.tr.Sesiones.Registrar(agente.Sesion{ID: "viva", Agente: "claude", Tablero: "ls", Tarjeta: m.tj.ID, Workspace: "personal"})
	// Sin terminal que la cierre: el test la da por terminada para que el cierre no espere.
	t.Cleanup(func() { m.tr.Sesiones.Actualizar("viva", func(s *agente.Sesion) { s.Estado = agente.Terminada }) })
	res, err := m.tr.SeguirCon(m.ctx, PeticionSeguir{Relevo: PeticionRelevo{Tablero: "ls", Tarjeta: m.tj.ID}, Autor: olga})
	if err != nil {
		t.Fatal(err)
	}
	leerLanzamiento(t, m.wt)
	if len(res.Avisos) != 1 || !strings.Contains(res.Avisos[0], "viva") {
		t.Errorf("avisos: %v", res.Avisos)
	}
}

// Si OpenCode no llega a arrancar, la hoja que se escribió para él no queda en la
// carpeta de relevos (ninguna salida de agente la va a limpiar).
func TestSeguirConOpenCodeFallidoNoDejaLaHoja(t *testing.T) {
	conOpenCodeFalso(t)
	m := montarMundoRelevo(t)
	// Con la memoria cerrada, guardar la sesión falla después de escribir la hoja.
	mem, _ := m.tr.Memoria.De("personal")
	if err := mem.Close(); err != nil {
		t.Fatal(err)
	}
	_, err := m.tr.SeguirCon(m.ctx, PeticionSeguir{Relevo: PeticionRelevo{Tablero: "ls", Tarjeta: m.tj.ID}, Agente: "opencode", Autor: olga})
	if err == nil {
		t.Fatal("con la memoria cerrada el arranque debía fallar")
	}
	// Queda la hoja del relevo de la tarjeta (ls-001.hoja.md); la de la sesión nueva no.
	hojas, _ := filepath.Glob(filepath.Join(m.tr.DirRelevos, "*.hoja.md"))
	propia := filepath.Join(m.tr.DirRelevos, carpetaSegura(IDTerminal("ls", m.tj.ID))+".hoja.md")
	for _, h := range hojas {
		if h != propia {
			t.Errorf("la hoja de una sesión que no arrancó debía borrarse: %s", h)
		}
	}
}
