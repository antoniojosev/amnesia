// Package config carga y valida la configuración de amnesia.
package config

import (
	"errors"
	"fmt"
	"github.com/antoniojosev/amnesia/internal/acceso"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/antoniojosev/amnesia/internal/entorno/lan"
	"github.com/antoniojosev/amnesia/internal/integraciones"
	"github.com/antoniojosev/amnesia/internal/permisos"
	"github.com/antoniojosev/amnesia/internal/yamlmigra"
	"gopkg.in/yaml.v3"
)

// Config es la configuración del daemon (<home>/config.yaml).
type Config struct {
	Host        string `yaml:"host"`
	Persona     string `yaml:"person"` // autor por defecto en este host
	Escuchar    string `yaml:"listen"`
	PermitirRed bool   `yaml:"allow_network"`
	// Auth es cómo se protege la API: enforce (defecto) exige credencial a todo
	// cliente (token del daemon, cookie del navegador o vínculo); permissive deja
	// pasar lo que no la trae y lo anota en el log, para detectar clientes que
	// falten al actualizar. Ver internal/acceso.
	Auth string `yaml:"auth,omitempty"`
	// Etiqueta es el nombre que se muestra de este host en la interfaz (vacío =
	// el host). Sirve para renombrar sin cambiar el id, que va en los datos.
	Etiqueta string `yaml:"label,omitempty"`
	// AccesoGeneral es el general_access por defecto de los workspaces de este
	// host que no fijan el suyo (vacío = full). Ver workspace.AccesoGeneral.
	AccesoGeneral string `yaml:"general_access,omitempty"`
	// IPRed es la IP de la red local en la que se expone la app de un entorno
	// (POST …/entorno/red, solo con allow_network). Vacía = la IP privada de la
	// primera interfaz de red local que haya (ver lan.IPLAN). Debe ser una IP
	// concreta de red local (privada, de enlace local, loopback o de una VPN de
	// malla, 100.64.0.0/10): nunca 0.0.0.0, «::» ni una IP pública.
	IPRed string `yaml:"network_ip"`
	// HostsPermitidos son nombres extra (además de localhost, *.localhost e IPs)
	// con los que se puede llegar al daemon y desde los que la interfaz puede
	// escribir: p. ej. el dominio de un proxy propio. Cualquier otro
	// «<nombre>.localhost» (salvo amnesia.localhost) es el nombre de la app de un
	// entorno y lo atiende el proxy del daemon, no la interfaz: si abres la
	// interfaz como «mipc.localhost», añádelo aquí.
	HostsPermitidos []string `yaml:"allowed_hosts"`
	Log             struct {
		Nivel string `yaml:"level"`
	} `yaml:"log"`
	Cierre struct {
		Modelo string `yaml:"model"`
	} `yaml:"closing"`
	Peers Peers `yaml:"peers"`
	// Integraciones es la configuración por defecto de las herramientas
	// externas (pm, trapline, kip, proveedores por comando) para todos los
	// workspaces de este daemon; cada workspace puede fijar la suya.
	Integraciones integraciones.Config `yaml:"integrations"`
	// Snapshots son los topes de las copias de datos de cada entorno.
	Snapshots Snapshots `yaml:"snapshots"`
	// Sensor configura lo que amnesia deduce de las terminales.
	Sensor Sensor `yaml:"sensor"`
	// Canal configura los avisos que amnesia le pasa a cada sesión de agente.
	Canal Canal `yaml:"channel"`
	// Hilos configura los hilos de trabajo (sesiones sueltas agrupadas por tema).
	Hilos Hilos `yaml:"threads"`
	// Permisos configura las decisiones de permiso que la persona toma desde la interfaz.
	Permisos Permisos `yaml:"permissions"`
	// PRs configura el refresco en segundo plano de la pestaña PR.
	PRs PRs `yaml:"prs"`
	// Actualizaciones configura el aviso de versiones nuevas.
	Actualizaciones Actualizaciones `yaml:"updates"`
}

