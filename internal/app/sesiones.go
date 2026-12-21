package app

import (
	"context"
	"errors"
	"fmt"
	"github.com/antoniojosev/amnesia/internal/acceso"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/antoniojosev/amnesia/internal/adapters/memstore"
	"github.com/antoniojosev/amnesia/internal/agente"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/memoria"
	"github.com/antoniojosev/amnesia/internal/pty"
	"github.com/antoniojosev/amnesia/internal/workspace"
)

// Errores de las sesiones sin tarjeta.
var (
	ErrWorkspaceDesconocido = errors.New("este host no tiene ese workspace")
	ErrSinMemoria           = errors.New("este daemon no tiene memoria de sesiones")
	ErrSesionNoExiste       = errors.New("la sesión no existe")
	ErrPeticionSesion       = errors.New("petición de sesión inválida")
	ErrSesionNoRetomable    = errors.New("la sesión no se puede retomar")
	ErrTerminalDeOtra       = errors.New("la terminal de esa sesión la usa otra sesión")
)

// PeticionSesion pide una sesión nueva de claude en un workspace. Todo salvo el
// workspace es opcional: sin tarjeta ni hilo es la sesión "suelta" de un repo.
type PeticionSesion struct {
	Workspace string
	Repo      string // repo declarado en el workspace (gestionado o de contexto)
	Dir       string // carpeta de trabajo dentro del repo (o de la raíz); vacía = la raíz del repo
	Hilo      string // id de un hilo del workspace
	Tablero   string // vacío con tarjeta = el del workspace
	Tarjeta   string // si se indica, la sesión cuelga de esa tarjeta
	Modelo    string // override del modelo; vacío = el de la tarjeta (si cuelga de una) o el del workspace
	Autor     domain.Autor
}

// ResultadoSesion es lo que devuelven NuevaSesion y Retomar.
type ResultadoSesion struct {
	Sesion   domain.Sesion `json:"sesion"`
	Terminal string        `json:"terminal"`
	Agente   agente.Sesion `json:"agente"`
	Modelo   string        `json:"modelo"`
	Retomada bool          `json:"retomada"`
	Existia  bool          `json:"existia"` // la terminal ya estaba viva con esa sesión
}

