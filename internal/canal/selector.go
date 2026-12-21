package canal

import (
	"fmt"
	"path"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/antoniojosev/amnesia/internal/domain"
)

// El selector de contexto decide qué bloques de contexto (entorno, terminales,
// relevo, memoria) se le ofrecen a una sesión en un momento dado y con qué
// prioridad. Cada bloque tiene dos niveles:
//
//   - la señal mínima: una línea, y solo si aplica (algo está mal, algo cambió o
//     la persona lo pidió) y le importa a lo que la sesión está haciendo;
//   - el detalle a pedido: una herramienta (o un archivo) con la que el agente
//     trae el resto cuando lo necesita.
//
// Las reglas son puras: reciben lo que se sabe (qué archivos toca la sesión, qué
// dijo la persona, qué hay de cada bloque) y devuelven ofertas. Quien arma el
// contexto (el paquete de inicio, el contexto de la terminal, el canal) las
// consulta y, al entregar, anota la entrega en el Registro.

// Bloque es un bloque de contexto.
type Bloque = domain.BloqueContexto

// Los bloques, con el nombre que usa el dominio.
const (
	BloqueEntorno    = domain.BloqueEntorno
	BloqueTerminales = domain.BloqueTerminales
	BloqueRelevo     = domain.BloqueRelevo
	BloqueMemoria    = domain.BloqueMemoria
)

// maxSenal acota cada línea de la señal de un bloque (en runas), y
// maxLineasSenal cuántas líneas puede tener: la señal es mínima, nunca un informe.
const (
	maxSenal       = 160
	maxLineasSenal = 3
)

// Detalle es cómo pide el agente el detalle de un bloque.
type Detalle struct {
	// Via es la forma de uso con la que se registra: una herramienta o un archivo.
	Via domain.UsoBloque
	// Nombre es la herramienta (la principal, si hay varias) o el archivo.
	Nombre string
}

// String es el detalle como se le dice al agente.
func (d Detalle) String() string {
	if d.Via == domain.UsoArchivo {
		return "archivo " + d.Nombre
	}
	return "herramienta " + d.Nombre
}

// DetalleDe es el detalle a pedido de cada bloque. Las herramientas terminales y
// el anexo del relevo llegan con sus hitos (terminales como contexto, el
// relevo): el nombre queda fijado aquí para que la señal y el registro ya hablen
// de lo mismo.
func DetalleDe(b Bloque) Detalle {
	switch b {
	case BloqueEntorno:
		return Detalle{Via: domain.UsoHerramienta, Nombre: "env_status"}
	case BloqueTerminales:
		return Detalle{Via: domain.UsoHerramienta, Nombre: "terminal_list"}
	case BloqueRelevo:
		return Detalle{Via: domain.UsoArchivo, Nombre: "anexo del relevo"}
	case BloqueMemoria:
		return Detalle{Via: domain.UsoHerramienta, Nombre: "mem_search"}
	}
	return Detalle{}
}

// Hecho es lo que se sabe de un bloque en este momento. Lo arma quien tiene los
// datos (el entorno de la tarjeta, el sensor, la memoria…); el selector solo
// decide si vale la pena decirlo.
type Hecho struct {
	// Mal: algo está mal (entorno caído, tests fallidos, un comando falló en otra
	// terminal).
	Mal bool
	// Cambio: algo cambió desde la última vez que la sesión lo supo (un entorno que
	// volvió, un relevo nuevo, una decisión en el hilo).
	Cambio bool
	// Senal es la señal ya redactada, una línea y sin datos sensibles (sin URL ni
	// puerto). Vacía: el selector usa una genérica si la persona lo pidió.
	Senal string
	// Lineas es la señal cuando cuenta más de una cosa (el entorno: caído, tests
	// fallidos, errores nuevos): hasta maxLineasSenal líneas, cada una ya redactada
	// y sin datos sensibles. Si hay, manda sobre Senal.
	Lineas []string
}

// Situacion es todo lo que el selector necesita para decidir.
type Situacion struct {
	// Mensaje es lo último que escribió la persona ("" si no hay: el inicio).
	Mensaje string
	// Archivos son los que la sesión ha tocado o va a tocar (rutas relativas o
	// absolutas; solo se miran el nombre y las carpetas).
	Archivos []string
	// Hechos son los de cada bloque; un bloque ausente no tiene nada que decir.
	Hechos map[Bloque]Hecho
}

