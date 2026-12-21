// Package snapshots guarda y devuelve el estado de los datos de un entorno
// (E2.4): una carpeta o un archivo del worktree de la tarjeta, o un volumen de
// Docker del proyecto Compose del entorno. «Guardar, romper, volver, repetir»:
// la copia no se consume al volver, así que se puede romper y volver las veces
// que haga falta.
//
// Qué se puede copiar. Solo lo que es del entorno: lo que está dentro del
// worktree de la tarjeta y los volúmenes que Compose creó para su proyecto.
// Lo demás son datos externos (un volumen declarado «external», una carpeta del
// equipo fuera del worktree, una base en otro servidor): aparecen en Fuentes
// como no disponibles, con el motivo, y pedir una copia de ellos es un error.
// Restaurar un dato externo pisaría datos que no son del entorno.
//
// Dónde viven las copias. Cada entorno tiene su almacén (ver almacen.go), con
// permisos 0600 y 0700. Es lo que amnesia crea para el entorno, así que se va
// con él cuando se destruye. La copia es un tar comprimido: el de una carpeta lo
// arma este paquete; el de un volumen lo arma un contenedor de alpine con el
// volumen montado y sin red (ver adapters/docker).
//
// Tope. Cada entorno guarda como mucho Config.MaxPorEntorno copias y
// Config.MaxBytes en disco. Al llegar al tope guardar falla con ErrTope: amnesia
// no borra por su cuenta una copia que la persona hizo para volver a ella.
//
// Seguridad. Las rutas se validan con archivos.Raiz (nada de «..», de .git ni
// de symlinks que se salgan del worktree), y se vuelven a validar al volver. El
// tar nunca escribe fuera de su destino ni a través de un symlink. El nombre de
// un volumen solo se acepta si es uno de los del proyecto del entorno, que se
// consulta en Docker en cada petición; ningún comando se arma con texto de la
// persona. Lo que hay dentro de las copias nunca se registra.
package snapshots

import (
	"archive/tar"
	"compress/flate"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/antoniojosev/amnesia/internal/adapters/docker"
	"github.com/antoniojosev/amnesia/internal/archivos"
	"github.com/antoniojosev/amnesia/internal/domain"
)

// Topes por defecto.
const (
	DefectoMaxPorEntorno       = 5
	DefectoMaxBytes      int64 = 2 << 30
	// maxNombre es lo más largo que puede ser el nombre que la persona le da a una copia.
	maxNombre = 100
)

// Errores. La capa HTTP los traduce a códigos.
var (
	// ErrNoExiste: la copia pedida no existe (o su archivo ya no está).
	ErrNoExiste = errors.New("esa copia no existe")
	// ErrFuente: lo que se pide copiar no sirve (tipo desconocido, ruta que no
	// es una carpeta ni un archivo, volumen que no es del entorno).
	ErrFuente = errors.New("fuente de copia inválida")
	// ErrDeshabilitada: son datos externos al entorno; el motivo va en el error.
	ErrDeshabilitada = errors.New("datos externos al entorno")
	// ErrTope: se llegó al tope de copias o de bytes del entorno.
	ErrTope = errors.New("tope de copias del entorno")
	// ErrEnUso: un contenedor en marcha usa el volumen que se quiere restaurar.
	ErrEnUso = errors.New("el volumen está en uso")
	// ErrSoloLectura: el entorno ve el checkout principal del repo, no un
	// worktree propio de la tarjeta; ahí no se restaura nada.
	ErrSoloLectura = errors.New("la tarjeta no tiene worktree propio")
	// ErrConflicto: lo que hay ahora en la ruta no es de la misma clase que la copia.
	ErrConflicto = errors.New("la ruta ya no es de la misma clase que la copia")
	// ErrCorrupto: el archivo de la copia (o su índice) está dañado.
	ErrCorrupto = errors.New("la copia está dañada")
)

// Config son los topes de un entorno (cero = los de por defecto).
type Config struct {
	MaxPorEntorno int
	MaxBytes      int64
}

func (c Config) maxPorEntorno() int {
	if c.MaxPorEntorno > 0 {
		return c.MaxPorEntorno
	}
	return DefectoMaxPorEntorno
}

