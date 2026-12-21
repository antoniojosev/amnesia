// Package readiness decide si lo que amnesia arrancó ya está listo, sigue
// arrancando o cayó. Mira tres señales, todas opcionales:
//
//   - salud HTTP: una ruta (/health) que responde 2xx o 3xx en el puerto de la app;
//   - patrón de log: una línea del log que dice «ya escucho»;
//   - puerto abierto: algo acepta conexiones TCP en el puerto de la app.
//
// y una familia de patrones de fallo: líneas del log (Fatal error, panic:,
// EADDRINUSE…) que anuncian que el proceso no va a arrancar aunque siga vivo.
//
// El paquete no lanza nada: el Vigilante recibe en cada paso lo observado (si el
// proceso vive y el texto nuevo del log) y devuelve el veredicto. Quien lo usa
// (nivel/proceso.go) pone el ritmo y la fuente del log. Así la lógica se prueba
// sin procesos y las sondas de red son las únicas con efectos.
//
// Lo que se lee del log nunca sale de aquí: los motivos citan el patrón que
// coincidió, no la línea, porque una línea de log puede llevar secretos.
package readiness

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/antoniojosev/amnesia/internal/domain"
)

// Estado es el del entorno; se reutilizan las constantes de domain.
const (
	Arrancando = domain.EntornoArrancando
	Listo      = domain.EntornoListo
	Caido      = domain.EntornoCaido
)

// Valores por defecto.
const (
	// TopeArranque es lo que se espera a que algo esté listo antes de darlo por caído.
	TopeArranque = 3 * time.Minute
	// GraciaSinSenales es cuánto debe vivir un proceso sin señales declaradas
	// (ni salud, ni patrón, ni puerto) para darlo por listo.
	GraciaSinSenales = time.Second
	// esperaSonda es el tope de cada sonda de red.
	esperaSonda = time.Second
	// maxCola es lo que se conserva del final del log entre pasos, para que un
	// patrón partido entre dos lecturas se encuentre igual.
	maxCola = 4096
	// maxSinRespuesta son los sondeos seguidos sin respuesta con los que una app
	// lista, de la que no se sabe si su proceso vive, se da por caída.
	maxSinRespuesta = 3
)

// Config dice qué vigilar. El valor cero vigila solo que el proceso viva y los
// patrones de fallo de FalloBase.
type Config struct {
	// Puerto es el puerto de loopback de la app (0 = no se conoce).
	Puerto int
	// Salud es la ruta HTTP de salud, con «/» inicial y sin host (/health).
	// Necesita Puerto.
	Salud string
	// ListoLog es la expresión regular de la línea que dice «ya estoy listo».
	ListoLog string
	// Falla es la expresión regular que declara la persona: cuenta siempre, también
	// cuando la app ya estuvo lista. Va junto con FalloBase mientras arranca.
	Falla string
	// SinBase quita FalloBase (la persona sabe que su app imprime esas palabras
	// sin que sea un fallo).
	SinBase bool
	// Tope es lo que se espera a que esté listo (0 = TopeArranque).
	Tope time.Duration
	// Gracia es cuánto debe vivir sin señales declaradas para darlo por listo (0 = GraciaSinSenales).
	Gracia time.Duration
}

// FalloBase son los patrones que, mientras la app arranca, anuncian que no va a
// arrancar: errores fatales de runtimes y de apps conocidas. Se aplican solo
// durante el arranque: una app lista que imprime «Error:» por una petición mala
// no ha caído.
var FalloBase = []Patron{
	{`(?i)\bfatal error\b`, "Fatal error"},
	{`(?i)\bfatal:`, "fatal:"},
	{`(?m)^panic: `, "panic"},
	{`(?m)^goroutine \d+ \[running\]`, "traza de Go"},
	{`Traceback \(most recent call last\)`, "Traceback de Python"},
	{`EADDRINUSE|[Aa]ddress already in use|port is already (?:allocated|in use)`, "el puerto ya está en uso"},
	{`Cannot find module|ModuleNotFoundError|ImportError:`, "falta un módulo"},
	{`JavaScript heap out of memory`, "sin memoria"},
	{`command not found`, "comando no encontrado"},
}

// Patron es una expresión regular con el nombre que se muestra a la persona.
type Patron struct {
	Expr   string
	Nombre string
}

// Resultado es el veredicto de un paso.
type Resultado struct {
	Estado string `json:"estado"`
	// Motivo explica el estado en una frase para la persona (nunca cita el log).
	Motivo string `json:"motivo,omitempty"`
}

