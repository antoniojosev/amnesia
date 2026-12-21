package sensor

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"path/filepath"
	"regexp"
	"strings"
)

// La pregunta a la terminal: un programa que corre en
// una terminal de amnesia, aunque sea dentro de un ssh o de un contenedor donde no
// llegan las variables de entorno, pregunta por la propia terminal «¿qué contexto
// tienes?» y el daemon, que es quien tiene el otro extremo de la PTY, contesta.
//
//	pregunta:   ESC ] 7600 ; ? ESC \
//	respuesta:  ESC ] 7600 ; v=1 ; ctx=<base64 de un JSON> ESC \
//
// El número 7600 es provisional (no está registrado en ningún sitio).
const (
	// NumeroPregunta es el número de la secuencia OSC.
	NumeroPregunta = "7600"
	// VersionPregunta es la versión del formato de la respuesta (v=1).
	VersionPregunta = 1
	// Pregunta7600 es lo que escribe quien pregunta.
	Pregunta7600 = "\x1b]7600;?\x1b\\"
	// ConsultaDA1 es «Primary Device Attributes»: toda terminal real la contesta
	// (xterm.js incluida), así que, escrita detrás de la pregunta, avisa de que la
	// terminal ya procesó lo anterior y no hay que seguir esperando.
	ConsultaDA1 = "\x1b[c"
	// MaxContexto acota el JSON de la respuesta (unos 8 KiB en base64). La respuesta
	// cabe aunque pase del búfer de la PTY (se lee a trozos); el tope evita que un
	// contexto enorme tarde en llegar o llene la entrada de quien pregunta.
	MaxContexto = 6 << 10
	// maxRespuesta acota lo que lee quien pregunta antes de rendirse.
	maxRespuesta = 64 << 10
)

// Alcance de lo que se le da a quien pregunta (ContextoPregunta.Permiso).
const (
	// AlcanceCompleto: la terminal es local; llega el mismo texto del contexto de una
	// terminal de amnesia y la dirección del MCP.
	AlcanceCompleto = "completo"
	// AlcanceMinimo: la terminal sale por ssh, mosh, docker, kubectl o podman; solo
	// llegan la tarjeta y la carpeta, con el permiso de la persona.
	AlcanceMinimo = "minimo"
)

// TarjetaPregunta es la tarjeta a la que pertenece la terminal.
type TarjetaPregunta struct {
	ID      string `json:"id"`
	Titulo  string `json:"titulo,omitempty"`
	Tablero string `json:"tablero,omitempty"`
}

// HiloPregunta es el hilo de trabajo de la carpeta de la terminal.
type HiloPregunta struct {
	ID     string `json:"id"`
	Nombre string `json:"nombre,omitempty"`
	// Clave es la legible del hilo («NUB-H12»).
	Clave string `json:"clave,omitempty"`
}

// ContextoPregunta es el JSON de la respuesta (el «ctx» en base64). Los campos que
// no aplican van como null o vacíos, nunca se omiten, para que quien lo lee no
// dependa de qué claves llegan.
type ContextoPregunta struct {
	// Host es el nombre del host donde corre el daemon que contesta.
	Host string `json:"host"`
	// Terminal es el id de la terminal de amnesia.
	Terminal string `json:"terminal"`
	// Tarjeta es la tarjeta de la terminal (null si no es de ninguna).
	Tarjeta *TarjetaPregunta `json:"tarjeta"`
	// Hilo es el hilo abierto de la carpeta (null si no hay; no se da a un host remoto).
	Hilo *HiloPregunta `json:"hilo"`
	// Texto es lo que el agente debe leer: el mismo contexto que
	// POST /hooks/terminal/contexto (alcance completo) o una versión mínima.
	Texto string `json:"texto"`
	// MCP es la dirección del servidor MCP de la interfaz, alcanzable desde esta
	// terminal. Vacía (se omite) en el alcance mínimo.
	MCP string `json:"mcp,omitempty"`
	// Permiso es el alcance concedido: AlcanceCompleto o AlcanceMinimo.
	Permiso string `json:"permiso"`
}

// CodificarRespuesta7600 arma lo que el daemon escribe en la terminal. Si el JSON
// pasa de MaxContexto se recorta el texto (lo único que crece).
func CodificarRespuesta7600(c ContextoPregunta) []byte {
	b, _ := json.Marshal(c)
	for len(b) > MaxContexto && len(c.Texto) > 0 {
		exceso := len(b) - MaxContexto
		corte := len(c.Texto) - exceso - 4
		if corte < 0 {
			corte = 0
		}
		for corte > 0 && c.Texto[corte]&0xC0 == 0x80 { // no partir un carácter
			corte--
		}
		c.Texto = c.Texto[:corte] + "…"
		b, _ = json.Marshal(c)
	}
	var out bytes.Buffer
	out.WriteString("\x1b]" + NumeroPregunta + ";v=1;ctx=")
	out.WriteString(base64.StdEncoding.EncodeToString(b))
	out.WriteString("\x1b\\")
	return out.Bytes()
}

