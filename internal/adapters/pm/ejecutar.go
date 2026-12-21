package pm

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/antoniojosev/pm/client"

	"github.com/antoniojosev/amnesia/internal/entorno/contratos"
	puertosentorno "github.com/antoniojosev/amnesia/internal/entorno/puertos"
)

var _ contratos.Ejecutar = (*Ejecutor)(nil)

// prefijoUnidad abre el ID de toda unidad que lanza pm. Es lo que permite a
// quien tiene las dos implementaciones de Ejecutar saber a cuál preguntar por
// una unidad, incluso después de reiniciar el daemon: los ID de la
// implementación propia nunca llevan «:».
const prefijoUnidad = "pm:"

// lineasDeLog es cuántas líneas de cola pide Logs a pm cuando no puede leer el
// archivo directamente.
const lineasDeLog = 5000

// maxNombre es el largo máximo de un nombre de run en pm.
const maxNombre = 64

// Ejecutor es contratos.Ejecutar sobre /api/v1/run de pm. Cada unidad es un run
// de pm (pm-<nombre>.service) cuyo dueño es el de la Spec, traducido con
// DueñoPM: `pm ls` lo muestra como amnesia.<workspace>.<tarjeta>.
//
// pm no hereda el entorno de nadie: el proceso recibe Spec.Env (o lo que
// devuelva Entorno) sobre el entorno de su systemd de usuario. El entorno
// nunca se guarda ni se registra aquí.
type Ejecutor struct {
	// Cliente habla con el daemon de pm. Obligatorio.
	Cliente *client.Client
	// DirLogs es donde van los logs de las unidades que no traen Spec.Log (pm
	// pide una ruta absoluta; sin ella usaría su propia carpeta). Con DirLogs,
	// Logs lee el archivo con desplazamiento, igual que la implementación propia.
	DirLogs string
	// Entorno construye las variables del proceso a partir de la Spec. Nil =
	// Spec.Env tal cual. El daemon pasa aquí el entorno del workspace del dueño.
	Entorno func(contratos.Spec) map[string]string

	mu   sync.Mutex
	logs map[string]string // nombre del run → archivo de log
}

// Arrancar lanza la Spec como un run de pm y devuelve enseguida.
func (e *Ejecutor) Arrancar(ctx context.Context, s contratos.Spec) (contratos.Unidad, error) {
	if err := ctx.Err(); err != nil {
		return contratos.Unidad{}, err
	}
	if e.Cliente == nil {
		return contratos.Unidad{}, ErrSinCliente
	}
	if s.Compose != nil {
		return contratos.Unidad{}, fmt.Errorf("pm: compose lo maneja el nivel compose, no run: %w", contratos.ErrNoSoportado)
	}
	if len(s.Cmd) == 0 || s.Cmd[0] == "" {
		return contratos.Unidad{}, errors.New("pm: falta el comando")
	}
	if !filepath.IsAbs(s.Dir) {
		return contratos.Unidad{}, errors.New("pm: la carpeta de trabajo debe ser una ruta absoluta")
	}
	nombre := nombreRun(s)
	log := s.Log
	switch {
	case log == "" && e.DirLogs != "":
		if err := os.MkdirAll(e.DirLogs, 0o700); err != nil {
			return contratos.Unidad{}, fmt.Errorf("pm: %w", err)
		}
		log = filepath.Join(e.DirLogs, nombre+".log")
	case log != "" && !filepath.IsAbs(log):
		return contratos.Unidad{}, errors.New("pm: el log debe ser una ruta absoluta")
	}
	env := s.Env
	if e.Entorno != nil {
		env = e.Entorno(s)
	}
	spec := client.RunSpec{
		Name:   nombre,
		Dir:    s.Dir,
		Cmd:    s.Cmd,
		Env:    env,
		Limits: limitesPM(s),
		Log:    log,
	}
	if s.Dueño != "" {
		spec.Owner = DueñoPM(s.Dueño)
	}
	res, err := e.Cliente.Run(ctx, spec)
	if err != nil {
		return contratos.Unidad{}, fmt.Errorf("pm: no arrancó %s: %w", s.Cmd[0], noResponde(err))
	}
	if log != "" {
		e.recordar(nombre, log)
	}
	u := contratos.Unidad{ID: prefijoUnidad + nombre, Puertos: res.Ports, Log: log}
	if res.PID > 0 {
		u.PIDs = []int{res.PID}
	}
	return u, nil
}

// Parar detiene la unidad. Una unidad que pm ya no conoce (pm olvida los runs al
// pararlos) cuenta como parada.
func (e *Ejecutor) Parar(ctx context.Context, unidad string) error {
	nombre, err := e.nombreDe(unidad)
	if err != nil {
		return err
	}
	err = e.Cliente.Stop(ctx, nombre)
	if err == nil {
		return nil
	}
	// pm responde 400 por todo; si la unidad ya no está, no hay nada que parar.
	if rows, perr := e.Cliente.PS(ctx); perr == nil && !hayRun(rows, nombre) {
		return nil
	}
	return fmt.Errorf("pm: no se pudo parar %s: %w", nombre, err)
}

// Estado dice si la unidad vive. pm olvida un run al pararlo, así que una
// unidad que ya no aparece en su listado se devuelve como no viva (no como
// error): es lo mismo que una que terminó. Un run que murió solo sigue
// listado como «down» o «failed» hasta que se pare: tampoco está vivo.
func (e *Ejecutor) Estado(ctx context.Context, unidad string) (contratos.Estado, error) {
	nombre, err := e.nombreDe(unidad)
	if err != nil {
		return contratos.Estado{}, err
	}
	rows, err := e.Cliente.PS(ctx)
	if err != nil {
		if esNoExiste(err) {
			return contratos.Estado{}, fmt.Errorf("%s: %w", sinRutaEnPM("el listado de procesos"), contratos.ErrNoSoportado)
		}
		return contratos.Estado{}, fmt.Errorf("pm: %w", err)
	}
	for _, r := range rows {
		if !esRun(r, nombre) {
			continue
		}
		if r.Status != "up" {
			return contratos.Estado{}, nil
		}
		est := contratos.Estado{Vivo: true}
		if r.PID > 0 {
			est.PIDs = []int{r.PID}
		}
		return est, nil
	}
	return contratos.Estado{}, nil
}

