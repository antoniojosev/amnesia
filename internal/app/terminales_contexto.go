package app

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/antoniojosev/amnesia/internal/agente"
	"github.com/antoniojosev/amnesia/internal/pty"
	"github.com/antoniojosev/amnesia/internal/salida"
)

// Terminales como contexto: lo que pasa en las otras terminales del workspace
// llega al agente como texto corto, recortado a lo útil y con los secretos
// tachados. Un agente solo ve las terminales de su workspace y de su persona.

// ReglaOtraTerminal es lo que se le explica al agente sobre «la otra terminal».
// Va en las descripciones de sus herramientas y en el contexto de la tarjeta.
const ReglaOtraTerminal = "Si la persona habla de «la otra terminal», «lo que falló» o «el error de arriba» sin decir cuál, llama a `terminal_list` y toma la de tu misma tarjeta (o, si no hay tarjeta, la de tu misma carpeta) con el error más reciente. Si hay dos candidatas parecidas, pregunta cuál en vez de adivinar. Lee su salida con `terminal_output`: llega recortada (el comando, su código y unas 40 líneas con los errores y el resumen) y con los secretos tachados."

// GuiaOtraTerminal es la regla en una línea, para el contexto de la tarjeta (la
// versión completa va en la descripción de las herramientas, que el agente ve siempre).
const GuiaOtraTerminal = "- terminal_list y terminal_output cuando la persona hable de «la otra terminal» o de un error que no es de esta: toma la terminal de tu misma tarjeta (o carpeta) con el error más reciente; si hay dos candidatas, pregunta cuál. La salida llega recortada y con los secretos tachados.\n"

var (
	// ErrCuantoInvalido: el parámetro «cuanto» no es ultimo, fallo, pantalla ni un número de 1 a 10.
	ErrCuantoInvalido = errors.New(`«cuanto» debe ser "ultimo", "fallo", "pantalla" o un número de 1 a 10 (los últimos comandos)`)
	// ErrTerminalNoVisible: la terminal no existe o no es del workspace y la persona de la sesión
	// (el mismo error para las dos cosas: no se revela qué hay fuera de su alcance).
	ErrTerminalNoVisible = errors.New("esa terminal no existe o no es de tu workspace")
)

// Modos de «cuanto».
const (
	CuantoUltimo   = "ultimo"
	CuantoFallo    = "fallo"
	CuantoPantalla = "pantalla"
	// CuantoN pide los últimos N comandos (N de 1 a maxComandosPedidos).
	CuantoN = "n"

	maxComandosPedidos = 10
)

// Cuanto es cuánta salida se pide de una terminal.
type Cuanto struct {
	Modo string
	N    int
}

// ParseCuanto lee el parámetro «cuanto» (vacío = el último comando).
func ParseCuanto(s string) (Cuanto, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	switch s {
	case "", CuantoUltimo:
		return Cuanto{Modo: CuantoUltimo}, nil
	case CuantoFallo, CuantoPantalla:
		return Cuanto{Modo: s}, nil
	}
	if n, err := strconv.Atoi(s); err == nil && n >= 1 && n <= maxComandosPedidos {
		return Cuanto{Modo: CuantoN, N: n}, nil
	}
	return Cuanto{}, ErrCuantoInvalido
}

func (c Cuanto) String() string {
	if c.Modo == CuantoN {
		return strconv.Itoa(c.N)
	}
	return c.Modo
}

// TerminalResumen es lo que el agente sabe de otra terminal de su workspace.
type TerminalResumen struct {
	ID      string `json:"id"`
	Carpeta string `json:"carpeta"`
	Tarjeta string `json:"tarjeta,omitempty"`
	// Tuya: es la terminal donde corre el propio agente.
	Tuya bool `json:"tuya,omitempty"`
	Viva bool `json:"viva"`
	// Agente es quién corre ahí y qué hace ("claude trabajando"); vacío si es una shell.
	Agente string `json:"agente,omitempty"`
	// Ultimo es el último comando (tachado); vacío si no se ha visto ninguno.
	Ultimo  string `json:"ultimo,omitempty"`
	EnCurso bool   `json:"en_curso,omitempty"`
	Codigo  *int   `json:"codigo,omitempty"`
	Fallo   bool   `json:"fallo"`
	// FalloPorLaSalida: no se sabe el código (la shell no lo marca) y se dedujo de la salida.
	FalloPorLaSalida bool      `json:"fallo_por_la_salida,omitempty"`
	Cuando           time.Time `json:"cuando,omitzero"` // cuándo terminó (o empezó, si sigue)
}

