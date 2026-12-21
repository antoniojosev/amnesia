package agente

import (
	"encoding/json"
	"fmt"
	"github.com/antoniojosev/amnesia/internal/acceso"
	"github.com/antoniojosev/amnesia/internal/permisos"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/antoniojosev/amnesia/internal/shellq"
)

// Contextos da el texto que se inyecta al agente. Lo implementa la capa app.
type Contextos interface {
	// Inicio devuelve el paquete de contexto de la sesión (tarjeta si la hay y
	// memoria del workspace) y la versión de spec incluida. Se llama al abrir
	// la sesión (SessionStart, que Claude Code vuelve a ejecutar con source
	// «compact» tras compactar).
	Inicio(s Sesion) (texto string, versionSpec int, err error)
	// AvisoSpec devuelve el aviso si la spec avanzó más allá de vista, y la versión vigente.
	AvisoSpec(tablero, tarjeta string, vista int) (texto string, vigente int)
	// Sugerencia devuelve las líneas de memoria relacionadas con el mensaje de
	// la persona, o "" si no hay coincidencia fuerte. Debe responder en
	// milisegundos y nunca fallar hacia el agente.
	Sugerencia(s Sesion, prompt string) string
}

// Avisos es el canal de avisos por sesión: lo que le pasó a lo que la sesión
// sigue (su tarjeta, su entorno, su hilo, las terminales de su workspace) desde
// su último mensaje. Lo implementa la capa app; nil = sin canal. Los métodos se
// llaman dentro de la petición del hook: deben ser rápidos y no pueden fallar
// hacia el agente.
type Avisos interface {
	// Alta empieza a seguir la sesión (idempotente). Se llama al abrir la sesión.
	Alta(s Sesion)
	// Entregar devuelve el texto de los avisos pendientes de la sesión y los da por
	// entregados (vacío si no hay). s.SpecVista dice qué versión de la spec ya vio.
	Entregar(s Sesion) string
	// Baja deja de seguir la sesión (SessionEnd).
	Baja(sesion string)
}

// Permisos guarda lo que la persona decidió «siempre» para una sesión. Lo
// implementa la capa app; nil = no hay reglas. Se llama dentro de la petición del
// hook: debe ser rápido y no puede fallar hacia el agente.
type Permisos interface {
	// Baja olvida las reglas de la sesión (SessionEnd): una regla «siempre» solo
	// vale mientras la sesión vive.
	Baja(sesion string)
}

// Conversacion recibe lo que se dice en cada sesión, a medida que llegan los
// hooks. La implementa la capa app (guarda turnos y copia el transcript). Los
// métodos se llaman dentro de la petición del hook: deben ser rápidos y no
// pueden fallar hacia el agente (los errores se registran por dentro).
type Conversacion interface {
	// AlPrompt: la persona envió un mensaje (UserPromptSubmit).
	AlPrompt(s Sesion, prompt string)
	// AlTocarArchivo: el agente va a escribir ruta (PreToolUse de Write, Edit…).
	AlTocarArchivo(s Sesion, ruta string)
	// AlResponder: el agente terminó de responder (Stop). transcript es la ruta
	// que Claude Code manda del .jsonl de la conversación.
	AlResponder(s Sesion, respuesta, transcript string)
	// AlTerminar: la sesión terminó (SessionEnd).
	AlTerminar(s Sesion, transcript string)
}

// UsoContexto anota el uso que hace el agente del detalle de los bloques de
// contexto que amnesia le ofrece (entorno, terminales, relevo, memoria). Lo
// implementa la capa app; nil = no se anota. Se llama dentro de la petición del
// hook: debe ser rápido y no puede fallar hacia el agente.
type UsoContexto interface {
	// AlUsarHerramienta: el agente va a llamar a una herramienta (PreToolUse). El
	// nombre es el de Claude Code (mcp__<servidor>__<herramienta>) y entrada, la
	// entrada de la herramienta sin interpretar.
	AlUsarHerramienta(s Sesion, herramienta string, entrada json.RawMessage)
}

// SalidaHook es la respuesta JSON que entiende Claude Code.
type SalidaHook struct {
	HookSpecificOutput *Especifica `json:"hookSpecificOutput,omitempty"`
	// Amnesia solo va en la respuesta a un cliente que pidió ver los avisos sin
	// consumirlos (el plugin de OpenCode): qué avisos eran, para confirmarlos
	// cuando la llamada principal al modelo los haya llevado.
	Amnesia *MarcasAvisos `json:"amnesia,omitempty"`
}

