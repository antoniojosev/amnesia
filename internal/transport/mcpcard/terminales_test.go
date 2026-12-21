package mcpcard

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/mark3labs/mcp-go/client"
	"github.com/mark3labs/mcp-go/client/transport"
	"github.com/mark3labs/mcp-go/mcp"

	"github.com/antoniojosev/amnesia/internal/agente"
	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/hub"
	"github.com/antoniojosev/amnesia/internal/pty"
)

const tokenPrueba = "ghp_Ab3Ab3Ab3Ab3Ab3Ab3Ab3Ab3Ab3Ab3Ab3Ab3"

// guion imita una shell con marcas OSC 133 que ejecuta `make test`: mucha
// salida, un token en medio, errores y resumen, y el código 2.
func guionFalla() string {
	return fmt.Sprintf(`printf '\033]133;A\007\033]133;B\007GITHUB_TOKEN=%[1]s make test\r\n\033]133;C\007'
for i in $(seq 1 120); do printf 'compilando paquete %%d\r\n' $i; done
printf 'clonando con %[1]s listo\r\n'
printf 'main.go:9: undefined: calcular\r\n--- FAIL: TestTotales (0.00s)\r\nFAIL\r\n'
printf '\033]133;D;2\007'`, tokenPrueba)
}

const guionBien = `printf '\033]133;A\007\033]133;B\007go build\r\n\033]133;C\007compilado\r\n\033]133;D;0\007'`

func abrirPTY(t *testing.T, g *pty.Gestor, o pty.Opciones, guion string) *pty.Terminal {
	t.Helper()
	o.Cmd = []string{"bash", "--norc", "--noprofile", "-c", guion + "\nsleep 60"}
	o.Dir = t.TempDir()
	o.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME"), "TERM=xterm-256color", "LANG=C.UTF-8"}
	term, err := g.Crear(o)
	if err != nil {
		t.Fatal(err)
	}
	for tope := time.Now().Add(8 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if cs := term.Comandos(); len(cs) > 0 && !cs[len(cs)-1].EnCurso {
			return term
		}
		if time.Now().After(tope) {
			t.Fatalf("%s no cerró ningún comando", o.ID)
		}
	}
}

// Criterio de hecho de «terminales como contexto» de punta a punta, por el
// servidor MCP: tres terminales reales (una con un comando que falla); la sesión
// del workspace ve solo las suyas y lee el error recortado y sin el token; una sesión
// de otro workspace no ve ninguna ni puede leerlas.
func TestTerminalesPorMCPSoloDelWorkspaceYSinSecretos(t *testing.T) {
	ctx := context.Background()
	h, _ := hub.Abrir(ctx, hub.NewMemStore())
	reg := agente.NuevoRegistro()
	reg.Registrar(agente.Sesion{ID: "s-acme", Agente: "claude", Tarjeta: "ACME-1", Workspace: "acme", Persona: "ana", Terminal: "acme-1"})
	reg.Registrar(agente.Sesion{ID: "s-otro", Agente: "claude", Workspace: "otro", Persona: "ana", Terminal: "otro-1"})
	tr := &app.Trabajo{Svc: app.NuevoServicio(h), Sesiones: reg, Persona: "ana", Terminales: pty.NuevoGestor(nil)}
	defer tr.Terminales.TerminarTodas(time.Second)
	abrirPTY(t, tr.Terminales, pty.Opciones{ID: "acme-1-sh1", Tarjeta: "ACME-1", Workspace: "acme", Persona: "ana"}, guionFalla())
	abrirPTY(t, tr.Terminales, pty.Opciones{ID: "acme-2-sh1", Tarjeta: "ACME-2", Workspace: "acme", Persona: "ana"}, guionBien)
	abrirPTY(t, tr.Terminales, pty.Opciones{ID: "otro-9-sh1", Tarjeta: "OTRO-9", Workspace: "otro", Persona: "ana"}, guionFalla())

	mux := http.NewServeMux()
	mux.Handle("/mcp", Nuevo(Deps{Svc: tr.Svc, Contextos: app.Contextos{}, Sesiones: reg, Persona: "ana", Version: "test", Terminales: tr}))
	srv := httptest.NewServer(mux)
	defer srv.Close()

	lista, esError := llamadaMCP(t, srv.URL, "s-acme", "terminal_list", nil)
	if esError || !strings.Contains(lista, "acme-1-sh1") || !strings.Contains(lista, "acme-2-sh1") || strings.Contains(lista, "otro-9") {
		t.Fatalf("terminales de la sesión de acme (error=%v):\n%s", esError, lista)
	}
	if strings.Contains(lista, tokenPrueba) || strings.Contains(lista, "Ab3Ab3Ab3Ab3") {
		t.Fatalf("el token de la línea del comando llegó a la lista:\n%s", lista)
	}
	if !strings.Contains(lista, "FALLÓ con código 2") || !strings.Contains(lista, "tarjeta ACME-1") {
		t.Fatalf("falta el estado de la que falló:\n%s", lista)
	}

	salida, esError := llamadaMCP(t, srv.URL, "s-acme", "terminal_output", map[string]any{"id": "acme-1-sh1", "cuanto": "fallo"})
	if esError {
		t.Fatalf("terminal_output: %s", salida)
	}
	if strings.Contains(salida, tokenPrueba) {
		t.Fatalf("el token llegó al agente:\n%s", salida)
	}
	for _, quiero := range []string{"$ GITHUB_TOKEN=•••••• make test", "código 2", "undefined: calcular", "--- FAIL: TestTotales", "••••••"} {
		if !strings.Contains(salida, quiero) {
			t.Errorf("falta %q en:\n%s", quiero, salida)
		}
	}
	if strings.Count(salida, "compilando paquete") >= 40 {
		t.Fatalf("no se recortó:\n%s", salida)
	}

	// Una terminal que no es de su workspace, o que no existe, responde igual.
	for _, id := range []string{"otro-9-sh1", "no-existe"} {
		txt, esError := llamadaMCP(t, srv.URL, "s-acme", "terminal_output", map[string]any{"id": id})
		if !esError || !strings.Contains(txt, "no es de tu workspace") {
			t.Errorf("%s: %q error=%v", id, txt, esError)
		}
	}
	// La sesión del otro workspace: solo ve la suya y no puede leer las de acme.
	listaOtro, _ := llamadaMCP(t, srv.URL, "s-otro", "terminal_list", nil)
	if !strings.Contains(listaOtro, "otro-9-sh1") || strings.Contains(listaOtro, "acme-") {
		t.Fatalf("la sesión de otro workspace ve:\n%s", listaOtro)
	}
	if txt, esError := llamadaMCP(t, srv.URL, "s-otro", "terminal_output", map[string]any{"id": "acme-1-sh1"}); !esError {
		t.Fatalf("una sesión de otro workspace leyó una terminal de acme:\n%s", txt)
	}
	// Un cuanto inválido se explica.
	if txt, esError := llamadaMCP(t, srv.URL, "s-acme", "terminal_output", map[string]any{"id": "acme-1-sh1", "cuanto": "todo"}); !esError || !strings.Contains(txt, "cuanto") {
		t.Fatalf("cuanto inválido: %q %v", txt, esError)
	}
	// Una sesión que no lanzó amnesia no ve terminales.
	if txt, esError := llamadaMCP(t, srv.URL, "desconocida", "terminal_list", nil); !esError {
		t.Fatalf("sesión desconocida: %q", txt)
	}
}

