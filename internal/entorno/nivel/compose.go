package nivel

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/antoniojosev/amnesia/internal/adapters/docker"
	"github.com/antoniojosev/amnesia/internal/archivos"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/entorno/contratos"
	"github.com/antoniojosev/amnesia/internal/entorno/manifiesto"
	"github.com/antoniojosev/amnesia/internal/entorno/readiness"
	"github.com/antoniojosev/amnesia/internal/integraciones"
)

// Nivel compose (E1.3): el entorno de un repo que trae un compose.yaml o
// un devcontainer.json, sobre Docker.
//
// El compose del repo no se toca ni se copia: amnesia le suma un archivo de
// fusión, generado fuera del repo, que (1) pone las etiquetas amnesia.tarjeta y
// amnesia.workspace en cada servicio, (2) republica los puertos en loopback con
// puertos de host propios del entorno y (3) suelta los container_name fijos. Con
// `-p amnesia-<workspace>-<slug>` dos entornos del mismo compose conviven. La
// red interna (redes, nombres de servicio, depends_on, expose) no se modifica:
// los servicios se siguen viendo por el mismo nombre dentro del proyecto.
//
// Un devcontainer.json con imagen o Dockerfile (sin compose) se traduce a un
// compose de un solo servicio, generado también fuera del repo, y pasa por el
// mismo camino: es el subconjunto de devcontainer que amnesia entiende sobre
// Docker (image, dockerFile/build, forwardPorts, postCreateCommand). No se usa
// la CLI oficial de devcontainers.
//
// Docker es recomendado, no requerido: sin Docker (o sin un Compose lo bastante
// nuevo) Arrancar devuelve un error que envuelve docker.ErrNoDisponible con el
// motivo, y Disponibilidad lo expresa como estado «no_disponible».

// Ritmo de la vigilancia de compose: cada vuelta lanza el CLI de docker, así que
// es más lenta que la del nivel proceso. Variables para que las pruebas no esperen.
var (
	intervaloComposeArranque = time.Second
	intervaloComposeListo    = 2 * time.Second
)

// ErrNivelCompose lo devuelve Arrancar cuando el manifiesto no es de nivel 2.
var ErrNivelCompose = errors.New("el manifiesto no es de nivel compose")

// ErrNoDisponible es docker.ErrNoDisponible: no hay Docker (o Compose) que
// sirva. docker.Motivo(err) da la frase para la persona.
var ErrNoDisponible = docker.ErrNoDisponible

// NombreOverride es el archivo con el que amnesia remapea los puertos de un
// compose, en la carpeta de estado del entorno: su presencia dice que el
// entorno fue de nivel compose.
const NombreOverride = nombreOverride

const (
	// nombreOverride y nombreDevcontainer son los archivos que amnesia genera en
	// la carpeta de estado del entorno (nunca en el repo).
	nombreOverride     = "compose.override.yaml"
	nombreDevcontainer = "devcontainer.compose.yaml"
	nombreLogCompose   = "compose.log"

	// servicioDevcontainer es el servicio del compose generado a partir de un
	// devcontainer.json con imagen o Dockerfile.
	servicioDevcontainer = "devcontainer"

	// maxProyecto acota el nombre de proyecto: los contenedores se llaman
	// <proyecto>-<servicio>-<n> y el nombre de host no pasa de 63.
	maxProyecto = 40

	// topeLogsCompose son las líneas de log de contenedores que se leen por vuelta.
	topeLogsCompose = 200
	// colaLogUp es lo que se lee del final del log de `up` para explicar un fallo.
	colaLogUp = 64 << 10
)

