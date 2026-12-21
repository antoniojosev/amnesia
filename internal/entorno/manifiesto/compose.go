package manifiesto

import (
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// Compose es lo que amnesia lee de uno o varios archivos compose: los servicios
// con su imagen, sus puertos y de quién dependen. No lleva variables de
// entorno ni secretos: no hacen falta para armar el borrador y no deben salir
// por la API.
type Compose struct {
	// Archivos son los archivos leídos, relativos al repo, en orden de
	// combinación.
	Archivos  []string          `json:"archivos"`
	Servicios []ServicioCompose `json:"servicios"`
}

// ServicioCompose es un servicio de compose.
type ServicioCompose struct {
	Nombre string `json:"nombre"`
	Imagen string `json:"imagen,omitempty"`
	// Build dice que el servicio se construye desde un Dockerfile del repo.
	Build     bool     `json:"build,omitempty"`
	Puertos   []Puerto `json:"puertos,omitempty"`
	DependeDe []string `json:"depende_de,omitempty"`
	Perfiles  []string `json:"perfiles,omitempty"`
	// NombreContenedor fijo (container_name): dos entornos del mismo compose no
	// pueden convivir con él, y e1-3 lo tiene que reescribir.
	NombreContenedor string `json:"nombre_contenedor,omitempty"`
	// Datos es el tipo de servicio de datos que la imagen delata ("" = no lo es).
	Datos string `json:"datos,omitempty"`
}

// Puerto es un puerto publicado de un servicio. Publicado es 0 cuando no se fija
// (lo elige Docker) o depende de una variable sin valor por defecto.
type Puerto struct {
	Publicado int    `json:"publicado,omitempty"`
	Interno   int    `json:"interno"`
	Protocolo string `json:"protocolo,omitempty"`
	// Rango dice que la entrada era un rango («8000-8010:8000-8010»): Publicado
	// e Interno son solo el primer puerto y no describen la entrada completa.
	Rango bool `json:"rango,omitempty"`
	// SinResolver dice que la entrada no se pudo interpretar (depende de una
	// variable sin valor, como «${PORT}:${PORT}»): se conserva para que quien
	// arma el entorno no la pierda en silencio. Los demás campos no valen.
	SinResolver bool `json:"sin_resolver,omitempty"`
}

// puertoInterno es el primer puerto interno conocido del servicio (0 si ninguno).
func (s ServicioCompose) puertoInterno() int {
	for _, p := range s.Puertos {
		if !p.SinResolver && p.Interno > 0 {
			return p.Interno
		}
	}
	return 0
}

// archivosCompose son los nombres que Compose busca, por prioridad.
var archivosCompose = []string{"compose.yaml", "compose.yml", "docker-compose.yaml", "docker-compose.yml"}

// overridesCompose son los archivos que Compose suma solo cuando no se le dan -f.
var overridesCompose = map[string][]string{
	"compose.yaml":        {"compose.override.yaml", "compose.override.yml"},
	"compose.yml":         {"compose.override.yaml", "compose.override.yml"},
	"docker-compose.yaml": {"docker-compose.override.yaml", "docker-compose.override.yml"},
	"docker-compose.yml":  {"docker-compose.override.yaml", "docker-compose.override.yml"},
}

// archivosComposeDelRepo devuelve el compose de la raíz del repo y su override,
// si los hay.
func (r repo) archivosComposeDelRepo() []string {
	for _, c := range archivosCompose {
		if !r.existe(c) {
			continue
		}
		out := []string{c}
		for _, o := range overridesCompose[c] {
			if r.existe(o) {
				out = append(out, o)
				break
			}
		}
		return out
	}
	return nil
}

type composeYAML struct {
	Services map[string]servicioYAML `yaml:"services"`
}

type servicioYAML struct {
	Image         string   `yaml:"image"`
	Build         any      `yaml:"build"`
	Ports         []any    `yaml:"ports"`
	DependsOn     any      `yaml:"depends_on"`
	Profiles      []string `yaml:"profiles"`
	ContainerName string   `yaml:"container_name"`
}

// leerCompose lee y combina los archivos compose dados. Un archivo que no
// existe o no se puede interpretar es un error: se pidió leerlo.
//
// env, si no es nil, resuelve las variables de las entradas de ports como lo
// haría Compose: primero env y, si falta, el .env del directorio de proyecto,
// que para Compose es la carpeta del primer archivo -f (no la raíz del repo: un
// compose en .devcontainer/ lee .devcontainer/.env). Con nil solo cuentan los
// valores por defecto (${PUERTO:-8080}).
func (r repo) leerCompose(archivos []string, env map[string]string) (*Compose, error) {
	var busca func(string) (string, bool)
	if env != nil && len(archivos) > 0 {
		dotenv := r.leerDotenv(path.Dir(filepath.ToSlash(archivos[0])))
		busca = func(k string) (string, bool) {
			if v, ok := env[k]; ok {
				return v, true
			}
			v, ok := dotenv[k]
			return v, ok
		}
	}
	c := &Compose{Archivos: archivos}
	idx := map[string]int{}
	for _, a := range archivos {
		b, err := r.leer(a)
		if err != nil {
			if errors.Is(err, errNoHay) {
				return nil, fmt.Errorf("%s: no existe", a)
			}
			return nil, err
		}
		var doc composeYAML
		if err := yaml.Unmarshal(b, &doc); err != nil {
			return nil, fmt.Errorf("%s: YAML inválido: %s", a, yamlMotivo(err))
		}
		// Los servicios, en el orden en que el archivo los declara: el mapa de Go
		// lo pierde y el orden decide qué servicio se propone como «la app».
		for _, nombre := range ordenServicios(b, doc.Services) {
			s := doc.Services[nombre]
			sv := ServicioCompose{
				Nombre: nombre, Imagen: s.Image, Build: s.Build != nil,
				Perfiles: s.Profiles, NombreContenedor: s.ContainerName,
				DependeDe: dependencias(s.DependsOn),
			}
			for _, p := range s.Ports {
				pt, ok := puertoComposeEnv(p, busca)
				if !ok {
					// No se descarta: sin él, el override pisaría la lista de puertos
					// del servicio y lo borraría, o dejaría la publicación original.
					pt = Puerto{SinResolver: true}
				}
				sv.Puertos = append(sv.Puertos, pt)
			}
			sv.Datos = tipoDatos(sv.Imagen)
			if i, ok := idx[nombre]; ok {
				c.Servicios[i] = fusionar(c.Servicios[i], sv)
				continue
			}
			idx[nombre] = len(c.Servicios)
			c.Servicios = append(c.Servicios, sv)
		}
	}
	return c, nil
}

// leerDotenv lee el .env de la carpeta dir del repo (el directorio de proyecto,
// que es de donde Compose lo toma para interpolar): líneas CLAVE=valor, con
// «export» opcional, comillas y comentarios. El de otra carpeta no cuenta. Un
// .env que no existe o no se puede leer es un mapa vacío.
func (r repo) leerDotenv(dir string) map[string]string {
	out := map[string]string{}
	b, err := r.leer(path.Join(dir, ".env"))
	if err != nil {
		return out
	}
	for _, l := range strings.Split(string(b), "\n") {
		l = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(l), "export "))
		if l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		k, v, ok := strings.Cut(l, "=")
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		if !ok || !nombreVarRe.MatchString(k) || nombreVarRe.FindString(k) != k {
			continue
		}
		if n := len(v); n >= 2 && (v[0] == '"' || v[0] == '\'') && v[n-1] == v[0] {
			v = v[1 : n-1]
		} else if i := strings.Index(v, " #"); i >= 0 {
			v = strings.TrimSpace(v[:i])
		}
		out[k] = v
	}
	return out
}

