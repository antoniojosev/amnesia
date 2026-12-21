package memoria

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/antoniojosev/amnesia/internal/adapters/memstore"
	"github.com/antoniojosev/amnesia/internal/domain"
)

// Topes de lo que se guarda en una observación. Una bitácora no es un
// volcado: lo largo vive en el transcript.
const (
	MaxTitulo      = 200  // caracteres
	MaxTextoObs    = 8000 // bytes, cortados en límite de carácter
	MaxTema        = 80   // caracteres del tema normalizado
	MaxArchivosObs = 50
)

// Reflejo copia al hub (el log compartido del tablero) una observación que
// cuelga de una tarjeta. La memoria es la fuente; el hub es el reflejo (plan B5).
// Lo implementa la capa app, que conoce el servicio de tarjetas.
type Reflejo interface {
	// Reflejar publica o en el tablero de la tarjeta. Devuelve false, sin
	// error, si este tipo de observación no tiene equivalente en el hub (p. ej.
	// una convención). o llega tal como la dio quien escribe: sin las alternativas
	// añadidas al texto guardado.
	Reflejar(ctx context.Context, tablero string, autor domain.Autor, o domain.Observacion, alternativas []string) (bool, error)
}

// Peticion es lo que pide Observar: la observación y lo que hace falta para
// reflejarla.
type Peticion struct {
	// Observacion se normaliza (id, fecha y estado por omisión). Workspace es
	// obligatorio.
	Observacion domain.Observacion
	// Tablero es el de la tarjeta, para reflejar al hub. Vacío: se toma el de la
	// sesión de la observación, si la memoria la conoce; si no hay, no se refleja.
	Tablero string
	// Autor es quien figura en el evento del hub. Vacío: se deduce del autor de
	// la observación.
	Autor domain.Autor
	// Alternativas descartadas de una decisión. Se guardan al final del texto
	// de la memoria (para poder buscarlas) y viajan aparte al hub.
	Alternativas []string
}

// Resultado de Observar.
type Resultado struct {
	Observacion domain.Observacion
	// Reemplazadas son los ids de las observaciones que esta dejó en estado
	// «reemplazada» (mismo tema, tipo y repo).
	Reemplazadas []string
	// Reflejada dice si se copió al hub.
	Reflejada bool
	// ErrReflejo es el fallo al copiar al hub. La observación ya está guardada
	// en la memoria: el llamador decide qué hacer con el aviso.
	ErrReflejo error
}

// Observar guarda una observación en la bitácora del workspace y, si cuelga de
// una tarjeta, la refleja al hub. Valida; recorta lo largo; da de alta el tema
// si es nuevo; y una decisión o convención con el mismo tema y repo que otra
// vigente la reemplaza. Un fallo del reflejo no deshace el guardado (ver
// Resultado.ErrReflejo); la memoria es la fuente.
func (s *Servicio) Observar(ctx context.Context, p Peticion) (Resultado, error) {
	o := p.Observacion
	if strings.TrimSpace(o.Workspace) == "" {
		return Resultado{}, fmt.Errorf("%w: la observación necesita workspace", domain.ErrMemoriaInvalida)
	}
	mem, err := s.Almacenes.De(o.Workspace)
	if err != nil {
		return Resultado{}, err
	}
	o.Normalizar(s.ahora())
	// Lo que verá el hub se toma antes de recortar: el tablero no tiene tope y
	// una decisión o una nota larga debe llegar entera, no cortada a lo que
	// guarda la bitácora (ni con las alternativas añadidas).
	original := o
	o.Titulo = recortarCaracteres(o.Titulo, MaxTitulo)
	o.Texto = recortar(o.Texto, MaxTextoObs)
	if utf8.RuneCountInString(o.Tema) > MaxTema {
		return Resultado{}, fmt.Errorf("%w: el tema %q es demasiado largo (máximo %d caracteres)", domain.ErrMemoriaInvalida, recortarCaracteres(o.Tema, 20), MaxTema)
	}
	o.Archivos = limpiarArchivos(o.Archivos)
	alternativas := limpiarLista(p.Alternativas)
	if o.Tipo == domain.ObsDecision && len(alternativas) > 0 {
		o.Texto = recortar(strings.TrimSpace(o.Texto+"\n\nAlternativas descartadas: "+strings.Join(alternativas, "; ")), MaxTextoObs)
	}

	guardada, reemplazadas, err := mem.GuardarObservacionConReemplazo(ctx, o)
	if err != nil {
		return Resultado{}, err
	}
	res := Resultado{Observacion: guardada, Reemplazadas: reemplazadas}
	if s.AlObservar != nil {
		s.AlObservar(guardada)
	}
	if guardada.Tema != "" {
		// El tema ya quedó anotado en la observación; la lista de temas es una ayuda
		// (de ella elige el cierre): que no pueda darse de alta no invalida el guardado.
		_ = mem.AsegurarTema(ctx, guardada.Workspace, guardada.Tema)
	}

	if guardada.Tarjeta != "" && s.Reflejo != nil {
		original.ID, original.TS = guardada.ID, guardada.TS
		res.Reflejada, res.ErrReflejo = s.reflejar(ctx, mem, guardada.Workspace, original, p.Tablero, p.Autor, alternativas)
	}
	return res, nil
}

