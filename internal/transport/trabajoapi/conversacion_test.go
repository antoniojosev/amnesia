package trabajoapi

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/agente"
	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/domain"
)

// sesionConHooks deja una sesión de claude registrada (como la dejaría
// NuevaSesion) con su fila en la memoria y las rutas de hooks montadas en el
// mismo mux que la API, sin lanzar ningún proceso.
type sesionConHooks struct {
	e      *entornoAPI
	id     string
	config string // CLAUDE_CONFIG_DIR del workspace
	fuente string // el .jsonl que escribiría claude
	dirWT  string
}

func nuevaSesionConHooks(t *testing.T) *sesionConHooks {
	t.Helper()
	e := nuevoEntornoAPI(t, true)
	ws, _ := e.tr.WorkspacePorNombre("personal")
	rc := &agente.Receptor{
		Registro: e.tr.Sesiones, Contextos: app.Contextos{Svc: e.tr.Svc},
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Conversacion: e.tr,
	}
	rc.Registrar(e.mux)
	id := agente.NuevoID()
	dir := filepath.Join(e.raiz, "catalogo")
	e.tr.Sesiones.Registrar(agente.Sesion{ID: id, Agente: "claude", Workspace: "personal", Repo: "catalogo", Worktree: dir, Terminal: "ses-" + id[:8]})
	mem, err := e.tr.Memoria.De("personal")
	if err != nil {
		t.Fatal(err)
	}
	err = mem.GuardarSesion(context.Background(), domain.Sesion{ID: id, Workspace: "personal", Repo: "catalogo", Dir: dir,
		Herramienta: domain.HerramientaClaude, Origen: domain.OrigenAmnesia, ConfigDir: ws.Identidad.ClaudeConfigDir, Inicio: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	proy := filepath.Join(ws.Identidad.ClaudeConfigDir, "projects", "-sesion-de-prueba")
	if err := os.MkdirAll(proy, 0o755); err != nil {
		t.Fatal(err)
	}
	return &sesionConHooks{e: e, id: id, config: ws.Identidad.ClaudeConfigDir, fuente: filepath.Join(proy, id+".jsonl"), dirWT: dir}
}

func (s *sesionConHooks) hook(t *testing.T, evento string, cuerpo map[string]any) {
	t.Helper()
	cuerpo["session_id"] = s.id
	cuerpo["hook_event_name"] = evento
	b, _ := json.Marshal(cuerpo)
	r := httptest.NewRequest("POST", "/hooks/"+evento, strings.NewReader(string(b)))
	r.Header.Set(agente.CabeceraSesion, s.id)
	rec := httptest.NewRecorder()
	s.e.mux.ServeHTTP(rec, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("hook %s = %d %s", evento, rec.Code, rec.Body)
	}
}

func (s *sesionConHooks) escribir(t *testing.T, lineas ...string) {
	t.Helper()
	f, err := os.OpenFile(s.fuente, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	for _, l := range lineas {
		fmt.Fprintln(f, l)
	}
}

func (s *sesionConHooks) turnos(t *testing.T) []domain.Turno {
	t.Helper()
	rec := s.e.pedir("GET", "/api/sesiones/"+s.id+"/turnos", "")
	var ts []domain.Turno
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &ts) != nil {
		t.Fatalf("GET turnos = %d %s", rec.Code, rec.Body)
	}
	return ts
}

// Criterio de M1.3: tras 5 mensajes hay 5 turnos con respuesta, y al terminar la
// sesión el transcript queda comprimido y se sigue leyendo igual.
func TestCincoMensajesCincoTurnosYTranscript(t *testing.T) {
	s := nuevaSesionConHooks(t)
	if ts := s.turnos(t); len(ts) != 0 || strings.TrimSpace(s.e.pedir("GET", "/api/sesiones/"+s.id+"/turnos", "").Body.String()) != "[]" {
		t.Fatalf("antes de hablar no hay turnos y la respuesta es []: %+v", ts)
	}
	var esperado []string
	for i := 1; i <= 5; i++ {
		s.hook(t, "UserPromptSubmit", map[string]any{"prompt": fmt.Sprintf("mensaje %d", i)})
		if i == 2 {
			s.hook(t, "PreToolUse", map[string]any{"tool_name": "Edit", "tool_input": map[string]any{"file_path": filepath.Join(s.dirWT, "pkg", "a.go")}})
		}
		u := fmt.Sprintf(`{"type":"user","text":"mensaje %d"}`, i)
		a := fmt.Sprintf(`{"type":"assistant","text":"respuesta %d"}`, i)
		s.escribir(t, u, a)
		esperado = append(esperado, u, a)
		s.hook(t, "Stop", map[string]any{"last_assistant_message": fmt.Sprintf("respuesta %d", i), "transcript_path": s.fuente})

		if ts := s.turnos(t); len(ts) != i {
			t.Fatalf("tras %d mensajes hay %d turnos", i, len(ts))
		}
	}
	ts := s.turnos(t)
	for i, tn := range ts {
		if tn.N != i+1 || tn.Prompt != fmt.Sprintf("mensaje %d", i+1) || tn.Respuesta != fmt.Sprintf("respuesta %d", i+1) || tn.Sesion != s.id {
			t.Errorf("turno %d: %+v", i+1, tn)
		}
	}
	if len(ts[1].Archivos) != 1 || ts[1].Archivos[0] != filepath.Join("pkg", "a.go") {
		t.Errorf("el archivo tocado va relativo al worktree: %v", ts[1].Archivos)
	}

	// En vivo: el transcript se sirve desde la copia (.jsonl) y está completo.
	rec := s.e.pedir("GET", "/api/sesiones/"+s.id+"/transcript", "")
	if rec.Code != 200 || rec.Body.String() != strings.Join(esperado, "\n")+"\n" {
		t.Fatalf("transcript en vivo = %d %q", rec.Code, rec.Body)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/x-ndjson") || rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("cabeceras del transcript: %v", rec.Header())
	}
	dirT := filepath.Join(s.e.tr.Memoria.Dir, "personal", "transcripts")
	if _, err := os.Stat(filepath.Join(dirT, s.id+".jsonl")); err != nil {
		t.Fatalf("copia en vivo: %v", err)
	}

	// Al terminar: se comprime (en segundo plano) y la API la sigue sirviendo sin comprimir.
	s.hook(t, "SessionEnd", map[string]any{"reason": "other", "transcript_path": s.fuente})
	s.e.tr.EsperarSegundoPlano()
	if _, err := os.Stat(filepath.Join(dirT, s.id+".jsonl.gz")); err != nil {
		t.Fatalf("el .jsonl.gz debe existir al terminar: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dirT, s.id+".jsonl")); err == nil {
		t.Fatal("el .jsonl sin comprimir debe desaparecer")
	}
	rec = s.e.pedir("GET", "/api/sesiones/"+s.id+"/transcript", "")
	if rec.Code != 200 || rec.Body.String() != strings.Join(esperado, "\n")+"\n" {
		t.Fatalf("transcript comprimido = %d %q", rec.Code, rec.Body)
	}
	mem, _ := s.e.tr.Memoria.De("personal")
	if se, _ := mem.Sesion(context.Background(), s.id); se.Transcript != filepath.Join(dirT, s.id+".jsonl.gz") {
		t.Errorf("la sesión apunta a la copia: %q", se.Transcript)
	}

	// El aviso de salida del proceso, que llega después, no rompe nada.
	s.e.tr.AlSalirAgente(context.Background(), s.id, 0)
	s.e.tr.EsperarSegundoPlano()
	if rec = s.e.pedir("GET", "/api/sesiones/"+s.id+"/transcript", ""); rec.Code != 200 || rec.Body.String() != strings.Join(esperado, "\n")+"\n" {
		t.Fatalf("tras la salida del proceso = %d", rec.Code)
	}
}

// Si no llega SessionEnd (se cierra la terminal), la salida del proceso comprime.
func TestLaSalidaDelProcesoComprimeElTranscript(t *testing.T) {
	s := nuevaSesionConHooks(t)
	s.hook(t, "UserPromptSubmit", map[string]any{"prompt": "hola"})
	s.escribir(t, `{"type":"user"}`)
	s.hook(t, "Stop", map[string]any{"last_assistant_message": "ok", "transcript_path": s.fuente})
	s.e.tr.AlSalirAgente(context.Background(), s.id, 0)
	s.e.tr.EsperarSegundoPlano()
	if _, err := os.Stat(filepath.Join(s.e.tr.Memoria.Dir, "personal", "transcripts", s.id+".jsonl.gz")); err != nil {
		t.Fatalf("debe quedar el .gz: %v", err)
	}
}

func TestTurnosYTranscriptErrores(t *testing.T) {
	s := nuevaSesionConHooks(t)
	casos := []struct {
		ruta   string
		quiero int
	}{
		{"/api/sesiones/no-existe/turnos", 404},
		{"/api/sesiones/no-existe/transcript", 404},
		{"/api/sesiones/" + s.id + "/transcript", 404}, // existe pero aún no se copió nada
		{"/api/sesiones/..%2F..%2Fetc/transcript", 404},
	}
	for _, c := range casos {
		if rec := s.e.pedir("GET", c.ruta, ""); rec.Code != c.quiero {
			t.Errorf("GET %s = %d, quiero %d (%s)", c.ruta, rec.Code, c.quiero, rec.Body)
		}
	}
	sin := nuevoEntornoAPI(t, false)
	for _, ruta := range []string{"/api/sesiones/x/turnos", "/api/sesiones/x/transcript"} {
		if rec := sin.pedir("GET", ruta, ""); rec.Code != http.StatusServiceUnavailable {
			t.Errorf("sin memoria GET %s = %d", ruta, rec.Code)
		}
	}
	// Una sesión sin tarjeta ni workspace en el registro no deja turnos fantasma.
	otra := agente.NuevoID()
	s.e.tr.Sesiones.Registrar(agente.Sesion{ID: otra, Agente: "claude"})
	b, _ := json.Marshal(map[string]any{"prompt": "x", "session_id": otra})
	r := httptest.NewRequest("POST", "/hooks/UserPromptSubmit", strings.NewReader(string(b)))
	r.Header.Set(agente.CabeceraSesion, otra)
	s.e.mux.ServeHTTP(httptest.NewRecorder(), r)
	if rec := s.e.pedir("GET", "/api/sesiones/"+otra+"/turnos", ""); rec.Code != 404 {
		t.Errorf("sin workspace no se guarda nada: %d", rec.Code)
	}
}