// fusionar aplica un archivo posterior (override) sobre un servicio: la imagen
// y las propiedades escalares se reemplazan; los puertos y dependencias se suman.
func fusionar(base, sobre ServicioCompose) ServicioCompose {
	if sobre.Imagen != "" {
		base.Imagen = sobre.Imagen
		base.Datos = sobre.Datos
	}
	base.Build = base.Build || sobre.Build
	if sobre.NombreContenedor != "" {
		base.NombreContenedor = sobre.NombreContenedor
	}
	base.Puertos = append(base.Puertos, sobre.Puertos...)
	for _, d := range sobre.DependeDe {
		if !contiene(base.DependeDe, d) {
			base.DependeDe = append(base.DependeDe, d)
		}
	}
	if len(sobre.Perfiles) > 0 {
		base.Perfiles = sobre.Perfiles
	}
	return base
}

func contiene(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

// ordenServicios da los nombres de servicios en el orden del documento. Si no
// se puede leer el orden, el alfabético.
func ordenServicios(b []byte, servicios map[string]servicioYAML) []string {
	var doc struct {
		Services yaml.Node `yaml:"services"`
	}
	var out []string
	if yaml.Unmarshal(b, &doc) == nil && doc.Services.Kind == yaml.MappingNode {
		for i := 0; i+1 < len(doc.Services.Content); i += 2 {
			if k := doc.Services.Content[i].Value; k != "<<" {
				if _, ok := servicios[k]; ok {
					out = append(out, k)
				}
			}
		}
	}
	if len(out) == len(servicios) {
		return out
	}
	out = out[:0]
	for k := range servicios {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// dependencias lee depends_on, que es una lista o un mapa nombre → condición.
func dependencias(v any) []string {
	var out []string
	switch d := v.(type) {
	case []any:
		for _, x := range d {
			if s, ok := x.(string); ok {
				out = append(out, s)
			}
		}
	case map[string]any:
		for k := range d {
			out = append(out, k)
		}
		sort.Strings(out)
	}
	return out
}

// variableRe halla las variables de una entrada de ports: «$$», «${…}» y «$NOMBRE».
var variableRe = regexp.MustCompile(`\$\$|\$\{[^}]*\}|\$[A-Za-z_][A-Za-z0-9_]*`)

var nombreVarRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*`)

// interpolar resuelve las variables de s como Compose: ${V}, $V, ${V:-def},
// ${V-def}, ${V:=def}, ${V:?msg}, ${V:+alt}. busca da el valor de una variable
// (nil = ninguna está definida); lo que no tiene valor ni defecto queda vacío.
func interpolar(s string, busca func(string) (string, bool)) string {
	return variableRe.ReplaceAllStringFunc(s, func(m string) string {
		if m == "$$" {
			return "$"
		}
		interior := strings.TrimSuffix(strings.TrimPrefix(m, "${"), "}")
		if !strings.HasPrefix(m, "${") {
			interior = m[1:]
		}
		nombre := nombreVarRe.FindString(interior)
		if nombre == "" {
			return ""
		}
		resto := interior[len(nombre):]
		valor, def := "", false
		if busca != nil {
			valor, def = busca(nombre)
		}
		op, arg := "", ""
		for _, o := range []string{":-", ":=", ":?", ":+", "-", "=", "?", "+"} {
			if strings.HasPrefix(resto, o) {
				op, arg = o, resto[len(o):]
				break
			}
		}
		puesta := def && (valor != "" || !strings.HasPrefix(op, ":"))
		switch strings.TrimPrefix(op, ":") {
		case "-", "=":
			if puesta {
				return valor
			}
			return arg
		case "+":
			if puesta {
				return arg
			}
			return ""
		}
		return valor
	})
}

// puertoCompose interpreta una entrada de ports sin variables de entorno: solo
// cuentan los valores por defecto.
func puertoCompose(v any) (Puerto, bool) { return puertoComposeEnv(v, nil) }

// puertoComposeEnv interpreta una entrada de ports: la forma corta («8080:80»,
// «127.0.0.1:8080:80/tcp», un rango) o la larga ({target, published}), con las
// variables resueltas por busca.
func puertoComposeEnv(v any, busca func(string) (string, bool)) (Puerto, bool) {
	switch p := v.(type) {
	case int:
		return Puerto{Interno: p}, p >= 1 && p <= 65535
	case string:
		return puertoCorto(p, busca)
	case map[string]any:
		t := 0
		switch x := p["target"].(type) {
		case int:
			t = x
		case string:
			t, _ = strconv.Atoi(strings.TrimSpace(interpolar(x, busca)))
		}
		pub, rango := 0, false
		switch x := p["published"].(type) {
		case int:
			pub = x
		case string:
			x = interpolar(x, busca)
			rango = strings.Contains(x, "-")
			pub, _ = strconv.Atoi(strings.TrimSpace(strings.SplitN(x, "-", 2)[0]))
		}
		proto, _ := p["protocol"].(string)
		if proto == "tcp" {
			proto = ""
		}
		return Puerto{Publicado: pub, Interno: t, Protocolo: proto, Rango: rango}, t >= 1 && t <= 65535
	}
	return Puerto{}, false
}

func puertoCorto(s string, busca func(string) (string, bool)) (Puerto, bool) {
	s = interpolar(strings.TrimSpace(s), busca)
	proto := ""
	if i := strings.LastIndex(s, "/"); i >= 0 {
		proto, s = s[i+1:], s[:i]
		if proto == "tcp" {
			proto = ""
		}
	}
	if strings.HasPrefix(s, "[") { // [::1]:8080:80
		if i := strings.Index(s, "]:"); i >= 0 {
			s = s[i+2:]
		}
	}
	partes := strings.Split(s, ":")
	rango := false
	primero := func(r string) int { // de un rango «8000-8010» el primero
		r, _, esRango := strings.Cut(r, "-")
		rango = rango || esRango
		n, _ := strconv.Atoi(r)
		return n
	}
	var pub, interno int
	switch len(partes) {
	case 1:
		interno = primero(partes[0])
	case 2:
		pub, interno = primero(partes[0]), primero(partes[1])
	case 3: // ip:publicado:interno
		pub, interno = primero(partes[1]), primero(partes[2])
	default:
		return Puerto{}, false
	}
	return Puerto{Publicado: pub, Interno: interno, Protocolo: proto, Rango: rango}, interno >= 1 && interno <= 65535
}

// imagenesDatos son las imágenes (el último tramo de la ruta, sin etiqueta) que
// delatan un servicio de datos. Exactas: mongo-express o redis-commander no lo son.
var imagenesDatos = map[string]string{
	"postgres": DatosPostgres, "postgresql": DatosPostgres, "postgis": DatosPostgres,
	"pgvector": DatosPostgres, "timescaledb": DatosPostgres,
	"mysql": DatosMySQL, "mariadb": DatosMySQL,
	"redis": DatosRedis, "valkey": DatosRedis,
	"mongo": DatosMongo, "mongodb": DatosMongo,
}

// tipoDatos dice qué servicio de datos es una imagen ("" si no es ninguno).
func tipoDatos(imagen string) string {
	if imagen == "" {
		return ""
	}
	imagen, _, _ = strings.Cut(imagen, "@")
	nombre := path.Base(imagen)
	nombre, _, _ = strings.Cut(nombre, ":")
	return imagenesDatos[strings.ToLower(nombre)]
}

// nombresApp son los nombres de servicio que suelen ser «la app».
var nombresApp = []string{"app", "api", "web", "backend", "server", "frontend"}

// servicioApp propone cuál es la app: un servicio que no sea de datos y
// publique algún puerto; gana el que se construye desde el repo y, a igualdad,
// el de un nombre típico y luego el primero del archivo.
func (c *Compose) servicioApp() *ServicioCompose {
	var mejor *ServicioCompose
	mejorPuntos := -1
	for i := range c.Servicios {
		s := &c.Servicios[i]
		if s.Datos != "" || len(s.Puertos) == 0 {
			continue
		}
		puntos := 0
		if s.Build {
			puntos += 4
		}
		if contiene(nombresApp, strings.ToLower(s.Nombre)) {
			puntos += 2
		}
		if len(s.Perfiles) == 0 {
			puntos++
		}
		if puntos > mejorPuntos {
			mejor, mejorPuntos = s, puntos
		}
	}
	return mejor
}

// servicio da el servicio con ese nombre (nil si el compose no lo tiene).
func (c *Compose) servicio(nombre string) *ServicioCompose {
	for i := range c.Servicios {
		if c.Servicios[i].Nombre == nombre {
			return &c.Servicios[i]
		}
	}
	return nil
}

// servicioDatos propone el primer servicio de datos.
func (c *Compose) servicioDatos() *ServicioCompose {
	for i := range c.Servicios {
		if c.Servicios[i].Datos != "" {
			return &c.Servicios[i]
		}
	}
	return nil
}

// valorCitadoRe es el valor que yaml.v3 pone entre el tipo y « into» en un error
// de tipo («!!str `valor` into []string»). Se quita todo lo que va de «!!tipo » a
// la última « into », sin buscar acentos graves: el valor puede llevar uno.
var valorCitadoRe = regexp.MustCompile(`(?s)(!!\S+) .* into `)

// yamlMotivo resume un error de YAML sin citar el contenido. Un error de tipo
// de un campo («profiles: dev» en vez de una lista) dice la línea y el tipo
// sin el valor: «line 5: cannot unmarshal !!str into []string».
func yamlMotivo(err error) string {
	var te *yaml.TypeError
	if errors.As(err, &te) && len(te.Errors) > 0 {
		m := strings.TrimSpace(valorCitadoRe.ReplaceAllString(te.Errors[0], "$1 into "))
		if n := len(te.Errors) - 1; n > 0 {
			m += fmt.Sprintf(" (y %d más)", n)
		}
		return m
	}
	m := strings.TrimPrefix(err.Error(), "yaml: ")
	if i := strings.Index(m, "\n"); i >= 0 {
		m = m[:i]
	}
	return m
}
