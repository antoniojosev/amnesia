// Package workspace define los workspaces de amnesia (host + raíz + identidad +
// repos + convención de worktrees + bootstrap) y el caso de uso Preparar.
package workspace

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/integraciones"
	"github.com/antoniojosev/amnesia/internal/permisos"
	"github.com/antoniojosev/amnesia/internal/yamlmigra"
	"gopkg.in/yaml.v3"
)

// Workspace es la configuración de un entorno de trabajo aislado.
type Workspace struct {
	Nombre    string    `yaml:"name"`
	Host      string    `yaml:"host"`
	Raiz      string    `yaml:"root"`
	Repos     Repos     `yaml:"repos"`
	Identidad Identidad `yaml:"identity"`
	Worktrees Worktrees `yaml:"worktrees"`
	Puertos   Puertos   `yaml:"ports"`
	Tablero   Tablero   `yaml:"board"`
	Cierre    Cierre    `yaml:"closing"`
	// Modelo es el modelo de las sesiones de claude de este workspace (--model).
	// Vacío = ModeloPorDefecto. Una petición concreta puede sobreescribirlo.
	Modelo string `yaml:"model,omitempty"`
	// Memoria son los valores por defecto de la configuración de memoria del
	// workspace (§5, §6 y §10 del plan). La configuración guardada por la API
	// (PUT /api/workspaces/{ws}/memoria/config) manda campo a campo sobre estos.
	Memoria Memoria `yaml:"memory,omitempty"`
	// Commits (invisible | visible) es la forma corta de memory.commits: cómo
	// se relacionan los commits con las tarjetas. Vacío = el defecto (invisible).
	// Declararlo en los dos sitios con valores distintos es un error de Validar.
	Commits string `yaml:"commits,omitempty"`
	// Integraciones fija, para este workspace, la configuración de pm, de las
	// herramientas de errores y de secretos, por encima de la del daemon
	// (config.yaml). Vacío = la del daemon.
	Integraciones integraciones.Config `yaml:"integrations,omitempty"`
	// Limpieza fija el ciclo de vida de los entornos de las tarjetas terminadas
	// (vacío = los defectos de amnesia).
	Limpieza Limpieza `yaml:"cleanup,omitempty"`
	// Contexto es la carpeta de contexto que heredan las sesiones (ver contexto.go).
	Contexto Contexto `yaml:"context,omitempty"`
	// Permisos fija cómo se deciden los permisos de los agentes de este workspace
	// desde la interfaz (vacío = lo del daemon).
	Permisos Permisos `yaml:"permissions,omitempty"`
	// PRs ajusta cómo se detectan los pull requests de las tarjetas.
	PRs PRs `yaml:"prs,omitempty"`
	// Entorno fija qué reciben sus terminales y agentes del entorno de la shell
	// de la persona (vacío = todo, como una terminal abierta a mano).
	Entorno Entorno `yaml:"environment,omitempty"`
	// AccesoGeneral es lo que el asistente de la Terminal general (y todo agente
	// que hable por el MCP de la interfaz) puede hacer en este workspace: full,
	// delegate, view o none. Vacío = el del host (general_access de config.yaml),
	// y si tampoco, full. Lo aplica el daemon de este workspace (ver
	// internal/transport/general); es una barrera para agentes que cooperan, no
	// frente a un proceso del mismo usuario.
	AccesoGeneral string `yaml:"general_access,omitempty"`
}

// Niveles de general_access.
const (
	AccesoTotal   = "full"
	AccesoDelegar = "delegate"
	AccesoVer     = "view"
	AccesoNinguno = "none"
)

// ValidarAccesoGeneral comprueba un valor de general_access ("" = heredado).
func ValidarAccesoGeneral(v string) error {
	switch v {
	case "", AccesoTotal, AccesoDelegar, AccesoVer, AccesoNinguno:
		return nil
	}
	return fmt.Errorf("general_access %q no válido (full | delegate | view | none)", v)
}

// PRs son los ajustes de la detección de pull requests de un workspace.
type PRs struct {
	// RamaQA es la rama de QA: un PR fusionado en ella cuenta como «en QA».
	// Vacío = «qa» si el repo la tiene (local o en origin); si no, sin QA.
	RamaQA string `yaml:"qa_branch,omitempty"`
}