// Observacion es lo que se vio desde el paso anterior.
type Observacion struct {
	// Vivo dice si el proceso (o alguien de su árbol) sigue en pie.
	Vivo bool
	// VivoPresunto dice que Vivo no es un dato sino una presunción: el ejecutor
	// no sabe decir si el proceso vive (pm sin listado). Una vez listo, la caída
	// solo se nota si el puerto de la app deja de responder.
	VivoPresunto bool
	// Salida es el código de salida si el proceso terminó (nil si no se sabe).
	Salida *int
	// Log es el texto nuevo del log desde el paso anterior (puede estar vacío).
	Log string
	// Ahora es la hora del paso (cero = time.Now).
	Ahora time.Time
}

// Sondas son las comprobaciones de red; se pueden sustituir en pruebas.
type Sondas struct {
	// Puerto dice si algo acepta conexiones TCP en el puerto de loopback.
	Puerto func(ctx context.Context, puerto int) bool
	// Salud dice si la ruta responde 2xx o 3xx en ese puerto.
	Salud func(ctx context.Context, puerto int, ruta string) bool
}

// SondasReales son las comprobaciones por loopback.
var SondasReales = Sondas{Puerto: PuertoAbierto, Salud: SaludOK}

type fallo struct {
	re     *regexp.Regexp
	nombre string
}

// Vigilante lleva la cuenta de un arranque. No es seguro para uso concurrente:
// lo maneja un solo bucle.
type Vigilante struct {
	cfg    Config
	sondas Sondas
	listoR *regexp.Regexp
	falla  []fallo // la de la persona
	base   []fallo // FalloBase

	desde   time.Time
	cola    string
	visto   bool // el patrón de log de listo ya apareció
	estado  Resultado
	termino bool
	// sinRespuesta cuenta los sondeos seguidos sin respuesta de una app lista
	// cuyo proceso no se puede comprobar (Observacion.VivoPresunto).
	sinRespuesta int
}

// ValidarConfig comprueba la configuración sin tocar la red: la ruta de salud,
// el puerto y las expresiones regulares. Los errores nombran el campo y no
// repiten su contenido.
func ValidarConfig(c Config) error {
	_, err := nuevoVigilante(c, SondasReales)
	return err
}

// NuevoVigilante crea el vigilante de un arranque que empieza ahora.
func NuevoVigilante(c Config, s Sondas) (*Vigilante, error) {
	v, err := nuevoVigilante(c, s)
	if err != nil {
		return nil, err
	}
	v.desde = time.Now()
	return v, nil
}

func nuevoVigilante(c Config, s Sondas) (*Vigilante, error) {
	if c.Puerto < 0 || c.Puerto > 65535 {
		return nil, fmt.Errorf("readiness: %d no es un puerto", c.Puerto)
	}
	if c.Salud != "" {
		if err := validarRutaSalud(c.Salud); err != nil {
			return nil, err
		}
		if c.Puerto == 0 {
			return nil, fmt.Errorf("readiness: la ruta de salud necesita saber el puerto de la app")
		}
	}
	if s.Puerto == nil {
		s.Puerto = SondasReales.Puerto
	}
	if s.Salud == nil {
		s.Salud = SondasReales.Salud
	}
	v := &Vigilante{cfg: c, sondas: s, estado: Resultado{Estado: Arrancando}}
	var err error
	if c.ListoLog != "" {
		if v.listoR, err = regexp.Compile(c.ListoLog); err != nil {
			return nil, fmt.Errorf("readiness: el patrón de listo no es una expresión regular válida")
		}
	}
	if c.Falla != "" {
		re, err := regexp.Compile(c.Falla)
		if err != nil {
			return nil, fmt.Errorf("readiness: el patrón de fallo no es una expresión regular válida")
		}
		v.falla = []fallo{{re, "el patrón de fallo del manifiesto"}}
	}
	if !c.SinBase {
		for _, p := range FalloBase {
			v.base = append(v.base, fallo{regexp.MustCompile(p.Expr), p.Nombre})
		}
	}
	return v, nil
}

