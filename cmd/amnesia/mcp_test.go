package main

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/antoniojosev/amnesia/internal/agente"
	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/config"
	"github.com/antoniojosev/amnesia/internal/daemon"
	"github.com/antoniojosev/amnesia/internal/hub"
	"github.com/antoniojosev/amnesia/internal/pty"
	"github.com/antoniojosev/amnesia/internal/workspace"
)

func TestConfigMCPSesionLlevaLosDosServidores(t *testing.T) {
	cfg := configMCPSesion("http://127.0.0.1:9810", "abc")
	srv := cfg["mcpServers"].(map[string]any)
	if len(srv) != 2 {
		t.Fatalf("servidores: %v", srv)
	}
	for nombre, url := range map[string]string{"amnesia": "http://127.0.0.1:9810/mcp", "amnesia-env": "http://127.0.0.1:9810/mcp-env"} {
		s, ok := srv[nombre].(map[string]any)
		if !ok || s["url"] != url || s["type"] != "http" {
			t.Errorf("%s: %v", nombre, srv[nombre])
			continue
		}
		if h := s["headers"].(map[string]string); h[agente.CabeceraSesion] != "abc" {
			t.Errorf("%s: la cabecera de sesión: %v", nombre, h)
		}
	}
}

func TestDistribuirWorkspaceSoloConDirectorioPropio(t *testing.T) {
	var logs bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	dist := distribuirWorkspace(log, "http://127.0.0.1:9810")

	// Sin claude_config_dir propio no se escribe nada (ese directorio es del usuario).
	home := t.TempDir()
	t.Setenv("HOME", home)
	dist(workspace.Workspace{Nombre: "sin-dir"})
	if ents, _ := os.ReadDir(home); len(ents) != 0 {
		t.Fatalf("se escribió en el HOME: %v", ents)
	}

	dir := filepath.Join(t.TempDir(), "claude")
	dist(workspace.Workspace{Nombre: "nimbo", Identidad: workspace.Identidad{ClaudeConfigDir: dir}})
	for _, f := range []string{"agents/probador.md", "agents/mecanico.md", ".claude.json"} {
		if _, err := os.Stat(filepath.Join(dir, f)); err != nil {
			t.Errorf("falta %s: %v", f, err)
		}
	}
	if !strings.Contains(logs.String(), "distribuidos MCP y agentes") {
		t.Errorf("la primera distribución se registra: %s", logs.String())
	}
	logs.Reset()
	dist(workspace.Workspace{Nombre: "nimbo", Identidad: workspace.Identidad{ClaudeConfigDir: dir}})
	if strings.Contains(logs.String(), "distribuidos") {
		t.Errorf("la segunda vez no hay nada que distribuir: %s", logs.String())
	}

	// Un directorio imposible se registra y no entra en pánico.
	logs.Reset()
	dist(workspace.Workspace{Nombre: "mal", Identidad: workspace.Identidad{ClaudeConfigDir: "relativo"}})
	if !strings.Contains(logs.String(), "no es una ruta absoluta") {
		t.Errorf("el error se registra: %s", logs.String())
	}
}

// El MCP del entorno (/mcp-env) cuelga del mux que el daemon sirve detrás de
// proteger: un Host ajeno no lo alcanza (DNS rebinding) y un navegador que
// escribe desde otro origen tampoco; el cliente MCP (sin Origin) sí llega.
func TestMCPEntornoDetrasDeProteger(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	h, err := hub.Abrir(ctx, hub.NewMemStore())
	if err != nil {
		t.Fatal(err)
	}
	svc := app.NuevoServicio(h)
	tr := &app.Trabajo{Svc: svc, Sesiones: agente.NuevoRegistro(), URLDaemon: "http://127.0.0.1:9810"}
	tr.Terminales = pty.NuevoGestor(tr.AlCerrarTerminal)
	tr.UsarWorkspaces(nil)
	defer tr.Terminales.TerminarTodas(0)
	rc := &agente.Receptor{Registro: tr.Sesiones, Contextos: app.Contextos{Svc: svc}, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}

	cfg := config.PorDefecto()
	cfg.Escuchar = "127.0.0.1:0"
	listo := make(chan string, 1)
	hecho := make(chan error, 1)
	go func() {
		hecho <- daemon.Ejecutar(ctx, cfg, config.Rutas(t.TempDir()), daemon.Opciones{
			Registradores: []daemon.Registrador{func(mux *http.ServeMux) {
				registrarRutas(mux, depsRutas{Svc: svc, Hub: h, Persona: "olga", Host: "h", Trabajo: tr, Receptor: rc, Sesiones: tr.Sesiones,
					Tableros: func() []string { return nil }, Dist: fstest.MapFS{"dist/index.html": {Data: []byte("ui")}}})
			}},
			Listo: func(a string) { listo <- a },
		})
	}()
	defer func() { cancel(); <-hecho }()
	var addr string
	select {
	case addr = <-listo:
	case err := <-hecho:
		t.Fatal(err)
	}
	const inicializar = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"t","version":"0"}}}`
	pedir := func(host, origen string) int {
		req, _ := http.NewRequest("POST", "http://"+addr+"/mcp-env", strings.NewReader(inicializar))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		if host != "" {
			req.Host = host
		}
		if origen != "" {
			req.Header.Set("Origin", origen)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	if got := pedir("evil.example.com", ""); got != http.StatusMisdirectedRequest {
		t.Errorf("un Host ajeno debe ser rechazado por proteger, fue %d", got)
	}
	if got := pedir("", "http://evil.example.com"); got != http.StatusForbidden {
		t.Errorf("un Origin ajeno debe ser rechazado, fue %d", got)
	}
	if got := pedir("", "http://localhost:5173"); got != http.StatusForbidden {
		t.Errorf("otra app local no es un origen propio, fue %d", got)
	}
	if got := pedir("", ""); got != http.StatusOK {
		t.Errorf("un cliente MCP (sin Origin) llega al servidor, fue %d", got)
	}
}
