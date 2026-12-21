package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/antoniojosev/amnesia/internal/adapters/docker"
	gitadapter "github.com/antoniojosev/amnesia/internal/adapters/git"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/entorno/limpieza"
	"github.com/antoniojosev/amnesia/internal/entorno/nivel"
	"github.com/antoniojosev/amnesia/internal/workspace"
)

// Errores de la gestión de huérfanos. La capa HTTP los traduce a códigos.
var (
	// ErrHuerfanoNoExiste: el id no corresponde a nada de lo que se lista ahora
	// (ya se borró, o la tarjeta volvió a existir).
	ErrHuerfanoNoExiste = errors.New("no hay un huérfano con ese id")
	// ErrHuerfanoNoBorrable: lo que se pide borrar no lo creó amnesia. Se lista
	// para que la persona lo vea; borrarlo es cosa suya.
	ErrHuerfanoNoBorrable = errors.New("amnesia no borra lo que no creó")
)

// Tiempos por defecto del barrido.
const (
	// BarridoCada es cada cuánto se revisan los entornos de las tarjetas. El
	// apagado de una tarjeta que pasó a hecho o descartada llega, como mucho, en
	// este tiempo.
	BarridoCada = time.Minute
	// BarridoInicial es lo que se espera tras arrancar el daemon antes del primer
	// barrido: da tiempo a que Reconciliar retome lo que quedó en marcha.
	BarridoInicial = 20 * time.Second
)

// ListadorWorktrees lista los worktrees de un repo (lo cumple adapters/git.Cliente).
type ListadorWorktrees interface {
	WorktreeList(ctx context.Context, repo string) ([]gitadapter.Worktree, error)
}

// Limpieza es el ciclo de vida de los entornos de las tarjetas (E1.6):
//
//   - apaga el entorno de una tarjeta que pasó a hecho o descartada;
//   - destruye el entorno apagado a los N días (7 por defecto, configurable por
//     workspace) y, con Archivar, al archivar la tarjeta (amnesia aún no tiene
//     la acción de archivar: es el gancho que usará quien la implemente);
//   - lista lo que sobra: carpetas de estado y proyectos de Compose que amnesia
//     creó y ninguna tarjeta reclama (se pueden borrar) y los worktrees y
//     carpetas de las arenas anteriores (solo registro: no se tocan).
//
// Regla de oro (E8): nada se borra sin la persona salvo lo que amnesia mismo
// creó. Destruir un entorno borra sus datos y lo que amnesia guardó de él; no
// borra el worktree de la tarjeta ni el repo. Lo ajeno nunca se borra: no hay
// ninguna ruta de código que reciba una carpeta de fuera para quitarla, y borrar
// un huérfano es por id, resuelto contra lo que se lista en ese momento.
type Limpieza struct {
	// Trabajo da workspaces, tarjetas y la hora.
	Trabajo *Trabajo
	// Entornos apaga y destruye; su Dir y su Docker dicen qué creó amnesia.
	Entornos *Entornos
	// Git lista los worktrees para reconocer las arenas anteriores (nil: solo se
	// reconocen por el nombre de su carpeta).
	Git ListadorWorktrees
	// Cada es el periodo del barrido (0 = BarridoCada); Inicial, la espera antes
	// del primero (0 = BarridoInicial).
	Cada, Inicial time.Duration
	// AlBarrer se llama (si no es nil) al final de cada barrido: quien guarda algo
	// atado a un entorno que pudo desaparecer por un camino que no pasó por
	// down o destroy lo retira (la exposición en la red local).
	AlBarrer func()
	// Log es el registro (nil = slog.Default()).
	Log *slog.Logger

	mu     sync.Mutex // un barrido a la vez
	fallos map[string]string
}

func (l *Limpieza) log() *slog.Logger {
	if l.Log != nil {
		return l.Log
	}
	return slog.Default()
}

// AccionBarrido es lo que un barrido hizo con el entorno de una tarjeta. Sin
// Tarjeta ni Accion es un workspace que no se pudo revisar (Error dice por qué).
type AccionBarrido struct {
	Workspace string                `json:"workspace"`
	Tarjeta   string                `json:"tarjeta"`
	Accion    domain.AccionLimpieza `json:"accion"`
	// Estado es el estado del entorno tras la acción.
	Estado string `json:"estado,omitempty"`
	// Error dice por qué no se pudo (se reintenta en el siguiente barrido).
	Error string `json:"error,omitempty"`
}

