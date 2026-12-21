package memoria

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/antoniojosev/amnesia/internal/adapters/engram"
	"github.com/antoniojosev/amnesia/internal/adapters/memstore"
	"github.com/antoniojosev/amnesia/internal/domain"
)

// Prefijos de lo que deja el import de engram, para reconocerlo y para que
// reimportar no duplique.
const (
	// PrefijoSesionEngram es el de los ids de las sesiones importadas: «engram:<id>».
	PrefijoSesionEngram = "engram:"
	// prefijoMetaObsEngram es el de las claves de meta que anotan una observación
	// ya importada: «engram:obs:<sync_id>».
	prefijoMetaObsEngram = "engram:obs:"
	// prefijoIDObsEngram da el id de la observación importada. Es determinista, de
	// modo que un import cortado a mitad (escrita la observación, aún sin su marca en
	// meta) no deja una copia al repetirlo.
	prefijoIDObsEngram = "engram-"
)

// maxAvisosEngram acota los avisos de datos inválidos del informe.
const maxAvisosEngram = 20

// DestinoEngram es adónde va lo de un proyecto de engram: un workspace y,
// opcionalmente, un repo suyo (vacío = aplica a todo el workspace).
type DestinoEngram struct {
	Workspace string `json:"workspace"`
	Repo      string `json:"repo,omitempty"`
}

// MapaEngram asigna cada proyecto de engram a su destino. La clave vacía vale
// por «sin proyecto». Un proyecto que no está en el mapa no se importa.
type MapaEngram map[string]DestinoEngram

// ErrMapaEngram indica que el mapa de proyectos no se entiende.
var ErrMapaEngram = errors.New("mapa de proyectos de engram inválido")

// ParsearMapaEngram interpreta entradas «proyecto=workspace» o
// «proyecto=workspace:repo». Una entrada puede traer varias separadas por
// comas, así que sirve tanto el flag repetido como una sola lista:
// «mi-proyecto=personal:mi-proyecto,flutter=personal». Un proyecto no se repite.
func ParsearMapaEngram(entradas []string) (MapaEngram, error) {
	m := MapaEngram{}
	for _, grupo := range entradas {
		for _, e := range strings.Split(grupo, ",") {
			if strings.TrimSpace(e) == "" {
				continue
			}
			proyecto, destino, ok := strings.Cut(e, "=")
			if !ok {
				return nil, fmt.Errorf("%w: «%s» no tiene la forma proyecto=workspace[:repo]", ErrMapaEngram, strings.TrimSpace(e))
			}
			proyecto = strings.TrimSpace(proyecto)
			ws, repo, _ := strings.Cut(destino, ":")
			ws, repo = strings.TrimSpace(ws), strings.TrimSpace(repo)
			if ws == "" {
				return nil, fmt.Errorf("%w: «%s» no dice a qué workspace va", ErrMapaEngram, strings.TrimSpace(e))
			}
			if _, dup := m[proyecto]; dup {
				return nil, fmt.Errorf("%w: el proyecto «%s» está dos veces", ErrMapaEngram, proyecto)
			}
			m[proyecto] = DestinoEngram{Workspace: ws, Repo: repo}
		}
	}
	if len(m) == 0 {
		return nil, fmt.Errorf("%w: no hay ninguna entrada proyecto=workspace[:repo]", ErrMapaEngram)
	}
	return m, nil
}

// Workspaces son los workspaces a los que apunta el mapa, sin repetir y ordenados.
func (m MapaEngram) Workspaces() []string {
	vistos := map[string]bool{}
	var out []string
	for _, d := range m {
		if !vistos[d.Workspace] {
			vistos[d.Workspace] = true
			out = append(out, d.Workspace)
		}
	}
	sort.Strings(out)
	return out
}

// TipoDeEngram traduce el tipo de una observación de engram al de amnesia con
// una tabla fija. Lo que no está en ella (discovery, manual, project,
// reference…) queda como «nota».
func TipoDeEngram(tipo string) domain.TipoObs {
	switch strings.ReplaceAll(strings.ToLower(strings.TrimSpace(tipo)), "-", "_") {
	case "decision", "architecture":
		return domain.ObsDecision
	case "convention", "pattern", "preference":
		return domain.ObsConvencion
	case "bugfix", "bug_fix":
		return domain.ObsHecho
	case "session_summary":
		return domain.ObsResumenSesion
	}
	return domain.ObsNota
}