// visible dice si una terminal es del workspace y de la persona de la sesión.
func (t *Trabajo) visible(s agente.Sesion, i pty.Info) bool {
	ws := t.workspaceDeSesion(s)
	return ws != "" && i.Workspace == ws && i.Persona == s.Persona
}

// TerminalesDe lista las terminales del workspace de la sesión y de su misma
// persona, las de la tarjeta de la sesión primero y después las más recientes.
func (t *Trabajo) TerminalesDe(s agente.Sesion) []TerminalResumen {
	var out []TerminalResumen
	for _, i := range t.Terminales.Listar() {
		if !t.visible(s, i) {
			continue
		}
		term, err := t.Terminales.Obtener(i.ID)
		if err != nil {
			continue
		}
		out = append(out, t.resumenTerminal(s, term, i))
	}
	sortTerminales(out, s.Tarjeta)
	return out
}

func sortTerminales(rs []TerminalResumen, tarjeta string) {
	puntos := func(r TerminalResumen) int {
		p := 0
		if tarjeta != "" && r.Tarjeta == tarjeta {
			p += 2
		}
		if r.Fallo {
			p++
		}
		return p
	}
	// Orden estable por insertion sort: la lista es corta.
	for a := 1; a < len(rs); a++ {
		for b := a; b > 0; b-- {
			x, y := rs[b-1], rs[b]
			if puntos(y) > puntos(x) || (puntos(y) == puntos(x) && y.Cuando.After(x.Cuando)) {
				rs[b-1], rs[b] = y, x
				continue
			}
			break
		}
	}
}

func (t *Trabajo) resumenTerminal(s agente.Sesion, term *pty.Terminal, i pty.Info) TerminalResumen {
	r := TerminalResumen{
		ID: i.ID, Carpeta: carpetaDe(i), Tarjeta: i.Tarjeta, Tuya: i.ID == s.Terminal, Viva: i.Viva,
		Agente: t.agenteDe(i),
	}
	cs := term.Comandos()
	if len(cs) == 0 {
		return r
	}
	c := cs[len(cs)-1]
	cols, rows := term.Tam()
	co := t.comandoSalida(term, c, int(cols), int(rows), maxBytesResumen)
	r.Ultimo, r.EnCurso, r.Codigo, r.Fallo, r.FalloPorLaSalida = co.Comando, co.EnCurso, co.Codigo, co.Fallo, co.FalloPorLaSalida
	r.Cuando = co.Fin
	if co.EnCurso {
		r.Cuando = co.Inicio
	}
	return r
}

// maxBytesResumen es cuánto del final de la salida se mira para saber si un
// comando falló al listar las terminales (no hace falta emular megas para eso).
const maxBytesResumen = 64 << 10

// carpetaDe es la carpeta actual de la shell de la terminal si se puede leer
// (Linux), y si no la carpeta donde arrancó.
func carpetaDe(i pty.Info) string {
	if i.Viva && i.PID > 0 {
		if d, err := os.Readlink("/proc/" + strconv.Itoa(i.PID) + "/cwd"); err == nil && d != "" {
			return d
		}
	}
	return i.Dir
}

// agenteDe dice qué agente corre en la terminal y qué hace, si lo hay.
func (t *Trabajo) agenteDe(i pty.Info) string {
	nombre := i.Estado.App
	t.mu.Lock()
	sid := t.porTerminal[i.ID]
	t.mu.Unlock()
	if se, ok := t.Sesiones.Obtener(sid); ok && se.Agente != "" {
		nombre = se.Agente
	}
	if nombre == "" && i.Estado.Agente == "" {
		return ""
	}
	if nombre == "" {
		nombre = "agente"
	}
	switch i.Estado.Agente {
	case "working":
		return nombre + " trabajando"
	case "blocked":
		return nombre + " esperando a la persona"
	case "idle", "done":
		return nombre + " en reposo"
	}
	return nombre
}