// ResultadoBarrido resume un barrido.
type ResultadoBarrido struct {
	// Revisadas son las tarjetas con entorno que se miraron.
	Revisadas int             `json:"revisadas"`
	Acciones  []AccionBarrido `json:"acciones"`
}

// Correr hace un barrido tras Inicial y luego uno cada Cada, hasta que se
// cancela el contexto.
func (l *Limpieza) Correr(ctx context.Context) {
	espera := l.Inicial
	if espera <= 0 {
		espera = BarridoInicial
	}
	cada := l.Cada
	if cada <= 0 {
		cada = BarridoCada
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(espera):
		}
		l.Barrer(ctx)
		espera = cada
	}
}

// Barrer revisa el entorno de cada tarjeta de los workspaces cargados y aplica
// el ciclo de vida (ver domain.DecidirLimpieza). Un fallo con una tarjeta no
// detiene el barrido: queda en el resultado y se reintenta en el siguiente.
func (l *Limpieza) Barrer(ctx context.Context) ResultadoBarrido {
	l.mu.Lock()
	defer l.mu.Unlock()
	res := ResultadoBarrido{Acciones: []AccionBarrido{}}
	if l.Entornos == nil {
		return res
	}
	ahora := l.Trabajo.ahora()
	vistos := map[string]bool{}
	for _, ws := range l.Trabajo.Workspaces() {
		if ws.Tablero.ID == "" {
			continue
		}
		tab, err := l.Trabajo.Svc.Tablero(ws.Tablero.ID)
		var tjs []domain.Tarjeta
		if err == nil {
			tjs, err = l.Trabajo.Svc.Tarjetas(ws.Tablero.ID)
		}
		if err != nil {
			// Sin leer el tablero no se barren sus entornos en esta pasada: se dice
			// (una vez mientras no cambie, como cualquier fallo del barrido) y se
			// reintenta en la siguiente.
			a := AccionBarrido{Workspace: ws.Nombre, Error: "no se pudo leer el tablero del workspace, así que no se revisaron sus entornos: " + err.Error()}
			clave := ws.Tablero.ID + "/"
			vistos[clave] = true
			l.anotarFallo(clave, a)
			res.Acciones = append(res.Acciones, a)
			continue
		}
		for _, tj := range tjs {
			if tj.Entorno.Estado == "" || tj.Entorno.Estado == domain.EntornoVacio {
				// Sin entorno de tarjeta no hay qué apagar, pero la base de comparación
				// (E3.6) puede seguir arriba, también tras reiniciar el daemon (sus procesos
				// y contenedores no mueren con él): una tarjeta terminada no la deja corriendo.
				if col, _ := tab.Columna(tj.Estado); domain.TarjetaTerminada(col.Rol) {
					l.Entornos.apagarBaseCon(ctx, ws.Tablero.ID, tj.ID, false)
				}
				continue
			}
			res.Revisadas++
			col, _ := tab.Columna(tj.Estado)
			acc := domain.DecidirLimpieza(domain.EntradaLimpieza{
				Rol: col.Rol, Entorno: tj.Entorno, EstadoDesde: tj.EstadoDesde,
				Ahora: ahora, DestruirDias: ws.Limpieza.DestruirDias,
			})
			if acc == domain.LimpiezaNada {
				// El entorno de la tarjeta ya está apagado (o no disponible) y no toca
				// destruirlo todavía, pero la base de comparación pudo quedar arriba:
				// una tarjeta terminada no la deja corriendo hasta destruir_dias. Con la
				// base ya apagada (su marca) esto no hace nada, así que no se repite.
				if domain.TarjetaTerminada(col.Rol) {
					l.Entornos.apagarBaseCon(ctx, ws.Tablero.ID, tj.ID, false)
				}
				continue
			}
			a := l.aplicar(ctx, ws.Nombre, ws.Tablero.ID, tj, acc)
			clave := ws.Tablero.ID + "/" + tj.ID
			vistos[clave] = true
			l.anotarFallo(clave, a)
			res.Acciones = append(res.Acciones, a)
		}
	}
	if l.AlBarrer != nil {
		l.AlBarrer()
	}
	for k := range l.fallos { // lo que ya no falla se olvida: si vuelve a fallar se vuelve a decir
		if !vistos[k] {
			delete(l.fallos, k)
		}
	}
	return res
}

