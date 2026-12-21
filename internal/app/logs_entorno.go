package app

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/antoniojosev/amnesia/internal/adapters/docker"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/entorno/logs"
	puertosentorno "github.com/antoniojosev/amnesia/internal/entorno/puertos"
)

// ErrLogsPeticion es una petición de logs que no sirve (nivel desconocido,
// consulta vacía). Es un error de quien pide.
var ErrLogsPeticion = errors.New("petición de logs inválida")

// ContenedoresLogs es lo que los logs unificados necesitan de Docker:
// *docker.Cliente lo cumple.
type ContenedoresLogs interface {
	Contenedores(ctx context.Context, etiquetas ...string) ([]docker.Contenedor, error)
	Logs(ctx context.Context, id string, o docker.OpcionesLogs) (io.ReadCloser, error)
}

// LogsEntorno son los logs unificados del entorno de una tarjeta (E2.1): los
// archivos de log de lo que amnesia lanza (proceso, compose, receta), el log de
// los contenedores con la etiqueta de la tarjeta y un anillo en memoria con lo
// último de todo, con lectura filtrada, seguimiento en vivo y búsqueda.
//
// Cada miembro es un nombre: el del entorno lanzado (el slug) para su archivo, y
// el del contenedor para Docker. De un proceso que la persona lanzó a mano en su
// terminal amnesia no puede leer la salida (no la tiene): solo se ve lo que
// amnesia lanza y los contenedores.
//
// Seguridad: los archivos salen siempre de la carpeta de estado del entorno
// (<Dir>/<workspace>/<slug>, 0700, que crea amnesia), comprobada sin symlinks
// que escapen; nunca de una ruta que venga de una petición ni del registro de
// eventos. Los contenedores salen de la etiqueta amnesia.tarjeta, y su id se
// valida antes de ir a una ruta de la API de Docker. Lo que llega de fuera
// (miembro, nivel, texto) solo filtra o se compara. Las líneas son lo que las
// apps imprimen: amnesia no las registra en su propio log.
type LogsEntorno struct {
	// Trabajo da tarjetas y workspaces.
	Trabajo *Trabajo
	// Entornos da el estado vivo (nombres de lo lanzado). Puede ser nil.
	Entornos *Entornos
	// Dir es la carpeta de estado de los entornos (vacía: la de Entornos). Sin
	// carpeta no hay logs de archivo, solo los de Docker.
	Dir string
	// Docker lista y sigue contenedores (nil = se busca el socket de Docker en
	// cada consulta; sin Docker simplemente no hay contenedores).
	Docker ContenedoresLogs
	// Config ajusta las colecciones (anillo, sondeo, reposo). Docker se ignora: lo pone esta clase.
	Config logs.Config

	mu      sync.Mutex
	cols    map[string]*logs.Coleccion
	cerrado bool
}

func (l *LogsEntorno) dir() string {
	if l.Dir != "" {
		return l.Dir
	}
	if l.Entornos != nil {
		return l.Entornos.Dir
	}
	return ""
}

// Cerrar detiene el seguimiento de todas las colecciones.
func (l *LogsEntorno) Cerrar() {
	l.mu.Lock()
	l.cerrado = true
	cs := make([]*logs.Coleccion, 0, len(l.cols))
	for _, c := range l.cols {
		cs = append(cs, c)
	}
	l.cols = nil
	l.mu.Unlock()
	for _, c := range cs {
		c.Cerrar()
	}
}

// Olvidar suelta lo que se guardaba en memoria de los logs de una tarjeta (tras
// destruir su entorno, que borró los archivos).
func (l *LogsEntorno) Olvidar(tablero, tarjeta string) {
	clave := claveEntorno(tablero, tarjeta)
	l.mu.Lock()
	c := l.cols[clave]
	delete(l.cols, clave)
	l.mu.Unlock()
	if c != nil {
		c.Cerrar()
	}
}

// viaDocker hace que cada seguimiento de contenedor busque el socket cuando lo
// necesita (Docker puede aparecer después de arrancar el daemon).
type viaDocker struct{ l *LogsEntorno }

func (v viaDocker) Logs(ctx context.Context, id string, o docker.OpcionesLogs) (io.ReadCloser, error) {
	d, err := v.l.docker()
	if err != nil {
		return nil, err
	}
	return d.Logs(ctx, id, o)
}

func (l *LogsEntorno) docker() (ContenedoresLogs, error) {
	if l.Docker != nil {
		return l.Docker, nil
	}
	return docker.Nuevo("")
}

