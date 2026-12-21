// Package descubrir observa lo que una tarjeta tiene corriendo, lo haya
// lanzado amnesia o la persona en su terminal: procesos descendientes de sus
// terminales, procesos con cwd en su worktree, lo que escucha en su puerto
// reservado, procesos marcados con AMNESIA_ENV y contenedores con la
// etiqueta amnesia.tarjeta.
//
// Es la implementación propia del contrato contratos.Descubrir. Lee la tabla de
// procesos con gopsutil (Linux, macOS y otros); los sockets en escucha salen de
// gopsutil, o de lsof en macOS, donde gopsutil sin cgo no los da; los
// contenedores, del socket de Docker. Lo que el sistema no ofrece no es un
// error: no aparece, y Observar lo declara en Avisos.
//
// Absorbe al antiguo paquete internal/interfaces: un miembro cuyo puerto
// responde HTML es lo que el navegador de la tarjeta puede mostrar.
package descubrir

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/antoniojosev/amnesia/internal/adapters/docker"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/entorno/contratos"
)

// Contenedores es lo que descubrir necesita de Docker; *docker.Cliente lo cumple.
type Contenedores interface {
	Contenedores(ctx context.Context, etiquetas ...string) ([]docker.Contenedor, error)
}

// Propio es la implementación propia de contratos.Descubrir.
type Propio struct {
	// Docker lista contenedores. Nil: se busca el socket de Docker en cada
	// consulta que trae Etiqueta (es solo un stat si no hay ninguno).
	Docker Contenedores

	so fuente // nil = el sistema real

	// marcas guarda lo leído del entorno de cada proceso, por pid y arranque: el
	// entorno con el que arrancó un proceso no cambia mientras viva, y leerlo de
	// todos los procesos del sistema en cada Observar es lo caro de esta
	// búsqueda. Solo conserva los procesos vistos en la última pasada.
	mu     sync.Mutex
	marcas map[vidaProceso]marcasProceso
}

// vidaProceso identifica a un proceso concreto: un pid reutilizado tiene otro arranque.
type vidaProceso struct {
	pid    int
	inicio int64
}

// marcasProceso es lo que se sabe del entorno de un proceso: sus marcas de
// pertenencia, o que no se pudo leer.
type marcasProceso struct {
	entorno, workspace string
	legible            bool
}

var (
	_ contratos.Descubrir  = (*Propio)(nil)
	_ contratos.Observador = (*Propio)(nil)
)

const esperaPorDefecto = 800 * time.Millisecond

// Miembros implementa contratos.Descubrir.
func (p *Propio) Miembros(ctx context.Context, b contratos.Busqueda) ([]domain.Miembro, error) {
	o, err := p.Observar(ctx, b)
	return o.Miembros, err
}

// Observar es Miembros más la lista de lo que no se pudo observar en este host.
func (p *Propio) Observar(ctx context.Context, b contratos.Busqueda) (contratos.Observacion, error) {
	so := p.so
	if so == nil {
		so = soReal{}
	}
	var avisos []string
	escuchas, err := so.Escuchas(ctx)
	if err != nil {
		avisos = append(avisos, "No se pudieron leer los puertos en escucha: "+err.Error())
	}
	miembros := p.procesos(ctx, so, b, escuchas, &avisos)
	if b.Etiqueta != "" {
		cs, aviso := p.contenedores(ctx, b.Etiqueta)
		if aviso != "" {
			avisos = append(avisos, aviso)
		}
		miembros = append(miembros, cs...)
	}
	sondearPaginas(ctx, miembros, escuchas, b.Espera)
	domain.OrdenarMiembros(miembros)
	return contratos.Observacion{Miembros: miembros, Avisos: avisos}, ctx.Err()
}