func (c Config) maxBytes() int64 {
	if c.MaxBytes > 0 {
		return c.MaxBytes
	}
	return DefectoMaxBytes
}

// Externa es una base de datos que el entorno usa y que amnesia no puede copiar
// (otro servidor): quien arma el Entorno la declara para que se explique.
type Externa struct {
	Nombre string
	Motivo string
}

// Entorno es lo que el gestor necesita saber del entorno de una tarjeta. Lo
// arma la capa de aplicación; nada de esto viene de una petición.
type Entorno struct {
	// Dir es el almacén de copias del entorno (se crea con 0700 al guardar).
	Dir string
	// Raiz es el worktree de la tarjeta (Dir vacío: no hay).
	Raiz archivos.Raiz
	// Proyecto es el proyecto de Compose del entorno ("" = no usa compose).
	Proyecto string
	// EnMarcha: el entorno tiene algo corriendo ahora.
	EnMarcha bool
	// Archivos son rutas, relativas al worktree, de archivos de datos que se
	// conocen (las bases SQLite del explorador de datos): se ofrecen como fuentes.
	Archivos []string
	// Externas son bases de datos que el entorno usa fuera de él.
	Externas []Externa
}

// Pedido es la fuente que se quiere copiar.
type Pedido struct {
	// Tipo es «carpeta» (también vale para un archivo: se detecta) o «volumen».
	Tipo string
	// Ruta es relativa al worktree (carpeta o archivo).
	Ruta string
	// Volumen es el nombre de un volumen del proyecto del entorno.
	Volumen string
	// Nombre es una etiqueta libre para la persona (opcional).
	Nombre string
}

// Fuente es algo de lo que se puede (o no) sacar una copia.
type Fuente struct {
	// Tipo es carpeta, archivo, volumen o base.
	Tipo string `json:"tipo"`
	// Nombre es la ruta relativa al worktree, el nombre del volumen o el de la conexión.
	Nombre string `json:"nombre"`
	// Servicios son los servicios de compose que usan el volumen.
	Servicios  []string `json:"servicios,omitempty"`
	Disponible bool     `json:"disponible"`
	// Motivo explica en una frase por qué no está disponible.
	Motivo string `json:"motivo,omitempty"`
}

// EstadoDocker dice si los volúmenes se pueden copiar en este host.
type EstadoDocker struct {
	// Consultado: el entorno usa compose y se le preguntó a Docker.
	Consultado bool   `json:"consultado"`
	Disponible bool   `json:"disponible"`
	Motivo     string `json:"motivo,omitempty"`
}

// Fuentes es lo que se puede copiar del entorno.
type Fuentes struct {
	Docker EstadoDocker `json:"docker"`
	Lista  []Fuente     `json:"lista"`
}

// Uso es lo que el entorno ocupa del tope.
type Uso struct {
	Copias       int   `json:"copias"`
	MaxCopias    int   `json:"max_copias"`
	Bytes        int64 `json:"bytes"`
	MaxBytes     int64 `json:"max_bytes"`
	CopiasLibres int   `json:"copias_libres"`
	BytesLibres  int64 `json:"bytes_libres"`
}

// Restauracion es el resultado de volver a una copia.
type Restauracion struct {
	Snapshot domain.Snapshot `json:"snapshot"`
	// Avisos son cosas que la persona debería saber (el entorno sigue en marcha).
	Avisos []string `json:"avisos,omitempty"`
}

// Gestor guarda y devuelve copias. Es seguro para uso concurrente: las
// operaciones de un mismo entorno se serializan.
type Gestor struct {
	// Docker copia volúmenes (nil: este daemon no los copia; las carpetas siguen).
	Docker docker.Volumenes
	Config Config
	// Ahora da la hora (nil: time.Now).
	Ahora func() time.Time

	mu       sync.Mutex
	cerrojos map[string]*sync.Mutex
}

func (g *Gestor) ahora() time.Time {
	if g.Ahora != nil {
		return g.Ahora()
	}
	return time.Now()
}

// bloquear serializa lo que se hace sobre un almacén.
func (g *Gestor) bloquear(dir string) func() {
	g.mu.Lock()
	if g.cerrojos == nil {
		g.cerrojos = map[string]*sync.Mutex{}
	}
	l := g.cerrojos[dir]
	if l == nil {
		l = &sync.Mutex{}
		g.cerrojos[dir] = l
	}
	g.mu.Unlock()
	l.Lock()
	return l.Unlock
}

