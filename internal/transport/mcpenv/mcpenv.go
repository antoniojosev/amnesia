// Package mcpenv es el servidor MCP con el que el agente maneja el entorno de su
// tarjeta: levantarlo, mirarlo, pedirle cosas, leer sus logs y errores, correr
// sus pruebas, guardar y volver a una copia de sus datos y apagarlo. Se sirve
// por HTTP en /mcp-env del daemon (detrás de proteger, como toda ruta); cada
// sesión lo recibe como el servidor `amnesia-env`, con la cabecera
// X-Amnesia-Sesion que identifica la sesión, de la que salen su workspace y su
// tarjeta. El agente no elige tarjeta ni entorno: solo toca el suyo.
//
// Herramientas (todas actúan sobre el entorno de la tarjeta de la sesión):
//
//	env_up        levanta el entorno según el manifiesto del repo y espera a que esté listo
//	env_status    estado, direcciones, lo lanzado y lo observado
//	env_url       dirección de la app
//	env_logs      logs unificados (filtros, desde una línea, búsqueda de texto)
//	env_request   una petición HTTP a la app, por el proxy del daemon
//	env_compare   la misma petición a la app y a la base (main) y el diff de las respuestas
//	env_sql       una consulta de solo lectura a una base registrada del entorno
//	env_snapshot  guarda una copia de datos (o lista las copias y lo que se puede copiar)
//	env_restore   vuelve a una copia
//	env_errors    resumen de errores sin resolver y enlace al panel
//	env_tests     corre las pruebas del manifiesto y devuelve el resumen
//	env_action    ejecuta una acción declarada en el manifiesto
//	env_down      apaga el entorno (los datos se conservan)
//
// Seguridad: lo que se ejecuta sale siempre del manifiesto del workspace; el
// agente solo elige entre sus acciones y nunca aporta texto a un comando. env_sql
// es de solo lectura a nivel de base de datos, siempre: no hay herramienta que
// active la escritura (eso lo decide una persona). env_request y env_compare solo
// llegan al proxy del daemon, que solo enruta a puertos de loopback de entornos;
// env_compare levanta la base con el manifiesto del repo, sin comandos del agente.
// Lo que el agente pide o recibe no se escribe en logs de amnesia.
package mcpenv

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"

	"github.com/antoniojosev/amnesia/internal/agente"
	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/distribucion"
)

// Ruta es donde se monta el servidor.
const Ruta = distribucion.RutaMCPEntorno

// Nombre es el nombre del servidor tal como lo ve Claude (mcp__amnesia-env__…).
const Nombre = distribucion.ServidorEntorno

// maxTexto acota lo que una herramienta devuelve al agente.
const maxTexto = 40 << 10

type claveSesion struct{}

// Deps son las piezas que usa el servidor. Las que falten dejan sin servicio
// solo las herramientas que las necesitan: responden que no están disponibles
// en este daemon, sin romper las demás.
type Deps struct {
	// Trabajo da las tarjetas, el estado del entorno (EntornoTarjeta), el ciclo de
	// vida (Trabajo.Entornos) y las peticiones a la app. Obligatorio.
	Trabajo *app.Trabajo
	// Logs responde env_logs.
	Logs *app.LogsEntorno
	// Datos responde env_sql.
	Datos *app.DatosEntorno
	// Snapshots responde env_snapshot y env_restore.
	Snapshots *app.SnapshotsEntorno
	// Errores responde env_errors.
	Errores *app.ErroresEntorno
	// Sesiones identifica la sesión que llama. Obligatorio.
	Sesiones *agente.Registro
	Version  string
	Log      *slog.Logger // nil = slog.Default()
}

// Nuevo devuelve el handler HTTP del servidor MCP.
func Nuevo(d Deps) http.Handler {
	s := server.NewMCPServer(Nombre, d.Version, server.WithToolCapabilities(false))
	(&herramientas{d: d}).registrar(s)
	return server.NewStreamableHTTPServer(s,
		server.WithStateLess(true),
		server.WithHTTPContextFunc(func(ctx context.Context, r *http.Request) context.Context {
			return context.WithValue(ctx, claveSesion{}, r.Header.Get(agente.CabeceraSesion))
		}),
	)
}

// ConfigSesion es el JSON para `claude --mcp-config`: el servidor amnesia-env con
// la cabecera de la sesión. Se une al de mcpcard.ConfigSesion al lanzar.
func ConfigSesion(urlDaemon, sesionID string) map[string]any {
	return map[string]any{"mcpServers": map[string]any{Nombre: map[string]any{
		"type":    "http",
		"url":     strings.TrimRight(urlDaemon, "/") + Ruta,
		"headers": map[string]string{agente.CabeceraSesion: sesionID},
	}}}
}

type herramientas struct{ d Deps }

func (h *herramientas) log() *slog.Logger {
	if h.d.Log != nil {
		return h.d.Log
	}
	return slog.Default()
}

// tarjeta resuelve la sesión de la petición a (tablero, tarjeta).
func (h *herramientas) tarjeta(ctx context.Context) (string, string, error) {
	id, _ := ctx.Value(claveSesion{}).(string)
	var s agente.Sesion
	var ok bool
	if h.d.Sesiones != nil && id != "" {
		s, ok = h.d.Sesiones.Obtener(id)
	}
	if !ok {
		return "", "", errors.New("esta sesión no la lanzó amnesia: no hay tarjeta asociada")
	}
	if s.Tarjeta == "" || s.Tablero == "" {
		return "", "", errors.New("esta sesión no tiene tarjeta: las herramientas env_* manejan el entorno de la tarjeta de la sesión")
	}
	return s.Tablero, s.Tarjeta, nil
}

type manejador func(ctx context.Context, tablero, tarjeta string, req mcp.CallToolRequest) (string, error)

// envolver resuelve la tarjeta de la sesión y vuelve texto lo que el manejador
// devuelva. Los errores vuelven al agente como texto para que ajuste, no como
// fallo del protocolo.
func (h *herramientas) envolver(f manejador) server.ToolHandlerFunc {
	return func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		tab, tj, err := h.tarjeta(ctx)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		texto, err := f(ctx, tab, tj, req)
		if err != nil {
			return mcp.NewToolResultError(recortar(mensajeError(err), maxTexto)), nil
		}
		return mcp.NewToolResultText(recortar(texto, maxTexto)), nil
	}
}

// mensajeError es el texto de un error para el agente: el de amnesia, que ya
// está en español y no cita secretos.
func mensajeError(err error) string {
	return err.Error()
}

// recortar corta el texto a n bytes (en un carácter completo) y lo dice.
func recortar(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && (s[n]&0xC0) == 0x80 {
		n--
	}
	return s[:n] + "\n…(recortado: pide menos, con filtros o un límite menor)"
}

// noDisponible es el error de una herramienta cuya pieza este daemon no monta.
func noDisponible(herramienta string) error {
	return fmt.Errorf("%s no está disponible en este daemon", herramienta)
}

func (h *herramientas) registrar(s *server.MCPServer) {
	h.registrarCiclo(s)
	h.registrarObservacion(s)
	h.registrarComparar(s)
	h.registrarDatos(s)
}