// PedidoCompose es lo que hace falta para arrancar un entorno de nivel compose.
type PedidoCompose struct {
	Workspace string
	// Tarjeta es el id de la tarjeta, el valor de la etiqueta amnesia.tarjeta.
	Tarjeta string
	// Slug es el nombre del entorno (nub-144), minúsculas.
	Slug string
	// Dueño es quien pide los puertos: amnesia/<workspace>/<tarjeta>.
	Dueño string
	// Repo es el nombre del repo; da nombre a la carpeta de trabajo del
	// devcontainer (/workspaces/<repo>). Vacío = el nombre de la carpeta.
	Repo string
	// Raiz es la carpeta del repo (el worktree de la tarjeta).
	Raiz string
	// Manifiesto es el efectivo del repo; debe ser de nivel compose.
	Manifiesto manifiesto.Manifiesto
	// Puertos reserva los puertos de host del entorno. Los reservados quedan a
	// nombre de Dueño: quien llama los libera al apagar o destruir el entorno.
	Puertos contratos.Puertos
	// Estado es la carpeta donde amnesia guarda lo que genera para este entorno
	// (override, compose del devcontainer, log). Se crea con permisos 0700.
	Estado string
	// Env son variables (secretos ya cargados) para la interpolación de Compose y
	// para los comandos de preparación, que las reciben por nombre (docker
	// compose exec -e CLAVE) sin que el valor viaje en los argumentos. Nunca se
	// registran.
	Env map[string]string
	// Log es el archivo donde va la salida de docker compose ("" = Estado/compose.log).
	Log string
	// AlCambiar se llama en cada cambio de estado, como en el nivel proceso.
	AlCambiar func(readiness.Resultado)
	// Sondas sustituye las comprobaciones de red (pruebas).
	Sondas *readiness.Sondas
	// Tope es lo que se espera a que esté listo una vez levantado (0 = el de readiness).
	Tope time.Duration
}

// Compose arranca entornos de nivel compose sobre un Motor de Docker Compose.
type Compose struct {
	dk docker.Motor
}

// NuevoCompose crea el nivel compose sobre un motor.
func NuevoCompose(dk docker.Motor) *Compose { return &Compose{dk: dk} }

// Disponibilidad dice si este host puede levantar entornos de nivel compose:
// Disponible (Docker y Compose utilizables) o NoDisponible con el motivo. Nunca
// es un error: es la respuesta normal de una máquina sin Docker.
func (c *Compose) Disponibilidad(ctx context.Context) readiness.Resultado {
	if err := c.dk.Disponible(ctx); err != nil {
		return resultadoNoDisponible(err)
	}
	return readiness.Resultado{Estado: readiness.Listo}
}

// EstadoDeError traduce el error de Arrancar a un estado «no_disponible» con su
// motivo si es de eso; ok=false si es otro error.
func EstadoDeError(err error) (readiness.Resultado, bool) {
	if !errors.Is(err, ErrNoDisponible) {
		return readiness.Resultado{}, false
	}
	return resultadoNoDisponible(err), true
}

func resultadoNoDisponible(err error) readiness.Resultado {
	m := docker.Motivo(err)
	if m == "" {
		m = "Docker no responde"
	}
	return readiness.Resultado{Estado: domain.EntornoNoDisponible, Motivo: m}
}

var (
	invalidoRe = regexp.MustCompile(`[^a-z0-9_-]+`)
	nombreRepo = regexp.MustCompile(`[^A-Za-z0-9._-]+`)
)

// NombreProyecto es el nombre del proyecto de Compose de un entorno:
// amnesia-<workspace>-<slug>, en la forma que Compose acepta. Si hubo que
// reescribir algo (mayúsculas, espacios) o no cabe, lleva al final una huella
// corta de los nombres originales para que dos entornos distintos no choquen.
func NombreProyecto(workspace, slug string) string {
	limpio := func(s string) string {
		s = invalidoRe.ReplaceAllString(strings.ToLower(s), "-")
		s = strings.Trim(s, "-_")
		if s == "" {
			s = "x"
		}
		return s
	}
	w, s := limpio(workspace), limpio(slug)
	n := "amnesia-" + w + "-" + s
	if w == workspace && s == slug && len(n) <= maxProyecto {
		return n
	}
	h := sha256.Sum256([]byte(workspace + "\x00" + slug))
	huella := hex.EncodeToString(h[:3])
	if len(n) > maxProyecto-7 {
		n = strings.TrimRight(n[:maxProyecto-7], "-_")
	}
	return n + "-" + huella
}

// armado es lo que sale de leer el manifiesto: qué archivos compose, qué
// servicios y qué puertos extra.
type armado struct {
	archivos  []string // rutas absolutas, antes del override
	compose   *manifiesto.Compose
	servicios []string
	extras    []puertoExtra
	// servicioDev es donde se corren los comandos de preparación.
	servicioDev string
	avisos      []string
}