// Olvidar suelta el cerrojo de un almacén (al destruir el entorno, que borra la carpeta).
func (g *Gestor) Olvidar(dir string) {
	g.mu.Lock()
	delete(g.cerrojos, dir)
	g.mu.Unlock()
}

// ---------------------------------------------------------------- consultar

// Listar devuelve las copias del entorno, de la más nueva a la más vieja. Una
// copia cuyo archivo ya no está no se lista.
func (g *Gestor) Listar(e Entorno) ([]domain.Snapshot, error) {
	defer g.bloquear(e.Dir)()
	return listar(e.Dir)
}

func listar(dir string) ([]domain.Snapshot, error) {
	ss, err := leerIndice(dir)
	if err != nil {
		return nil, err
	}
	out := ss[:0]
	for _, s := range ss {
		if p, err := rutaCopia(dir, s.ID); err == nil {
			if fi, err := os.Stat(p); err == nil && fi.Mode().IsRegular() {
				out = append(out, s)
			}
		}
	}
	return out, nil
}

// Detalle devuelve una copia.
func (g *Gestor) Detalle(e Entorno, id string) (domain.Snapshot, error) {
	ss, err := g.Listar(e)
	if err != nil {
		return domain.Snapshot{}, err
	}
	for _, s := range ss {
		if s.ID == id {
			return s, nil
		}
	}
	return domain.Snapshot{}, ErrNoExiste
}

// Uso dice cuánto del tope usa el entorno.
func (g *Gestor) Uso(e Entorno) (Uso, error) {
	ss, err := g.Listar(e)
	if err != nil {
		return Uso{}, err
	}
	return g.uso(ss), nil
}

func (g *Gestor) uso(ss []domain.Snapshot) Uso {
	u := Uso{Copias: len(ss), MaxCopias: g.Config.maxPorEntorno(), MaxBytes: g.Config.maxBytes()}
	for _, s := range ss {
		u.Bytes += s.Bytes
	}
	u.CopiasLibres = max(0, u.MaxCopias-u.Copias)
	u.BytesLibres = max(0, u.MaxBytes-u.Bytes)
	return u
}

// Borrar elimina una copia (la persona lo pide: es lo único que las borra
// aparte de destruir el entorno).
func (g *Gestor) Borrar(e Entorno, id string) error {
	defer g.bloquear(e.Dir)()
	ss, err := leerIndice(e.Dir)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(ss, func(s domain.Snapshot) bool { return s.ID == id })
	if i < 0 {
		return ErrNoExiste
	}
	p, err := rutaCopia(e.Dir, id)
	if err != nil {
		return err
	}
	if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("borrando la copia: %w", err)
	}
	return escribirIndice(e.Dir, slices.Delete(ss, i, i+1))
}

// ---------------------------------------------------------------- fuentes

// estadoDocker consulta Docker. nil si está disponible.
func (g *Gestor) estadoDocker(ctx context.Context) (EstadoDocker, error) {
	if g.Docker == nil {
		err := fmt.Errorf("%w: este daemon no copia volúmenes de Docker", docker.ErrNoDisponible)
		return EstadoDocker{Consultado: true, Motivo: "este daemon no copia volúmenes de Docker"}, err
	}
	if err := g.Docker.Disponible(ctx); err != nil {
		m := docker.Motivo(err)
		if m == "" {
			m = "Docker no responde"
		}
		return EstadoDocker{Consultado: true, Motivo: m}, err
	}
	return EstadoDocker{Consultado: true, Disponible: true}, nil
}

