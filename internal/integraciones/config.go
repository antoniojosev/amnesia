// Package integraciones detecta las herramientas externas que amnesia puede
// aprovechar (pm, Docker, trapline, kip, Caddy, systemd) y lee su
// configuración, por daemon y por workspace.
//
// Nada de esto es un requisito: cada integración se detecta, se declara en
// GET /api/integraciones y, si falta, amnesia sigue con su implementación
// propia. Este paquete no importa a quien lo consume (config, workspace,
// ejecutar) para poder vivir debajo de todos ellos.
package integraciones

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/yamlmigra"
)

// Valores de Config.Procesos.
const (
	ProcesosAuto   = "auto"   // pm si responde; si no, la implementación propia
	ProcesosPropio = "propio" // siempre la implementación propia
	ProcesosPM     = "pm"     // pm; si no responde, se usa la propia y se avisa
)

// Presets de primera mano: un preset es un proveedor por comando con el mapeo
// ya hecho. Cada contrato acepta solo los que le corresponden.
const (
	PresetTrapline = "trapline"
	PresetKip      = "kip"
)

// Config es la sección «integrations:» de config.yaml (por daemon) y del
// archivo del workspace (por workspace). Todos los campos son opcionales: vacío
// significa «lo que decida amnesia».
//
//	integrations:
//	  processes: auto           # auto | propio | pm
//	  errors:  { provider: trapline }                 # o { command: ./mi-errores.sh }
//	  secrets:
//	    load:  { command: "doppler secrets download --no-file --format env" }
//	    share: { provider: kip }
//	  mail:
//	    enabled: true           # atrapa-correos (Mailpit en Docker) con cada entorno
//	    image: axllent/mailpit:v1.31
//
// Las claves antiguas en español (integraciones, procesos, errores…) se migran
// al cargar: ver Migracion.
type Config struct {
	Procesos string   `yaml:"processes,omitempty"`
	Errores  Origen   `yaml:"errors,omitempty"`
	Secretos Secretos `yaml:"secrets,omitempty"`
	Correo   Correo   `yaml:"mail,omitempty"`
}

// Correo configura el atrapa-correos de los entornos (E3.5): un contenedor de
// Mailpit que recibe el correo de la app del entorno y no se lo entrega a nadie.
// Necesita Docker; sin él, el entorno arranca igual y la API dice por qué no hay
// atrapa-correos.
type Correo struct {
	// Activo hace que cada entorno que amnesia lanza arranque su atrapa-correos e
	// inyecte SMTP_HOST y SMTP_PORT. Nil = no (se puede pedir por entorno con
	// POST …/entorno/correo). Un valor del workspace manda sobre el del daemon,
	// también para apagarlo.
	Activo *bool `yaml:"enabled,omitempty"`
	// Imagen es la imagen de Mailpit (vacía = la que trae amnesia). Para fijar una
	// versión o un digest, o usar un registro propio.
	Imagen string `yaml:"image,omitempty"`
}

// ArrancaCorreoConElEntorno dice si cada entorno arranca su atrapa-correos.
func (c Config) ArrancaCorreoConElEntorno() bool { return c.Correo.Activo != nil && *c.Correo.Activo }

// Secretos agrupa de dónde sale cada operación de secretos.
type Secretos struct {
	Cargar    Origen `yaml:"load,omitempty"`
	Compartir Origen `yaml:"share,omitempty"`
	Traer     Origen `yaml:"fetch,omitempty"`
}

// Origen dice quién atiende una operación: un preset de primera mano
// (Proveedor) o un programa propio (Comando), nunca los dos. Vacío = la
// implementación propia de amnesia.
type Origen struct {
	Proveedor string  `yaml:"provider,omitempty"`
	Comando   Comando `yaml:"command,omitempty"`
	// Ruta es la ruta del programa de un preset de primera mano (p. ej. el
	// binario de trapline) cuando no está en el PATH del daemon. Debe ser
	// absoluta. Solo vale con Proveedor; un comando ya lleva su propia ruta.
	Ruta string `yaml:"path,omitempty"`
	// TimeoutS es el tiempo máximo de cada invocación del comando, en segundos
	// (0 = el del protocolo, 30 s).
	TimeoutS int `yaml:"timeout_s,omitempty"`
}

