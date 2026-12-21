// Package trapline es el adaptador de primera mano del contrato Errores sobre
// trapline (https://github.com/antoniojosev/trapline), la herramienta de errores
// self-hosted de un solo binario.
//
// amnesia no importa código de trapline: lo lanza como subproceso
// (`trapline serve -addr -db -origin`, los tres flags estables) a través del
// contrato Ejecutar, con su base en <home>/trapline, y habla con él por HTTP
// con las pocas llamadas de su guía para embeberlo: setup, tokens, proyectos y
// errores sin resolver.
//
// Es opcional y degrada bien: sin el binario, Disponibilidad lo dice y explica
// cómo instalarlo; el resto del entorno no se entera.
//
// Seguridad:
//   - El servidor escucha solo en 127.0.0.1.
//   - Las credenciales (la clave del administrador, el bootstrap_token y el
//     token con que se opera) viven en <home>/trapline/acceso.json con permisos
//     0600; nunca se loguean ni se citan en un error.
//   - El comando que se lanza es el binario con los tres flags; nada que venga
//     de una petición forma parte de él.
package trapline

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/entorno/contratos"
)

// Dueño es el dueño con que se lanza el servidor ante Ejecutar. No tiene la
// forma amnesia/<workspace>/<tarjeta>: no es de ninguna tarjeta y comparte el
// entorno mínimo.
const Dueño = "amnesia/trapline"

// NombreUnidad es el nombre de la unidad del servidor en Ejecutar.
const NombreUnidad = "trapline"

// MaxUltimos es cuántos errores recientes se devuelven en el resumen.
const MaxUltimos = 5

// permisosToken son los permisos del token con que amnesia opera: leer y
// escribir proyectos (y sus errores). Nada de alertas, monitores ni tokens.
var permisosToken = []string{"projects:read", "projects:write"}

// ErrNoInstalado: no hay binario de trapline donde amnesia pueda lanzarlo.
var ErrNoInstalado = errors.New("trapline no está instalado")

// Config configura el adaptador.
type Config struct {
	// Dir es la carpeta de trapline (<home>/trapline): la base, el log, las
	// credenciales y el estado. Se crea con permisos 0700. Obligatoria.
	Dir string
	// Ejecutar lanza y supervisa el servidor. Obligatorio.
	Ejecutar contratos.Ejecutar
	// Ruta es el binario por defecto cuando la vista no pide otra (vacío = el
	// del PATH).
	Ruta string
	// Buscar halla un programa en el PATH (nil = exec.LookPath).
	Buscar func(programa string) (string, error)
	// Puerto elige el puerto de loopback del servidor, intentando primero el
	// preferido (0 = sin preferencia). Nil = uno libre por bind.
	Puerto func(preferido int) (int, error)
	// HTTP es el cliente de las llamadas (nil = el de por defecto).
	HTTP *http.Client
	// Espera es lo que se espera a que el servidor responda al arrancar (0 = 20 s).
	Espera time.Duration
	// Log es el registro (nil = slog.Default()). Solo recibe puertos y estados.
	Log *slog.Logger
}

// Adaptador es la instancia de trapline de este daemon. Un daemon tiene una:
// todos sus entornos, de todos los workspaces, son proyectos de ella.
type Adaptador struct {
	cfg Config

	mu sync.Mutex // asegurar: un solo arranque y un solo setup a la vez
	cl *Cliente   // último cliente verificado

	muProyectos sync.Mutex // buscar y crear un proyecto es una sola operación
}

// Nuevo crea el adaptador. No lanza nada: el servidor arranca la primera vez
// que se usa.
func Nuevo(cfg Config) *Adaptador { return &Adaptador{cfg: cfg} }

func (a *Adaptador) log() *slog.Logger {
	if a.cfg.Log != nil {
		return a.cfg.Log
	}
	return slog.Default()
}

func (a *Adaptador) espera() time.Duration {
	if a.cfg.Espera > 0 {
		return a.cfg.Espera
	}
	return 20 * time.Second
}

