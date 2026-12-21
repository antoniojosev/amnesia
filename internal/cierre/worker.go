package cierre

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/antoniojosev/amnesia/internal/binario"

	"github.com/antoniojosev/amnesia/internal/adapters/memstore"
	"github.com/antoniojosev/amnesia/internal/agente"
	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/memoria"
	"github.com/antoniojosev/amnesia/internal/sensor"
)

//go:embed prompt.md
var promptCierre string

//go:embed schema.json
var esquemaCierre string

// Topes de lo que se manda al modelo.
const (
	MaxDiff   = 60 << 10 // bytes del diff
	MaxTurnos = 40 << 10 // bytes de la conversación resumida (memoria.ResumirTurnos)
	MaxHilos  = 20       // hilos abiertos que se ofrecen para sugerir
	MaxTemas  = 100      // claves de tema que se ofrecen para elegir
)

// Reintentos: los dos primeros intentos corren con el modelo del workspace
// (Haiku por defecto) y el tercero escala a Sonnet. Ver ModeloIntento.
const (
	IntentoEscalado = 3
	ModeloEscalado  = "sonnet"
)

// ModeloIntento elige el modelo del intento número intento (desde 1): el
// configurado, y en el tercero Sonnet si el configurado es Haiku (o no hay
// ninguno). Un modelo configurado más potente que Haiku no se rebaja.
func ModeloIntento(base string, intento int) string {
	if intento < IntentoEscalado {
		return base
	}
	if base == "" || strings.Contains(strings.ToLower(base), "haiku") {
		return ModeloEscalado
	}
	return base
}

// Entrada es lo que recibe el modelo.
type Entrada struct {
	Repo      string   // repo donde se trabajó (vacío si no se sabe)
	Tarjeta   string   // texto con casillas numeradas desde 1; vacío si la sesión no tiene tarjeta
	Turnos    string   // la conversación resumida (memoria.ResumirTurnos, hasta MaxTurnos)
	Temas     []string // claves de tema del workspace, para que el modelo elija una
	Hilos     []string // hilos abiertos del repo, «id: nombre», para sugerir uno
	Diff      string
	UltimoMsg string
	Modelo    string
	Env       []string // entorno del workspace (CLAUDE_CONFIG_DIR, etc.)
}

// Decision es una decisión técnica con el tema que la identifica.
type Decision struct {
	Que          string   `json:"que"`
	PorQue       string   `json:"por_que"`
	Tema         string   `json:"tema"` // clave existente o «nuevo:<clave>»
	Alternativas []string `json:"alternativas"`
}

// Convencion es una regla de trabajo del repo que quedó establecida.
type Convencion struct {
	Regla string `json:"regla"`
	Tema  string `json:"tema"`
}

// Resultado es la salida validada por el esquema (schema.json, v2).
type Resultado struct {
	Bitacora          []string     `json:"bitacora"`
	Decisiones        []Decision   `json:"decisiones"`
	Convenciones      []Convencion `json:"convenciones"`
	Problemas         []string     `json:"problemas"`
	CasillasCumplidas []int        `json:"casillas_cumplidas"`
	Resumen           string       `json:"resumen"`
	HiloSugerido      string       `json:"hilo_sugerido,omitempty"`
}

const prefijoTemaNuevo = "nuevo:"

// TemaDeCierre deja la clave de tema que dio el modelo en su forma canónica:
// sin el prefijo «nuevo:» y normalizada (minúsculas, «/» sin espacios).
func TemaDeCierre(t string) string {
	t = strings.TrimSpace(t)
	if len(t) >= len(prefijoTemaNuevo) && strings.EqualFold(t[:len(prefijoTemaNuevo)], prefijoTemaNuevo) {
		t = t[len(prefijoTemaNuevo):]
	}
	return domain.NormalizarTema(t)
}

// Validar comprueba lo que el esquema JSON no puede: el resumen no vacío, cada
// decisión y convención con un tema usable, y que dentro del cierre no se repita
// un tema entre las decisiones ni entre las convenciones. Esto último importa
// porque la memoria deja vigente una sola observación por tema, tipo y repo: la
// segunda con el mismo tema reemplazaría en silencio a la primera y se perdería
// una decisión. Una salida que no valida se reintenta (y el tercer intento
// escala de modelo).
func (r Resultado) Validar() error {
	if strings.TrimSpace(r.Resumen) == "" {
		return errors.New("falta el resumen")
	}
	tema := func(donde, t string) (string, error) {
		c := TemaDeCierre(t)
		if c == "" {
			return "", fmt.Errorf("%s sin tema", donde)
		}
		if utf8.RuneCountInString(c) > memoria.MaxTema {
			return "", fmt.Errorf("%s con un tema de más de %d caracteres", donde, memoria.MaxTema)
		}
		return c, nil
	}
	// repetido recuerda el primer elemento (1-based) que usó cada tema.
	repetido := func(vistos map[string]int, nombre string, i int, c string) error {
		if previo, ok := vistos[c]; ok {
			return fmt.Errorf("la %s %d repite el tema %q de la %s %d: dentro de un cierre cada una lleva un tema distinto", nombre, i, c, nombre, previo)
		}
		vistos[c] = i
		return nil
	}
	decisiones, convenciones := map[string]int{}, map[string]int{}
	for i, d := range r.Decisiones {
		if strings.TrimSpace(d.Que) == "" {
			continue // se ignora al aplicar
		}
		c, err := tema(fmt.Sprintf("la decisión %d", i+1), d.Tema)
		if err != nil {
			return err
		}
		if strings.TrimSpace(d.PorQue) == "" {
			continue // tampoco se aplica, así que no pisa a ninguna
		}
		if err := repetido(decisiones, "decisión", i+1, c); err != nil {
			return err
		}
	}
	for i, cv := range r.Convenciones {
		if strings.TrimSpace(cv.Regla) == "" {
			continue
		}
		c, err := tema(fmt.Sprintf("la convención %d", i+1), cv.Tema)
		if err != nil {
			return err
		}
		if err := repetido(convenciones, "convención", i+1, c); err != nil {
			return err
		}
	}
	return nil
}