// Vacio dice si el origen no configura nada.
func (o Origen) Vacio() bool {
	return o.Proveedor == "" && len(o.Comando) == 0 && o.Ruta == "" && o.TimeoutS == 0
}

// Tipo clasifica el origen: "propio", "preset" o "comando".
func (o Origen) Tipo() string {
	switch {
	case len(o.Comando) > 0:
		return "comando"
	case o.Proveedor != "":
		return "preset"
	}
	return "propio"
}

// Comando es la línea de comandos de un proveedor, ya dividida en argumentos.
// En el YAML se escribe como texto («doppler secrets download») o como lista;
// el texto se divide como lo haría un shell con comillas, pero **sin**
// interpretarlo: no hay pipes, redirecciones ni expansión de variables. Quien
// las necesite lo pide explícitamente con `sh -c '...'`.
type Comando []string

// UnmarshalYAML acepta un texto o una lista de textos.
func (c *Comando) UnmarshalYAML(n *yaml.Node) error {
	switch n.Kind {
	case yaml.ScalarNode:
		var s string
		if err := n.Decode(&s); err != nil {
			return err
		}
		args, err := Dividir(s)
		if err != nil {
			return err
		}
		// «comando: ""» falla igual que «comando: []»: sin argumentos no hay
		// programa, y callarlo dejaría un origen que parece configurado.
		if len(args) == 0 {
			return errors.New("el comando está vacío")
		}
		*c = args
	case yaml.SequenceNode:
		var l []string
		if err := n.Decode(&l); err != nil {
			return err
		}
		*c = l
	default:
		return errors.New("el comando debe ser un texto o una lista de textos")
	}
	return nil
}

// MarshalYAML escribe siempre la lista, que no depende de reglas de comillas.
func (c Comando) MarshalYAML() (any, error) { return []string(c), nil }

// Dividir parte una línea de comandos en argumentos: separa por espacios,
// respeta comillas simples (literales) y dobles (con \" y \\), y admite \ fuera
// de comillas. No interpreta nada más. Un error de comillas sin cerrar no cita
// el texto: la línea puede llevar un token.
func Dividir(s string) ([]string, error) {
	var (
		args    []string
		actual  strings.Builder
		enArg   bool
		comilla rune // 0, '\'' o '"'
		escapa  bool
	)
	for _, r := range s {
		switch {
		case escapa:
			actual.WriteRune(r)
			escapa = false
		case comilla == '\'':
			if r == '\'' {
				comilla = 0
			} else {
				actual.WriteRune(r)
			}
		case comilla == '"':
			switch r {
			case '"':
				comilla = 0
			case '\\':
				escapa = true
			default:
				actual.WriteRune(r)
			}
		case r == '\'' || r == '"':
			comilla, enArg = r, true
		case r == '\\':
			escapa, enArg = true, true
		case r == ' ' || r == '\t' || r == '\n' || r == '\r':
			if enArg {
				args = append(args, actual.String())
				actual.Reset()
				enArg = false
			}
		default:
			actual.WriteRune(r)
			enArg = true
		}
	}
	if comilla != 0 {
		return nil, errors.New("comillas sin cerrar en el comando")
	}
	if escapa {
		return nil, errors.New("el comando termina en una barra invertida")
	}
	if enArg {
		args = append(args, actual.String())
	}
	return args, nil
}

// maxTimeoutS acota timeout_s: un proveedor que tarda más de una hora no es
// un proveedor, es un bloqueo.
const maxTimeoutS = 3600