// ConteoEngram cuenta lo que pasó con una clase de elementos del export.
type ConteoEngram struct {
	Total      int `json:"total"`               // los que trae el export
	Nuevas     int `json:"nuevas"`              // escritas ahora (con simulación: las que se escribirían)
	Existentes int `json:"existentes"`          // ya estaban de un import anterior
	Borradas   int `json:"borradas,omitempty"`  // marcadas como borradas en engram: no se importan
	SinMapeo   int `json:"sin_mapeo"`           // de un proyecto que el mapa no cubre
	Invalidas  int `json:"invalidas,omitempty"` // con datos que no se pueden importar (fecha ilegible, vacío)
	// Omitidas son las que no se escriben por otra razón: una sesión repetida en el
	// export, o una sesión (y sus prompts) que ya existe en amnesia y no es de un
	// import. Con ella el total del export cuadra con la suma de las columnas.
	Omitidas int `json:"omitidas,omitempty"`
}

// TipoEngram es cuántas observaciones de un tipo de engram se importan y como
// qué tipo de amnesia (cuenta las nuevas y las que ya estaban).
type TipoEngram struct {
	Engram string         `json:"engram"`
	Tipo   domain.TipoObs `json:"tipo"`
	N      int            `json:"n"`
}

// ProyectoSinMapeo es un proyecto de engram que el mapa no cubre, con lo que
// se dejó sin importar. Proyecto vacío = lo que no tiene proyecto.
type ProyectoSinMapeo struct {
	Proyecto      string `json:"proyecto"`
	Observaciones int    `json:"observaciones"`
	Sesiones      int    `json:"sesiones"`
	Prompts       int    `json:"prompts"`
}

// InformeEngram es el reporte de un import (o de su simulación).
type InformeEngram struct {
	Simulacion    bool               `json:"simulacion,omitempty"`
	Observaciones ConteoEngram       `json:"observaciones"`
	Sesiones      ConteoEngram       `json:"sesiones"`
	Prompts       ConteoEngram       `json:"prompts"`
	PorTipo       []TipoEngram       `json:"por_tipo"`
	SinMapeo      []ProyectoSinMapeo `json:"sin_mapeo"`
	Avisos        []string           `json:"avisos,omitempty"`
}

func (i *InformeEngram) avisar(formato string, a ...any) {
	if len(i.Avisos) < maxAvisosEngram {
		i.Avisos = append(i.Avisos, fmt.Sprintf(formato, a...))
	}
}

// ImportarEngram vuelca un export de engram en la memoria de los workspaces del
// mapa:
//
//   - las observaciones entran con autor «import», su fecha de creación y el
//     tipo de TipoDeEngram; las borradas en engram no entran; su topic_key pasa
//     a ser el tema y no reemplaza a nada (se importa lo que había, tal cual);
//   - cada sesión entra como «engram:<id>» (origen import, ya terminada) y cada
//     prompt como un turno suyo, sin respuesta;
//   - lo de un proyecto que el mapa no cubre se deja fuera y se cuenta en el informe.
//
// Es idempotente y se puede repetir con un export más nuevo: lo ya importado
// (observaciones por su sync_id, sesiones por su id, prompts por fecha y texto) se
// salta, sin pisar lo que se haya cambiado después (una observación archivada
// sigue archivada). Con simulacion no escribe nada: devuelve lo que haría. Si
// falla a mitad devuelve el informe hasta ahí y el error; repetir lo completa.
func (s *Servicio) ImportarEngram(ctx context.Context, exp engram.Exportacion, mapa MapaEngram, simulacion bool) (InformeEngram, error) {
	inf := InformeEngram{Simulacion: simulacion, PorTipo: []TipoEngram{}, SinMapeo: []ProyectoSinMapeo{}}
	if len(mapa) == 0 {
		return inf, fmt.Errorf("%w: no hay ninguna entrada proyecto=workspace[:repo]", ErrMapaEngram)
	}
	s.muImport.Lock()
	defer s.muImport.Unlock()
	imp := &importadorEngram{s: s, mapa: mapa, simulacion: simulacion, inf: &inf,
		sinMapeo: map[string]*ProyectoSinMapeo{}, porTipo: map[[2]string]int{}}
	err := imp.correr(ctx, exp)

	for _, p := range imp.sinMapeo {
		inf.SinMapeo = append(inf.SinMapeo, *p)
	}
	sort.Slice(inf.SinMapeo, func(i, j int) bool { return inf.SinMapeo[i].Proyecto < inf.SinMapeo[j].Proyecto })
	for k, n := range imp.porTipo {
		inf.PorTipo = append(inf.PorTipo, TipoEngram{Engram: k[0], Tipo: domain.TipoObs(k[1]), N: n})
	}
	sort.Slice(inf.PorTipo, func(i, j int) bool {
		if inf.PorTipo[i].N != inf.PorTipo[j].N {
			return inf.PorTipo[i].N > inf.PorTipo[j].N
		}
		return inf.PorTipo[i].Engram < inf.PorTipo[j].Engram
	})
	return inf, err
}