// Permisos son los ajustes de permisos de un workspace.
type Permisos struct {
	// Destructivos son los comandos que en este workspace siempre piden
	// confirmación, aunque la persona haya dicho «siempre» para su herramienta.
	// Reemplaza a la lista del daemon y a la de por defecto (rm -rf, git push
	// --force, git reset --hard, DROP, TRUNCATE). Vacío = la del daemon.
	Destructivos []string `yaml:"destructive,omitempty"`
}

// Limpieza es el ciclo de vida de los entornos de este workspace. El apagado de
// los entornos de una tarjeta hecha o descartada no se configura: es siempre.
type Limpieza struct {
	// DestruirDias son los días que el entorno apagado de una tarjeta hecha o
	// descartada espera antes de que amnesia lo destruya. 0 = el defecto
	// (domain.DiasDestruirPorDefecto, 7); -1 = no destruir nunca por tiempo.
	DestruirDias int `yaml:"destroy_days,omitempty"`
}

// ModeloPorDefecto es el modelo de las sesiones cuando ni el workspace ni la
// petición fijan otro: planifica con Opus y ejecuta con Sonnet.
const ModeloPorDefecto = "opusplan"

// ModeloValido acepta un alias o id de modelo (opusplan, sonnet, opus[1m],
// claude-sonnet-4-5…): nada que empiece por "-" ni con espacios, para que no
// pueda pasar por opción de la línea de comandos. La regla vive en el dominio
// porque también valida el campo "modelo" de las tarjetas.
func ModeloValido(m string) bool { return domain.ModeloValido(m) }

// ModeloSesion resuelve el --model de una sesión por prioridad: la petición
// explícita, luego el modelo de la tarjeta (vacío si la sesión no cuelga de
// una), luego el del workspace y por último ModeloPorDefecto.
func (ws Workspace) ModeloSesion(peticion, tarjeta string) string {
	switch {
	case peticion != "":
		return peticion
	case tarjeta != "":
		return tarjeta
	case ws.Modelo != "":
		return ws.Modelo
	}
	return ModeloPorDefecto
}

// Repos separa los repos donde se trabaja de los que solo dan contexto.
type Repos struct {
	Gestionados []string `yaml:"managed"`
	Contexto    []string `yaml:"context"`
}

// Identidad aísla las credenciales del workspace.
type Identidad struct {
	ClaudeConfigDir string `yaml:"claude_config_dir"`
	GhConfigDir     string `yaml:"gh_config_dir"`
	// Env mapea NOMBRE -> ruta absoluta a un archivo; nunca valores secretos.
	Env map[string]string `yaml:"env"`
	// GitNombre y GitCorreo firman los commits que se hacen en el workspace
	// (GIT_AUTHOR_* y GIT_COMMITTER_*): separan, p. ej., lo de la empresa de lo
	// personal sin tocar el ~/.gitconfig. Vacíos = los de git.
	GitNombre string `yaml:"git_name,omitempty"`
	GitCorreo string `yaml:"git_email,omitempty"`
	// LlaveSSH es la llave privada con que git habla con los remotos del
	// workspace (GIT_SSH_COMMAND con IdentitiesOnly). Ruta absoluta; vacía = la
	// del agente o ~/.ssh.
	LlaveSSH string `yaml:"ssh_key,omitempty"`
}

// Worktrees es la convención de ramas y rutas por tarjeta.
type Worktrees struct {
	Ruta           string `yaml:"path"`
	Rama           string `yaml:"branch"`
	BasePorDefecto string `yaml:"default_base"`
	Bootstrap      string `yaml:"bootstrap"`
}

// Puertos es el rango reservable (ambos inclusive).
type Puertos struct {
	Desde int `yaml:"from"`
	Hasta int `yaml:"to"`
}

// Memoria son los valores por defecto de la memoria del workspace. Un campo
// vacío o en cero significa «el defecto de amnesia» (ver domain.ConfigMemoria).
type Memoria struct {
	// PorMensaje: apagado | conservador | amplio.
	PorMensaje string `yaml:"per_message,omitempty"`
	// PaqueteChars es el presupuesto del paquete de SessionStart, en caracteres.
	PaqueteChars int `yaml:"package_chars,omitempty"`
	// Commits: invisible | visible.
	Commits string `yaml:"commits,omitempty"`
}