// Fuentes lista lo que se puede copiar del entorno, y lo que no con su motivo.
func (g *Gestor) Fuentes(ctx context.Context, e Entorno) (Fuentes, error) {
	var f Fuentes
	vistos := map[string]bool{}
	anadir := func(x Fuente) {
		if k := x.Tipo + "|" + x.Nombre; !vistos[k] {
			vistos[k] = true
			f.Lista = append(f.Lista, x)
		}
	}
	// Archivos de datos conocidos (SQLite del explorador).
	for _, rel := range e.Archivos {
		if _, limpia, tipo, err := resolverRuta(e, rel); err == nil {
			anadir(Fuente{Tipo: tipo, Nombre: limpia, Disponible: true})
		}
	}
	if e.Proyecto != "" {
		var err error
		f.Docker, err = g.estadoDocker(ctx)
		if err == nil {
			m, merr := g.Docker.Montajes(ctx, e.Proyecto)
			if merr != nil {
				f.Docker = EstadoDocker{Consultado: true, Motivo: motivoDe(merr)}
			} else {
				g.fuentesDeMontajes(e, m, anadir)
			}
		}
	}
	for _, x := range e.Externas {
		anadir(Fuente{Tipo: "base", Nombre: x.Nombre, Motivo: x.Motivo})
	}
	if f.Lista == nil {
		f.Lista = []Fuente{}
	}
	return f, nil
}

func motivoDe(err error) string {
	if m := docker.Motivo(err); m != "" {
		return m
	}
	return "Docker no responde"
}

func (g *Gestor) fuentesDeMontajes(e Entorno, m docker.Montajes, anadir func(Fuente)) {
	for _, v := range m.Volumenes {
		x := Fuente{Tipo: domain.SnapshotVolumen, Nombre: v.Nombre, Servicios: v.Servicios, Disponible: true}
		if v.Driver != "" && v.Driver != "local" {
			x.Disponible = false
			x.Motivo = fmt.Sprintf("usa el driver %q: sus datos no están en este equipo y amnesia no puede copiarlos", v.Driver)
		}
		anadir(x)
	}
	for _, a := range m.Ajenos {
		switch a.Tipo {
		case "volume":
			anadir(Fuente{Tipo: domain.SnapshotVolumen, Nombre: a.Origen, Servicios: servicioDe(a.Servicio),
				Motivo: "es un volumen externo (declarado «external» o de otro proyecto): sus datos no son de este entorno y volver a una copia pisaría los de quien más lo use"})
		case "bind":
			if strings.HasSuffix(a.Origen, ".sock") {
				continue
			}
			rel, dentro := dentroDeRaiz(e.Raiz.Dir, a.Origen)
			if !dentro {
				anadir(Fuente{Tipo: domain.SnapshotCarpeta, Nombre: a.Origen, Servicios: servicioDe(a.Servicio),
					Motivo: "está fuera del worktree de la tarjeta: amnesia solo copia carpetas del worktree"})
				continue
			}
			if rel == "." {
				continue // el repo entero montado: es código, no datos
			}
			if _, limpia, tipo, err := resolverRuta(e, rel); err == nil {
				anadir(Fuente{Tipo: tipo, Nombre: limpia, Servicios: servicioDe(a.Servicio), Disponible: true})
			}
		}
	}
}

func servicioDe(s string) []string {
	if s == "" {
		return nil
	}
	return []string{s}
}

// dentroDeRaiz dice si la ruta absoluta del host está dentro de la raíz (con
// los symlinks de la raíz resueltos) y da su forma relativa.
func dentroDeRaiz(raiz, abs string) (string, bool) {
	if raiz == "" {
		return "", false
	}
	for _, r := range []string{raiz, realpath(raiz)} {
		if rel, err := filepath.Rel(r, abs); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel) {
			return filepath.ToSlash(rel), true
		}
	}
	return "", false
}

func realpath(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return p
}

// resolverRuta valida una ruta del worktree y dice qué es: una carpeta o un
// archivo. No admite la raíz entera ni lo que no sea una carpeta o un archivo.
func resolverRuta(e Entorno, ruta string) (abs, limpia, tipo string, err error) {
	if e.Raiz.Dir == "" {
		return "", "", "", fmt.Errorf("%w: la tarjeta no tiene worktree en este host", ErrFuente)
	}
	abs, limpia, err = e.Raiz.RutaSegura(ruta)
	if err != nil {
		return "", "", "", err
	}
	if limpia == "" {
		return "", "", "", fmt.Errorf("%w: indica una carpeta o un archivo de datos dentro del worktree, no el repo entero", ErrFuente)
	}
	fi, err := os.Lstat(abs)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return "", "", "", fmt.Errorf("%w: %q no existe en el worktree", ErrFuente, limpia)
	case err != nil:
		return "", "", "", err
	case fi.IsDir():
		tipo = domain.SnapshotCarpeta
	case fi.Mode().IsRegular():
		tipo = domain.SnapshotArchivo
	default:
		return "", "", "", fmt.Errorf("%w: %q no es una carpeta ni un archivo", ErrFuente, limpia)
	}
	return abs, limpia, tipo, nil
}