type importadorEngram struct {
	s          *Servicio
	mapa       MapaEngram
	simulacion bool
	inf        *InformeEngram
	sinMapeo   map[string]*ProyectoSinMapeo
	porTipo    map[[2]string]int // {tipo de engram, tipo de amnesia} → n
}

// sesionEngram es lo que se sabe de una sesión de engram al importar.
type sesionEngram struct {
	id       string // el de engram, sin prefijo
	proyecto string
	destino  DestinoEngram
	mapeada  bool
	inicio   time.Time
	fin      time.Time // el que dice engram (cero si no lo dice)
	ultima   time.Time // lo más reciente que se sabe de ella (prompts, observaciones)
	primera  time.Time // lo más antiguo que se sabe de ella
	prompts  []promptEngram
}

type promptEngram struct {
	id    int64
	ts    time.Time
	texto string
}

func (im *importadorEngram) sinMapeoDe(proyecto string) *ProyectoSinMapeo {
	p, ok := im.sinMapeo[proyecto]
	if !ok {
		p = &ProyectoSinMapeo{Proyecto: proyecto}
		im.sinMapeo[proyecto] = p
	}
	return p
}

func (im *importadorEngram) correr(ctx context.Context, exp engram.Exportacion) error {
	// 1. Las sesiones y a dónde van.
	sesiones := map[string]*sesionEngram{}
	var orden []string
	obtener := func(id, proyecto string) *sesionEngram {
		se, ok := sesiones[id]
		if !ok {
			d, mapeada := im.mapa[proyecto]
			se = &sesionEngram{id: id, proyecto: proyecto, destino: d, mapeada: mapeada}
			sesiones[id] = se
			orden = append(orden, id)
		}
		return se
	}
	for _, x := range exp.Sesiones {
		id := strings.TrimSpace(x.ID)
		if id == "" {
			im.inf.Sesiones.Total++
			im.inf.Sesiones.Invalidas++
			im.inf.avisar("sesión sin id: se omite")
			continue
		}
		im.inf.Sesiones.Total++
		if _, dup := sesiones[id]; dup {
			im.inf.Sesiones.Omitidas++ // el mismo id dos veces en el export: vale la primera
			continue
		}
		se := obtener(id, strings.TrimSpace(x.Proyecto))
		se.inicio, _ = engram.Fecha(x.Inicio)
		se.fin, _ = engram.Fecha(x.Fin)
	}

	// 2. Los prompts, a su sesión (una sesión que el export no lista, pero de la
	// que hay prompts, se da de alta con lo que dicen sus prompts).
	for _, p := range exp.Prompts {
		im.inf.Prompts.Total++
		id := strings.TrimSpace(p.SesionID)
		if id == "" || strings.TrimSpace(p.Contenido) == "" {
			im.inf.Prompts.Invalidas++
			continue
		}
		ts, ok := engram.Fecha(p.Creado)
		if !ok {
			im.inf.Prompts.Invalidas++
			im.inf.avisar("prompt %d de la sesión %s: fecha ilegible, se omite", p.ID, id)
			continue
		}
		_, conocida := sesiones[id]
		se := obtener(id, strings.TrimSpace(p.Proyecto))
		if !conocida {
			im.inf.Sesiones.Total++ // la sesión implícita cuenta como una más
		}
		if !se.mapeada {
			im.sinMapeoDe(se.proyecto).Prompts++
			im.inf.Prompts.SinMapeo++
			continue
		}
		se.prompts = append(se.prompts, promptEngram{id: p.ID, ts: ts, texto: p.Contenido})
		se.notar(ts)
	}

	// 3. Las observaciones.
	porWorkspace := map[string]*memstore.Store{}
	memDe := func(ws string) (*memstore.Store, error) {
		if m, ok := porWorkspace[ws]; ok {
			return m, nil
		}
		m, err := im.s.Almacenes.De(ws)
		if err != nil {
			return nil, err
		}
		porWorkspace[ws] = m
		return m, nil
	}
	for _, o := range exp.Observaciones {
		if err := im.observacion(ctx, o, sesiones, memDe); err != nil {
			return err
		}
	}

	// 4. Las sesiones con sus turnos.
	for _, id := range orden {
		se := sesiones[id]
		if !se.mapeada {
			im.sinMapeoDe(se.proyecto).Sesiones++
			im.inf.Sesiones.SinMapeo++
			continue
		}
		mem, err := memDe(se.destino.Workspace)
		if err != nil {
			return err
		}
		if err := im.sesion(ctx, mem, se); err != nil {
			return err
		}
	}
	return nil
}

