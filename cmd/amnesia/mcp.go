package main

import (
	"log/slog"

	"github.com/antoniojosev/amnesia/internal/distribucion"
	"github.com/antoniojosev/amnesia/internal/transport/mcpcard"
	"github.com/antoniojosev/amnesia/internal/transport/mcpenv"
	"github.com/antoniojosev/amnesia/internal/workspace"
)

// configMCPSesion es el --mcp-config de una sesión: el servidor de la tarjeta y
// la memoria (amnesia) y el del entorno (amnesia-env), los dos con el id de la
// sesión en su cabecera.
func configMCPSesion(urlDaemon, sesionID string) map[string]any {
	servidores := map[string]any{}
	for _, c := range []map[string]any{
		mcpcard.ConfigSesion(urlDaemon, sesionID),
		mcpenv.ConfigSesion(urlDaemon, sesionID),
	} {
		for nombre, cfg := range c["mcpServers"].(map[string]any) {
			servidores[nombre] = cfg
		}
	}
	return map[string]any{"mcpServers": servidores}
}

// distribuirWorkspace devuelve lo que Trabajo.Distribuir llama: deja en el
// claude_config_dir del workspace los servidores MCP y los agentes de amnesia.
// Un fallo no impide lanzar la sesión: se registra y ya. Un workspace sin
// claude_config_dir propio no recibe nada (ese directorio es del usuario).
func distribuirWorkspace(log *slog.Logger, urlDaemon string) func(workspace.Workspace) {
	return func(ws workspace.Workspace) {
		dir := ws.Identidad.ClaudeConfigDir
		if dir == "" {
			return
		}
		res, err := distribucion.Asegurar(dir, urlDaemon)
		if err != nil {
			log.Warn("distribuir MCP y agentes al workspace", "workspace", ws.Nombre, "err", err)
		}
		for _, o := range res.Omitidos {
			log.Debug("distribución omitida", "workspace", ws.Nombre, "motivo", o)
		}
		if len(res.Escritos) > 0 || res.MCP {
			log.Info("distribuidos MCP y agentes al workspace", "workspace", ws.Nombre, "agentes", res.Escritos, "mcp", res.MCP)
		}
	}
}
