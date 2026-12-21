// Package manifiesto dice cómo se arranca el entorno de un repo.
//
// Un repo ya suele traer su propia descripción: un devcontainer.json, un
// compose.yaml, un package.json. Este paquete las lee como están, detecta el
// stack por sus archivos y arma un borrador que la persona confirma o corrige.
// Lo que esas fuentes no cubren (el comando de un repo sin manifiesto, la
// receta, las acciones, los tests, los límites) se guarda en el manifiesto
// propio del workspace:
//
//	<home>/workspaces/<workspace>/entornos/<repo>.yaml
//
// Nunca se escribe en el repo: no se le impone a un proyecto ajeno la forma de
// trabajar de quien lo usa.
//
// El paquete solo lee archivos; no ejecuta nada ni abre puertos. Lo que el
// manifiesto declara (comandos, recetas, acciones) lo ejecutan, más adelante,
// las piezas de arranque, con los comandos tal como están escritos aquí: nunca
// se arma una línea de comandos con texto de la petición.
package manifiesto

import (
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/antoniojosev/amnesia/internal/yamlmigra"
	"gopkg.in/yaml.v3"
)

// Origen del manifiesto efectivo de un repo.
const (
	OrigenDevcontainer = "devcontainer" // el repo trae un devcontainer.json
	OrigenCompose      = "compose"      // el repo trae un compose.yaml
	OrigenPropio       = "propio"       // lo guardó la persona en el workspace
	// OrigenNinguno: ni el repo ni el workspace declaran nada. Si el borrador
	// trae nivel 1 es porque el stack se detectó por sus archivos (package.json,
	// go.mod…); con nivel 0, ni eso.
	OrigenNinguno = "ninguno"
)

// Niveles de arranque.
const (
	NivelObservar = 0 // solo observar lo que la persona lance
	NivelProceso  = 1 // un comando
	NivelCompose  = 2 // compose o devcontainer sobre Docker
	NivelReceta   = 3 // un script con up, down, status y logs
)

// ErrInvalido envuelve los errores de un manifiesto mal escrito: son del
// cliente (400), no del servidor.
var ErrInvalido = errors.New("manifiesto inválido")

// Manifiesto es lo que hace falta saber para arrancar el entorno de un repo.
// Todos los campos son opcionales salvo los que pide cada nivel (ver Validar).
// Es el contenido del archivo propio y la forma del borrador.
//
//	level: 2
//	compose: [compose.yaml]
//	app: { service: api, internal_port: 8000, ready: /up }
//	data: { type: postgres, service: db }
//	tests: php artisan test
//	actions: { "Recargar datos": seed }
//
// Las claves yaml van en inglés; los campos JSON de la API siguen en español.
// Un archivo con las claves antiguas se lee igual (Migracion).
type Manifiesto struct {
	// Origen lo pone el paquete al leer; en el archivo propio no se escribe.
	Origen string `yaml:"-" json:"origen"`
	Nivel  int    `yaml:"level" json:"nivel"`
	// Stack es el nombre del stack detectado o declarado ("node/next", "go"…).
	Stack string `yaml:"stack,omitempty" json:"stack,omitempty"`
	// Dir es la subcarpeta del repo desde donde se arranca (vacío = la raíz).
	Dir string `yaml:"dir,omitempty" json:"dir,omitempty"`
	// Comando (nivel 1) se divide en argumentos como lo haría un shell con
	// comillas pero sin interpretarlo: ni pipes, ni redirecciones, ni variables.
	// Quien las necesite escribe `sh -c '...'` a propósito.
	Comando string `yaml:"command,omitempty" json:"comando,omitempty"`
	// Compose (nivel 2) son los archivos compose, relativos al repo, en el orden
	// en que se combinan.
	Compose Lista `yaml:"compose,omitempty" json:"compose,omitempty"`
	// Devcontainer es la ruta, relativa al repo, del devcontainer.json (nivel 2).
	Devcontainer string `yaml:"devcontainer,omitempty" json:"devcontainer,omitempty"`
	// Receta (nivel 3) es el script con up, down, status y logs. Puede ser
	// relativo al repo o absoluto (las recetas viven fuera del repo).
	Receta string `yaml:"recipe,omitempty" json:"receta,omitempty"`
	// Preparar son comandos que se corren una vez al crear el entorno
	// (postCreateCommand de un devcontainer, por ejemplo), con las mismas
	// reglas que Comando.
	Preparar []string `yaml:"prepare,omitempty" json:"preparar,omitempty"`
	// Puertos son los puertos que el manifiesto declara (forwardPorts).
	Puertos  []int             `yaml:"ports,omitempty" json:"puertos,omitempty"`
	App      *App              `yaml:"app,omitempty" json:"app,omitempty"`
	Datos    *Datos            `yaml:"data,omitempty" json:"datos,omitempty"`
	Acciones map[string]string `yaml:"actions,omitempty" json:"acciones,omitempty"`
	// Tests es el comando que corre las pruebas del repo.
	Tests   string   `yaml:"tests,omitempty" json:"tests,omitempty"`
	Limites *Limites `yaml:"limits,omitempty" json:"limites,omitempty"`
}