// presetsPorCampo son los presets de primera mano que acepta cada operación.
var presetsPorCampo = map[string][]string{
	"errors":        {PresetTrapline},
	"secrets.load":  {},
	"secrets.share": {PresetKip},
	"secrets.fetch": {PresetKip},
}

// Validar comprueba la configuración sin tocar el sistema. Los errores nombran
// el campo y nunca citan el comando: puede llevar credenciales.
func (c Config) Validar() error {
	var errs []error
	switch c.Procesos {
	case "", ProcesosAuto, ProcesosPropio, ProcesosPM:
	default:
		errs = append(errs, fmt.Errorf("integrations.processes: %q desconocido (auto, propio o pm)", c.Procesos))
	}
	for _, o := range c.origenes() {
		if err := o.origen.validar("integrations."+o.campo, presetsPorCampo[o.campo]); err != nil {
			errs = append(errs, err)
		}
	}
	if c.Correo.Imagen != "" && !domain.ImagenValida(c.Correo.Imagen) {
		errs = append(errs, errors.New("integrations.mail.image: no es una referencia de imagen válida (nombre[:etiqueta][@sha256:…])"))
	}
	return errors.Join(errs...)
}

type origenNombrado struct {
	campo  string
	origen Origen
}

func (c Config) origenes() []origenNombrado {
	return []origenNombrado{
		{"errors", c.Errores},
		{"secrets.load", c.Secretos.Cargar},
		{"secrets.share", c.Secretos.Compartir},
		{"secrets.fetch", c.Secretos.Traer},
	}
}

func (o Origen) validar(campo string, presets []string) error {
	if o.Proveedor != "" && len(o.Comando) > 0 {
		return fmt.Errorf("%s: provider y command son excluyentes", campo)
	}
	if o.Proveedor != "" {
		ok := false
		for _, p := range presets {
			ok = ok || p == o.Proveedor
		}
		if !ok {
			if len(presets) == 0 {
				return fmt.Errorf("%s: %q no es un proveedor de primera mano para esto; usa command", campo, o.Proveedor)
			}
			return fmt.Errorf("%s: provider %q desconocido (%s) o usa command", campo, o.Proveedor, strings.Join(presets, ", "))
		}
	}
	if o.Ruta != "" {
		if o.Proveedor == "" {
			return fmt.Errorf("%s.path: solo vale con provider (un command ya lleva su ruta)", campo)
		}
		if strings.ContainsRune(o.Ruta, 0) || strings.TrimSpace(o.Ruta) == "" {
			return fmt.Errorf("%s.path: ruta inválida", campo)
		}
		// Un comando se resuelve contra la raíz del workspace; una ruta, contra
		// nada: el daemon no tiene un cwd con sentido para quien la escribió.
		if !filepath.IsAbs(o.Ruta) {
			return fmt.Errorf("%s.path: debe ser una ruta absoluta", campo)
		}
	}
	if o.Comando != nil {
		if len(o.Comando) == 0 || strings.TrimSpace(o.Comando[0]) == "" {
			return fmt.Errorf("%s.command: vacío", campo)
		}
		if strings.ContainsRune(o.Comando[0], 0) {
			return fmt.Errorf("%s.command: programa inválido", campo)
		}
	}
	if o.TimeoutS != 0 && len(o.Comando) == 0 {
		// Solo acota la invocación de un comando; un origen que trae solo
		// timeout_s contaría como configurado y sustituiría el del daemon.
		return fmt.Errorf("%s.timeout_s: solo vale con command", campo)
	}
	if o.TimeoutS < 0 || o.TimeoutS > maxTimeoutS {
		return fmt.Errorf("%s.timeout_s: debe estar entre 0 y %d", campo, maxTimeoutS)
	}
	return nil
}