// anotarFallo registra un fallo una sola vez mientras no cambie, para que un
// entorno que no se puede apagar no llene el log cada minuto.
func (l *Limpieza) anotarFallo(clave string, a AccionBarrido) {
	if a.Error == "" {
		delete(l.fallos, clave)
		return
	}
	if l.fallos == nil {
		l.fallos = map[string]string{}
	}
	if l.fallos[clave] == a.Error {
		return
	}
	l.fallos[clave] = a.Error
	l.log().Warn("limpieza del entorno", "workspace", a.Workspace, "tarjeta", a.Tarjeta, "accion", a.Accion, "err", a.Error)
}

func (l *Limpieza) aplicar(ctx context.Context, wsNombre, tablero string, tj domain.Tarjeta, acc domain.AccionLimpieza) AccionBarrido {
	a := AccionBarrido{Workspace: wsNombre, Tarjeta: tj.ID, Accion: acc}
	var en domain.Entorno
	var err error
	switch acc {
	case domain.LimpiezaApagar:
		en, err = l.Entornos.Down(ctx, tablero, tj.ID)
	case domain.LimpiezaDestruir:
		en, err = l.Entornos.Destroy(ctx, tablero, tj.ID)
	}
	if err != nil {
		a.Error = err.Error()
		return a
	}
	a.Estado = en.Estado
	return a
}

// Archivar destruye el entorno de una tarjeta que se archiva, esté como esté:
// lo apaga si corre y borra sus datos y lo que amnesia guardó de él. El worktree
// y el repo no se tocan. Lo llamará quien archive tarjetas: hoy amnesia no tiene
// esa acción (ninguna ruta, comando ni pantalla archiva una tarjeta), así que
// nada lo llama todavía y solo lo cubren las pruebas. Sin nada de amnesia que
// borrar (entorno vacío o solo observado) devuelve el entorno tal cual.
func (l *Limpieza) Archivar(ctx context.Context, tablero, tarjeta string) (domain.Entorno, error) {
	if l.Entornos == nil {
		return domain.Entorno{}, fmt.Errorf("%w: sin gestor de entornos", ErrEntornosNoDisponibles)
	}
	tj, err := l.Trabajo.Svc.Tarjeta(tablero, tarjeta)
	if err != nil {
		return domain.Entorno{}, err
	}
	acc := domain.DecidirLimpieza(domain.EntradaLimpieza{Entorno: tj.Entorno, Archivada: true, Ahora: l.Trabajo.ahora()})
	if acc != domain.LimpiezaDestruir {
		// Sin nada de la tarjeta que borrar, su base de comparación (E3.6) puede
		// seguir ahí: se destruye igual (es de amnesia y no tiene sentido sin tarjeta).
		l.Entornos.apagarBaseCon(ctx, tablero, tj.ID, true)
		return l.Trabajo.EntornoTarjeta(ctx, tablero, tj.ID)
	}
	return l.Entornos.Destroy(ctx, tablero, tj.ID)
}

// ---------------------------------------------------------------- huérfanos

// ListaHuerfanos es lo que sobra de los entornos, con lo que no se pudo revisar.
type ListaHuerfanos struct {
	Huerfanos []limpieza.Huerfano `json:"huerfanos"`
	// Avisos dicen qué no se pudo revisar en este host (sin Docker, un repo que
	// no responde…), para que la lista no parezca más completa de lo que es.
	Avisos []string `json:"avisos,omitempty"`
}

