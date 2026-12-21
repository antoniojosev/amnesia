package nivel

import (
	"fmt"
	"slices"
	"strconv"

	"gopkg.in/yaml.v3"

	"github.com/antoniojosev/amnesia/internal/entorno/manifiesto"
)

// Dirección de loopback donde se publican los puertos de un entorno: el proxy
// del daemon llega ahí y nada más. Exponerlos a la red local es una decisión
// aparte (permitir_red), no un efecto de levantar el entorno.
const hostLoopback = "127.0.0.1"

// puertosDatos son los puertos por defecto de cada servicio de datos.
var puertosDatos = map[string]int{
	manifiesto.DatosPostgres: 5432,
	manifiesto.DatosMySQL:    3306,
	manifiesto.DatosRedis:    6379,
	manifiesto.DatosMongo:    27017,
}

// PuertoServicio es un puerto de un servicio de compose publicado en el host.
type PuertoServicio struct {
	Servicio  string `json:"servicio"`
	Interno   int    `json:"interno"`
	Protocolo string `json:"protocolo"` // tcp | udp
	Publicado int    `json:"publicado"` // el puerto de loopback que amnesia reservó
}

// DatosCompose es el servicio de datos del entorno, reconocido por su imagen
// (o declarado en el manifiesto), con el puerto de loopback desde el que se le
// llega (para el explorador de datos y los snapshots).
type DatosCompose struct {
	Tipo      string `json:"tipo"`
	Servicio  string `json:"servicio"`
	Interno   int    `json:"interno"`
	Publicado int    `json:"publicado,omitempty"`
}

// Override es el archivo de fusión que amnesia le suma al compose del repo.
// Solo toca tres cosas por servicio: etiquetas, puertos publicados y
// container_name; nunca redes, alias, expose, depends_on ni nada de lo que
// hace que los servicios se vean entre sí.
type Override struct {
	// YAML es el contenido del archivo (se escribe fuera del repo).
	YAML []byte
	// Puertos son los puertos publicados tal como quedan en el host.
	Puertos []PuertoServicio
	// Datos es el servicio de datos, si hay.
	Datos *DatosCompose
	// Avisos son frases para la persona sobre lo que no se pudo remapear.
	Avisos []string
}

// puertoPlan es un puerto de un servicio, antes de tener puerto de host.
type puertoPlan struct {
	interno   int
	protocolo string
}

type servicioPlan struct {
	nombre string
	// quitarNombre: el servicio fija container_name y hay que soltarlo.
	quitarNombre bool
	puertos      []puertoPlan
}

// planOverride es lo que hay que publicar: de él sale cuántos puertos reservar.
type planOverride struct {
	servicios []servicioPlan
	datos     *datosPlan
	avisos    []string
}

type datosPlan struct {
	tipo, servicio string
	interno        int
}

// puertoExtra es un puerto que el manifiesto pide publicar aunque el compose no
// lo haga (forwardPorts de un devcontainer).
type puertoExtra struct {
	servicio string
	interno  int
}

// total es cuántos puertos de host hacen falta.
func (p planOverride) total() int {
	n := 0
	for _, s := range p.servicios {
		n += len(s.puertos)
	}
	return n
}

// planear decide qué se publica de cada servicio:
//
//   - todo puerto que el compose declara (publicado o no) se republica en
//     loopback con un puerto de host propio del entorno, y conserva el interno;
//   - los puertos extra del manifiesto se suman;
//   - el servicio de datos, reconocido por su imagen, publica su puerto de
//     siempre aunque el compose no lo hiciera, para poder llegar a él desde el host;
//   - un servicio con un rango de puertos, o con una entrada de ports que no se
//     pudo interpretar (depende de una variable sin valor), no se toca: no se
//     sabe remapear sin cambiar el significado, y publicar solo el resto
//     reemplazaría la lista y haría desaparecer esa entrada. Se avisa que ese
//     servicio no se remapea y que Compose probablemente no lo levante hasta
//     que se defina la variable;
//   - un container_name fijo se suelta: con él, dos entornos del mismo compose
//     no pueden convivir.
func planear(c *manifiesto.Compose, extras []puertoExtra, declarado *manifiesto.Datos) planOverride {
	var p planOverride
	svDatos, tipoDatos := servicioDeDatos(c, declarado)
	for _, s := range c.Servicios {
		sp := servicioPlan{nombre: s.Nombre, quitarNombre: s.NombreContenedor != ""}
		if s.NombreContenedor != "" {
			p.avisos = append(p.avisos, fmt.Sprintf("El servicio %s fija container_name «%s»: se quita en este entorno para que conviva con otros del mismo compose. Si otro servicio lo usa como nombre de host, debe usar «%s».", s.Nombre, s.NombreContenedor, s.Nombre))
		}
		if slices.ContainsFunc(s.Puertos, func(pt manifiesto.Puerto) bool { return pt.SinResolver }) {
			p.avisos = append(p.avisos, fmt.Sprintf("El servicio %s tiene una entrada de ports que depende de una variable sin valor (por ejemplo «${PUERTO}:${PUERTO}»): no se remapea ni se borra ninguna entrada, y Compose probablemente no levante ese servicio hasta que se defina la variable (con ella sin valor falla al interpretar el puerto). Defínela en el .env junto al compose (la carpeta del primer archivo compose) o en los secretos del entorno.", s.Nombre))
			p.servicios = append(p.servicios, sp)
			continue
		}
		if slices.ContainsFunc(s.Puertos, func(pt manifiesto.Puerto) bool { return pt.Rango }) {
			p.avisos = append(p.avisos, fmt.Sprintf("El servicio %s publica un rango de puertos: no se remapea y puede chocar con otro entorno.", s.Nombre))
			p.servicios = append(p.servicios, sp)
			continue
		}
		agregar := func(interno int, proto string) {
			if proto == "" {
				proto = "tcp"
			}
			pp := puertoPlan{interno, proto}
			if interno > 0 && !slices.Contains(sp.puertos, pp) {
				sp.puertos = append(sp.puertos, pp)
			}
		}
		for _, pt := range s.Puertos {
			agregar(pt.Interno, pt.Protocolo)
		}
		for _, e := range extras {
			if e.servicio == s.Nombre {
				agregar(e.interno, "tcp")
			}
		}
		if svDatos != nil && svDatos.Nombre == s.Nombre {
			if pd, ok := puertosDatos[tipoDatos]; ok {
				agregar(pd, "tcp")
				p.datos = &datosPlan{tipo: tipoDatos, servicio: s.Nombre, interno: pd}
			}
		}
		p.servicios = append(p.servicios, sp)
	}
	return p
}