// Ejecutor corre el modelo. El real es Claude; en tests, uno falso.
type Ejecutor interface {
	Ejecutar(ctx context.Context, e Entrada) (Resultado, error)
}

// Claude ejecuta `claude -p` sin herramientas, sin guardar sesión y con esquema JSON.
//
// Por omisión corre aislado del contexto del usuario (--setting-sources "" y
// --strict-mcp-config): sin su CLAUDE.md y memoria, plugins, skills, hooks ni
// servidores MCP. El cierre solo necesita su propio prompt, y cargar ese
// contexto lo encarece unas cien veces: con la misma entrada pasó de ≈ $0,14
// (142 k tokens de caché) a ≈ $0,001 (4 k) en Haiku (medido en M1.5). La autenticación (login o clave) no depende
// de los settings. Quien configure el acceso a Claude (proveedor, URL base,
// apiKeyHelper) desde settings.json necesita ConContextoDeUsuario.
type Claude struct {
	Binario string // "claude" por defecto
	Timeout time.Duration
	// ConContextoDeUsuario carga los settings y los servidores MCP del usuario
	// (el comportamiento por omisión de `claude`). Cuesta bastante más por cierre.
	ConContextoDeUsuario bool
}

func (c Claude) Ejecutar(ctx context.Context, e Entrada) (Resultado, error) {
	bin := c.Binario
	if bin == "" {
		bin = "claude"
	}
	if c.Timeout == 0 {
		c.Timeout = 3 * time.Minute
	}
	ctx, cancel := context.WithTimeout(ctx, c.Timeout)
	defer cancel()
	args := []string{"-p", "--tools", "", "--no-session-persistence", "--output-format", "json", "--json-schema", esquemaCierre}
	if !c.ConContextoDeUsuario {
		args = append(args, "--setting-sources", "", "--strict-mcp-config")
	}
	if e.Modelo != "" {
		args = append(args, "--model", e.Modelo)
	}
	cmd := exec.CommandContext(ctx, binario.Buscar(bin, e.Env), args...)
	cmd.Dir = os.TempDir() // fuera del repo: no carga su CLAUDE.md
	cmd.Env = e.Env
	cmd.Stdin = strings.NewReader(componer(e))
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	if err := cmd.Run(); err != nil {
		return Resultado{}, fmt.Errorf("claude -p: %w: %s%s", err, recortar(errOut.String()+out.String(), 400), c.pista())
	}
	var r struct {
		IsError          bool            `json:"is_error"`
		Result           string          `json:"result"`
		StructuredOutput json.RawMessage `json:"structured_output"`
	}
	if err := json.Unmarshal(out.Bytes(), &r); err != nil {
		return Resultado{}, fmt.Errorf("salida de claude no es JSON: %w", err)
	}
	if r.IsError {
		return Resultado{}, fmt.Errorf("claude devolvió error: %s%s", recortar(r.Result, 400), c.pista())
	}
	raw := r.StructuredOutput
	if len(raw) == 0 || string(raw) == "null" {
		raw = json.RawMessage(r.Result) // sin esquema aplicado: el texto debe ser el JSON
	}
	var res Resultado
	if err := json.Unmarshal(sinCercado(raw), &res); err != nil {
		return Resultado{}, fmt.Errorf("el cierre no cumple el esquema: %w", err)
	}
	if err := res.Validar(); err != nil {
		return Resultado{}, fmt.Errorf("el cierre no cumple el esquema: %w", err)
	}
	return res, nil
}

// pista orienta ante un fallo de `claude -p` cuando corre aislado: si el acceso
// a Claude (proveedor, URL base, apiKeyHelper) se configura en el settings.json
// del CLAUDE_CONFIG_DIR del workspace, el aislamiento lo oculta y el cierre
// falla en cada intento. El interruptor es del daemon, no por workspace.
func (c Claude) pista() string {
	if c.ConContextoDeUsuario {
		return ""
	}
	return " (el cierre corre aislado de los settings del usuario; si el acceso a Claude se configura en su settings.json, arranca el daemon con AMNESIA_CLOSING_USER_CONTEXT=1)"
}

// sinCercado quita el bloque ```json … ``` con que un modelo a veces envuelve
// el texto cuando no se aplicó el esquema.
func sinCercado(raw json.RawMessage) []byte {
	t := bytes.TrimSpace(raw)
	if !bytes.HasPrefix(t, []byte("```")) {
		return t
	}
	if i := bytes.IndexByte(t, '\n'); i >= 0 {
		t = t[i+1:]
	}
	return bytes.TrimSpace(bytes.TrimSuffix(bytes.TrimSpace(t), []byte("```")))
}

func componer(e Entrada) string {
	var b strings.Builder
	b.WriteString(promptCierre)
	b.WriteString("\n\n<repo>\n" + e.Repo + "\n</repo>\n")
	b.WriteString("\n<tarjeta>\n")
	if strings.TrimSpace(e.Tarjeta) == "" {
		b.WriteString("(esta sesión no tiene tarjeta)")
	} else {
		b.WriteString(e.Tarjeta)
	}
	b.WriteString("\n</tarjeta>\n\n<temas_del_workspace>\n")
	b.WriteString(strings.Join(e.Temas, "\n"))
	b.WriteString("\n</temas_del_workspace>\n\n<hilos_abiertos>\n")
	b.WriteString(strings.Join(e.Hilos, "\n"))
	b.WriteString("\n</hilos_abiertos>\n\n<conversacion>\n")
	b.WriteString(e.Turnos)
	b.WriteString("\n</conversacion>\n\n<diff>\n")
	b.WriteString(e.Diff)
	b.WriteString("\n</diff>\n\n<ultima_respuesta_del_asistente>\n")
	b.WriteString(e.UltimoMsg)
	b.WriteString("\n</ultima_respuesta_del_asistente>\n")
	return b.String()
}