// Migracion es el mapa de claves antiguas → nuevas del bloque de integraciones
// para yamlmigra, colgando de prefijo (la clave nueva del bloque en el archivo
// que lo contiene: «integrations»).
func Migracion(prefijo string) yamlmigra.Mapa {
	return yamlmigra.ConPrefijo(prefijo, yamlmigra.Mapa{
		"procesos":            "processes",
		"errores":             "errors",
		"secretos":            "secrets",
		"correo":              "mail",
		"mail.activo":         "enabled",
		"mail.imagen":         "image",
		"secrets.cargar":      "load",
		"secrets.compartir":   "share",
		"secrets.traer":       "fetch",
		"errors.proveedor":    "provider",
		"errors.comando":      "command",
		"errors.ruta":         "path",
		"secrets.*.proveedor": "provider",
		"secrets.*.comando":   "command",
		"secrets.*.ruta":      "path",
	})
}

// Combinar devuelve la configuración efectiva: lo que fija sobre (el
// workspace) manda sobre base (el daemon), campo a campo. Un origen se
// sustituye entero: proveedor y comando son excluyentes y no se mezclan.
func Combinar(base, sobre Config) Config {
	r := base
	if sobre.Procesos != "" {
		r.Procesos = sobre.Procesos
	}
	pisar := func(dst *Origen, o Origen) {
		if !o.Vacio() {
			*dst = o
		}
	}
	pisar(&r.Errores, sobre.Errores)
	pisar(&r.Secretos.Cargar, sobre.Secretos.Cargar)
	pisar(&r.Secretos.Compartir, sobre.Secretos.Compartir)
	pisar(&r.Secretos.Traer, sobre.Secretos.Traer)
	if sobre.Correo.Activo != nil {
		r.Correo.Activo = sobre.Correo.Activo
	}
	if sobre.Correo.Imagen != "" {
		r.Correo.Imagen = sobre.Correo.Imagen
	}
	return r
}

// ProcesosPedido es el modo de procesos con su valor por defecto aplicado.
func (c Config) ProcesosPedido() string {
	if c.Procesos == "" {
		return ProcesosAuto
	}
	return c.Procesos
}

// Resumen es la vista de la configuración para la API: qué atiende cada
// operación, sin el texto del comando (puede llevar credenciales). Del comando
// solo se da el nombre del programa.
type Resumen struct {
	Procesos string                   `json:"procesos"`
	Errores  OrigenResumen            `json:"errores"`
	Secretos map[string]OrigenResumen `json:"secretos"`
	Correo   CorreoResumen            `json:"correo"`
}

// CorreoResumen describe la configuración del atrapa-correos.
type CorreoResumen struct {
	// Activo: cada entorno arranca su atrapa-correos.
	Activo bool `json:"activo"`
	// Imagen es la configurada; vacía si se usa la de amnesia.
	Imagen string `json:"imagen,omitempty"`
}

// OrigenResumen describe un Origen sin exponer su comando.
type OrigenResumen struct {
	Tipo      string `json:"tipo"` // propio | preset | comando
	Proveedor string `json:"proveedor,omitempty"`
	Programa  string `json:"programa,omitempty"`
	TimeoutS  int    `json:"timeout_s,omitempty"`
}

func (o Origen) resumen() OrigenResumen {
	r := OrigenResumen{Tipo: o.Tipo(), Proveedor: o.Proveedor, TimeoutS: o.TimeoutS}
	switch {
	case len(o.Comando) > 0:
		r.Programa = filepath.Base(o.Comando[0])
	case o.Ruta != "":
		r.Programa = filepath.Base(o.Ruta)
	}
	return r
}

// Resumen devuelve la configuración tal como la expone la API.
func (c Config) Resumen() Resumen {
	return Resumen{
		Procesos: c.ProcesosPedido(),
		Errores:  c.Errores.resumen(),
		Secretos: map[string]OrigenResumen{
			"cargar":    c.Secretos.Cargar.resumen(),
			"compartir": c.Secretos.Compartir.resumen(),
			"traer":     c.Secretos.Traer.resumen(),
		},
		Correo: CorreoResumen{Activo: c.ArrancaCorreoConElEntorno(), Imagen: c.Correo.Imagen},
	}
}
