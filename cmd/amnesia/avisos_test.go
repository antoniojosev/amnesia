package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/antoniojosev/amnesia/internal/app"
)

// El hook UserPromptSubmit del puente pide los avisos de su terminal y los
// imprime tal como el daemon los dio.
func TestHookAvisosPideLosAvisosDeLaTerminalYLosImprime(t *testing.T) {
	var pedido app.PeticionAvisosTerminal
	var ruta string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ruta = r.Method + " " + r.URL.Path
		_ = json.NewDecoder(r.Body).Decode(&pedido)
		_, _ = w.Write([]byte(`{"hookSpecificOutput":{"hookEventName":"UserPromptSubmit","additionalContext":"AVISO"}}`))
	}))
	defer srv.Close()
	env := func(k string) string {
		return map[string]string{"AMNESIA_URL": srv.URL, "AMNESIA_TERMINAL": "sh-2"}[k]
	}
	var out bytes.Buffer
	avisosDeTerminal(context.Background(), strings.NewReader(`{"cwd":"/work/app","prompt":"hola"}`), &out, env)
	if ruta != "POST /hooks/terminal/avisos" || pedido.Terminal != "sh-2" || pedido.Cwd != "/work/app" || pedido.Agente != "claude" {
		t.Fatalf("pedido al daemon: %s %+v", ruta, pedido)
	}
	if !strings.Contains(out.String(), `"additionalContext":"AVISO"`) {
		t.Fatalf("salida: %s", out.String())
	}
}

// Nunca rompe ni escribe nada que no sea JSON: fuera de una terminal de amnesia,
// en la sesión que lanzó amnesia o con el daemon caído, imprime {}.
func TestHookAvisosCallaFueraDeUnaTerminalDeAmnesia(t *testing.T) {
	llamado := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { llamado = true }))
	defer srv.Close()
	casos := map[string]map[string]string{
		"sin url":                     {"AMNESIA_TERMINAL": "sh-2"},
		"sin terminal":                {"AMNESIA_URL": srv.URL},
		"sesión que lanzó amnesia":    {"AMNESIA_URL": srv.URL, "AMNESIA_TERMINAL": "sh-2", "AMNESIA_MANAGED": "1"},
		"marca con el nombre antiguo": {"AMNESIA_URL": srv.URL, "AMNESIA_TERMINAL": "sh-2", "AMNESIA_GESTIONADA": "1"},
	}
	for nombre, vars := range casos {
		var out bytes.Buffer
		avisosDeTerminal(context.Background(), strings.NewReader(`{}`), &out, func(k string) string { return vars[k] })
		if strings.TrimSpace(out.String()) != "{}" {
			t.Errorf("%s: %q", nombre, out.String())
		}
	}
	if llamado {
		t.Fatal("no debía llamar al daemon")
	}
	var out bytes.Buffer
	avisosDeTerminal(context.Background(), strings.NewReader(`no es json`), &out, func(k string) string {
		return map[string]string{"AMNESIA_URL": "http://127.0.0.1:1", "AMNESIA_TERMINAL": "sh-2"}[k]
	})
	if strings.TrimSpace(out.String()) != "{}" {
		t.Fatalf("daemon caído: %q", out.String())
	}
}
