package canal

import (
	"context"
	"fmt"
	"log/slog"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/antoniojosev/amnesia/internal/adapters/memstore"
	"github.com/antoniojosev/amnesia/internal/domain"
)

// El registro anota qué bloques de contexto se le entregaron a cada sesión y
// cuáles usó después, para saber qué contexto sirve y cuál solo gasta tokens.
// Una entrega es una fila con sus tokens; un uso es otra fila, del mismo bloque,
// que dice cómo lo usó: llamó a la herramienta del detalle, abrió su archivo o
// pidió el detalle de un aviso (context_changes). Todo se guarda en la memoria
// del workspace de la sesión (tabla bloques_contexto, ver memstore).
//
// Registrar es un efecto secundario: nunca falla hacia el agente. Un error se
// registra en el log y la entrega o el uso siguen su camino.

// Retencion es cuánto se guarda el registro: lo anterior se borra.
const Retencion = 30 * 24 * time.Hour

// Registro es el registro de entregas y usos de contexto. El valor cero no
// sirve: hace falta Memoria. Un *Registro nil no hace nada, para los daemons sin
// memoria. Es seguro para uso concurrente.
type Registro struct {
	Memoria *memstore.Almacenes
	// Reloj da la hora actual (nil = time.Now).
	Reloj func() time.Time
	Log   *slog.Logger // nil = slog.Default()

	mu       sync.Mutex
	purgados map[string]bool // workspaces cuyo registro viejo ya se limpió en esta ejecución
}

func (r *Registro) ahora() time.Time {
	if r.Reloj != nil {
		return r.Reloj()
	}
	return time.Now()
}

func (r *Registro) log() *slog.Logger {
	if r.Log != nil {
		return r.Log
	}
	return slog.Default()
}

func (r *Registro) activo() bool { return r != nil && r.Memoria != nil }

// almacen abre la memoria del workspace y, la primera vez en esta ejecución,
// borra lo que pasó de la retención.
func (r *Registro) almacen(workspace string) (*memstore.Store, error) {
	mem, err := r.Memoria.De(workspace)
	if err != nil {
		return nil, err
	}
	r.mu.Lock()
	primera := !r.purgados[workspace]
	if primera {
		if r.purgados == nil {
			r.purgados = map[string]bool{}
		}
		r.purgados[workspace] = true
	}
	r.mu.Unlock()
	if primera {
		_, _ = mem.PurgarBloquesContexto(context.Background(), r.ahora().Add(-Retencion))
	}
	return mem, nil
}

func (r *Registro) guardar(workspace, sesion string, b Bloque, tokens int, uso domain.UsoBloque) {
	if !r.activo() || strings.TrimSpace(workspace) == "" || strings.TrimSpace(sesion) == "" || !b.Valido() {
		return
	}
	mem, err := r.almacen(workspace)
	if err != nil {
		r.log().Warn("registro de contexto: abrir la memoria", "workspace", workspace, "err", err)
		return
	}
	err = mem.GuardarBloqueContexto(context.Background(), domain.RegistroBloque{
		ID: domain.NuevoID(), Sesion: sesion, Bloque: b, Tokens: max(tokens, 0), Fecha: r.ahora(), UsadoPor: uso,
	})
	if err != nil {
		r.log().Warn("registro de contexto: guardar", "sesion", sesion, "bloque", b, "err", err)
	}
}

// Entrega anota que se le dio a la sesión ese bloque, con lo que costó en
// tokens. Una entrega sin tokens (no se dijo nada) no se anota.
func (r *Registro) Entrega(workspace, sesion string, b Bloque, tokens int) {
	if tokens <= 0 {
		return
	}
	r.guardar(workspace, sesion, b, tokens, domain.UsoNinguno)
}

// Uso anota que la sesión usó ese bloque de la forma dada (herramienta, archivo
// o aviso ampliado).
func (r *Registro) Uso(workspace, sesion string, b Bloque, por domain.UsoBloque) {
	if por == domain.UsoNinguno || !por.Valido() {
		return
	}
	r.guardar(workspace, sesion, b, 0, por)
}

// ResumenUso es lo que `amnesia mem contexto-uso` cuenta de un workspace.
type ResumenUso struct {
	Workspace string                 `json:"workspace"`
	Desde     time.Time              `json:"desde"`
	Bloques   []domain.ResumenBloque `json:"bloques"`
}

// Resumen cuenta, por bloque, lo entregado y lo usado en el workspace desde ese
// instante. Siempre trae los cuatro bloques, con ceros si no hubo nada.
func (r *Registro) Resumen(ctx context.Context, workspace string, desde time.Time) (ResumenUso, error) {
	out := ResumenUso{Workspace: workspace, Desde: desde}
	if !r.activo() {
		return out, ErrSinMemoria
	}
	mem, err := r.Memoria.De(workspace)
	if err != nil {
		return out, err
	}
	out.Bloques, err = mem.ResumenBloquesContexto(ctx, desde)
	return out, err
}

// Texto es el resumen para leerlo en la terminal.
func (u ResumenUso) Texto() string {
	var b strings.Builder
	fmt.Fprintf(&b, "Uso del contexto en el workspace %q desde %s\n", u.Workspace, u.Desde.Local().Format("2006-01-02 15:04"))
	total := 0
	for _, x := range u.Bloques {
		total += x.Entregas + x.UsosTotal
	}
	if total == 0 {
		b.WriteString("Todavía no se entregó ni se usó ningún bloque de contexto en este período.\n")
		return b.String()
	}
	for _, x := range u.Bloques {
		fmt.Fprintf(&b, "  %-11s %s\n", x.Bloque, lineaBloque(x))
	}
	return b.String()
}