// ComandoSalida es la salida recortada de un comando.
type ComandoSalida struct {
	N       int    `json:"n"`
	Comando string `json:"comando"`
	Codigo  *int   `json:"codigo,omitempty"`
	// Fallo: terminó con código distinto de 0 o, sin código, la salida lo delata.
	Fallo            bool      `json:"fallo"`
	FalloPorLaSalida bool      `json:"fallo_por_la_salida,omitempty"`
	EnCurso          bool      `json:"en_curso,omitempty"`
	Inicio           time.Time `json:"inicio"`
	Fin              time.Time `json:"fin,omitzero"`
	Lineas           []string  `json:"lineas"`
	Omitidas         int       `json:"omitidas,omitempty"`
	// Truncada: el principio de la salida ya se salió del anillo de la terminal.
	Truncada bool `json:"truncada,omitempty"`
}

// SalidaTerminal es lo que se devuelve de una terminal: los comandos pedidos (o
// la pantalla) ya recortados y tachados, y el texto listo para el agente.
type SalidaTerminal struct {
	Terminal string          `json:"terminal"`
	Carpeta  string          `json:"carpeta"`
	Cuanto   string          `json:"cuanto"`
	Comandos []ComandoSalida `json:"comandos,omitempty"`
	// Pantalla es lo que se ve en la terminal ahora (cuanto=pantalla, o cuando no hay comandos marcados).
	Pantalla         []string `json:"pantalla,omitempty"`
	PantallaOmitidas int      `json:"pantalla_omitidas,omitempty"`
	Texto            string   `json:"texto"`
}

// SalidaDeTerminal devuelve la salida de una terminal si es del workspace y de la
// persona de la sesión (la herramienta terminal_output).
func (t *Trabajo) SalidaDeTerminal(s agente.Sesion, id string, c Cuanto) (SalidaTerminal, error) {
	term, err := t.Terminales.Obtener(id)
	if err != nil || !t.visible(s, term.Info()) {
		return SalidaTerminal{}, ErrTerminalNoVisible
	}
	return t.salidaTerminal(term, c), nil
}

// SalidaTerminal devuelve la salida de cualquier terminal de este host (la ruta
// GET /api/terminales/{id}/salida: la usa quien maneja la interfaz, que ya ve
// todas las terminales). Pasa por el mismo recorte y tachado.
func (t *Trabajo) SalidaTerminal(id string, c Cuanto) (SalidaTerminal, error) {
	term, err := t.Terminales.Obtener(id)
	if err != nil {
		return SalidaTerminal{}, err
	}
	return t.salidaTerminal(term, c), nil
}

func (t *Trabajo) salidaTerminal(term *pty.Terminal, c Cuanto) SalidaTerminal {
	i := term.Info()
	cols, rows := term.Tam()
	out := SalidaTerminal{Terminal: i.ID, Carpeta: carpetaDe(i), Cuanto: c.String()}
	cs := term.Comandos()
	var elegidos []pty.Comando
	switch c.Modo {
	case CuantoUltimo:
		if n := len(cs); n > 0 {
			elegidos = cs[n-1:]
		}
	case CuantoN:
		elegidos = cs[max(len(cs)-c.N, 0):]
	case CuantoFallo:
		for k := len(cs) - 1; k >= 0; k-- {
			// Sin emular los que no pueden ser el elegido: uno que terminó con
			// código 0 no falló, y uno en curso sin código aún no ha fallado.
			if cs[k].Codigo != nil && *cs[k].Codigo == 0 || cs[k].Codigo == nil && cs[k].EnCurso {
				continue
			}
			if co := t.comandoSalida(term, cs[k], int(cols), int(rows), 0); co.Fallo {
				out.Comandos = []ComandoSalida{co}
				break
			}
		}
	}
	for _, e := range elegidos {
		out.Comandos = append(out.Comandos, t.comandoSalida(term, e, int(cols), int(rows), 0))
	}
	if c.Modo == CuantoPantalla || (len(out.Comandos) == 0 && c.Modo != CuantoFallo) {
		raw, vuelta := term.Reciente()
		out.Pantalla, out.PantallaOmitidas = pantallaUtil(raw, vuelta, int(cols), int(rows))
	}
	out.Texto = out.texto(time.Now())
	return out
}

