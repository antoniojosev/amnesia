package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/antoniojosev/amnesia/internal/acceso"
	"github.com/antoniojosev/amnesia/internal/entorno/contratos"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/antoniojosev/amnesia/internal/adapters/memstore"
	"github.com/antoniojosev/amnesia/internal/agente"
	"github.com/antoniojosev/amnesia/internal/canal"
	"github.com/antoniojosev/amnesia/internal/diffstat"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/memoria"
	"github.com/antoniojosev/amnesia/internal/pty"
	"github.com/antoniojosev/amnesia/internal/shellq"
	"github.com/antoniojosev/amnesia/internal/workspace"
)

// Preparador crea rama, worktree y puerto de una tarjeta (workspace.Preparador).
type Preparador interface {
	Preparar(ctx context.Context, ws workspace.Workspace, tarjetaID, titulo, repo, base, rama, tipo, slug string) (workspace.Resultado, error)
	// Retomar vuelve al worktree en el que la tarjeta ya trabaja, en la rama que tenga.
	Retomar(ctx context.Context, ws workspace.Workspace, tarjetaID, repo, worktree string) (workspace.Resultado, error)
}

// Trabajo orquesta "Trabajar una tarjeta": worktree + terminal anclada + agente
// con la tarjeta inyectada. Una tarjeta tiene una sola terminal viva; volver a
// trabajarla devuelve la misma.
type Trabajo struct {
	Svc        *Servicio
	Preparador Preparador
	Terminales *pty.Gestor
	Sesiones   *agente.Registro
	Binario    string // ruta absoluta de amnesia, para los hooks command
	URLDaemon  string // http://127.0.0.1:9810
	// TokenDaemon es el token de la API (internal/acceso). Va en AMNESIA_TOKEN a las
	// terminales y agentes que lanza el daemon, que son del mismo usuario: con él su
	// CLI, sus hooks y sus MCP hablan con el daemon.
	TokenDaemon string
	// AccesoGeneralHost da el general_access por defecto del host (config.yaml,
	// leído al momento); nil = full. Ver NivelGeneral.
	AccesoGeneralHost func() string
	// DestructivosHost es la lista de comandos destructivos del daemon
	// (permissions.destructive de config.yaml); el workspace puede fijar la suya.
	DestructivosHost []string
	DirRun           string // <home>/run: aquí van los settings por sesión
	// ConfigMCP construye el JSON de --mcp-config de una sesión (nil = sin MCP).
	ConfigMCP func(urlDaemon, sesionID string) map[string]any
	// ConfigMCPAdmin construye el --mcp-config del asistente de la interfaz (nil = este host no lo sirve).
	ConfigMCPAdmin func(urlDaemon, sesionID string) map[string]any
	// PermitidasAsistente son las herramientas que el asistente usa sin pedir permiso.
	PermitidasAsistente []string
	// EnvAgentes da las variables del puente de agentes (internal/puente) que lleva
	// cada terminal: con ellas un claude u opencode abierto a mano conoce amnesia.
	// nil = las terminales no las llevan.
	EnvAgentes func() map[string]string
	// Host es el nombre de este host, para el contexto de esas terminales.
	Host string
	// Persona es por quien actúa este daemon. Las terminales y sesiones que lanza
	// la llevan: un agente solo ve las terminales de su workspace y de su persona.
	Persona string
	// PuertoDe da el puerto reservado de una tarjeta (nil = sin puerto en los shells extra).
	PuertoDe func(tarjeta string) int
	// Descubrir observa lo que corre en el entorno de cada tarjeta (nil = sin
	// descubrimiento: el entorno sale vacío y las interfaces solo traen la URL registrada).
	Descubrir contratos.Descubrir
	// Puertos reserva y publica los puertos de los entornos (nil = sin entornos
	// con puertos). Es la misma instancia propia que alimenta el proxy del daemon,
	// con el espejo de pm cuando está. Lo usa el ciclo de vida de los entornos
	// (Entornos).
	Puertos contratos.Puertos
	// Entornos lanza y apaga los entornos de las tarjetas (nil = este daemon solo
	// los observa). Su estado se suma a lo observado en EntornoTarjeta.
	Entornos *Entornos
	// ErroresDe da el proyecto de errores ya conocido del entorno de una tarjeta
	// para la proyección de su entorno (nil = sin ese dato). No debe llamar a la
	// herramienta de errores: GET …/entorno se consulta a menudo.
	ErroresDe func(tablero, tarjeta string) *domain.ErroresEntorno
	// RedDe dice si el entorno de una tarjeta está expuesto en la red local, para
	// la proyección de su entorno (nil = sin ese dato). No lleva token.
	RedDe func(tablero, tarjeta string) *domain.RedEntorno
	// CorreoDe dice si el entorno de una tarjeta tiene atrapa-correos en marcha y
	// dónde, para la proyección de su entorno (nil = sin ese dato). Solo lo que
	// hay en memoria: no llama a Docker.
	CorreoDe func(tablero, tarjeta string) *domain.CorreoEntorno
	// Distribuir lleva a un workspace lo que amnesia ofrece a sus sesiones sin tocar
	// el repo (servidores MCP y agentes en su claude_config_dir). Se llama antes de
	// lanzar cada sesión; nil = no se distribuye nada. No debe fallar hacia el
	// lanzamiento: quien lo implementa registra sus errores.
	Distribuir func(ws workspace.Workspace)
	// Shell es el programa de los shells extra (vacío: $SHELL o bash), con -l.
	Shell string
	// Avisos es el canal de avisos por sesión (nil = sin canal): se da de baja a
	// las sesiones y terminales que terminan.
	Avisos *Avisos
	// Permisos decide los permisos de los agentes desde la interfaz (nil = el
	// agente pregunta siempre en su terminal): se olvidan sus reglas «siempre»
	// cuando se cierra la terminal.
	Permisos *Permisos
	// Canales activa la entrega inmediata de los avisos alta (config canal.channels):
	// las sesiones de Claude que lanza este Trabajo registran el servidor de canal y
	// arrancan con la bandera de canales. Sin él (o si falla) llegan con el siguiente
	// mensaje.
	Canales bool
	// ArchivarHilosDias son los días sin actividad desde los que un hilo abierto se
	// archiva (config hilos.archivar_dias; 0 = 14).
	ArchivarHilosDias int
	// Memoria guarda las sesiones por workspace (nil = sin memoria: Trabajar
	// funciona igual, pero NuevaSesion, Retomar y el historial de /api/sesiones no).
	Memoria *memstore.Almacenes
	// Uso anota qué bloques de contexto se entregan a cada sesión y cuáles usa
	// (nil = se crea con Memoria al primer uso; sin memoria no se anota nada).
	Uso *canal.Registro
	// DirRelevos es dónde se guardan la hoja y el anexo de cada relevo
	// (<home>/relevos). Vacía = este daemon arma relevos pero no guarda su anexo,
	// y no puede seguir con un agente que lea la hoja de un archivo (OpenCode).
	// Nunca debe estar dentro de un repo: el anexo no se escribe ahí.
	DirRelevos string
	// Traspaso resume la conversación cuando una tarjeta se muda de repo
	// (MoverDeRepo). nil = el traspaso lleva solo la hoja de relevo.
	Traspaso ResumidorTraspaso
	// DirAdjuntos es donde se guardan las imágenes pegadas en specs y mensajes
	// (<home>/adjuntos; ver adjuntos.go). Vacía = este daemon no guarda adjuntos.
	DirAdjuntos string
	// Transcriptor pasa a texto los adjuntos (nil = no se transcriben).
	Transcriptor Transcriptor
	// Reloj da la hora actual (nil = time.Now); se fija en los tests.
	Reloj func() time.Time
	// DiffDe da el último diff conocido de una carpeta contra una rama base, sin
	// esperar a git (diffstat.Cache.Consultar). nil = los hilos salen sin diff.
	DiffDe func(carpeta, base string) (diffstat.Stat, bool)
	// AsegurarTablero da tablero a un workspace que no tiene (lo crea con las
	// columnas de serie y lo anota en su yaml) y devuelve el workspace al día. nil =
	// convertir un hilo en tarjeta exige que el workspace ya tenga tablero.
	AsegurarTablero func(ctx context.Context, workspace string) (workspace.Workspace, error)
	// PRDeHilo da el PR de la rama de un hilo y lo último que se sabe de él, sin
	// esperar a GitHub (PRsGitHub.PRDeHilo). nil = los hilos salen con pr 0.
	PRDeHilo func(ws workspace.Workspace, hilo string, activo bool, g PRHiloGit) (int, *EstadoPR)
	// gitHilos guarda por un rato (gitHiloTTL) el repo, la rama y la base de la
	// carpeta de cada hilo: la lista de hilos se pide a menudo.
	gitHilos sync.Map

	onceUso sync.Once
	// iniciosSesion guarda cuándo empezó cada sesión o terminal de agente (clave →
	// time.Time) para los errores nuevos de la señal del entorno.
	iniciosSesion sync.Map
	onceConv      sync.Once
	conv          *memoria.Servicio // turnos y transcripts (ver conversacion.go)
	segundoPlano  sync.WaitGroup    // compresiones de transcripts en curso
	// tocados son los archivos que el agente de cada tarjeta fue a escribir (ver
	// AnotarArchivoTocado): lo que la madre muestra de sus hijas.
	tocados archivosTocados
	// relevos guarda la hoja de relevo con la que arrancó cada sesión (id de
	// sesión → texto): SessionStart la entrega, también al compactar. Se olvida
	// cuando la sesión termina.
	relevos sync.Map

	muShell     sync.Mutex // serializa la elección de ids de shells
	muHilos     sync.Mutex // serializa el paso de un hilo o una sesión a tarjeta
	muIntegrar  sync.Mutex // serializa las integraciones de subtareas (un merge a la vez)
	mu          sync.Mutex
	workspaces  map[string]workspace.Workspace // por tablero (solo los que declaran tablero)
	lista       []workspace.Workspace          // todos, ordenados por nombre
	porTerminal map[string]string              // terminal → sesión
}