// MarcasAvisos son los avisos que se mostraron sin darlos por entregados: los
// que fueron con su texto y los que fueron resumidos en una línea.
type MarcasAvisos struct {
	IDs       []string `json:"ids,omitempty"`
	Resumidos []string `json:"resumidos,omitempty"`
}

type Especifica struct {
	HookEventName     string `json:"hookEventName"`
	AdditionalContext string `json:"additionalContext,omitempty"`
	// Decision es la respuesta a un hook PermissionRequest.
	Decision *DecisionPermiso `json:"decision,omitempty"`
	// PermissionDecision y UpdatedInput son la respuesta a un hook PreToolUse: con
	// «allow» y la entrada completada (AskUserQuestion con sus «answers») la
	// herramienta corre sin preguntar en la terminal.
	PermissionDecision string          `json:"permissionDecision,omitempty"`
	UpdatedInput       json.RawMessage `json:"updatedInput,omitempty"`
}

// DecisionPermiso es lo que Claude Code entiende de un hook PermissionRequest:
// «allow» o «deny» (con su motivo). Sin decisión (el hook no imprime ninguna),
// Claude hace su pregunta de siempre en la terminal.
type DecisionPermiso struct {
	Behavior string `json:"behavior"`
	Message  string `json:"message,omitempty"`
}

// SalidaPermiso es la respuesta de un hook PermissionRequest: allow, deny (con
// motivo para el agente) o, con cualquier otra cosa, nada.
func SalidaPermiso(decision, mensaje string) SalidaHook {
	switch decision {
	case "allow":
		return SalidaHook{HookSpecificOutput: &Especifica{HookEventName: "PermissionRequest", Decision: &DecisionPermiso{Behavior: "allow"}}}
	case "deny":
		return SalidaHook{HookSpecificOutput: &Especifica{HookEventName: "PermissionRequest", Decision: &DecisionPermiso{Behavior: "deny", Message: mensaje}}}
	}
	return SalidaHook{}
}

// SalidaPregunta es la respuesta de un hook PreToolUse a AskUserQuestion contestada
// desde la interfaz: la entrada original más «answers» (texto de la pregunta →
// respuesta elegida; las múltiples unidas por coma), que es lo que Claude Code
// documenta para que la herramienta corra sin preguntar en la terminal.
func SalidaPregunta(entrada json.RawMessage, respuestas map[string]string) SalidaHook {
	var in map[string]json.RawMessage
	if json.Unmarshal(entrada, &in) != nil || in == nil {
		in = map[string]json.RawMessage{}
	}
	r, _ := json.Marshal(respuestas)
	in["answers"] = r
	out, _ := json.Marshal(in)
	return SalidaHook{HookSpecificOutput: &Especifica{HookEventName: "PreToolUse", PermissionDecision: "allow", UpdatedInput: out}}
}

// PlazoHookPermiso son los segundos que Claude Code deja correr el hook de
// permisos: tiene que cubrir lo máximo que puede esperar una decisión
// (config.MaxEsperaPermiso) con holgura para que el hook cierre por su cuenta.
const PlazoHookPermiso = 660

// entradaHook son los campos de los hooks que usamos; el resto se ignora.
type entradaHook struct {
	SessionID            string `json:"session_id"`
	HookEventName        string `json:"hook_event_name"`
	Source               string `json:"source"`
	NotificationType     string `json:"notification_type"`
	Message              string `json:"message"`
	LastAssistantMessage string `json:"last_assistant_message"`
	ToolName             string `json:"tool_name"`
	Reason               string `json:"reason"`
	Prompt               string `json:"prompt"`
	TranscriptPath       string `json:"transcript_path"`
	// ToolInput se lee aparte y sin exigir forma: cada herramienta trae la suya.
	ToolInput json.RawMessage `json:"tool_input"`
}

