package app

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/antoniojosev/amnesia/internal/agente"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/memoria"
	"github.com/antoniojosev/amnesia/internal/sensor"
)

// Las subtareas son tarjetas hijas (domain.Tarjeta.Padre). Cada una tiene su
// propio worktree, que parte de la rama de la madre (ver Trabajar), así que dos
// agentes nunca comparten carpeta. Lo que la madre ve de ellas (estado, sensor,
// archivos que tocan) es informativo: integrar una hija en la madre lo hace una
// persona.

// ErrSubtareaAjena indica que una subtarea se pidió bajo una tarjeta que el
// agente que la pide no puede tocar.
var ErrSubtareaAjena = errors.New("solo puedes crear subtareas de tu propia tarjeta o de sus subtareas")

// NuevaSubtarea son los datos de CrearSubtarea. Spec es el texto pegado (Qué y
// Hecho cuando), igual que al crear una tarjeta; puede ir vacío.
type NuevaSubtarea struct {
	Padre  string
	Titulo string
	Spec   string
}

// CrearSubtarea crea una tarjeta hija de n.Padre en el mismo tablero: nace en la
// columna inicial, es de trabajo y no tiene responsable. La madre anota la
// creación en su bitácora (la anotación es secundaria: si falla, la subtarea ya
// existe y se devuelve igual).
func (s *Servicio) CrearSubtarea(ctx context.Context, tablero string, autor domain.Autor, n NuevaSubtarea) (domain.Tarjeta, error) {
	n.Padre = strings.TrimSpace(n.Padre)
	if n.Padre == "" {
		return domain.Tarjeta{}, errors.New("una subtarea necesita su tarjeta madre")
	}
	if strings.TrimSpace(n.Titulo) == "" {
		return domain.Tarjeta{}, errors.New("una subtarea necesita título")
	}
	hija, err := s.CrearTarjeta(ctx, tablero, autor, NuevaTarjeta{
		Titulo: n.Titulo, Tipo: domain.TipoTrabajo, Spec: n.Spec, Padre: n.Padre,
		Origen: domain.Origen{Tipo: "manual"},
	})
	if err != nil {
		return domain.Tarjeta{}, err
	}
	_ = s.Nota(ctx, tablero, n.Padre, autor, fmt.Sprintf("subtarea %s creada: %s", hija.ID, hija.Titulo))
	return hija, nil
}

// FijarPadre cambia la madre de una tarjeta (vacío = la deja de ser hija). Rechaza
// una madre que no existe en el tablero y los ciclos.
func (s *Servicio) FijarPadre(ctx context.Context, tablero, id string, autor domain.Autor, padre string) error {
	_, err := s.publicar(ctx, tablero, domain.EvTarjetaPadre, id, autor, domain.PayloadPadre{Padre: strings.TrimSpace(padre)})
	return err
}

// FijarGrupo mete la tarjeta en un grupo (un cambio entre workspaces); con id
// vacío la saca.
func (s *Servicio) FijarGrupo(ctx context.Context, tablero, id string, autor domain.Autor, g domain.Grupo) error {
	_, err := s.publicar(ctx, tablero, domain.EvTarjetaGrupo, id, autor, domain.PayloadGrupo{ID: g.ID, Titulo: g.Titulo})
	return err
}

// Hijas son las subtareas directas de una tarjeta, en el orden de las tarjetas.
func (s *Servicio) Hijas(tablero, padre string) ([]domain.Tarjeta, error) {
	ts, err := s.hub.Tarjetas(tablero)
	if err != nil {
		return nil, err
	}
	return hijasDe(ts, padre), nil
}

func hijasDe(ts []domain.Tarjeta, padre string) []domain.Tarjeta {
	var out []domain.Tarjeta
	for _, t := range ts {
		if t.Padre == padre && padre != "" {
			out = append(out, t)
		}
	}
	return out
}

// EsDescendiente dice si id es hija, nieta… de ancestra (no cuenta ser ella misma).
func (s *Servicio) EsDescendiente(tablero, id, ancestra string) bool {
	visto := map[string]bool{}
	for actual := id; actual != "" && !visto[actual]; {
		visto[actual] = true
		t, err := s.hub.Tarjeta(tablero, actual)
		if err != nil {
			return false
		}
		if t.Padre == ancestra && ancestra != "" {
			return true
		}
		actual = t.Padre
	}
	return false
}

