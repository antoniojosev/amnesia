// Package puente conecta con amnesia a los agentes que la persona abre a mano en
// una terminal de amnesia (claude, opencode…), sin tocar su configuración.
//
// Cada terminal que abre el daemon lleva variables de entorno que el agente lee
// al arrancar; como son del entorno, pasan a cualquier shell o carpeta que se
// abra desde ahí. Con ellas el agente carga lo de amnesia solo en esa sesión:
//
//   - Claude Code (≥ 2.1.280): CLAUDE_CODE_PLUGIN_DIRS apunta al plugin de
//     amnesia, con el MCP de la interfaz, un hook SessionStart que da el
//     contexto de la terminal (y, sin AMNESIA_URL —un ssh, un contenedor—, se
//     lo pregunta a la propia terminal), un hook UserPromptSubmit que, con cada mensaje,
//     agrega lo que cambió desde el anterior (los avisos del canal) y un hook
//     PermissionRequest que deja decidir los permisos desde la interfaz.
//   - OpenCode: OPENCODE_CONFIG_CONTENT suma a la configuración de la persona
//     el MCP de la interfaz y un plugin que agrega el mismo contexto y los
//     mismos avisos, y responde a sus permisos con lo que la persona decide en
//     la interfaz.
//
// El MCP de la interfaz se pide al daemon de la terminal (/mcp-admin): el
// orquestador lo sirve y cada peer lo reenvía al orquestador.
package puente

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/antoniojosev/amnesia/internal/acceso"
	"github.com/antoniojosev/amnesia/internal/entornovar"
	"github.com/antoniojosev/amnesia/internal/permisos"
	"os"
	"path/filepath"
	"strings"

	"github.com/antoniojosev/amnesia/internal/agente"
	"github.com/antoniojosev/amnesia/internal/shellq"
)

// Variables de entorno de las terminales.
const (
	EnvPluginsClaude = "CLAUDE_CODE_PLUGIN_DIRS"
	EnvOpenCode      = "OPENCODE_CONFIG_CONTENT"
	// EnvGestionada la lleva solo el proceso del agente que lanza amnesia (Trabajar,
	// sesiones): esa sesión ya trae su propio contexto y el hook del plugin calla.
	EnvGestionada = "AMNESIA_MANAGED"
	// envGestionadaAntigua es el nombre en español de EnvGestionada: se lee una
	// versión más como respaldo.
	envGestionadaAntigua = "AMNESIA_GESTIONADA"
)

// Gestionada dice si el proceso corre dentro de la sesión que lanzó amnesia
// (EnvGestionada o su nombre antiguo).
func Gestionada(env func(string) string) bool {
	return entornovar.LeerCon(env, EnvGestionada, envGestionadaAntigua) != ""
}

// RutaMCP es donde cada daemon atiende el MCP de la interfaz.
const RutaMCP = "/mcp-admin"

// Puente escribe los archivos del puente y da las variables de cada terminal.
type Puente struct {
	Dir     string // <home de amnesia>/agentes
	Binario string // ruta absoluta de amnesia, para el hook de Claude
}

// DirClaude es la carpeta del plugin de Claude.
func (p Puente) DirClaude() string { return filepath.Join(p.Dir, "claude") }

// PluginOpenCode es el archivo del plugin de OpenCode.
func (p Puente) PluginOpenCode() string { return filepath.Join(p.Dir, "opencode", "amnesia.js") }