// NuevaSesion lanza claude en una terminal nueva dentro del workspace, sin
// pasar por una tarjeta: con --session-id (el id de la sesión es el de claude),
// el CLAUDE_CONFIG_DIR del workspace y --model del workspace (opusplan por
// defecto) salvo override. La sesión queda en la memoria del workspace y en la
// Mesa; si se indica tarjeta, además cuelga de ella.
func (t *Trabajo) NuevaSesion(ctx context.Context, p PeticionSesion) (ResultadoSesion, error) {
	ws, ok := t.WorkspacePorNombre(p.Workspace)
	if !ok {
		return ResultadoSesion{}, fmt.Errorf("%w: %q", ErrWorkspaceDesconocido, p.Workspace)
	}
	if t.Memoria == nil {
		return ResultadoSesion{}, ErrSinMemoria
	}
	mem, err := t.Memoria.De(ws.Nombre)
	if err != nil {
		return ResultadoSesion{}, err
	}
	if p.Modelo != "" && !workspace.ModeloValido(p.Modelo) {
		return ResultadoSesion{}, peticion("el modelo %q no es válido", p.Modelo)
	}
	repo, dir, err := ResolverDirSesion(ws, p.Repo, p.Dir)
	if err != nil {
		return ResultadoSesion{}, err
	}

	tablero := p.Tablero
	if p.Tarjeta == "" && tablero != "" {
		return ResultadoSesion{}, peticion("indicaste el tablero %q pero no la tarjeta", tablero)
	}
	modeloTarjeta := ""
	if p.Tarjeta != "" {
		if tablero == "" {
			tablero = ws.Tablero.ID
		}
		if tablero == "" || tablero != ws.Tablero.ID {
			return ResultadoSesion{}, peticion("el tablero %q no es el del workspace %s", tablero, ws.Nombre)
		}
		tj, err := t.Svc.Tarjeta(tablero, p.Tarjeta)
		if err != nil {
			return ResultadoSesion{}, err
		}
		modeloTarjeta = modeloDeTarjeta(tj)
	}
	if p.Hilo != "" { // id o nombre del hilo; desde aquí, su id
		h, err := t.memoriaConversacion().Hilo(ctx, ws.Nombre, p.Hilo)
		if errors.Is(err, memstore.ErrNoEncontrado) {
			return ResultadoSesion{}, peticion("el hilo %q no existe en el workspace %s", p.Hilo, ws.Nombre)
		}
		if err != nil {
			return ResultadoSesion{}, err
		}
		if !h.AdmiteSesiones() {
			return ResultadoSesion{}, peticion("el hilo %q está confirmado: reábrelo para seguir en él", p.Hilo)
		}
		if h.Terminado() { // una sesión nueva es trabajo otra vez
			if _, err := t.memoriaConversacion().ReabrirHilo(ctx, ws.Nombre, h.ID); err != nil {
				slog.Default().Warn("reabrir el hilo terminado", "hilo", h.ID, "err", err)
			}
		}
		p.Hilo = h.ID
		// Sin carpeta pedida, la sesión va a la del hilo (su repo o su worktree propio).
		if p.Repo == "" && p.Dir == "" && h.Carpeta != "" && dirExiste(h.Carpeta) {
			if r, d, err := t.carpetaDeHilo(ctx, ws, h.Carpeta); err == nil {
				repo, dir = r, d
			}
		}
	}

	id := agente.NuevoID()
	se := domain.Sesion{
		ID: id, Workspace: ws.Nombre, Host: ws.Host, Repo: repo, Dir: dir, Rama: ramaDe(ctx, dir),
		Herramienta: domain.HerramientaClaude, Origen: domain.OrigenAmnesia,
		Hilo: p.Hilo, Tablero: tablero, Tarjeta: p.Tarjeta, Terminal: IDTerminalSesion(id),
		ConfigDir: ws.Identidad.ClaudeConfigDir, Inicio: t.ahora(),
	}
	if err := mem.GuardarSesion(ctx, se); err != nil {
		return ResultadoSesion{}, err
	}
	// Una sesión suelta (sin tarjeta ni hilo) recibe su propio hilo, con su carpeta,
	// para que el trabajo no quede huérfano; si algún hilo abierto se parece, queda
	// propuesto para unirla. Si falla, la sesión arranca igual sin hilo.
	if se.Tarjeta == "" && se.Hilo == "" {
		if a, err := t.memoriaConversacion().AsegurarHilo(ctx, ws.Nombre, id); err != nil {
			slog.Default().Warn("dar hilo a la sesión suelta", "sesion", id, "err", err)
		} else {
			se.Hilo = a.Hilo.ID
		}
	}
	// El HEAD con que empieza es el punto de partida de sus commits (sin tarjeta
	// no hay rama base): al cerrar se registra lo que se commiteó desde ahí.
	if err := (memoria.Commits{Memoria: t.memoriaConversacion()}).AnotarInicio(ctx, ws.Nombre, id, dir); err != nil {
		slog.Default().Warn("anotar el HEAD de inicio de la sesión", "sesion", id, "err", err)
	}
	res, err := t.lanzarSesion(ctx, ws, se, ws.ModeloSesion(p.Modelo, modeloTarjeta), false, p.Autor)
	if err != nil {
		t.marcarFallo(ctx, mem, se)
		return ResultadoSesion{}, err
	}
	return res, nil
}

