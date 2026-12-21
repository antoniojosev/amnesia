package app

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/antoniojosev/amnesia/internal/adapters/engram"
	"github.com/antoniojosev/amnesia/internal/adapters/memstore"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/memoria"
	"github.com/antoniojosev/amnesia/internal/workspace"
)

// ReflejoHub copia al log del tablero las observaciones de la memoria que
// cuelgan de una tarjeta: una nota o un hecho como línea de bitácora, una
// decisión como decisión y un problema como problema. Lo demás (convenciones,
// resúmenes de sesión) no tiene equivalente en el tablero y solo vive en la
// memoria. Implementa memoria.Reflejo.
type ReflejoHub struct{ Svc *Servicio }

var _ memoria.Reflejo = ReflejoHub{}

// Reflejar publica la observación en el tablero. Devuelve false si su tipo no se refleja.
func (r ReflejoHub) Reflejar(ctx context.Context, tablero string, autor domain.Autor, o domain.Observacion, alternativas []string) (bool, error) {
	texto := o.Texto
	if texto == "" {
		texto = o.Titulo
	}
	switch o.Tipo {
	case domain.ObsHecho:
		if autor.Tipo == domain.AutorCommit {
			// Un commit entra a la tarjeta una sola vez: con las marcas visibles
			// (refs, cierra) AplicarCommits ya pudo anotarlo, con este mismo sha de
			// autor y el mismo texto, y los dos pueden llegar a la vez.
			// «commit abc1234: asunto»; el detalle vive en la memoria.
			return true, r.Svc.notaDeCommit(ctx, tablero, o.Tarjeta, autor, o.Titulo)
		}
		return true, r.Svc.Nota(ctx, tablero, o.Tarjeta, autor, texto)
	case domain.ObsNota:
		return true, r.Svc.Nota(ctx, tablero, o.Tarjeta, autor, texto)
	case domain.ObsProblema:
		return true, r.Svc.Problema(ctx, tablero, o.Tarjeta, autor, texto)
	case domain.ObsDecision:
		return true, r.Svc.Decidir(ctx, tablero, o.Tarjeta, autor, domain.PayloadDecision{Que: o.Titulo, PorQue: texto, Alternativas: alternativas})
	}
	return false, nil
}

// ServicioMemoria devuelve el servicio de la memoria de este host (turnos,
// transcripts y observaciones, con reflejo al hub), o nil si no tiene memoria.
func (t *Trabajo) ServicioMemoria() *memoria.Servicio {
	return t.memoriaConversacion()
}

// Errores de la bitácora de memoria.
var (
	ErrPeticionMemoria = errors.New("petición de memoria inválida")
)

func peticionMemoria(formato string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrPeticionMemoria, fmt.Sprintf(formato, a...))
}

// memoriaDe valida que el workspace exista en este host y devuelve su servicio.
// Solo se abre la memoria de un workspace cargado: un nombre cualquiera en una
// URL no crea carpetas.
func (t *Trabajo) memoriaDe(workspaceNombre string) (*memoria.Servicio, workspace.Workspace, error) {
	ws, ok := t.WorkspacePorNombre(workspaceNombre)
	if !ok {
		return nil, ws, fmt.Errorf("%w: %q", ErrWorkspaceDesconocido, workspaceNombre)
	}
	m := t.memoriaConversacion()
	if m == nil {
		return nil, ws, ErrSinMemoria
	}
	return m, ws, nil
}

// PeticionObservacion es una observación escrita a mano en un workspace.
type PeticionObservacion struct {
	Workspace string
	Tipo      domain.TipoObs // vacío = nota
	Titulo    string
	Texto     string
	Tema      string
	Repo      string
	Hilo      string
	Tarjeta   string // si se indica, además se refleja en la bitácora de esa tarjeta
	Archivos  []string
	Autor     domain.Autor // quien escribe: figura como «persona» en la memoria
}

// Observar guarda una observación de una persona en la bitácora del workspace.
// Si cuelga de una tarjeta (del tablero del workspace), también queda en el
// tablero. Valida que la tarjeta y el hilo existan.
func (t *Trabajo) Observar(ctx context.Context, p PeticionObservacion) (memoria.Resultado, error) {
	m, ws, err := t.memoriaDe(p.Workspace)
	if err != nil {
		return memoria.Resultado{}, err
	}
	if p.Tipo == "" {
		p.Tipo = domain.ObsNota
	}
	if !p.Tipo.Valido() {
		return memoria.Resultado{}, peticionMemoria("el tipo %q no es válido (nota, decision, problema, convencion, hecho o resumen-sesion)", p.Tipo)
	}
	if strings.TrimSpace(p.Titulo) == "" {
		return memoria.Resultado{}, peticionMemoria("la observación necesita un título")
	}
	tablero := ""
	if p.Tarjeta != "" {
		if ws.Tablero.ID == "" {
			return memoria.Resultado{}, peticionMemoria("el workspace %s no tiene tablero: no hay tarjeta %q", ws.Nombre, p.Tarjeta)
		}
		if _, err := t.Svc.Tarjeta(ws.Tablero.ID, p.Tarjeta); err != nil {
			return memoria.Resultado{}, err
		}
		tablero = ws.Tablero.ID
	}
	if p.Hilo != "" {
		mem, err := t.Memoria.De(ws.Nombre)
		if err != nil {
			return memoria.Resultado{}, err
		}
		if h, err := mem.Hilo(ctx, p.Hilo); errors.Is(err, memstore.ErrNoEncontrado) || (err == nil && h.Workspace != ws.Nombre) {
			return memoria.Resultado{}, peticionMemoria("el hilo %q no existe en el workspace %s", p.Hilo, ws.Nombre)
		} else if err != nil {
			return memoria.Resultado{}, err
		}
	}
	return m.Observar(ctx, memoria.Peticion{
		Observacion: domain.Observacion{
			Workspace: ws.Nombre, Autor: domain.AutorObsPersona, Tipo: p.Tipo, Titulo: p.Titulo, Texto: p.Texto,
			Tema: p.Tema, Repo: p.Repo, Hilo: p.Hilo, Tarjeta: p.Tarjeta, Archivos: p.Archivos,
		},
		Tablero: tablero, Autor: p.Autor,
	})
}

