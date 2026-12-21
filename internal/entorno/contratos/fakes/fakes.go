// Package fakes trae dobles en memoria de los contratos de entorno, para probar
// el núcleo sin procesos, Docker ni red. Son seguros para uso concurrente y
// registran cada llamada.
package fakes

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"

	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/entorno/contratos"
)

var (
	_ contratos.Descubrir = (*Descubrir)(nil)
	_ contratos.Ejecutar  = (*Ejecutar)(nil)
	_ contratos.Puertos   = (*Puertos)(nil)
	_ contratos.Errores   = (*Errores)(nil)
	_ contratos.Secretos  = (*Secretos)(nil)
)

// Descubrir devuelve los miembros que se le den, o el error.
type Descubrir struct {
	mu        sync.Mutex
	Resultado []domain.Miembro
	Err       error
	Busquedas []contratos.Busqueda // las recibidas, en orden
}

func (d *Descubrir) Miembros(_ context.Context, b contratos.Busqueda) ([]domain.Miembro, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.Busquedas = append(d.Busquedas, b)
	if d.Err != nil {
		return nil, d.Err
	}
	return slices.Clone(d.Resultado), nil
}

// Ejecutar simula unidades que arrancan, viven hasta que se paran y guardan un log.
type Ejecutar struct {
	mu          sync.Mutex
	unidades    map[string]*unidad
	n           int
	ErrArrancar error // si no es nil, Arrancar falla con él
}

type unidad struct {
	spec contratos.Spec
	vivo bool
	log  strings.Builder
}

func (e *Ejecutar) Arrancar(_ context.Context, s contratos.Spec) (contratos.Unidad, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.ErrArrancar != nil {
		return contratos.Unidad{}, e.ErrArrancar
	}
	if e.unidades == nil {
		e.unidades = map[string]*unidad{}
	}
	e.n++
	id := fmt.Sprintf("u%d", e.n)
	e.unidades[id] = &unidad{spec: s, vivo: true}
	return contratos.Unidad{ID: id, PIDs: []int{1000 + e.n}, Log: s.Log}, nil
}

// Specs devuelve las Spec que se arrancaron, en orden.
func (e *Ejecutar) Specs() []contratos.Spec {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]contratos.Spec, 0, e.n)
	for i := 1; i <= e.n; i++ {
		out = append(out, e.unidades[fmt.Sprintf("u%d", i)].spec)
	}
	return out
}

func (e *Ejecutar) Parar(_ context.Context, id string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	u, ok := e.unidades[id]
	if !ok {
		return contratos.ErrNoEncontrado
	}
	u.vivo = false
	return nil
}

func (e *Ejecutar) Estado(_ context.Context, id string) (contratos.Estado, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	u, ok := e.unidades[id]
	if !ok {
		return contratos.Estado{}, contratos.ErrNoEncontrado
	}
	return contratos.Estado{Vivo: u.vivo}, nil
}

// EscribirLog añade texto al log de la unidad.
func (e *Ejecutar) EscribirLog(id, texto string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if u, ok := e.unidades[id]; ok {
		u.log.WriteString(texto)
	}
}

func (e *Ejecutar) Logs(_ context.Context, id string, desde int64) (io.ReadCloser, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	u, ok := e.unidades[id]
	if !ok {
		return nil, contratos.ErrNoEncontrado
	}
	s := u.log.String()
	if desde < 0 || desde > int64(len(s)) {
		desde = int64(len(s))
	}
	return io.NopCloser(strings.NewReader(s[desde:])), nil
}

func (e *Ejecutar) PararDueño(_ context.Context, dueño string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, u := range e.unidades {
		if u.spec.Dueño == dueño {
			u.vivo = false
		}
	}
	return nil
}

// Puertos reparte puertos consecutivos desde Base (por defecto 20000) sin repetir nunca.
type Puertos struct {
	mu         sync.Mutex
	Base       int
	siguiente  int
	porDueño   map[string][]int
	Publicados map[string]int // host → puerto
}