// coleccion devuelve la colección de la tarjeta (la crea si no hay o se cerró
// por reposo) puesta al día con sus fuentes de ahora.
func (l *LogsEntorno) coleccion(ctx context.Context, tablero, tarjeta string) (*logs.Coleccion, []string, error) {
	tj, err := l.Trabajo.Svc.Tarjeta(tablero, tarjeta)
	if err != nil {
		return nil, nil, err
	}
	fuentes, avisos := l.fuentes(ctx, tablero, tj)
	clave := claveEntorno(tablero, tj.ID)
	l.mu.Lock()
	if l.cerrado {
		l.mu.Unlock()
		return nil, nil, ErrEntornosNoDisponibles
	}
	c := l.cols[clave]
	if c == nil || c.Cerrada() {
		cfg := l.Config
		cfg.Docker = viaDocker{l}
		var nueva *logs.Coleccion
		cfg.AlCerrar = func() {
			l.mu.Lock()
			defer l.mu.Unlock()
			if l.cols[clave] == nueva {
				delete(l.cols, clave)
			}
		}
		nueva = logs.Nueva(cfg)
		if l.cols == nil {
			l.cols = map[string]*logs.Coleccion{}
		}
		l.cols[clave] = nueva
		c = nueva
	}
	l.mu.Unlock()
	c.Actualizar(fuentes)
	return c, avisos, nil
}

// fuentes arma de dónde se leen los logs de la tarjeta ahora: sus archivos de
// log y sus contenedores. Los avisos dicen, en frases para la persona, lo que no
// se pudo ver.
func (l *LogsEntorno) fuentes(ctx context.Context, tablero string, tj domain.Tarjeta) ([]logs.Fuente, []string) {
	en := tj.Entorno
	if l.Entornos != nil {
		en = l.Entornos.superponer(tablero, tj.ID, en)
	}
	var fuentes []logs.Fuente
	var avisos []string
	fuentes = append(fuentes, l.archivos(tablero, tj)...)

	conCompose := slices.ContainsFunc(en.Lanzados, func(x domain.Lanzado) bool { return x.Tipo == "compose" })
	d, err := l.docker()
	if err == nil {
		var cs []docker.Contenedor
		if cs, err = d.Contenedores(ctx, docker.EtiquetaTarjeta+"="+tj.ID); err == nil {
			for _, c := range cs {
				fuentes = append(fuentes, logs.Fuente{Nombre: c.Nombre(), Tipo: domain.MiembroContenedor, Contenedor: c.ID})
			}
		}
	}
	if err != nil && conCompose { // sin Docker y sin compose no hay nada que avisar
		avisos = append(avisos, "No se pudo leer el log de los contenedores: "+motivoDocker(err))
	}
	return fuentes, avisos
}