// Fuente da lo que el worker necesita del resto del daemon.
type Fuente interface {
	// Entorno devuelve el nombre del workspace de la sesión, su entorno de
	// proceso y el modelo de cierre. Se identifica por workspace; con él vacío
	// (un trabajo encolado antes del cierre v2) se deduce del tablero.
	Entorno(workspace, tablero, worktree string) (nombre string, env []string, modelo string, err error)
	// Diff devuelve el diff de la sesión en ese worktree (commits sobre la base + cambios sin commitear).
	Diff(ctx context.Context, worktree, base string) (string, error)
}

// Worker consume la cola.
type Worker struct {
	Cola *Cola
	Svc  *app.Servicio
	// Memoria es donde se escribe el cierre: observaciones (autor «cierre») y
	// estado del cierre de la sesión. Con tarjeta, su Reflejo copia al tablero.
	Memoria     *memoria.Servicio
	Sesiones    *agente.Registro
	Ejecutor    Ejecutor
	Fuente      Fuente
	Log         *slog.Logger
	Debounce    time.Duration // espera tras Stop antes de cerrar (por defecto 2 min)
	Intervalo   time.Duration // cada cuánto mira la cola (por defecto 5 s)
	MaxIntentos int           // por defecto 3
	// MaxIntentosTablero acota los reintentos cuando la memoria ya tiene el
	// cierre y solo falta el tablero (por defecto 8, con espera creciente).
	MaxIntentosTablero int
}

// AlParar se engancha al receptor de hooks (Stop y SessionEnd) y encola el
// cierre de la sesión cuando tocó código, o cuando terminó con conversación y
// aún sin cierre (una sesión sin tarjeta que solo habló también deja resumen).
func (w *Worker) AlParar(s agente.Sesion) {
	if !s.Tocado && !w.cerrarAlTerminar(s) {
		return
	}
	cuando := time.Now().Add(w.debounce())
	if s.Estado == agente.Terminada {
		cuando = time.Now()
	}
	t := Trabajo{Sesion: s.ID, Workspace: s.Workspace, Repo: s.Repo, Hilo: s.Hilo, Tablero: s.Tablero, Tarjeta: s.Tarjeta, Worktree: s.Worktree, UltimoMsg: s.UltimoMsg}
	if err := w.Cola.Encolar(t, cuando); err != nil {
		w.Log.Error("encolar cierre", "sesion", s.ID, "err", err)
		return
	}
	w.Sesiones.Actualizar(s.ID, func(x *agente.Sesion) { x.Tocado = false })
	w.fijarCierre(context.Background(), s.Workspace, s.ID, domain.CierrePendiente, "")
}

// cerrarAlTerminar dice si una sesión terminada, que no tocó código, merece cierre.
func (w *Worker) cerrarAlTerminar(s agente.Sesion) bool {
	if s.Estado != agente.Terminada || s.Workspace == "" || w.Memoria == nil {
		return false
	}
	ok, err := w.Memoria.ParaCerrar(context.Background(), s.Workspace, s.ID)
	if err != nil {
		w.Log.Warn("mirar si la sesión espera cierre", "sesion", s.ID, "err", err)
	}
	return ok
}

// fijarCierre anota el estado del cierre en la sesión de la memoria. Es un
// aviso para la Mesa: si falla se registra y no detiene el cierre.
func (w *Worker) fijarCierre(ctx context.Context, workspace, sesion string, estado domain.EstadoCierre, resumen string) {
	if w.Memoria == nil || workspace == "" {
		return
	}
	if err := w.Memoria.FijarCierre(ctx, workspace, sesion, estado, sensor.TacharConocidos(resumen)); err != nil {
		w.Log.Warn("anotar el estado del cierre", "sesion", sesion, "err", err)
	}
}

func (w *Worker) debounce() time.Duration {
	if w.Debounce > 0 {
		return w.Debounce
	}
	return 2 * time.Minute
}

// Correr procesa la cola hasta que ctx acabe. Un cierre a la vez: es barato y
// evita competir con el trabajo del usuario.
func (w *Worker) Correr(ctx context.Context) {
	iv := w.Intervalo
	if iv == 0 {
		iv = 5 * time.Second
	}
	for {
		trabajos, err := w.Cola.Tomar(time.Now(), 1)
		if err != nil {
			w.Log.Error("tomar cierres", "err", err)
		}
		for _, t := range trabajos {
			w.procesar(ctx, t)
		}
		if len(trabajos) == 0 && !esperar(ctx, iv) {
			return
		}
		if ctx.Err() != nil {
			return
		}
	}
}

// Lanzar arranca Correr en segundo plano y devuelve la función con la que se
// para: cancela el worker y espera hasta espera a que termine el cierre en curso
// (un claude -p a medias, escribiendo en la memoria). El daemon la llama antes de
// cerrar la memoria y la cola; si no, ese cierre fallaría con «database is
// closed». Devuelve false si el worker no paró a tiempo: su cierre queda en la
// cola y se reintenta en el siguiente arranque. Es seguro llamarla más de una vez.
func (w *Worker) Lanzar(ctx context.Context) (parar func(espera time.Duration) bool) {
	ctx, cancelar := context.WithCancel(ctx)
	hecho := make(chan struct{})
	go func() {
		defer close(hecho)
		w.Correr(ctx)
	}()
	return func(espera time.Duration) bool {
		cancelar()
		t := time.NewTimer(espera)
		defer t.Stop()
		select {
		case <-hecho:
			return true
		case <-t.C:
			w.Log.Warn("el worker de cierre no paró a tiempo; su cierre sigue en la cola", "espera", espera)
			return false
		}
	}
}

// errTablero marca un fallo del tablero (el workspace ya no existe, la tarjeta no
// se lee porque el hub no contesta o se borró, casillas, reflejo, registro del
// cierre): no es culpa del modelo ni gasta
// sus intentos. Con la memoria completa (sinMemoria falso) lo único que falta es
// pasarlo al tablero y se reintenta sin volver a llamar al modelo; si falló antes
// de escribir nada (sinMemoria), al agotarse los reintentos el cierre sí falló.
type errTablero struct {
	err        error
	sinMemoria bool
}