// UsarWorkspaces fija los workspaces cargados (clave = id del tablero que declaran).
func (t *Trabajo) UsarWorkspaces(wss []workspace.Workspace) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.workspaces = map[string]workspace.Workspace{}
	t.lista = append([]workspace.Workspace(nil), wss...)
	sort.Slice(t.lista, func(i, j int) bool { return t.lista[i].Nombre < t.lista[j].Nombre })
	for _, ws := range wss {
		if ws.Tablero.ID != "" { // un workspace sin tablero solo se alcanza por nombre
			t.workspaces[ws.Tablero.ID] = ws
		}
	}
}

// WorkspacePorNombre devuelve el workspace cargado con ese nombre.
func (t *Trabajo) WorkspacePorNombre(nombre string) (workspace.Workspace, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, ws := range t.lista {
		if ws.Nombre == nombre {
			return ws, true
		}
	}
	return workspace.Workspace{}, false
}

// RangoPuertos devuelve el rango de puertos preferido del workspace (ambos
// inclusive); ok=false si no está cargado o su rango no es válido.
func (t *Trabajo) RangoPuertos(nombre string) (desde, hasta int, ok bool) {
	ws, ok := t.WorkspacePorNombre(nombre)
	if !ok {
		return 0, 0, false
	}
	p := ws.Puertos
	if p.Desde < 1 || p.Hasta > 65535 || p.Desde > p.Hasta {
		return 0, 0, false
	}
	return p.Desde, p.Hasta, true
}