// Arrancar levanta el entorno y empieza a vigilarlo. Devuelve en cuanto el
// override está escrito y los puertos reservados: `docker compose up` corre en
// segundo plano y el estado es Arrancando hasta que el servicio de la app esté
// listo o algo caiga (Esperar bloquea hasta entonces). La vigilancia no depende
// de ctx, que suele ser el de una petición ya terminada.
func (c *Compose) Arrancar(ctx context.Context, ped PedidoCompose) (*CorridaCompose, error) {
	m := ped.Manifiesto
	if m.Nivel != manifiesto.NivelCompose {
		return nil, ErrNivelCompose
	}
	if err := m.Validar(); err != nil {
		return nil, err
	}
	if err := ped.validar(); err != nil {
		return nil, err
	}
	// Docker primero: sin él no tiene sentido leer nada más, y el motivo es lo
	// que la persona necesita saber.
	if err := c.dk.Disponible(ctx); err != nil {
		if errors.Is(err, ErrNoDisponible) {
			return nil, err
		}
		return nil, fmt.Errorf("%w: %v", ErrNoDisponible, err)
	}

	if err := os.MkdirAll(ped.Estado, 0o700); err != nil {
		return nil, fmt.Errorf("carpeta de estado del entorno: %w", err)
	}
	ar, err := ped.armar()
	if err != nil {
		return nil, err
	}

	plan := planear(ar.compose, ar.extras, m.Datos)
	var hosts []int
	if n := plan.total(); n > 0 {
		hosts, err = ped.Puertos.Reservar(ctx, ped.Dueño, n, 0)
		if err != nil {
			return nil, fmt.Errorf("reservar puertos del entorno: %w", err)
		}
		if len(hosts) != n {
			soltar(ped.Puertos, ped.Dueño, hosts)
			return nil, fmt.Errorf("reservar puertos del entorno: se pidieron %d y llegaron %d", n, len(hosts))
		}
	}
	ov, err := plan.generar(ped.Tarjeta, ped.Workspace, hosts)
	if err != nil {
		soltar(ped.Puertos, ped.Dueño, hosts)
		return nil, err
	}
	rutaOverride := filepath.Join(ped.Estado, nombreOverride)
	if err := escribirPrivado(rutaOverride, ov.YAML); err != nil {
		soltar(ped.Puertos, ped.Dueño, hosts)
		return nil, fmt.Errorf("escribir el override: %w", err)
	}

	appHost := puertoDeApp(m.App, ov.Puertos)
	cfg := readiness.Config{Puerto: appHost, Tope: ped.Tope}
	if a := m.App; a != nil {
		cfg.Salud, cfg.ListoLog, cfg.Falla = a.Listo, a.ListoLog, a.Falla
	}
	if err := readiness.ValidarConfig(cfg); err != nil {
		soltar(ped.Puertos, ped.Dueño, hosts)
		return nil, fmt.Errorf("%w: %w", manifiesto.ErrInvalido, err)
	}
	sondas := readiness.SondasReales
	if ped.Sondas != nil {
		sondas = *ped.Sondas
	}

	proyecto := NombreProyecto(ped.Workspace, ped.Slug)
	log := ped.Log
	if log == "" {
		log = filepath.Join(ped.Estado, nombreLogCompose)
	}
	orden := docker.Orden{
		Dir: ped.Raiz, Proyecto: proyecto,
		Archivos: append(slices.Clone(ar.archivos), rutaOverride),
		Env:      envLista(ped.Env),
	}
	vctx, cancel := context.WithCancel(context.Background())
	cr := &CorridaCompose{
		seguimiento: nuevoSeguimiento(ped.AlCambiar),
		Proyecto:    proyecto,
		Puertos:     ov.Puertos,
		Datos:       ov.Datos,
		Avisos:      append(slices.Clone(ar.avisos), ov.Avisos...),
		Log:         log,
		Override:    rutaOverride,
		Compose: contratos.Compose{
			Archivos: orden.Archivos, Proyecto: proyecto, Servicios: ar.servicios,
		},
		dk: c.dk, orden: orden, cfg: cfg, sondas: sondas,
		servicios: ar.servicios, servicioDev: ar.servicioDev, preparar: m.Preparar,
		servicioApp: servicioDeApp(m.App, ov.Puertos, appHost),
		cancel:      cancel, fin: make(chan struct{}),
	}
	if appHost > 0 {
		cr.App = &domain.App{Puerto: appHost, URL: fmt.Sprintf("http://localhost:%d", appHost)}
	}
	cr.Avisos = append(cr.Avisos, avisosPreparar(m.Preparar)...)
	go cr.vigilar(vctx)
	return cr, nil
}