// Huerfanos lista lo que sobra:
//
//   - estado: carpetas <home>/entornos/<workspace>/<slug> cuya tarjeta ya no
//     existe (las creó amnesia: se pueden borrar);
//   - compose: proyectos de Compose de amnesia cuya tarjeta ya no existe (se
//     pueden borrar). Solo los de los workspaces de este daemon: Docker puede
//     ser compartido con otros amnesia y lo de ellos no es de este;
//   - arena: worktrees con rama arena/* o carpetas «…-arena-…» de las arenas
//     anteriores. Solo registro: no los creó este amnesia, no se borran, y
//     tampoco se miran por dentro.
func (l *Limpieza) Huerfanos(ctx context.Context) ListaHuerfanos {
	lista := ListaHuerfanos{Huerfanos: []limpieza.Huerfano{}}
	aviso := func(f string, a ...any) { lista.Avisos = append(lista.Avisos, fmt.Sprintf(f, a...)) }

	wss := l.Trabajo.Workspaces()
	tarjetas := map[string]map[string]bool{} // workspace → ids de tarjeta en minúsculas
	worktreesTarjeta := map[string]bool{}    // rutas reales de los worktrees de alguna tarjeta
	for _, ws := range wss {
		if ws.Tablero.ID == "" {
			continue
		}
		tjs, err := l.Trabajo.Svc.Tarjetas(ws.Tablero.ID)
		if err != nil {
			aviso("No se pudieron leer las tarjetas del workspace %q: no se revisó lo que sobra de sus entornos.", ws.Nombre)
			continue
		}
		ids := map[string]bool{}
		for _, tj := range tjs {
			ids[strings.ToLower(tj.ID)] = true
			for _, r := range tj.Repos {
				if wt, ok := strings.CutPrefix(r.Worktree, ws.Host+":"); ok && wt != "" {
					worktreesTarjeta[limpieza.Real(wt)] = true
				}
			}
		}
		tarjetas[ws.Nombre] = ids
	}

	if l.Entornos != nil {
		l.huerfanosDeEstado(&lista, wss, tarjetas)
		l.huerfanosDeCompose(ctx, &lista, wss, tarjetas, aviso)
	}
	l.arenas(ctx, &lista, wss, worktreesTarjeta, aviso)
	limpieza.Ordenar(lista.Huerfanos)
	return lista
}

func (l *Limpieza) huerfanosDeEstado(lista *ListaHuerfanos, wss []workspace.Workspace, tarjetas map[string]map[string]bool) {
	if l.Entornos.Dir == "" {
		return
	}
	for _, ws := range wss {
		ids, ok := tarjetas[ws.Nombre]
		if !ok {
			continue
		}
		dirWS := filepath.Join(l.Entornos.Dir, carpetaSegura(ws.Nombre))
		sobran, err := limpieza.CarpetasSinTarjeta(dirWS, func(n string) bool { return ids[n] })
		if err != nil {
			lista.Avisos = append(lista.Avisos, fmt.Sprintf("No se pudo leer la carpeta de estado de los entornos de %q.", ws.Nombre))
			continue
		}
		for _, n := range sobran {
			ruta := filepath.Join(dirWS, n)
			lista.Huerfanos = append(lista.Huerfanos, limpieza.Huerfano{
				ID: limpieza.ID(limpieza.TipoEstado, ws.Nombre, n), Tipo: limpieza.TipoEstado,
				Workspace: ws.Nombre, Nombre: n, Ruta: ruta,
				Origen: limpieza.OrigenAmnesia, Borrable: true,
				Motivo: motivoEstado(ruta),
			})
		}
	}
}

// motivoEstado explica una carpeta de estado huérfana; si era de un compose,
// avisa de que borrarla también borra los volúmenes (los datos) del entorno y los
// de su base de comparación.
func motivoEstado(ruta string) string {
	m := "Archivos de un entorno (logs, override de compose) cuya tarjeta ya no existe. Los creó amnesia: se pueden borrar."
	if hayOverrideCompose(ruta) || hayOverrideCompose(filepath.Join(ruta, carpetaBase)) {
		m += " Era un entorno de Docker Compose: borrarlo también borra sus volúmenes de Docker (sus datos)."
	}
	return m
}