func (t *Trabajo) ahora() time.Time {
	if t.Reloj != nil {
		return t.Reloj()
	}
	return time.Now()
}

// Workspaces devuelve los workspaces cargados, ordenados por nombre.
func (t *Trabajo) Workspaces() []workspace.Workspace {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]workspace.Workspace(nil), t.lista...)
}

// PeticionTrabajo indica qué tarjeta y en qué repo.
type PeticionTrabajo struct {
	Tablero string
	Tarjeta string
	Repo    string // vacío: el de la tarjeta si ya tiene uno; si no, el único gestionado
	Base    string
	Rama    string // vacío: la que dicta la plantilla del workspace; si no, gana sobre ella
	Tipo    string // feature, fix, chore…: llena {tipo} de la plantilla; vacío = feature
	Slug    string // kebab ascii opcional: sustituye al título en el slug de rama y ruta
	Modelo  string
	Autor   domain.Autor
}

// ResultadoTrabajo devuelve lo necesario para engancharse.
type ResultadoTrabajo struct {
	Terminal string        `json:"terminal"`
	Sesion   agente.Sesion `json:"sesion"`
	Worktree string        `json:"worktree"`
	Rama     string        `json:"rama"`
	// Base es la rama de la que partió la de la tarjeta (la de la madre, en una
	// subtarea cuya madre ya tenía worktree).
	Base     string `json:"base,omitempty"`
	Puerto   int    `json:"puerto"`
	Retomada bool   `json:"retomada"`
	Existia  bool   `json:"existia"` // la terminal ya estaba viva
	// Aviso no vacío = sin worktree: se trabaja en la carpeta del repo (sin git o sin commits).
	Aviso string `json:"aviso,omitempty"`
}

var ErrSinWorkspace = errors.New("el tablero no tiene workspace en este host")