// soltar devuelve los puertos reservados si el reservador sabe soltar algunos
// sin tocar el resto de lo que el dueño tiene; si no, los deja a nombre del
// dueño (quien llama los libera con Liberar).
func soltar(p contratos.Puertos, dueño string, puertos []int) {
	if s, ok := p.(interface {
		Soltar(dueño string, puertos ...int)
	}); ok && len(puertos) > 0 {
		s.Soltar(dueño, puertos...)
	}
}

// entornoInterpolacion es el entorno con el que Compose resuelve las variables:
// el del proceso con las variables del pedido encima (como lo ve `docker compose`,
// que hereda el entorno del daemon de amnesia más Orden.Env).
func entornoInterpolacion(env map[string]string) map[string]string {
	out := map[string]string{}
	for _, e := range os.Environ() {
		if k, v, ok := strings.Cut(e, "="); ok && k != "" {
			out[k] = v
		}
	}
	maps.Copy(out, env)
	return out
}

// envLista pasa el mapa de variables a CLAVE=valor, ordenado. Una clave con «=»
// o vacía no es una variable: se descarta.
func envLista(env map[string]string) []string {
	claves := make([]string, 0, len(env))
	for k := range maps.Keys(env) {
		if k != "" && !strings.ContainsAny(k, "=\x00") {
			claves = append(claves, k)
		}
	}
	sort.Strings(claves)
	out := make([]string, len(claves))
	for i, k := range claves {
		out[i] = k + "=" + env[k]
	}
	return out
}

func (ped PedidoCompose) validar() error {
	switch {
	case ped.Workspace == "" || ped.Tarjeta == "" || ped.Slug == "":
		return errors.New("nivel compose: faltan el workspace, la tarjeta o el slug")
	case ped.Raiz == "":
		return errors.New("nivel compose: falta la carpeta del repo")
	case ped.Estado == "":
		return errors.New("nivel compose: falta la carpeta de estado del entorno")
	case ped.Dueño == "":
		return errors.New("nivel compose: falta el dueño de los puertos")
	case ped.Puertos == nil:
		return errors.New("nivel compose: falta el reservador de puertos")
	}
	return nil
}