// Retomar vuelve a abrir una sesión de claude con --resume: en su carpeta, con
// la configuración de su workspace y su terminal. Si la terminal ya está viva con
// esa sesión, la devuelve tal cual. Solo se retoma si claude guardó la
// conversación (--resume falla si no).
func (t *Trabajo) Retomar(ctx context.Context, id, modelo string, autor domain.Autor) (ResultadoSesion, error) {
	if t.Memoria == nil {
		return ResultadoSesion{}, ErrSinMemoria
	}
	ws, se, err := t.buscarSesion(ctx, id)
	if err != nil {
		return ResultadoSesion{}, err
	}
	if se.Herramienta != domain.HerramientaClaude {
		return ResultadoSesion{}, fmt.Errorf("%w: solo se retoman sesiones de claude (esta es de %s)", ErrSesionNoRetomable, se.Herramienta)
	}
	if modelo != "" && !workspace.ModeloValido(modelo) {
		return ResultadoSesion{}, peticion("el modelo %q no es válido", modelo)
	}
	if !TranscriptoExiste(ws.Identidad.ClaudeConfigDir, se.ID) {
		return ResultadoSesion{}, fmt.Errorf("%w: claude no guardó la conversación de %s", ErrSesionNoRetomable, se.ID)
	}
	// Carpeta: la de la sesión; si ya no existe (worktree borrado), la de la tarjeta o la raíz.
	if st, err := os.Stat(se.Dir); se.Dir == "" || err != nil || !st.IsDir() {
		se.Dir = t.dirDeRespaldo(ws, se)
	}
	if se.Terminal == "" {
		se.Terminal = IDTerminalSesion(se.ID)
	}
	if se.ConfigDir == "" {
		se.ConfigDir = ws.Identidad.ClaudeConfigDir
	}
	modeloTarjeta := ""
	if se.Tarjeta != "" {
		if tj, err := t.Svc.Tarjeta(se.Tablero, se.Tarjeta); err == nil {
			modeloTarjeta = modeloDeTarjeta(tj)
		}
	}
	return t.lanzarSesion(ctx, ws, se, ws.ModeloSesion(modelo, modeloTarjeta), true, autor)
}

// modeloDeTarjeta es el modelo fijado en la tarjeta, o vacío si no tiene o no
// es válido (un valor viejo o importado nunca llega como opción a claude).
func modeloDeTarjeta(tj domain.Tarjeta) string {
	if tj.Modelo != "" && workspace.ModeloValido(tj.Modelo) {
		return tj.Modelo
	}
	return ""
}