func (e errTablero) Error() string { return "tablero: " + e.err.Error() }
func (e errTablero) Unwrap() error { return e.err }

// Reintentos del tablero: una caída del hub no es culpa del modelo ni gasta sus
// intentos. Se reintenta con espera creciente (1, 2, 4… hasta 60 min).
const maxIntentosTablero = 8

func esperaTablero(intento int) time.Duration {
	d := time.Minute << min(max(intento-1, 0), 6)
	return min(d, time.Hour)
}

func (w *Worker) procesar(ctx context.Context, t Trabajo) {
	err := w.cerrar(ctx, t)
	maxI := w.MaxIntentos
	if maxI == 0 {
		maxI = 3
	}
	maxT := w.MaxIntentosTablero
	if maxT == 0 {
		maxT = maxIntentosTablero
	}
	var soloTablero errTablero
	switch {
	case err == nil:
		_ = w.Cola.Terminar(t.ID, Hecho, "")
		w.armarRelevo(ctx, t)
		w.recerrarSiSiguioConversando(t)
	case ctx.Err() != nil:
		// El daemon se apaga en medio del cierre: lo que falló no es culpa del
		// modelo ni del tablero, así que no gasta un intento. Queda pendiente y se
		// reintenta al arrancar (la cola es persistente).
		_ = w.Cola.Reprogramar(t.ID, time.Now(), "", false)
	case errors.Is(err, ErrSesionActiva):
		_ = w.Cola.Reprogramar(t.ID, time.Now().Add(w.debounce()), "", false)
	case errors.As(err, &soloTablero) && t.IntentosTablero+1 < maxT:
		w.Log.Warn("el cierre está en la memoria; falta pasarlo al tablero, reintento", "sesion", t.Sesion, "intento", t.IntentosTablero+1, "err", err)
		_ = w.Cola.ReprogramarTablero(t.ID, time.Now().Add(esperaTablero(t.IntentosTablero+1)), err.Error())
	case errors.As(err, &soloTablero) && soloTablero.sinMemoria:
		w.cierreFallido(ctx, t, err) // el tablero falló y no se llegó a escribir nada
	case errors.As(err, &soloTablero):
		// La memoria tiene el cierre completo (y la sesión figura como hecha): no es un
		// cierre fallido. Queda sin reflejar en la tarjeta lo que el tablero no aceptó.
		w.Log.Error("el cierre está en la memoria pero el tablero no lo aceptó", "sesion", t.Sesion, "tarjeta", t.Tarjeta, "err", err)
		_ = w.Cola.Terminar(t.ID, Fallido, err.Error())
	case t.Intentos+1 < maxI:
		w.Log.Warn("cierre fallido, reintento", "sesion", t.Sesion, "intento", t.Intentos+1, "err", err)
		_ = w.Cola.Reprogramar(t.ID, time.Now().Add(time.Duration(t.Intentos+1)*time.Minute), err.Error(), true)
	default:
		w.cierreFallido(ctx, t, err)
	}
}

// cierreFallido da el cierre por fallido: la memoria no tiene el resumen, así que
// la sesión y la tarjeta lo anotan. Nunca con un resultado ya aplicado: la
// memoria lo tiene completo y lo que falla es solo el tablero.
func (w *Worker) cierreFallido(ctx context.Context, t Trabajo, err error) {
	w.Log.Error("cierre fallido definitivamente", "sesion", t.Sesion, "err", err)
	_ = w.Cola.Terminar(t.ID, Fallido, err.Error())
	if t.Aplicado != nil {
		return
	}
	w.fijarCierre(ctx, t.Workspace, t.Sesion, domain.CierreFallido, "")
	if t.Tarjeta != "" {
		_ = w.Svc.RegistrarCierre(ctx, t.Tablero, t.Tarjeta, autorCierre(t.Sesion), t.Sesion, false, recortar(err.Error(), 300))
	}
}

// recerrarSiSiguioConversando vuelve a encolar el cierre de una sesión terminada
// cuyo cierre reutilizó un resultado guardado (tras un fallo del tablero) y quedó
// atrás de la conversación: mientras esperaba, el aviso de que la sesión terminó
// se fundió con este mismo trabajo y no pidió otro cierre.
func (w *Worker) recerrarSiSiguioConversando(t Trabajo) {
	if t.Aplicado == nil {
		return
	}
	s, ok := w.Sesiones.Obtener(t.Sesion)
	if !ok || !w.cerrarAlTerminar(s) {
		return
	}
	nuevo := Trabajo{Sesion: s.ID, Workspace: s.Workspace, Repo: s.Repo, Hilo: s.Hilo, Tablero: s.Tablero, Tarjeta: s.Tarjeta, Worktree: s.Worktree, UltimoMsg: s.UltimoMsg}
	if err := w.Cola.Encolar(nuevo, time.Now()); err != nil {
		w.Log.Error("encolar el cierre de lo posterior", "sesion", s.ID, "err", err)
	}
}