// ClaveReflejada es la clave de meta que marca una observación como ya
// atendida por el reflejo al hub (copiada, o de un tipo que no se copia). Sin
// ella, el reflejo sigue pendiente y se puede reintentar (ReflejarPendiente).
func ClaveReflejada(obs string) string { return "reflejada:" + obs }

// reflejar copia o al hub y, si no falla, lo anota en la meta. o es la
// observación tal como la dio quien escribe (sin recortar y con su id y fecha
// ya asignados). Tablero y autor vacíos se deducen: el tablero, de la sesión
// de la observación; el autor, del autor de la observación.
func (s *Servicio) reflejar(ctx context.Context, mem *memstore.Store, workspace string, o domain.Observacion, tablero string, autor domain.Autor, alternativas []string) (bool, error) {
	if tablero == "" && o.Sesion != "" {
		if se, err := mem.Sesion(ctx, o.Sesion); err == nil {
			tablero = se.Tablero
		} else if !errors.Is(err, memstore.ErrNoEncontrado) {
			return false, fmt.Errorf("buscar el tablero de la sesión: %w", err)
		}
	}
	if tablero == "" {
		return false, nil
	}
	if autor.Tipo == "" {
		autor = AutorDeHub(o)
	}
	reflejada, err := s.Reflejo.Reflejar(ctx, tablero, autor, o, alternativas)
	if err != nil {
		return false, err
	}
	// Si no se puede anotar, el reintento copiaría de nuevo: se avisa como fallo del reflejo.
	if err := mem.PonerMeta(ctx, ClaveReflejada(o.ID), "1"); err != nil {
		return reflejada, fmt.Errorf("anotar el reflejo: %w", err)
	}
	return reflejada, nil
}

// ReflejarPendiente vuelve a copiar al hub una observación ya guardada cuyo
// reflejo no se completó (el tablero estaba caído, por ejemplo). No hace nada
// si ya se reflejó, si no cuelga de una tarjeta o si no hay reflejo. o puede
// traer el título y el texto originales (sin recortar y sin las alternativas
// añadidas) y las alternativas de la decisión; si no, se copia lo guardado.
func (s *Servicio) ReflejarPendiente(ctx context.Context, o domain.Observacion, tablero string, autor domain.Autor, alternativas []string) error {
	if o.Tarjeta == "" || s.Reflejo == nil {
		return nil
	}
	mem, err := s.Almacenes.De(o.Workspace)
	if err != nil {
		return err
	}
	if _, hecho, err := mem.Meta(ctx, ClaveReflejada(o.ID)); err != nil || hecho {
		return err
	}
	_, err = s.reflejar(ctx, mem, o.Workspace, o, tablero, autor, alternativas)
	return err
}