func lineaBloque(x domain.ResumenBloque) string {
	if x.Entregas == 0 && x.UsosTotal == 0 {
		return "sin entregas ni usos"
	}
	partes := []string{"sin entregas"}
	if x.Entregas > 0 {
		partes[0] = fmt.Sprintf("%s (%d tokens) a %s", plural(x.Entregas, "entrega", "entregas"), x.Tokens, plural(x.Sesiones, "sesión", "sesiones"))
	}
	if x.UsosTotal == 0 {
		partes = append(partes, "sin usos")
	} else {
		var por []string
		for _, u := range []struct {
			n      int
			nombre string
		}{{x.UsosHerramienta, "herramienta"}, {x.UsosArchivo, "archivo"}, {x.UsosAviso, "aviso ampliado"}} {
			if u.n > 0 {
				por = append(por, fmt.Sprintf("%s %d", u.nombre, u.n))
			}
		}
		partes = append(partes, fmt.Sprintf("%s (%s)", plural(x.UsosTotal, "uso", "usos"), strings.Join(por, ", ")))
	}
	if x.Sesiones > 0 {
		partes = append(partes, fmt.Sprintf("lo usaron %d de %d", x.SesionesQueLoUsaron, x.Sesiones))
	}
	if x.UsosSinEntrega > 0 {
		partes = append(partes, fmt.Sprintf("%s sin entrega previa", plural(x.UsosSinEntrega, "uso", "usos")))
	}
	return strings.Join(partes, " · ")
}

func plural(n int, uno, varios string) string {
	if n == 1 {
		return "1 " + uno
	}
	return fmt.Sprintf("%d %s", n, varios)
}

// ---- Qué entrega o uso corresponde a cada bloque ----

// prefijosHerramienta son los servidores MCP de amnesia: una herramienta de otro
// servidor con el mismo nombre no cuenta.
var prefijosHerramienta = []string{"mcp__amnesia-env__", "mcp__amnesia__"}

// BloqueDeHerramienta dice a qué bloque pertenece una herramienta que el agente
// llamó, tal como la nombra Claude Code en sus hooks (mcp__<servidor>__<nombre>).
// Solo cuentan las herramientas que consultan el detalle: las que cambian estado
// (mem_note, envCambiaEstado) o piden otra cosa no son «usar el bloque».
// context_changes no está aquí: es el detalle de un aviso y se anota como UsoAviso.
func BloqueDeHerramienta(nombre string) (Bloque, bool) {
	for _, p := range prefijosHerramienta {
		if t, ok := strings.CutPrefix(nombre, p); ok {
			return bloqueDeHerramientaMCP(t)
		}
	}
	return "", false
}

// envCambiaEstado son las env_* que levantan, apagan o tocan los datos del
// entorno: no cuentan como consultarlo.
var envCambiaEstado = map[string]bool{
	"env_up": true, "env_down": true, "env_action": true, "env_snapshot": true, "env_restore": true,
}

func bloqueDeHerramientaMCP(t string) (Bloque, bool) {
	switch {
	case strings.HasPrefix(t, "env_") && len(t) > len("env_") && !envCambiaEstado[t]:
		return BloqueEntorno, true
	case t == "terminal_list" || t == "terminal_output":
		return BloqueTerminales, true
	case t == "mem_search" || t == "mem_get" || t == "mem_timeline":
		return BloqueMemoria, true
	}
	return "", false
}

// BloqueDeArchivo dice a qué bloque pertenece un archivo que el agente abrió: el
// anexo de un relevo, que vive en una carpeta «relevos» como <id>.md.
func BloqueDeArchivo(ruta string) (Bloque, bool) {
	ruta = strings.ReplaceAll(strings.TrimSpace(ruta), `\`, "/")
	if path.Ext(ruta) == ".md" && path.Base(path.Dir(ruta)) == "relevos" {
		return BloqueRelevo, true
	}
	return "", false
}

// BloqueDeAviso dice de qué bloque habla un aviso del canal (ok=false si habla
// de otra cosa: la spec, la columna…): los del entorno, los de otras terminales
// y los que llegan de la memoria del hilo.
func BloqueDeAviso(a Aviso) (Bloque, bool) {
	switch {
	case a.Tipo == domain.AvisoTipoEntorno:
		return BloqueEntorno, true
	case a.Tipo == domain.AvisoTipoTerminal, a.Tipo == domain.AvisoTipoMandado:
		return BloqueTerminales, true
	case strings.HasPrefix(a.Clave, "hilo-"):
		return BloqueMemoria, true
	}
	return "", false
}

// TokensPorBloque suma lo que costaron, por bloque, las líneas de estos avisos
// (los que hablan de un bloque; el resto no se cuenta).
func TokensPorBloque(avisos []Aviso) map[Bloque]int {
	out := map[Bloque]int{}
	for _, a := range avisos {
		if b, ok := BloqueDeAviso(a); ok {
			out[b] += Tokens(Linea(a))
		}
	}
	return out
}
