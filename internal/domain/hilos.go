package domain

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Reglas puras de los hilos: cómo nace uno, a qué repos aplica, cuándo una
// sesión admite que se le sugiera uno y cuándo un hilo candidato es lo bastante
// parecido a lo que se trabajó. Sin almacenamiento ni red.

// Topes de un hilo.
const (
	MaxNombreHilo = 120 // caracteres
	MaxReposHilo  = 20
	maxSlugHilo   = 40
	// MaxNombreSugeridoHilo es lo que se toma del primer mensaje para nombrar
	// un hilo que se crea solo.
	MaxNombreSugeridoHilo = 60
	// ArchivarHiloDias es, por defecto, los días sin actividad desde los que un
	// hilo abierto se archiva (config.yaml: hilos.archivar_dias).
	ArchivarHiloDias = 14
)

// NuevoHilo crea un hilo abierto. El id es legible («checkout-3fa9»): el nombre
// en minúsculas sin acentos ni signos, más cuatro caracteres al azar para que
// dos hilos con el mismo nombre (uno ya cerrado, por ejemplo) no choquen.
// Recorta espacios, quita repos vacíos o repetidos y valida el resultado.
func NuevoHilo(workspace, nombre string, repos []string, ahora time.Time) (Hilo, error) {
	h := Hilo{
		ID: idDeHilo(nombre), Workspace: workspace, Nombre: strings.TrimSpace(nombre),
		Repos: limpiarRepos(repos), Estado: HiloAbierto, Creado: ahora,
	}
	if utf8.RuneCountInString(h.Nombre) > MaxNombreHilo {
		return Hilo{}, invalido("el nombre del hilo pasa de %d caracteres", MaxNombreHilo)
	}
	if len(h.Repos) > MaxReposHilo {
		return Hilo{}, invalido("un hilo admite a lo sumo %d repos", MaxReposHilo)
	}
	return h, h.Validar()
}

func idDeHilo(nombre string) string {
	var azar [2]byte
	_, _ = rand.Read(azar[:])
	slug := SlugHilo(nombre)
	if slug == "" {
		slug = "hilo"
	}
	return slug + "-" + hex.EncodeToString(azar[:])
}

// SlugHilo deja un nombre en minúsculas, sin acentos, con guiones entre
// palabras y de a lo sumo 40 bytes. Vacío si el nombre no tiene letras ni dígitos.
func SlugHilo(nombre string) string {
	var b strings.Builder
	guion := false
	for _, r := range strings.ToLower(plegarAcentos(nombre)) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			if guion && b.Len() > 0 {
				b.WriteByte('-')
			}
			guion = false
			b.WriteRune(r)
			continue
		}
		guion = true
	}
	s := b.String()
	if len(s) > maxSlugHilo {
		s = s[:maxSlugHilo]
		for !utf8.ValidString(s) { // no partir un carácter
			s = s[:len(s)-1]
		}
		s = strings.Trim(s, "-")
	}
	return s
}

var reemplazoAcentos = strings.NewReplacer(
	"á", "a", "é", "e", "í", "i", "ó", "o", "ú", "u", "ü", "u", "ñ", "n",
	"Á", "a", "É", "e", "Í", "i", "Ó", "o", "Ú", "u", "Ü", "u", "Ñ", "n",
)

func plegarAcentos(s string) string { return reemplazoAcentos.Replace(s) }

func limpiarRepos(repos []string) []string {
	var out []string
	vistos := map[string]bool{}
	for _, r := range repos {
		if r = strings.TrimSpace(r); r != "" && !vistos[r] {
			vistos[r] = true
			out = append(out, r)
		}
	}
	return out
}

// MismoNombreDeHilo dice si dos nombres son el mismo para quien los escribe:
// sin importar mayúsculas, acentos ni espacios de más.
func MismoNombreDeHilo(a, b string) bool {
	norm := func(s string) string { return strings.Join(strings.Fields(strings.ToLower(plegarAcentos(s))), " ") }
	return norm(a) == norm(b)
}

// Abierto dice si el hilo admite sesiones nuevas (también el archivado: asignarle
// una sesión lo devuelve a la vista).
func (h Hilo) Abierto() bool { return h.Estado == HiloAbierto }

// EstaArchivado dice si el hilo está guardado por falta de actividad.
func (h Hilo) EstaArchivado() bool { return !h.Archivado.IsZero() }

// Activo dice si el hilo está abierto y a la vista: es el que se lista como
// «abierto», se ofrece al cierre y se sugiere a las sesiones sueltas.
func (h Hilo) Activo() bool { return h.Abierto() && !h.EstaArchivado() }

// ArchivadoEn devuelve el hilo archivado en ese instante. Solo un hilo abierto se
// archiva; archivar uno ya archivado no cambia la fecha.
func (h Hilo) ArchivadoEn(ahora time.Time) Hilo {
	if !h.Abierto() || h.EstaArchivado() {
		return h
	}
	h.Archivado = ahora
	return h
}