// pantallaUtil emula lo que la terminal escribió y lo deja tachado y recortado.
func pantallaUtil(raw []byte, truncada bool, cols, rows int) ([]string, int) {
	raw = desdeLineaCompleta(raw, truncada)
	return salida.Util(salida.Tachar(salida.Pantalla(raw, cols, rows)), salida.MaxLineasUtiles)
}

// desdeLineaCompleta quita de un flujo cortado por el principio la línea
// incompleta con que arranca (podría empezar a mitad de una secuencia de escape).
func desdeLineaCompleta(raw []byte, truncada bool) []byte {
	if !truncada {
		return raw
	}
	for i, b := range raw {
		if b == '\n' {
			return raw[i+1:]
		}
	}
	return raw
}

// comandoSalida arma la salida recortada de un comando. maxBytes > 0 limita lo
// que se mira del final de la salida.
func (t *Trabajo) comandoSalida(term *pty.Terminal, c pty.Comando, cols, rows, maxBytes int) ComandoSalida {
	raw, trunc := term.SalidaDe(c)
	if maxBytes > 0 && len(raw) > maxBytes {
		raw, trunc = raw[len(raw)-maxBytes:], true
	}
	raw = desdeLineaCompleta(raw, trunc)
	lineas := salida.Pantalla(raw, cols, rows)
	if c.FinAproximado && len(lineas) > 0 && pareceDePrompt(lineas[len(lineas)-1]) {
		lineas = lineas[:len(lineas)-1] // el sondeo cerró el comando cuando la shell ya había repintado el prompt
	}
	lineas = salida.Tachar(lineas)
	co := ComandoSalida{
		N: c.N, Comando: comandoTachado(c.Linea), Codigo: c.Codigo, EnCurso: c.EnCurso,
		Inicio: c.Desde, Fin: c.Hasta, Truncada: trunc,
	}
	switch {
	case c.Codigo != nil:
		co.Fallo = *c.Codigo != 0
	case !c.EnCurso && salida.HayFallo(lineas):
		co.Fallo, co.FalloPorLaSalida = true, true
	}
	co.Lineas, co.Omitidas = salida.Util(lineas, salida.MaxLineasUtiles)
	return co
}

// comandoTachado es la línea del comando sin secretos, en una sola línea.
func comandoTachado(l string) string {
	l = strings.TrimSpace(l)
	if l == "" {
		return "(sin nombre)"
	}
	return salida.Tachar([]string{l})[0]
}

// pareceDePrompt dice si una línea es el prompt de una shell (acaba en $, #, %,
// >, ❯…), que el sondeo puede dejar al final de la salida de un comando.
func pareceDePrompt(l string) bool {
	l = strings.TrimRight(l, " \t")
	if l == "" {
		return false
	}
	r := []rune(l)
	return strings.ContainsRune("$#%>❯➜»λ→", r[len(r)-1])
}