// archivoDeHerramienta devuelve el archivo que una herramienta de escritura va a
// tocar, o "" si no es una o su entrada no tiene esa forma.
func archivoDeHerramienta(nombre string, entrada json.RawMessage) string {
	switch nombre {
	case "Write", "Edit", "MultiEdit", "NotebookEdit":
	default:
		return ""
	}
	var e struct {
		FilePath     string `json:"file_path"`
		NotebookPath string `json:"notebook_path"`
	}
	if json.Unmarshal(entrada, &e) != nil {
		return ""
	}
	if e.FilePath != "" {
		return e.FilePath
	}
	return e.NotebookPath
}

// Cabecera con el id de sesión que ponen los hooks http de amnesia.
const CabeceraSesion = "X-Amnesia-Sesion"

// herramientas que cuentan como "tocó código" para encolar un cierre.
var herramientasEscritura = map[string]bool{"Write": true, "Edit": true, "MultiEdit": true, "NotebookEdit": true, "Bash": true}

// Receptor atiende los hooks de las sesiones lanzadas por el daemon.
type Receptor struct {
	Registro  *Registro
	Contextos Contextos
	Log       *slog.Logger
	// Conversacion guarda turnos y transcripts (nil = no se registra la conversación).
	Conversacion Conversacion
	// AlTerminar se llama cuando una sesión pasa a idle o terminada (cola de cierre en F1).
	AlParar func(Sesion)
	// AlSalirAgente recibe el código de salida del proceso del agente (lo manda
	// `amnesia hook output` desde el envoltorio de la terminal).
	AlSalirAgente func(sesion string, codigo int)
	// AlCommit recibe el worktree donde se hizo un commit (lo manda el gancho
	// post-commit que `amnesia setup repo` instala en el modo visible). Solo
	// pide leer ya las marcas: no crea nada ni se fía de la ruta (el daemon
	// solo escanea los worktrees que ya vigila).
	AlCommit func(worktree string)
	// Avisos entrega lo que cambió desde el último mensaje (nil = sin avisos).
	Avisos Avisos
	// Uso anota qué bloques de contexto usa el agente (nil = no se anota).
	Uso UsoContexto
	// Permisos olvida las reglas «siempre» de la sesión cuando termina (nil = no hay).
	Permisos Permisos
}

// Registrar monta las rutas:
//   - GET  /hooks/session-start?sesion=ID  (lo llama `amnesia hook session-start`, porque
//     SessionStart no admite hooks http)
//   - POST /hooks/post-commit?worktree=RUTA (lo llama el gancho post-commit del repo, modo visible)
//   - POST /hooks/{evento}                 (hooks http directos, cabecera X-Amnesia-Sesion)
func (rc *Receptor) Registrar(mux *http.ServeMux) {
	mux.HandleFunc("GET /hooks/session-start", rc.sessionStart)
	mux.HandleFunc("POST /hooks/salida", rc.salida)
	mux.HandleFunc("POST /hooks/post-commit", rc.postCommit)
	mux.HandleFunc("POST /hooks/{evento}", rc.evento)
}

func (rc *Receptor) salida(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("sesion")
	codigo, err := strconv.Atoi(r.URL.Query().Get("codigo"))
	if err != nil {
		http.Error(w, `{"error":"codigo inválido"}`, http.StatusBadRequest)
		return
	}
	if _, ok := rc.Registro.Obtener(id); ok && rc.AlSalirAgente != nil {
		rc.AlSalirAgente(id, codigo)
	}
	escribirJSON(w, SalidaHook{})
}

func (rc *Receptor) postCommit(w http.ResponseWriter, r *http.Request) {
	if wt := r.URL.Query().Get("worktree"); wt != "" && len(wt) <= 4096 && rc.AlCommit != nil {
		rc.AlCommit(wt)
	}
	escribirJSON(w, SalidaHook{})
}

func (rc *Receptor) sessionStart(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("sesion")
	s, ok := rc.Registro.Obtener(id)
	if !ok {
		escribirJSON(w, SalidaHook{}) // sesión ajena a amnesia: no inyecta nada
		return
	}
	if rc.Avisos != nil {
		rc.Avisos.Alta(s)
	}
	texto, version, err := rc.Contextos.Inicio(s)
	if err != nil {
		rc.Log.Warn("contexto de inicio", "sesion", id, "err", err)
		escribirJSON(w, SalidaHook{})
		return
	}
	rc.Registro.Actualizar(id, func(s *Sesion) {
		s.SpecVista = version
		if s.Estado == Preparando {
			s.Estado = Idle // arrancó y espera el primer prompt
		}
	})
	if texto == "" {
		escribirJSON(w, SalidaHook{})
		return
	}
	escribirJSON(w, SalidaHook{HookSpecificOutput: &Especifica{HookEventName: "SessionStart", AdditionalContext: texto}})
}