func (w *Worker) cerrar(ctx context.Context, t Trabajo) error {
	if s, ok := w.Sesiones.Obtener(t.Sesion); ok && (s.Estado == agente.Trabajando || s.Estado == agente.TeNecesita) {
		return ErrSesionActiva
	}
	if w.Memoria == nil {
		return errors.New("el worker de cierre no tiene memoria donde escribir")
	}
	// Entorno (solo mira los workspaces en memoria; falla si el workspace se borró o
	// se renombró) y la tarjeta (esa sí es una consulta al hub) no dependen del
	// modelo: si fallan no es su culpa, y con un resultado ya aplicado la memoria
	// está completa (ver errTablero).
	ws, env, modelo, err := w.Fuente.Entorno(t.Workspace, t.Tablero, t.Worktree)
	if err != nil {
		return errTablero{err, t.Aplicado == nil}
	}
	t.Workspace = ws // los trabajos viejos no traen workspace
	// El hilo pudo asignarse (o quitarse) después de encolar el cierre: manda la memoria.
	if h, ok, err := w.Memoria.HiloDeSesion(ctx, t.Workspace, t.Sesion); err != nil {
		w.Log.Warn("hilo actual de la sesión", "sesion", t.Sesion, "err", err)
	} else if ok {
		t.Hilo = h
	}
	var tj domain.Tarjeta
	base, texto := "", ""
	if t.Tarjeta != "" {
		if tj, err = w.Svc.Tarjeta(t.Tablero, t.Tarjeta); err != nil {
			return errTablero{err, t.Aplicado == nil}
		}
		base = app.BaseDeWorktree(tj, t.Worktree)
		texto = TextoTarjeta(tj)
	}
	// Los commits de la sesión entran a la memoria (y la tarjeta avanza) sin
	// depender del modelo ni de marcas en los mensajes. Es secundario al cierre:
	// un fallo se avisa y el cierre sigue. Es idempotente, así que un reintento
	// no duplica nada.
	w.registrarCommits(ctx, t, base)

	// Un intento anterior ya escribió el resultado en la memoria y solo falló el
	// tablero: se reutiliza, sin llamar al modelo (otra redacción duplicaría lo
	// guardado) ni escalar de modelo por un fallo que no es suyo.
	if t.Aplicado != nil {
		r := t.Aplicado.Resultado
		// Un aviso de fin de sesión pudo volver a marcar el cierre como pendiente mientras esperaba.
		w.fijarCierre(ctx, t.Workspace, t.Sesion, domain.CierreHecho, strings.TrimSpace(r.Resumen))
		// Si la primera anotación de hasta dónde llegó el resumen falló, sin ella
		// ParaCerrar daría el cierre por completo y se perdería lo posterior.
		w.marcarCubre(ctx, t, t.Aplicado.UltimoTurno)
		if err := w.aplicarTablero(ctx, t, tj, r, planear(tj, r).originales()); err != nil {
			return errTablero{err: err}
		}
		return nil
	}

	diff := ""
	if t.Worktree != "" {
		if diff, err = w.Fuente.Diff(ctx, t.Worktree, base); err != nil {
			return fmt.Errorf("diff: %w", err)
		}
	}
	turnos, ultimoTurno, err := w.Memoria.TurnosParaCierre(ctx, t.Workspace, t.Sesion, MaxTurnos)
	if err != nil {
		return fmt.Errorf("turnos: %w", err)
	}
	if strings.TrimSpace(diff) == "" && strings.TrimSpace(t.UltimoMsg) == "" && turnos == "" {
		w.fijarCierre(ctx, t.Workspace, t.Sesion, domain.CierreNinguno, "")
		return nil // nada que contar
	}
	if len(diff) > MaxDiff {
		diff = diff[:MaxDiff] + "\n…(diff recortado)"
	}
	temas, hilos, ofrecidos := w.ofertas(ctx, t)
	res, err := w.Ejecutor.Ejecutar(ctx, Entrada{
		Repo: t.Repo, Tarjeta: texto, Turnos: turnos, Temas: temas, Hilos: hilos,
		Diff: diff, UltimoMsg: t.UltimoMsg, Env: env,
		Modelo: ModeloIntento(modelo, t.Intentos+1),
	})
	if err != nil {
		return err
	}
	res = w.conTests(ctx, t, res)
	originales, err := w.aplicarMemoria(ctx, t, tj, res, ofrecidos)
	if err != nil {
		return err
	}
	// Hasta dónde llegó este resumen: si la sesión sigue después, al terminar se cierra otra vez.
	w.marcarCubre(ctx, t, ultimoTurno)
	// La memoria ya está completa: de aquí en adelante solo falta el tablero, y un
	// fallo suyo no debe volver a llamar al modelo.
	if t.Tarjeta != "" {
		if err := w.Cola.GuardarAplicado(t.ID, Aplicado{Resultado: res, UltimoTurno: ultimoTurno}); err != nil {
			w.Log.Warn("guardar el resultado aplicado; si el tablero falla se volverá a llamar al modelo", "sesion", t.Sesion, "err", err)
		}
	}
	if err := w.aplicarTablero(ctx, t, tj, res, originales); err != nil {
		return errTablero{err: err}
	}
	return nil
}

// conTests añade al final del resumen del cierre el resultado más reciente de
// los tests de la tarjeta («tests: 42 ok, 1 falló»), si amnesia los corrió (E2.5:
// amnesia env tests, POST …/entorno/tests). Lo escribe amnesia, no el modelo: es
// lo que dejó la observación de autor «tests» en la memoria, tal cual. Sin
// tarjeta, sin resultado o con la memoria sin responder, el resumen queda como
// lo dio el modelo; el cierre nunca falla por esto.
func (w *Worker) conTests(ctx context.Context, t Trabajo, r Resultado) Resultado {
	linea := w.ultimosTests(ctx, t)
	if linea == "" || strings.Contains(r.Resumen, linea) {
		return r
	}
	r.Resumen = strings.TrimSpace(r.Resumen) + "\n\n" + linea
	return r
}

