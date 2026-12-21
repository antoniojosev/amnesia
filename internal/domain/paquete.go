package domain

import "fmt"

// Reglas puras del paquete de contexto de memoria: cuánto texto entra, cómo se
// reparte entre las secciones y la configuración por workspace que lo gobierna.

// ---- Configuración ----

// ModoMensaje es cuánto contexto de memoria se agrega a cada mensaje de la
// persona (hook UserPromptSubmit).
type ModoMensaje string

const (
	MensajeApagado     ModoMensaje = "apagado"     // no consulta nada
	MensajeConservador ModoMensaje = "conservador" // hasta 3 líneas, solo coincidencia fuerte (defecto)
	MensajeAmplio      ModoMensaje = "amplio"      // hasta 6 líneas, umbral más laxo en título/tema
)

// Valido indica si el modo es uno de los conocidos.
func (m ModoMensaje) Valido() bool {
	return m == MensajeApagado || m == MensajeConservador || m == MensajeAmplio
}

// Modos de commits del workspace: si las marcas de tarjeta se escriben en los
// mensajes (visible) o la relación se deduce de la rama sin dejar rastro (invisible).
const (
	CommitsInvisible = "invisible"
	CommitsVisible   = "visible"
)

// Límites del presupuesto del paquete, en caracteres.
const (
	PaqueteCharsDefecto = 10000 // ≈ 2 500 tokens
	PaqueteCharsMin     = 1000
	PaqueteCharsMax     = 60000
)

// ConfigMemoria es la configuración de memoria de un workspace. Los campos
// vacíos o en cero significan «el valor por defecto»: use Normalizada para
// resolverlos.
type ConfigMemoria struct {
	// PorMensaje: apagado | conservador | amplio. Defecto: conservador.
	PorMensaje ModoMensaje `json:"por_mensaje,omitempty"`
	// PaqueteChars es el presupuesto del paquete de SessionStart. Defecto: 10 000.
	PaqueteChars int `json:"paquete_chars,omitempty"`
	// Commits: invisible | visible. Defecto: invisible.
	Commits string `json:"commits,omitempty"`
}

// Sobre devuelve c puesta encima de base: los campos que c fija mandan, los
// vacíos o en cero dejan el valor de base. Así la configuración guardada por la
// API gana, campo a campo, sobre los valores por defecto del workspace.
func (c ConfigMemoria) Sobre(base ConfigMemoria) ConfigMemoria {
	if c.PorMensaje != "" {
		base.PorMensaje = c.PorMensaje
	}
	if c.PaqueteChars != 0 {
		base.PaqueteChars = c.PaqueteChars
	}
	if c.Commits != "" {
		base.Commits = c.Commits
	}
	return base
}

// Normalizada devuelve la configuración con los valores por defecto aplicados.
func (c ConfigMemoria) Normalizada() ConfigMemoria {
	if c.PorMensaje == "" {
		c.PorMensaje = MensajeConservador
	}
	if c.PaqueteChars == 0 {
		c.PaqueteChars = PaqueteCharsDefecto
	}
	if c.Commits == "" {
		c.Commits = CommitsInvisible
	}
	return c
}

// Validar comprueba la configuración ya normalizada.
func (c ConfigMemoria) Validar() error {
	if !c.PorMensaje.Valido() {
		return invalido("memoria.por_mensaje %q no es válido (apagado, conservador o amplio)", c.PorMensaje)
	}
	if c.PaqueteChars < PaqueteCharsMin || c.PaqueteChars > PaqueteCharsMax {
		return invalido("memoria.paquete_chars debe estar entre %d y %d (recibí %d)", PaqueteCharsMin, PaqueteCharsMax, c.PaqueteChars)
	}
	if c.Commits != CommitsInvisible && c.Commits != CommitsVisible {
		return invalido("commits %q no es válido (invisible o visible)", c.Commits)
	}
	return nil
}

// ---- Presupuesto del paquete ----

// Secciones del paquete de SessionStart, en el orden en que se muestran.
const (
	SeccionTarjeta       = "tarjeta"
	SeccionConvenciones  = "convenciones"
	SeccionDecisiones    = "decisiones"
	SeccionUltimasSesion = "sesiones"
	SeccionProblemas     = "problemas"
)

// PesoSeccion es la parte del presupuesto que le toca a una sección, en %.
type PesoSeccion struct {
	Nombre string
	Pct    int
}

// PesosPaquete son los topes de §5, en el orden de las secciones. Suman 100: la
// línea del modo de commits no entra aquí, se descuenta antes.
func PesosPaquete() []PesoSeccion {
	return []PesoSeccion{
		{SeccionTarjeta, 35},
		{SeccionConvenciones, 15},
		{SeccionDecisiones, 20},
		{SeccionUltimasSesion, 20},
		{SeccionProblemas, 10},
	}
}

// Repartir reparte total caracteres entre secciones. demandas[i] es lo que la
// sección i ocuparía si nada la limitara; pesos[i], su parte relativa. Ninguna
// recibe más de lo que pide, y lo que una no llena se reparte entre las que aún
// piden, por peso, hasta que no sobre nada o todas estén satisfechas. La suma
// nunca supera total. Es determinista: a igual entrada, igual reparto.
func Repartir(total int, demandas, pesos []int) []int {
	n := len(demandas)
	out := make([]int, n)
	if total <= 0 || len(pesos) != n {
		return out
	}
	pendientes := make([]int, 0, n)
	for i := range demandas {
		if demandas[i] > 0 && pesos[i] > 0 {
			pendientes = append(pendientes, i)
		}
	}
	resto := total
	for resto > 0 && len(pendientes) > 0 {
		suma := 0
		for _, i := range pendientes {
			suma += pesos[i]
		}
		usado := 0
		for _, i := range pendientes {
			dar := min(resto*pesos[i]/suma, demandas[i]-out[i])
			out[i] += dar
			usado += dar
		}
		resto -= usado
		if usado == 0 {
			// Las cuotas redondearon a cero: se da de a uno, en orden.
			for _, i := range pendientes {
				if resto > 0 && out[i] < demandas[i] {
					out[i]++
					resto--
				}
			}
		}
		sigue := pendientes[:0]
		for _, i := range pendientes {
			if out[i] < demandas[i] {
				sigue = append(sigue, i)
			}
		}
		pendientes = sigue
	}
	return out
}

// LineaModoCommits es la línea del paquete que le dice al agente cómo escribir
// los commits en este workspace. tarjeta es la de la sesión, si la hay.
func LineaModoCommits(modo, tarjeta string) string {
	if modo == CommitsVisible {
		if tarjeta != "" {
			return fmt.Sprintf("Commits: cita la tarjeta en el mensaje (por ejemplo `refs %s`).", tarjeta)
		}
		return "Commits: si trabajas una tarjeta, cita su id en el mensaje (por ejemplo `refs ID`)."
	}
	return "Commits: no escribas ids de tarjeta ni marcas (refs, cierra) en los mensajes de commit."
}