// lanzarSesion abre (o devuelve) la terminal con claude para la sesión y la
// anota en el registro vivo, la memoria y, si cuelga de una tarjeta, el hub.
//
// mensaje, si no va vacío y la sesión es nueva, es el primer mensaje que recibe
// claude (va como argumento tras «--»: nunca se interpreta como opción ni pasa por
// una shell sin citar).
func (t *Trabajo) lanzarSesion(ctx context.Context, ws workspace.Workspace, se domain.Sesion, modelo string, retomar bool, autor domain.Autor, mensaje ...string) (ResultadoSesion, error) {
	// La terminal anterior (el shell que dejó el agente, o una ya muerta) se cierra y
	// se olvida justo antes de abrir la nueva: si algo falla antes, el shell sigue.
	anterior, _ := t.Terminales.Obtener(se.Terminal)
	if anterior != nil && anterior.Info().Viva {
		t.mu.Lock()
		ocupa := t.porTerminal[se.Terminal]
		t.mu.Unlock()
		if ocupa != se.ID {
			return ResultadoSesion{}, fmt.Errorf("%w: %s", ErrTerminalDeOtra, se.Terminal)
		}
		if s, ok := t.Sesiones.Obtener(se.ID); ok && s.Estado != agente.Terminada && s.Estado != agente.Fallo {
			return ResultadoSesion{Sesion: se, Terminal: se.Terminal, Agente: s, Modelo: modelo, Retomada: retomar, Existia: true}, nil
		}
	}

	t.distribuir(ws)
	sinContexto := false
	if se.Tarjeta != "" {
		if tj, err := t.Svc.Tarjeta(se.Tablero, se.Tarjeta); err == nil {
			sinContexto = tj.SinContexto
		}
	}
	carpeta, memoria := contextoDe(ws, sinContexto)
	settings, mcpConfig, err := t.escribirSettings(se.ID, memoria, t.dirsExtraSesion(ws)...)
	if err != nil {
		return ResultadoSesion{}, err
	}
	cmd := agente.ComandoClaude(se.ID, settings, mcpConfig, modelo, retomar, carpeta, t.Canales)
	if len(mensaje) > 0 && strings.TrimSpace(mensaje[0]) != "" && !retomar {
		cmd = append(cmd, "--", t.ConRutasDeAdjuntos(ws.Nombre, mensaje[0]))
	}
	extra := map[string]string{
		"AMNESIA_SESSION": se.ID,
		"AMNESIA_URL":     t.URLDaemon, acceso.EnvToken: t.TokenDaemon,
		"AMNESIA_WORKTREE": se.Dir,
		"AMNESIA_TERMINAL": se.Terminal,
	}
	if se.Repo != "" {
		extra["AMNESIA_REPO"] = filepath.Join(ws.Raiz, se.Repo)
	}
	if se.Tarjeta != "" {
		extra["AMNESIA_BOARD"], extra["AMNESIA_CARD"] = se.Tablero, se.Tarjeta
	}
	if se.Hilo != "" {
		extra["AMNESIA_THREAD"] = se.Hilo
	}
	env := workspace.EntornoProceso(ws, conContexto(t.conPuente(extra), carpeta))

	if anterior != nil {
		cerrarShell(anterior)
		_ = t.Terminales.Olvidar(se.Terminal)
	}
	t.Sesiones.Registrar(agente.Sesion{
		ID: se.ID, Agente: se.Herramienta, Tablero: se.Tablero, Tarjeta: se.Tarjeta, Terminal: se.Terminal,
		Worktree: se.Dir, Workspace: ws.Nombre, Persona: t.Persona, Repo: se.Repo, Hilo: se.Hilo,
	})
	argv, linea := t.comandoAgente(cmd, se.ID, true)
	if _, err := t.Terminales.Crear(pty.Opciones{
		ID: se.Terminal, Tarjeta: se.Tarjeta, Workspace: ws.Nombre, Persona: t.Persona, Dir: se.Dir, Env: env,
		Cmd: argv, LineaCmd: linea,
	}); err != nil {
		t.Sesiones.Actualizar(se.ID, func(s *agente.Sesion) { s.Estado = agente.Fallo })
		return ResultadoSesion{}, err
	}
	t.RegistrarSesionTerminal(se.Terminal, se.ID)

	if retomar {
		// Se reabre: sin fin ni resultado, con el inicio original.
		if err := t.reabrirSesion(ctx, ws, se); err != nil {
			t.Sesiones.Actualizar(se.ID, func(s *agente.Sesion) { s.Estado = agente.Fallo })
			if term, err := t.Terminales.Obtener(se.Terminal); err == nil {
				term.Terminar(GraciaTerminal)
			}
			return ResultadoSesion{}, err
		}
	}
	if retomar && se.Tarjeta == "" && se.Hilo == "" {
		// Una sesión suelta anterior a los hilos (o que nunca tuvo) recibe el suyo al
		// retomarla, ya viva. Si falla, sigue sin hilo.
		if a, err := t.memoriaConversacion().AsegurarHilo(ctx, ws.Nombre, se.ID); err != nil {
			slog.Default().Warn("dar hilo a la sesión retomada", "sesion", se.ID, "err", err)
		} else if a.Hilo.ID != "" {
			se.Hilo = a.Hilo.ID
			t.Sesiones.Actualizar(se.ID, func(x *agente.Sesion) { x.Hilo = a.Hilo.ID })
		}
	}
	if se.Tarjeta != "" {
		_, _ = t.Svc.publicar(ctx, se.Tablero, domain.EvSesionIniciada, se.Tarjeta, autor,
			domain.PayloadSesion{Agente: se.Herramienta, SesionID: se.ID, Host: ws.Host, Terminal: se.Terminal})
	}
	s, _ := t.Sesiones.Obtener(se.ID)
	return ResultadoSesion{Sesion: se, Terminal: se.Terminal, Agente: s, Modelo: modelo, Retomada: retomar}, nil
}

// marcarFallo deja constancia de una sesión que no llegó a arrancar.
func (t *Trabajo) marcarFallo(ctx context.Context, mem *memstore.Store, se domain.Sesion) {
	se.Fin, se.Resultado = t.ahora(), "falló"
	if se.Fin.Before(se.Inicio) {
		se.Fin = se.Inicio
	}
	_ = mem.GuardarSesion(ctx, se)
}