// archivos lista los *.log de la carpeta de estado del entorno de la tarjeta. El
// log de proceso lleva el slug de la tarjeta; el resto, el nombre del archivo.
func (l *LogsEntorno) archivos(tablero string, tj domain.Tarjeta) []logs.Fuente {
	raiz := l.dir()
	ws, ok := l.Trabajo.Workspace(tablero)
	slug := strings.ToLower(tj.ID)
	if raiz == "" || !ok || !puertosentorno.SlugValido(slug) {
		return nil
	}
	dir := filepath.Join(raiz, carpetaSegura(ws.Nombre), slug)
	if !dentroDe(raiz, dir) {
		return nil
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []logs.Fuente
	for _, e := range ents {
		nombre := e.Name()
		if !e.Type().IsRegular() || !strings.HasSuffix(nombre, ".log") {
			continue // symlinks y carpetas no se siguen
		}
		ruta := filepath.Join(dir, nombre)
		f := logs.Fuente{Nombre: strings.TrimSuffix(nombre, ".log"), Tipo: "archivo", Archivo: ruta}
		switch f.Nombre {
		case "proceso", "compose", "receta":
			f.Tipo = f.Nombre
		}
		// El nombre depende solo del archivo, nunca del estado del entorno: si
		// cambiara al apagarlo, la fuente se tomaría por otra y su historial
		// volvería a entrar al anillo como líneas nuevas.
		if f.Nombre == "proceso" {
			f.Nombre = slug
		}
		out = append(out, f)
	}
	return out
}

// dentroDe dice si ruta, con los symlinks resueltos, queda dentro de raiz.
func dentroDe(raiz, ruta string) bool {
	r, err := filepath.EvalSymlinks(raiz)
	if err != nil {
		return false
	}
	p, err := filepath.EvalSymlinks(ruta)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(r, p)
	return err == nil && rel != "." && !strings.HasPrefix(rel, "..") && !filepath.IsAbs(rel)
}

// ------------------------------------------------------------------ consultas

// RespuestaLogs es la lectura de los logs de un entorno.
type RespuestaLogs struct {
	Miembros []logs.Miembro `json:"miembros"`
	Lineas   []logs.Linea   `json:"lineas"`
	// Ultimo es el Seq de la última línea del anillo: pasar como «desde» da la siguiente tanda.
	Ultimo uint64 `json:"ultimo"`
	// Primero es el Seq de la línea más vieja que conserva el anillo (se omite si no hay ninguna).
	Primero uint64 `json:"primero,omitempty"`
	// Hueco es verdadero cuando se pidió «desde» un Seq y el anillo ya había
	// descartado líneas posteriores: faltan líneas entre «desde» y la primera de «lineas».
	Hueco bool `json:"hueco,omitempty"`
	// Avisos dice qué no se pudo ver en este host.
	Avisos []string `json:"avisos,omitempty"`
}

// Leer devuelve las últimas limite líneas que pasan el filtro (desde == 0) o las
// posteriores al Seq dado.
func (l *LogsEntorno) Leer(ctx context.Context, tablero, tarjeta string, f logs.Filtro, desde uint64, limite int) (RespuestaLogs, error) {
	if !f.Valido() {
		return RespuestaLogs{}, ErrLogsPeticion
	}
	c, avisos, err := l.coleccion(ctx, tablero, tarjeta)
	if err != nil {
		return RespuestaLogs{}, err
	}
	lectura := c.LeerTanda(f, desde, limite)
	if lectura.Lineas == nil {
		lectura.Lineas = []logs.Linea{}
	}
	return RespuestaLogs{
		Miembros: c.Miembros(), Lineas: lectura.Lineas, Ultimo: lectura.Ultimo,
		Primero: lectura.Primero, Hueco: lectura.Hueco, Avisos: avisos,
	}, nil
}

// Buscar busca texto literal en los logs del entorno (los archivos enteros; los
// contenedores, en lo que hay en memoria).
func (l *LogsEntorno) Buscar(ctx context.Context, tablero, tarjeta string, q logs.Consulta) (logs.Resultado, error) {
	c, _, err := l.coleccion(ctx, tablero, tarjeta)
	if err != nil {
		return logs.Resultado{}, err
	}
	res, err := c.Buscar(ctx, q)
	if errors.Is(err, logs.ErrConsulta) {
		return res, ErrLogsPeticion
	}
	return res, err
}

// FlujoLogs es el seguimiento en vivo de los logs de un entorno.
type FlujoLogs struct {
	// Inicial son los miembros, la cola y los avisos de partida.
	Inicial RespuestaLogs
	// Lineas trae lo nuevo que pasa el filtro.
	Lineas *logs.Suscripcion

	l                *LogsEntorno
	tablero, tarjeta string
	cancelar         func()
	ultimos          []logs.Miembro
}

// Cerrar libera la suscripción.
func (f *FlujoLogs) Cerrar() { f.cancelar() }

// Refrescar pone al día las fuentes (aparece un contenedor, se crea un archivo)
// y devuelve los miembros solo si cambiaron desde la última vez.
func (f *FlujoLogs) Refrescar(ctx context.Context) ([]logs.Miembro, bool) {
	c, _, err := f.l.coleccion(ctx, f.tablero, f.tarjeta)
	if err != nil {
		return nil, false
	}
	ms := c.Miembros()
	if reflect.DeepEqual(ms, f.ultimos) {
		return nil, false
	}
	f.ultimos = ms
	return ms, true
}

// Seguir devuelve la cola actual y un canal con lo nuevo, sin huecos ni repetidos.
func (l *LogsEntorno) Seguir(ctx context.Context, tablero, tarjeta string, f logs.Filtro, cola int) (*FlujoLogs, error) {
	if !f.Valido() {
		return nil, ErrLogsPeticion
	}
	c, avisos, err := l.coleccion(ctx, tablero, tarjeta)
	if err != nil {
		return nil, err
	}
	sub, cancelar, lineas, ultimo := c.SuscribirYLeer(f, cola)
	if lineas == nil {
		lineas = []logs.Linea{}
	}
	ms := c.Miembros()
	return &FlujoLogs{
		Inicial: RespuestaLogs{Miembros: ms, Lineas: lineas, Ultimo: ultimo, Avisos: avisos},
		Lineas:  sub, l: l, tablero: tablero, tarjeta: tarjeta, cancelar: cancelar, ultimos: ms,
	}, nil
}

// PasoRefresco es cada cuánto el seguimiento en vivo busca fuentes nuevas.
const PasoRefresco = 2 * time.Second
