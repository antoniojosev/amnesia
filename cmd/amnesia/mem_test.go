package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/antoniojosev/amnesia/internal/adapters/memstore"
	"github.com/antoniojosev/amnesia/internal/agente"
	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/canal"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/hub"
	"github.com/antoniojosev/amnesia/internal/memoria"
	"github.com/antoniojosev/amnesia/internal/transport/memoriaapi"
	"github.com/antoniojosev/amnesia/internal/workspace"
)

const fixtureEngram = "../../internal/adapters/engram/testdata/export-reducido.json"

// daemonMemoria levanta la API de memoria real (con dos workspaces) y deja un
// home de CLI apuntando a ella.
func daemonMemoria(t *testing.T) (string, *app.Trabajo) {
	t.Helper()
	h, err := hub.Abrir(context.Background(), hub.NewMemStore())
	if err != nil {
		t.Fatal(err)
	}
	tr := &app.Trabajo{Svc: app.NuevoServicio(h), Sesiones: agente.NuevoRegistro(), Memoria: &memstore.Almacenes{Dir: t.TempDir()}}
	t.Cleanup(func() { _ = tr.Memoria.Cerrar() })
	tr.UsarWorkspaces([]workspace.Workspace{
		{Nombre: "personal", Host: "h", Raiz: t.TempDir(), Repos: workspace.Repos{Gestionados: []string{"mi-proyecto"}}},
		{Nombre: "empresa", Host: "h", Raiz: t.TempDir(), Repos: workspace.Repos{Gestionados: []string{"servidor"}}},
	})
	mux := http.NewServeMux()
	memoriaapi.Registrar(mux, tr, "olga")
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	home := t.TempDir()
	cfg := "host: h\nlisten: " + strings.TrimPrefix(srv.URL, "http://") + "\n"
	if err := os.WriteFile(filepath.Join(home, "config.yaml"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	return home, tr
}

func TestMemImportEngramDeExtremoAExtremo(t *testing.T) {
	home, tr := daemonMemoria(t)

	out, err := correr(t, home, "mem", "import", "engram", fixtureEngram,
		"--map", "mi-proyecto=personal:mi-proyecto,servidor-audio=empresa:servidor", "--dry-run")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, quiero := range []string{"Simulación: no se escribió nada", "Observaciones:", "11 nuevas", "1 borradas en engram", "por tipo", "decision", "→ hecho", "Sin mapeo", "flutter: 1 observaciones, 1 sesiones, 2 prompts", "(sin proyecto"} {
		if !strings.Contains(out, quiero) {
			t.Errorf("la simulación no dice %q:\n%s", quiero, out)
		}
	}
	if rs, _ := tr.BuscarMemoria(context.Background(), "personal", app.ConsultaMemoria{}); len(rs) != 0 {
		t.Fatalf("la simulación escribió %d observaciones", len(rs))
	}

	// --mapa es el alias antiguo de --map; sigue valiendo una versión.
	out, err = correr(t, home, "mem", "import", "engram", fixtureEngram,
		"--mapa", "mi-proyecto=personal:mi-proyecto", "--mapa", "servidor-audio=empresa:servidor")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(out, "Import de engram terminado") || strings.Contains(out, "Simulación") || !strings.Contains(out, "11 nuevas, 0 ya importadas") {
		t.Fatalf("informe:\n%s", out)
	}
	rs, err := tr.BuscarMemoria(context.Background(), "personal", app.ConsultaMemoria{Q: "webhook"})
	if err != nil || len(rs) == 0 || rs[0].Observacion.Autor != "import" || rs[0].Observacion.Repo != "mi-proyecto" {
		t.Fatalf("buscar lo importado: %+v %v", rs, err)
	}

	// Repetir no duplica.
	out, err = correr(t, home, "mem", "import", "engram", fixtureEngram, "--map", "mi-proyecto=personal:mi-proyecto,servidor-audio=empresa:servidor")
	if err != nil || !strings.Contains(out, "0 nuevas, 11 ya importadas") {
		t.Fatalf("reimport: %v\n%s", err, out)
	}
}

func TestMemImportEngramErrores(t *testing.T) {
	home, _ := daemonMemoria(t)
	noJSON := filepath.Join(t.TempDir(), "x.txt")
	if err := os.WriteFile(noJSON, []byte("hola"), 0o600); err != nil {
		t.Fatal(err)
	}
	ajeno := filepath.Join(t.TempDir(), "ajeno.json")
	if err := os.WriteFile(ajeno, []byte(`{"a":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for nombre, c := range map[string]struct {
		args []string
		msg  string
	}{
		"sin --map":        {[]string{"mem", "import", "engram", fixtureEngram}, "map"},
		"mapa mal escrito": {[]string{"mem", "import", "engram", fixtureEngram, "--map", "mi-proyecto"}, "proyecto=workspace"},
		"no existe":        {[]string{"mem", "import", "engram", "/no/existe.json", "--map", "a=personal"}, "no such file"},
		"no es JSON":       {[]string{"mem", "import", "engram", noJSON, "--map", "a=personal"}, "no es JSON"},
		"no es un export":  {[]string{"mem", "import", "engram", ajeno, "--map", "a=personal"}, "no es un export de engram"},
		"workspace falta":  {[]string{"mem", "import", "engram", fixtureEngram, "--map", "mi-proyecto=nada"}, "nada"},
		"es una carpeta":   {[]string{"mem", "import", "engram", t.TempDir(), "--map", "a=personal"}, "carpeta"},
	} {
		out, err := correr(t, home, c.args...)
		if err == nil || !strings.Contains(err.Error()+out, c.msg) {
			t.Errorf("%s: err=%v out=%s", nombre, err, out)
		}
	}
}

func TestMemImportEngramEnviaMapaYExport(t *testing.T) {
	var cuerpo map[string]json.RawMessage
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/api/memoria/importar/engram" {
			t.Errorf("petición: %s %s", r.Method, r.URL.Path)
		}
		_ = json.NewDecoder(r.Body).Decode(&cuerpo)
		_, _ = w.Write([]byte(`{"simulacion":true,"observaciones":{"total":1},"sesiones":{},"prompts":{},"por_tipo":[],"sin_mapeo":[]}`))
	}))
	defer srv.Close()
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, "config.yaml"), []byte("host: h\nlisten: "+strings.TrimPrefix(srv.URL, "http://")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := correr(t, home, "mem", "import", "engram", fixtureEngram, "--map", "a=ws:repo,=ws2", "--dry-run"); err != nil {
		t.Fatal(err)
	}
	var mapa map[string]map[string]string
	if err := json.Unmarshal(cuerpo["mapa"], &mapa); err != nil || mapa["a"]["workspace"] != "ws" || mapa["a"]["repo"] != "repo" || mapa[""]["workspace"] != "ws2" {
		t.Fatalf("mapa enviado: %s (%v)", cuerpo["mapa"], err)
	}
	if string(cuerpo["simular"]) != "true" || !strings.Contains(string(cuerpo["exportacion"]), "observations") {
		t.Fatalf("cuerpo: %v", cuerpo)
	}
}

func TestInformeEngramImprimeLasOmitidas(t *testing.T) {
	var sb strings.Builder
	imprimirInformeEngram(&sb, memoria.InformeEngram{Sesiones: memoria.ConteoEngram{Total: 3, Nuevas: 1, Omitidas: 2}})
	if !strings.Contains(sb.String(), "2 omitidas (repetidas en el export o de una sesión que no es un import)") {
		t.Fatalf("falta la columna de omitidas:\n%s", sb.String())
	}
	sb.Reset()
	imprimirInformeEngram(&sb, memoria.InformeEngram{})
	if strings.Contains(sb.String(), "omitidas (repetidas") {
		t.Fatalf("sin omitidas no se dice nada:\n%s", sb.String())
	}
}

func TestMemContextoUsoDeExtremoAExtremo(t *testing.T) {
	home, tr := daemonMemoria(t)

	out, err := correr(t, home, "mem", "contexto-uso", "personal")
	if err != nil || !strings.Contains(out, `"personal"`) || !strings.Contains(out, "Todavía no se entregó ni se usó") {
		t.Fatalf("sin nada: %v\n%s", err, out)
	}

	r := &canal.Registro{Memoria: tr.Memoria}
	r.Entrega("personal", "s1", domain.BloqueEntorno, 40)
	r.Entrega("personal", "s2", domain.BloqueEntorno, 20)
	r.Uso("personal", "s1", domain.BloqueEntorno, domain.UsoHerramienta)
	r.Entrega("empresa", "s9", domain.BloqueMemoria, 99)

	out, err = correr(t, home, "mem", "contexto-uso", "personal", "--desde", "24h")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, quiero := range []string{"2 entregas (60 tokens) a 2 sesiones", "1 uso (herramienta 1)", "lo usaron 1 de 2", "memoria     sin entregas ni usos"} {
		if !strings.Contains(out, quiero) {
			t.Errorf("falta %q:\n%s", quiero, out)
		}
	}
	if strings.Contains(out, "99 tokens") {
		t.Errorf("lo de otro workspace no entra:\n%s", out)
	}

	out, err = correr(t, home, "mem", "contexto-uso", "personal", "--json", "--desde", "7d")
	var u canal.ResumenUso
	if err != nil || json.Unmarshal([]byte(out), &u) != nil || u.Workspace != "personal" || len(u.Bloques) != 4 || u.Bloques[0].Entregas != 2 {
		t.Fatalf("json: %v\n%s", err, out)
	}

	for nombre, c := range map[string]struct {
		args []string
		msg  string
	}{
		"sin workspace":         {[]string{"mem", "contexto-uso"}, "accepts 1 arg"},
		"workspace inexistente": {[]string{"mem", "contexto-uso", "nada"}, "workspace"},
		"desde inválido":        {[]string{"mem", "contexto-uso", "personal", "--desde", "ayer"}, "desde"},
	} {
		if out, err := correr(t, home, c.args...); err == nil || !strings.Contains(err.Error()+out, c.msg) {
			t.Errorf("%s: err=%v out=%s", nombre, err, out)
		}
	}
}