// ---------------------------------------------------------------- guardar

// contador cuenta lo que escribe y falla al pasar de max.
type contador struct {
	w       io.Writer
	max     int64
	n       int64
	excedio bool
}

func (c *contador) Write(p []byte) (int, error) {
	if c.n+int64(len(p)) > c.max {
		c.excedio = true
		return 0, ErrTope
	}
	n, err := c.w.Write(p)
	c.n += int64(n)
	return n, err
}

func nombreLimpio(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, strings.TrimSpace(s))
	if r := []rune(s); len(r) > maxNombre {
		s = string(r[:maxNombre])
	}
	return s
}

// volumenDelEntorno comprueba, contra Docker ahora, que el volumen es uno de
// los del proyecto del entorno y utilizable. Devuelve los contenedores que lo
// montan en marcha.
func (g *Gestor) volumenDelEntorno(ctx context.Context, e Entorno, nombre string) error {
	if e.Proyecto == "" {
		return fmt.Errorf("%w: el entorno de esta tarjeta no usa Docker Compose, no tiene volúmenes", ErrFuente)
	}
	if !docker.NombreVolumenValido(nombre) {
		return fmt.Errorf("%w: nombre de volumen inválido", ErrFuente)
	}
	if _, err := g.estadoDocker(ctx); err != nil {
		return err
	}
	m, err := g.Docker.Montajes(ctx, e.Proyecto)
	if err != nil {
		return err
	}
	for _, v := range m.Volumenes {
		if v.Nombre != nombre {
			continue
		}
		if v.Driver != "" && v.Driver != "local" {
			return fmt.Errorf("%w: el volumen %q usa el driver %q: sus datos no están en este equipo", ErrDeshabilitada, nombre, v.Driver)
		}
		return nil
	}
	for _, a := range m.Ajenos {
		if a.Tipo == "volume" && a.Origen == nombre {
			return fmt.Errorf("%w: %q es un volumen externo (declarado «external» o de otro proyecto): sus datos no son de este entorno", ErrDeshabilitada, nombre)
		}
	}
	return fmt.Errorf("%w: %q no es un volumen de este entorno", ErrFuente, nombre)
}