// procesos arma los miembros de tipo proceso.
func (p *Propio) procesos(ctx context.Context, so fuente, b contratos.Busqueda, escuchas []escucha, avisos *[]string) []domain.Miembro {
	porPID := map[int][]escucha{}
	for _, e := range escuchas {
		porPID[e.pid] = append(porPID[e.pid], e)
	}

	procs, err := so.Procesos(ctx, len(b.Worktrees) > 0, b.Entorno != "")
	if err != nil {
		*avisos = append(*avisos, "No se pudo leer la tabla de procesos: "+err.Error())
	}
	excluir := map[int]bool{}
	for _, x := range b.Excluir {
		excluir[x] = true
	}
	raices := map[int]bool{}
	for _, r := range b.Raices {
		raices[r] = true
	}
	desc := descendientes(procs, b.Raices)

	miembros := map[int]*domain.Miembro{}
	legibles, ilegibles := 0, 0
	var vistas map[vidaProceso]marcasProceso
	if b.Entorno != "" {
		vistas = make(map[vidaProceso]marcasProceso)
	}
	for _, pr := range procs {
		if excluir[pr.pid] {
			continue
		}
		origen := ""
		switch {
		case raices[pr.pid]:
			// El shell de la terminal no es parte del entorno por existir: solo si escucha.
			if len(porPID[pr.pid]) > 0 {
				origen = domain.OrigenTerminal
			}
		case desc[pr.pid]:
			origen = domain.OrigenTerminal
		case b.Entorno != "" && p.etiquetado(ctx, so, pr, b, vistas, &legibles, &ilegibles):
			origen = domain.OrigenEtiqueta
		case dentroDe(pr.cwd, b.Worktrees):
			origen = domain.OrigenWorktree
		}
		if origen == "" && slices.ContainsFunc(porPID[pr.pid], func(e escucha) bool { return reservado(b.Puertos, e.puerto) }) {
			origen = domain.OrigenPuerto
		}
		if origen == "" {
			continue
		}
		m := &domain.Miembro{Tipo: domain.MiembroProceso, PID: pr.pid, Cwd: pr.cwd, Origen: origen}
		miembros[pr.pid] = m
	}

	if b.Entorno != "" {
		p.mu.Lock()
		p.marcas = vistas
		p.mu.Unlock()
	}
	if b.Entorno != "" && legibles == 0 && ilegibles > 0 {
		*avisos = append(*avisos, "Este sistema no deja leer el entorno de los procesos: lo que una receta deje vivo solo se reconoce por su carpeta.")
	}

	// Un puerto reservado en escucha cuenta aunque su proceso no sea legible (otro usuario, contenedor).
	var huerfanos []*domain.Miembro
	for _, e := range porPID[0] {
		if reservado(b.Puertos, e.puerto) {
			huerfanos = append(huerfanos, &domain.Miembro{Tipo: domain.MiembroProceso, Puertos: []int{e.puerto}, Origen: domain.OrigenPuerto})
		}
	}

	out := make([]domain.Miembro, 0, len(miembros)+len(huerfanos))
	for pid, m := range miembros {
		d := so.Detalle(ctx, pid)
		m.Nombre, m.Comando, m.CPU, m.Memoria = d.nombre, d.comando, d.cpu, d.memoria
		m.Puertos = puertosDe(porPID[pid])
		out = append(out, *m)
	}
	for _, m := range huerfanos {
		out = append(out, *m)
	}
	return out
}

// VariableEntorno es la variable con la que amnesia marca los procesos de un
// entorno: la pone en lo que lanza y la heredan sus hijos, aunque se separen del
// árbol con setsid.
const VariableEntorno = "AMNESIA_ENV"

// variableEntornoAntigua es el nombre en español de VariableEntorno: un proceso
// marcado por un daemon anterior se sigue reconociendo una versión más.
const variableEntornoAntigua = "AMNESIA_ENTORNO"

// VariableWorkspace es la variable con el workspace del entorno. Junto con
// VariableEntorno distingue dos entornos con el mismo slug en workspaces distintos.
const VariableWorkspace = "AMNESIA_WORKSPACE"

// etiquetado dice si el proceso lleva AMNESIA_ENV=<slug> en su entorno (y,
// si la búsqueda trae workspace, AMNESIA_WORKSPACE=<workspace>) y cuenta cuántos
// entornos se pudieron leer y cuántos no. Lo leído se guarda por pid y arranque;
// vistas recoge los procesos de esta pasada para olvidar los que ya no existen.
func (p *Propio) etiquetado(ctx context.Context, so fuente, pr proceso, b contratos.Busqueda, vistas map[vidaProceso]marcasProceso, legibles, ilegibles *int) bool {
	clave := vidaProceso{pr.pid, pr.inicio}
	m, ok := marcasProceso{}, false
	if pr.inicio != 0 { // sin arranque conocido no se puede distinguir un pid reutilizado
		p.mu.Lock()
		m, ok = p.marcas[clave]
		p.mu.Unlock()
	}
	if !ok {
		vs, legible := so.Variables(ctx, pr.pid, VariableEntorno, VariableWorkspace, variableEntornoAntigua)
		m = marcasProceso{legible: legible && len(vs) == 3}
		if m.legible {
			m.entorno, m.workspace = vs[0], vs[1]
			if m.entorno == "" {
				m.entorno = vs[2]
			}
		}
	}
	if pr.inicio != 0 {
		vistas[clave] = m
	}
	if !m.legible {
		*ilegibles++
		return false
	}
	*legibles++
	return m.entorno == b.Entorno && (b.Workspace == "" || m.workspace == b.Workspace)
}