// Hija es lo que la madre muestra de cada subtarea.
type Hija struct {
	ID          string `json:"id"`
	Titulo      string `json:"titulo"`
	Estado      string `json:"estado"` // columna
	Responsable string `json:"responsable,omitempty"`
	Bloqueada   bool   `json:"bloqueada"`
	Rama        string `json:"rama,omitempty"`
	Hecha       bool   `json:"hecha"` // está en la columna de rol hecho
	// Agente es lo que hace su agente (trabajando, te-necesita, idle…); vacío si
	// no tiene sesión en este host.
	Agente string `json:"agente,omitempty"`
	// Sensor es lo que el sensor sabe de su terminal; nil si no hay terminal viva
	// en este host (o este daemon no tiene el sensor).
	Sensor *sensor.EstadoTerminal `json:"sensor,omitempty"`
	// Archivos son los que su agente fue a escribir (hooks PreToolUse de Claude y
	// plugin de OpenCode), relativos a su worktree; solo los de este daemon desde
	// que arrancó.
	Archivos []string `json:"archivos"`
	// Comparte marca los archivos que otra hija de la misma madre también toca.
	Comparte []Choque `json:"comparte,omitempty"`
}

// Choque es un archivo que tocan varias hijas de una madre. Solo informa: la
// integración la decide una persona.
type Choque struct {
	Archivo string   `json:"archivo"`
	Con     []string `json:"con"` // las otras hijas que lo tocan
}

// VivoDe es lo que el daemon sabe en vivo de una tarjeta: no está en el hub.
type VivoDe func(tablero, tarjeta string) (ag agente.Estado, sen *sensor.EstadoTerminal, archivos []string)

// ArmarHijas arma la vista de las hijas de una madre a partir de las tarjetas del
// tablero y de lo que hay en vivo (vivo puede ser nil).
func ArmarHijas(tab domain.Tablero, ts []domain.Tarjeta, padre string, vivo VivoDe) []Hija {
	hs := hijasDe(ts, padre)
	out := make([]Hija, 0, len(hs))
	for _, t := range hs {
		h := Hija{ID: t.ID, Titulo: t.Titulo, Estado: t.Estado, Responsable: t.Responsable, Bloqueada: t.Bloqueada, Archivos: []string{}}
		if c, ok := tab.Columna(t.Estado); ok && c.Rol == domain.RolHecho {
			h.Hecha = true
		}
		if n := len(t.Repos); n > 0 {
			h.Rama = t.Repos[n-1].Rama
		}
		if vivo != nil {
			ag, sen, archivos := vivo(t.Tablero, t.ID)
			h.Agente, h.Sensor = string(ag), sen
			if len(archivos) > 0 {
				h.Archivos = archivos
			}
		}
		out = append(out, h)
	}
	marcarChoques(out)
	return out
}

// marcarChoques anota en cada hija los archivos que otra hermana también toca.
func marcarChoques(hs []Hija) {
	quien := map[string][]string{} // archivo → hijas que lo tocan
	for _, h := range hs {
		for _, a := range h.Archivos {
			quien[a] = append(quien[a], h.ID)
		}
	}
	for i := range hs {
		var ch []Choque
		for _, a := range hs[i].Archivos {
			if otras := sinEsa(quien[a], hs[i].ID); len(otras) > 0 {
				ch = append(ch, Choque{Archivo: a, Con: otras})
			}
		}
		sort.Slice(ch, func(x, y int) bool { return ch[x].Archivo < ch[y].Archivo })
		hs[i].Comparte = ch
	}
}

func sinEsa(ids []string, esa string) []string {
	var out []string
	for _, id := range ids {
		if id != esa {
			out = append(out, id)
		}
	}
	return out
}

// HijasDe da la vista de las hijas de una tarjeta con lo que este daemon sabe en
// vivo de ellas.
func (t *Trabajo) HijasDe(tablero, padre string) ([]Hija, error) {
	tab, err := t.Svc.Tablero(tablero)
	if err != nil {
		return nil, err
	}
	ts, err := t.Svc.Tarjetas(tablero)
	if err != nil {
		return nil, err
	}
	return ArmarHijas(tab, ts, padre, t.vivoDe), nil
}