// ultimosTests es el resumen del último resultado de tests de la tarjeta de la
// sesión (y de su repo, si la sesión lo tiene) corrido desde que la sesión
// empezó, o "" si no hay.
func (w *Worker) ultimosTests(ctx context.Context, t Trabajo) string {
	if t.Tarjeta == "" || t.Workspace == "" {
		return ""
	}
	// Solo valen los tests corridos desde que empezó la sesión: una tarjeta vive
	// días y el resultado de la semana pasada no es de este trabajo. Si la memoria
	// no conoce la sesión (no hay fecha de inicio que comparar) no se acota.
	var desde time.Time
	if inicio, ok, err := w.Memoria.InicioDeSesion(ctx, t.Workspace, t.Sesion); err != nil {
		w.Log.Warn("inicio de la sesión para acotar los tests del cierre", "sesion", t.Sesion, "err", err)
		return "" // sin saber desde cuándo valen, mejor no afirmar nada
	} else if ok {
		desde = inicio
	}
	rs, err := w.Memoria.Buscar(ctx, t.Workspace, memstore.Consulta{
		Tarjeta: t.Tarjeta, Repo: t.Repo, Autor: domain.AutorObsTests,
		Tipos: []domain.TipoObs{domain.ObsHecho}, Estados: []domain.EstadoObs{domain.ObsVigente},
		Desde: desde, Limite: 1,
	})
	if err != nil {
		w.Log.Warn("leer el último resultado de tests para el cierre", "sesion", t.Sesion, "tarjeta", t.Tarjeta, "err", err)
		return ""
	}
	if len(rs) == 0 || !strings.HasPrefix(rs[0].Observacion.Titulo, "tests: ") {
		return ""
	}
	return rs[0].Observacion.Titulo
}

// RegistradorCommits es lo que el worker pide a la Fuente (si la implementa)
// para registrar los commits de la sesión al cerrar.
type RegistradorCommits interface {
	RegistrarCommits(ctx context.Context, p memoria.PeticionCommits) error
}

// registrarCommits registra los commits de la sesión si la Fuente sabe hacerlo.
// base es la rama base de la tarjeta (vacía sin tarjeta).
func (w *Worker) registrarCommits(ctx context.Context, t Trabajo, base string) {
	r, ok := w.Fuente.(RegistradorCommits)
	// Sin carpeta de trabajo no hay de dónde leer commits: los de «desde que
	// empezó la sesión» serían de cualquiera.
	if !ok || t.Workspace == "" || t.Worktree == "" {
		return
	}
	err := r.RegistrarCommits(ctx, memoria.PeticionCommits{
		Workspace: t.Workspace, Sesion: t.Sesion, Dir: t.Worktree, Base: base,
		Repo: t.Repo, Hilo: t.Hilo, Tablero: t.Tablero, Tarjeta: t.Tarjeta,
	})
	if err != nil {
		w.Log.Warn("registrar los commits de la sesión", "sesion", t.Sesion, "err", err)
	}
}

// ArmadorRelevo es lo que el worker pide a la Fuente (si lo implementa) para
// dejar armado el relevo de la sesión que terminó: la hoja y su anexo.
type ArmadorRelevo interface {
	ArmarRelevoDeSesion(ctx context.Context, workspace, sesion string) error
}

// armarRelevo deja armado el relevo (hoja y anexo) cuando una sesión termina, con
// lo que el cierre acaba de escribir. Una sesión que sigue en marcha (un Stop
// entre mensajes) no lo arma: el relevo es para quien la siga. Es secundario al
// cierre: un fallo se avisa y no lo detiene.
func (w *Worker) armarRelevo(ctx context.Context, t Trabajo) {
	a, ok := w.Fuente.(ArmadorRelevo)
	if !ok || t.Workspace == "" {
		return
	}
	if s, ok := w.Sesiones.Obtener(t.Sesion); ok && s.Estado != agente.Terminada && s.Estado != agente.Fallo {
		return
	}
	if err := a.ArmarRelevoDeSesion(ctx, t.Workspace, t.Sesion); err != nil {
		w.Log.Warn("armar el relevo de la sesión", "sesion", t.Sesion, "err", err)
	}
}

// marcarCubre anota hasta qué turno llegó el resumen del cierre. Si falla solo se
// avisa: no detiene el cierre.
func (w *Worker) marcarCubre(ctx context.Context, t Trabajo, ultimoTurno int) {
	if t.Workspace == "" {
		return
	}
	if err := w.Memoria.MarcarCierreCubre(ctx, t.Workspace, t.Sesion, ultimoTurno); err != nil {
		w.Log.Warn("anotar hasta qué turno llegó el cierre", "sesion", t.Sesion, "err", err)
	}
}

// ofertas arma lo que se le ofrece al modelo para elegir: los temas del
// workspace y los hilos abiertos del repo (con sus ids, para validar la
// sugerencia). Si la memoria no los da, el cierre sigue sin ellos.
func (w *Worker) ofertas(ctx context.Context, t Trabajo) (temas, hilos []string, ids map[string]bool) {
	ids = map[string]bool{}
	if ts, err := w.Memoria.TemasDelWorkspace(ctx, t.Workspace); err != nil {
		w.Log.Warn("temas del workspace para el cierre", "workspace", t.Workspace, "err", err)
	} else {
		for _, x := range ts {
			if len(temas) == MaxTemas {
				break
			}
			if x.Descripcion != "" {
				temas = append(temas, x.Clave+" — "+x.Descripcion)
			} else {
				temas = append(temas, x.Clave)
			}
		}
	}
	if hs, err := w.Memoria.HilosAbiertos(ctx, t.Workspace, t.Repo); err != nil {
		w.Log.Warn("hilos abiertos para el cierre", "workspace", t.Workspace, "err", err)
	} else {
		for _, h := range hs {
			if len(hilos) == MaxHilos {
				break
			}
			if h.ID == t.Hilo { // el propio hilo de la sesión no es una alternativa
				continue
			}
			hilos = append(hilos, h.ID+": "+h.Nombre)
			ids[h.ID] = true
		}
	}
	return temas, hilos, ids
}

// obsPlan es una observación que el cierre quiere dejar en la memoria.
type obsPlan struct {
	tipo          domain.TipoObs
	tema          string
	titulo, texto string
	alternativas  []string
}

// clave identifica la observación como queda guardada: título y texto recortados
// al tope de la memoria. Un `que` de más de MaxTitulo caracteres, comparado
// entero, no se reconocería en el reintento.
func (p obsPlan) clave() string {
	return claveObs(p.tipo, memoria.TituloGuardado(p.titulo), memoria.TextoGuardado(p.texto))
}