// buscarSesion localiza la sesión por id en la memoria de los workspaces cargados.
func (t *Trabajo) buscarSesion(ctx context.Context, id string) (workspace.Workspace, domain.Sesion, error) {
	for _, ws := range t.Workspaces() {
		if !t.Memoria.Existe(ws.Nombre) {
			continue
		}
		m, err := t.Memoria.De(ws.Nombre)
		if err != nil {
			return workspace.Workspace{}, domain.Sesion{}, err
		}
		se, err := m.Sesion(ctx, id)
		if errors.Is(err, memstore.ErrNoEncontrado) {
			continue
		}
		if err != nil {
			return workspace.Workspace{}, domain.Sesion{}, err
		}
		return ws, se, nil
	}
	return workspace.Workspace{}, domain.Sesion{}, fmt.Errorf("%w: %s", ErrSesionNoExiste, id)
}

// dirDeRespaldo elige dónde retomar una sesión cuya carpeta ya no existe: el
// worktree de su tarjeta, el repo o la raíz del workspace.
func (t *Trabajo) dirDeRespaldo(ws workspace.Workspace, se domain.Sesion) string {
	if se.Tarjeta != "" {
		if tj, err := t.Svc.Tarjeta(se.Tablero, se.Tarjeta); err == nil {
			for i := len(tj.Repos) - 1; i >= 0; i-- {
				if r, ok := strings.CutPrefix(tj.Repos[i].Worktree, ws.Host+":"); ok && r != "" {
					if st, err := os.Stat(r); err == nil && st.IsDir() {
						return r
					}
				}
			}
		}
	}
	if se.Repo != "" {
		if d := filepath.Join(ws.Raiz, se.Repo); dirExiste(d) {
			return d
		}
	}
	return ws.Raiz
}

func dirExiste(d string) bool {
	st, err := os.Stat(d)
	return err == nil && st.IsDir()
}

func peticion(formato string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrPeticionSesion, fmt.Sprintf(formato, a...))
}

var noAlfanum = regexp.MustCompile(`[^a-z0-9]`)

// IDTerminalSesion es el id de la terminal de una sesión sin tarjeta: "ses-" y
// los 8 primeros caracteres (alfanuméricos) de su id.
func IDTerminalSesion(sesion string) string {
	c := noAlfanum.ReplaceAllString(strings.ToLower(sesion), "")
	if len(c) > 8 {
		c = c[:8]
	}
	if c == "" {
		c = "x"
	}
	return "ses-" + c
}