// Las herramientas solo se ofrecen si el daemon puede darlas, y explican la regla
// de «la otra terminal» al agente.
func TestHerramientasDeTerminalesYSuRegla(t *testing.T) {
	ctx := context.Background()
	h, _ := hub.Abrir(ctx, hub.NewMemStore())
	reg := agente.NuevoRegistro()
	tr := &app.Trabajo{Svc: app.NuevoServicio(h), Sesiones: reg, Terminales: pty.NuevoGestor(nil)}
	listar := func(d Deps) []mcp.Tool {
		mux := http.NewServeMux()
		mux.Handle("/mcp", Nuevo(d))
		srv := httptest.NewServer(mux)
		defer srv.Close()
		c, err := client.NewStreamableHttpClient(srv.URL+"/mcp", transport.WithHTTPHeaders(map[string]string{agente.CabeceraSesion: "s"}))
		if err != nil {
			t.Fatal(err)
		}
		if err := c.Start(ctx); err != nil {
			t.Fatal(err)
		}
		req := mcp.InitializeRequest{}
		req.Params.ProtocolVersion = mcp.LATEST_PROTOCOL_VERSION
		req.Params.ClientInfo = mcp.Implementation{Name: "test", Version: "0"}
		if _, err := c.Initialize(ctx, req); err != nil {
			t.Fatal(err)
		}
		res, err := c.ListTools(ctx, mcp.ListToolsRequest{})
		if err != nil {
			t.Fatal(err)
		}
		return res.Tools
	}
	base := Deps{Svc: tr.Svc, Contextos: app.Contextos{}, Sesiones: reg, Persona: "ana", Version: "test"}
	sin := listar(base)
	base.Terminales = tr
	con := listar(base)
	if len(con) != len(sin)+2 {
		t.Fatalf("con terminales: %d herramientas, sin: %d", len(con), len(sin))
	}
	for _, x := range sin {
		if x.Name == "terminal_list" || x.Name == "terminal_output" {
			t.Fatalf("sin Terminales no se ofrece %s", x.Name)
		}
	}
	vistas := 0
	for _, x := range con {
		switch x.Name {
		case "terminal_list":
			vistas++
			for _, frase := range []string{"la otra terminal", "tu misma tarjeta", "pregunta cuál"} {
				if !strings.Contains(x.Description, frase) {
					t.Errorf("la descripción de terminales no explica %q:\n%s", frase, x.Description)
				}
			}
		case "terminal_output":
			vistas++
		}
	}
	if vistas != 2 {
		t.Fatalf("faltan herramientas: %d", vistas)
	}
}