// ConsultaMemoria son los filtros de GET /api/workspaces/{ws}/memoria. Los
// campos vacíos no filtran. Sin Q lista por fecha, lo más reciente primero.
type ConsultaMemoria struct {
	Q       string
	Tipos   []domain.TipoObs
	Estados []domain.EstadoObs
	Repo    string
	Tema    string
	Hilo    string
	Tarjeta string
	Sesion  string
	Desde   time.Time
	Hasta   time.Time
	Limite  int
}

// BuscarMemoria busca y lista observaciones del workspace.
func (t *Trabajo) BuscarMemoria(ctx context.Context, workspaceNombre string, c ConsultaMemoria) ([]memstore.Resultado, error) {
	m, ws, err := t.memoriaDe(workspaceNombre)
	if err != nil {
		return nil, err
	}
	for _, tp := range c.Tipos {
		if !tp.Valido() {
			return nil, peticionMemoria("el tipo %q no es válido", tp)
		}
	}
	for _, e := range c.Estados {
		if !e.Valido() {
			return nil, peticionMemoria("el estado %q no es válido (vigente, reemplazada o archivada)", e)
		}
	}
	if !c.Desde.IsZero() && !c.Hasta.IsZero() && c.Hasta.Before(c.Desde) {
		return nil, peticionMemoria("«hasta» es anterior a «desde»")
	}
	return m.Buscar(ctx, ws.Nombre, memstore.Consulta{
		Q: c.Q, Tipos: c.Tipos, Estados: c.Estados, Repo: c.Repo, Tema: c.Tema, Hilo: c.Hilo, Tarjeta: c.Tarjeta,
		Sesion: c.Sesion, Desde: c.Desde, Hasta: c.Hasta, Limite: c.Limite,
	})
}

// EstadoObservacion archiva o restaura una observación. «reemplazada» solo lo
// pone el reemplazo por tema, no se pide a mano.
func (t *Trabajo) EstadoObservacion(ctx context.Context, workspaceNombre, id string, estado domain.EstadoObs) (domain.Observacion, error) {
	m, ws, err := t.memoriaDe(workspaceNombre)
	if err != nil {
		return domain.Observacion{}, err
	}
	if estado != domain.ObsVigente && estado != domain.ObsArchivada {
		return domain.Observacion{}, peticionMemoria("el estado %q no se puede fijar a mano (vigente o archivada)", estado)
	}
	return m.CambiarEstado(ctx, ws.Nombre, id, estado)
}

// TemasMemoria lista los temas del workspace con sus cadenas de reemplazo.
func (t *Trabajo) TemasMemoria(ctx context.Context, workspaceNombre string) ([]memoria.TemaVista, error) {
	m, ws, err := t.memoriaDe(workspaceNombre)
	if err != nil {
		return nil, err
	}
	return m.Temas(ctx, ws.Nombre)
}

// ImportarEngram vuelca un export de engram en la memoria de los workspaces del
// mapa (ver memoria.Servicio.ImportarEngram). Todos los workspaces del mapa
// deben existir en este host: si falta alguno no se escribe nada, para no
// dejar un import a medias por un error de tipeo.
func (t *Trabajo) ImportarEngram(ctx context.Context, exp engram.Exportacion, mapa memoria.MapaEngram, simulacion bool) (memoria.InformeEngram, error) {
	m := t.memoriaConversacion()
	if m == nil {
		return memoria.InformeEngram{}, ErrSinMemoria
	}
	var faltan []string
	for _, ws := range mapa.Workspaces() {
		if _, ok := t.WorkspacePorNombre(ws); !ok {
			faltan = append(faltan, ws)
		}
	}
	if len(faltan) > 0 {
		return memoria.InformeEngram{}, fmt.Errorf("%w: %s (en este host; con --host se elige otro)", ErrWorkspaceDesconocido, strings.Join(faltan, ", "))
	}
	// El repo de «proyecto=ws:repo» se guardaría tal cual en todo lo importado: se
	// comprueba contra los que declara el workspace (como al crear un hilo), para
	// que un error de tipeo no se descubra después.
	var ajenos []string
	for proyecto, d := range mapa {
		if d.Repo == "" {
			continue
		}
		if ws, _ := t.WorkspacePorNombre(d.Workspace); !repoDeclarado(ws, d.Repo) {
			ajenos = append(ajenos, fmt.Sprintf("«%s» (proyecto «%s»): el workspace %s no lo declara", d.Repo, proyecto, d.Workspace))
		}
	}
	if len(ajenos) > 0 {
		sort.Strings(ajenos)
		return memoria.InformeEngram{}, peticionMemoria("repos del mapa que no existen: %s", strings.Join(ajenos, "; "))
	}
	return m.ImportarEngram(ctx, exp, mapa, simulacion)
}