// Oferta es un bloque que conviene ofrecerle a la sesión ahora.
type Oferta struct {
	Bloque    Bloque
	Prioridad domain.PrioridadAviso
	// Motivo dice por qué se ofrece (para el registro y para depurar las reglas).
	Motivo string
	Senal  string
	// Lineas dice que la señal viene en líneas (Hecho.Lineas): un hecho por línea y
	// el detalle en la suya, aunque solo haya una.
	Lineas  bool
	Detalle Detalle
}

// Linea es la oferta como la lee el agente: la señal y cómo pedir el detalle. Una
// señal de varias líneas lleva el detalle en una línea aparte, para que cada
// línea de la señal siga siendo un hecho.
func (o Oferta) Linea() string {
	sep := " "
	if o.Lineas || strings.Contains(o.Senal, "\n") {
		sep = "\n"
	}
	return o.Senal + sep + "Detalle: " + o.Detalle.String() + "."
}

// Tokens es lo que cuesta ofrecerla (estimado).
func (o Oferta) Tokens() int { return Tokens(o.Linea()) }

// Actividad es lo que una sesión está haciendo, según los archivos que toca.
type Actividad int

const (
	// ActividadDesconocida: todavía no toca ningún archivo.
	ActividadDesconocida Actividad = iota
	// ActividadDocs: solo documentación.
	ActividadDocs
	// ActividadBackend: código de servidor, datos o migraciones.
	ActividadBackend
	// ActividadFrontend: interfaz.
	ActividadFrontend
	// ActividadConfig: configuración e infraestructura.
	ActividadConfig
	// ActividadOtra: archivos que no se reconocen (imágenes, binarios…).
	ActividadOtra
)

func (a Actividad) String() string {
	return [...]string{"desconocida", "documentación", "backend", "frontend", "configuración", "otra"}[a]
}

var (
	extDocs     = set(".md", ".mdx", ".txt", ".rst", ".adoc", ".org")
	extBackend  = set(".go", ".py", ".rb", ".php", ".java", ".kt", ".rs", ".cs", ".ex", ".exs", ".scala", ".sql", ".proto")
	extFront    = set(".tsx", ".jsx", ".vue", ".svelte", ".css", ".scss", ".sass", ".less", ".html", ".astro")
	extScript   = set(".js", ".ts", ".mjs", ".cjs", ".mts", ".cts")
	extConfig   = set(".yml", ".yaml", ".toml", ".ini", ".env", ".tf", ".hcl")
	carpetaDocs = set("docs", "doc", "documentacion", "documentation", "wiki")
	// carpetaBack son las carpetas que delatan código de servidor en un lenguaje
	// que también se usa en la interfaz (js, ts).
	carpetaBack = set("api", "server", "servidor", "backend", "back", "services", "routes", "controllers",
		"handlers", "internal", "cmd", "migrations", "db", "models", "workers", "jobs")
	nombresDocs   = set("readme", "license", "licence", "changelog", "contributing", "authors", "notice")
	nombresConfig = set("dockerfile", "makefile", "docker-compose", "compose", ".env", ".gitignore", ".dockerignore")
)

func set(xs ...string) map[string]bool {
	m := make(map[string]bool, len(xs))
	for _, x := range xs {
		m[x] = true
	}
	return m
}