// vivoDe junta el estado del agente, el sensor de su terminal y los archivos que
// ha ido a tocar una tarjeta.
func (t *Trabajo) vivoDe(tablero, tarjeta string) (agente.Estado, *sensor.EstadoTerminal, []string) {
	var ag agente.Estado
	if t.Sesiones != nil {
		if s, ok := t.Sesiones.PorTarjeta(tablero, tarjeta); ok {
			ag = s.Estado
		}
	}
	var sen *sensor.EstadoTerminal
	if t.Terminales != nil {
		if term, err := t.Terminales.Obtener(IDTerminal(tablero, tarjeta)); err == nil && term.Info().Viva {
			e := term.Estado()
			sen = &e
		}
	}
	return ag, sen, t.tocados.de(tablero, tarjeta)
}

// AnotarArchivoTocado recuerda que el agente de una tarjeta va a escribir ruta (la
// absoluta o la relativa a su worktree): alimenta «quién toca qué» de la madre.
// Lo llaman el hook PreToolUse de Claude y el plugin de OpenCode.
func (t *Trabajo) AnotarArchivoTocado(tablero, tarjeta, worktree, ruta string) {
	if tablero == "" || tarjeta == "" {
		return
	}
	t.tocados.anotar(tablero, tarjeta, memoria.ArchivoRelativo(worktree, ruta))
}

// maxArchivosTocados acota lo que se recuerda por tarjeta.
const maxArchivosTocados = 200

// archivosTocados lleva, por tarjeta, los archivos que su agente fue a escribir.
// Es solo en memoria: «quién toca qué» es informativo y se rehace trabajando.
type archivosTocados struct {
	mu  sync.Mutex
	por map[string]map[string]struct{} // tablero\x00tarjeta → archivos
}

func (a *archivosTocados) anotar(tablero, tarjeta, ruta string) {
	ruta = strings.TrimSpace(ruta)
	if ruta == "" {
		return
	}
	k := tablero + "\x00" + tarjeta
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.por == nil {
		a.por = map[string]map[string]struct{}{}
	}
	m := a.por[k]
	if m == nil {
		m = map[string]struct{}{}
		a.por[k] = m
	}
	if _, ya := m[ruta]; !ya && len(m) >= maxArchivosTocados {
		return
	}
	m[ruta] = struct{}{}
}

func (a *archivosTocados) de(tablero, tarjeta string) []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	m := a.por[tablero+"\x00"+tarjeta]
	out := make([]string, 0, len(m))
	for r := range m {
		out = append(out, r)
	}
	sort.Strings(out)
	return out
}

// PeticionArchivoTocado es lo que manda el plugin de OpenCode antes de que su
// agente escriba un archivo (POST /hooks/terminal/archivo).
type PeticionArchivoTocado struct {
	Terminal string `json:"terminal"`
	Cwd      string `json:"cwd"`
	Agente   string `json:"agente,omitempty"`
	Ruta     string `json:"ruta"`
}

// maxRutaTocada acota la ruta que se acepta de fuera.
const maxRutaTocada = 4096

// ArchivoTocadoEnTerminal anota el archivo que un agente abierto en una terminal
// de amnesia (OpenCode, que no avisa por hooks) va a escribir, en la tarjeta cuyo
// worktree contiene su carpeta. Solo cuenta una terminal viva de este daemon;
// devuelve si lo anotó.
func (t *Trabajo) ArchivoTocadoEnTerminal(p PeticionArchivoTocado) bool {
	if p.Terminal == "" || p.Cwd == "" || p.Ruta == "" || len(p.Ruta) > maxRutaTocada || t.Terminales == nil {
		return false
	}
	if term, err := t.Terminales.Obtener(p.Terminal); err != nil || !term.Info().Viva {
		return false
	}
	u, ok := t.ubicar(filepath.Clean(p.Cwd))
	if !ok || u.Tarjeta == nil {
		return false
	}
	wt := strings.TrimPrefix(u.Repo.Worktree, u.WS.Host+":")
	// Una ruta relativa (apply_patch) es de la carpeta de OpenCode, que puede ser
	// una subcarpeta del worktree.
	if !filepath.IsAbs(p.Ruta) {
		p.Ruta = filepath.Join(p.Cwd, p.Ruta)
	}
	t.AnotarArchivoTocado(u.WS.Tablero.ID, u.Tarjeta.ID, wt, p.Ruta)
	return true
}