// App es el puerto «principal» del entorno: el que muestra el navegador.
type App struct {
	// Servicio es el servicio compose que sirve la app.
	Servicio string `yaml:"service,omitempty" json:"servicio,omitempty"`
	// Puerto es el puerto en el que el stack escucha por defecto (0 = se
	// desconoce). Con compose, PuertoInterno es el del contenedor.
	Puerto        int `yaml:"port,omitempty" json:"puerto,omitempty"`
	PuertoInterno int `yaml:"internal_port,omitempty" json:"puerto_interno,omitempty"`
	// Listo es la ruta de salud HTTP (/health) con la que se sabe que arrancó.
	Listo string `yaml:"ready,omitempty" json:"listo,omitempty"`
	// ListoLog es la expresión regular de la línea de log con la que se sabe que
	// arrancó («ready in», «Listening on»). Si también hay Listo, se piden las dos.
	ListoLog string `yaml:"ready_log,omitempty" json:"listo_log,omitempty"`
	// Falla es la expresión regular de la línea de log con la que se sabe que
	// cayó. Se suma a los patrones de fallo que amnesia ya conoce.
	Falla string `yaml:"fails,omitempty" json:"falla,omitempty"`
}

// Tipos de datos que se reconocen.
const (
	DatosPostgres = "postgres"
	DatosMySQL    = "mysql"
	DatosRedis    = "redis"
	DatosMongo    = "mongodb"
)

// Datos es el servicio de datos del entorno.
type Datos struct {
	Tipo     string `yaml:"type,omitempty" json:"tipo,omitempty"`
	Servicio string `yaml:"service,omitempty" json:"servicio,omitempty"`
	// Cargar es el comando que deja datos de prueba.
	Cargar string `yaml:"load,omitempty" json:"cargar,omitempty"`
}

// Limites de recursos del entorno (vacío = sin límite).
type Limites struct {
	CPUs    float64 `yaml:"cpus,omitempty" json:"cpus,omitempty"`
	Memoria string  `yaml:"memory,omitempty" json:"memoria,omitempty"` // 512M, 2G
}

// Migracion es el mapa de claves antiguas (en español) → nuevas del manifiesto
// para yamlmigra. El archivo propio se migra solo en
// memoria al leerlo, con un aviso; queda con las claves nuevas al guardarlo.
var Migracion = yamlmigra.Mapa{
	"nivel":              "level",
	"comando":            "command",
	"receta":             "recipe",
	"preparar":           "prepare",
	"puertos":            "ports",
	"datos":              "data",
	"acciones":           "actions",
	"limites":            "limits",
	"app.servicio":       "service",
	"app.puerto":         "port",
	"app.puerto_interno": "internal_port",
	"app.listo":          "ready",
	"app.listo_log":      "ready_log",
	"app.falla":          "fails",
	"data.tipo":          "type",
	"data.servicio":      "service",
	"data.cargar":        "load",
	"limits.memoria":     "memory",
}