// Instalar escribe el plugin de Claude y el de OpenCode. Solo reescribe lo que
// cambió: un agente abierto no ve archivos a medio escribir.
func (p Puente) Instalar() error {
	if p.Dir == "" || p.Binario == "" {
		return errors.New("puente: falta la carpeta o el binario")
	}
	manifiesto, _ := json.MarshalIndent(map[string]string{
		"name":        "amnesia",
		"version":     "1",
		"description": "amnesia en esta terminal: herramientas de la interfaz y contexto de dónde estás",
	}, "", "  ")
	mcp, _ := json.MarshalIndent(map[string]any{"mcpServers": map[string]any{
		"amnesia": map[string]any{
			"type":    "http",
			"url":     "${AMNESIA_URL}" + RutaMCP,
			"headers": acceso.ConAutorizacion(map[string]string{"X-Amnesia-Sesion": "${AMNESIA_TERMINAL}"}),
		},
	}}, "", "  ")
	hooks, _ := json.MarshalIndent(map[string]any{"hooks": map[string]any{
		"SessionStart": []any{map[string]any{"hooks": []any{map[string]any{
			"type":    "command",
			"command": shellq.Ruta(p.Binario) + " hook terminal",
			"timeout": 10,
		}}}},
		// Con cada mensaje: los avisos pendientes del canal, como additionalContext.
		"UserPromptSubmit": []any{map[string]any{"hooks": []any{map[string]any{
			"type":    "command",
			"command": shellq.Ruta(p.Binario) + " hook notices",
			"timeout": 5,
		}}}},
		// Cuando el agente va a preguntar un permiso: lo decide la persona desde la
		// interfaz si la tiene abierta; si no, o si no decide, Claude pregunta en la
		// terminal. El plazo cubre lo máximo que espera el hook (agente.PlazoHookPermiso).
		"PermissionRequest": []any{map[string]any{"hooks": []any{map[string]any{
			"type":    "command",
			"command": shellq.Ruta(p.Binario) + " hook permission",
			"timeout": agente.PlazoHookPermiso,
		}}}},
		// Una pregunta con opciones (AskUserQuestion) se contesta desde la interfaz por
		// este hook; el de PermissionRequest la deja pasar para no preguntar dos veces.
		"PreToolUse": []any{map[string]any{"matcher": permisos.HerramientaPregunta, "hooks": []any{map[string]any{
			"type":    "command",
			"command": shellq.Ruta(p.Binario) + " hook permission",
			"timeout": agente.PlazoHookPermiso,
		}}}},
	}}, "", "  ")
	archivos := map[string][]byte{
		filepath.Join(p.DirClaude(), ".claude-plugin", "plugin.json"): manifiesto,
		filepath.Join(p.DirClaude(), ".mcp.json"):                     mcp,
		filepath.Join(p.DirClaude(), "hooks", "hooks.json"):           hooks,
		p.PluginOpenCode(): []byte(pluginOpenCode),
	}
	for ruta, b := range archivos {
		if err := escribirSiCambia(ruta, b); err != nil {
			return err
		}
	}
	return nil
}

// Entorno son las variables del puente para una terminal del daemon urlDaemon.
func (p Puente) Entorno(urlDaemon string) map[string]string {
	cfg, _ := json.Marshal(map[string]any{
		"plugin": []string{urlArchivo(p.PluginOpenCode())},
		"mcp": map[string]any{"amnesia": map[string]any{
			"type":    "remote",
			"url":     urlDaemon + RutaMCP,
			"headers": map[string]string{"X-Amnesia-Sesion": "{env:AMNESIA_TERMINAL}", "Authorization": acceso.CabeceraBearerOpenCode},
			"oauth":   false,
		}},
	})
	return map[string]string{
		EnvPluginsClaude: p.DirClaude(),
		EnvOpenCode:      string(cfg),
	}
}

// ConInstrucciones suma archivos de instrucciones a la configuración de OpenCode
// que lleva OPENCODE_CONFIG_CONTENT (vacía = una nueva) y devuelve la
// configuración resultante. OpenCode los lee como instrucciones de la sesión,
// además de las de la persona: así arranca con la hoja de un relevo sin tocar su
// configuración. Una configuración que no es JSON es un error.
func ConInstrucciones(cfg string, rutas ...string) (string, error) {
	m := map[string]any{}
	if strings.TrimSpace(cfg) != "" {
		if err := json.Unmarshal([]byte(cfg), &m); err != nil {
			return "", fmt.Errorf("puente: la configuración de OpenCode no es JSON: %w", err)
		}
	}
	previas, _ := m["instructions"].([]any)
	for _, r := range rutas {
		previas = append(previas, r)
	}
	m["instructions"] = previas
	b, err := json.Marshal(m)
	return string(b), err
}