// IDTerminal es el id estable de la terminal de una tarjeta.
// Si la tarjeta ya lleva el prefijo del tablero (per-001 en "per") no se repite.
func IDTerminal(tablero, tarjeta string) string {
	tab, tj := strings.ToLower(tablero), strings.ToLower(tarjeta)
	if strings.HasPrefix(tj, tab+"-") {
		return tj
	}
	return tab + "-" + tj
}

// Workspace devuelve el workspace cargado de un tablero.
func (t *Trabajo) Workspace(tablero string) (workspace.Workspace, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	ws, ok := t.workspaces[tablero]
	return ws, ok
}

// Trabajar prepara y lanza (o devuelve) la sesión de la tarjeta.
func (t *Trabajo) Trabajar(ctx context.Context, p PeticionTrabajo) (ResultadoTrabajo, error) {
	t.mu.Lock()
	ws, ok := t.workspaces[p.Tablero]
	t.mu.Unlock()
	if !ok {
		return ResultadoTrabajo{}, fmt.Errorf("%w: %s", ErrSinWorkspace, p.Tablero)
	}
	if p.Modelo != "" && !workspace.ModeloValido(p.Modelo) {
		return ResultadoTrabajo{}, fmt.Errorf("%w: modelo %q no válido", workspace.ErrInvalido, p.Modelo)
	}
	tj, err := t.Svc.Tarjeta(p.Tablero, p.Tarjeta)
	if err != nil {
		return ResultadoTrabajo{}, err
	}
	idTerm := IDTerminal(p.Tablero, p.Tarjeta)

	// Una terminal por tarjeta: si está viva y su agente sigue en marcha, se devuelve
	// tal cual. Si el agente ya terminó o falló (queda solo el shell), esa terminal
	// se cierra para abrir otra con el agente retomado, pero solo cuando ya pasó todo
	// lo que puede fallar: si preparar falla, el shell sigue ahí y se puede usar.
	var shell *pty.Terminal
	if term, err := t.Terminales.Obtener(idTerm); err == nil && term.Info().Viva {
		s, ok := t.Sesiones.PorTarjeta(p.Tablero, p.Tarjeta)
		if ok && s.Estado != agente.Terminada && s.Estado != agente.Fallo {
			return ResultadoTrabajo{Terminal: idTerm, Sesion: s, Worktree: term.Info().Dir, Existia: true}, nil
		}
		shell = term
	}

	// Una subtarea sin repo propio hereda el de su madre.
	madre := t.madreDe(tj)
	pedido := p.Repo
	if pedido == "" && len(tj.Repos) == 0 && madre != nil && len(madre.Repos) > 0 {
		pedido = madre.Repos[len(madre.Repos)-1].Repo
	}
	repo, base := elegirRepo(ws, tj, pedido, p.Base)
	if repo == "" {
		return ResultadoTrabajo{}, fmt.Errorf("indica el repo: el workspace %s gestiona %v", ws.Nombre, ws.Repos.Gestionados)
	}
	// Si la tarjeta ya tiene un worktree de este repo, se retoma ahí y en la rama que
	// tenga ahora: quien trabaja en él (la persona o el agente) puede haber cambiado
	// de rama a propósito, y la tarjeta, de título. Pedir una rama, un tipo o un slug
	// concretos sigue siendo preparar uno.
	var prep workspace.Resultado
	previo, retoma := worktreeDeTarjeta(tj, ws, repo)
	retoma = retoma && p.Rama == "" && p.Tipo == "" && p.Slug == ""
	if !retoma && p.Base == "" && madre != nil {
		// La rama de una subtarea parte de la de su madre (si esta ya tiene worktree):
		// así integrar la hija en la madre es un merge de lo que la hija añadió. Una
		// base pedida a mano gana.
		if mw, ok := worktreeDeTarjeta(*madre, ws, repo); ok && mw.Rama != "" {
			base = mw.Rama
		}
	}
	if retoma {
		prep, err = t.Preparador.Retomar(ctx, ws, tj.ID, repo, strings.TrimPrefix(previo.Worktree, ws.Host+":"))
	} else {
		prep, err = t.Preparador.Preparar(ctx, ws, tj.ID, tj.Titulo, repo, base, p.Rama, p.Tipo, p.Slug)
	}
	if err != nil && !errors.Is(err, workspace.ErrBootstrap) {
		return ResultadoTrabajo{}, err
	}
	if err != nil {
		// Bootstrap fallido: el worktree existe; se sigue y queda en la bitácora.
		_ = t.Svc.Nota(ctx, p.Tablero, tj.ID, sistema(), "bootstrap falló: "+err.Error())
	}
	if prep.Aviso != "" && !slices.ContainsFunc(tj.Repos, func(r domain.RepoTrabajo) bool {
		return r.Repo == repo && r.Worktree == ws.Host+":"+prep.Worktree
	}) { // solo la primera vez que se trabaja así, no en cada retomar
		_ = t.Svc.Nota(ctx, p.Tablero, tj.ID, sistema(), prep.Aviso+" ("+repo+")")
	}
	registro := domain.RepoTrabajo{Repo: repo, Rama: prep.Rama, Base: prep.Base, Worktree: ws.Host + ":" + prep.Worktree}
	if retoma {
		// La base es de cuando se creó la rama. Con HEAD suelto la tarjeta conserva
		// su rama; si el worktree está en otra, la tarjeta pasa a esa y lo anota.
		registro.Base = previo.Base
		switch {
		case prep.Rama == "":
			registro.Rama = previo.Rama
		case previo.Rama != "" && prep.Rama != previo.Rama:
			_ = t.Svc.Nota(ctx, p.Tablero, tj.ID, sistema(), fmt.Sprintf("el worktree de %s está en la rama %s (antes %s): se retoma ahí", repo, prep.Rama, previo.Rama))
		}
	}
	if err := t.registrarRepo(ctx, p.Tablero, tj, registro); err != nil {
		return ResultadoTrabajo{}, err
	}

	// Retomar la última sesión de claude de la tarjeta, si la hay.
	sesionID, retomar := "", false
	for i := len(tj.Sesiones) - 1; i >= 0; i-- {
		if tj.Sesiones[i].Agente == "claude" && tj.Sesiones[i].ID != "" {
			// Solo se retoma si Claude llegó a guardar la conversación; si no, --resume falla.
			if TranscriptoExiste(ws.Identidad.ClaudeConfigDir, tj.Sesiones[i].ID) {
				sesionID, retomar = tj.Sesiones[i].ID, true
			}
			break
		}
	}
	if sesionID == "" {
		sesionID = agente.NuevoID()
	}
	t.distribuir(ws)
	carpeta, memoria := contextoDe(ws, tj.SinContexto)
	settings, mcpConfig, err := t.escribirSettings(sesionID, memoria, t.dirsExtraSesion(ws)...)
	if err != nil {
		return ResultadoTrabajo{}, err
	}
	cmd := agente.ComandoClaude(sesionID, settings, mcpConfig, ws.ModeloSesion(p.Modelo, modeloDeTarjeta(tj)), retomar, carpeta, t.Canales)

	env := workspace.EntornoProceso(ws, conContexto(t.conPuente(map[string]string{
		"AMNESIA_BOARD":   p.Tablero,
		"AMNESIA_CARD":    tj.ID,
		"AMNESIA_SESSION": sesionID,
		"AMNESIA_URL":     t.URLDaemon, acceso.EnvToken: t.TokenDaemon,
		"AMNESIA_WORKTREE": prep.Worktree,
		"AMNESIA_REPO":     filepath.Join(ws.Raiz, repo),
		"AMNESIA_TERMINAL": idTerm,
		"PORT":             fmt.Sprint(prep.Puerto),
	}), carpeta))
	if shell != nil {
		cerrarShell(shell)
	}
	t.Sesiones.Registrar(agente.Sesion{ID: sesionID, Agente: "claude", Tablero: p.Tablero, Tarjeta: tj.ID, Terminal: idTerm, Worktree: prep.Worktree, Workspace: ws.Nombre, Persona: t.Persona, Repo: repo})
	argv, linea := t.comandoAgente(cmd, sesionID, true)
	if _, err := t.Terminales.Crear(pty.Opciones{
		ID: idTerm, Tarjeta: tj.ID, Workspace: ws.Nombre, Persona: t.Persona, Dir: prep.Worktree, Env: env,
		Cmd: argv, LineaCmd: linea,
	}); err != nil {
		t.Sesiones.Actualizar(sesionID, func(s *agente.Sesion) { s.Estado = agente.Fallo })
		return ResultadoTrabajo{}, err
	}
	t.mu.Lock()
	if t.porTerminal == nil {
		t.porTerminal = map[string]string{}
	}
	t.porTerminal[idTerm] = sesionID
	t.mu.Unlock()

	t.guardarSesion(ctx, ws, domain.Sesion{
		ID: sesionID, Workspace: ws.Nombre, Host: ws.Host, Repo: repo, Dir: prep.Worktree, Rama: prep.Rama,
		Herramienta: domain.HerramientaClaude, Origen: domain.OrigenAmnesia,
		Tablero: p.Tablero, Tarjeta: tj.ID, Terminal: idTerm, ConfigDir: ws.Identidad.ClaudeConfigDir, Inicio: t.ahora(),
	})
	{ // nueva o retomada: la tarjeta refleja que hay una sesión en curso
		_, _ = t.Svc.publicar(ctx, p.Tablero, domain.EvSesionIniciada, tj.ID, p.Autor,
			domain.PayloadSesion{Agente: "claude", SesionID: sesionID, Host: ws.Host, Terminal: idTerm})
	}
	s, _ := t.Sesiones.Obtener(sesionID)
	return ResultadoTrabajo{Terminal: idTerm, Sesion: s, Worktree: prep.Worktree, Rama: prep.Rama, Base: registro.Base, Puerto: prep.Puerto, Retomada: retomar, Aviso: prep.Aviso}, nil
}