// validarRutaSalud acepta solo una ruta (con consulta): nunca un host. La URL
// que se sondea tiene el host fijo, así que la ruta no puede apuntar a otro sitio.
func validarRutaSalud(r string) error {
	if !strings.HasPrefix(r, "/") || strings.HasPrefix(r, "//") {
		return fmt.Errorf("readiness: la ruta de salud debe empezar con una sola «/» (por ejemplo /health)")
	}
	for _, c := range r {
		if c <= ' ' || c == 0x7f {
			return fmt.Errorf("readiness: la ruta de salud no puede llevar espacios ni caracteres de control")
		}
	}
	u, err := url.Parse("http://127.0.0.1" + r)
	if err != nil || u.Host != "127.0.0.1" {
		return fmt.Errorf("readiness: la ruta de salud no es válida")
	}
	return nil
}

// Estado devuelve el último veredicto.
func (v *Vigilante) Estado() Resultado { return v.estado }

// Terminal dice si el veredicto ya no cambia: la app cayó. Un Listo todavía
// puede caer (el proceso sale, aparece el patrón de fallo declarado).
func (v *Vigilante) Terminal() bool { return v.termino }

// Paso evalúa lo observado y devuelve el veredicto. Una vez caído, el veredicto
// no cambia.
func (v *Vigilante) Paso(ctx context.Context, o Observacion) Resultado {
	if v.termino {
		return v.estado
	}
	ahora := o.Ahora
	if ahora.IsZero() {
		ahora = time.Now()
	}

	// El log primero: un proceso que imprime «Fatal error» y sale debe decir
	// por qué cayó, no solo que salió.
	texto := v.cola + o.Log
	if m, ok := v.coincide(texto); ok {
		return v.caer("el log coincide con «" + m + "»")
	}
	v.cola = colaDe(texto)
	if v.listoR != nil && !v.visto && v.listoR.MatchString(texto) {
		v.visto = true
	}

	if !o.Vivo {
		if o.Salida != nil {
			return v.caer(fmt.Sprintf("el proceso terminó con código %d", *o.Salida))
		}
		return v.caer("el proceso terminó")
	}

	if v.estado.Estado == Listo {
		return v.siguePresente(ctx, o)
	}
	if v.listo(ctx, ahora) {
		v.estado = Resultado{Estado: Listo, Motivo: v.motivoListo()}
		return v.estado
	}
	tope := v.cfg.Tope
	if tope <= 0 {
		tope = TopeArranque
	}
	if ahora.Sub(v.desde) > tope {
		return v.caer("no estuvo listo en " + tope.Round(time.Second).String())
	}
	return v.estado
}

// siguePresente es el paso de una app que ya está lista. Si el proceso se sabe
// vivo, no hay nada más que mirar (el log y la salida del proceso ya se
// evaluaron). Si solo se presume vivo (el ejecutor no sabe decirlo), lo único
// que delata una caída es que el puerto deje de responder: se vuelve a sondear
// y se cae tras maxSinRespuesta sondeos seguidos sin respuesta, para que un
// atasco pasajero de la app no la tumbe. Sin puerto declarado no hay nada que
// sondear: ahí la caída solo se nota por el log (Config.Falla).
func (v *Vigilante) siguePresente(ctx context.Context, o Observacion) Resultado {
	if !o.VivoPresunto || v.cfg.Puerto <= 0 {
		return v.estado
	}
	if v.responde(ctx) {
		v.sinRespuesta = 0
		return v.estado
	}
	v.sinRespuesta++
	if v.sinRespuesta >= maxSinRespuesta {
		return v.caer("dejó de responder en el puerto " + strconv.Itoa(v.cfg.Puerto))
	}
	return v.estado
}

// colaDe es lo que se conserva del final del texto para el paso siguiente: a lo
// sumo maxCola bytes y siempre desde el inicio de una línea. Si el recorte caería
// a mitad de una línea se sigue hasta el siguiente salto, y si no hay ninguno en
// la ventana (una sola línea más larga que la cola) se conserva solo el último
// byte, que no es un salto de línea: así el trozo que llegue después, que sigue
// esa misma línea, no se evalúa como inicio de línea para los patrones anclados
// con (?m)^, y el trozo de línea que quedaba antes tampoco hace de inicio.
func colaDe(texto string) string {
	if len(texto) <= maxCola {
		return texto
	}
	corte := len(texto) - maxCola
	if texto[corte-1] == '\n' {
		return texto[corte:]
	}
	i := strings.IndexByte(texto[corte:], '\n')
	if i < 0 {
		return texto[len(texto)-1:]
	}
	return texto[corte+i+1:]
}