// masReciente es lo último que se sabe de la sesión: su fin según engram o su
// último prompt u observación.
func (se *sesionEngram) masReciente() time.Time {
	if se.fin.After(se.ultima) {
		return se.fin
	}
	return se.ultima
}

func (se *sesionEngram) notar(t time.Time) {
	if t.IsZero() {
		return
	}
	if se.primera.IsZero() || t.Before(se.primera) {
		se.primera = t
	}
	if t.After(se.ultima) {
		se.ultima = t
	}
}

func (im *importadorEngram) observacion(ctx context.Context, o engram.Observacion, sesiones map[string]*sesionEngram, memDe func(string) (*memstore.Store, error)) error {
	c := &im.inf.Observaciones
	c.Total++
	if o.Borrada() {
		c.Borradas++
		return nil
	}
	proyecto := o.ProyectoDe()
	dest, ok := im.mapa[proyecto]
	if !ok {
		im.sinMapeoDe(proyecto).Observaciones++
		c.SinMapeo++
		return nil
	}
	ts, ok := engram.Fecha(o.Creada)
	if !ok {
		ts, ok = engram.Fecha(o.Editada)
	}
	if !ok {
		c.Invalidas++
		im.inf.avisar("observación %s: sin fecha legible, se omite", o.Clave())
		return nil
	}
	tipo := TipoDeEngram(o.Tipo)
	im.porTipo[[2]string{strings.ToLower(strings.TrimSpace(o.Tipo)), string(tipo)}]++

	obs := domain.Observacion{
		ID: prefijoIDObsEngram + o.Clave(), Workspace: dest.Workspace, TS: ts, Autor: domain.AutorObsImport,
		Tipo: tipo, Estado: domain.ObsVigente, Repo: dest.Repo,
		Titulo: titularEngram(o.Titulo, o.Contenido), Texto: recortar(o.Contenido, MaxTextoObs),
	}
	if t := domain.NormalizarTema(o.Tema()); t != "" && utf8.RuneCountInString(t) <= MaxTema {
		obs.Tema = t
	}
	if se, ok := sesiones[strings.TrimSpace(o.SesionID)]; ok && se.mapeada && se.destino.Workspace == dest.Workspace {
		obs.Sesion = PrefijoSesionEngram + se.id
		se.notar(ts)
	}

	mem, err := memDe(dest.Workspace)
	if err != nil {
		return err
	}
	clave := prefijoMetaObsEngram + o.Clave()
	if _, ya, err := mem.Meta(ctx, clave); err != nil {
		return err
	} else if ya {
		c.Existentes++
		return nil
	}
	c.Nuevas++
	if im.simulacion {
		return nil
	}
	guardada, err := mem.GuardarObservacion(ctx, obs)
	if err != nil {
		return fmt.Errorf("importar la observación %s de engram: %w", o.Clave(), err)
	}
	if guardada.Tema != "" {
		_ = mem.AsegurarTema(ctx, guardada.Workspace, guardada.Tema)
	}
	return mem.PonerMeta(ctx, clave, guardada.ID)
}

// titularEngram da el título de la observación: el de engram o, si falta, la
// primera línea del contenido.
func titularEngram(titulo, contenido string) string {
	if t := strings.TrimSpace(titulo); t != "" {
		return recortarCaracteres(t, MaxTitulo)
	}
	for _, l := range strings.Split(contenido, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			return recortarCaracteres(l, MaxTitulo)
		}
	}
	return "(sin título)"
}