// madreDe devuelve la tarjeta madre de tj, o nil si no es una subtarea (o su madre
// ya no se puede leer: la subtarea se trabaja como una tarjeta suelta).
func (t *Trabajo) madreDe(tj domain.Tarjeta) *domain.Tarjeta {
	if tj.Padre == "" {
		return nil
	}
	m, err := t.Svc.Tarjeta(tj.Tablero, tj.Padre)
	if err != nil {
		return nil
	}
	return &m
}

// AlSalirAgente se llama cuando el proceso del agente termina dentro de la
// terminal (lo avisa el envoltorio). código ≠ 0 = falló.
func (t *Trabajo) AlSalirAgente(ctx context.Context, sesionID string, codigo int) {
	s, ok := t.Sesiones.Actualizar(sesionID, func(s *agente.Sesion) {
		if codigo != 0 {
			s.Estado = agente.Fallo
		} else {
			s.Estado = agente.Terminada
		}
	})
	if !ok {
		return
	}
	resultado := "terminada"
	if codigo != 0 {
		resultado = "falló"
	}
	t.cerrarSesionMemoria(ctx, s, resultado)
	t.cerrarTranscript(s, "")
	t.olvidarInicio(sesionID) // sin depender de que haya canal de avisos
	t.relevos.Delete(sesionID)
	t.borrarHojaDeOpenCode(sesionID)
	t.Avisos.Baja(sesionID)
	if s.Tarjeta == "" { // sin tarjeta no hay evento de hub que publicar
		return
	}
	_, _ = t.Svc.publicar(ctx, s.Tablero, domain.EvSesionTerminada, s.Tarjeta, sistema(),
		domain.PayloadSesion{Agente: s.Agente, SesionID: s.ID, Resultado: resultado})
}