// Respuesta7600 busca en lo leído de la terminal una respuesta completa a la
// pregunta y la decodifica. completa=true si la secuencia llegó entera (aunque no
// se haya podido decodificar: versión desconocida o JSON roto, ok=false).
func Respuesta7600(leido []byte) (ctx ContextoPregunta, ok, completa bool) {
	inicio := bytes.Index(leido, []byte("\x1b]"+NumeroPregunta+";"))
	if inicio < 0 {
		return ContextoPregunta{}, false, false
	}
	cuerpo := leido[inicio+2+len(NumeroPregunta)+1:]
	fin := -1
	for i, c := range cuerpo {
		if c == 0x07 || (c == 0x1b && i+1 < len(cuerpo) && cuerpo[i+1] == '\\') {
			fin = i
			break
		}
	}
	if fin < 0 {
		return ContextoPregunta{}, false, false
	}
	var version, datos string
	for _, campo := range strings.Split(string(cuerpo[:fin]), ";") {
		k, v, _ := strings.Cut(campo, "=")
		switch k {
		case "v":
			version = v
		case "ctx":
			datos = v
		}
	}
	if version != "1" || datos == "" {
		return ContextoPregunta{}, false, true
	}
	raw, err := base64.StdEncoding.DecodeString(datos)
	if err != nil || json.Unmarshal(raw, &ctx) != nil {
		return ContextoPregunta{}, false, true
	}
	return ctx, true, true
}

// TieneRespuestaDA1 dice si lo leído trae una respuesta a DA1 (ESC [ ? … c).
func TieneRespuestaDA1(leido []byte) bool {
	for i := 0; i+2 < len(leido); i++ {
		if leido[i] == 0x1b && leido[i+1] == '[' && leido[i+2] == '?' && terminaEnC(leido[i+3:]) {
			return true
		}
	}
	return false
}

// terminaEnC: dígitos y «;» y luego «c» (el resto de una respuesta a DA1).
func terminaEnC(b []byte) bool {
	for _, c := range b {
		switch {
		case c == 'c':
			return true
		case c >= '0' && c <= '9', c == ';':
		default:
			return false
		}
	}
	return false
}

// ---- Local o remoto ----

// remotos son los programas que, en primer plano de la PTY, la llevan a otra
// máquina o a un contenedor: lo que pregunte desde ahí no es de este host.
var remotos = map[string]bool{
	"ssh": true, "mosh": true, "mosh-client": true,
	"docker": true, "podman": true, "kubectl": true,
}

// RemotoDelGrupo busca, entre los miembros de un grupo de procesos, el primero que
// lleva la terminal a otra máquina. Cubre lo que el líder del grupo oculta: un
// script, «gcloud compute ssh» o «vagrant ssh» lanzan ssh dentro del mismo grupo en
// primer plano. ok=false si ninguno lo es (o no se sabe leer el grupo).
func RemotoDelGrupo(miembros []Proceso) (Proceso, bool) {
	for _, m := range miembros {
		if EsRemoto(m.Nombre) {
			return m, true
		}
	}
	return Proceso{}, false
}

// EsRemoto dice si el proceso en primer plano (su nombre, como lo da /proc/<pid>/comm)
// lleva la terminal a otra máquina o contenedor.
func EsRemoto(nombre string) bool {
	return remotos[strings.ToLower(filepath.Base(strings.TrimSpace(nombre)))]
}

// opcionesConValor son, por programa, las opciones cortas que consumen el
// argumento siguiente; sin conocerlas se tomaría su valor por el destino.
var opcionesConValor = map[string]string{
	"ssh":     "bcDEeFIiJLlmOoPpQRSWw",
	"mosh":    "p",
	"docker":  "ewuHlcvpmhaf",
	"podman":  "ewuHlcvpmhaf",
	"kubectl": "nclsfkLov",
}

// largasBooleanas son, por programa, las opciones largas que NO llevan valor. Toda
// otra opción larga sin «=» consume el argumento siguiente: equivocarse hacia ese lado
// da un destino de menos (cae al nombre del programa), nunca un valor tomado por
// destino, que podría ser un secreto (--env TOKEN=…, --token …).
var largasBooleanas = map[string]map[string]bool{
	"docker": conjunto("rm", "interactive", "tty", "privileged", "detach", "init", "stdin", "no-stdin",
		"help", "version", "debug", "tls", "tlsverify", "read-only", "publish-all", "no-healthcheck",
		"oom-kill-disable", "sig-proxy", "dry-run", "compatibility", "no-deps", "build", "no-build",
		"no-TTY", "service-ports", "all-resources", "quiet", "remove-orphans"),
	"podman": conjunto("rm", "interactive", "tty", "privileged", "detach", "init", "stdin", "no-stdin",
		"help", "version", "remote", "syslog", "read-only", "publish-all", "no-healthcheck",
		"oom-kill-disable", "sig-proxy", "tls-verify", "latest", "quiet", "no-hosts", "no-hostname"),
	"kubectl": conjunto("stdin", "tty", "quiet", "help", "version", "insecure-skip-tls-verify",
		"all-namespaces", "watch", "watch-only", "show-labels", "no-headers", "disable-compression",
		"warnings-as-errors", "ignore-not-found", "show-managed-fields", "wait", "force", "overwrite"),
	"mosh": conjunto("help", "version", "no-init", "no-ssh-pty", "local", "verbose", "predict-overwrite"),
}