// Actualizaciones son los ajustes del aviso de versiones nuevas (internal/actualizacion).
type Actualizaciones struct {
	// Comprobar: consultar una vez al día la última release en GitHub y avisar en la
	// interfaz si hay una más nueva. Sin valor = sí; false lo apaga.
	Comprobar *bool `yaml:"check"`
}

// Activa dice si se comprueba (por defecto, sí).
func (a Actualizaciones) Activa() bool { return a.Comprobar == nil || *a.Comprobar }

// PRs son los ajustes del refresco de los pull requests (pestaña PR y
// pr_estado de las tarjetas y los hilos).
type PRs struct {
	// RefrescoS son los segundos entre vueltas del refresco en segundo plano de
	// los PRs de las tarjetas en revisión o en curso y de los hilos abiertos.
	// 0 = 180; -1 = apagado (los PRs se consultan solo al abrir la pestaña).
	RefrescoS int `yaml:"refresh_s"`
	// MaxPorCiclo es cuántas tarjetas o hilos consulta cada vuelta, como mucho
	// (0 = 15): acota las llamadas a GitHub.
	MaxPorCiclo int `yaml:"max_per_cycle"`
}

// Hilos son los ajustes de los hilos de trabajo.
type Hilos struct {
	// ArchivarDias son los días sin actividad (ninguna sesión viva, iniciada o
	// terminada ni observaciones nuevas) desde los que un hilo abierto se archiva:
	// sale de la lista de abiertos y vuelve con la primera actividad. 0 = 14.
	ArchivarDias int `yaml:"archive_days"`
}

// Permisos son los ajustes de los permisos de los agentes decididos desde la interfaz.
type Permisos struct {
	// EsperaS son los segundos que el hook del agente espera la decisión de la
	// persona cuando hay una pestaña de la interfaz abierta (sin ninguna no espera:
	// el agente pregunta en su terminal). 0 = 60; -1 = no esperar nunca. Máximo 600.
	EsperaS int `yaml:"wait_s"`
	// Destructivos son los comandos que siempre piden confirmación, aunque la
	// persona haya dicho «siempre» para su herramienta. Vacío = rm -rf, git push
	// --force, git reset --hard, DROP y TRUNCATE. Cada workspace puede fijar los
	// suyos (permissions.destructive en su archivo), que reemplazan a esta lista.
	Destructivos []string `yaml:"destructive"`
}

// EsperaPermisoPorDefecto son los segundos de espera del hook de permisos.
const EsperaPermisoPorDefecto = 60

// MaxEsperaPermiso es lo más que puede esperar el hook: el hook de Claude tiene
// un plazo propio (agente.PlazoHookPermiso) que debe cubrirlo.
const MaxEsperaPermiso = 600

// Espera es cuánto espera el hook una decisión con la interfaz abierta (0 =
// no espera).
func (p Permisos) Espera() time.Duration {
	switch {
	case p.EsperaS < 0:
		return 0
	case p.EsperaS == 0:
		return EsperaPermisoPorDefecto * time.Second
	}
	return time.Duration(p.EsperaS) * time.Second
}

// Canal es el presupuesto de los avisos por sesión. Cero es el valor por defecto.
type Canal struct {
	// MaxPorHora es cuántos avisos con su texto recibe una sesión en una hora; el
	// resto va resumido en una línea. 0 = 6.
	MaxPorHora int `yaml:"max_per_hour"`
	// MaxTokens acota cada entrega de avisos (un token por cada cuatro
	// caracteres, aproximado). 0 = 400.
	MaxTokens int `yaml:"max_tokens"`
	// Channels activa la entrega inmediata de los avisos de prioridad alta en las
	// sesiones de «Trabajar» de Claude Code: amnesia registra un servidor de canal
	// (channels de Claude Code, en vista previa) y lanza Claude con la bandera de
	// canales. Es opcional y está apagada por defecto: sin ella, o si algo falla,
	// los avisos llegan con el siguiente mensaje. Con la bandera de desarrollo que
	// exige la vista previa, Claude pide una confirmación al abrir cada sesión; en
	// organizaciones Team o Enterprise un administrador debe habilitar los canales.
	Channels bool `yaml:"channels"`
}