// Config devuelve estos valores como configuración de memoria, sin aplicar defectos.
func (m Memoria) Config() domain.ConfigMemoria {
	return domain.ConfigMemoria{PorMensaje: domain.ModoMensaje(m.PorMensaje), PaqueteChars: m.PaqueteChars, Commits: m.Commits}
}

// ConfigMemoria devuelve los valores por defecto de memoria del workspace tal
// como los declara su yaml, sin aplicar los de amnesia: el bloque `memory:` y
// el `commits:` de la raíz (que vale para el modo de commits si memory.commits
// no lo fija).
func (ws Workspace) ConfigMemoria() domain.ConfigMemoria {
	c := ws.Memoria.Config()
	if c.Commits == "" {
		c.Commits = ws.Commits
	}
	return c
}

// Tablero identifica el tablero de tarjetas del workspace.
type Tablero struct {
	ID      string `yaml:"id"`
	Prefijo string `yaml:"prefix"`
}

// Cierre configura el cierre de tarjeta.
type Cierre struct {
	Modelo     string `yaml:"model"`
	Bloqueante bool   `yaml:"blocking"`
}

// Migracion es el mapa de claves antiguas (en español) → nuevas del yaml de un
// workspace, para yamlmigra. Cargar lo aplica y reescribe
// el archivo con copia <archivo>.antes-idioma; los editores en sitio (repos,
// tablero, contexto) lo aplican al nodo antes de buscar sus claves.
var Migracion = yamlmigra.Unir(yamlmigra.Mapa{
	"nombre":                     "name",
	"raiz":                       "root",
	"repos.gestionados":          "managed",
	"repos.contexto":             "context",
	"identidad":                  "identity",
	"worktrees.ruta":             "path",
	"worktrees.rama":             "branch",
	"worktrees.base_por_defecto": "default_base",
	"puertos":                    "ports",
	"ports.desde":                "from",
	"ports.hasta":                "to",
	"tablero":                    "board",
	"board.prefijo":              "prefix",
	"cierre":                     "closing",
	"closing.modelo":             "model",
	"closing.bloqueante":         "blocking",
	"modelo":                     "model",
	"memoria":                    "memory",
	"memory.por_mensaje":         "per_message",
	"memory.paquete_chars":       "package_chars",
	"integraciones":              "integrations",
	"limpieza":                   "cleanup",
	"cleanup.destruir_dias":      "destroy_days",
	"contexto":                   "context",
	"context.carpeta":            "folder",
	"context.memoria_compartida": "shared_memory",
	"permisos":                   "permissions",
	"permissions.destructivos":   "destructive",
	"prs.rama_qa":                "qa_branch",
	"entorno":                    "environment",
	"environment.excluir":        "exclude",
}, integraciones.Migracion("integrations"))

// Cargar lee todos los *.yaml de dir (no recursivo), ordenados por nombre de
// archivo. No valida; usa Validar sobre cada uno. Un archivo con las claves
// antiguas se migra y se reescribe (ver Migracion).
func Cargar(dir string) ([]Workspace, error) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var res []Workspace
	for _, e := range ents {
		if e.IsDir() || filepath.Ext(e.Name()) != ".yaml" {
			continue
		}
		ruta := filepath.Join(dir, e.Name())
		b, err := os.ReadFile(ruta)
		if err != nil {
			return nil, err
		}
		b = yamlmigra.Archivo(ruta, b, Migracion)
		var ws Workspace
		if err := yaml.Unmarshal(b, &ws); err != nil {
			return nil, fmt.Errorf("%s: %w", e.Name(), err)
		}
		res = append(res, ws)
	}
	return res, nil
}

var placeholderRe = regexp.MustCompile(`\{([^{}]*)\}`)

var placeholdersValidos = map[string]bool{"raiz": true, "repo": true, "slug": true, "id": true, "titulo": true, "tipo": true}

// Tipos es el vocabulario del tipo de trabajo, que da el prefijo de la rama ({tipo}).
var Tipos = []string{"feature", "fix", "chore", "refactor", "docs", "test"}

// TipoPorDefecto es el tipo cuando nadie lo elige.
const TipoPorDefecto = "feature"