// ResolverDirSesion decide en qué carpeta corre una sesión y de qué repo es.
// repo, si se da, debe estar declarado en el workspace (gestionado o de
// contexto). dir puede ser relativa (al repo, o a la raíz si no hay repo) o
// absoluta; en cualquier caso debe quedar dentro del repo (o de la raíz) una
// vez resueltos los enlaces simbólicos. Sin dir, la raíz del repo; sin repo ni
// dir, la raíz del workspace. Si no se da repo pero dir cae dentro de uno
// declarado, se deduce.
func ResolverDirSesion(ws workspace.Workspace, repo, dir string) (repoFinal, abs string, err error) {
	declarado := func(r string) bool {
		for _, l := range [][]string{ws.Repos.Gestionados, ws.Repos.Contexto} {
			for _, x := range l {
				if x == r {
					return true
				}
			}
		}
		return false
	}
	raiz, err := filepath.EvalSymlinks(ws.Raiz)
	if err != nil {
		return "", "", peticion("la raíz del workspace %s no existe: %v", ws.Nombre, err)
	}
	base := raiz
	if repo == "" && dir == "" {
		// La sesión del workspace (sin repo ni carpeta) abre en su carpeta de
		// contexto: el lugar desde donde se orquestaba antes de amnesia.
		if c := ws.CarpetaContexto(); c != "" {
			return "", c, nil
		}
	}
	if repo != "" {
		if !workspace.NombreRepoValido(repo) || strings.ContainsAny(repo, `/\`) {
			return "", "", peticion("el nombre de repo %q no es válido", repo)
		}
		if !declarado(repo) {
			conocidos := append(append([]string{}, ws.Repos.Gestionados...), ws.Repos.Contexto...)
			return "", "", peticion("el repo %q no está en el workspace %s (repos: %s)", repo, ws.Nombre, strings.Join(conocidos, ", "))
		}
		if base, err = filepath.EvalSymlinks(filepath.Join(ws.Raiz, repo)); err != nil {
			return "", "", peticion("el repo %q no existe en disco: %v", repo, err)
		}
	}
	abs = base
	if dir != "" {
		abs = dir
		if !filepath.IsAbs(abs) {
			abs = filepath.Join(base, dir)
		}
		if abs, err = filepath.EvalSymlinks(abs); err != nil {
			return "", "", fmt.Errorf("%w: %s", ErrDirInvalido, dir)
		}
		if rel, err := filepath.Rel(base, abs); err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return "", "", peticion("la carpeta %q queda fuera de %s", dir, base)
		}
	}
	if st, err := os.Stat(abs); err != nil || !st.IsDir() {
		return "", "", fmt.Errorf("%w: %s", ErrDirInvalido, abs)
	}
	if repo == "" && abs != raiz {
		// ¿Cae dentro de un repo declarado? Es el primer tramo bajo la raíz.
		rel, _ := filepath.Rel(raiz, abs)
		if primero, _, _ := strings.Cut(rel, string(filepath.Separator)); declarado(primero) {
			repo = primero
		}
	}
	return repo, abs, nil
}

// ramaDe lee la rama actual de dir (vacío si no es un repo, no hay commits o HEAD está suelto).
func ramaDe(ctx context.Context, dir string) string {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	out, err := git(ctx, dir, "rev-parse", "--abbrev-ref", "HEAD")
	if err != nil {
		return ""
	}
	if r := strings.TrimSpace(out); r != "HEAD" {
		return r
	}
	return ""
}

// ---- Listado ----

// FiltroSesiones acota ListarSesiones; los campos vacíos no filtran.
type FiltroSesiones struct {
	Workspace string
	Repo      string
	Hilo      string
	Tarjeta   string
	Estado    string // estado del agente: preparando, trabajando, te-necesita, idle, falló, terminada
	SoloVivas bool   // solo las que este daemon tiene en el registro vivo (sin el historial de la memoria)
	Limite    int    // 0 = 200
}

// SesionVista es una sesión de la memoria junto con el estado vivo de su
// agente. El JSON es plano: los campos de domain.Sesion más los de estado.
//
// Compatibilidad: este listado antes devolvía agente.Sesion. Se conservan sus
// nombres (agente, worktree, desde, estado, motivo, necesita, spec_vista,
// ultimo_mensaje, tocado) para que los clientes de otra versión sigan leyéndolos.
type SesionVista struct {
	domain.Sesion
	Estado   agente.Estado `json:"estado"`
	Motivo   string        `json:"motivo,omitempty"`
	Necesita string        `json:"necesita,omitempty"`
	// EnCurso es true si el agente sigue en marcha en este daemon (preparando,
	// trabajando, te-necesita o idle). Las demás son historial: Estado sale
	// "terminada" y cómo acabaron lo dice Resultado.
	EnCurso   bool      `json:"viva"`
	Agente    string    `json:"agente"`
	Worktree  string    `json:"worktree"`
	Desde     time.Time `json:"desde"`
	SpecVista int       `json:"spec_vista"`
	UltimoMsg string    `json:"ultimo_mensaje,omitempty"`
	Tocado    bool      `json:"tocado"`
}

// ListarSesiones junta las sesiones del registro vivo (con su estado) y el
// historial de la memoria de los workspaces. Primero las que están en curso (las
// que te necesitan antes), luego el resto, cada grupo por inicio, la más
// reciente primero. El filtro de estado se aplica antes del límite: el
// historial solo cuenta como «terminada», así que cualquier otro estado ni lo
// consulta.
func (t *Trabajo) ListarSesiones(ctx context.Context, f FiltroSesiones) ([]SesionVista, error) {
	limite := f.Limite
	if limite <= 0 {
		limite = 200
	}
	coincide := func(se domain.Sesion) bool {
		return (f.Workspace == "" || se.Workspace == f.Workspace) && (f.Repo == "" || se.Repo == f.Repo) &&
			(f.Hilo == "" || se.Hilo == f.Hilo) && (f.Tarjeta == "" || se.Tarjeta == f.Tarjeta)
	}
	var out []SesionVista
	visto := map[string]bool{}

	// Registro vivo: pocas sesiones, entran todas las que cumplen el filtro.
	registro := t.Sesiones.Listar()
	for _, s := range registro {
		visto[s.ID] = true
		se := t.sesionDeRegistro(s)
		if t.Memoria != nil && se.Workspace != "" && t.Memoria.Existe(se.Workspace) {
			if m, err := t.Memoria.De(se.Workspace); err == nil {
				if guardada, err := m.Sesion(ctx, s.ID); err == nil {
					se = guardada
				}
			}
		}
		if !coincide(se) || f.Estado != "" && string(s.Estado) != f.Estado {
			continue
		}
		out = append(out, vistaSesion(se, s, true))
	}

	// Historial de la memoria: las que ya no están en el registro.
	if !f.SoloVivas && (f.Estado == "" || f.Estado == string(agente.Terminada)) && t.Memoria != nil {
		for _, ws := range t.Workspaces() {
			if f.Workspace != "" && ws.Nombre != f.Workspace || !t.Memoria.Existe(ws.Nombre) {
				continue
			}
			m, err := t.Memoria.De(ws.Nombre)
			if err != nil {
				return nil, err
			}
			// Las del registro también están en la memoria y se descartan abajo:
			// se piden de más para que no resten del límite.
			ses, err := m.ListarSesiones(ctx, memstore.FiltroSesiones{
				Workspace: ws.Nombre, Repo: f.Repo, Hilo: f.Hilo, Tarjeta: f.Tarjeta, Limite: limite + len(registro),
			})
			if err != nil {
				return nil, err
			}
			for _, se := range ses {
				if visto[se.ID] {
					continue
				}
				visto[se.ID] = true
				out = append(out, vistaSesion(se, agente.Sesion{}, false))
			}
		}
	}

	orden := map[agente.Estado]int{agente.TeNecesita: 0, agente.Trabajando: 1, agente.Preparando: 2, agente.Idle: 3}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.EnCurso != b.EnCurso {
			return a.EnCurso
		}
		if a.EnCurso && orden[a.Estado] != orden[b.Estado] {
			return orden[a.Estado] < orden[b.Estado]
		}
		return a.Inicio.After(b.Inicio)
	})
	if len(out) > limite {
		out = out[:limite]
	}
	if out == nil {
		out = []SesionVista{}
	}
	return out, nil
}

// vistaSesion une una sesión de la memoria con su agente vivo. registrada dice
// si el registro de este daemon la conoce; si no, terminó (o el daemon se
// reinició con ella abierta) y queda como historial «terminada».
func vistaSesion(se domain.Sesion, s agente.Sesion, registrada bool) SesionVista {
	v := SesionVista{Sesion: se, Estado: agente.Terminada, Agente: se.Herramienta, Worktree: se.Dir, Desde: se.Inicio}
	if !registrada {
		return v
	}
	v.Estado, v.Motivo, v.Necesita = s.Estado, s.Motivo, s.Necesita
	v.EnCurso = s.Estado != agente.Terminada && s.Estado != agente.Fallo
	v.Agente, v.Worktree = s.Agente, s.Worktree
	if !s.Desde.IsZero() {
		v.Desde = s.Desde
	}
	v.SpecVista, v.UltimoMsg, v.Tocado = s.SpecVista, s.UltimoMsg, s.Tocado
	return v
}

// sesionDeRegistro describe como Sesion una del registro vivo que la memoria no tiene.
func (t *Trabajo) sesionDeRegistro(s agente.Sesion) domain.Sesion {
	nombre := s.Workspace
	if nombre == "" {
		if ws, ok := t.Workspace(s.Tablero); ok {
			nombre = ws.Nombre
		}
	}
	herr := s.Agente
	if herr != domain.HerramientaClaude && herr != domain.HerramientaCodex && herr != domain.HerramientaOpenCode {
		herr = domain.HerramientaOtra
	}
	return domain.Sesion{
		ID: s.ID, Workspace: nombre, Repo: s.Repo, Dir: s.Worktree, Herramienta: herr, Origen: domain.OrigenAmnesia,
		Hilo: s.Hilo, Tablero: s.Tablero, Tarjeta: s.Tarjeta, Terminal: s.Terminal, Inicio: s.Desde,
	}
}
