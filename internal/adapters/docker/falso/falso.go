// Package falso es un doble de Docker Compose en memoria para probar el nivel
// compose sin Docker. No ejecuta nada: lee los archivos compose que se le dan,
// los combina como lo haría Compose en lo que amnesia toca (puertos con
// !override, container_name con !reset, etiquetas) y se comporta como un host
// donde los puertos publicados y los nombres de contenedor son únicos: levantar
// dos proyectos que publican el mismo puerto falla igual que en Docker.
//
// Es seguro para uso concurrente y registra cada llamada.
package falso

import (
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/antoniojosev/amnesia/internal/adapters/docker"
)

var (
	_ docker.Motor    = (*Docker)(nil)
	_ docker.Listador = (*Docker)(nil)
)

// Llamada es una invocación registrada.
type Llamada struct {
	Verbo     string // disponible, up, down, ps, exec, logs
	Proyecto  string
	Archivos  []string
	Servicios []string // up: los pedidos; exec: [servicio, comando...]
	Volumenes bool     // down
	Env       []string
}

// Servicio es lo que el falso sabe de un servicio levantado.
type Servicio struct {
	Nombre     string
	Contenedor string
	Etiquetas  map[string]string
	// Puertos son los publicados en el host (los efímeros ya resueltos).
	Puertos []docker.PuertoPublicado
	Estado  string
	Salud   string // healthy, unhealthy, starting o vacío (sin healthcheck)
	Salida  int
}

type puerto struct {
	host, interno int
	proto         string
}

type servicioEf struct {
	nombre     string
	contenedor string
	etiquetas  map[string]string
	puertos    []puerto
}

// Docker es el doble.
type Docker struct {
	mu sync.Mutex
	// Motivo, si no está vacío, hace que Disponible falle con ese motivo.
	Motivo string
	// ErrUp, si no es nil, hace fallar el próximo Up (una sola vez).
	ErrUp error
	// ErrExec hace fallar el Exec que lleve ese servicio.
	ErrExec map[string]error
	// ErrPS, si no es nil, hace fallar PS.
	ErrPS error
	// SaludInicial es la salud con la que arrancan los servicios por nombre.
	SaludInicial map[string]string
	// TextoLogs es lo que devuelve Logs, por proyecto.
	TextoLogs map[string]string

	proyectos map[string]map[string]*Servicio
	efimero   int
	llamadas  []Llamada
}

// NuevoDocker crea un host sin proyectos.
func NuevoDocker() *Docker { return &Docker{efimero: 40000} }

func (d *Docker) registrar(l Llamada) { d.llamadas = append(d.llamadas, l) }

// Llamadas devuelve las invocaciones registradas, en orden.
func (d *Docker) Llamadas() []Llamada {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]Llamada(nil), d.llamadas...)
}

// Proyectos devuelve los nombres de los proyectos levantados, ordenados.
func (d *Docker) Proyectos() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	var out []string
	for p := range d.proyectos {
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}

// ProyectosAmnesia lista los proyectos levantados cuyos servicios llevan las
// etiquetas amnesia.workspace y amnesia.tarjeta, ordenados por nombre.
func (d *Docker) ProyectosAmnesia(context.Context) ([]docker.ProyectoAmnesia, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	var out []docker.ProyectoAmnesia
	for nombre, svs := range d.proyectos {
		for _, s := range svs {
			if ws, tj := s.Etiquetas["amnesia.workspace"], s.Etiquetas["amnesia.tarjeta"]; ws != "" && tj != "" {
				out = append(out, docker.ProyectoAmnesia{Nombre: nombre, Workspace: ws, Tarjeta: tj})
				break
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Nombre < out[j].Nombre })
	return out, nil
}

// Servicios devuelve una copia de los servicios de un proyecto.
func (d *Docker) Servicios(proyecto string) map[string]Servicio {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := map[string]Servicio{}
	for n, s := range d.proyectos[proyecto] {
		out[n] = *s
	}
	return out
}

// Terminar marca un servicio como terminado con ese código.
func (d *Docker) Terminar(proyecto, servicio string, codigo int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if s := d.proyectos[proyecto][servicio]; s != nil {
		s.Estado, s.Salida = "exited", codigo
	}
}

// PonerSalud fija la salud que PS informa de un servicio.
func (d *Docker) PonerSalud(proyecto, servicio, salud string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if s := d.proyectos[proyecto][servicio]; s != nil {
		s.Salud = salud
	}
}

func (d *Docker) Disponible(context.Context) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.registrar(Llamada{Verbo: "disponible"})
	if d.Motivo != "" {
		return &docker.SinDocker{Motivo: d.Motivo}
	}
	return nil
}

