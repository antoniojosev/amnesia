package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/antoniojosev/amnesia/internal/agente"
	"github.com/antoniojosev/amnesia/internal/sensor"
)

// topePregunta es lo máximo que el hook de arranque espera la respuesta de la
// terminal: un agente no debe notar que amnesia tarda.
const topePregunta = 300 * time.Millisecond

// abrirTTY abre la terminal de control del proceso.
func abrirTTY() (*os.File, error) { return os.OpenFile("/dev/tty", os.O_RDWR, 0) }

// contextoPorPregunta es el hook SessionStart del plugin del puente cuando el
// agente no trae AMNESIA_URL (corre en un ssh, un contenedor… donde no llegan las
// variables de la terminal): en vez de pedirle el contexto al daemon por HTTP, le
// pregunta a la propia terminal (OSC 7600 por /dev/tty, con DA1 detrás para no
// esperar a una terminal que no lo entiende). Imprime lo que Claude Code entiende
// (additionalContext) o «{}» si nadie contestó. Nunca falla ni escribe algo que no
// sea JSON, y no tarda más que tope.
func contextoPorPregunta(salida io.Writer, abrir func() (*os.File, error), tope time.Duration) {
	vacio := func() { fmt.Fprintln(salida, "{}") }
	tty, err := abrir()
	if err != nil {
		vacio()
		return
	}
	defer tty.Close()
	ctx, ok := sensor.Preguntar(tty, tope)
	if !ok || ctx.Texto == "" {
		vacio()
		return
	}
	texto := ctx.Texto
	if ctx.MCP != "" {
		texto += "\n- El MCP de la interfaz de amnesia está en " + ctx.MCP + "."
	}
	b, _ := json.Marshal(agente.SalidaHook{HookSpecificOutput: &agente.Especifica{
		HookEventName: "SessionStart", AdditionalContext: texto,
	}})
	fmt.Fprintln(salida, string(b))
}
