package main

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/antoniojosev/amnesia/internal/adapters/memstore"
	"github.com/antoniojosev/amnesia/internal/agente"
	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/hub"
	"github.com/antoniojosev/amnesia/internal/memoria"
	"github.com/antoniojosev/amnesia/internal/workspace"
)

// De punta a punta, con el receptor real: SessionStart entrega el paquete de
// memoria, un mensaje sobre un tema conocido agrega líneas, tras compactar
// SessionStart reenvía el paquete (PostCompact responde {}) y con la configuración «apagado» el mensaje no agrega nada.
func TestHooksEntreganElPaqueteYElContextoPorMensaje(t *testing.T) {
	ctx := context.Background()
	h, err := hub.Abrir(ctx, hub.NewMemStore())
	if err != nil {
		t.Fatal(err)
	}
	svc := app.NuevoServicio(h)
	tr := &app.Trabajo{Svc: svc, Sesiones: agente.NuevoRegistro(), Memoria: &memstore.Almacenes{Dir: t.TempDir()}}
	defer func() { _ = tr.Memoria.Cerrar() }()
	tr.UsarWorkspaces([]workspace.Workspace{{Nombre: "personal", Host: "h", Raiz: t.TempDir()}})
	mem := tr.ServicioMemoria()
	obs := func(o domain.Observacion) {
		t.Helper()
		o.Workspace, o.Autor = "personal", domain.AutorObsCierre
		if _, err := mem.Observar(ctx, memoria.Peticion{Observacion: o}); err != nil {
			t.Fatal(err)
		}
	}
	// El estado de catalogo: convenciones, las últimas sesiones y una decisión.
	obs(domain.Observacion{Tipo: domain.ObsConvencion, Titulo: "Commits en español", Texto: "Los commits se escriben en español.", Repo: "catalogo"})
	for _, r := range []string{"Se armó el carrito.", "Se migró el checkout.", "Se arregló el stock."} {
		obs(domain.Observacion{Tipo: domain.ObsResumenSesion, Titulo: "r", Texto: r, Repo: "catalogo", Sesion: "ant-" + r[:6]})
	}
	obs(domain.Observacion{Tipo: domain.ObsDecision, Titulo: "Usar cola para el webhook de pagos", Texto: "reintenta solo", Repo: "api", Tema: "pagos/webhook"})
	// La decisión es de otro repo: el paquete de catalogo no la trae, pero el mensaje sí la encuentra.

	rc := &agente.Receptor{
		Registro: tr.Sesiones, Contextos: app.Contextos{Svc: svc, Trabajo: tr}, Conversacion: tr,
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	mux := http.NewServeMux()
	rc.Registrar(mux)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	id := agente.NuevoID()
	tr.Sesiones.Registrar(agente.Sesion{ID: id, Agente: "claude", Workspace: "personal", Repo: "catalogo"})

	salida := func(res *http.Response, err error) agente.SalidaHook {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var out agente.SalidaHook
		if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	evento := func(ev, cuerpo string) agente.SalidaHook {
		t.Helper()
		req, _ := http.NewRequest("POST", srv.URL+"/hooks/"+ev, strings.NewReader(cuerpo))
		req.Header.Set(agente.CabeceraSesion, id)
		return salida(http.DefaultClient.Do(req))
	}

	// 1. SessionStart: convenciones y las 3 últimas sesiones, dentro del presupuesto.
	ini := salida(http.Get(srv.URL + "/hooks/session-start?sesion=" + id))
	if ini.HookSpecificOutput == nil || ini.HookSpecificOutput.HookEventName != "SessionStart" {
		t.Fatalf("session-start: %+v", ini.HookSpecificOutput)
	}
	paquete := ini.HookSpecificOutput.AdditionalContext
	for _, quiere := range []string{"Los commits se escriben en español.", "Se armó el carrito.", "Se migró el checkout.", "Se arregló el stock.", "Commits: no escribas ids"} {
		if !strings.Contains(paquete, quiere) {
			t.Errorf("el paquete no trae %q:\n%s", quiere, paquete)
		}
	}
	if strings.Contains(paquete, "webhook") || utf8.RuneCountInString(paquete) > domain.PaqueteCharsDefecto {
		t.Fatalf("la decisión de otro repo no va en el paquete, y no supera el presupuesto (%d)", utf8.RuneCountInString(paquete))
	}

	// 2. Preguntar por un tema conocido agrega a lo más 3 líneas.
	out := evento("UserPromptSubmit", `{"prompt":"¿por qué usamos cola en el webhook de pagos?"}`)
	if out.HookSpecificOutput == nil || out.HookSpecificOutput.HookEventName != "UserPromptSubmit" {
		t.Fatalf("mensaje sobre un tema conocido: %+v", out.HookSpecificOutput)
	}
	lineas := strings.Split(out.HookSpecificOutput.AdditionalContext, "\n")
	if len(lineas) == 0 || len(lineas) > 3 || !strings.HasPrefix(lineas[0], "decision · Usar cola para el webhook de pagos") {
		t.Fatalf("líneas: %q", lineas)
	}
	// Un mensaje cualquiera, o lo mismo otra vez, no agrega nada.
	if out := evento("UserPromptSubmit", `{"prompt":"gracias, sigue"}`); out.HookSpecificOutput != nil {
		t.Fatalf("sin coincidencia: %+v", out.HookSpecificOutput)
	}
	if out := evento("UserPromptSubmit", `{"prompt":"¿por qué usamos cola en el webhook de pagos?"}`); out.HookSpecificOutput != nil {
		t.Fatalf("no repite lo ya enviado: %+v", out.HookSpecificOutput)
	}

	// 3. Tras compactar: PostCompact responde {} (no admite contexto) y el reenvío lo
	// hace SessionStart(compact), que vuelve a entregar el paquete recalculado.
	out = evento("PostCompact", `{"trigger":"auto","compact_summary":"resumen"}`)
	if out.HookSpecificOutput != nil {
		t.Fatalf("PostCompact no devuelve contexto: %+v", out.HookSpecificOutput)
	}
	tras := salida(http.Get(srv.URL + "/hooks/session-start?sesion=" + id))
	if tras.HookSpecificOutput == nil || tras.HookSpecificOutput.HookEventName != "SessionStart" || tras.HookSpecificOutput.AdditionalContext != paquete {
		t.Fatalf("SessionStart tras compactar debe reenviar el paquete recalculado: %+v", tras.HookSpecificOutput)
	}

	// 4. Con «apagado» el mensaje no agrega nada (aunque la sesión no la haya recibido).
	if _, err := tr.GuardarConfigMemoria(ctx, "personal", domain.ConfigMemoria{PorMensaje: domain.MensajeApagado}); err != nil {
		t.Fatal(err)
	}
	otra := agente.NuevoID()
	tr.Sesiones.Registrar(agente.Sesion{ID: otra, Agente: "claude", Workspace: "personal", Repo: "catalogo"})
	req, _ := http.NewRequest("POST", srv.URL+"/hooks/UserPromptSubmit", strings.NewReader(`{"prompt":"¿por qué usamos cola en el webhook de pagos?"}`))
	req.Header.Set(agente.CabeceraSesion, otra)
	if out := salida(http.DefaultClient.Do(req)); out.HookSpecificOutput != nil {
		t.Fatalf("apagado no agrega nada: %+v", out.HookSpecificOutput)
	}
}
