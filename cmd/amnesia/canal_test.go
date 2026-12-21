package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// TestMain deja que este binario de pruebas haga de `amnesia`: los tests que
// necesitan el proceso de verdad (el servidor de canal que lanza Claude por
// stdio) lo vuelven a ejecutar con esta variable.
func TestMain(m *testing.M) {
	if os.Getenv("AMNESIA_TEST_COMO_AMNESIA") == "1" {
		main()
		return
	}
	os.Exit(m.Run())
}

// `amnesia hook canal` como lo lanza Claude: un proceso por stdio que habla MCP,
// por stdout solo JSON-RPC, y que reenvía al momento el aviso alta del daemon.
func TestHookCanalComoProcesoPorStdio(t *testing.T) {
	enviado := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/sesiones/ses-1/avisos/altas" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		fl := w.(http.Flusher)
		io.WriteString(w, ": conectado\n\n")
		fl.Flush()
		b, _ := json.Marshal(map[string]string{"texto": "Aviso urgente de amnesia:\n- [alta] ACME-142 pasó a «Revisión»."})
		fmt.Fprintf(w, "event: aviso\ndata: %s\n\n", b)
		fl.Flush()
		close(enviado)
		<-r.Context().Done()
	}))
	t.Cleanup(srv.Close)

	cmd := exec.Command(os.Args[0], "hook", "channel", "--url", srv.URL, "--session", "ses-1")
	cmd.Env = append(os.Environ(), "AMNESIA_TEST_COMO_AMNESIA=1")
	stdin, _ := cmd.StdinPipe()
	stdout, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		stdin.Close()
		done := make(chan struct{})
		go func() { _ = cmd.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			_ = cmd.Process.Kill()
			t.Error("el proceso del canal no terminó al cerrarse stdin")
		}
	})
	lineas := make(chan string, 8)
	go func() {
		sc := bufio.NewScanner(stdout)
		for sc.Scan() {
			lineas <- sc.Text()
		}
		close(lineas)
	}()
	leer := func() map[string]any {
		t.Helper()
		select {
		case l, ok := <-lineas:
			if !ok {
				t.Fatal("el proceso cerró stdout")
			}
			var m map[string]any
			if err := json.Unmarshal([]byte(l), &m); err != nil {
				t.Fatalf("por stdout solo sale JSON-RPC: %q", l)
			}
			return m
		case <-time.After(10 * time.Second):
			t.Fatal("sin respuesta del proceso del canal")
		}
		return nil
	}

	io.WriteString(stdin, `{"jsonrpc":"2.0","id":0,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"claude-code","version":"2.1.306"}}}`+"\n")
	r := leer()
	caps := r["result"].(map[string]any)["capabilities"].(map[string]any)
	if _, ok := caps["experimental"].(map[string]any)["claude/channel"]; !ok {
		t.Fatalf("no declara el canal: %v", r)
	}
	select {
	case <-enviado:
		t.Fatal("no debe pedir el flujo antes de notifications/initialized")
	case <-time.After(100 * time.Millisecond):
	}
	io.WriteString(stdin, `{"jsonrpc":"2.0","method":"notifications/initialized"}`+"\n")
	n := leer()
	if n["method"] != "notifications/claude/channel" {
		t.Fatalf("notificación: %v", n)
	}
	if c := n["params"].(map[string]any)["content"].(string); !strings.Contains(c, "[alta] ACME-142") {
		t.Fatalf("contenido: %q", c)
	}
}
