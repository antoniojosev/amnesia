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

	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/puente"
)

// plazoAvisos es lo máximo que el hook espera al daemon: un agente no debe notar
// que amnesia tarda.
const plazoAvisos = 3 * time.Second

// avisosDeTerminal es el hook UserPromptSubmit del plugin del puente: pide al
// daemon los avisos pendientes del agente abierto a mano en esta terminal y los
// imprime como lo que entiende Claude Code (additionalContext). Nunca falla ni
// escribe algo que no sea JSON: fuera de una terminal de amnesia, en la sesión
// que lanzó amnesia (trae sus avisos por su propio hook) o si el daemon no
// responde, imprime «{}».
func avisosDeTerminal(ctx context.Context, entrada io.Reader, salida io.Writer, env func(string) string) {
	var in struct {
		Cwd string `json:"cwd"`
	}
	_ = json.NewDecoder(io.LimitReader(entrada, 1<<20)).Decode(&in)
	u, terminal := env("AMNESIA_URL"), env("AMNESIA_TERMINAL")
	if u == "" || terminal == "" || puente.Gestionada(env) {
		fmt.Fprintln(salida, "{}")
		return
	}
	if in.Cwd == "" {
		in.Cwd, _ = os.Getwd()
	}
	cuerpo, _ := json.Marshal(app.PeticionAvisosTerminal{Terminal: terminal, Cwd: in.Cwd, Agente: "claude"})
	ctx, cancel := context.WithTimeout(ctx, plazoAvisos)
	defer cancel()
	var raw json.RawMessage
	if err := pedir(ctx, http.MethodPost, strings.TrimRight(u, "/")+"/hooks/terminal/avisos", cuerpo, &raw, ""); err != nil || len(raw) == 0 {
		fmt.Fprintln(salida, "{}")
		return
	}
	fmt.Fprintln(salida, string(raw))
}
