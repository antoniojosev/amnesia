package falso

import (
	"context"
	"fmt"
	"sort"
	"sync"

	"github.com/antoniojosev/amnesia/internal/adapters/docker"
)

var _ docker.Correo = (*Correos)(nil)

// CredencialCorreo es la credencial con la que el doble «protege» la bandeja de
// los contenedores que levanta (un Mailpit de prueba puede exigirla).
const CredencialCorreo = "amnesia:falso"

// Correos es un doble de Docker para el atrapa-correos: guarda en memoria los
// contenedores que se levantan y se comporta como un host donde los nombres son
// únicos. No ejecuta nada. Es seguro para uso concurrente y registra cada
// llamada.
type Correos struct {
	mu sync.Mutex
	// Motivo, si no está vacío, hace que DockerDisponible falle con ese motivo.
	Motivo string
	// ErrLevantar, si no es nil, hace fallar el próximo LevantarCorreo (una vez).
	ErrLevantar error
	// ErrQuitar, si no es nil, hace fallar QuitarCorreo.
	ErrQuitar error
	// SMTP y HTTP son los puertos del host que reciben los contenedores nuevos
	// (0 = sintéticos, distintos por contenedor). Con HTTP apuntando a un
	// servidor de prueba, la «bandeja» del contenedor es ese servidor.
	SMTP, HTTP int

	contenedores map[string]*contenedorCorreo
	siguiente    int
	llamadas     []string
	ordenes      []docker.OrdenCorreo
}

type contenedorCorreo struct {
	orden  docker.OrdenCorreo
	sc     docker.SidecarCorreo
	marcha bool
}

// NuevoCorreos crea un host sin contenedores.
func NuevoCorreos() *Correos {
	return &Correos{contenedores: map[string]*contenedorCorreo{}, siguiente: 42000}
}

func (c *Correos) registrar(verbo, nombre string) {
	c.llamadas = append(c.llamadas, verbo+" "+nombre)
}

// Llamadas devuelve las invocaciones registradas («verbo nombre»), en orden.
func (c *Correos) Llamadas() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.llamadas...)
}

// Ordenes devuelve las órdenes con las que se levantó un contenedor, en orden.
func (c *Correos) Ordenes() []docker.OrdenCorreo {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]docker.OrdenCorreo(nil), c.ordenes...)
}

// Nombres devuelve los contenedores que hay (en marcha o no), ordenados.
func (c *Correos) Nombres() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []string
	for n := range c.contenedores {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// Sidecar devuelve el contenedor con ese nombre, si existe.
func (c *Correos) Sidecar(nombre string) (docker.SidecarCorreo, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	k, ok := c.contenedores[nombre]
	if !ok {
		return docker.SidecarCorreo{}, false
	}
	return k.sc, true
}

// Detener deja el contenedor parado, sin quitarlo.
func (c *Correos) Detener(nombre string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if k, ok := c.contenedores[nombre]; ok {
		k.marcha = false
	}
}

// Agregar pone un contenedor ya existente (un daemon anterior lo dejó), en marcha.
func (c *Correos) Agregar(o docker.OrdenCorreo) docker.SidecarCorreo {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.crearLocked(o)
}

func (c *Correos) crearLocked(o docker.OrdenCorreo) docker.SidecarCorreo {
	sc := docker.SidecarCorreo{Nombre: o.Nombre, SMTP: c.SMTP, HTTP: c.HTTP, Credencial: CredencialCorreo}
	if sc.SMTP == 0 {
		c.siguiente++
		sc.SMTP = c.siguiente
	}
	if sc.HTTP == 0 {
		c.siguiente++
		sc.HTTP = c.siguiente
	}
	if c.contenedores == nil {
		c.contenedores = map[string]*contenedorCorreo{}
	}
	c.contenedores[o.Nombre] = &contenedorCorreo{orden: o, sc: sc, marcha: true}
	return sc
}

// DockerDisponible ver docker.Correo.
func (c *Correos) DockerDisponible(context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.registrar("disponible", "")
	if c.Motivo != "" {
		return &docker.SinDocker{Motivo: c.Motivo}
	}
	return nil
}

// LevantarCorreo ver docker.Correo.
func (c *Correos) LevantarCorreo(_ context.Context, o docker.OrdenCorreo) (docker.SidecarCorreo, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.registrar("levantar", o.Nombre)
	if c.ErrLevantar != nil {
		err := c.ErrLevantar
		c.ErrLevantar = nil
		return docker.SidecarCorreo{}, err
	}
	if k, ok := c.contenedores[o.Nombre]; ok && k.marcha {
		return k.sc, nil
	}
	c.ordenes = append(c.ordenes, o)
	return c.crearLocked(o), nil
}

// BuscarCorreo ver docker.Correo.
func (c *Correos) BuscarCorreo(_ context.Context, nombre string) (docker.SidecarCorreo, bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.registrar("buscar", nombre)
	if k, ok := c.contenedores[nombre]; ok && k.marcha {
		return k.sc, true, nil
	}
	return docker.SidecarCorreo{}, false, nil
}

// QuitarCorreo ver docker.Correo.
func (c *Correos) QuitarCorreo(_ context.Context, nombre string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.registrar("quitar", nombre)
	if c.ErrQuitar != nil {
		return c.ErrQuitar
	}
	delete(c.contenedores, nombre)
	return nil
}

// ListarCorreos ver docker.Correo.
func (c *Correos) ListarCorreos(context.Context) ([]docker.RefCorreo, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.registrar("listar", "")
	var out []docker.RefCorreo
	for n, k := range c.contenedores {
		out = append(out, docker.RefCorreo{Nombre: n, Entorno: k.orden.Entorno, Workspace: k.orden.Workspace})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Nombre < out[j].Nombre })
	return out, nil
}

// String ayuda a leer un fallo de prueba.
func (c *Correos) String() string { return fmt.Sprintf("falso.Correos%v", c.Nombres()) }
