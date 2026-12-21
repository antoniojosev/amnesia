package app

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/antoniojosev/amnesia/internal/adapters/memstore"
	"github.com/antoniojosev/amnesia/internal/agente"
	"github.com/antoniojosev/amnesia/internal/diffstat"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/memoria"
	"github.com/antoniojosev/amnesia/internal/workspace"
)

// Casos de uso de los hilos de un workspace: crear, listar, cerrar, asignar una
// sesión, ver qué hilo le sugiere el cierre y pasar un hilo (o una sesión) a
// tarjeta. Los hilos viven en la memoria del workspace (ver memoria/hilos.go);
// aquí se valida contra el workspace y se tocan el registro de sesiones vivas
// y el tablero.

// repoDeclarado dice si el repo es uno de los que declara el workspace.
func repoDeclarado(ws workspace.Workspace, repo string) bool {
	for _, l := range [][]string{ws.Repos.Gestionados, ws.Repos.Contexto} {
		for _, x := range l {
			if x == repo {
				return true
			}
		}
	}
	return false
}

// PeticionHilo es un hilo nuevo. Repos es opcional: sin repos el hilo sirve para
// cualquiera del workspace.
type PeticionHilo struct {
	Workspace string
	Nombre    string
	Repos     []string
}

// CrearHilo da de alta un hilo abierto. Cada repo debe estar declarado en el workspace.
func (t *Trabajo) CrearHilo(ctx context.Context, p PeticionHilo) (domain.Hilo, error) {
	m, ws, err := t.memoriaDe(p.Workspace)
	if err != nil {
		return domain.Hilo{}, err
	}
	for _, r := range p.Repos {
		r = strings.TrimSpace(r)
		if r != "" && (!workspace.NombreRepoValido(r) || !repoDeclarado(ws, r)) {
			return domain.Hilo{}, peticionMemoria("el repo %q no está en el workspace %s", r, ws.Nombre)
		}
	}
	return m.CrearHilo(ctx, ws.Nombre, p.Nombre, p.Repos)
}

// HiloVista es un hilo con lo que lo hace útil en una lista: cuántas sesiones
// tiene (y cuántas siguen vivas), si se creó solo para una sesión suelta, el hilo
// al que se propone unirla y, si ya se convirtió, su tarjeta.
type HiloVista struct {
	// Hilo lleva en Estado el que ve la interfaz: abierto | terminado | confirmado
	// | archivado (un abierto guardado por falta de actividad; ver
	// domain.Hilo.EstadoVisible). Es una vista: no se guarda de vuelta.
	domain.Hilo
	// Clave es la legible del hilo: prefijo del tablero (o nombre del workspace),
	// «-H» y su número con dos dígitos como mínimo («NUB-H07»).
	Clave string `json:"clave"`
	// Repo es el repo del workspace en cuya carpeta se trabaja ("" si es la raíz
	// del workspace u otra); Rama, la rama actual de esa carpeta ("" si no es repo).
	Repo string `json:"repo"`
	Rama string `json:"rama"`
	// Diff son los cambios de la carpeta respecto de la rama base del repo,
	// incluidos los sin commitear (null si no se sabe todavía o no hay rama).
	Diff *diffstat.Stat `json:"diff"`
	// PR es el número del pull request de la rama (0 = ninguno o sin detectar).
	PR int `json:"pr"`
	// PREstado es lo último que se sabe de ese PR (estado, checks, revisión);
	// ausente si no se consultó todavía o no hay.
	PREstado *EstadoPR `json:"pr_estado,omitempty"`
	// Ultima es lo último que pasó: el resumen de la última sesión cerrada o
	// «trabajando» si hay una viva (null si el hilo aún no tuvo sesiones).
	Ultima *UltimaHilo `json:"ultima"`
	// Terminal es la terminal viva de la sesión más reciente (o de la shell con la
	// que se abrió), para abrirla en la interfaz. Vacía si no hay ninguna.
	Terminal string `json:"terminal"`
	Sesiones int    `json:"sesiones"`
	Vivas    int    `json:"vivas"`
	Tarjeta  string `json:"tarjeta,omitempty"`
	// Auto dice que el hilo se creó solo para una sesión suelta.
	Auto bool `json:"auto,omitempty"`
	// Sesion es, en un hilo creado solo con una única sesión, el id de esa sesión:
	// con él la interfaz une el hilo a otro aunque no haya propuesta.
	Sesion string `json:"sesion,omitempty"`
	// Propuesta es, en un hilo creado solo con una única sesión, el hilo abierto
	// al que se propone unirla («unir a…»): el que dejó sugerido el cierre o el que
	// más se parece. Se confirma con AsignarHilo.
	Propuesta *PropuestaUnion `json:"propuesta,omitempty"`
}