// Guardar saca una copia de la fuente pedida. Falla con ErrTope si el entorno
// ya está en su tope, y con ErrDeshabilitada si la fuente es externa.
func (g *Gestor) Guardar(ctx context.Context, e Entorno, p Pedido) (domain.Snapshot, error) {
	if e.Dir == "" {
		return domain.Snapshot{}, errors.New("snapshots: falta la carpeta de copias del entorno")
	}
	defer g.bloquear(e.Dir)()

	// 1. La fuente, antes que nada: un pedido inválido no cuesta ni un byte.
	var (
		tipo, fuente, abs string
		enMarcha          = e.EnMarcha
	)
	switch p.Tipo {
	case "carpeta", "archivo", "":
		if p.Volumen != "" {
			return domain.Snapshot{}, fmt.Errorf("%w: «volumen» es del tipo «volumen»", ErrFuente)
		}
		if p.Ruta == "" {
			return domain.Snapshot{}, fmt.Errorf("%w: falta «ruta»", ErrFuente)
		}
		var err error
		abs, fuente, tipo, err = resolverRuta(e, p.Ruta)
		if err != nil {
			return domain.Snapshot{}, err
		}
	case "volumen":
		if p.Ruta != "" {
			return domain.Snapshot{}, fmt.Errorf("%w: «ruta» es de carpetas y archivos", ErrFuente)
		}
		if err := g.volumenDelEntorno(ctx, e, p.Volumen); err != nil {
			return domain.Snapshot{}, err
		}
		tipo, fuente = domain.SnapshotVolumen, p.Volumen
		if usan, err := g.Docker.EnUso(ctx, fuente); err == nil && len(usan) > 0 {
			enMarcha = true
		}
	default:
		return domain.Snapshot{}, fmt.Errorf("%w: tipo %q (admitidos: carpeta, volumen)", ErrFuente, p.Tipo)
	}

	// 2. El tope.
	ss, err := listar(e.Dir)
	if err != nil {
		return domain.Snapshot{}, err
	}
	uso := g.uso(ss)
	if uso.Copias >= uso.MaxCopias {
		return domain.Snapshot{}, fmt.Errorf("%w: el entorno ya tiene %d copias (el máximo); borra una o sube snapshots.max_por_entorno", ErrTope, uso.Copias)
	}
	if uso.BytesLibres <= 0 {
		return domain.Snapshot{}, fmt.Errorf("%w: las copias del entorno ya ocupan %s (el máximo); borra una o sube snapshots.max_mb", ErrTope, humano(uso.Bytes))
	}

	// 3. La copia, a un archivo temporal que solo se publica si salió entera.
	id, err := nuevoID()
	if err != nil {
		return domain.Snapshot{}, err
	}
	final, err := rutaCopia(e.Dir, id)
	if err != nil {
		return domain.Snapshot{}, err
	}
	if err := os.MkdirAll(e.Dir, 0o700); err != nil {
		return domain.Snapshot{}, fmt.Errorf("carpeta de copias: %w", err)
	}
	tmp := final + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return domain.Snapshot{}, fmt.Errorf("creando la copia: %w", err)
	}
	cw := &contador{w: f, max: uso.BytesLibres}
	gz, _ := gzip.NewWriterLevel(cw, gzip.BestSpeed)
	if tipo == domain.SnapshotVolumen {
		err = g.Docker.GuardarVolumen(ctx, fuente, gz)
	} else {
		err = tarRuta(ctx, gz, abs, tipo)
	}
	if cw.excedio {
		err = fmt.Errorf("%w: la copia no cabe en lo que queda del entorno (%s libres de %s); sube snapshots.max_mb", ErrTope, humano(uso.BytesLibres), humano(uso.MaxBytes))
	}
	if err == nil {
		err = gz.Close()
	}
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, final)
	}
	if err != nil {
		os.Remove(tmp)
		return domain.Snapshot{}, err
	}

	s := domain.Snapshot{
		ID: id, Nombre: nombreLimpio(p.Nombre), Creado: g.ahora().UTC(), Bytes: cw.n,
		Tipo: tipo, Fuente: fuente, EnMarcha: enMarcha,
	}
	if err := escribirIndice(e.Dir, append(ss, s)); err != nil {
		os.Remove(final)
		return domain.Snapshot{}, err
	}
	return s, nil
}

func humano(n int64) string {
	const mb = 1 << 20
	if n >= 1<<30 {
		return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
	}
	return fmt.Sprintf("%.1f MB", float64(n)/mb)
}

// ---------------------------------------------------------------- volver

// verificar lee entera la copia comprimida: si el gzip está truncado o
// alterado falla aquí, antes de tocar el volumen.
func verificar(ruta string) error {
	f, err := os.Open(ruta)
	if err != nil {
		return err
	}
	defer f.Close()
	zr, err := gzip.NewReader(f)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrCorrupto, err)
	}
	if _, err := io.Copy(io.Discard, zr); err != nil {
		return fmt.Errorf("%w: %v", ErrCorrupto, err)
	}
	return nil
}