// servicioDeDatos halla el servicio de datos: el que declara el manifiesto o, si
// no, el primero cuya imagen es de una base de datos o un caché conocido.
func servicioDeDatos(c *manifiesto.Compose, declarado *manifiesto.Datos) (*manifiesto.ServicioCompose, string) {
	if declarado != nil && declarado.Servicio != "" {
		for i := range c.Servicios {
			if c.Servicios[i].Nombre == declarado.Servicio {
				s := &c.Servicios[i]
				tipo := declarado.Tipo
				if tipo == "" {
					tipo = s.Datos
				}
				return s, tipo
			}
		}
		return nil, ""
	}
	for i := range c.Servicios {
		if c.Servicios[i].Datos != "" {
			return &c.Servicios[i], c.Servicios[i].Datos
		}
	}
	return nil, ""
}

// generar arma el override con los puertos de host ya reservados, en el mismo
// orden que planear los cuenta.
func (p planOverride) generar(tarjeta, workspace string, hosts []int) (Override, error) {
	if len(hosts) != p.total() {
		return Override{}, fmt.Errorf("override: hacen falta %d puertos y hay %d", p.total(), len(hosts))
	}
	out := Override{Avisos: p.avisos}
	servicios := mapa()
	i := 0
	for _, s := range p.servicios {
		sv := mapa()
		// Las etiquetas son lo que hace que lo descubra el entorno de la tarjeta.
		sv.poner("labels", mapa().
			poner("amnesia.tarjeta", cadena(tarjeta)).
			poner("amnesia.workspace", cadena(workspace)))
		if s.quitarNombre {
			sv.poner("container_name", &yaml.Node{Kind: yaml.ScalarNode, Tag: "!reset", Value: "null"})
		}
		if len(s.puertos) > 0 {
			lista := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!override"}
			for _, pt := range s.puertos {
				host := hosts[i]
				i++
				e := mapa().
					poner("target", entero(pt.interno)).
					poner("published", cadena(strconv.Itoa(host))).
					poner("host_ip", cadena(hostLoopback)).
					poner("protocol", cadena(pt.protocolo))
				lista.Content = append(lista.Content, e.n)
				out.Puertos = append(out.Puertos, PuertoServicio{Servicio: s.nombre, Interno: pt.interno, Protocolo: pt.protocolo, Publicado: host})
			}
			sv.poner("ports", lista)
		}
		servicios.poner(s.nombre, sv)
	}
	if d := p.datos; d != nil {
		out.Datos = &DatosCompose{Tipo: d.tipo, Servicio: d.servicio, Interno: d.interno}
		for _, pt := range out.Puertos {
			if pt.Servicio == d.servicio && pt.Interno == d.interno && pt.Protocolo == "tcp" {
				out.Datos.Publicado = pt.Publicado
			}
		}
	}
	raiz := mapa().poner("services", servicios)
	b, err := yaml.Marshal(&yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{raiz.n}})
	if err != nil {
		return Override{}, err
	}
	out.YAML = append([]byte("# Generado por amnesia para este entorno; no se edita. Solo etiquetas, puertos publicados y container_name.\n"), b...)
	return out, nil
}

// Constructores mínimos de nodos YAML: se arma el árbol y no el texto, así que
// ningún valor (nombre de tarjeta, de workspace) puede romper el documento.

// mapaYAML es un mapa YAML que conserva el orden en que se le añaden claves.
type mapaYAML struct{ n *yaml.Node }

func mapa() *mapaYAML { return &mapaYAML{&yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}} }

// poner añade clave: valor y devuelve el mapa para encadenar.
func (m *mapaYAML) poner(clave string, valor any) *mapaYAML {
	var v *yaml.Node
	switch x := valor.(type) {
	case *mapaYAML:
		v = x.n
	case *yaml.Node:
		v = x
	}
	m.n.Content = append(m.n.Content, cadena(clave), v)
	return m
}

func cadena(s string) *yaml.Node { return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: s} }

func entero(n int) *yaml.Node {
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!int", Value: strconv.Itoa(n)}
}