func (l *Limpieza) huerfanosDeCompose(ctx context.Context, lista *ListaHuerfanos, wss []workspace.Workspace, tarjetas map[string]map[string]bool, aviso func(string, ...any)) {
	lt, ok := l.Entornos.Docker.(docker.Listador)
	if !ok {
		return
	}
	proyectos, err := lt.ProyectosAmnesia(ctx)
	if err != nil {
		// Sin Docker no hay proyectos que sobren: es un aviso, no un error.
		aviso("No se revisaron los proyectos de Docker Compose: %s", motivoDocker(err))
		return
	}
	for _, p := range proyectos {
		ids, ok := tarjetas[p.Workspace]
		tarjeta := strings.ToLower(p.Tarjeta)
		// La base de comparación de una tarjeta (E3.6) lleva <tarjeta>-base: sobra
		// solo cuando ya no hay tarjeta.
		if !ok || ids[tarjeta] || ids[strings.TrimSuffix(tarjeta, SufijoBase)] {
			continue // de otro workspace (otro amnesia) o con tarjeta: no sobra
		}
		// Solo si el nombre es el que amnesia daría: se baja por nombre y no se
		// toca un proyecto que otra cosa haya etiquetado igual.
		if p.Nombre != nivel.NombreProyecto(p.Workspace, strings.ToLower(p.Tarjeta)) {
			continue
		}
		lista.Huerfanos = append(lista.Huerfanos, limpieza.Huerfano{
			ID: limpieza.ID(limpieza.TipoCompose, p.Workspace, p.Nombre), Tipo: limpieza.TipoCompose,
			Workspace: p.Workspace, Nombre: p.Nombre,
			Origen: limpieza.OrigenAmnesia, Borrable: true,
			Motivo: "Contenedores y volúmenes de Compose de un entorno cuya tarjeta ya no existe. Los creó amnesia: se pueden borrar.",
		})
	}
}

func motivoDocker(err error) string {
	if m := docker.Motivo(err); m != "" {
		return m
	}
	return "Docker no responde."
}

// arenas es el importador «solo registro» de las arenas anteriores: reconoce los
// worktrees con rama arena/* y las carpetas «…-arena-…» y los lista como ajenos.
// No crea ni borra nada: lo que se ve ahí es lo único que se hace con ellos.
func (l *Limpieza) arenas(ctx context.Context, lista *ListaHuerfanos, wss []workspace.Workspace, deTarjeta map[string]bool, aviso func(string, ...any)) {
	vistos := map[string]bool{}
	poner := func(ws workspace.Workspace, ruta, repo, rama string) {
		real := limpieza.Real(ruta)
		if vistos[real] || deTarjeta[real] {
			return
		}
		vistos[real] = true
		lista.Huerfanos = append(lista.Huerfanos, limpieza.Huerfano{
			ID: limpieza.ID(limpieza.TipoArena, ws.Nombre, filepath.Clean(ruta)), Tipo: limpieza.TipoArena,
			Workspace: ws.Nombre, Nombre: filepath.Base(ruta), Ruta: filepath.Clean(ruta), Repo: repo, Rama: rama,
			Origen: limpieza.OrigenAjeno, Borrable: false,
			Motivo: "Una arena anterior: no la creó este amnesia, así que solo se registra y no se borra. Si ya no la usas, quítala tú (git worktree remove o borrar la carpeta).",
		})
	}
	for _, ws := range wss {
		if l.Git != nil {
			for _, repo := range append(append([]string(nil), ws.Repos.Gestionados...), ws.Repos.Contexto...) {
				dir := filepath.Join(ws.Raiz, repo)
				if st, err := os.Stat(dir); err != nil || !st.IsDir() {
					continue
				}
				wts, err := l.Git.WorktreeList(ctx, dir)
				if err != nil {
					aviso("No se pudieron listar los worktrees de %s (workspace %q): las arenas de ese repo pueden faltar.", repo, ws.Nombre)
					continue
				}
				for _, w := range wts {
					if w.Bare || limpieza.MismaRuta(w.Ruta, dir) || !limpieza.EsArena(w.Rama, w.Ruta) {
						continue
					}
					poner(ws, w.Ruta, repo, w.Rama)
				}
			}
		}
		// Carpetas con nombre de arena que no son (o ya no son) un worktree de git.
		carpetas, err := limpieza.CarpetasDeArena(ws.Raiz)
		if err != nil {
			aviso("No se pudo leer la raíz del workspace %q para buscar arenas anteriores.", ws.Nombre)
			continue
		}
		for _, c := range carpetas {
			poner(ws, c, "", "")
		}
	}
}