func (p *Puertos) Reservar(_ context.Context, dueño string, n, preferido int) ([]int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.porDueño == nil {
		p.porDueño = map[string][]int{}
	}
	if p.siguiente == 0 {
		p.siguiente = p.Base
		if p.siguiente == 0 {
			p.siguiente = 20000
		}
	}
	usado := func(x int) bool {
		for _, ps := range p.porDueño {
			if slices.Contains(ps, x) {
				return true
			}
		}
		return false
	}
	var out []int
	if preferido > 0 && !usado(preferido) {
		out = append(out, preferido)
	}
	for len(out) < n {
		if !usado(p.siguiente) && !slices.Contains(out, p.siguiente) {
			out = append(out, p.siguiente)
		}
		p.siguiente++
	}
	p.porDueño[dueño] = append(p.porDueño[dueño], out...)
	return out, nil
}

// Reservados devuelve los puertos que el dueño tiene reservados ahora.
func (p *Puertos) Reservados(dueño string) []int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.porDueño[dueño])
}

func (p *Puertos) Liberar(_ context.Context, dueño string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.porDueño, dueño)
	return nil
}

func (p *Puertos) Publicar(_ context.Context, host string, puerto int) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.Publicados == nil {
		p.Publicados = map[string]int{}
	}
	p.Publicados[host] = puerto
	return nil
}

// Errores guarda proyectos en memoria y resume lo que se le cargue en Pendientes.
type Errores struct {
	mu         sync.Mutex
	proyectos  map[string]contratos.ProyectoErrores
	Pendientes map[string]contratos.ResumenErrores // por id de proyecto
}

func (e *Errores) Proyecto(_ context.Context, en domain.Entorno) (contratos.ProyectoErrores, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.proyectos == nil {
		e.proyectos = map[string]contratos.ProyectoErrores{}
	}
	if p, ok := e.proyectos[en.Slug]; ok {
		return p, nil
	}
	p := contratos.ProyectoErrores{ID: en.Slug, DSN: "http://clave@127.0.0.1:0/" + en.Slug, Panel: "http://127.0.0.1:0/p/" + en.Slug}
	e.proyectos[en.Slug] = p
	return p, nil
}

func (e *Errores) Resumen(_ context.Context, id string) (contratos.ResumenErrores, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if _, ok := e.proyectos[id]; !ok {
		return contratos.ResumenErrores{}, contratos.ErrNoEncontrado
	}
	return e.Pendientes[id], nil
}

func (e *Errores) Borrar(_ context.Context, id string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if _, ok := e.proyectos[id]; !ok {
		return contratos.ErrNoEncontrado
	}
	delete(e.proyectos, id)
	return nil
}

// Secretos sirve las variables de Vars; si NoCompartir, Compartir responde ErrNoSoportado.
type Secretos struct {
	mu          sync.Mutex
	Vars        map[string]string
	NoCompartir bool
	enlaces     map[string]map[string]string
}

func (s *Secretos) Cargar(context.Context, contratos.Workspace) (map[string]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return maps(s.Vars), nil
}

func (s *Secretos) Compartir(_ context.Context, vars map[string]string, _ contratos.OpcionesCompartir) (contratos.Link, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.NoCompartir {
		return contratos.Link{}, contratos.ErrNoSoportado
	}
	if s.enlaces == nil {
		s.enlaces = map[string]map[string]string{}
	}
	url := fmt.Sprintf("https://fake.invalid/s/%d", len(s.enlaces)+1)
	s.enlaces[url] = maps(vars)
	return contratos.Link{URL: url}, nil
}

func (s *Secretos) Traer(_ context.Context, link string) (map[string]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.enlaces[link]
	if !ok {
		return nil, contratos.ErrNoEncontrado
	}
	return maps(v), nil
}

func maps(m map[string]string) map[string]string {
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}