// guardarSesion da de alta (o reabre, si se retoma) la sesión en la memoria de
// su workspace. En Trabajar la memoria es secundaria: un fallo se registra y el
// trabajo sigue. Una sesión que ya estaba conserva su inicio, hilo, transcript,
// cierre y resumen; solo se reabre (sin fin ni resultado).
func (t *Trabajo) guardarSesion(ctx context.Context, ws workspace.Workspace, s domain.Sesion) {
	if err := t.reabrirSesion(ctx, ws, s); err != nil {
		slog.Default().Warn("guardar la sesión en la memoria", "sesion", s.ID, "workspace", ws.Nombre, "err", err)
	}
}

func (t *Trabajo) reabrirSesion(ctx context.Context, ws workspace.Workspace, s domain.Sesion) error {
	if t.Memoria == nil {
		return nil
	}
	m, err := t.Memoria.De(ws.Nombre)
	if err != nil {
		return err
	}
	if prev, err := m.Sesion(ctx, s.ID); err == nil {
		if !prev.Inicio.IsZero() {
			s.Inicio = prev.Inicio
		}
		if s.Hilo == "" {
			s.Hilo = prev.Hilo
		}
		s.Transcript, s.Cierre, s.Resumen = prev.Transcript, prev.Cierre, prev.Resumen
	} else if !errors.Is(err, memstore.ErrNoEncontrado) {
		return err
	}
	s.Fin, s.Resultado = time.Time{}, ""
	return m.GuardarSesion(ctx, s)
}