// clasificar da la actividad de un solo archivo.
func clasificar(ruta string) Actividad {
	ruta = strings.ToLower(strings.ReplaceAll(strings.TrimSpace(ruta), `\`, "/"))
	if ruta == "" {
		return ActividadDesconocida
	}
	base := path.Base(ruta)
	ext := path.Ext(base)
	sinExt := strings.TrimSuffix(base, ext)
	carpetas := strings.Split(path.Dir(ruta), "/")
	enCarpeta := func(m map[string]bool) bool {
		for _, c := range carpetas {
			if m[c] {
				return true
			}
		}
		return false
	}
	switch {
	case extBackend[ext]:
		return ActividadBackend
	case extFront[ext]:
		return ActividadFrontend
	case extScript[ext]:
		if enCarpeta(carpetaBack) {
			return ActividadBackend
		}
		return ActividadFrontend
	case nombresConfig[base] || nombresConfig[sinExt] || strings.HasPrefix(base, "docker-compose") || strings.HasPrefix(base, ".env") || extConfig[ext]:
		return ActividadConfig
	case extDocs[ext] || nombresDocs[sinExt] || (ext == "" && enCarpeta(carpetaDocs)):
		return ActividadDocs
	case ext == ".json" && enCarpeta(carpetaBack):
		return ActividadBackend
	case ext == ".json":
		return ActividadConfig
	}
	return ActividadOtra
}

// ClasificarArchivos dice qué hace la sesión según los archivos que toca. Manda
// lo que más importa para el entorno: un archivo de backend la vuelve backend
// aunque toque también documentación; solo documentación es documentación.
func ClasificarArchivos(rutas []string) Actividad {
	if len(rutas) == 0 {
		return ActividadDesconocida
	}
	prioridad := map[Actividad]int{ActividadBackend: 5, ActividadFrontend: 4, ActividadConfig: 3, ActividadDocs: 2, ActividadOtra: 1}
	mejor := ActividadDesconocida
	for _, r := range rutas {
		a := clasificar(r)
		if a == ActividadDesconocida {
			continue
		}
		if prioridad[a] > prioridad[mejor] {
			mejor = a
		}
	}
	return mejor
}

// normalizar pasa a minúsculas y quita tildes, para comparar lo que escribe la
// persona sin depender de cómo lo teclee.
func normalizar(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		switch r {
		case 'á', 'à', 'ä', 'â':
			r = 'a'
		case 'é', 'è', 'ë', 'ê':
			r = 'e'
		case 'í', 'ì', 'ï', 'î':
			r = 'i'
		case 'ó', 'ò', 'ö', 'ô':
			r = 'o'
		case 'ú', 'ù', 'ü', 'û':
			r = 'u'
		}
		b.WriteRune(r)
	}
	return b.String()
}

// palabras parte un mensaje en palabras normalizadas.
func palabras(s string) []string {
	return strings.FieldsFunc(normalizar(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
}

// pedidos son las palabras y frases con que la persona pide cada bloque. Las del
// entorno son las del plan: «prueba», «levanta» y «no conecta», con sus formas.
var pedidos = map[Bloque]struct{ palabras, frases []string }{
	BloqueEntorno: {
		palabras: []string{"prueba", "pruebas", "probar", "probarlo", "probarla", "probemos", "pruebalo", "pruebala", "levanta", "levantalo", "levantala", "levantar", "levanto", "levantemos"},
		frases:   []string{"no conecta", "no conectan", "no conecto", "no me conecta", "no se conecta", "no se conectan"},
	},
	BloqueTerminales: {
		palabras: []string{"terminal", "terminales", "consola"},
		frases:   []string{"la otra terminal"},
	},
	BloqueRelevo: {
		palabras: []string{"relevo", "retoma", "retomar", "retomemos"},
		frases:   []string{"donde quedamos", "donde lo dejamos", "donde lo dejo"},
	},
	BloqueMemoria: {
		palabras: []string{"recuerdas", "recuerda", "acordamos", "decidimos", "memoria"},
		frases:   []string{"la otra vez", "como quedamos", "lo que decidimos"},
	},
}

// Pedido dice si el mensaje de la persona pide ese bloque.
func Pedido(b Bloque, mensaje string) bool {
	p, ok := pedidos[b]
	if !ok || strings.TrimSpace(mensaje) == "" {
		return false
	}
	ws := palabras(mensaje)
	for _, w := range ws {
		for _, q := range p.palabras {
			if w == q {
				return true
			}
		}
	}
	unido := " " + strings.Join(ws, " ") + " "
	for _, f := range p.frases {
		if strings.Contains(unido, " "+f+" ") {
			return true
		}
	}
	return false
}

// regla es lo propio de cada bloque: con qué prioridad base se ofrece según lo
// que hay y si le importa a lo que la sesión hace.
type regla struct {
	mal, cambio domain.PrioridadAviso
	// importa dice si el bloque vale para esa actividad. nil = siempre.
	importa func(a Actividad, h Hecho) bool
}

var reglas = map[Bloque]regla{
	// El entorno importa a quien toca código que corre (backend, interfaz,
	// configuración); a quien solo escribe documentación no, aunque el entorno esté
	// caído. Si todavía no toca nada, solo importa si está mal.
	BloqueEntorno: {mal: domain.PrioridadNormal, cambio: domain.PrioridadInfo, importa: func(a Actividad, h Hecho) bool {
		switch a {
		case ActividadBackend, ActividadFrontend, ActividadConfig:
			return true
		case ActividadDesconocida:
			return h.Mal
		}
		return false
	}},
	BloqueTerminales: {mal: domain.PrioridadNormal, cambio: domain.PrioridadInfo},
	BloqueRelevo:     {mal: domain.PrioridadNormal, cambio: domain.PrioridadNormal},
	BloqueMemoria:    {mal: domain.PrioridadNormal, cambio: domain.PrioridadNormal},
}

// sube pasa a la prioridad inmediatamente superior (alta ya es la más alta).
func sube(p domain.PrioridadAviso) domain.PrioridadAviso {
	switch p {
	case domain.PrioridadInfo:
		return domain.PrioridadNormal
	}
	return domain.PrioridadAlta
}

// Elegir decide qué bloques ofrecer: solo los que aplican (algo está mal, cambió
// o la persona lo pidió) y le importan a lo que la sesión hace, de más a menos
// prioritario. Que la persona pida un bloque («prueba», «levanta», «no conecta»
// para el entorno) lo ofrece aunque no haya novedad y le sube un nivel la
// prioridad que tendría por lo que hay. Nunca ofrece un bloque sin nada que
// decir ni al que nadie pidió.
func Elegir(s Situacion) []Oferta {
	actividad := ClasificarArchivos(s.Archivos)
	var out []Oferta
	for _, b := range domain.BloquesContexto() {
		h := s.Hechos[b]
		r := reglas[b]
		pedido := Pedido(b, s.Mensaje)
		novedad := h.Mal || h.Cambio
		if !pedido && !novedad {
			continue
		}
		motivo := ""
		prio := domain.PrioridadInfo
		switch {
		case h.Mal:
			prio, motivo = r.mal, "algo está mal"
		case h.Cambio:
			prio, motivo = r.cambio, "cambió"
		}
		if !pedido && r.importa != nil && !r.importa(actividad, h) {
			continue // hay novedad, pero no le importa a lo que está haciendo
		}
		if pedido {
			prio = sube(prio)
			if motivo == "" {
				motivo = "la persona lo pidió"
			} else {
				motivo += " y la persona lo pidió"
			}
		} else if actividad != ActividadDesconocida {
			motivo += " y toca " + actividad.String()
		}
		out = append(out, Oferta{Bloque: b, Prioridad: prio, Motivo: motivo, Senal: senalDe(b, h), Lineas: len(h.Lineas) > 0 && strings.TrimSpace(strings.Join(h.Lineas, "")) != "", Detalle: DetalleDe(b)})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Prioridad.Peso() < out[j].Prioridad.Peso() })
	return out
}

// senalDe da la señal del bloque: la que armó quien tiene los datos (una línea o,
// si dio Lineas, hasta maxLineasSenal separadas por salto de línea) o, si no hay,
// una genérica (sin números ni direcciones).
func senalDe(b Bloque, h Hecho) string {
	if len(h.Lineas) > 0 {
		var ls []string
		for _, l := range h.Lineas {
			if l = recortar(l, maxSenal); l != "" {
				ls = append(ls, l)
			}
			if len(ls) == maxLineasSenal {
				break
			}
		}
		if len(ls) > 0 {
			return strings.Join(ls, "\n")
		}
	}
	if s := recortar(h.Senal, maxSenal); s != "" {
		return s
	}
	nombre := string(b)
	r, n := utf8.DecodeRuneInString(nombre)
	return fmt.Sprintf("%s%s: sin novedades.", strings.ToUpper(string(r)), nombre[n:])
}