// contenedores arma los miembros de tipo contenedor con la etiqueta de la tarjeta.
func (p *Propio) contenedores(ctx context.Context, etiqueta string) ([]domain.Miembro, string) {
	d := p.Docker
	if d == nil {
		c, err := docker.Nuevo("")
		if err != nil {
			return nil, avisoDocker(err)
		}
		d = c
	}
	cs, err := d.Contenedores(ctx, docker.EtiquetaTarjeta+"="+etiqueta)
	if err != nil {
		return nil, avisoDocker(err)
	}
	var out []domain.Miembro
	for _, c := range cs {
		id := c.ID
		if len(id) > 12 {
			id = id[:12]
		}
		m := domain.Miembro{Tipo: domain.MiembroContenedor, Contenedor: id, Nombre: c.Nombre(), Comando: strings.TrimSpace(c.Image + " " + c.Command), Origen: domain.OrigenEtiqueta}
		for _, pt := range c.Ports {
			if pt.PublicPort > 0 && pt.Type != "udp" && !slices.Contains(m.Puertos, pt.PublicPort) {
				m.Puertos = append(m.Puertos, pt.PublicPort)
			}
		}
		sort.Ints(m.Puertos)
		out = append(out, m)
	}
	return out, ""
}

func avisoDocker(err error) string {
	if errors.Is(err, docker.ErrNoDisponible) {
		return "Docker no está disponible: " + strings.TrimPrefix(err.Error(), docker.ErrNoDisponible.Error()+": ") + ". Los contenedores de la tarjeta no se ven."
	}
	return "No se pudieron listar los contenedores: " + err.Error()
}

// sondearPaginas marca qué puertos de cada miembro responden HTML. Los sondeos
// van en paralelo y cada puerto se sondea una sola vez.
func sondearPaginas(ctx context.Context, ms []domain.Miembro, escuchas []escucha, espera time.Duration) {
	if espera == 0 {
		espera = esperaPorDefecto
	}
	type res struct {
		titulo string
		ok     bool
	}
	puertos := map[int]*res{}
	for _, m := range ms {
		for _, pt := range m.Puertos {
			puertos[pt] = &res{}
		}
	}
	if len(puertos) == 0 {
		return
	}
	// La dirección de escucha decide a qué IP se conecta; si no se conoce, loopback.
	locales := map[int]escucha{}
	for _, e := range escuchas {
		if cur, ok := locales[e.puerto]; !ok || (esV6(cur.local) && !esV6(e.local)) {
			locales[e.puerto] = e
		}
	}
	var wg sync.WaitGroup
	for pt, r := range puertos {
		e, ok := locales[pt]
		if !ok {
			e = escucha{puerto: pt}
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			r.titulo, r.ok = sondear(ctx, e, espera)
		}()
	}
	wg.Wait()
	for i := range ms {
		for _, pt := range ms[i].Puertos {
			if r := puertos[pt]; r.ok {
				ms[i].HTML = true
				ms[i].Paginas = append(ms[i].Paginas, domain.Pagina{Puerto: pt, Titulo: r.titulo})
			}
		}
	}
}

func esV6(local string) bool { return strings.Contains(local, ":") }

func puertosDe(es []escucha) []int {
	var out []int
	for _, e := range es {
		if !slices.Contains(out, e.puerto) {
			out = append(out, e.puerto)
		}
	}
	sort.Ints(out)
	return out
}

func reservado(puertos []int, p int) bool { return p > 0 && slices.Contains(puertos, p) }

// descendientes devuelve las raíces y todo lo que cuelga de ellas.
func descendientes(procs []proceso, raices []int) map[int]bool {
	hijos := map[int][]int{}
	for _, p := range procs {
		hijos[p.ppid] = append(hijos[p.ppid], p.pid)
	}
	vistos := map[int]bool{}
	pila := slices.Clone(raices)
	for len(pila) > 0 {
		p := pila[len(pila)-1]
		pila = pila[:len(pila)-1]
		if p <= 0 || vistos[p] {
			continue
		}
		vistos[p] = true
		pila = append(pila, hijos[p]...)
	}
	return vistos
}

func dentroDe(dir string, carpetas []string) bool {
	if dir == "" {
		return false
	}
	for _, c := range carpetas {
		if c == "" {
			continue
		}
		c = filepath.Clean(c)
		if dir == c || strings.HasPrefix(dir, c+string(filepath.Separator)) {
			return true
		}
	}
	return false
}