func (rc *Receptor) evento(w http.ResponseWriter, r *http.Request) {
	id := r.Header.Get(CabeceraSesion)
	var in entradaHook
	if err := json.NewDecoder(io.LimitReader(r.Body, 4<<20)).Decode(&in); err != nil {
		escribirJSON(w, SalidaHook{})
		return
	}
	if id == "" {
		id = in.SessionID
	}
	if _, ok := rc.Registro.Obtener(id); !ok {
		escribirJSON(w, SalidaHook{})
		return
	}
	evento := r.PathValue("evento")
	var salida SalidaHook
	s, _ := rc.Registro.Actualizar(id, func(s *Sesion) {
		switch evento {
		case "UserPromptSubmit":
			s.Estado = Trabajando
		case "PreToolUse", "PostToolUse":
			if s.Estado != Trabajando {
				s.Estado = Trabajando
			}
			if herramientasEscritura[in.ToolName] {
				s.Tocado = true
			}
		case "Notification":
			switch in.NotificationType {
			case "idle_prompt":
				s.Estado = Idle
			case "permission_prompt":
				s.Estado, s.Motivo, s.Necesita = TeNecesita, recortar(in.Message, 300), NecesitaPermiso
			default: // agent_needs_input, elicitation_dialog, desconocidos…
				s.Estado, s.Motivo, s.Necesita = TeNecesita, recortar(in.Message, 300), NecesitaPregunta
			}
		case "PermissionRequest":
			s.Estado, s.Motivo, s.Necesita = TeNecesita, "pide permiso para "+in.ToolName, NecesitaPermiso
		case "Stop":
			s.Estado = Idle
			s.UltimoMsg = recortar(in.LastAssistantMessage, 8000)
		case "SessionEnd":
			s.Estado = Terminada
		case "PostCompact":
			// Claude compactó la conversación: no cambia el estado del agente. El
			// paquete NO se manda aquí: PostCompact no admite hookSpecificOutput
			// (su salida solo se muestra en pantalla). Justo después Claude Code
			// ejecuta SessionStart con source «compact», y ese hook (sin matcher)
			// llama a GET /hooks/session-start, que recalcula y reenvía el paquete.
		}
	})
	rc.conversacion(evento, s, in)
	if evento == "PreToolUse" && rc.Uso != nil && in.ToolName != "" {
		rc.Uso.AlUsarHerramienta(s, in.ToolName, in.ToolInput)
	}
	switch evento {
	case "UserPromptSubmit":
		if texto := rc.contextoPorMensaje(id, s, in.Prompt); texto != "" {
			salida.HookSpecificOutput = &Especifica{HookEventName: "UserPromptSubmit", AdditionalContext: texto}
		}
	}
	if evento == "SessionEnd" && rc.Avisos != nil {
		rc.Avisos.Baja(id)
	}
	if evento == "SessionEnd" && rc.Permisos != nil {
		rc.Permisos.Baja(id)
	}
	if (evento == "Stop" || evento == "SessionEnd") && rc.AlParar != nil {
		rc.AlParar(s)
	}
	escribirJSON(w, salida)
}

// contextoPorMensaje arma lo que se agrega al mensaje de la persona: el aviso
// de que la spec de la tarjeta cambió, lo que el canal tiene pendiente (otros
// cambios de la tarjeta, el entorno, el hilo, las terminales) y, si la memoria
// encuentra algo muy relacionado, unas líneas de ella. Vacío si no hay nada que
// decir.
func (rc *Receptor) contextoPorMensaje(id string, s Sesion, prompt string) string {
	var partes []string
	if s.Tarjeta != "" {
		if texto, vigente := rc.Contextos.AvisoSpec(s.Tablero, s.Tarjeta, s.SpecVista); texto != "" {
			rc.Registro.Actualizar(id, func(s *Sesion) { s.SpecVista = vigente })
			s.SpecVista = vigente // la spec ya se dio entera: el canal no la repite
			partes = append(partes, texto)
		}
	}
	if rc.Avisos != nil {
		if texto := rc.Avisos.Entregar(s); texto != "" {
			partes = append(partes, texto)
		}
	}
	if s.Workspace != "" {
		if texto := rc.Contextos.Sugerencia(s, prompt); texto != "" {
			partes = append(partes, texto)
		}
	}
	return strings.Join(partes, "\n\n")
}