// texto es la salida como la lee el agente.
func (o SalidaTerminal) texto(ahora time.Time) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Terminal %s", o.Terminal)
	if o.Carpeta != "" {
		fmt.Fprintf(&b, " (%s)", o.Carpeta)
	}
	b.WriteString("\n")
	if len(o.Comandos) == 0 && len(o.Pantalla) == 0 {
		if o.Cuanto == CuantoFallo {
			return strings.TrimRight(b.String(), "\n") + "\nNo hay ningún comando fallido registrado en esa terminal."
		}
		return strings.TrimRight(b.String(), "\n") + "\nLa terminal no ha escrito nada todavía."
	}
	for _, c := range o.Comandos {
		fmt.Fprintf(&b, "\n$ %s\n", c.Comando)
		fmt.Fprintf(&b, "  %s\n", estadoComando(c, ahora))
		for _, l := range c.Lineas {
			b.WriteString("  " + l + "\n")
		}
		if c.Truncada {
			b.WriteString("  (el principio de la salida ya no está en la terminal)\n")
		}
	}
	if len(o.Pantalla) > 0 {
		if len(o.Comandos) == 0 && o.Cuanto != CuantoPantalla {
			b.WriteString("\nNo hay comandos marcados en esa terminal; esto es lo que se ve en ella:\n")
		} else {
			b.WriteString("\nPantalla ahora:\n")
		}
		for _, l := range o.Pantalla {
			b.WriteString("  " + l + "\n")
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

// estadoComando resume cómo acabó un comando, en una línea.
func estadoComando(c ComandoSalida, ahora time.Time) string {
	switch {
	case c.EnCurso:
		return "sigue corriendo desde " + haceCuanto(ahora.Sub(c.Inicio))
	case c.Codigo != nil && *c.Codigo != 0:
		return fmt.Sprintf("falló (código %d) %s", *c.Codigo, haceCuanto(ahora.Sub(c.Fin)))
	case c.Codigo != nil:
		return "terminó bien (código 0) " + haceCuanto(ahora.Sub(c.Fin))
	case c.FalloPorLaSalida:
		return "parece que falló (la shell no dice el código; se deduce de la salida) " + haceCuanto(ahora.Sub(c.Fin))
	}
	return "terminó (la shell no dice el código) " + haceCuanto(ahora.Sub(c.Fin))
}

// haceCuanto da una duración como «hace 3 min».
func haceCuanto(d time.Duration) string {
	switch {
	case d < 0, d < 5*time.Second:
		return "hace un momento"
	case d < time.Minute:
		return fmt.Sprintf("hace %d s", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("hace %d min", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("hace %d h", int(d.Hours()))
	}
	return fmt.Sprintf("hace %d días", int(d.Hours()/24))
}

// TextoTerminales es la lista de terminales como la lee el agente (la
// herramienta terminales).
func (t *Trabajo) TextoTerminales(s agente.Sesion) string {
	rs := t.TerminalesDe(s)
	if len(rs) == 0 {
		return "No hay terminales abiertas en tu workspace."
	}
	ahora := time.Now()
	var b strings.Builder
	fmt.Fprintf(&b, "Terminales de tu workspace (%s):\n", t.workspaceDeSesion(s))
	for _, r := range rs {
		fmt.Fprintf(&b, "- %s", r.ID)
		if r.Tuya {
			b.WriteString(" (la tuya)")
		}
		if !r.Viva {
			b.WriteString(" (terminada)")
		}
		if r.Carpeta != "" {
			fmt.Fprintf(&b, " · carpeta %s", r.Carpeta)
		}
		if r.Tarjeta != "" {
			fmt.Fprintf(&b, " · tarjeta %s", r.Tarjeta)
		}
		if r.Agente != "" {
			fmt.Fprintf(&b, " · agente: %s", r.Agente)
		}
		switch {
		case r.Ultimo == "":
			b.WriteString(" · sin comandos vistos")
		case r.EnCurso:
			fmt.Fprintf(&b, " · corriendo «%s» desde %s", r.Ultimo, haceCuanto(ahora.Sub(r.Cuando)))
		case r.Fallo:
			cod := ""
			if r.Codigo != nil {
				cod = fmt.Sprintf(" con código %d", *r.Codigo)
			} else if r.FalloPorLaSalida {
				cod = " (según su salida)"
			}
			fmt.Fprintf(&b, " · último comando «%s»: FALLÓ%s %s", r.Ultimo, cod, haceCuanto(ahora.Sub(r.Cuando)))
		default:
			fmt.Fprintf(&b, " · último comando «%s»: bien %s", r.Ultimo, haceCuanto(ahora.Sub(r.Cuando)))
		}
		b.WriteString("\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

// TextoSalidaTerminal es la salida de una terminal como la lee el agente (la
// herramienta terminal_output).
func (t *Trabajo) TextoSalidaTerminal(s agente.Sesion, id, cuanto string) (string, error) {
	c, err := ParseCuanto(cuanto)
	if err != nil {
		return "", err
	}
	o, err := t.SalidaDeTerminal(s, id, c)
	if err != nil {
		return "", err
	}
	return o.Texto, nil
}