// Sensor son los ajustes de las señales de las terminales.
type Sensor struct {
	// LargoS son los segundos desde los que un comando en primer plano cuenta
	// como «largo» (la interfaz avisa cuando uno así termina). 0 = 30.
	LargoS int `yaml:"length_s"`
}

// Snapshots son los topes de las copias de datos de un entorno (E2.4). Cero es
// el valor por defecto (5 copias, 2048 MB por entorno).
type Snapshots struct {
	// MaxPorEntorno es cuántas copias guarda cada entorno: al llegar a ese
	// número, guardar otra falla hasta que la persona borre una.
	MaxPorEntorno int `yaml:"max_per_env"`
	// MaxMB es lo que ocupan, como mucho, las copias de un entorno en disco
	// (comprimidas).
	MaxMB int `yaml:"max_mb"`
}

// Peers configura el descubrimiento entre daemons de distintas distros.
type Peers struct {
	// Dir es el directorio compartido de anuncios. Vacío = autodetectar
	// (%USERPROFILE%\.amnesia\peers en WSL); "-" = no anunciarse ni descubrir.
	Dir string `yaml:"dir"`
	// Orquestador: este daemon sigue a los demás hosts (Mesa global y proxy /h/).
	// Solo uno por máquina. Por defecto lo es el daemon de Windows (las distros WSL
	// son sus hosts); en Linux y macOS no, salvo que la config lo diga. Un
	// `orchestrator: false` explícito lo apaga en Windows.
	Orquestador bool `yaml:"orchestrator"`
}

// RutasAmnesia agrupa los directorios y ficheros derivados del home.
type RutasAmnesia struct {
	Home       string
	DB         string
	Hub        string
	Logs       string
	Run        string
	Workspaces string
	// Inspector es el archivo SQLite del inspector de peticiones de los entornos.
	Inspector string
	// Relevos es donde quedan la hoja y el anexo de cada relevo (<home>/relevos),
	// siempre fuera de los repos.
	Relevos string
	// Adjuntos guarda las imágenes pegadas en specs y mensajes
	// (<home>/adjuntos/<workspace>), fuera de los repos.
	Adjuntos string
	// HostsContexto guarda los hosts remotos a los que la persona dijo «siempre» al
	// preguntarle si se les da contexto (<home>/contexto-hosts.json): solo nombres.
	HostsContexto string
	// Token es el secreto de la API de este daemon (<home>/run/token, 0600).
	Token string
	// Concedidos son los vínculos que este daemon dio a otros (solo huellas).
	Concedidos string
	// Vinculos son los vínculos que este daemon usa para hablar con otros (con
	// tokens: 0600).
	Vinculos string
}

// HomePorDefecto resuelve el home: AMNESIA_HOME o el estándar del sistema.
func HomePorDefecto() string {
	if h := os.Getenv("AMNESIA_HOME"); h != "" {
		return h
	}
	return HomeEstandar()
}

// HomeEstandar es el home de quien no configura nada (ni AMNESIA_HOME ni
// --home): ~/.amnesia en Linux y macOS, %LOCALAPPDATA%\amnesia en Windows.
func HomeEstandar() string { return homeEstandarSO() }

// Rutas devuelve las rutas derivadas de home.
func Rutas(home string) RutasAmnesia {
	return RutasAmnesia{
		Home:          home,
		DB:            filepath.Join(home, "amnesia.db"),
		Hub:           filepath.Join(home, "hub"),
		Logs:          filepath.Join(home, "logs"),
		Run:           filepath.Join(home, "run"),
		Workspaces:    filepath.Join(home, "workspaces"),
		Inspector:     filepath.Join(home, "inspector.db"),
		Relevos:       filepath.Join(home, "relevos"),
		Adjuntos:      filepath.Join(home, "adjuntos"),
		HostsContexto: filepath.Join(home, "contexto-hosts.json"),
		Token:         acceso.RutaToken(home),
		Concedidos:    filepath.Join(home, "acceso", "concedidos.json"),
		Vinculos:      filepath.Join(home, "acceso", "vinculos.json"),
	}
}