func conjunto(ns ...string) map[string]bool {
	m := make(map[string]bool, len(ns))
	for _, n := range ns {
		m[n] = true
	}
	return m
}

// DestinoRemoto averigua a qué se conecta el programa remoto: el destino de un
// ssh o mosh (sin el usuario), el contenedor de un docker/podman o el pod de un
// kubectl. linea es la línea de comando del proceso (puede empezar por un
// intérprete: se busca el programa dentro). Vacío si no se pudo sacar, si lo
// encontrado no tiene forma de host o de nombre de contenedor, o si parece un
// secreto (lo que Tachar tocaría, un NOMBRE=valor): quien lo usa cae al nombre del
// programa. Es una heurística sobre los argumentos y no entiende todas las
// opciones: el resultado es una etiqueta, no una identidad verificada.
func DestinoRemoto(nombre, linea string) string {
	prog := strings.ToLower(filepath.Base(strings.TrimSpace(nombre)))
	campos := strings.Fields(linea)
	inicio := -1
	for i, c := range campos {
		if strings.ToLower(filepath.Base(c)) == prog {
			inicio = i
			break
		}
	}
	if inicio < 0 {
		return ""
	}
	args := campos[inicio+1:]
	pos := func(a []string) string {
		return primerPosicional(a, opcionesConValor[prog], largasBooleanas[prog], prog != "ssh")
	}
	var destino string
	switch prog {
	case "ssh", "mosh":
		destino = pos(args)
		destino = strings.TrimPrefix(destino, "ssh://")
		if i := strings.LastIndexByte(destino, '@'); i >= 0 {
			destino = destino[i+1:]
		}
	case "mosh-client":
		// mosh-client [-# …|] IP PUERTO
		if i := indice(args, "|"); i >= 0 {
			args = args[i+1:]
		}
		destino = primerPosicional(args, "", nil, false)
	case "docker", "podman":
		sub := pos(args)
		if sub == "compose" || sub == "container" {
			args = despuesDe(args, sub)
			sub = pos(args)
		}
		if sub != "" {
			destino = pos(despuesDe(args, sub))
		}
	case "kubectl":
		if sub := pos(args); sub != "" {
			resto := despuesDe(args, sub)
			if i := indice(resto, "--"); i >= 0 {
				resto = resto[:i]
			}
			destino = strings.TrimPrefix(pos(resto), "pod/")
		}
	}
	return LimpiarDestino(destino)
}

// reDestino es lo que puede ser un host, un contenedor, un pod o una imagen: letras,
// dígitos y . _ - : / [ ] % (direcciones IPv6, puertos, «registro/imagen:etiqueta»).
var reDestino = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.:/\[\]%-]*$`)

// LimpiarDestino deja el destino como etiqueta segura de mostrar y de guardar: en
// minúsculas, de a lo más 120 caracteres y con forma de host o nombre de contenedor.
// Devuelve vacío si no la tiene (caracteres de control, «=», espacios) o si
// Tachar lo modificaría: nunca llega a una ventana, a un log ni al disco algo que
// pueda ser un secreto.
func LimpiarDestino(s string) string {
	if s == "" || len(s) > 120 || !reDestino.MatchString(s) || Tachar(s) != s {
		return ""
	}
	return strings.ToLower(s)
}

// primerPosicional es el primer argumento que no es una opción ni el valor de una
// opción con valor. Opciones cortas con valor: las letras de conValor (como getopt: si
// la letra va al final del grupo, el valor es el argumento siguiente; si no, va pegado).
// Opciones largas: con «=» llevan el valor dentro; sin él, si largasConValor, consumen
// el argumento siguiente salvo que estén en booleanas. Para en «--».
func primerPosicional(args []string, conValor string, booleanas map[string]bool, largasConValor bool) string {
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--":
			return ""
		case strings.HasPrefix(a, "--"):
			if largasConValor && !strings.Contains(a, "=") && !booleanas[a[2:]] {
				i++
			}
		case strings.HasPrefix(a, "-") && len(a) > 1:
			if strings.Contains(a, "=") {
				continue
			}
			for j := 1; j < len(a); j++ {
				if strings.IndexByte(conValor, a[j]) >= 0 {
					if j == len(a)-1 {
						i++
					}
					break
				}
			}
		default:
			return a
		}
	}
	return ""
}

func indice(args []string, buscado string) int {
	for i, a := range args {
		if a == buscado {
			return i
		}
	}
	return -1
}

func despuesDe(args []string, tras string) []string {
	if i := indice(args, tras); i >= 0 {
		return args[i+1:]
	}
	return nil
}