// armar lee el manifiesto y decide los archivos compose, los servicios que se
// levantan y los puertos extra. Con un devcontainer.json de imagen o Dockerfile,
// genera el compose de un servicio.
func (ped PedidoCompose) armar() (armado, error) {
	m := ped.Manifiesto
	raiz := archivos.Raiz{Dir: ped.Raiz, Tipo: archivos.TipoRepo, SoloLectura: true}
	abs := func(rel string) (string, error) {
		a, _, err := raiz.RutaSegura(filepath.ToSlash(rel))
		if err != nil {
			return "", fmt.Errorf("%w: %s: %w", manifiesto.ErrInvalido, rel, err)
		}
		return a, nil
	}

	var ar armado
	var dc *manifiesto.Devcontainer
	if m.Devcontainer != "" {
		d, avisos, err := manifiesto.LeerDevcontainer(ped.Raiz, m.Devcontainer)
		if err != nil {
			return ar, fmt.Errorf("%w: devcontainer: %w", manifiesto.ErrInvalido, err)
		}
		dc = d
		ar.avisos = append(ar.avisos, avisos...)
	}
	rels := []string(m.Compose)
	if len(rels) == 0 && dc != nil {
		rels = dc.Compose
	}
	appServicio := ""
	if m.App != nil {
		appServicio = m.App.Servicio
	}

	if len(rels) > 0 {
		cmp, err := manifiesto.LeerComposeEnv(ped.Raiz, rels, entornoInterpolacion(ped.Env))
		if err != nil {
			return ar, fmt.Errorf("%w: compose: %w", manifiesto.ErrInvalido, err)
		}
		ar.compose = cmp
		for _, r := range rels {
			a, err := abs(r)
			if err != nil {
				return ar, err
			}
			ar.archivos = append(ar.archivos, a)
		}
		existe := func(n string) bool {
			return tieneServicio(cmp.Servicios, n)
		}
		if dc != nil {
			ar.servicioDev = dc.Servicio
			if len(dc.Servicios) > 0 {
				ar.servicios = slices.Clone(dc.Servicios)
				if dc.Servicio != "" && !slices.Contains(ar.servicios, dc.Servicio) {
					ar.servicios = append(ar.servicios, dc.Servicio)
				}
			}
		}
		if ar.servicioDev == "" {
			ar.servicioDev = appServicio
		}
		for _, s := range append(slices.Clone(ar.servicios), ar.servicioDev) {
			if s != "" && !existe(s) {
				return ar, fmt.Errorf("%w: el servicio %s no existe en el compose", manifiesto.ErrInvalido, s)
			}
		}
		// forwardPorts: puertos del contenedor de desarrollo (o del servicio que
		// nombran) que el compose quizá no publica.
		for _, p := range m.Puertos {
			serv := servicioDeForward(dc, p)
			if serv == "" {
				serv = appServicio
			}
			if serv == "" || !existe(serv) {
				ar.avisos = append(ar.avisos, fmt.Sprintf("El puerto %d del manifiesto no dice a qué servicio pertenece y no se publica.", p))
				continue
			}
			ar.extras = append(ar.extras, puertoExtra{serv, p})
		}
		return ar, nil
	}

	if dc == nil || (dc.Imagen == "" && dc.Dockerfile == "") {
		return ar, fmt.Errorf("%w: el nivel 2 necesita compose, o un devcontainer con image o dockerFile", manifiesto.ErrInvalido)
	}
	// Devcontainer de un solo contenedor: se traduce a un compose generado.
	sv := manifiesto.ServicioCompose{Nombre: servicioDevcontainer, Imagen: dc.Imagen, Build: dc.Dockerfile != ""}
	for _, p := range m.Puertos {
		sv.Puertos = append(sv.Puertos, manifiesto.Puerto{Interno: p})
	}
	ar.compose = &manifiesto.Compose{Servicios: []manifiesto.ServicioCompose{sv}}
	ar.servicioDev = servicioDevcontainer

	servicio := map[string]any{
		"command":     []string{"sleep", "infinity"},
		"working_dir": "/workspaces/" + ped.nombreRepo(),
		"volumes": []any{map[string]any{
			"type": "bind", "source": ped.Raiz, "target": "/workspaces/" + ped.nombreRepo(),
		}},
	}
	if dc.Dockerfile != "" {
		ctxDir, err := abs(dc.Contexto)
		if err != nil {
			return ar, err
		}
		df, err := abs(dc.Dockerfile)
		if err != nil {
			return ar, err
		}
		servicio["build"] = map[string]any{"context": ctxDir, "dockerfile": df}
		if dc.Imagen != "" {
			servicio["image"] = dc.Imagen
		}
	} else {
		servicio["image"] = dc.Imagen
	}
	b, err := yaml.Marshal(map[string]any{"services": map[string]any{servicioDevcontainer: servicio}})
	if err != nil {
		return ar, err
	}
	base := filepath.Join(ped.Estado, nombreDevcontainer)
	if err := escribirPrivado(base, append([]byte("# Generado por amnesia a partir de devcontainer.json; no se edita.\n"), b...)); err != nil {
		return ar, fmt.Errorf("escribir el compose del devcontainer: %w", err)
	}
	ar.archivos = []string{base}
	return ar, nil
}

// nombreRepo es el nombre de la carpeta de trabajo dentro del contenedor.
func (ped PedidoCompose) nombreRepo() string {
	n := ped.Repo
	if n == "" {
		n = filepath.Base(ped.Raiz)
	}
	n = strings.Trim(nombreRepo.ReplaceAllString(n, "-"), ".-")
	if n == "" {
		n = "repo"
	}
	return n
}

// servicioDeForward dice a qué servicio pertenece un forwardPorts: el que nombra
// («db:5432») y, si no, el servicio de desarrollo del devcontainer.
func servicioDeForward(dc *manifiesto.Devcontainer, puerto int) string {
	if dc == nil {
		return ""
	}
	for _, p := range dc.Puertos {
		if p.Puerto == puerto && p.Servicio != "" {
			return p.Servicio
		}
	}
	return dc.Servicio
}

func tieneServicio(l []manifiesto.ServicioCompose, nombre string) bool {
	for _, s := range l {
		if s.Nombre == nombre {
			return true
		}
	}
	return false
}

