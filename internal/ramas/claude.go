package ramas

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/antoniojosev/amnesia/internal/binario"
)

//go:embed prompt.md
var prompt string

//go:embed schema.json
var esquema string

// Claude ejecuta `claude -p --model haiku` sin herramientas, sin guardar sesión y con esquema JSON.
type Claude struct {
	Binario string        // "claude" por defecto
	Modelo  string        // "haiku" por defecto
	Timeout time.Duration // 20 s por defecto
}

func (c Claude) Clasificar(ctx context.Context, e Entrada) (string, string, error) {
	bin, modelo, plazo := c.Binario, c.Modelo, c.Timeout
	if bin == "" {
		bin = "claude"
	}
	if modelo == "" {
		modelo = "haiku"
	}
	if plazo == 0 {
		plazo = 20 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, plazo)
	defer cancel()
	cmd := exec.CommandContext(ctx, binario.Buscar(bin, e.Env), "-p", "--model", modelo, "--tools", "", "--no-session-persistence",
		"--output-format", "json", "--json-schema", esquema)
	cmd.Dir = os.TempDir() // fuera del repo: no carga su CLAUDE.md
	cmd.Env = e.Env
	cmd.Stdin = strings.NewReader(componer(e))
	cmd.WaitDelay = 2 * time.Second
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	if err := cmd.Run(); err != nil {
		return "", "", fmt.Errorf("claude -p: %w: %s", err, strings.TrimSpace(errOut.String()))
	}
	var r struct {
		IsError          bool            `json:"is_error"`
		Result           string          `json:"result"`
		StructuredOutput json.RawMessage `json:"structured_output"`
	}
	if err := json.Unmarshal(out.Bytes(), &r); err != nil {
		return "", "", fmt.Errorf("salida de claude no es JSON: %w", err)
	}
	if r.IsError {
		return "", "", errors.New("claude devolvió error")
	}
	raw := r.StructuredOutput
	if len(raw) == 0 || string(raw) == "null" {
		raw = json.RawMessage(r.Result)
	}
	var res struct {
		Tipo string `json:"tipo"`
		Slug string `json:"slug"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return "", "", fmt.Errorf("la respuesta no cumple el esquema: %w", err)
	}
	return res.Tipo, res.Slug, nil
}

func componer(e Entrada) string {
	var b strings.Builder
	b.WriteString(prompt)
	b.WriteString("\n\n<titulo>\n" + e.Titulo + "\n</titulo>\n")
	if e.Spec != "" {
		b.WriteString("\n<spec>\n" + e.Spec + "\n</spec>\n")
	}
	return b.String()
}