// cerrarSesionMemoria anota el fin y cómo terminó la sesión en su memoria.
func (t *Trabajo) cerrarSesionMemoria(ctx context.Context, s agente.Sesion, resultado string) {
	if t.Memoria == nil || s.Workspace == "" {
		return
	}
	err := func() error {
		m, err := t.Memoria.De(s.Workspace)
		if err != nil {
			return err
		}
		se, err := m.Sesion(ctx, s.ID)
		if err != nil {
			return err
		}
		se.Fin, se.Resultado = t.ahora(), resultado
		if se.Fin.Before(se.Inicio) {
			se.Fin = se.Inicio
		}
		return m.GuardarSesion(ctx, se)
	}()
	if err != nil && !errors.Is(err, memstore.ErrNoEncontrado) {
		slog.Default().Warn("cerrar la sesión en la memoria", "sesion", s.ID, "workspace", s.Workspace, "err", err)
	}
}

// AlCerrarTerminal se llama cuando el proceso de la terminal (el shell) termina.
func (t *Trabajo) AlCerrarTerminal(info pty.Info) {
	t.olvidarInicio(info.ID)       // sin depender de que haya canal de avisos
	t.Avisos.BajaTerminal(info.ID) // un agente abierto a mano en ella
	t.Permisos.BajaTerminal(info.ID)
	t.mu.Lock()
	id := t.porTerminal[info.ID]
	t.mu.Unlock()
	if id == "" {
		return
	}
	if s, ok := t.Sesiones.Obtener(id); ok && s.Estado != agente.Terminada && s.Estado != agente.Fallo {
		t.AlSalirAgente(context.Background(), id, max(info.Codigo, 1))
	}
}

// worktreeDeTarjeta da el registro del worktree de repo en el que la tarjeta ya
// trabaja en este host, si su carpeta sigue ahí. La carpeta del propio repo (uno
// sin git o sin commits se trabaja en ella) no cuenta: eso lo decide Preparar.
func worktreeDeTarjeta(tj domain.Tarjeta, ws workspace.Workspace, repo string) (domain.RepoTrabajo, bool) {
	for i := len(tj.Repos) - 1; i >= 0; i-- {
		r := tj.Repos[i]
		dir, ok := strings.CutPrefix(r.Worktree, ws.Host+":")
		if r.Repo != repo || !ok || dir == "" || filepath.Clean(dir) == filepath.Join(ws.Raiz, repo) {
			continue
		}
		if esDir(dir) {
			return r, true
		}
	}
	return domain.RepoTrabajo{}, false
}

func (t *Trabajo) registrarRepo(ctx context.Context, tablero string, tj domain.Tarjeta, r domain.RepoTrabajo) error {
	repos := append([]domain.RepoTrabajo(nil), tj.Repos...)
	for i := range repos {
		if repos[i].Repo == r.Repo {
			if repos[i].Rama == r.Rama && repos[i].Worktree == r.Worktree {
				return nil
			}
			r.PRs = repos[i].PRs
			repos[i] = r
			return t.Svc.Campo(ctx, tablero, tj.ID, sistema(), "repos", repos)
		}
	}
	return t.Svc.Campo(ctx, tablero, tj.ID, sistema(), "repos", append(repos, r))
}

// distribuir lleva al workspace sus servidores MCP y agentes (ver Distribuir).
func (t *Trabajo) distribuir(ws workspace.Workspace) {
	if t.Distribuir != nil {
		t.Distribuir(ws)
	}
}

// memoria es el autoMemoryDirectory de la sesión (vacío = la memoria de su repo).
// dirsExtra van a permissions.additionalDirectories (ver agente.SettingsSesion).
func (t *Trabajo) escribirSettings(sesionID, memoria string, dirsExtra ...string) (settings, mcpConfig string, err error) {
	dir := filepath.Join(t.DirRun, "sesiones")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", "", err
	}
	b, err := agente.SettingsSesion(t.URLDaemon, sesionID, t.Binario, memoria, dirsExtra...)
	if err != nil {
		return "", "", err
	}
	settings = filepath.Join(dir, sesionID+".json")
	if err := os.WriteFile(settings, b, 0o600); err != nil {
		return "", "", err
	}
	if t.ConfigMCP == nil && !t.Canales {
		return settings, "", nil
	}
	cfg := map[string]any{"mcpServers": map[string]any{}}
	if t.ConfigMCP != nil {
		cfg = t.ConfigMCP(t.URLDaemon, sesionID)
	}
	if t.Canales {
		srv, _ := cfg["mcpServers"].(map[string]any)
		if srv == nil {
			srv = map[string]any{}
			cfg["mcpServers"] = srv
		}
		srv[agente.NombreCanal] = agente.ConfigCanal(t.Binario, t.URLDaemon, sesionID)
	}
	m, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return "", "", err
	}
	mcpConfig = filepath.Join(dir, sesionID+".mcp.json")
	return settings, mcpConfig, os.WriteFile(mcpConfig, m, 0o600)
}