// urlArchivo es la URL file:// de una ruta de archivo: file:///ruta en Linux y
// macOS, file:///C:/ruta en Windows (barras normales y una barra de más antes de la
// letra de unidad).
func urlArchivo(ruta string) string {
	if shellq.Windows {
		r := strings.ReplaceAll(ruta, `\`, "/")
		if !strings.HasPrefix(r, "/") {
			r = "/" + r
		}
		return "file://" + r
	}
	return "file://" + ruta
}

func escribirSiCambia(ruta string, b []byte) error {
	if previo, err := os.ReadFile(ruta); err == nil && bytes.Equal(previo, b) {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(ruta), 0o755); err != nil {
		return err
	}
	tmp := ruta + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, ruta); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("puente: %w", err)
	}
	return nil
}

// pluginOpenCode pide al daemon el contexto de la terminal (una vez por sesión)
// y los avisos pendientes (cada vez que el modelo va a responder) y los pega al
// último mensaje de sistema: algunos modelos (Ollama, Mistral) rechazan varios
// mensajes de sistema. OpenCode no carga un plugin que exporte algo que no sea
// una función.
//
// «experimental.chat.system.transform» corre en cada llamada al modelo (también
// en cada paso de una respuesta con herramientas: un aviso alta llega en el
// siguiente paso, no en el siguiente mensaje de la persona) y también en las
// llamadas auxiliares de OpenCode: el título de la sesión, la compactación y la
// generación de agentes, que el agente no ve. Por eso los avisos se piden sin
// consumirlos («ver») y solo se confirman cuando «chat.params» dice que la
// llamada fue de un agente de verdad (no title, summary ni compaction); sin
// sesión (generación de agentes) ni se piden. Si la confirmación nunca llegara,
// se da por entregado a los 20 s: mejor eso que repetirlo sin fin.
//
// Permisos: el evento «permission.asked» (OpenCode 1.19.3: {id, sessionID,
// permission, patterns, metadata}) se le pasa al daemon, que espera la decisión
// de la persona desde la interfaz; si llega allow o deny se responde por el
// cliente de OpenCode («once» o «reject»). Sin decisión (interfaz cerrada, plazo
// vencido, daemon caído) no se hace nada y OpenCode sigue con su propia pregunta.
// Si la persona contesta antes en OpenCode («permission.replied»), el pedido al
// daemon se cancela. «Siempre» no se le pide a OpenCode: la regla vive en el
// daemon (por herramienta y solo en la sesión), así que cada vez se responde «once».
//
// Archivos: antes de que una herramienta de escritura (edit, write, patch…) corra,
// el plugin avisa al daemon de qué archivo va a tocar («tool.execute.before»), sin
// esperar su respuesta ni fallar si no llega: la madre de una tarjeta ve así qué
// archivos toca cada hija. Es informativo y no frena al agente.
const pluginOpenCode = `// Plugin de amnesia para OpenCode. Lo carga OPENCODE_CONFIG_CONTENT en las
// terminales de amnesia; fuera de ellas no hace nada.
export const Amnesia = async ({ directory, client }) => {
  const url = process.env.AMNESIA_URL
  const terminal = process.env.AMNESIA_TERMINAL ?? ""
  // El daemon exige su token (AMNESIA_TOKEN, en el entorno de sus terminales).
  const cabeceras = { "Content-Type": "application/json", ...(process.env.AMNESIA_TOKEN ? { Authorization: "Bearer " + process.env.AMNESIA_TOKEN } : {}) }
  const vistos = new Map()
  const porConfirmar = new Map()
  const internos = new Set(["title", "summary", "compaction"])
  const contexto = async (sesion) => {
    if (!url || (process.env.AMNESIA_MANAGED || process.env.AMNESIA_GESTIONADA)) return ""
    if (vistos.has(sesion)) return vistos.get(sesion)
    let texto = ""
    try {
      const r = await fetch(url + "/hooks/terminal/contexto", {
        method: "POST",
        headers: cabeceras,
        body: JSON.stringify({ terminal, cwd: directory, agente: "opencode" }),
        signal: AbortSignal.timeout(3000),
      })
      const j = await r.json()
      texto = j?.hookSpecificOutput?.additionalContext ?? ""
    } catch {}
    vistos.set(sesion, texto)
    return texto
  }
  const confirmar = async (sesion, marcas) => {
    if (porConfirmar.get(sesion) !== marcas) return
    porConfirmar.delete(sesion)
    clearTimeout(marcas.plazo)
    try {
      await fetch(url + "/api/sesiones/" + encodeURIComponent(terminal) + "/avisos/entregados", {
        method: "POST",
        headers: cabeceras,
        body: JSON.stringify({ ids: marcas.ids ?? [], resumidos: marcas.resumidos ?? [] }),
        signal: AbortSignal.timeout(3000),
      })
    } catch {}
  }
  const avisos = async (sesion) => {
    if (!url || (process.env.AMNESIA_MANAGED || process.env.AMNESIA_GESTIONADA) || !terminal) return ""
    try {
      const r = await fetch(url + "/hooks/terminal/avisos", {
        method: "POST",
        headers: cabeceras,
        body: JSON.stringify({ terminal, cwd: directory, agente: "opencode", ver: true }),
        signal: AbortSignal.timeout(3000),
      })
      const j = await r.json()
      const texto = j?.hookSpecificOutput?.additionalContext ?? ""
      const marcas = j?.amnesia
      if (texto && marcas) {
        clearTimeout(porConfirmar.get(sesion)?.plazo)
        marcas.plazo = setTimeout(() => confirmar(sesion, marcas), 20000)
        marcas.plazo.unref?.()
        porConfirmar.set(sesion, marcas)
      }
      return texto
    } catch {
      return ""
    }
  }
  const escritura = new Set(["edit", "write", "multiedit", "patch", "apply_patch"])
  const rutasDe = (args) => {
    const a = args ?? {}
    const una = a.filePath ?? a.file_path ?? a.path
    if (typeof una === "string" && una) return [una]
    const parche = typeof a.patchText === "string" ? a.patchText : typeof a.patch === "string" ? a.patch : ""
    return [...parche.matchAll(/^\*\*\* (?:Add|Update|Delete) File: (.+)$/gm)].map((m) => m[1].trim()).filter(Boolean)
  }
  const tocar = async (ruta) => {
    try {
      await fetch(url + "/hooks/terminal/archivo", {
        method: "POST",
        headers: cabeceras,
        body: JSON.stringify({ terminal, cwd: directory, agente: "opencode", ruta }),
        signal: AbortSignal.timeout(1500),
      })
    } catch {}
  }
  const pendientes = new Map()
  const responder = async (p, respuesta) => {
    try {
      if (typeof client?.permission?.reply === "function") {
        await client.permission.reply({ requestID: p.id, reply: respuesta, directory })
      } else if (typeof client?.postSessionIdPermissionsPermissionId === "function") {
        await client.postSessionIdPermissionsPermissionId({ path: { id: p.sessionID, permissionID: p.id }, body: { response: respuesta } })
      }
    } catch {}
  }
  const decidir = async (p) => {
    const meta = p.metadata ?? {}
    const patrones = Array.isArray(p.patterns) ? p.patterns : []
    // Entero: el daemon compara los destructivos sobre todo el texto y recorta solo lo que muestra.
    const detalle = String(meta.diff ?? meta.command ?? meta.filepath ?? patrones.join("\n"))
    const ctl = new AbortController()
    pendientes.set(p.id, ctl)
    const plazo = setTimeout(() => ctl.abort(), 650000)
    plazo.unref?.()
    try {
      const r = await fetch(url + "/hooks/permiso", {
        method: "POST",
        headers: cabeceras,
        body: JSON.stringify({ terminal, sesion_agente: p.sessionID, cwd: directory, agente: "opencode", herramienta: String(p.permission ?? ""), detalle }),
        signal: ctl.signal,
      })
      const j = await r.json()
      if (j?.decision === "allow") await responder(p, "once")
      else if (j?.decision === "deny") await responder(p, "reject")
    } catch {
    } finally {
      clearTimeout(plazo)
      pendientes.delete(p.id)
    }
  }
  return {
    event: async ({ event }) => {
      if (!url || (process.env.AMNESIA_MANAGED || process.env.AMNESIA_GESTIONADA) || !terminal) return
      if (event?.type === "permission.asked") {
        const p = event.properties
        if (p?.id && !pendientes.has(p.id)) void decidir(p)
      } else if (event?.type === "permission.replied") {
        pendientes.get(event.properties?.requestID)?.abort()
      }
    },
    "experimental.chat.system.transform": async (input, output) => {
      if (!input?.sessionID) return
      const partes = [await contexto(input.sessionID), await avisos(input.sessionID)].filter(Boolean)
      if (partes.length === 0) return
      const texto = partes.join("\n\n")
      const n = output.system.length
      if (n > 0) output.system[n - 1] += "\n\n" + texto
      else output.system.push(texto)
    },
    "tool.execute.before": async (input, output) => {
      if (!url || !terminal || !escritura.has(String(input?.tool ?? "").toLowerCase())) return
      for (const ruta of rutasDe(output?.args).slice(0, 20)) void tocar(ruta)
    },
    "chat.params": async (input) => {
      if (!input?.sessionID || internos.has(input.agent)) return
      const marcas = porConfirmar.get(input.sessionID)
      if (marcas) await confirmar(input.sessionID, marcas)
    },
  }
}
`