type obsPlanes []obsPlan

// originales es lo que dio el modelo para cada observación, tal como se pasa a
// Observar (sin recortar y sin las alternativas añadidas): es lo que se refleja al tablero.
func (ps obsPlanes) originales() map[string]original {
	m := map[string]original{}
	for _, p := range ps {
		m[p.clave()] = original{titulo: p.titulo, texto: p.texto, alternativas: p.alternativas}
	}
	return m
}

// planear convierte el resultado del modelo en las observaciones a guardar,
// en orden, sin lo que la tarjeta ya registra. El resumen va al final: es lo
// que marca el cierre como completo. El título sale de la primera línea, a
// MaxTitulo-1 caracteres para que con la «…» quepa en el tope de la memoria
// sin recortarse otra vez (la clave de no-duplicado compara contra lo guardado).
func planear(tj domain.Tarjeta, r Resultado) obsPlanes {
	vistas := map[string]bool{} // lo que la tarjeta ya tiene
	for _, d := range tj.Decisiones {
		vistas[norm(d.Que)] = true
	}
	for _, p := range tj.Problemas {
		vistas[norm(p.Texto)] = true
	}
	var out obsPlanes
	conTitulo := func(tipo domain.TipoObs, txt string) {
		titulo, _ := domain.TituloDeTexto(txt, memoria.MaxTitulo-1)
		out = append(out, obsPlan{tipo: tipo, titulo: titulo, texto: txt})
	}
	for _, txt := range r.Bitacora {
		if strings.TrimSpace(txt) != "" {
			conTitulo(domain.ObsNota, txt)
		}
	}
	for _, d := range r.Decisiones {
		if vistas[norm(d.Que)] || strings.TrimSpace(d.Que) == "" || strings.TrimSpace(d.PorQue) == "" {
			continue
		}
		out = append(out, obsPlan{tipo: domain.ObsDecision, tema: d.Tema, titulo: d.Que, texto: d.PorQue, alternativas: d.Alternativas})
	}
	for _, c := range r.Convenciones {
		if strings.TrimSpace(c.Regla) == "" {
			continue
		}
		titulo, _ := domain.TituloDeTexto(c.Regla, memoria.MaxTitulo-1)
		out = append(out, obsPlan{tipo: domain.ObsConvencion, tema: c.Tema, titulo: titulo, texto: c.Regla})
	}
	for _, p := range r.Problemas {
		if vistas[norm(p)] || strings.TrimSpace(p) == "" {
			continue
		}
		conTitulo(domain.ObsProblema, p)
	}
	if resumen := strings.TrimSpace(r.Resumen); resumen != "" {
		conTitulo(domain.ObsResumenSesion, resumen)
	}
	return out
}

// aplicar escribe todo el cierre: la memoria y luego el tablero. Es la unión de
// aplicarMemoria y aplicarTablero; el worker las llama por separado para no
// repetir la memoria si solo falla el tablero.
func (w *Worker) aplicar(ctx context.Context, t Trabajo, tj domain.Tarjeta, r Resultado, hilosOfrecidos map[string]bool) error {
	originales, err := w.aplicarMemoria(ctx, t, tj, r, hilosOfrecidos)
	if err != nil {
		return err
	}
	return w.aplicarTablero(ctx, t, tj, r, originales)
}

// aplicarMemoria escribe el resultado en la memoria del workspace (autor
// «cierre») sin duplicar lo que ya está: ni lo que la tarjeta ya registra, ni
// lo que un intento anterior de este mismo cierre alcanzó a guardar. Si la
// sesión cuelga de una tarjeta, Observar intenta además reflejar al tablero;
// ese reflejo no se mira aquí (lo reintenta aplicarTablero). Al terminar, la
// sesión figura como cerrada: la memoria es la fuente, y el tablero se pone al
// día aparte. Devuelve lo que dio el modelo para cada observación.
func (w *Worker) aplicarMemoria(ctx context.Context, t Trabajo, tj domain.Tarjeta, r Resultado, hilosOfrecidos map[string]bool) (map[string]original, error) {
	previas, err := w.Memoria.Buscar(ctx, t.Workspace, memstore.Consulta{Sesion: t.Sesion, Autor: domain.AutorObsCierre, Limite: 1000})
	if err != nil {
		return nil, fmt.Errorf("leer lo ya guardado de la sesión: %w", err)
	}
	guardadas := map[string]bool{} // lo que ya escribió un intento anterior
	for _, p := range previas {
		guardadas[claveObs(p.Observacion.Tipo, p.Observacion.Titulo, p.Observacion.Texto)] = true
	}
	autor := autorCierre(t.Sesion)
	planes := planear(tj, r)
	for _, p := range planes {
		if guardadas[p.clave()] {
			continue
		}
		o := domain.Observacion{
			Workspace: t.Workspace, Autor: domain.AutorObsCierre, Tipo: p.tipo, Tema: TemaDeCierre(p.tema),
			Repo: t.Repo, Tarjeta: t.Tarjeta, Hilo: t.Hilo, Sesion: t.Sesion, Titulo: p.titulo, Texto: p.texto,
		}
		if _, err := w.Memoria.Observar(ctx, memoria.Peticion{Observacion: o, Tablero: t.Tablero, Autor: autor, Alternativas: p.alternativas}); err != nil {
			return nil, err
		}
	}
	sugerido := false
	// Una sesión sin hilo, o con el que se creó solo para ella, admite que se le
	// proponga uno.
	sinHilo := t.Hilo == ""
	if !sinHilo && t.Tarjeta == "" {
		if ok, err := w.Memoria.AdmiteSugerenciaDeHilo(ctx, t.Workspace, t.Sesion); err == nil {
			sinHilo = ok
		}
	}
	if h := strings.TrimSpace(r.HiloSugerido); h != "" && sinHilo && h != t.Hilo && hilosOfrecidos[h] {
		if err := w.Memoria.SugerirHilo(ctx, t.Workspace, t.Sesion, h); err != nil {
			w.Log.Warn("guardar el hilo sugerido", "sesion", t.Sesion, "hilo", h, "err", err)
		} else {
			sugerido = true
		}
	}
	w.fijarCierre(ctx, t.Workspace, t.Sesion, domain.CierreHecho, strings.TrimSpace(r.Resumen))
	// Sin sugerencia del modelo, se sugiere por coincidencia de términos con lo
	// que ya guardan los hilos abiertos del repo (FTS5, sin modelo). Va tras
	// fijarCierre: el resumen recién escrito es parte de lo que se compara.
	if sinHilo && !sugerido {
		if _, err := w.Memoria.SugerirHiloPorTerminos(ctx, t.Workspace, t.Sesion); err != nil && !errors.Is(err, memstore.ErrNoEncontrado) {
			w.Log.Warn("sugerir un hilo por términos", "sesion", t.Sesion, "err", err)
		}
	}
	return planes.originales(), nil
}

