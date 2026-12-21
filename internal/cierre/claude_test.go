package cierre

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/agente"
	"github.com/antoniojosev/amnesia/internal/domain"
)

// Los fixtures de testdata son salidas de `claude -p --output-format json
// --json-schema …`: claude_p_ok.json es una captura real (con Haiku) del
// prompt v2, con los ids de sesión anonimizados; el resto parte de ella con
// la variación que cada caso necesita (error de la API, esquema no aplicado,
// salida que no cumple el contrato, basura).

// claudeFalso es un `claude` de mentira: un script que guarda lo que recibe
// (argumentos y entrada) y responde con el fixture indicado. Con fixSonnet,
// responde ese fixture cuando se le pide --model sonnet.
type claudeFalso struct {
	Bin, Args, Stdin, Modelos string
	env                       []string
}

func nuevoClaudeFalso(t *testing.T, fixture, fixSonnet string) *claudeFalso {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("el claude falso es un script de sh")
	}
	dir := t.TempDir()
	c := &claudeFalso{Bin: filepath.Join(dir, "claude"), Args: filepath.Join(dir, "args"), Stdin: filepath.Join(dir, "stdin"), Modelos: filepath.Join(dir, "modelos")}
	script := `#!/bin/sh
cat > "$FAKE_STDIN"
printf '%s\n' "$@" > "$FAKE_ARGS"
modelo=""
while [ $# -gt 0 ]; do
  if [ "$1" = "--model" ]; then modelo="$2"; fi
  shift
done
echo "$modelo" >> "$FAKE_MODELOS"
if [ "$modelo" = "sonnet" ] && [ -n "$FAKE_SONNET" ]; then cat "$FAKE_SONNET"; else cat "$FAKE_FIXTURE"; fi
exit "${FAKE_EXIT:-0}"
`
	if err := os.WriteFile(c.Bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	abs := func(f string) string {
		if f == "" {
			return ""
		}
		p, err := filepath.Abs(filepath.Join("testdata", f))
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	c.env = []string{"PATH=" + os.Getenv("PATH"), "FAKE_STDIN=" + c.Stdin, "FAKE_ARGS=" + c.Args, "FAKE_MODELOS=" + c.Modelos,
		"FAKE_FIXTURE=" + abs(fixture), "FAKE_SONNET=" + abs(fixSonnet)}
	return c
}

func (c *claudeFalso) ejecutor() Claude { return Claude{Binario: c.Bin, Timeout: 30 * time.Second} }

func (c *claudeFalso) leer(t *testing.T, ruta string) string {
	t.Helper()
	b, err := os.ReadFile(ruta)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func entradaDePrueba(c *claudeFalso, modelo string) Entrada {
	return Entrada{
		Repo: "catalogo", Turnos: "## Turno 1\nPersona: monta el webhook", Temas: []string{"pagos/webhook"}, Hilos: []string{"h1: checkout"},
		Diff: "+func ValidarFirma() {}", UltimoMsg: "Listo.", Modelo: modelo, Env: c.env,
	}
}

func TestClaudeLeeLaSalidaRealConEsquema(t *testing.T) {
	c := nuevoClaudeFalso(t, "claude_p_ok.json", "")
	res, err := c.ejecutor().Ejecutar(context.Background(), entradaDePrueba(c, "haiku"))
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Decisiones) != 2 || res.Decisiones[1].Tema != "nuevo:pagos/reintentos" || res.Decisiones[0].Tema != "pagos/webhook" {
		t.Fatalf("decisiones con tema: %+v", res.Decisiones)
	}
	if len(res.Convenciones) != 1 || res.Convenciones[0].Tema != "nuevo:pagos/montos" || len(res.Problemas) != 1 || !strings.Contains(res.Resumen, "webhook de pagos") {
		t.Fatalf("resultado: %+v", res)
	}
	// Cómo se lanza: sin herramientas, sin guardar sesión, con el esquema v2 y el modelo pedido.
	args := c.leer(t, c.Args)
	for _, quiero := range []string{"-p\n", "--tools\n\n", "--no-session-persistence\n", "--output-format\njson\n", "--json-schema\n", "--model\nhaiku\n", "--setting-sources\n\n--strict-mcp-config\n", `"convenciones"`} {
		if !strings.Contains(args, quiero) {
			t.Errorf("falta %q en los argumentos:\n%s", quiero, args)
		}
	}
	// Lo que recibe por la entrada estándar: prompt v2 y las secciones.
	in := c.leer(t, c.Stdin)
	for _, quiero := range []string{"worker de cierre", "<conversacion>\n## Turno 1", "pagos/webhook\n</temas_del_workspace>", "h1: checkout", "(esta sesión no tiene tarjeta)", "<diff>\n+func ValidarFirma"} {
		if !strings.Contains(in, quiero) {
			t.Errorf("falta %q en la entrada", quiero)
		}
	}
	if err := res.Validar(); err != nil {
		t.Fatalf("la captura real cumple el contrato: %v", err)
	}
}

func TestClaudeSinEsquemaAplicadoLeeElTextoConCerca(t *testing.T) {
	c := nuevoClaudeFalso(t, "claude_p_texto.json", "")
	res, err := c.ejecutor().Ejecutar(context.Background(), entradaDePrueba(c, ""))
	if err != nil || len(res.Decisiones) != 2 {
		t.Fatalf("texto: %+v %v", res, err)
	}
	if strings.Contains(c.leer(t, c.Args), "--model") {
		t.Error("sin modelo no se pasa --model")
	}
}

func TestClaudeErroresDeLaSalida(t *testing.T) {
	for _, c := range []struct {
		fixture string
		exit    string
		quiero  string
	}{
		{"claude_p_error.json", "", "529"},
		{"claude_p_invalido.json", "", "no cumple el esquema"},
		{"claude_p_basura.txt", "", "no es JSON"},
		{"claude_p_error.json", "3", "claude -p"},
		{"claude_p_error.json", "", "AMNESIA_CLOSING_USER_CONTEXT"}, // pista del modo aislado
	} {
		f := nuevoClaudeFalso(t, c.fixture, "")
		if c.exit != "" {
			f.env = append(f.env, "FAKE_EXIT="+c.exit)
		}
		_, err := f.ejecutor().Ejecutar(context.Background(), entradaDePrueba(f, "haiku"))
		if err == nil || !strings.Contains(err.Error(), c.quiero) {
			t.Errorf("%s (exit %q): quería un error con %q, obtuve %v", c.fixture, c.exit, c.quiero, err)
		}
	}
}

// El schema.json v2 y el contrato de Resultado cuentan lo mismo, y la captura
// real lo cumple (comprobación estructural: lo exige el esquema y lo trae la salida).
func TestSchemaV2(t *testing.T) {
	var esq struct {
		Required   []string                   `json:"required"`
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal([]byte(esquemaCierre), &esq); err != nil {
		t.Fatalf("schema.json no es JSON: %v", err)
	}
	obligatorios := map[string]bool{}
	for _, r := range esq.Required {
		obligatorios[r] = true
	}
	for _, k := range []string{"bitacora", "decisiones", "convenciones", "problemas", "casillas_cumplidas", "resumen"} {
		if !obligatorios[k] || esq.Properties[k] == nil {
			t.Errorf("%q debe ser propiedad obligatoria", k)
		}
	}
	if esq.Properties["hilo_sugerido"] == nil || obligatorios["hilo_sugerido"] {
		t.Error("hilo_sugerido existe y es opcional")
	}
	var dec struct {
		Items struct {
			Required []string `json:"required"`
		} `json:"items"`
	}
	_ = json.Unmarshal(esq.Properties["decisiones"], &dec)
	if got := strings.Join(dec.Items.Required, ","); got != "que,por_que,tema,alternativas" {
		t.Errorf("cada decisión exige su tema: %s", got)
	}
	var conv struct {
		Items struct {
			Required []string `json:"required"`
		} `json:"items"`
	}
	_ = json.Unmarshal(esq.Properties["convenciones"], &conv)
	if got := strings.Join(conv.Items.Required, ","); got != "regla,tema" {
		t.Errorf("cada convención exige su tema: %s", got)
	}

	b, err := os.ReadFile(filepath.Join("testdata", "claude_p_ok.json"))
	if err != nil {
		t.Fatal(err)
	}
	var sobre struct {
		Salida map[string]json.RawMessage `json:"structured_output"`
	}
	if err := json.Unmarshal(b, &sobre); err != nil {
		t.Fatal(err)
	}
	for k := range obligatorios {
		if sobre.Salida[k] == nil {
			t.Errorf("la captura real no trae %q", k)
		}
	}
	for k := range sobre.Salida {
		if esq.Properties[k] == nil {
			t.Errorf("la captura real trae %q, que el esquema no declara", k)
		}
	}
}

// De punta a punta con el claude falso: una sesión sin tarjeta cuyo cierre con
// Haiku no cumple el contrato (decisiones sin tema) escala a Sonnet en el tercer
// intento y termina con resumen y decisiones con tema.
func TestCierreDePuntaAPuntaConClaudeFalsoEscalaASonnet(t *testing.T) {
	c := nuevoClaudeFalso(t, "claude_p_invalido.json", "claude_p_ok.json")
	w, _, reg, _ := montar(t, nil)
	w.Ejecutor = c.ejecutor()
	w.Fuente = fuenteConEnv{env: c.env}
	sesionEnMemoria(t, w, domain.Sesion{ID: "libre", Workspace: "personal", Repo: "catalogo"}, "monta el webhook de pagos", "añade reintentos")
	registrarEn(reg, agente.Sesion{ID: "libre", Workspace: "personal", Repo: "catalogo"}, agente.Terminada)
	s, _ := reg.Obtener("libre")
	w.AlParar(s)

	for i := 0; i < 3; i++ {
		ts, _ := w.Cola.Tomar(time.Now().Add(time.Hour*time.Duration(i+1)), 1)
		if len(ts) != 1 {
			t.Fatalf("intento %d: sin trabajo", i+1)
		}
		w.procesar(context.Background(), ts[0])
	}
	if got := strings.Join(strings.Fields(c.leer(t, c.Modelos)), ","); got != "haiku,haiku,sonnet" {
		t.Fatalf("modelos de los tres intentos: %s", got)
	}
	if !strings.Contains(c.leer(t, c.Stdin), "## Turno 2\nPersona: añade reintentos") {
		t.Errorf("el modelo recibió la conversación de la sesión:\n%s", c.leer(t, c.Stdin))
	}
	o := obsDeSesion(t, w, "personal", "libre")
	if len(o[domain.ObsResumenSesion]) != 1 || len(o[domain.ObsDecision]) != 2 || len(o[domain.ObsConvencion]) != 1 || len(o[domain.ObsProblema]) != 1 {
		t.Fatalf("observaciones: %v", cuenta(o))
	}
	for _, d := range o[domain.ObsDecision] {
		if d.Tema == "" || strings.HasPrefix(d.Tema, "nuevo:") {
			t.Errorf("decisión con tema normalizado: %+v", d)
		}
	}
	mem, _ := w.Memoria.Almacenes.De("personal")
	if x, _ := mem.Sesion(context.Background(), "libre"); x.Cierre != domain.CierreHecho || !strings.Contains(x.Resumen, "webhook de pagos") {
		t.Fatalf("sesión: %q %q", x.Cierre, x.Resumen)
	}
}

// fuenteConEnv es la fuente falsa con el entorno que necesita el claude falso.
type fuenteConEnv struct {
	fuenteFalsa
	env []string
}

func (f fuenteConEnv) Entorno(workspace, tablero, worktree string) (string, []string, string, error) {
	ws, _, modelo, err := f.fuenteFalsa.Entorno(workspace, tablero, worktree)
	return ws, f.env, modelo, err
}