// sesion da de alta la sesión importada (si no estaba) y sus turnos nuevos.
func (im *importadorEngram) sesion(ctx context.Context, mem *memstore.Store, se *sesionEngram) error {
	c := &im.inf.Sesiones
	id := PrefijoSesionEngram + se.id
	defer im.s.bloquear(id)()

	// Inicio y fin: lo que dice engram y, si no, lo que se sabe por sus prompts y
	// observaciones. Una sesión importada nunca queda «viva» (no hay nada que la cierre).
	inicio := se.inicio
	if inicio.IsZero() {
		inicio = se.primera
	}
	existente, err := mem.Sesion(ctx, id)
	switch {
	case errors.Is(err, memstore.ErrNoEncontrado):
		if inicio.IsZero() {
			c.Invalidas++
			im.inf.avisar("sesión %s: no tiene fecha de inicio ni prompts, se omite", se.id)
			return nil
		}
		fin := se.fin
		if fin.IsZero() {
			fin = se.ultima
		}
		if fin.Before(inicio) {
			fin = inicio
		}
		c.Nuevas++
		if !im.simulacion {
			err := mem.GuardarSesion(ctx, domain.Sesion{
				ID: id, Workspace: se.destino.Workspace, Repo: se.destino.Repo,
				Herramienta: domain.HerramientaOtra, Origen: domain.OrigenImport,
				Inicio: inicio, Fin: fin, Resultado: ResultadoExterna, Cierre: domain.CierreNinguno,
			})
			if err != nil {
				return fmt.Errorf("importar la sesión %s de engram: %w", se.id, err)
			}
		}
	case err != nil:
		return err
	case existente.Origen != domain.OrigenImport:
		// No debería pasar (el prefijo es de los imports); por si acaso no se toca.
		im.inf.avisar("la sesión %s ya existe y no es un import: se deja como está", id)
		c.Omitidas++
		im.inf.Prompts.Omitidas += len(se.prompts)
		return nil
	default:
		c.Existentes++
		// Un export más nuevo puede traer prompts posteriores al fin guardado: el
		// fin sube hasta lo último que se sabe de la sesión para que ningún turno
		// quede después. Solo si nadie la ha cerrado (conserva su cierre y resumen).
		if fin := se.masReciente(); existente.Cierre == domain.CierreNinguno && fin.After(existente.Fin) {
			if !im.simulacion {
				existente.Fin = fin
				if err := mem.GuardarSesion(ctx, existente); err != nil {
					return fmt.Errorf("alargar el fin de la sesión %s de engram: %w", se.id, err)
				}
			}
		}
	}
	return im.turnos(ctx, mem, id, se)
}

// turnos escribe los prompts de la sesión que aún no están: se reconocen por
// fecha y texto, así que un export más nuevo solo añade lo nuevo.
func (im *importadorEngram) turnos(ctx context.Context, mem *memstore.Store, id string, se *sesionEngram) error {
	c := &im.inf.Prompts
	sort.SliceStable(se.prompts, func(i, j int) bool {
		a, b := se.prompts[i], se.prompts[j]
		if !a.ts.Equal(b.ts) {
			return a.ts.Before(b.ts)
		}
		return a.id < b.id
	})
	previos, err := mem.Turnos(ctx, id)
	if err != nil {
		return err
	}
	clave := func(ts time.Time, prompt string) string { return fmt.Sprintf("%d\x00%s", ts.UnixMilli(), prompt) }
	hay := make(map[string]bool, len(previos))
	n := 0
	for _, t := range previos {
		hay[clave(t.TS, t.Prompt)] = true
		if t.N > n {
			n = t.N
		}
	}
	for _, p := range se.prompts {
		t := RecortarTurno(domain.Turno{Sesion: id, TS: p.ts, Prompt: p.texto})
		k := clave(t.TS, t.Prompt)
		if hay[k] {
			c.Existentes++
			continue
		}
		hay[k] = true
		n++
		c.Nuevas++
		if im.simulacion {
			continue
		}
		t.N = n
		if err := mem.GuardarTurno(ctx, t); err != nil {
			return fmt.Errorf("importar un prompt de la sesión %s de engram: %w", se.id, err)
		}
	}
	return nil
}