// conversacion pasa a la memoria lo que el hook trae de la conversación.
func (rc *Receptor) conversacion(evento string, s Sesion, in entradaHook) {
	if rc.Conversacion == nil {
		return
	}
	switch evento {
	case "UserPromptSubmit":
		rc.Conversacion.AlPrompt(s, in.Prompt)
	case "PreToolUse":
		if ruta := archivoDeHerramienta(in.ToolName, in.ToolInput); ruta != "" {
			rc.Conversacion.AlTocarArchivo(s, ruta)
		}
	case "Stop":
		rc.Conversacion.AlResponder(s, in.LastAssistantMessage, in.TranscriptPath)
	case "SessionEnd":
		rc.Conversacion.AlTerminar(s, in.TranscriptPath)
	}
}

func recortar(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	for n > 0 && (s[n]&0xC0) == 0x80 {
		n--
	}
	return s[:n] + "…"
}

func escribirJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

// SettingsSesion genera el archivo que se pasa con `claude --settings`: los hooks
// de amnesia solo existen en sesiones lanzadas por amnesia y se combinan con la
// configuración normal del usuario sin tocarla.
// memoria, si no está vacía, es el autoMemoryDirectory de la sesión (la memoria
// compartida de la carpeta de contexto del workspace). dirsExtra son carpetas
// que la sesión puede leer sin pedir permiso (los adjuntos del workspace): van a
// permissions.additionalDirectories.
func SettingsSesion(urlBase, sesionID, binario, memoria string, dirsExtra ...string) ([]byte, error) {
	hookHTTP := func(ev string) []any {
		return []any{map[string]any{"hooks": []any{map[string]any{
			"type": "http", "url": fmt.Sprintf("%s/hooks/%s", strings.TrimRight(urlBase, "/"), ev),
			"headers":        acceso.ConAutorizacion(map[string]string{CabeceraSesion: sesionID}),
			"allowedEnvVars": []string{acceso.EnvToken}, "timeout": 5,
		}}}}
	}
	cmd := fmt.Sprintf("%s hook session-start --url %s --session %s", shellq.Ruta(binario), shellq.Ruta(urlBase), sesionID)
	hooks := map[string]any{
		"SessionStart": []any{map[string]any{"hooks": []any{map[string]any{"type": "command", "command": cmd, "timeout": 10}}}},
		// El permiso lo decide la persona desde la interfaz: un hook de comando que
		// espera su respuesta (un hook http no sabe imprimir el JSON de Claude ni
		// esperar más que su plazo). Sin interfaz abierta o sin respuesta no decide
		// nada y Claude pregunta en la terminal.
		"PermissionRequest": []any{map[string]any{"hooks": []any{map[string]any{
			"type":    "command",
			"command": fmt.Sprintf("%s hook permission --url %s --session %s", shellq.Ruta(binario), shellq.Ruta(urlBase), sesionID),
			"timeout": PlazoHookPermiso,
		}}}},
	}
	for _, ev := range []string{"UserPromptSubmit", "PreToolUse", "Notification", "Stop", "SessionEnd", "PostCompact"} {
		hooks[ev] = hookHTTP(ev)
	}
	// Una pregunta con opciones (AskUserQuestion) se contesta desde la interfaz: Claude
	// Code solo la da por respondida desde un hook PreToolUse con «answers».
	hooks["PreToolUse"] = append(hooks["PreToolUse"].([]any), map[string]any{"matcher": permisos.HerramientaPregunta, "hooks": []any{map[string]any{
		"type":    "command",
		"command": fmt.Sprintf("%s hook permission --url %s --session %s", shellq.Ruta(binario), shellq.Ruta(urlBase), sesionID),
		"timeout": PlazoHookPermiso,
	}}})
	// Las herramientas de amnesia se permiten sin preguntar. card_*, mem_* e
	// hilo_* (servidor «amnesia») escriben en la propia tarjeta o en la memoria
	// del workspace: no tocan código ni sistema. env_* (servidor «amnesia-env»)
	// manejan solo el entorno de la propia tarjeta, con lo que declara su
	// manifiesto: levantar, pedir a la app, leer logs, apagar sin intervención es
	// justo para lo que existen. env_sql es de solo lectura a nivel de base.
	permisosCfg := map[string]any{"allow": []string{"mcp__amnesia", "mcp__amnesia-env"}}
	if len(dirsExtra) > 0 {
		permisosCfg["additionalDirectories"] = dirsExtra
	}
	cfg := map[string]any{"hooks": hooks, "permissions": permisosCfg}
	if memoria != "" {
		cfg["autoMemoryDirectory"] = memoria
	}
	return json.MarshalIndent(cfg, "", "  ")
}