// BorrarHuerfano borra un huérfano por su id. El id se resuelve contra lo que se
// lista en este momento, de modo que la petición no aporta ninguna ruta ni
// nombre: solo elige entre lo que amnesia ya reconoció. Lo que amnesia no creó
// (las arenas) responde ErrHuerfanoNoBorrable y no se toca.
func (l *Limpieza) BorrarHuerfano(ctx context.Context, id string) (limpieza.Huerfano, error) {
	if l.Entornos == nil {
		return limpieza.Huerfano{}, fmt.Errorf("%w: sin gestor de entornos", ErrEntornosNoDisponibles)
	}
	var h limpieza.Huerfano
	hallado := false
	for _, x := range l.Huerfanos(ctx).Huerfanos {
		if x.ID == id {
			h, hallado = x, true
			break
		}
	}
	if !hallado {
		return limpieza.Huerfano{}, ErrHuerfanoNoExiste
	}
	if !h.Borrable || h.Origen != limpieza.OrigenAmnesia {
		return h, fmt.Errorf("%w: %s", ErrHuerfanoNoBorrable, h.Nombre)
	}
	switch h.Tipo {
	case limpieza.TipoEstado:
		// Un entorno compose apagado (down sin -v) ya no tiene contenedores pero
		// sí sus volúmenes, y nada más en amnesia los señala que esta carpeta: se
		// bajan antes de borrarla. Si no se pueden bajar (Docker caído) la carpeta
		// se queda y se puede reintentar; no se pierde el rastro de los datos.
		if hayOverrideCompose(h.Ruta) {
			if err := l.Entornos.bajarProyecto(ctx, h.Workspace, h.Nombre, false, true); err != nil {
				return h, err
			}
		}
		// La base de comparación (E3.6) vive en <slug>/base con su propio override y
		// su propio proyecto, y Barrer la apaga conservando sus volúmenes: también
		// se bajan aquí, o quedarían sin rastro en amnesia al borrar la carpeta.
		if hayOverrideCompose(filepath.Join(h.Ruta, carpetaBase)) {
			if err := l.Entornos.bajarProyecto(ctx, h.Workspace, h.Nombre+SufijoBase, false, true); err != nil {
				return h, err
			}
		}
		if err := l.Entornos.borrarCarpetaDeEstado(h.Ruta); err != nil {
			return h, err
		}
	case limpieza.TipoCompose:
		if l.Entornos.Docker == nil {
			return h, fmt.Errorf("%w: sin Docker", ErrEntornosNoDisponibles)
		}
		if err := l.Entornos.Docker.Down(ctx, docker.Orden{Proyecto: h.Nombre}, true); err != nil {
			return h, fmt.Errorf("no se pudo borrar el proyecto de Compose: %w", err)
		}
	default:
		return h, fmt.Errorf("%w: %s", ErrHuerfanoNoBorrable, h.Nombre)
	}
	l.log().Info("huérfano borrado", "tipo", h.Tipo, "workspace", h.Workspace, "nombre", h.Nombre)
	return h, nil
}

// hayOverrideCompose dice si la carpeta de estado de un entorno tiene el override
// de compose: señal de que el entorno fue de nivel compose y pudo dejar volúmenes.
func hayOverrideCompose(dir string) bool {
	st, err := os.Lstat(filepath.Join(dir, nivel.NombreOverride))
	return err == nil && st.Mode().IsRegular()
}

// borrarCarpetaDeEstado borra una carpeta de estado de entorno
// (<Dir>/<workspace>/<slug>) y devuelve el error si no puede. Comprueba que está
// exactamente dos niveles bajo Dir y que es una carpeta de verdad, no un enlace:
// nunca borra a través de un enlace ni fuera de lo que amnesia guarda.
func (e *Entornos) borrarCarpetaDeEstado(dir string) error {
	if dir == "" || e.Dir == "" {
		return errors.New("no hay carpeta de estado que borrar")
	}
	rel, err := filepath.Rel(e.Dir, dir)
	if err != nil || filepath.IsAbs(rel) {
		return errors.New("la carpeta no está en el estado de los entornos")
	}
	partes := strings.Split(rel, string(filepath.Separator))
	if len(partes) != 2 || partes[0] == "" || partes[1] == "" || partes[0] == ".." || partes[1] == ".." ||
		strings.HasPrefix(partes[0], ".") || strings.HasPrefix(partes[1], ".") {
		return errors.New("la carpeta no está en el estado de los entornos")
	}
	// Ni la carpeta del workspace ni la del entorno pueden ser enlaces: borrar a
	// través de uno se llevaría lo que hay al otro lado.
	if st, err := os.Lstat(filepath.Join(e.Dir, partes[0])); err != nil || !st.IsDir() {
		if err != nil && os.IsNotExist(err) {
			return nil
		}
		return errors.New("no es una carpeta de estado")
	}
	st, err := os.Lstat(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if !st.IsDir() {
		return errors.New("no es una carpeta de estado")
	}
	return os.RemoveAll(dir)
}