func (d *Docker) Up(_ context.Context, o docker.Orden, servicios []string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.registrar(Llamada{Verbo: "up", Proyecto: o.Proyecto, Archivos: o.Archivos, Servicios: servicios, Env: o.Env})
	if d.ErrUp != nil {
		err := d.ErrUp
		d.ErrUp = nil
		return err
	}
	ef, err := combinar(o.Archivos)
	if err != nil {
		return d.fallar(o, "invalid compose project: "+err.Error())
	}
	if len(servicios) > 0 {
		var filtrados []*servicioEf
		for _, s := range ef {
			if contiene(servicios, s.nombre) {
				filtrados = append(filtrados, s)
			}
		}
		ef = filtrados
	}
	// Choques con los demás proyectos: puertos publicados y nombres de contenedor.
	for nombre, svs := range d.proyectos {
		if nombre == o.Proyecto {
			continue
		}
		for _, s := range ef {
			if s.contenedor != "" {
				for _, otro := range svs {
					if otro.Contenedor == s.contenedor {
						return d.fallar(o, fmt.Sprintf("Error response from daemon: Conflict. The container name \"/%s\" is already in use by container in project %s.", s.contenedor, nombre))
					}
				}
			}
			for _, p := range s.puertos {
				if p.host == 0 {
					continue
				}
				for _, otro := range svs {
					for _, op := range otro.Puertos {
						if op.Host == p.host && op.Protocolo == p.proto {
							return d.fallar(o, fmt.Sprintf("Error response from daemon: driver failed programming external connectivity: Bind for 0.0.0.0:%d failed: port is already allocated", p.host))
						}
					}
				}
			}
		}
	}
	if d.proyectos == nil {
		d.proyectos = map[string]map[string]*Servicio{}
	}
	nuevo := map[string]*Servicio{}
	for _, s := range ef {
		sv := &Servicio{Nombre: s.nombre, Contenedor: s.contenedor, Etiquetas: s.etiquetas, Estado: "running", Salud: d.SaludInicial[s.nombre]}
		if sv.Contenedor == "" {
			sv.Contenedor = o.Proyecto + "-" + s.nombre + "-1"
		}
		for _, p := range s.puertos {
			if p.host == 0 {
				d.efimero++
				p.host = d.efimero
			}
			sv.Puertos = append(sv.Puertos, docker.PuertoPublicado{Host: p.host, Interno: p.interno, Protocolo: p.proto})
		}
		nuevo[s.nombre] = sv
	}
	d.proyectos[o.Proyecto] = nuevo
	if o.Salida != nil {
		fmt.Fprintf(o.Salida, "Container %s Started\n", o.Proyecto)
	}
	return nil
}

func (d *Docker) fallar(o docker.Orden, texto string) error {
	if o.Salida != nil {
		fmt.Fprintln(o.Salida, texto)
	}
	return errors.New("docker compose up terminó con código 1")
}

func (d *Docker) Down(_ context.Context, o docker.Orden, volumenes bool) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.registrar(Llamada{Verbo: "down", Proyecto: o.Proyecto, Archivos: o.Archivos, Volumenes: volumenes})
	delete(d.proyectos, o.Proyecto)
	return nil
}

func (d *Docker) PS(_ context.Context, o docker.Orden) ([]docker.ServicioEstado, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.registrar(Llamada{Verbo: "ps", Proyecto: o.Proyecto})
	if d.ErrPS != nil {
		return nil, d.ErrPS
	}
	var nombres []string
	for n := range d.proyectos[o.Proyecto] {
		nombres = append(nombres, n)
	}
	sort.Strings(nombres)
	var out []docker.ServicioEstado
	for _, n := range nombres {
		s := d.proyectos[o.Proyecto][n]
		out = append(out, docker.ServicioEstado{Servicio: s.Nombre, Contenedor: s.Contenedor, Estado: s.Estado, Salud: s.Salud, Salida: s.Salida, Puertos: append([]docker.PuertoPublicado(nil), s.Puertos...)})
	}
	return out, nil
}

func (d *Docker) Exec(_ context.Context, o docker.Orden, servicio string, cmd []string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.registrar(Llamada{Verbo: "exec", Proyecto: o.Proyecto, Servicios: append([]string{servicio}, cmd...), Env: o.Env})
	if err := d.ErrExec[servicio]; err != nil {
		return err
	}
	if d.proyectos[o.Proyecto][servicio] == nil {
		return errors.New("service is not running")
	}
	return nil
}