// aplicarTablero pasa el cierre a la tarjeta, si la sesión tiene una: marca las
// casillas cumplidas, refleja lo que la memoria guardó y el tablero aún no tiene
// (o falló antes), y publica el cierre. Es idempotente: lo ya hecho no se repite.
// Si falla, el worker lo reintenta con el mismo resultado, sin llamar al modelo.
func (w *Worker) aplicarTablero(ctx context.Context, t Trabajo, tj domain.Tarjeta, r Resultado, originales map[string]original) error {
	if t.Tarjeta == "" {
		return nil
	}
	autor := autorCierre(t.Sesion)
	if s, ok := tj.SpecVigente(); ok {
		for _, n := range r.CasillasCumplidas {
			if n >= 1 && n <= len(s.HechoCuando) && !s.HechoCuando[n-1].Marcada {
				if err := w.Svc.Casilla(ctx, t.Tablero, t.Tarjeta, autor, n-1, true); err != nil {
					return err
				}
			}
		}
	}
	if err := w.reflejarPendientes(ctx, t, originales); err != nil {
		return err
	}
	return w.Svc.RegistrarCierre(ctx, t.Tablero, t.Tarjeta, autor, t.Sesion, true, r.Resumen)
}

// original es lo que dio el modelo para una observación, tal como se pasó a Observar.
type original struct {
	titulo, texto string
	alternativas  []string
}

// reflejarPendientes copia al tablero de la tarjeta lo que escribió el cierre
// de esta sesión y aún no está reflejado: lo recién guardado cuyo reflejo
// falló y lo que un intento anterior dejó sin reflejar. Intenta todo y
// devuelve los fallos juntos, para que el cierre se reintente (lo ya reflejado
// no se vuelve a copiar).
func (w *Worker) reflejarPendientes(ctx context.Context, t Trabajo, originales map[string]original) error {
	guardadas, err := w.Memoria.Buscar(ctx, t.Workspace, memstore.Consulta{Sesion: t.Sesion, Autor: domain.AutorObsCierre, Limite: 1000})
	if err != nil {
		return fmt.Errorf("leer lo guardado para reflejarlo: %w", err)
	}
	var fallos []error
	for _, g := range guardadas {
		o, alternativas := g.Observacion, []string(nil)
		if x, ok := originales[claveObs(o.Tipo, o.Titulo, o.Texto)]; ok {
			o.Titulo, o.Texto, alternativas = x.titulo, x.texto, x.alternativas
		}
		if err := w.Memoria.ReflejarPendiente(ctx, o, t.Tablero, autorCierre(t.Sesion), alternativas); err != nil {
			w.Log.Warn("reflejar el cierre al tablero", "sesion", t.Sesion, "tarjeta", t.Tarjeta, "observacion", g.Observacion.ID, "err", err)
			fallos = append(fallos, err)
		}
	}
	if len(fallos) > 0 {
		return fmt.Errorf("reflejar %d observaciones del cierre a la tarjeta %s: %w", len(fallos), t.Tarjeta, errors.Join(fallos...))
	}
	return nil
}

// claveObs identifica una observación del cierre para no repetirla. El resumen
// se distingue por su texto (dos cierres de la misma sesión pueden empezar igual).
func claveObs(tipo domain.TipoObs, titulo, texto string) string {
	if tipo == domain.ObsResumenSesion {
		return string(tipo) + "|" + norm(texto)
	}
	return string(tipo) + "|" + norm(titulo)
}

// TextoTarjeta da la tarjeta al modelo con casillas numeradas desde 1 y lo ya registrado.
func TextoTarjeta(tj domain.Tarjeta) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s: %s\n", tj.ID, tj.Titulo)
	if s, ok := tj.SpecVigente(); ok {
		fmt.Fprintf(&b, "\nQué (spec v%d):\n%s\n\nHecho cuando:\n", s.Version, s.Que)
		for i, c := range s.HechoCuando {
			m := " "
			if c.Marcada {
				m = "x"
			}
			fmt.Fprintf(&b, "%d. [%s] %s\n", i+1, m, c.Texto)
		}
	}
	if len(tj.Decisiones) > 0 {
		b.WriteString("\nDecisiones ya registradas (no las repitas):\n")
		for _, d := range tj.Decisiones {
			fmt.Fprintf(&b, "- %s\n", d.Que)
		}
	}
	if len(tj.Problemas) > 0 {
		b.WriteString("\nProblemas ya registrados (no los repitas):\n")
		for _, p := range tj.Problemas {
			fmt.Fprintf(&b, "- %s\n", p.Texto)
		}
	}
	return b.String()
}

func autorCierre(sesion string) domain.Autor {
	return domain.Autor{Tipo: domain.AutorAgente, ID: "cierre:" + sesion}
}

func norm(s string) string { return strings.Join(strings.Fields(strings.ToLower(s)), " ") }

func recortar(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	for n > 0 && (s[n]&0xC0) == 0x80 {
		n--
	}
	return s[:n] + "…"
}