// puertoDeApp es el puerto de host de la app: el publicado para el servicio y el
// puerto interno que dice el manifiesto (0 = no hay app con URL).
func puertoDeApp(a *manifiesto.App, puertos []PuertoServicio) int {
	if a == nil {
		return 0
	}
	interno := a.PuertoInterno
	if interno == 0 {
		interno = a.Puerto
	}
	for _, p := range puertos {
		if p.Protocolo != "tcp" || (a.Servicio != "" && p.Servicio != a.Servicio) {
			continue
		}
		if interno == 0 && a.Servicio == "" {
			return 0
		}
		if interno == 0 || p.Interno == interno {
			return p.Publicado
		}
	}
	return 0
}

// servicioDeApp es el servicio al que pertenece el puerto de la app ("" si no hay).
func servicioDeApp(a *manifiesto.App, puertos []PuertoServicio, host int) string {
	if host == 0 {
		if a != nil {
			return a.Servicio
		}
		return ""
	}
	for _, p := range puertos {
		if p.Publicado == host {
			return p.Servicio
		}
	}
	return ""
}

var shellRe = regexp.MustCompile("&&|\\|\\||[;|<>`]|\\$\\(")

// avisosPreparar avisa de los comandos de preparación que parecen necesitar un
// intérprete: se ejecutan como los demás comandos del manifiesto, sin shell.
func avisosPreparar(preparar []string) []string {
	var out []string
	for i, p := range preparar {
		if shellRe.MatchString(p) {
			out = append(out, fmt.Sprintf("El comando de preparación %d usa operadores de shell (&&, |, ;…) y se ejecuta sin intérprete; si los necesita, escríbelo como sh -c '…'.", i+1))
		}
	}
	return out
}

// escribirPrivado escribe un archivo entero o no lo toca, con permisos 0600.
func escribirPrivado(ruta string, datos []byte) error {
	dir := filepath.Dir(ruta)
	f, err := os.CreateTemp(dir, ".gen-*.tmp")
	if err != nil {
		return err
	}
	ok := false
	defer func() {
		if !ok {
			f.Close()
			os.Remove(f.Name())
		}
	}()
	if err := f.Chmod(0o600); err != nil {
		return err
	}
	if _, err := f.Write(datos); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(f.Name(), ruta); err != nil {
		return err
	}
	ok = true
	return nil
}

// CorridaCompose es un entorno de nivel compose en marcha.
type CorridaCompose struct {
	*seguimiento

	// Proyecto es el nombre de proyecto de Compose (amnesia-<ws>-<slug>).
	Proyecto string
	// Puertos son los puertos publicados en loopback, con su puerto de host.
	Puertos []PuertoServicio
	// App es el puerto principal (nil si el compose no publica ninguno).
	App *domain.App
	// Datos es el servicio de datos reconocido por su imagen (nil si no hay).
	Datos *DatosCompose
	// Avisos son frases para la persona sobre lo que se tuvo que ajustar.
	Avisos []string
	// Log es el archivo con la salida de docker compose.
	Log string
	// Override es el archivo de fusión generado.
	Override string
	// Compose describe el proyecto con el tipo del contrato Ejecutar.
	Compose contratos.Compose

	dk          docker.Motor
	orden       docker.Orden
	cfg         readiness.Config
	sondas      readiness.Sondas
	servicios   []string
	servicioDev string
	servicioApp string
	preparar    []string
	cancel      context.CancelFunc
	fin         chan struct{} // se cierra cuando termina la vigilancia

	// mpar serializa Parar y Destruir.
	mpar      sync.Mutex
	bajado    bool
	destruido bool
	desdeUp   time.Time
}

// Si el entorno cae (Esperar devuelve «caido»), los contenedores que quedaron
// siguen ahí: quien llama los baja con Parar o Destruir.
//
// Parar detiene la vigilancia y baja el proyecto (`docker compose down`): los
// contenedores y la red se borran, los volúmenes se conservan. Es idempotente
// una vez bajado; si Docker falla no se da por parado y se puede reintentar.
func (c *CorridaCompose) Parar(ctx context.Context) error { return c.bajar(ctx, false) }

// Destruir baja el proyecto y borra también sus volúmenes con nombre: los datos
// del entorno. Solo borra lo que el proyecto de este entorno creó.
func (c *CorridaCompose) Destruir(ctx context.Context) error { return c.bajar(ctx, true) }