func origen(puerto int) string { return "http://127.0.0.1:" + strconv.Itoa(puerto) }

// AyudaInstalar explica cómo conseguir trapline. trapline aún no tiene un
// instalador público estable: se compila de su repo (un binario, sin CGO).
func AyudaInstalar(ruta string) string {
	var b strings.Builder
	b.WriteString("Instala trapline (un solo binario, sin dependencias): desde su repositorio, " +
		"`CGO_ENABLED=0 go build -trimpath -o trapline ./cmd/trapline`, y pon el binario en el PATH del daemon de amnesia")
	b.WriteString(" o indica su ruta con `integraciones.errores.ruta` en config.yaml")
	if ruta != "" {
		b.WriteString(" (la configurada hoy no sirve)")
	}
	b.WriteString(". Si prefieres otra herramienta de errores, configura `integraciones.errores.comando`.")
	return b.String()
}

// binario resuelve el programa que se lanza: la ruta pedida (o la de Config) o
// el del PATH.
func (a *Adaptador) binario(ruta string) (string, error) {
	if ruta == "" {
		ruta = a.cfg.Ruta
	}
	if ruta != "" {
		abs, err := filepath.Abs(ruta)
		if err == nil {
			if fi, err := os.Stat(abs); err == nil && fi.Mode().IsRegular() && fi.Mode().Perm()&0o111 != 0 {
				return abs, nil
			}
		}
		return "", fmt.Errorf("%w: la ruta configurada no es un programa ejecutable", ErrNoInstalado)
	}
	buscar := a.cfg.Buscar
	if buscar == nil {
		buscar = exec.LookPath
	}
	p, err := buscar("trapline")
	if err != nil {
		return "", fmt.Errorf("%w: no está en el PATH", ErrNoInstalado)
	}
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	return p, nil
}

// Disponibilidad dice si se puede usar trapline sin lanzar nada: ya hay un
// servidor suyo en marcha o hay un binario para lanzarlo. Si no, da el motivo y
// cómo instalarlo.
func (a *Adaptador) Disponibilidad(ctx context.Context, ruta string) (disponible bool, motivo, ayuda string) {
	if est := a.leerEstado(); est.Unidad != "" && a.cfg.Ejecutar != nil {
		if st, err := a.cfg.Ejecutar.Estado(ctx, est.Unidad); err == nil && st.Vivo {
			return true, "", ""
		}
	}
	if _, err := a.binario(ruta); err != nil {
		return false, err.Error(), AyudaInstalar(ruta)
	}
	return true, "", ""
}

// ---------------------------------------------------------------- servidor

