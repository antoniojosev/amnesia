package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/antoniojosev/amnesia/internal/agente"
	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/permisos"
	"github.com/antoniojosev/amnesia/internal/puente"
)

// plazoPermiso es lo máximo que el hook espera al daemon: más que lo que puede
// esperar una decisión (config.MaxEsperaPermiso) y menos que el plazo con que
// Claude Code corta el hook (agente.PlazoHookPermiso).
const plazoPermiso = (agente.PlazoHookPermiso - 30) * time.Second

// permisoDeAgente es el hook PermissionRequest de Claude Code (en las sesiones
// que lanza amnesia, con --session, y en el plugin del puente, que se identifica
// por su terminal): le pasa el pedido al daemon, que espera la decisión de la
// persona desde la interfaz, e imprime lo que Claude entiende: allow, deny o,
// si nadie decidió, «{}» (Claude hace su pregunta de siempre en la terminal).
//
// Nunca aprueba nada por su cuenta: fuera de una terminal de amnesia, si el
// daemon no responde, si falla o si venció la espera, imprime «{}». En el plugin
// del puente calla dentro de una sesión que lanzó amnesia: esa trae su propio hook
// y preguntar dos veces no tendría sentido.
func permisoDeAgente(ctx context.Context, entrada io.Reader, salida io.Writer, env func(string) string, u, sesion string) {
	vacio := func() { fmt.Fprintln(salida, "{}") }
	var in struct {
		SessionID     string          `json:"session_id"`
		HookEventName string          `json:"hook_event_name"`
		Cwd           string          `json:"cwd"`
		ToolName      string          `json:"tool_name"`
		ToolInput     json.RawMessage `json:"tool_input"`
	}
	_ = json.NewDecoder(io.LimitReader(entrada, 16<<20)).Decode(&in)
	if u == "" {
		u = env("AMNESIA_URL")
	}
	terminal := env("AMNESIA_TERMINAL")
	if u == "" || in.ToolName == "" || (sesion == "" && (terminal == "" || puente.Gestionada(env))) {
		vacio()
		return
	}
	// Una pregunta con opciones solo se contesta desde PreToolUse (es lo que Claude Code
	// entiende); en PermissionRequest se deja pasar para no preguntar dos veces. Y el
	// PreToolUse de este hook solo atiende preguntas: el resto es del hook http del sensor.
	pregunta := permisos.EsPregunta(in.ToolName)
	if pregunta != (in.HookEventName == "PreToolUse") {
		vacio()
		return
	}
	if in.Cwd == "" {
		in.Cwd, _ = os.Getwd()
	}
	cuerpo, _ := json.Marshal(app.PeticionPermiso{
		Sesion: sesion, Terminal: terminal, SesionAgente: in.SessionID, Cwd: in.Cwd,
		Agente: "claude", Herramienta: in.ToolName, Entrada: in.ToolInput,
	})
	ctx, cancel := context.WithTimeout(ctx, plazoPermiso)
	defer cancel()
	var res app.ResultadoPermiso
	if err := pedir(ctx, http.MethodPost, strings.TrimRight(u, "/")+"/hooks/permiso", cuerpo, &res, ""); err != nil {
		vacio()
		return
	}
	if pregunta {
		if res.Decision != app.RespuestaAllow || len(res.Respuestas) == 0 {
			vacio() // sin respuesta (o rechazada): Claude pregunta en la terminal
			return
		}
		b, _ := json.Marshal(agente.SalidaPregunta(in.ToolInput, res.Respuestas))
		fmt.Fprintln(salida, string(b))
		return
	}
	b, _ := json.Marshal(agente.SalidaPermiso(res.Decision, res.Mensaje))
	fmt.Fprintln(salida, string(b))
}