func hostPorDefecto() string {
	nombre, _ := os.Hostname()
	return hostDe(runtime.GOOS, os.Getenv("WSL_DISTRO_NAME"), nombre)
}

var hostInvalido = regexp.MustCompile(`[^a-z0-9._-]+`)

// hostDe elige el nombre del host: el de la distro WSL en minúsculas o, si no, el
// nombre de la máquina. En Windows el nombre de la máquina viene en mayúsculas
// (DESKTOP-AB12CD) y con caracteres que un anuncio de peer no admite (host:
// ^[a-z0-9][a-z0-9._-]*$), así que se pasa a minúsculas y lo raro se vuelve «-»:
// sin eso el orquestador de Windows no podría anunciarse. En Linux y macOS se
// conserva el nombre tal cual, que es el id que ya llevan los datos de esas máquinas.
func hostDe(goos, distro, maquina string) string {
	if distro != "" {
		return strings.ToLower(distro)
	}
	if goos == "windows" {
		n := hostInvalido.ReplaceAllString(strings.ToLower(maquina), "-")
		n = strings.TrimLeft(n, "._-")
		if len(n) > 63 {
			n = n[:63]
		}
		if n == "" {
			return "local"
		}
		return n
	}
	if maquina == "" {
		return "local"
	}
	return maquina
}

// PorDefecto devuelve la configuración con valores por defecto.
func PorDefecto() Config { return porDefectoPara(runtime.GOOS, hostPorDefecto()) }

func porDefectoPara(goos, host string) Config {
	var c Config
	c.Host = host
	c.Peers.Orquestador = orquestadorPorDefecto(goos)
	c.Escuchar = "127.0.0.1:9810"
	c.Log.Nivel = "info"
	c.Cierre.Modelo = "haiku"
	return c
}

// orquestadorPorDefecto dice si el daemon de ese sistema operativo es el orquestador
// cuando la config no dice nada: el de Windows sí (las distros WSL son sus hosts).
func orquestadorPorDefecto(goos string) bool { return goos == "windows" }

// Migracion es el mapa de claves antiguas (en español) → nuevas de config.yaml,
// para yamlmigra. Cargar lo aplica y reescribe el archivo
// con copia <archivo>.antes-idioma; Parsear solo en memoria.
var Migracion = yamlmigra.Unir(yamlmigra.Mapa{
	"persona":                   "person",
	"escuchar":                  "listen",
	"permitir_red":              "allow_network",
	"ip_red":                    "network_ip",
	"hosts_permitidos":          "allowed_hosts",
	"log.nivel":                 "level",
	"cierre":                    "closing",
	"closing.modelo":            "model",
	"integraciones":             "integrations",
	"canal":                     "channel",
	"channel.max_por_hora":      "max_per_hour",
	"hilos":                     "threads",
	"threads.archivar_dias":     "archive_days",
	"permisos":                  "permissions",
	"permissions.espera_s":      "wait_s",
	"permissions.destructivos":  "destructive",
	"prs.refresco_s":            "refresh_s",
	"prs.max_por_ciclo":         "max_per_cycle",
	"sensor.largo_s":            "length_s",
	"snapshots.max_por_entorno": "max_per_env",
	"peers.orquestador":         "orchestrator",
}, integraciones.Migracion("integrations"))

// Cargar lee <home>/config.yaml; si no existe usa los valores por defecto. Un
// archivo con las claves antiguas se migra y se reescribe (ver Migracion).
func Cargar(home string) (Config, error) { return cargarPara(runtime.GOOS, hostPorDefecto(), home) }