// PropuestaUnion es la sesión de un hilo creado solo y el hilo al que se
// propone unirla.
type PropuestaUnion struct {
	Sesion string      `json:"sesion"`
	Hilo   domain.Hilo `json:"hilo"`
	// MismaCarpeta dice que el hilo propuesto se trabaja en la carpeta de la sesión.
	MismaCarpeta bool `json:"misma_carpeta,omitempty"`
}

// ListarHilos devuelve los hilos del workspace, el más reciente primero. Con
// estado vacío, todos; con «abierto», los abiertos a la vista; con «archivado»,
// los abiertos archivados por falta de actividad; con «cerrado», los cerrados.
// Con repo, los que sirven para ese repo.
func (t *Trabajo) ListarHilos(ctx context.Context, workspaceNombre, estado, repo string) ([]HiloVista, error) {
	return t.listarHilos(ctx, workspaceNombre, estado, repo, nil)
}

// listarHilos es ListarHilos con un filtro opcional que se aplica antes de
// calcular la vista de cada hilo (git, sesiones…).
func (t *Trabajo) listarHilos(ctx context.Context, workspaceNombre, estado, repo string, incluir func(domain.Hilo) bool) ([]HiloVista, error) {
	m, ws, err := t.memoriaDe(workspaceNombre)
	if err != nil {
		return nil, err
	}
	hs, err := m.Hilos(ctx, ws.Nombre, estado)
	if err != nil {
		return nil, err
	}
	out := make([]HiloVista, 0, len(hs))
	for _, h := range hs {
		if (repo != "" && !h.AplicaARepo(repo)) || (incluir != nil && !incluir(h)) {
			continue
		}
		v, _, err := t.vistaDeHilo(ctx, ws, h)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

// propuestaDeUnion es el hilo al que se propone unir la sesión de un hilo creado
// solo, o nil si ninguno se parece. Es solo la propuesta que ya quedó guardada
// (la calculan AsegurarHilo, el primer mensaje y el cierre): la lista de hilos
// se pide a menudo y no recalcula con la búsqueda de texto los candidatos de
// cada hilo contra todos los demás; eso se hace a pedido, en SugerenciaDeHilo.
// Un error al leerla no impide listar.
func (t *Trabajo) propuestaDeUnion(ctx context.Context, workspaceNombre string, se domain.Sesion) *PropuestaUnion {
	m, ws, err := t.memoriaDe(workspaceNombre)
	if err != nil {
		return nil
	}
	g, ok, err := m.HiloSugerido(ctx, ws.Nombre, se.ID)
	if err != nil || !ok {
		return nil
	}
	return &PropuestaUnion{Sesion: se.ID, Hilo: g, MismaCarpeta: domain.MismaCarpeta(g.Carpeta, domain.CarpetaDeSesion(se))}
}

// CerrarHilo confirma el hilo (id, clave o nombre): deja de ofrecerse y de sugerirse.
func (t *Trabajo) CerrarHilo(ctx context.Context, workspaceNombre, ref string) (domain.Hilo, error) {
	m, ws, err := t.memoriaDe(workspaceNombre)
	if err != nil {
		return domain.Hilo{}, err
	}
	return m.CerrarHilo(ctx, ws.Nombre, ref)
}

// AsignarHilo pone la sesión en el hilo ref (id o nombre); con ref vacío la
// saca. La sesión sigue en curso si lo estaba: su registro vivo se pone al día
// para que lo que escriba el agente desde ahora (mem_*, card_*) lleve el hilo.
// Devuelve la sesión y el hilo (vacío si la sacó).
func (t *Trabajo) AsignarHilo(ctx context.Context, workspaceNombre, sesion, ref string) (domain.Sesion, domain.Hilo, error) {
	m, ws, err := t.memoriaDe(workspaceNombre)
	if err != nil {
		return domain.Sesion{}, domain.Hilo{}, err
	}
	se, h, err := m.AsignarHilo(ctx, ws.Nombre, sesion, ref)
	if se.ID != "" && t.Sesiones != nil { // la asignación ya está hecha aunque limpiar la sugerencia falle
		t.Sesiones.Actualizar(se.ID, func(x *agente.Sesion) { x.Hilo = se.Hilo })
	}
	return se, h, err
}

// SugerenciaHilo es lo que se sabe de qué hilo le toca a una sesión sin hilo.
type SugerenciaHilo struct {
	// Guardada es el hilo que el cierre dejó anotado, si sigue valiendo.
	Guardada *domain.Hilo `json:"guardada,omitempty"`
	// Candidatas son los hilos abiertos que más se parecen a lo trabajado ahora
	// (a lo sumo tres), el mejor primero.
	Candidatas []domain.CandidatoHilo `json:"candidatas"`
}

// SugerenciaDeHilo calcula qué hilos le tocarían a la sesión. No asigna nada:
// la persona confirma con AsignarHilo.
func (t *Trabajo) SugerenciaDeHilo(ctx context.Context, workspaceNombre, sesion string) (SugerenciaHilo, error) {
	m, ws, err := t.memoriaDe(workspaceNombre)
	if err != nil {
		return SugerenciaHilo{}, err
	}
	out := SugerenciaHilo{Candidatas: []domain.CandidatoHilo{}}
	if g, ok, err := m.HiloSugerido(ctx, ws.Nombre, sesion); err != nil {
		return SugerenciaHilo{}, err
	} else if ok {
		out.Guardada = &g
	}
	cs, err := m.SugerirHilos(ctx, ws.Nombre, sesion)
	if err != nil {
		return SugerenciaHilo{}, err
	}
	if cs != nil {
		out.Candidatas = cs
	}
	return out, nil
}

// PeticionConversion pide pasar un hilo o una sesión (exactamente uno de los
// dos) a una tarjeta nueva del tablero del workspace.
type PeticionConversion struct {
	Workspace string
	Hilo      string // id o nombre del hilo
	Sesion    string // id de la sesión
	// Tablero es opcional: si se indica debe ser el del workspace.
	Tablero string
	// Titulo es el de la tarjeta; vacío = el nombre del hilo o, para una sesión,
	// la primera línea de su resumen (o de su primer mensaje).
	Titulo string
	// Columna es la columna (estado) de la tarjeta; vacía = la primera del tablero.
	Columna string
	// Rama (solo con hilo): vacía = la tarjeta queda sin rama (como antes);
	// «seguir» = sigue en la carpeta y la rama del hilo; «propia» = rama y worktree
	// nuevos con la plantilla de ramas, como al trabajarla.
	Rama string
	// Spec es el texto de la spec (Qué y «Hecho cuando»); vacía = sin spec.
	Spec  string
	Autor domain.Autor
}

// ResultadoConversion es lo que dejó ConvertirEnTarjeta.
type ResultadoConversion struct {
	Tarjeta       domain.Tarjeta `json:"tarjeta"`
	Sesiones      int            `json:"sesiones"`      // sesiones que pasaron a la tarjeta
	Observaciones int            `json:"observaciones"` // observaciones que pasaron a la tarjeta
	// Avisos son lo que no se pudo copiar al tablero: la memoria ya está al día,
	// pero la tarjeta no muestra esa parte.
	Avisos []string `json:"avisos,omitempty"`
}

const maxTituloConversion = 120

// ConvertirEnTarjeta crea una tarjeta en el tablero del workspace y le cuelga,
// retroactivamente, todo lo del hilo (o de la sesión) que aún no tenga tarjeta:
// sus sesiones y sus observaciones. Las observaciones vigentes se reflejan en la
// tarjeta (nota, decisión o problema, como si se hubieran escrito en ella) y las
// sesiones terminadas figuran en su historial. Un hilo solo se convierte una
// vez, y queda cerrado. Las sesiones aún vivas pasan a la tarjeta en la
// memoria, pero su registro vivo no cambia: siguen sin tarjeta hasta que se
// retomen, y no se anotan en el tablero.
func (t *Trabajo) ConvertirEnTarjeta(ctx context.Context, p PeticionConversion) (ResultadoConversion, error) {
	m, ws, err := t.memoriaDe(p.Workspace)
	if err != nil {
		return ResultadoConversion{}, err
	}
	if (strings.TrimSpace(p.Hilo) == "") == (strings.TrimSpace(p.Sesion) == "") {
		return ResultadoConversion{}, peticionMemoria("indica un hilo o una sesión, no los dos ni ninguno")
	}
	switch p.Rama {
	case "", "seguir", RamaPropia:
	default:
		return ResultadoConversion{}, peticionMemoria("rama %q no válida: «seguir» o «propia»", p.Rama)
	}
	if p.Rama != "" && strings.TrimSpace(p.Hilo) == "" {
		return ResultadoConversion{}, peticionMemoria("la rama solo se elige al convertir un hilo")
	}
	if p.Tablero != "" && ws.Tablero.ID != "" && p.Tablero != ws.Tablero.ID {
		return ResultadoConversion{}, peticionMemoria("el tablero %q no es el del workspace %s", p.Tablero, ws.Nombre)
	}
	// Sin tablero se crea el primero, con las columnas de serie.
	if ws, err = t.tableroParaConvertir(ctx, ws, p.Autor); err != nil {
		return ResultadoConversion{}, err
	}
	if ws.Tablero.ID == "" {
		return ResultadoConversion{}, peticionMemoria("el workspace %s no tiene tablero: no hay dónde crear la tarjeta", ws.Nombre)
	}
	if p.Tablero != "" && p.Tablero != ws.Tablero.ID {
		return ResultadoConversion{}, peticionMemoria("el tablero %q no es el del workspace %s", p.Tablero, ws.Nombre)
	}
	if col := strings.TrimSpace(p.Columna); col != "" {
		tab, err := t.Svc.Tablero(ws.Tablero.ID)
		if err != nil {
			return ResultadoConversion{}, err
		}
		if _, ok := tab.Columna(col); !ok {
			return ResultadoConversion{}, peticionMemoria("la columna %q no existe en el tablero %s", col, ws.Tablero.ID)
		}
	}
	mem, err := t.Memoria.De(ws.Nombre)
	if err != nil {
		return ResultadoConversion{}, err
	}

	// Una conversión a la vez: sin esto, dos pedidos del mismo hilo crearían dos tarjetas.
	t.muHilos.Lock()
	defer t.muHilos.Unlock()

	var origen memstore.OrigenTarjeta
	var hilo domain.Hilo
	titulo := strings.TrimSpace(p.Titulo)
	if p.Hilo != "" {
		h, err := m.Hilo(ctx, ws.Nombre, p.Hilo)
		if err != nil {
			return ResultadoConversion{}, err
		}
		if _, tj, ok, err := m.TarjetaDeHilo(ctx, ws.Nombre, h.ID); err != nil {
			return ResultadoConversion{}, err
		} else if ok {
			return ResultadoConversion{}, fmt.Errorf("%w: el hilo «%s» ya es la tarjeta %s", memoria.ErrYaEsTarjeta, h.Nombre, tj)
		}
		origen, hilo = memstore.OrigenTarjeta{Hilo: h.ID}, h
		if titulo == "" {
			titulo = h.Nombre
		}
	} else {
		se, err := mem.Sesion(ctx, p.Sesion)
		if err != nil {
			return ResultadoConversion{}, err
		}
		if se.Tarjeta != "" {
			return ResultadoConversion{}, fmt.Errorf("%w: la sesión %s ya cuelga de la tarjeta %s", memoria.ErrYaEsTarjeta, se.ID, se.Tarjeta)
		}
		origen = memstore.OrigenTarjeta{Sesion: se.ID}
		if titulo == "" {
			titulo = t.tituloDeSesion(ctx, mem, se)
		}
	}
	if titulo == "" {
		return ResultadoConversion{}, peticionMemoria("no hay de dónde sacar el título de la tarjeta: indícalo")
	}
	titulo, _ = domain.TituloDeTexto(titulo, maxTituloConversion)

	tj, err := t.Svc.CrearTarjeta(ctx, ws.Tablero.ID, p.Autor, NuevaTarjeta{
		Titulo: titulo, Estado: strings.TrimSpace(p.Columna), Spec: p.Spec,
	})
	if err != nil {
		return ResultadoConversion{}, err
	}
	res := ResultadoConversion{Tarjeta: tj}
	traspaso, err := m.AsignarATarjeta(ctx, ws.Nombre, origen, ws.Tablero.ID, tj.ID)
	if err != nil && len(traspaso.Sesiones)+len(traspaso.Observaciones) == 0 {
		return res, fmt.Errorf("la tarjeta %s se creó, pero no se pudo colgar de ella lo del hilo: %w", tj.ID, err)
	}
	if err != nil { // lo traspasado quedó; solo falló anotar la conversión
		res.Avisos = append(res.Avisos, err.Error())
	}
	res.Sesiones, res.Observaciones = len(traspaso.Sesiones), len(traspaso.Observaciones)
	if origen.Hilo != "" {
		// El traspaso es de una sola vez: las sesiones que entraran después al
		// hilo no colgarían de la tarjeta. Cerrarlo lo saca de thread_list, del
		// arranque y de la sugerencia del cierre.
		if _, err := m.CerrarHilo(ctx, ws.Nombre, origen.Hilo); err != nil {
			res.Avisos = append(res.Avisos, fmt.Sprintf("el hilo no se pudo cerrar y sigue abierto: %v", err))
		}
	}

	for _, se := range traspaso.Sesiones {
		if se.Viva() {
			continue
		}
		if err := t.anotarSesionEnTarjeta(ctx, ws.Tablero.ID, tj.ID, se); err != nil {
			res.Avisos = append(res.Avisos, fmt.Sprintf("la sesión %s no quedó en el historial de la tarjeta: %v", se.ID, err))
		}
	}
	for _, o := range traspaso.Observaciones {
		if o.Estado != domain.ObsVigente {
			continue // lo reemplazado o archivado se queda en la memoria
		}
		if err := m.ReflejarPendiente(ctx, o, ws.Tablero.ID, domain.Autor{}, nil); err != nil {
			res.Avisos = append(res.Avisos, fmt.Sprintf("«%s» no se copió a la tarjeta: %v", recortarAviso(o.Titulo), err))
		}
	}
	if p.Rama != "" && hilo.ID != "" {
		if tj2, err := t.Svc.Tarjeta(ws.Tablero.ID, tj.ID); err == nil {
			tj = tj2
		}
		res.Avisos = append(res.Avisos, t.ramaDeConversion(ctx, ws, tj, carpetaDeHiloParaConvertir(ctx, mem, ws.Nombre, hilo), p.Rama)...)
	}
	if tj2, err := t.Svc.Tarjeta(ws.Tablero.ID, tj.ID); err == nil {
		res.Tarjeta = tj2
	}
	return res, nil
}

// anotarSesionEnTarjeta pone una sesión terminada en el historial de la tarjeta
// con los mismos eventos del hub que una sesión lanzada desde ella.
func (t *Trabajo) anotarSesionEnTarjeta(ctx context.Context, tablero, tarjeta string, se domain.Sesion) error {
	p := domain.PayloadSesion{Agente: se.Herramienta, SesionID: se.ID, Host: se.Host, Terminal: se.Terminal}
	if _, err := t.Svc.publicar(ctx, tablero, domain.EvSesionIniciada, tarjeta, sistema(), p); err != nil {
		return err
	}
	p.Resultado = se.Resultado
	if p.Resultado == "" {
		p.Resultado = string(agente.Terminada)
	}
	_, err := t.Svc.publicar(ctx, tablero, domain.EvSesionTerminada, tarjeta, sistema(), p)
	return err
}

// tituloDeSesion saca un título para la tarjeta de una sesión: la primera línea
// de su resumen o, sin cierre, la de su primer mensaje.
func (t *Trabajo) tituloDeSesion(ctx context.Context, mem *memstore.Store, se domain.Sesion) string {
	if r := strings.TrimSpace(se.Resumen); r != "" {
		titulo, _ := domain.TituloDeTexto(r, maxTituloConversion)
		return titulo
	}
	if ts, err := mem.Turnos(ctx, se.ID); err == nil && len(ts) > 0 {
		titulo, _ := domain.TituloDeTexto(ts[0].Prompt, maxTituloConversion)
		return titulo
	}
	return ""
}

func recortarAviso(s string) string {
	titulo, _ := domain.TituloDeTexto(s, 60)
	return titulo
}

// espera inicial del archivado de hilos tras arrancar el daemon.
const archivadoInicial = 30 * time.Second

// ArchivarHilos archiva, en cada workspace cargado con memoria, los hilos
// abiertos sin actividad desde hace más de ArchivarHilosDias días (ver
// memoria.Servicio.ArchivarInactivos). Un fallo en un workspace no detiene a los
// demás; devuelve cuántos hilos archivó.
func (t *Trabajo) ArchivarHilos(ctx context.Context) int {
	m := t.memoriaConversacion()
	if m == nil {
		return 0
	}
	total := 0
	for _, ws := range t.Workspaces() {
		if t.Memoria == nil || !t.Memoria.Existe(ws.Nombre) {
			continue
		}
		hs, err := m.ArchivarInactivos(ctx, ws.Nombre)
		if err != nil {
			slog.Default().Warn("archivar hilos sin actividad", "workspace", ws.Nombre, "err", err)
		}
		total += len(hs)
	}
	return total
}

// CorrerArchivadoDeHilos archiva los hilos inactivos poco después de arrancar y
// luego cada «cada» (una hora si es 0), hasta que ctx termine.
func (t *Trabajo) CorrerArchivadoDeHilos(ctx context.Context, cada time.Duration) {
	if cada <= 0 {
		cada = time.Hour
	}
	espera := archivadoInicial
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(espera):
		}
		t.ArchivarHilos(ctx)
		espera = cada
	}
}