// elegirRepo decide repo y base. La base solo sale de la petición o del
// workspace; si ninguno la fija queda vacía y Preparar usa main o master. La base
// registrada en la tarjeta (p. ej. la de una card importada) no cuenta como
// configuración.
func elegirRepo(ws workspace.Workspace, tj domain.Tarjeta, repo, base string) (string, string) {
	if repo == "" && len(tj.Repos) > 0 {
		repo = tj.Repos[len(tj.Repos)-1].Repo
	}
	if repo == "" && len(ws.Repos.Gestionados) == 1 {
		repo = ws.Repos.Gestionados[0]
	}
	if base == "" {
		base = ws.Worktrees.BasePorDefecto
	}
	return repo, base
}

// envoltorioAgente corre el agente (en bash) y, al salir, avisa al daemon con su
// código y deja un shell abierto: la terminal de la tarjeta no se cierra cuando el
// agente acaba. AMNESIA_MANAGED va solo en el proceso del agente: esta sesión
// trae su propio contexto, y un agente abierto a mano después en el mismo shell
// recibe el del puente. Con gestionada=false no se marca al agente: uno que
// amnesia lanza pero que no recibe su contexto por hooks (OpenCode) lo recibe por
// el plugin del puente, que calla si ve la marca. En Windows el equivalente es
// envoltorioCmd.
func envoltorioAgente(cmd []string, binario, url, sesion string, gestionada bool) string {
	partes := make([]string, len(cmd))
	for i, c := range cmd {
		partes[i] = shellq.Posix(c)
	}
	marca := ""
	if gestionada {
		marca = "AMNESIA_MANAGED=1 "
	}
	return fmt.Sprintf(`%s%s; c=$?; %s hook output --url %s --session %s --code "$c" >/dev/null 2>&1; printf '\n[amnesia] la sesión del agente terminó (código %%s). Esta terminal sigue abierta.\n' "$c"; exec "${SHELL:-bash}" -l`,
		marca, strings.Join(partes, " "), shellq.Posix(binario), shellq.Posix(url), shellq.Posix(sesion))
}

func sistema() domain.Autor { return domain.Autor{Tipo: domain.AutorSistema, ID: "amnesia"} }

// ---- Contextos para los hooks ----

// Contextos implementa agente.Contextos sobre el servicio y la memoria.
type Contextos struct {
	Svc *Servicio
	// Trabajo da la memoria de los workspaces para el paquete de arranque y el
	// contexto por mensaje (nil = solo lo de la tarjeta).
	Trabajo *Trabajo
}

var _ agente.Contextos = Contextos{}

// Tarjeta devuelve el texto completo de la tarjeta (el de card_get) y su
// versión de spec vigente.
func (c Contextos) Tarjeta(tablero, tarjeta string) (string, int, error) {
	if tarjeta == "" { // sin tarjeta no hay qué leer
		return "", 0, nil
	}
	f, v, err := c.Svc.textoTarjeta(tablero, tarjeta)
	if err != nil {
		return "", 0, err
	}
	texto := f(LimiteContexto)
	if c.Trabajo != nil { // las imágenes adjuntas, con la ruta con la que el agente las abre
		if ws, ok := c.Trabajo.Workspace(tablero); ok {
			texto = c.Trabajo.ConRutasDeAdjuntos(ws.Nombre, texto)
		}
	}
	return texto, v, nil
}

func (c Contextos) AvisoSpec(tablero, tarjeta string, vista int) (string, int) {
	if tarjeta == "" {
		return "", vista
	}
	tj, err := c.Svc.Tarjeta(tablero, tarjeta)
	if err != nil {
		return "", vista
	}
	s, ok := tj.SpecVigente()
	if !ok {
		return "", vista
	}
	return AvisoSpec(tj, vista), s.Version
}

// TranscriptoExiste busca <config>/projects/*/<id>.jsonl. configDir vacío = ~/.claude.
// --resume funciona desde cualquier cwd (verificado en E5), así que basta con que exista.
func TranscriptoExiste(configDir, sesionID string) bool {
	if configDir == "" {
		h, err := os.UserHomeDir()
		if err != nil {
			return false
		}
		configDir = filepath.Join(h, ".claude")
	}
	m, _ := filepath.Glob(filepath.Join(configDir, "projects", "*", sesionID+".jsonl"))
	return len(m) > 0
}