// Reactivado devuelve el hilo otra vez a la vista.
func (h Hilo) Reactivado() Hilo {
	h.Archivado = time.Time{}
	return h
}

// ArchivarAntesDe es el instante anterior al cual la última actividad de un hilo
// abierto lo deja archivable: ahora menos los días indicados (0 o menos = el
// valor por defecto, ArchivarHiloDias).
func ArchivarAntesDe(ahora time.Time, dias int) time.Time {
	if dias <= 0 {
		dias = ArchivarHiloDias
	}
	return ahora.AddDate(0, 0, -dias)
}

// CarpetaDeSesion es la carpeta donde se trabajó la sesión (su worktree o raíz),
// limpia, o vacía si no se conoce.
func CarpetaDeSesion(s Sesion) string {
	if d := strings.TrimSpace(s.Dir); d != "" {
		return filepath.Clean(d)
	}
	return ""
}

// MismaCarpeta dice si dos carpetas son la misma. Una vacía no coincide con nada.
func MismaCarpeta(a, b string) bool {
	if strings.TrimSpace(a) == "" || strings.TrimSpace(b) == "" {
		return false
	}
	return filepath.Clean(a) == filepath.Clean(b)
}

// NombreSugeridoDeHilo propone el nombre de un hilo que se crea solo para una
// sesión suelta: la primera línea de lo que pidió la persona y, sin mensajes
// todavía, el nombre de su carpeta (o del repo, o uno genérico). Devuelve el
// nombre y si salió del mensaje (false = provisional, para renombrarlo cuando
// llegue el primero).
func NombreSugeridoDeHilo(prompt, carpeta, repo string) (nombre string, delMensaje bool) {
	if linea, _ := TituloDeTexto(strings.Join(strings.Fields(strings.SplitN(strings.TrimSpace(prompt), "\n", 2)[0]), " "), MaxNombreSugeridoHilo); linea != "" {
		return linea, true
	}
	if c := strings.TrimSpace(carpeta); c != "" {
		if b := filepath.Base(filepath.Clean(c)); b != "." && b != string(filepath.Separator) && b != "" {
			return b, false
		}
	}
	if r := strings.TrimSpace(repo); r != "" {
		return r, false
	}
	return "Sesión suelta", false
}

// NombreLibreDeHilo devuelve nombre si ningún hilo de la lista lo lleva (sin
// importar mayúsculas ni acentos); si no, le agrega « (2)», « (3)»… hasta que
// quede libre.
func NombreLibreDeHilo(nombre string, hilos []Hilo) string {
	libre := func(n string) bool {
		for _, h := range hilos {
			if MismoNombreDeHilo(h.Nombre, n) {
				return false
			}
		}
		return true
	}
	if libre(nombre) {
		return nombre
	}
	for i := 2; ; i++ {
		if n := fmt.Sprintf("%s (%d)", nombre, i); libre(n) {
			return n
		}
	}
}

// AplicaARepo dice si el hilo sirve para trabajo en ese repo: el que lo declara
// entre sus repos, o cualquiera si no limita a ninguno.
func (h Hilo) AplicaARepo(repo string) bool {
	if len(h.Repos) == 0 {
		return true
	}
	for _, r := range h.Repos {
		if r == repo {
			return true
		}
	}
	return false
}

// CerradoEn devuelve el hilo cerrado en ese instante. Cerrar uno ya cerrado no
// cambia la fecha de cierre.
func (h Hilo) CerradoEn(ahora time.Time) Hilo {
	if h.Estado == HiloCerrado {
		return h
	}
	h.Estado, h.Cerrado, h.Archivado = HiloCerrado, ahora, time.Time{}
	return h
}

// AdmiteSugerenciaDeHilo dice si a la sesión se le puede sugerir un hilo: no
// tiene ya uno y no cuelga de una tarjeta (el hilo es para el trabajo que no
// llega a ser tarjeta).
func (s Sesion) AdmiteSugerenciaDeHilo() bool {
	return s.Hilo == "" && s.Tarjeta == ""
}

// PuntajeMinimoHilo es el puntaje desde el que un hilo se sugiere para una
// sesión. Un término del nombre del hilo vale 2 y uno de lo que el hilo ya
// guarda vale 1: basta una palabra del nombre, o dos de su contenido.
const PuntajeMinimoHilo = 2

// CandidatoHilo es un hilo abierto con cuántos términos de lo trabajado en la
// sesión acertaron en su nombre y en las observaciones que ya tiene.
type CandidatoHilo struct {
	Hilo Hilo `json:"hilo"`
	// EnNombre son los términos distintos de la sesión que están en el nombre.
	EnNombre int `json:"en_nombre"`
	// EnContenido son los términos distintos, no contados ya en el nombre, que
	// están en las observaciones del hilo.
	EnContenido int `json:"en_contenido"`
	// MismaCarpeta dice que el hilo se trabaja en la carpeta de la sesión.
	MismaCarpeta bool `json:"misma_carpeta,omitempty"`
}