func (c *CorridaCompose) bajar(ctx context.Context, volumenes bool) error {
	c.mpar.Lock()
	defer c.mpar.Unlock()
	if (c.bajado && !volumenes) || c.destruido {
		return nil
	}
	c.cancel()
	<-c.fin
	log, cerrar := abrirLog(c.Log)
	defer cerrar()
	o := c.orden
	o.Salida = log
	// Si los archivos que generamos ya no están, se baja por el nombre del
	// proyecto: Compose encuentra los contenedores por sus etiquetas.
	for _, a := range o.Archivos {
		if _, err := os.Stat(a); err != nil {
			o.Archivos = nil
			break
		}
	}
	if err := c.dk.Down(ctx, o, volumenes); err != nil {
		return err
	}
	c.bajado = true
	c.destruido = c.destruido || volumenes
	c.cambiar(readiness.Resultado{Estado: domain.EntornoApagado})
	return nil
}

// abrirLog abre el log en modo añadir (0600); si no se puede, descarta la salida.
func abrirLog(ruta string) (io.Writer, func()) {
	f, err := os.OpenFile(ruta, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return io.Discard, func() {}
	}
	return f, func() { f.Close() }
}

// vigilar levanta el proyecto y lo vigila hasta que cae o se llama a Parar.
func (c *CorridaCompose) vigilar(ctx context.Context) {
	defer close(c.fin)
	if motivo := c.subir(ctx); motivo != "" {
		if ctx.Err() == nil {
			c.cambiar(readiness.Resultado{Estado: readiness.Caido, Motivo: motivo})
		}
		return
	}
	// Un puerto publicado por Docker acepta conexiones desde que el contenedor
	// existe, aunque la app de dentro aún no escuche: mientras el servicio de la
	// app no esté corriendo y sano (healthcheck, si lo tiene), ni el puerto ni la
	// ruta de salud cuentan.
	var sano atomic.Bool
	sondas := c.sondas
	if sondas.Puerto == nil {
		sondas.Puerto = readiness.SondasReales.Puerto
	}
	if sondas.Salud == nil {
		sondas.Salud = readiness.SondasReales.Salud
	}
	puerto, salud := sondas.Puerto, sondas.Salud
	sondas.Puerto = func(ctx context.Context, p int) bool { return sano.Load() && puerto(ctx, p) }
	sondas.Salud = func(ctx context.Context, p int, ruta string) bool { return sano.Load() && salud(ctx, p, ruta) }
	vig, err := readiness.NuevoVigilante(c.cfg, sondas)
	if err != nil { // la configuración ya se validó en Arrancar
		c.cambiar(readiness.Resultado{Estado: readiness.Caido, Motivo: "configuración de readiness inválida"})
		return
	}
	leerFalla := c.cfg.Falla != ""
	fallos := 0
	intervalo := intervaloComposeArranque
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(intervalo):
		}
		sv, err := c.dk.PS(ctx, c.orden)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			// Docker ocupado un instante no es una caída: se salta la vuelta y
			// solo se cae tras varias seguidas. El error no se cita.
			fallos++
			if fallos >= maxFallosEstado {
				c.cambiar(vig.Abandonar("no se pudo comprobar el estado de los contenedores"))
				return
			}
			continue
		}
		fallos = 0
		vivo, motivo := estadoServicios(sv, c.servicioApp)
		sano.Store(appSana(sv, c.servicioApp))

		var texto string
		if vig.Estado().Estado != readiness.Listo || leerFalla {
			t, err := c.dk.Logs(ctx, c.orden, c.desdeUp, topeLogsCompose)
			if err == nil {
				texto = t
			}
		}
		if ctx.Err() != nil {
			return
		}
		if !vivo {
			// Un patrón de fallo en el log explica mejor la caída que el código de salida.
			if m := motivoDeLog(texto, c.cfg.Falla); m != "" {
				motivo = "el log coincide con «" + m + "»"
			}
			c.cambiar(vig.Abandonar(motivo))
			return
		}
		r := vig.Paso(ctx, readiness.Observacion{Vivo: true, Log: texto})
		c.cambiar(r)
		if vig.Terminal() {
			return
		}
		if r.Estado == readiness.Listo {
			intervalo = intervaloComposeListo
		}
	}
}