// TituloGuardado es el título tal como queda en la memoria: sin espacios de
// más y recortado a MaxTitulo caracteres (con «…» si se corta). Sirve para
// reconocer una observación ya guardada comparando contra su título.
func TituloGuardado(titulo string) string { return recortarCaracteres(titulo, MaxTitulo) }

// TextoGuardado es el texto tal como queda en la memoria: recortado a MaxTextoObs bytes.
func TextoGuardado(texto string) string { return recortar(texto, MaxTextoObs) }

// AutorDeHub deduce quién figura en el evento del hub de una observación a
// partir de su autor: un agente, la persona o un proceso del sistema.
func AutorDeHub(o domain.Observacion) domain.Autor {
	switch {
	case strings.HasPrefix(o.Autor, "agente:"):
		return domain.Autor{Tipo: domain.AutorAgente, ID: strings.TrimPrefix(o.Autor, "agente:")}
	case o.Autor == domain.AutorObsPersona:
		return domain.Autor{Tipo: domain.AutorPersona, ID: o.Autor}
	case o.Autor == domain.AutorObsCommit:
		return domain.Autor{Tipo: domain.AutorCommit, ID: o.ID}
	}
	return domain.Autor{Tipo: domain.AutorSistema, ID: o.Autor}
}

// Buscar busca y lista observaciones del workspace con relevancia bm25 (pesos
// tema 3, título 2, texto 1) y los filtros de la consulta; ver memstore.Consulta.
// El Rank de cada resultado es más negativo cuanto más relevante.
func (s *Servicio) Buscar(ctx context.Context, workspace string, c memstore.Consulta) ([]memstore.Resultado, error) {
	mem, err := s.Almacenes.De(workspace)
	if err != nil {
		return nil, err
	}
	c.Workspace = workspace
	return mem.Buscar(ctx, c)
}

// Observacion lee una observación del workspace por id (memstore.ErrNoEncontrado si no está).
func (s *Servicio) Observacion(ctx context.Context, workspace, id string) (domain.Observacion, error) {
	mem, err := s.Almacenes.De(workspace)
	if err != nil {
		return domain.Observacion{}, err
	}
	o, err := mem.Observacion(ctx, id)
	if err != nil {
		return domain.Observacion{}, err
	}
	if o.Workspace != workspace {
		return domain.Observacion{}, fmt.Errorf("%w: observación %s", memstore.ErrNoEncontrado, id)
	}
	return o, nil
}

// CambiarEstado archiva o restaura una observación del workspace, y devuelve
// cómo queda. Una observación «reemplazada» no cambia de estado: otra versión
// del tema la sustituyó y revivirla dejaría dos vigentes. Por la misma razón,
// restaurar («vigente») una decisión o convención con tema falla si ya hay otra
// vigente del mismo tema, tipo y repo. Ambos casos devuelven
// domain.ErrMemoriaInvalida.
func (s *Servicio) CambiarEstado(ctx context.Context, workspace, id string, estado domain.EstadoObs) (domain.Observacion, error) {
	actual, err := s.Observacion(ctx, workspace, id)
	if err != nil {
		return domain.Observacion{}, err
	}
	mem, err := s.Almacenes.De(workspace)
	if err != nil {
		return domain.Observacion{}, err
	}
	if estado.Valido() && actual.Estado != estado {
		if actual.Estado == domain.ObsReemplazada {
			return domain.Observacion{}, fmt.Errorf("%w: la observación %s está reemplazada por una versión más nueva del tema y no cambia de estado", domain.ErrMemoriaInvalida, id)
		}
		if estado == domain.ObsVigente && actual.Tema != "" && actual.Tipo.ReemplazablePorTema() {
			vigentes, err := mem.Buscar(ctx, memstore.Consulta{
				Workspace: workspace, Tema: actual.Tema, Tipos: []domain.TipoObs{actual.Tipo},
				Estados: []domain.EstadoObs{domain.ObsVigente}, Limite: 1000,
			})
			if err != nil {
				return domain.Observacion{}, err
			}
			for _, v := range vigentes {
				if v.Observacion.Repo == actual.Repo && v.Observacion.ID != actual.ID {
					return domain.Observacion{}, fmt.Errorf("%w: no se puede restaurar %s: la observación %s ya es la vigente del tema %q", domain.ErrMemoriaInvalida, id, v.Observacion.ID, actual.Tema)
				}
			}
		}
	}
	if err := mem.CambiarEstadoObservacion(ctx, id, estado); err != nil {
		return domain.Observacion{}, err
	}
	return s.Observacion(ctx, workspace, id)
}