// Puntaje es 2 por cada término del nombre y 1 por cada uno del contenido, más
// el mínimo por trabajarse en la misma carpeta (basta para sugerirlo).
func (c CandidatoHilo) Puntaje() int {
	p := 2*c.EnNombre + c.EnContenido
	if c.MismaCarpeta {
		p += PuntajeMinimoHilo
	}
	return p
}

// HilosSugeridos filtra y ordena los candidatos: solo los abiertos que llegan
// al puntaje mínimo, el de mayor puntaje primero (a igual puntaje, el creado más
// recientemente), y a lo sumo max (0 = todos).
func HilosSugeridos(cands []CandidatoHilo, max int) []CandidatoHilo {
	var out []CandidatoHilo
	for _, c := range cands {
		if c.Hilo.Activo() && c.Puntaje() >= PuntajeMinimoHilo {
			out = append(out, c)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if pi, pj := out[i].Puntaje(), out[j].Puntaje(); pi != pj {
			return pi > pj
		}
		if !out[i].Hilo.Creado.Equal(out[j].Hilo.Creado) {
			return out[i].Hilo.Creado.After(out[j].Hilo.Creado)
		}
		return out[i].Hilo.ID < out[j].Hilo.ID
	})
	if max > 0 && len(out) > max {
		out = out[:max]
	}
	return out
}

// AdmiteSesiones dice si al hilo se le pueden sumar sesiones: el abierto y el
// terminado (sumarle una lo reabre: hay trabajo otra vez). El confirmado, no.
func (h Hilo) AdmiteSesiones() bool { return h.Estado == HiloAbierto || h.Estado == HiloTerminado }

// Terminado dice si el agente lo dio por terminado y falta que la persona lo confirme.
func (h Hilo) Terminado() bool { return h.Estado == HiloTerminado }

// TerminadoEn devuelve el hilo terminado (a la espera de que la persona lo
// confirme). Solo se termina uno abierto; el archivado vuelve a la vista.
func (h Hilo) TerminadoEn() Hilo {
	if h.Estado != HiloAbierto {
		return h
	}
	h.Estado, h.Archivado = HiloTerminado, time.Time{}
	return h
}

// Reabierto devuelve el hilo otra vez abierto y a la vista, sin fecha de cierre.
func (h Hilo) Reabierto() Hilo {
	h.Estado, h.Cerrado, h.Archivado = HiloAbierto, time.Time{}, time.Time{}
	return h
}

// Estados que ve la interfaz (EstadoVisible): los del hilo más «archivado», que
// es un abierto guardado por falta de actividad.
const HiloArchivadoVisible = "archivado"

// EstadoVisible es el estado del hilo tal como lo muestra la interfaz: abierto,
// terminado, confirmado o archivado (abierto pero guardado por falta de actividad).
func (h Hilo) EstadoVisible() string {
	e := NormalizarEstadoHilo(h.Estado)
	if e == HiloAbierto && h.EstaArchivado() {
		return HiloArchivadoVisible
	}
	return e
}

// ClaveHilo es la clave legible de un hilo: el prefijo, «-H» y el número con dos
// dígitos como mínimo («NUB-H07», «NUB-H123»). Vacía sin número.
func ClaveHilo(prefijo string, numero int) string {
	if numero <= 0 {
		return ""
	}
	return fmt.Sprintf("%s-H%02d", prefijo, numero)
}

// NumeroDeClaveHilo lee el número de una clave de hilo («NUB-H12» → 12, también
// «nub-h12»). ok es falso si ref no tiene esa forma. El prefijo no se comprueba:
// quien llama sabe de qué workspace es.
func NumeroDeClaveHilo(ref string) (prefijo string, numero int, ok bool) {
	ref = strings.TrimSpace(ref)
	i := strings.LastIndex(strings.ToUpper(ref), "-H")
	if i <= 0 || i+2 >= len(ref) {
		return "", 0, false
	}
	n := 0
	for _, r := range ref[i+2:] {
		if r < '0' || r > '9' || n > 1e8 {
			return "", 0, false
		}
		n = n*10 + int(r-'0')
	}
	if n <= 0 {
		return "", 0, false
	}
	return strings.ToUpper(ref[:i]), n, true
}

// PrefijoHilos es el prefijo de las claves de los hilos de un workspace: el del
// tablero o, sin tablero, el nombre del workspace en mayúsculas.
func PrefijoHilos(prefijoTablero, workspace string) string {
	if p := strings.TrimSpace(prefijoTablero); p != "" {
		return strings.ToUpper(p)
	}
	return strings.ToUpper(strings.TrimSpace(workspace))
}