// subir ejecuta `up -d` y, si los contenedores del servicio de desarrollo se
// acaban de crear, los comandos de preparación. Devuelve el motivo si falla.
func (c *CorridaCompose) subir(ctx context.Context) string {
	log, cerrar := abrirLog(c.Log)
	defer cerrar()
	o := c.orden
	o.Salida = log

	creado := true
	if previos, err := c.dk.PS(ctx, o); err == nil && c.servicioDev != "" {
		for _, s := range previos {
			if s.Servicio == c.servicioDev {
				creado = false
			}
		}
	}
	c.desdeUp = time.Now()
	// El log se comparte entre corridas (se abre en modo añadir): el motivo de un
	// fallo se busca solo en lo que escribió este `up`, no en el de una corrida anterior.
	desde := tamañoArchivo(c.Log)
	if err := c.dk.Up(ctx, o, c.servicios); err != nil {
		if ctx.Err() != nil {
			return "cancelado"
		}
		return motivoUp(c.Log, desde)
	}
	if creado && c.servicioDev != "" {
		for i, linea := range c.preparar {
			args, err := integraciones.Dividir(linea)
			if err != nil || len(args) == 0 {
				return fmt.Sprintf("el comando de preparación %d no es válido", i+1)
			}
			if err := c.dk.Exec(ctx, o, c.servicioDev, args); err != nil {
				if ctx.Err() != nil {
					return "cancelado"
				}
				return fmt.Sprintf("el comando de preparación %d falló (el detalle está en el log del entorno)", i+1)
			}
		}
	}
	return ""
}

// motivoUp explica por qué falló `up` mirando el final del log desde el
// desplazamiento dado (lo que ya había antes de este `up` no cuenta): si
// coincide con un patrón de fallo conocido (puerto en uso, falta un módulo…) lo
// nombra.
func motivoUp(ruta string, desde int64) string {
	base := "docker compose up falló"
	if m := motivoDeLog(colaDeArchivo(ruta, desde, colaLogUp), ""); m != "" {
		return base + ": " + m
	}
	return base + " (el detalle está en el log del entorno)"
}

// tamañoArchivo es el tamaño de un archivo (0 si no existe).
func tamañoArchivo(ruta string) int64 {
	if fi, err := os.Stat(ruta); err == nil {
		return fi.Size()
	}
	return 0
}

// colaDeArchivo lee el final de un archivo a partir del desplazamiento desde,
// hasta n bytes ("" si no se puede).
func colaDeArchivo(ruta string, desde, n int64) string {
	f, err := os.Open(ruta)
	if err != nil {
		return ""
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return ""
	}
	inicio := max(desde, fi.Size()-n, 0)
	if inicio > fi.Size() { // el archivo se truncó: nada de lo anterior vale
		inicio = 0
	}
	if _, err := f.Seek(inicio, io.SeekStart); err != nil {
		return ""
	}
	var b bytes.Buffer
	_, _ = io.Copy(&b, io.LimitReader(f, n))
	return b.String()
}

// motivoDeLog devuelve el nombre del primer patrón de fallo (los base de
// readiness y el de la persona) que aparece en el texto, sin citar la línea.
func motivoDeLog(texto, falla string) string {
	if texto == "" {
		return ""
	}
	if falla != "" {
		if re, err := regexp.Compile(falla); err == nil && re.MatchString(texto) {
			return "el patrón de fallo del manifiesto"
		}
	}
	for _, p := range readiness.FalloBase {
		if regexp.MustCompile(p.Expr).MatchString(texto) {
			return p.Nombre
		}
	}
	return ""
}

// appSana dice si el servicio de la app está corriendo y, si define un
// healthcheck, sano. Sin servicio de app conocido no hay nada que esperar.
func appSana(sv []docker.ServicioEstado, app string) bool {
	if app == "" {
		return true
	}
	for _, s := range sv {
		if s.Servicio == app {
			return s.Estado == "running" && (s.Salud == "" || s.Salud == "healthy")
		}
	}
	return false
}

// estadoServicios dice si el proyecto sigue en pie y, si no, por qué. Un servicio
// que terminó con 0 es normal (una migración, una carga de datos) salvo que sea
// la app; uno que terminó con error, o murió, tumba el entorno.
func estadoServicios(sv []docker.ServicioEstado, app string) (bool, string) {
	if len(sv) == 0 {
		return false, "no queda ningún contenedor del entorno"
	}
	for _, s := range sv {
		switch s.Estado {
		case "dead":
			return false, fmt.Sprintf("el servicio %s murió", s.Servicio)
		case "exited":
			if s.Salida != 0 {
				return false, fmt.Sprintf("el servicio %s terminó con código %d", s.Servicio, s.Salida)
			}
			if s.Servicio == app {
				return false, fmt.Sprintf("el servicio %s terminó", s.Servicio)
			}
		}
	}
	return true, ""
}