// Lista es una lista de textos que en el YAML puede escribirse como un solo
// texto (compose: compose.yaml) o como lista.
type Lista []string

// UnmarshalYAML acepta un texto o una lista de textos.
func (l *Lista) UnmarshalYAML(n *yaml.Node) error {
	switch n.Kind {
	case yaml.ScalarNode:
		var s string
		if err := n.Decode(&s); err != nil {
			return err
		}
		*l = Lista{s}
	case yaml.SequenceNode:
		var v []string
		if err := n.Decode(&v); err != nil {
			return err
		}
		*l = v
	default:
		return errors.New("debe ser un texto o una lista de textos")
	}
	return nil
}

const (
	maxTexto    = 4096 // un comando, una ruta
	maxPasos    = 20   // comandos de preparación
	maxAcciones = 50
	maxNombre   = 80
	maxPuertos  = 64
)

var (
	memoriaRe  = regexp.MustCompile(`^[1-9][0-9]*[KkMmGg]?$`)
	servicioRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,99}$`)
)

// Validar comprueba el manifiesto sin tocar el sistema de archivos: forma,
// tamaños, caracteres de control y rutas que escapan del repo. Los errores
// envuelven ErrInvalido y nombran el campo; no repiten el contenido de los
// comandos, que pueden llevar credenciales.
func (m Manifiesto) Validar() error {
	var errs []error
	mal := func(campo, motivo string) { errs = append(errs, fmt.Errorf("%s: %s", campo, motivo)) }
	linea := func(campo, v string) {
		switch {
		case len(v) > maxTexto:
			mal(campo, "demasiado largo")
		case tieneControl(v):
			mal(campo, "no puede llevar saltos de línea ni caracteres de control")
		}
	}
	rel := func(campo, v string) {
		linea(campo, v)
		if v != "" && !RutaRelativa(v) {
			mal(campo, "debe ser una ruta relativa al repo que no salga de él")
		}
	}

	if m.Nivel < NivelObservar || m.Nivel > NivelReceta {
		mal("nivel", "debe ser 0 (observar), 1 (proceso), 2 (compose o devcontainer) o 3 (receta)")
	}
	linea("stack", m.Stack)
	rel("dir", m.Dir)
	linea("comando", m.Comando)
	if len(m.Compose) > 10 {
		mal("compose", "demasiados archivos")
	}
	for _, c := range m.Compose {
		rel("compose", c)
		if c == "" {
			mal("compose", "hay un archivo vacío")
		}
	}
	rel("devcontainer", m.Devcontainer)
	if m.Receta != "" && !esAbsoluta(m.Receta) {
		rel("receta", m.Receta) // una receta relativa es del repo y no puede salir de él
	} else {
		linea("receta", m.Receta)
	}
	if len(m.Preparar) > maxPasos {
		mal("preparar", "demasiados comandos")
	}
	for _, p := range m.Preparar {
		linea("preparar", p)
	}
	if len(m.Puertos) > maxPuertos {
		mal("puertos", "demasiados puertos")
	}
	for _, p := range m.Puertos {
		if p < 1 || p > 65535 {
			mal("puertos", fmt.Sprintf("%d no es un puerto", p))
		}
	}
	if a := m.App; a != nil {
		if a.Servicio != "" && !servicioRe.MatchString(a.Servicio) {
			mal("app.servicio", "nombre de servicio inválido")
		}
		for _, c := range []struct {
			campo string
			p     int
		}{{"app.puerto", a.Puerto}, {"app.puerto_interno", a.PuertoInterno}} {
			if c.p < 0 || c.p > 65535 {
				mal(c.campo, fmt.Sprintf("%d no es un puerto", c.p))
			}
		}
		linea("app.listo", a.Listo)
		if a.Listo != "" && (!strings.HasPrefix(a.Listo, "/") || strings.HasPrefix(a.Listo, "//") || strings.ContainsAny(a.Listo, " \t")) {
			mal("app.listo", "debe ser una ruta que empiece con una sola «/» (por ejemplo /health)")
		}
		linea("app.listo_log", a.ListoLog)
		linea("app.falla", a.Falla)
		// En un slice y no en un mapa: el orden de los errores no cambia entre corridas.
		for _, c := range []struct{ campo, expr string }{{"app.listo_log", a.ListoLog}, {"app.falla", a.Falla}} {
			if _, err := regexp.Compile(c.expr); err != nil {
				mal(c.campo, "no es una expresión regular válida")
			}
		}
	}
	if d := m.Datos; d != nil {
		switch d.Tipo {
		case "", DatosPostgres, DatosMySQL, DatosRedis, DatosMongo:
		default:
			mal("datos.tipo", "desconocido (postgres, mysql, redis o mongodb)")
		}
		if d.Servicio != "" && !servicioRe.MatchString(d.Servicio) {
			mal("datos.servicio", "nombre de servicio inválido")
		}
		linea("datos.cargar", d.Cargar)
	}
	if len(m.Acciones) > maxAcciones {
		mal("acciones", "demasiadas acciones")
	}
	for nombre, v := range m.Acciones {
		switch {
		case strings.TrimSpace(nombre) == "" || len(nombre) > maxNombre || tieneControl(nombre):
			mal("acciones", "el nombre de una acción va entre 1 y 80 caracteres, sin saltos de línea")
		case strings.TrimSpace(v) == "":
			mal("acciones", "una acción no puede ir vacía")
		default:
			linea("acciones", v)
		}
	}
	linea("tests", m.Tests)
	if l := m.Limites; l != nil {
		if l.CPUs < 0 || l.CPUs > 1024 {
			mal("limites.cpus", "fuera de rango")
		}
		if l.Memoria != "" && !memoriaRe.MatchString(l.Memoria) {
			mal("limites.memoria", "formato inválido (512M, 2G)")
		}
	}

	// Lo que cada nivel necesita para poder arrancar.
	switch m.Nivel {
	case NivelProceso:
		if strings.TrimSpace(m.Comando) == "" {
			mal("comando", "el nivel 1 necesita un comando")
		}
	case NivelCompose:
		if len(m.Compose) == 0 && m.Devcontainer == "" {
			mal("compose", "el nivel 2 necesita archivos compose o un devcontainer")
		}
	case NivelReceta:
		if strings.TrimSpace(m.Receta) == "" {
			mal("receta", "el nivel 3 necesita una receta")
		}
	}
	if len(errs) == 0 {
		return nil
	}
	return fmt.Errorf("%w: %w", ErrInvalido, errors.Join(errs...))
}

// esAbsoluta dice si p es una ruta fuera del repo: absoluta con «/», absoluta
// según el sistema donde corre el daemon (con unidad en Windows) o «~/...», la
// carpeta del usuario. Solo estas pueden ser una receta fuera del repo.
func esAbsoluta(p string) bool {
	return path.IsAbs(p) || filepath.IsAbs(p) || strings.HasPrefix(p, "~/")
}

// RutaRelativa dice si p es una ruta relativa (con «/») que no sale de su
// base ni entra en .git. Es una comprobación léxica; quien abre el archivo
// además resuelve los enlaces simbólicos (archivos.Raiz.RutaSegura).
func RutaRelativa(p string) bool {
	if p == "" || strings.ContainsRune(p, 0) || strings.Contains(p, `\`) || path.IsAbs(p) {
		return false
	}
	c := path.Clean(p)
	if c == ".." || strings.HasPrefix(c, "../") {
		return false
	}
	for _, parte := range strings.Split(c, "/") {
		if parte == ".git" {
			return false
		}
	}
	return true
}

// tieneControl dice si s lleva saltos de línea u otros caracteres de control
// (el tabulador se admite).
func tieneControl(s string) bool {
	for _, r := range s {
		if r != '\t' && (r < 0x20 || r == 0x7f) {
			return true
		}
	}
	return false
}