// Restaurar devuelve la fuente al estado de la copia. La copia sigue ahí: se
// puede volver a ella de nuevo. Lo que hubiera ahora en la fuente se descarta.
func (g *Gestor) Restaurar(ctx context.Context, e Entorno, id string) (Restauracion, error) {
	defer g.bloquear(e.Dir)()
	ss, err := listar(e.Dir)
	if err != nil {
		return Restauracion{}, err
	}
	i := slices.IndexFunc(ss, func(s domain.Snapshot) bool { return s.ID == id })
	if i < 0 {
		return Restauracion{}, ErrNoExiste
	}
	s := ss[i]
	ruta, err := rutaCopia(e.Dir, s.ID)
	if err != nil {
		return Restauracion{}, err
	}
	res := Restauracion{Snapshot: s}

	switch s.Tipo {
	case domain.SnapshotVolumen:
		if err := g.volumenDelEntorno(ctx, e, s.Fuente); err != nil {
			return Restauracion{}, err
		}
		usan, err := g.Docker.EnUso(ctx, s.Fuente)
		if err != nil {
			return Restauracion{}, err
		}
		if len(usan) > 0 {
			return Restauracion{}, fmt.Errorf("%w: lo montan %s; apaga el entorno antes de volver a la copia", ErrEnUso, strings.Join(usan, ", "))
		}
		if err := verificar(ruta); err != nil {
			return Restauracion{}, err
		}
		f, err := os.Open(ruta)
		if err != nil {
			return Restauracion{}, err
		}
		defer f.Close()
		zr, err := gzip.NewReader(f)
		if err != nil {
			return Restauracion{}, fmt.Errorf("%w: %v", ErrCorrupto, err)
		}
		if err := g.Docker.RestaurarVolumen(ctx, s.Fuente, zr); err != nil {
			return Restauracion{}, err
		}
	case domain.SnapshotCarpeta, domain.SnapshotArchivo:
		if e.Raiz.SoloLectura {
			return Restauracion{}, fmt.Errorf("%w: lo que ves es el checkout principal del repo; trabaja la tarjeta para tener su worktree", ErrSoloLectura)
		}
		abs, err := rutaDestino(e, s.Fuente)
		if err != nil {
			return Restauracion{}, err
		}
		// Se lee entera antes de tocar nada: el CRC del gzip va al final y el
		// tar no llega a leerlo, así que un byte alterado a mitad pasaría.
		if err := verificar(ruta); err != nil {
			return Restauracion{}, err
		}
		f, err := os.Open(ruta)
		if err != nil {
			return Restauracion{}, err
		}
		defer f.Close()
		zr, err := gzip.NewReader(f)
		if err != nil {
			return Restauracion{}, fmt.Errorf("%w: %v", ErrCorrupto, err)
		}
		if s.Tipo == domain.SnapshotArchivo {
			err = restaurarArchivo(ctx, zr, abs)
		} else {
			err = restaurarCarpeta(ctx, zr, abs)
		}
		if err != nil {
			return Restauracion{}, comoCorrupto(err)
		}
		if e.EnMarcha {
			res.Avisos = append(res.Avisos, "el entorno está en marcha: una app que tuviera abiertos esos archivos puede no ver el cambio hasta reiniciarse")
		}
	default:
		return Restauracion{}, fmt.Errorf("%w: tipo %q", ErrCorrupto, s.Tipo)
	}
	return res, nil
}

// comoCorrupto reconoce, entre los errores de leer una copia, los de un gzip o
// un tar dañados (truncado, alterado) y los marca como ErrCorrupto.
func comoCorrupto(err error) error {
	var rota flate.CorruptInputError
	if errors.Is(err, ErrCorrupto) || !(errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, gzip.ErrChecksum) ||
		errors.Is(err, gzip.ErrHeader) || errors.Is(err, tar.ErrHeader) || errors.As(err, &rota)) {
		return err
	}
	return fmt.Errorf("%w: %v", ErrCorrupto, err)
}

// rutaDestino valida de nuevo la ruta guardada contra el worktree de ahora (que
// puede no existir ya: restaurar la recrea).
func rutaDestino(e Entorno, rel string) (string, error) {
	if e.Raiz.Dir == "" {
		return "", fmt.Errorf("%w: la tarjeta no tiene worktree en este host", ErrFuente)
	}
	abs, limpia, err := e.Raiz.RutaSegura(rel)
	if err != nil {
		return "", err
	}
	if limpia == "" {
		return "", fmt.Errorf("%w: la copia apunta a la raíz del repo", ErrFuente)
	}
	return abs, nil
}

// restaurarArchivo comprueba que lo que hay en abs no es una carpeta y extrae.
func restaurarArchivo(ctx context.Context, r io.Reader, abs string) error {
	if fi, err := os.Lstat(abs); err == nil && !fi.Mode().IsRegular() {
		return fmt.Errorf("%w: ya no es un archivo normal y la copia es de un archivo", ErrConflicto)
	}
	return extraerArchivo(ctx, r, abs)
}
