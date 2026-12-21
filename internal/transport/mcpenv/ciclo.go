package mcpenv

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"

	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/domain"
)

// entornos devuelve el ciclo de vida del entorno, o el error de que este daemon no lo monta.
func (h *herramientas) entornos(herramienta string) (*app.Entornos, error) {
	if h.d.Trabajo == nil || h.d.Trabajo.Entornos == nil {
		return nil, noDisponible(herramienta)
	}
	return h.d.Trabajo.Entornos, nil
}

func (h *herramientas) registrarCiclo(s *server.MCPServer) {
	s.AddTool(mcp.NewTool("env_up",
		mcp.WithDescription("Levanta el entorno de tu tarjeta según el manifiesto de su repo (proceso, compose o receta) y, por defecto, espera a que esté listo. Es idempotente: si ya está arriba, solo dice cómo está. Si el repo no tiene manifiesto de entorno, lo dice: una persona debe declararlo. Apágalo con env_down cuando termines de probar."),
		mcp.WithString("repo", mcp.Description("Repo de la tarjeta cuyo entorno se levanta; solo hace falta si la tarjeta tiene worktree en varios")),
		mcp.WithBoolean("esperar", mcp.Description("Esperar a que salga de «arrancando» (por defecto true)"), mcp.DefaultBool(true)),
	), h.envolver(func(ctx context.Context, tab, tj string, req mcp.CallToolRequest) (string, error) {
		en, err := h.entornos("env_up")
		if err != nil {
			return "", err
		}
		res, err := en.Up(ctx, app.PeticionEntorno{Tablero: tab, Tarjeta: tj, Repo: req.GetString("repo", ""), Esperar: req.GetBool("esperar", true)})
		if err != nil {
			return "", err
		}
		return resumenConPista(res), nil
	}))

	s.AddTool(mcp.NewTool("env_status",
		mcp.WithDescription("Cómo está el entorno de tu tarjeta: estado (vacío, observado, arrancando, listo, caído, apagado), direcciones, lo que amnesia lanzó, los procesos y contenedores observados, las acciones del manifiesto y avisos."),
		mcp.WithReadOnlyHintAnnotation(true),
	), h.envolver(func(ctx context.Context, tab, tj string, _ mcp.CallToolRequest) (string, error) {
		if h.d.Trabajo == nil {
			return "", noDisponible("env_status")
		}
		res, err := h.d.Trabajo.EntornoTarjeta(ctx, tab, tj)
		if err != nil {
			return "", err
		}
		return resumenConPista(res), nil
	}))

	s.AddTool(mcp.NewTool("env_url",
		mcp.WithDescription("La dirección de la app de tu entorno, por el proxy del daemon (<tarjeta>.localhost:<puerto>) y la directa al puerto. Sirve para decirle a la persona dónde mirar o para armar peticiones."),
		mcp.WithReadOnlyHintAnnotation(true),
	), h.envolver(func(ctx context.Context, tab, tj string, _ mcp.CallToolRequest) (string, error) {
		if h.d.Trabajo == nil {
			return "", noDisponible("env_url")
		}
		en, err := h.d.Trabajo.EntornoTarjeta(ctx, tab, tj)
		if err != nil {
			return "", err
		}
		if en.URL == "" && (en.App == nil || en.App.URL == "") {
			return "", fmt.Errorf("el entorno no tiene una app con dirección ahora (estado: %s). Levántalo con env_up o mira env_status", estadoDe(en))
		}
		var b strings.Builder
		fmt.Fprintf(&b, "Estado: %s\n", estadoDe(en))
		if en.URL != "" {
			fmt.Fprintf(&b, "URL: %s\n", en.URL)
		}
		if en.App != nil && en.App.URL != "" {
			fmt.Fprintf(&b, "App directa: %s (puerto %d)\n", en.App.URL, en.App.Puerto)
		}
		return b.String(), nil
	}))

	s.AddTool(mcp.NewTool("env_tests",
		mcp.WithDescription("Corre las pruebas de tu tarjeta (el comando «tests» del manifiesto del repo) en su worktree y espera a que terminen. Devuelve el resumen («tests: 42 ok, 1 falló»), las pruebas que fallaron y dónde está la salida completa (env_logs con miembro «tests»). El resultado queda también en la bitácora de la tarjeta."),
		mcp.WithString("repo", mcp.Description("Repo de la tarjeta cuyas pruebas se corren; solo hace falta si tiene worktree en varios")),
	), h.envolver(func(ctx context.Context, tab, tj string, req mcp.CallToolRequest) (string, error) {
		en, err := h.entornos("env_tests")
		if err != nil {
			return "", err
		}
		ses, _ := ctx.Value(claveSesion{}).(string) // el resultado ya le llega a quien lo pide: el canal no se lo repite
		res, err := en.Tests(ctx, app.PeticionTests{Tablero: tab, Tarjeta: tj, Repo: req.GetString("repo", ""), Sesion: ses})
		if err != nil {
			return "", err
		}
		var b strings.Builder
		fmt.Fprintf(&b, "%s\nEstado: %s · duración %s\n", res.Linea, res.Estado, res.Duracion.Round(time.Millisecond))
		if len(res.Fallidos) > 0 {
			fmt.Fprintf(&b, "Fallaron: %s\n", strings.Join(res.Fallidos, ", "))
		}
		for _, a := range res.Avisos {
			fmt.Fprintf(&b, "Aviso: %s\n", a)
		}
		fmt.Fprintf(&b, "Salida completa: env_logs con miembro %q.\n", res.Log)
		return b.String(), nil
	}))

	s.AddTool(mcp.NewTool("env_action",
		mcp.WithDescription("Ejecuta una acción declarada en el manifiesto del entorno (p. ej. sembrar datos o reiniciar un servicio). Solo las que env_status lista en «Acciones»; no se puede pasar un comando propio. Requiere el entorno en marcha."),
		mcp.WithString("nombre", mcp.Required(), mcp.Description("Nombre de la acción, tal como lo lista env_status")),
	), h.envolver(func(ctx context.Context, tab, tj string, req mcp.CallToolRequest) (string, error) {
		en, err := h.entornos("env_action")
		if err != nil {
			return "", err
		}
		nombre, err := req.RequireString("nombre")
		if err != nil {
			return "", err
		}
		res, err := en.Accion(ctx, tab, tj, strings.TrimSpace(nombre))
		if err != nil {
			return "", err
		}
		return "Acción " + nombre + " hecha.\n" + app.ResumenEntorno(res), nil
	}))

	s.AddTool(mcp.NewTool("env_down",
		mcp.WithDescription("Apaga el entorno de tu tarjeta: detiene lo que amnesia lanzó y suelta sus puertos. Los datos y las copias se conservan. Es idempotente. Hazlo cuando termines de probar."),
		mcp.WithDestructiveHintAnnotation(false),
	), h.envolver(func(ctx context.Context, tab, tj string, _ mcp.CallToolRequest) (string, error) {
		en, err := h.entornos("env_down")
		if err != nil {
			return "", err
		}
		res, err := en.Down(ctx, tab, tj)
		if err != nil {
			return "", err
		}
		return "Entorno apagado.\n" + app.ResumenEntorno(res), nil
	}))
}

func estadoDe(en domain.Entorno) string {
	if en.Estado == "" {
		return domain.EntornoVacio
	}
	return en.Estado
}

// resumenConPista es el resumen del entorno más, según el estado, qué mirar o
// hacer después: el agente no tiene que adivinar el siguiente paso.
func resumenConPista(en domain.Entorno) string {
	t := app.ResumenEntorno(en)
	switch en.Estado {
	case domain.EntornoCaido:
		t += "Siguiente paso: env_logs con nivel «error» para ver por qué cayó.\n"
	case domain.EntornoArrancando:
		t += "Sigue arrancando: vuelve a mirar con env_status en unos segundos.\n"
	case domain.EntornoNoDisponible:
		t += "Falta algo en este host (ver el motivo): no se puede levantar desde aquí.\n"
	case domain.EntornoVacio, domain.EntornoApagado, "":
		t += "Nada de amnesia en marcha: env_up lo levanta si el repo tiene manifiesto de entorno.\n"
	}
	return t
}