func cargarPara(goos, host, home string) (Config, error) {
	c := porDefectoPara(goos, host)
	ruta := filepath.Join(home, "config.yaml")
	datos, err := os.ReadFile(ruta)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return c, c.Validar()
		}
		return c, fmt.Errorf("leyendo config.yaml: %w", err)
	}
	datos = yamlmigra.Archivo(ruta, datos, Migracion)
	if err := yaml.Unmarshal(datos, &c); err != nil {
		return c, fmt.Errorf("config.yaml inválido: %w", err)
	}
	return c, c.Validar()
}

// Parsear lee el contenido de un config.yaml con los mismos defectos y la misma
// validación que Cargar (lo usa la interfaz antes de escribir un cambio). Las
// claves antiguas se migran en memoria; no se escribe nada.
func Parsear(datos []byte) (Config, error) {
	c := porDefectoPara(runtime.GOOS, hostPorDefecto())
	datos, _ = yamlmigra.Bytes(datos, Migracion)
	if err := yaml.Unmarshal(datos, &c); err != nil {
		return c, fmt.Errorf("config.yaml inválido: %w", err)
	}
	return c, c.Validar()
}

// Validar comprueba coherencia; listen debe ser loopback salvo allow_network.
func (c Config) Validar() error {
	if strings.TrimSpace(c.Host) == "" {
		return errors.New("config: host vacío")
	}
	host, _, err := net.SplitHostPort(c.Escuchar)
	if err != nil {
		return fmt.Errorf("config: listen %q inválido: %w", c.Escuchar, err)
	}
	if !c.PermitirRed && !esLoopback(host) {
		return fmt.Errorf("config: listen %q no es loopback; pon allow_network: true para exponerlo en red", c.Escuchar)
	}
	switch strings.ToLower(c.Log.Nivel) {
	case "debug", "info", "warn", "error":
	default:
		return fmt.Errorf("config: log.level %q desconocido", c.Log.Nivel)
	}
	if c.IPRed != "" {
		if _, err := lan.ValidarIP(c.IPRed); err != nil {
			return fmt.Errorf("config: network_ip %q: %w", c.IPRed, err)
		}
	}
	if c.Snapshots.MaxPorEntorno < 0 || c.Snapshots.MaxMB < 0 {
		return errors.New("config: snapshots.max_per_env y snapshots.max_mb no pueden ser negativos")
	}
	if c.Sensor.LargoS < 0 {
		return errors.New("config: sensor.length_s no puede ser negativo")
	}
	if c.Canal.MaxPorHora < 0 || c.Canal.MaxTokens < 0 {
		return errors.New("config: channel.max_per_hour y channel.max_tokens no pueden ser negativos")
	}
	if c.PRs.RefrescoS < -1 || c.PRs.MaxPorCiclo < 0 {
		return errors.New("config: prs.refresh_s debe ser -1 o más y prs.max_per_cycle no puede ser negativo")
	}
	if c.PRs.RefrescoS > 0 && c.PRs.RefrescoS < 30 {
		return errors.New("config: prs.refresh_s debe ser de 30 segundos o más (o 0, o -1 para apagarlo)")
	}
	if c.Hilos.ArchivarDias < 0 {
		return errors.New("config: threads.archive_days no puede ser negativo")
	}
	if c.Permisos.EsperaS < -1 || c.Permisos.EsperaS > MaxEsperaPermiso {
		return fmt.Errorf("config: permissions.wait_s debe estar entre -1 y %d", MaxEsperaPermiso)
	}
	if err := permisos.ValidarPatrones(c.Permisos.Destructivos); err != nil {
		return fmt.Errorf("config: permissions.destructive: %w", err)
	}
	if err := c.Integraciones.Validar(); err != nil {
		return fmt.Errorf("config: %w", err)
	}
	if err := acceso.ValidarModo(c.Auth); err != nil {
		return fmt.Errorf("config: %w", err)
	}
	switch c.AccesoGeneral {
	case "", "full", "delegate", "view", "none":
	default:
		return fmt.Errorf("config: general_access %q no válido (full | delegate | view | none)", c.AccesoGeneral)
	}
	return nil
}

func esLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