// TipoValido dice si t es uno de Tipos.
func TipoValido(t string) bool { return contiene(Tipos, t) }

// validarPlantilla comprueba los placeholders; {tipo} solo vale en la rama.
func validarPlantilla(campo, tpl string, tipo bool) error {
	if tpl == "" {
		return fmt.Errorf("%s vacío", campo)
	}
	for _, m := range placeholderRe.FindAllStringSubmatch(tpl, -1) {
		if !placeholdersValidos[m[1]] || (m[1] == "tipo" && !tipo) {
			return fmt.Errorf("%s: placeholder {%s} inválido", campo, m[1])
		}
	}
	rest := placeholderRe.ReplaceAllString(tpl, "")
	if strings.ContainsAny(rest, "{}") {
		return fmt.Errorf("%s: llaves sin cerrar", campo)
	}
	return nil
}

// Validar devuelve todos los problemas encontrados unidos con errors.Join.
// Comprueba el sistema de archivos (raíz y repos).
func Validar(ws Workspace) error {
	var errs []error
	add := func(f string, a ...any) { errs = append(errs, fmt.Errorf(f, a...)) }

	if strings.TrimSpace(ws.Nombre) == "" {
		add("name vacío")
	}
	if err := ValidarAccesoGeneral(ws.AccesoGeneral); err != nil {
		add("%v", err)
	}
	if strings.ContainsAny(ws.Identidad.GitNombre+ws.Identidad.GitCorreo, "\r\n\x00") {
		add("identity.git_name/git_email con saltos de línea")
	}
	if c := ws.Identidad.GitCorreo; c != "" && !strings.Contains(c, "@") {
		add("identity.git_email %q no parece un correo", c)
	}
	if k := ws.Identidad.LlaveSSH; k != "" && (!filepath.IsAbs(k) || strings.ContainsAny(k, "\r\n\x00")) {
		add("identity.ssh_key debe ser una ruta absoluta: %q", k)
	}
	repoOK := false
	switch {
	case !filepath.IsAbs(ws.Raiz):
		add("root debe ser absoluta: %q", ws.Raiz)
	default:
		if st, err := os.Stat(ws.Raiz); err != nil || !st.IsDir() {
			add("root no existe o no es directorio: %q", ws.Raiz)
		} else {
			repoOK = true
		}
	}
	if repoOK {
		for _, r := range ws.Repos.Gestionados {
			if r == "" || strings.ContainsAny(r, `/\`) || r == "." || r == ".." {
				add("repo gestionado con nombre inválido: %q", r)
				continue
			}
			p := filepath.Join(ws.Raiz, r)
			if _, err := os.Stat(filepath.Join(p, ".git")); err != nil {
				add("repo gestionado %q no es un repo git bajo la raíz", r)
			}
		}
	}
	if ws.Modelo != "" && !ModeloValido(ws.Modelo) {
		add("modelo inválido: %q", ws.Modelo)
	}
	if ws.Commits != "" && ws.Memoria.Commits != "" && ws.Commits != ws.Memoria.Commits {
		add("commits (%q) y memory.commits (%q) dicen cosas distintas: declara uno solo", ws.Commits, ws.Memoria.Commits)
	}
	if err := ws.ConfigMemoria().Normalizada().Validar(); err != nil {
		add("memory: %v", err)
	}
	if err := ws.Integraciones.Validar(); err != nil {
		errs = append(errs, err)
	}
	if err := permisos.ValidarPatrones(ws.Permisos.Destructivos); err != nil {
		add("permissions.destructive: %v", err)
	}
	if ws.Limpieza.DestruirDias < domain.NuncaDestruir {
		add("cleanup.destroy_days inválido: %d (0 = el defecto, -1 = nunca)", ws.Limpieza.DestruirDias)
	}
	if err := validarPlantilla("worktrees.path", ws.Worktrees.Ruta, false); err != nil {
		errs = append(errs, err)
	}
	if err := validarPlantilla("worktrees.branch", ws.Worktrees.Rama, true); err != nil {
		errs = append(errs, err)
	}
	if r := ws.PRs.RamaQA; r != "" && (strings.HasPrefix(r, "-") || strings.ContainsAny(r, " \t\n~^:?*[\\")) {
		add("prs.qa_branch no es un nombre de rama válido: %q", r)
	}
	if err := ws.Entorno.validar(); err != nil {
		errs = append(errs, err)
	}
	if c := ws.Contexto.Carpeta; c != "" && !filepath.IsAbs(c) {
		add("context.folder debe ser ruta absoluta: %q", c)
	}
	if b := ws.Worktrees.Bootstrap; b != "" && !filepath.IsAbs(b) {
		add("worktrees.bootstrap debe ser ruta absoluta: %q", b)
	}
	if p := ws.Puertos; p.Desde < 1 || p.Hasta > 65535 || p.Desde > p.Hasta {
		add("ports: rango inválido: %d-%d", p.Desde, p.Hasta)
	}
	nombres := make([]string, 0, len(ws.Identidad.Env))
	for k := range ws.Identidad.Env {
		nombres = append(nombres, k)
	}
	sort.Strings(nombres)
	for _, k := range nombres {
		if !envNombreRe.MatchString(k) {
			add("identity.env: nombre inválido %q", k)
		}
		if !filepath.IsAbs(ws.Identidad.Env[k]) {
			add("identity.env.%s debe ser una ruta absoluta a un archivo (nunca el valor)", k)
		}
	}
	return errors.Join(errs...)
}

var envNombreRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// Slug construye "per-012-mapa-por-estado": minúsculas, ascii, guiones, máx 48.
// Con id vacío da solo el título ("mapa-por-estado").
func Slug(id, titulo string) string {
	s := slugify(id + " " + titulo)
	if len(s) > 48 {
		s = strings.Trim(s[:48], "-")
	}
	return s
}

var plegado = strings.NewReplacer(
	"á", "a", "à", "a", "ä", "a", "â", "a", "ã", "a", "å", "a",
	"é", "e", "è", "e", "ë", "e", "ê", "e",
	"í", "i", "ì", "i", "ï", "i", "î", "i",
	"ó", "o", "ò", "o", "ö", "o", "ô", "o", "õ", "o",
	"ú", "u", "ù", "u", "ü", "u", "û", "u",
	"ñ", "n", "ç", "c", "ß", "ss",
)

func slugify(s string) string {
	s = plegado.Replace(strings.ToLower(s))
	var b strings.Builder
	guion := true // evita guion inicial
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			guion = false
		} else if !guion {
			b.WriteByte('-')
			guion = true
		}
	}
	return strings.Trim(b.String(), "-")
}

var slugDadoRe = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// SlugValido acepta un slug kebab-case ascii de hasta 48 caracteres.
func SlugValido(s string) bool { return len(s) <= 48 && slugDadoRe.MatchString(s) }

// expandir rellena la plantilla. {titulo} es el slug sin el id delante (para ramas
// sin el id de la tarjeta); si no queda nada, vale el slug entero.
func expandir(tpl, raiz, repo, slug, id, tipo string) string {
	titulo := strings.TrimPrefix(strings.TrimPrefix(slug, slugify(id)), "-")
	if titulo == "" || id == "" {
		titulo = slug
	}
	return strings.NewReplacer("{raiz}", raiz, "{repo}", repo, "{slug}", slug, "{id}", slugify(id), "{titulo}", titulo, "{tipo}", tipo).Replace(tpl)
}

// ResolverRuta devuelve la ruta absoluta del worktree. Una plantilla relativa
// se interpreta desde la raíz del workspace (por eso el ejemplo lleva {repo}
// al principio: "{repo}/.claude/worktrees/{slug}" cae dentro del repo).
func ResolverRuta(ws Workspace, repo, slug, id string) string {
	p := expandir(ws.Worktrees.Ruta, ws.Raiz, repo, slug, id, "")
	if !filepath.IsAbs(p) {
		p = filepath.Join(ws.Raiz, p)
	}
	return filepath.Clean(p)
}

// ResolverRama devuelve el nombre de la rama de la tarjeta. tipo vacío = feature;
// si la plantilla no lleva {tipo}, se ignora.
func ResolverRama(ws Workspace, repo, slug, id, tipo string) string {
	if tipo == "" {
		tipo = TipoPorDefecto
	}
	return expandir(ws.Worktrees.Rama, ws.Raiz, repo, slug, id, tipo)
}