// Logs devuelve el log de la unidad desde el desplazamiento dado. Si el log es
// un archivo local que esta instancia conoce (lo pidió ella con Spec.Log o
// DirLogs) se lee con desplazamiento exacto; si no, se pide a pm su cola y el
// desplazamiento se aplica sobre ese texto, que es solo una ventana de las
// últimas líneas.
func (e *Ejecutor) Logs(ctx context.Context, unidad string, desde int64) (io.ReadCloser, error) {
	nombre, err := e.nombreDe(unidad)
	if err != nil {
		return nil, err
	}
	if desde < 0 {
		return nil, errors.New("pm: desplazamiento negativo")
	}
	if f, err := e.abrirLog(nombre, desde); err == nil {
		return f, nil
	}
	txt, err := e.Cliente.Logs(ctx, nombre, lineasDeLog)
	if err != nil {
		return nil, fmt.Errorf("pm: logs de %s: %w", nombre, err)
	}
	if desde > int64(len(txt)) {
		desde = int64(len(txt))
	}
	return io.NopCloser(strings.NewReader(txt[desde:])), nil
}

// PararDueño detiene todo lo que pm tiene a nombre del dueño, y solo eso. Los
// arriendos de puertos se conservan: Liberar los suelta.
func (e *Ejecutor) PararDueño(ctx context.Context, dueño string) error {
	if dueño == "" {
		return errors.New("pm: falta el dueño")
	}
	if e.Cliente == nil {
		return ErrSinCliente
	}
	res, err := e.Cliente.Owners.Stop(ctx, DueñoPM(dueño))
	if err != nil {
		return fmt.Errorf("pm: no se pudo parar lo de %s: %w", dueño, err)
	}
	if len(res.Errors) > 0 {
		return fmt.Errorf("pm: no se pudo parar todo lo de %s: %s", dueño, strings.Join(res.Errors, "; "))
	}
	return nil
}

// EsUnidadPM dice si el ID de unidad lo dio pm.
func EsUnidadPM(unidad string) bool { return strings.HasPrefix(unidad, prefijoUnidad) }

func (e *Ejecutor) nombreDe(unidad string) (string, error) {
	if e.Cliente == nil {
		return "", ErrSinCliente
	}
	nombre, ok := strings.CutPrefix(unidad, prefijoUnidad)
	if !ok || nombre == "" {
		return "", contratos.ErrNoEncontrado
	}
	return nombre, nil
}

func (e *Ejecutor) recordar(nombre, log string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.logs == nil {
		e.logs = map[string]string{}
	}
	e.logs[nombre] = log
}

// abrirLog abre el archivo de log de la unidad si esta instancia lo conoce.
func (e *Ejecutor) abrirLog(nombre string, desde int64) (*os.File, error) {
	e.mu.Lock()
	ruta, ok := e.logs[nombre]
	e.mu.Unlock()
	if !ok && e.DirLogs != "" {
		ruta, ok = filepath.Join(e.DirLogs, nombre+".log"), true
	}
	if !ok {
		return nil, os.ErrNotExist
	}
	f, err := os.Open(ruta)
	if err != nil {
		return nil, err
	}
	if desde > 0 {
		if _, err := f.Seek(desde, io.SeekStart); err != nil {
			f.Close()
			return nil, err
		}
	}
	return f, nil
}

func esRun(r client.Row, nombre string) bool {
	return r.Status != "unclaimed" && strings.EqualFold(r.Name, nombre)
}

func hayRun(rows []client.Row, nombre string) bool {
	for _, r := range rows {
		if esRun(r, nombre) {
			return true
		}
	}
	return false
}

// limitesPM traduce los límites de la Spec a los de pm (MemoryMax y CPUQuota de systemd).
func limitesPM(s contratos.Spec) client.Limits {
	var l client.Limits
	if s.Limites.MemoriaMB > 0 {
		l.Memory = strconv.Itoa(s.Limites.MemoriaMB) + "M"
	}
	if s.Limites.CPUs > 0 {
		pct := int(s.Limites.CPUs*100 + 0.5)
		if pct < 1 {
			pct = 1
		}
		l.CPU = strconv.Itoa(pct) + "%"
	}
	return l
}

// nombreRun arma el nombre del run en pm: el de la Spec, el slug del entorno
// (para reconocerlo en `pm ls`) y un sufijo aleatorio, porque pm exige nombres
// libres y dos arranques del mismo servicio no deben chocar. Cumple la
// gramática de pm: letras, dígitos, '.', '_' y '-', al menos 1 y hasta 64.
func nombreRun(s contratos.Spec) string {
	base := segmentoPM(s.Nombre)
	if base == "" {
		base = "u"
	}
	if s.Dueño != "" {
		if slug := segmentoPM(puertosentorno.SlugDe(s.Dueño)); slug != "" {
			base += "-" + slug
		}
	}
	if len(base) > maxNombre-9 {
		base = base[:maxNombre-9]
	}
	if !alfanum(base[0]) {
		base = "u" + base[1:]
	}
	var r [4]byte
	_, _ = rand.Read(r[:])
	return base + "-" + hex.EncodeToString(r[:])
}
