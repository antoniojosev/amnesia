package sensor

import (
	"regexp"
	"sort"
	"strings"
	"sync"
)

// marcaTachado reemplaza el valor de lo que parece un secreto (la misma que usa el
// inspector del entorno).
const marcaTachado = "••••••"

// nombreSensible son los trozos de nombre que delatan un secreto (los mismos
// criterios que las cabeceras y parámetros sensibles del inspector del entorno).
const nombreSensible = `(?:authorization|cookie|token|secret|password|passwd|api[-_]?key|private[-_]?key|access[-_]?key|signature|credential|session|csrf|xsrf|auth)`

var (
	// NOMBRE=valor, nombre: valor y --nombre valor, con el nombre sensible; el valor
	// puede ir entre comillas.
	reAsignacion = regexp.MustCompile(`(?i)([A-Za-z0-9_.-]*` + nombreSensible + `[A-Za-z0-9_.-]*)(\s*[=:]\s*)((?:(?:bearer|basic)\s+)?(?:"[^"]*"|'[^']*'|[^\s"']+))`)
	reFlag       = regexp.MustCompile(`(?i)(--?[A-Za-z0-9_.-]*` + nombreSensible + `[A-Za-z0-9_.-]*)(\s+)("[^"]*"|'[^']*'|[^\s"'-][^\s"']*)`)
	// Authorization: Bearer xxx / Basic xxx.
	reEsquema = regexp.MustCompile(`(?i)\b(bearer|basic)(\s+)[A-Za-z0-9._~+/=-]{8,}`)
	// Contraseña dentro de una URL: esquema://usuario:contraseña@host.
	reURLConClave = regexp.MustCompile(`(://[^\s:/@]+:)([^\s@/]+)(@)`)
	// Prefijos conocidos de claves (GitHub, OpenAI/Stripe, Slack, AWS, GitLab) y JWT.
	reClave = regexp.MustCompile(`\b(?:sk-[A-Za-z0-9_-]{8,}|gh[pousr]_[A-Za-z0-9]{16,}|github_pat_[A-Za-z0-9_]{16,}|xox[abprs]-[A-Za-z0-9-]{8,}|AKIA[0-9A-Z]{12,}|glpat-[A-Za-z0-9_-]{12,}|eyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]*)`)
)

// Tachar tapa los valores que parecen secretos de un texto libre (el mensaje que
// el agente muestra al pedir una aprobación, que suele ser un comando, o la
// salida de un comando de la terminal). Es un mínimo razonable, no una garantía:
// un secreto sin nombre ni formato conocido pasa.
func Tachar(s string) string {
	s = tacharConocidos(s)
	s = reAsignacion.ReplaceAllString(s, "${1}${2}"+marcaTachado)
	s = reFlag.ReplaceAllString(s, "${1}${2}"+marcaTachado)
	s = reEsquema.ReplaceAllString(s, "${1}${2}"+marcaTachado)
	s = reURLConClave.ReplaceAllString(s, "${1}"+marcaTachado+"${3}")
	return reClave.ReplaceAllString(s, marcaTachado)
}

// minSecreto es el largo mínimo de un valor conocido para tacharlo tal cual: uno
// más corto taparía palabras sueltas del texto.
const minSecreto = 8

var (
	reNombreSensible = regexp.MustCompile(`(?i)` + nombreSensible)
	muConocidos      sync.RWMutex
	conocidos        []string // de más largo a más corto
)

// RegistrarSecretos guarda, para tacharlos donde aparezcan, los valores de las
// variables con nombre de secreto (GRAFANA_TOKEN, AWS_SECRET_ACCESS_KEY…) de un
// entorno: el de la shell de la persona, que reciben sus agentes. Así un token
// que un agente copie en una nota, un relevo o un resumen no sale tal cual,
// aunque no tenga un formato conocido. Reemplaza lo registrado antes.
func RegistrarSecretos(env map[string]string) {
	vistos := map[string]bool{}
	var vals []string
	for k, v := range env {
		v = strings.TrimSpace(v)
		if !reNombreSensible.MatchString(k) || !pareceSecreto(v) || vistos[v] {
			continue
		}
		vistos[v] = true
		vals = append(vals, v)
	}
	sort.Slice(vals, func(i, j int) bool { return len(vals[i]) > len(vals[j]) })
	muConocidos.Lock()
	conocidos = vals
	muConocidos.Unlock()
}

// pareceSecreto descarta lo que no lo es aunque el nombre lo sugiera: rutas
// (SSH_AUTH_SOCK, DBUS_SESSION_BUS_ADDRESS), valores cortos y booleanos.
func pareceSecreto(v string) bool {
	if len(v) < minSecreto || strings.HasPrefix(v, "/") || strings.HasPrefix(v, "unix:") || strings.HasPrefix(v, "~") {
		return false
	}
	switch strings.ToLower(v) {
	case "true", "false", "enabled", "disabled":
		return false
	}
	return true
}

// TacharConocidos tapa solo los valores registrados con RegistrarSecretos: para
// textos que escribe la persona o el agente (notas, resúmenes), donde los
// patrones genéricos de Tachar taparían de más.
func TacharConocidos(s string) string { return tacharConocidos(s) }

func tacharConocidos(s string) string {
	muConocidos.RLock()
	vals := conocidos
	muConocidos.RUnlock()
	for _, v := range vals {
		if strings.Contains(s, v) {
			s = strings.ReplaceAll(s, v, marcaTachado)
		}
	}
	return s
}