// asegurar deja trapline corriendo, con administrador y con un token que opera,
// y devuelve un cliente listo. Es idempotente: con el servidor en marcha solo
// comprueba que responde.
func (a *Adaptador) asegurar(ctx context.Context, ruta string) (*Cliente, error) {
	if a.cfg.Dir == "" || a.cfg.Ejecutar == nil {
		return nil, errors.New("trapline: adaptador sin carpeta o sin ejecutor")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.cl != nil && a.cl.Token != "" {
		sctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		err := a.cl.Salud(sctx)
		cancel()
		if err == nil {
			c := *a.cl
			return &c, nil
		}
		a.cl = nil
	}
	base, err := a.servidor(ctx, ruta)
	if err != nil {
		return nil, err
	}
	cl := &Cliente{Base: base, HTTP: a.cfg.HTTP}
	token, err := a.credenciales(ctx, cl)
	if err != nil {
		return nil, err
	}
	cl.Token = token
	a.cl = cl
	c := *cl
	return &c, nil
}

// servidor deja el subproceso de trapline en marcha y devuelve su dirección.
func (a *Adaptador) servidor(ctx context.Context, ruta string) (string, error) {
	ej := a.cfg.Ejecutar
	est := a.leerEstado()
	if est.Unidad != "" {
		if st, err := ej.Estado(ctx, est.Unidad); err == nil && st.Vivo && est.Puerto > 0 {
			cl := &Cliente{Base: origen(est.Puerto), HTTP: a.cfg.HTTP}
			if err := a.esperarSalud(ctx, cl, est.Unidad, 5*time.Second); err == nil {
				return cl.Base, nil
			}
			// Vivo pero sin responder: se apaga y se arranca de nuevo.
			_ = ej.Parar(ctx, est.Unidad)
		}
	}

	bin, err := a.binario(ruta)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(a.cfg.Dir, 0o700); err != nil {
		return "", fmt.Errorf("carpeta de trapline: %w", err)
	}
	puerto, err := a.elegirPuerto(est.Puerto)
	if err != nil {
		return "", fmt.Errorf("no hay un puerto libre para trapline: %w", err)
	}
	base := origen(puerto)
	u, err := ej.Arrancar(ctx, contratos.Spec{
		Nombre: NombreUnidad,
		Dir:    a.cfg.Dir,
		// Los tres flags estables de trapline. -origin decide el DSN y la URL del
		// panel: es la dirección con que el navegador y los SDK llegan a él.
		Cmd: []string{bin, "serve",
			"-addr", "127.0.0.1:" + strconv.Itoa(puerto),
			"-db", filepath.Join(a.cfg.Dir, ArchivoBase),
			"-origin", base},
		Log:   filepath.Join(a.cfg.Dir, ArchivoLog),
		Dueño: Dueño,
	})
	if err != nil {
		return "", fmt.Errorf("no se pudo lanzar trapline: %w", err)
	}
	if err := a.guardarEstado(estado{Puerto: puerto, Unidad: u.ID}); err != nil {
		_ = ej.Parar(ctx, u.ID)
		return "", err
	}
	cl := &Cliente{Base: base, HTTP: a.cfg.HTTP}
	if err := a.esperarSalud(ctx, cl, u.ID, a.espera()); err != nil {
		_ = ej.Parar(context.WithoutCancel(ctx), u.ID)
		_ = a.guardarEstado(estado{Puerto: puerto})
		return "", err
	}
	a.log().Info("trapline arrancado", "puerto", puerto)
	return base, nil
}

func (a *Adaptador) elegirPuerto(preferido int) (int, error) {
	if a.cfg.Puerto != nil {
		return a.cfg.Puerto(preferido)
	}
	return puertoLibre(preferido)
}

// puertoLibre prueba el preferido por bind en loopback y, si no está libre,
// pide uno al sistema.
func puertoLibre(preferido int) (int, error) {
	if preferido > 0 {
		if l, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(preferido)); err == nil {
			_ = l.Close()
			return preferido, nil
		}
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}

// esperarSalud espera a que el servidor responda. Si el proceso termina antes,
// lo dice enseguida en vez de agotar el plazo.
func (a *Adaptador) esperarSalud(ctx context.Context, cl *Cliente, unidad string, tope time.Duration) error {
	limite := time.Now().Add(tope)
	for {
		sctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		err := cl.Salud(sctx)
		cancel()
		if err == nil {
			return nil
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if st, err := a.cfg.Ejecutar.Estado(ctx, unidad); err == nil && !st.Vivo {
			motivo := "terminó al arrancar"
			if st.Salida != nil {
				motivo += " (código " + strconv.Itoa(*st.Salida) + ")"
			}
			return fmt.Errorf("trapline %s; mira su log en %s", motivo, a.ruta(ArchivoLog))
		}
		if time.Now().After(limite) {
			return fmt.Errorf("trapline no respondió en %s; mira su log en %s", tope.Round(time.Second), a.ruta(ArchivoLog))
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// credenciales hace el setup si la base está sin tocar y devuelve el token con
// que se opera, acuñándolo con el bootstrap_token si hace falta.
func (a *Adaptador) credenciales(ctx context.Context, cl *Cliente) (string, error) {
	ac, hay, err := a.leerAcceso()
	if err != nil {
		return "", err
	}
	nueva, err := cl.NecesitaSetup(ctx)
	if err != nil {
		return "", fmt.Errorf("consultar el estado de trapline: %w", err)
	}
	if nueva {
		// Base sin administrador: lo que hubiera guardado no sirve. La clave se
		// guarda ANTES del setup: si el proceso muriera entre medias, no
		// quedaría un administrador cuya clave nadie conoce.
		clave, err := claveAleatoria(24)
		if err != nil {
			return "", err
		}
		ac = acceso{Usuario: "amnesia", Clave: clave}
		if err := a.guardarAcceso(ac); err != nil {
			return "", err
		}
		boot, err := cl.Setup(ctx, ac.Usuario, ac.Clave)
		if err != nil {
			return "", fmt.Errorf("preparar trapline: %w", err)
		}
		ac.Bootstrap = boot
		if err := a.guardarAcceso(ac); err != nil {
			return "", fmt.Errorf("trapline quedó con administrador pero no se pudo guardar su bootstrap_token: %w", err)
		}
	} else if !hay || (ac.Bootstrap == "" && ac.Token == "") {
		return "", fmt.Errorf("%w (%s): usa otra base o bórrala si no necesitas sus datos", ErrSinCredenciales, a.ruta(ArchivoBase))
	}
	if ac.Token != "" {
		return ac.Token, nil
	}
	if ac.Bootstrap == "" {
		return "", fmt.Errorf("%w (%s): usa otra base o bórrala si no necesitas sus datos", ErrSinCredenciales, a.ruta(ArchivoBase))
	}
	token, err := (&Cliente{Base: cl.Base, Token: ac.Bootstrap, HTTP: a.cfg.HTTP}).CrearToken(ctx, "amnesia", permisosToken)
	if err != nil {
		if errors.Is(err, ErrNoAutorizado) {
			return "", fmt.Errorf("%w: su bootstrap_token ya no vale (%s)", ErrSinCredenciales, a.ruta(ArchivoBase))
		}
		return "", fmt.Errorf("acuñar el token de amnesia en trapline: %w", err)
	}
	ac.Token = token
	if err := a.guardarAcceso(ac); err != nil {
		return "", err
	}
	return token, nil
}

// invalidarToken olvida un token que trapline rechazó (se revocó): la próxima
// llamada acuña otro con el bootstrap_token.
func (a *Adaptador) invalidarToken(token string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.cl = nil
	if ac, hay, err := a.leerAcceso(); err == nil && hay && ac.Token == token {
		ac.Token = ""
		_ = a.guardarAcceso(ac)
	}
}

// conCliente corre f con un cliente listo; si trapline rechaza el token, lo
// renueva una vez y repite.
func (a *Adaptador) conCliente(ctx context.Context, ruta string, f func(*Cliente) error) error {
	cl, err := a.asegurar(ctx, ruta)
	if err != nil {
		return err
	}
	err = f(cl)
	if !errors.Is(err, ErrNoAutorizado) {
		return err
	}
	a.invalidarToken(cl.Token)
	if cl, err = a.asegurar(ctx, ruta); err != nil {
		return err
	}
	return f(cl)
}

// ------------------------------------------------------ contrato Errores

// Errores implementa contratos.Errores sobre la instancia de trapline del
// daemon, con el binario que la configuración de un workspace indica (vacío =
// el de Config o el del PATH).
type Errores struct {
	a    *Adaptador
	ruta string
}

var _ contratos.Errores = (*Errores)(nil)

// Errores devuelve el contrato Errores para una ruta de binario. Las vistas de
// distintas rutas comparten el mismo servidor.
func (a *Adaptador) Errores(ruta string) *Errores { return &Errores{a: a, ruta: ruta} }

// Disponibilidad es Adaptador.Disponibilidad con la ruta de esta vista.
func (e *Errores) Disponibilidad(ctx context.Context) (bool, string, string) {
	return e.a.Disponibilidad(ctx, e.ruta)
}

// NombreProyecto es el nombre del proyecto de un entorno en trapline: el
// workspace y el slug, que juntos lo identifican en todo el daemon.
func NombreProyecto(en domain.Entorno) string {
	return strings.TrimSpace(en.Workspace + " " + en.Slug)
}

// Proyecto devuelve el proyecto del entorno, creándolo si no existe. Es
// idempotente: se busca por nombre antes de crear, así que un entorno no
// acumula proyectos aunque se pida varias veces.
func (e *Errores) Proyecto(ctx context.Context, en domain.Entorno) (contratos.ProyectoErrores, error) {
	if strings.TrimSpace(en.Slug) == "" {
		return contratos.ProyectoErrores{}, errors.New("trapline: el entorno no tiene nombre")
	}
	nombre := NombreProyecto(en)
	var out contratos.ProyectoErrores
	err := e.a.conCliente(ctx, e.ruta, func(cl *Cliente) error {
		e.a.muProyectos.Lock()
		defer e.a.muProyectos.Unlock()
		ps, err := cl.Proyectos(ctx)
		if err != nil {
			return err
		}
		for _, p := range ps {
			if p.Nombre == nombre {
				out = proyectoDe(p)
				return nil
			}
		}
		p, err := cl.CrearProyecto(ctx, nombre)
		if err != nil {
			return err
		}
		out = proyectoDe(p)
		return nil
	})
	return out, err
}

func proyectoDe(p Proyecto) contratos.ProyectoErrores {
	return contratos.ProyectoErrores{ID: strconv.FormatInt(p.ID, 10), DSN: p.DSN, Panel: p.URL}
}

func idProyecto(id string) (int64, error) {
	n, err := strconv.ParseInt(strings.TrimSpace(id), 10, 64)
	if err != nil || n <= 0 {
		return 0, errors.New("trapline: id de proyecto inválido")
	}
	return n, nil
}

// maxPagina es cuántos errores se piden para sacar de ahí los últimos.
const maxPagina = 20

// Resumen cuenta los errores sin resolver del proyecto y da los últimos, cada
// uno con el enlace al proyecto en el panel (las rutas internas del panel no
// son parte del contrato de trapline: amnesia no las arma).
func (e *Errores) Resumen(ctx context.Context, id string) (contratos.ResumenErrores, error) {
	n, err := idProyecto(id)
	if err != nil {
		return contratos.ResumenErrores{}, err
	}
	var out contratos.ResumenErrores
	err = e.a.conCliente(ctx, e.ruta, func(cl *Cliente) error {
		p, err := cl.Proyecto(ctx, n)
		if err != nil {
			return err
		}
		pend, err := cl.SinResolver(ctx, n, maxPagina)
		if err != nil {
			return err
		}
		out = contratos.ResumenErrores{SinResolver: pend.SinResolver, Ultimos: []contratos.ErrorVisto{}, Proyecto: proyectoDe(p)}
		sort.SliceStable(pend.Incidencias, func(i, j int) bool {
			return pend.Incidencias[i].UltimaVez.After(pend.Incidencias[j].UltimaVez)
		})
		for _, inc := range pend.Incidencias {
			if len(out.Ultimos) == MaxUltimos {
				break
			}
			out.Ultimos = append(out.Ultimos, contratos.ErrorVisto{
				Titulo: inc.Titulo, Veces: int(inc.Veces), UltimaVez: inc.UltimaVez, URL: p.URL,
			})
		}
		return nil
	})
	return out, err
}

// Borrar borra el proyecto y todo lo que trapline guarda de él. Un proyecto que
// ya no existe es contratos.ErrNoEncontrado.
func (e *Errores) Borrar(ctx context.Context, id string) error {
	n, err := idProyecto(id)
	if err != nil {
		return err
	}
	return e.a.conCliente(ctx, e.ruta, func(cl *Cliente) error { return cl.BorrarProyecto(ctx, n) })
}