// VariableContexto es la variable con la carpeta de contexto del workspace que
// reciben sus terminales.
const VariableContexto = "AMNESIA_CONTEXT"

// EnvContexto es lo que una terminal recibe de la carpeta de contexto: su ruta
// y la orden a claude de cargar el CLAUDE.md de los directorios de --add-dir
// (sin ella, de esa carpeta solo llegan agentes, comandos y skills).
func EnvContexto(carpeta string) map[string]string {
	if carpeta == "" {
		return nil
	}
	return map[string]string{VariableContexto: carpeta, "CLAUDE_CODE_ADDITIONAL_DIRECTORIES_CLAUDE_MD": "1"}
}

// PromptContexto le dice a claude qué es la carpeta de contexto y desde dónde
// resolver las rutas relativas de sus instrucciones: escritas para abrir claude
// en ella, en una tarjeta el directorio actual es el worktree.
func PromptContexto(carpeta string) string {
	return "Carpeta de contexto del workspace: " + carpeta + ". Sus instrucciones (CLAUDE.md), agentes, comandos y documentos son de este workspace. " +
		"Cualquier ruta relativa que aparezca en ellos se resuelve desde esa carpeta, no desde el directorio de trabajo actual."
}

// NombreCanal es el servidor MCP de canal que amnesia le registra a Claude cuando
// la entrega inmediata está activa (canal.channels). Es el de internal/transport/mcpcanal.
const NombreCanal = "amnesia-canal"

// FlagCanales es la bandera con que Claude Code carga un canal. Durante la vista
// previa de channels, --channels solo admite plugins de la lista aprobada por
// Anthropic (o de la organización): un servidor propio como el de amnesia solo se
// registra con la bandera de desarrollo, que pide una confirmación al abrir la
// sesión. Cuando exista una vía aprobada para servidores propios, se cambia aquí.
const FlagCanales = "--dangerously-load-development-channels"

// ConfigCanal es la entrada del servidor de canal para el --mcp-config de una
// sesión: Claude lo lanza por stdio con el binario de amnesia.
func ConfigCanal(binario, urlDaemon, sesionID string) map[string]any {
	return map[string]any{
		"type":    "stdio",
		"command": binario,
		"args":    []string{"hook", "channel", "--url", strings.TrimRight(urlDaemon, "/"), "--session", sesionID},
	}
}

// ComandoClaude construye la línea de comando para lanzar o retomar una sesión.
// contexto, si no está vacío, es la carpeta de contexto del workspace: se añade
// con --add-dir (que es variádico: va siempre seguido de otra opción) y con una
// línea en el system prompt. canales activa la entrega inmediata de avisos: se
// carga el servidor NombreCanal como canal (la bandera también es variádica y va
// seguida de --session-id o --resume).
func ComandoClaude(sesionID, settings, mcpConfig, modelo string, retomar bool, contexto string, canales bool) []string {
	args := []string{"claude", "--settings", settings}
	if mcpConfig != "" {
		args = append(args, "--mcp-config", mcpConfig)
	}
	if contexto != "" {
		args = append(args, "--add-dir", contexto, "--append-system-prompt", PromptContexto(contexto))
	}
	if canales {
		args = append(args, FlagCanales, "server:"+NombreCanal)
	}
	if retomar {
		args = append(args, "--resume", sesionID)
	} else {
		args = append(args, "--session-id", sesionID)
	}
	if modelo != "" {
		args = append(args, "--model", modelo)
	}
	return args
}