func (d *Docker) Logs(_ context.Context, o docker.Orden, _ time.Time, _ int) (string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.registrar(Llamada{Verbo: "logs", Proyecto: o.Proyecto})
	return d.TextoLogs[o.Proyecto], nil
}

func contiene(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

// combinar lee los archivos y los fusiona como Compose en lo que amnesia toca.
func combinar(archivos []string) ([]*servicioEf, error) {
	var orden []string
	por := map[string]*servicioEf{}
	for _, a := range archivos {
		b, err := os.ReadFile(a)
		if err != nil {
			return nil, fmt.Errorf("no se pudo leer %s", a)
		}
		var raiz yaml.Node
		if err := yaml.Unmarshal(b, &raiz); err != nil {
			return nil, fmt.Errorf("%s: YAML inválido", a)
		}
		if raiz.Kind != yaml.DocumentNode || len(raiz.Content) == 0 {
			continue
		}
		svs := clave(raiz.Content[0], "services")
		if svs == nil {
			continue
		}
		for i := 0; i+1 < len(svs.Content); i += 2 {
			nombre, def := svs.Content[i].Value, svs.Content[i+1]
			s := por[nombre]
			if s == nil {
				s = &servicioEf{nombre: nombre, etiquetas: map[string]string{}}
				por[nombre] = s
				orden = append(orden, nombre)
			}
			if p := clave(def, "ports"); p != nil {
				if p.Tag == "!override" {
					s.puertos = nil
				}
				for _, e := range p.Content {
					pt, err := puertoDe(e)
					if err != nil {
						return nil, err
					}
					s.puertos = append(s.puertos, pt)
				}
			}
			if cn := clave(def, "container_name"); cn != nil {
				if cn.Tag == "!reset" {
					s.contenedor = ""
				} else {
					s.contenedor = cn.Value
				}
			}
			if l := clave(def, "labels"); l != nil {
				switch l.Kind {
				case yaml.MappingNode:
					for i := 0; i+1 < len(l.Content); i += 2 {
						s.etiquetas[l.Content[i].Value] = l.Content[i+1].Value
					}
				case yaml.SequenceNode:
					for _, e := range l.Content {
						k, v, _ := strings.Cut(e.Value, "=")
						s.etiquetas[k] = v
					}
				}
			}
		}
	}
	out := make([]*servicioEf, 0, len(orden))
	for _, n := range orden {
		out = append(out, por[n])
	}
	return out, nil
}

func clave(m *yaml.Node, k string) *yaml.Node {
	if m == nil || m.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == k {
			return m.Content[i+1]
		}
	}
	return nil
}

var varDefecto = regexp.MustCompile(`\$\{[A-Za-z_][A-Za-z0-9_]*:?-([^}]*)\}`)

// puertoDe interpreta una entrada de ports (forma corta o larga).
func puertoDe(n *yaml.Node) (puerto, error) {
	if n.Kind == yaml.MappingNode {
		var p puerto
		p.proto = "tcp"
		if v := clave(n, "target"); v != nil {
			p.interno, _ = strconv.Atoi(v.Value)
		}
		if v := clave(n, "published"); v != nil {
			p.host, _ = strconv.Atoi(v.Value)
		}
		if v := clave(n, "protocol"); v != nil && v.Value != "" {
			p.proto = v.Value
		}
		if p.interno == 0 {
			return p, errors.New("ports: falta target")
		}
		return p, nil
	}
	s := varDefecto.ReplaceAllString(n.Value, "$1")
	p := puerto{proto: "tcp"}
	if base, proto, ok := strings.Cut(s, "/"); ok {
		s, p.proto = base, proto
	}
	partes := strings.Split(s, ":")
	// De un rango («9100-9102») el falso solo conoce el primer puerto.
	num := func(t string) (int, error) {
		t, _, _ = strings.Cut(t, "-")
		return strconv.Atoi(t)
	}
	var err error
	switch len(partes) {
	case 1:
		p.interno, err = num(partes[0])
	case 2:
		p.host, _ = num(partes[0])
		p.interno, err = num(partes[1])
	case 3:
		p.host, _ = num(partes[1])
		p.interno, err = num(partes[2])
	default:
		err = errors.New("formato")
	}
	if err != nil || p.interno == 0 {
		return p, fmt.Errorf("ports: entrada no válida")
	}
	return p, nil
}