// coincide busca un patrón de fallo. Los de la persona cuentan siempre; los
// base, solo mientras no esté listo.
func (v *Vigilante) coincide(texto string) (string, bool) {
	for _, f := range v.falla {
		if f.re.MatchString(texto) {
			return f.nombre, true
		}
	}
	if v.estado.Estado != Listo {
		for _, f := range v.base {
			if f.re.MatchString(texto) {
				return f.nombre, true
			}
		}
	}
	return "", false
}

// Abandonar da el arranque por caído por una razón ajena a las señales (quien
// vigila no puede comprobar el proceso). Es terminal, como cualquier caída.
func (v *Vigilante) Abandonar(motivo string) Resultado {
	if v.termino {
		return v.estado
	}
	return v.caer(motivo)
}

func (v *Vigilante) caer(motivo string) Resultado {
	v.estado = Resultado{Estado: Caido, Motivo: motivo}
	v.termino = true
	return v.estado
}

// declara dice si hay alguna señal de listo declarada.
func (v *Vigilante) declara() bool {
	return v.cfg.Puerto > 0 || v.cfg.Salud != "" || v.listoR != nil
}

// listo dice si se cumplen todas las señales declaradas. Sin ninguna, basta
// que el proceso lleve vivo la gracia.
func (v *Vigilante) listo(ctx context.Context, ahora time.Time) bool {
	if !v.declara() {
		return ahora.Sub(v.desde) >= v.gracia()
	}
	if v.listoR != nil && !v.visto {
		return false
	}
	return v.responde(ctx)
}

// responde sondea la señal de red declarada: la salud HTTP si hay ruta y, si no,
// el puerto. Sin ninguna de las dos (solo patrón de log) no hay nada que sondear
// y cuenta como que responde.
func (v *Vigilante) responde(ctx context.Context) bool {
	switch {
	case v.cfg.Salud != "":
		return v.sondas.Salud(ctx, v.cfg.Puerto, v.cfg.Salud)
	case v.cfg.Puerto > 0:
		return v.sondas.Puerto(ctx, v.cfg.Puerto)
	}
	return true
}

func (v *Vigilante) motivoListo() string {
	switch {
	case v.cfg.Salud != "":
		return "responde en " + v.cfg.Salud
	case v.listoR != nil && v.cfg.Puerto == 0:
		return "el log dijo que está listo"
	case v.cfg.Puerto > 0:
		return "escucha en el puerto " + strconv.Itoa(v.cfg.Puerto)
	}
	return "lleva vivo " + v.gracia().String()
}

// gracia es la efectiva: la de la configuración o GraciaSinSenales.
func (v *Vigilante) gracia() time.Duration {
	if v.cfg.Gracia > 0 {
		return v.cfg.Gracia
	}
	return GraciaSinSenales
}

// direcciones son las de loopback donde puede escuchar una app: algunas
// (Node reciente con «localhost») solo escuchan en IPv6.
func direcciones(puerto int) []string {
	p := strconv.Itoa(puerto)
	return []string{net.JoinHostPort("127.0.0.1", p), net.JoinHostPort("::1", p)}
}

// PuertoAbierto dice si algo acepta conexiones TCP en el puerto, por IPv4 o IPv6 de loopback.
func PuertoAbierto(ctx context.Context, puerto int) bool {
	if puerto < 1 || puerto > 65535 {
		return false
	}
	for _, d := range direcciones(puerto) {
		c, err := (&net.Dialer{Timeout: esperaSonda}).DialContext(ctx, "tcp", d)
		if err == nil {
			c.Close()
			return true
		}
	}
	return false
}

// SaludOK dice si GET ruta en el puerto de loopback responde 2xx o 3xx. No
// sigue redirecciones: una app que redirige a /login está viva.
func SaludOK(ctx context.Context, puerto int, ruta string) bool {
	if puerto < 1 || puerto > 65535 || validarRutaSalud(ruta) != nil {
		return false
	}
	cli := &http.Client{
		Timeout:       esperaSonda,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	for _, d := range direcciones(puerto) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+d+ruta, nil)
		if err != nil {
			return false
		}
		resp, err := cli.Do(req)
		if err != nil {
			continue
		}
		resp.Body.Close()
		if resp.StatusCode >= 200 && resp.StatusCode < 400 {
			return true
		}
		// Otro servidor, distinto de la app, puede contestar mal por IPv4 mientras
		// la app escucha por ::1: se prueba también la otra dirección.
	}
	return false
}