// Version de una observación dentro de la cadena de reemplazo de un tema.
type Version struct {
	ID        string           `json:"id"`
	TS        time.Time        `json:"ts"`
	Estado    domain.EstadoObs `json:"estado"`
	Titulo    string           `json:"titulo"`
	Autor     string           `json:"autor"`
	Reemplaza string           `json:"reemplaza,omitempty"`
}

// Cadena son las versiones de un tema en un repo, de la más antigua a la más
// reciente: «v1 → v2 → v3».
type Cadena struct {
	Repo      string         `json:"repo,omitempty"`
	Tipo      domain.TipoObs `json:"tipo"`
	Versiones []Version      `json:"versiones"`
}

// TemaVista es un tema del workspace con la descripción y las cadenas de
// reemplazo de lo que se escribió con él.
type TemaVista struct {
	Clave       string   `json:"clave"`
	Descripcion string   `json:"descripcion,omitempty"`
	Cadenas     []Cadena `json:"cadenas"`
}

// Temas lista los temas del workspace, por clave: los dados de alta (con su
// descripción) y los que aparecen en alguna observación, con la cadena de
// reemplazo de cada (tema, tipo, repo).
func (s *Servicio) Temas(ctx context.Context, workspace string) ([]TemaVista, error) {
	mem, err := s.Almacenes.De(workspace)
	if err != nil {
		return nil, err
	}
	temas, err := mem.Temas(ctx, workspace)
	if err != nil {
		return nil, err
	}
	obs, err := mem.ObservacionesConTema(ctx, workspace)
	if err != nil {
		return nil, err
	}
	return armarTemas(temas, obs), nil
}

func armarTemas(temas []memstore.Tema, obs []domain.Observacion) []TemaVista {
	porClave := map[string]*TemaVista{}
	orden := []string{}
	vista := func(clave string) *TemaVista {
		v, ok := porClave[clave]
		if !ok {
			v = &TemaVista{Clave: clave, Cadenas: []Cadena{}}
			porClave[clave] = v
			orden = append(orden, clave)
		}
		return v
	}
	for _, t := range temas {
		vista(t.Clave).Descripcion = t.Descripcion
	}
	type claveCadena struct {
		tema, repo string
		tipo       domain.TipoObs
	}
	idx := map[claveCadena]int{}
	for _, o := range obs { // vienen de la más antigua a la más reciente
		v := vista(o.Tema)
		k := claveCadena{o.Tema, o.Repo, o.Tipo}
		i, ok := idx[k]
		if !ok {
			v.Cadenas = append(v.Cadenas, Cadena{Repo: o.Repo, Tipo: o.Tipo})
			i = len(v.Cadenas) - 1
			idx[k] = i
		}
		v.Cadenas[i].Versiones = append(v.Cadenas[i].Versiones, Version{
			ID: o.ID, TS: o.TS, Estado: o.Estado, Titulo: o.Titulo, Autor: o.Autor, Reemplaza: o.Reemplaza,
		})
	}
	sort.Strings(orden)
	out := make([]TemaVista, 0, len(orden))
	for _, c := range orden {
		out = append(out, *porClave[c])
	}
	return out
}

// ---- utilidades ----

func recortarCaracteres(s string, n int) string {
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return strings.TrimSpace(string([]rune(s)[:n])) + "…"
}

func limpiarLista(l []string) []string {
	var out []string
	for _, x := range l {
		if x = strings.TrimSpace(x); x != "" {
			out = append(out, x)
		}
	}
	return out
}

func limpiarArchivos(l []string) []string {
	out := limpiarLista(l)
	if len(out) > MaxArchivosObs {
		out = out[:MaxArchivosObs]
	}
	return out
}
