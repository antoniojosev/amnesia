// Package ejecutar es la implementación propia del contrato Ejecutar: lanza
// procesos como hijos del daemon, cada uno en su propio grupo de procesos, con
// su salida en un archivo de log y el entorno mínimo del workspace.
//
// Lo que lanza sobrevive al daemon: cada unidad se anota en un registro en
// disco con el PID, la hora de inicio del proceso y la identidad del arranque
// del sistema, y al levantar el daemon Nuevo la readopta si ese PID sigue siendo
// el mismo proceso: la hora de inicio evita confundirlo con otro que reutilizó
// el PID y la identidad de arranque (boot_id en Linux) evita confundirlo con uno
// de una vida anterior del sistema, donde (PID, inicio) puede repetirse. Un
// registro de otro arranque se da por terminado y jamás se señala. Parar apaga
// el árbol completo, no solo el proceso raíz.
//
// Una unidad sigue viva mientras quede alguien de su árbol, aunque el proceso
// raíz ya haya salido: Estado y Parar miran a todos, no solo a la raíz. Cuando
// la raíz murió (p. ej. mientras el daemon estaba caído) los miembros se
// reconocen por la marca AMNESIA_UNIT=<id> de su entorno, nunca solo por el
// PID del grupo: un grupo vacío puede haber cedido su PID a otro programa.
//
// Los límites de recursos usan `systemd-run --user --scope` cuando existe; si
// no, el proceso arranca igual y se avisa de qué límite no se aplicó. Solo se
// detecta systemd cuando alguien pide un límite. Para hablar con el systemd del
// usuario, el proceso envuelto recibe XDG_RUNTIME_DIR y DBUS_SESSION_BUS_ADDRESS
// del daemon si su entorno no los trae (no son secretos; ver conSesion).
//
// El entorno del proceso lo fija Config.Entorno. El daemon pasa aquí
// workspace.EntornoProceso del workspace del dueño (cmd/amnesia/entornos.go,
// entornoDeSpec); sin él el valor por defecto es workspace.EntornoMinimo.
package ejecutar

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/shirou/gopsutil/v4/process"

	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/entorno/contratos"
	"github.com/antoniojosev/amnesia/internal/workspace"
)

var _ contratos.Ejecutar = (*Ejecutor)(nil)

// toleranciaInicio es la tolerancia al comparar horas de inicio fuera de Linux,
// donde el inicio es el CreateTime de gopsutil y es impreciso; también el margen
// con que marcados descarta lo nacido antes que la unidad. En Linux el inicio
// sale de los ticks de /proc (exactos, ver inicioDe) y la identidad de un
// proceso usa toleranciaMisma (dos ticks). No compara el comando: la identidad
// es (arranque del sistema, PID, hora de inicio) y reutilizar un PID dentro del
// mismo arranque y del mismo tick de reloj no ocurre en la práctica.
const toleranciaInicio = 2000 // ms

// Config configura un Ejecutor.
type Config struct {
	// Dir es la carpeta donde se guarda el registro de unidades (y los logs
	// cuando Spec.Log viene vacío). Es obligatoria y solo la usa este daemon.
	Dir string
	// Entorno construye el entorno completo del proceso a partir del Spec. Nil
	// = entorno mínimo (workspace.EntornoMinimo) más Spec.Env; el daemon pasa
	// aquí workspace.EntornoProceso del workspace del dueño. Nunca debe
	// heredar el entorno del daemon.
	Entorno func(Spec) []string
	// Gracia es lo que se espera entre SIGTERM y SIGKILL al parar (0 = 5 s).
	Gracia time.Duration
	// Capacidades fija lo que se sabe de systemd en vez de detectarlo (tests).
	Capacidades *Capacidades
	// Retencion es cuánto se conserva el registro (y el log por defecto) de una
	// unidad terminada antes de podarlo (0 = 7 días; negativo = nunca).
	Retencion time.Duration
	// IntervaloBarrido es cada cuánto, como mucho, consulta Estado el barrido de
	// todo /proc en busca de procesos marcados cuando la raíz sigue viva (0 = 1 s;
	// negativo = sin caché, barre en cada consulta). Parar nunca usa caché.
	IntervaloBarrido time.Duration
}

const intervaloBarridoPorDefecto = time.Second

const retencionPorDefecto = 7 * 24 * time.Hour

// pathPorDefecto resuelve programas cuando el entorno del hijo no trae PATH.
// Es fijo a propósito: nunca se cae al PATH del daemon.
const pathPorDefecto = "/usr/local/bin:/usr/bin:/bin"

// Spec es el alias de contratos.Spec, para quien solo importa este paquete.
type Spec = contratos.Spec

// registro es lo que se guarda de cada unidad. NO guarda el entorno del
// proceso: puede llevar secretos y readoptar no lo necesita.
type registro struct {
	ID        string         `json:"id"`
	Nombre    string         `json:"nombre"`
	Dueno     string         `json:"dueno,omitempty"`
	Dir       string         `json:"dir"`
	Cmd       []string       `json:"cmd"`
	PID       int            `json:"pid"`
	Inicio    int64          `json:"inicio"`             // hora de inicio estable, ver inicioDe
	Arranque  string         `json:"arranque,omitempty"` // identidad del arranque del sistema, ver idArranque
	Creado    time.Time      `json:"creado"`
	Log       string         `json:"log"`
	Limites   domain.Limites `json:"limites,omitzero"`
	Scope     string         `json:"scope,omitempty"` // unidad de systemd si se envolvió
	Avisos    []string       `json:"avisos,omitempty"`
	Terminado bool           `json:"terminado,omitempty"`
	Salida    *int           `json:"salida,omitempty"`
	Fin       time.Time      `json:"fin,omitzero"`
}

// unidad es una unidad en memoria. hijo != nil si la lanzó este daemon (y por
// tanto la supervisa con Wait); nil si se readoptó de una vida anterior.
type unidad struct {
	mu    sync.Mutex
	reg   registro
	hijo  *exec.Cmd
	hecho chan struct{} // se cierra cuando el hijo terminó (solo con hijo)

	// Último barrido de procesos marcados hecho por examinar con la raíz viva
	// (bajo mu): evita recorrer /proc entero en cada consulta de Estado.
	marcados  []int
	marcadosT time.Time
}

// Ejecutor lanza y supervisa procesos.
type Ejecutor struct {
	cfg  Config
	caps func() Capacidades

	mu       sync.Mutex
	unidades map[string]*unidad

	detecciones atomic.Int32 // veces que se sondeó systemd (lo observan los tests)
}

// Nuevo crea el Ejecutor y readopta las unidades que quedaron vivas de un
// daemon anterior. Las que ya no existen quedan marcadas como terminadas.
func Nuevo(cfg Config) (*Ejecutor, error) {
	if cfg.Dir == "" {
		return nil, errors.New("ejecutar: falta la carpeta de registro")
	}
	if cfg.Gracia <= 0 {
		cfg.Gracia = 5 * time.Second
	}
	if err := os.MkdirAll(filepath.Join(cfg.Dir, "unidades"), 0o700); err != nil {
		return nil, fmt.Errorf("ejecutar: %w", err)
	}
	e := &Ejecutor{cfg: cfg, unidades: map[string]*unidad{}}
	var once sync.Once
	var caps Capacidades
	e.caps = func() Capacidades {
		if cfg.Capacidades != nil {
			return *cfg.Capacidades
		}
		once.Do(func() {
			e.detecciones.Add(1)
			caps = Detectar(context.Background())
		})
		return caps
	}
	e.readoptar()
	return e, nil
}

// Capacidades dice qué límites de recursos puede aplicar este host.
func (e *Ejecutor) Capacidades() Capacidades { return e.caps() }

func (e *Ejecutor) rutaRegistro(id string) string {
	return filepath.Join(e.cfg.Dir, "unidades", id+".json")
}

// readoptar lee el registro en disco y deja en memoria las unidades de una vida
// anterior, vivas o no. Las terminadas hace más que Config.Retencion se podan.
func (e *Ejecutor) readoptar() {
	archivos, _ := filepath.Glob(filepath.Join(e.cfg.Dir, "unidades", "*.json"))
	ahora := time.Now()
	for _, a := range archivos {
		b, err := os.ReadFile(a)
		if err != nil {
			continue
		}
		var r registro
		if json.Unmarshal(b, &r) != nil || r.ID == "" || !idValido(r.ID) {
			continue // registro ajeno o dañado: no se toca
		}
		if e.caducado(r, ahora) {
			e.borrar(r)
			continue
		}
		u := &unidad{reg: r}
		e.unidades[r.ID] = u
		e.examinar(u) // si no queda nadie de su árbol, queda terminada
	}
}

// caducado dice si una unidad terminada superó la retención.
func (e *Ejecutor) caducado(r registro, ahora time.Time) bool {
	ret := e.cfg.Retencion
	if ret == 0 {
		ret = retencionPorDefecto
	}
	if ret < 0 || !r.Terminado {
		return false
	}
	desde := r.Fin
	if desde.IsZero() {
		desde = r.Creado
	}
	return !desde.IsZero() && ahora.Sub(desde) > ret
}

// borrar elimina el registro de una unidad y su log, este último solo si es el
// que puso el propio ejecutor (nunca un log en una ruta que pidió quien llama).
func (e *Ejecutor) borrar(r registro) {
	_ = os.Remove(e.rutaRegistro(r.ID))
	logs := filepath.Join(e.cfg.Dir, "logs")
	if rel, err := filepath.Rel(logs, r.Log); err == nil && r.Log != "" && !strings.HasPrefix(rel, "..") && !filepath.IsAbs(rel) {
		_ = os.Remove(r.Log)
	}
}

// podar quita de memoria y de disco las unidades terminadas caducadas.
func (e *Ejecutor) podar() {
	ahora := time.Now()
	e.mu.Lock()
	defer e.mu.Unlock()
	for id, u := range e.unidades {
		u.mu.Lock()
		r := u.reg
		u.mu.Unlock()
		if e.caducado(r, ahora) {
			delete(e.unidades, id)
			e.borrar(r)
		}
	}
}

func idValido(id string) bool {
	if id == "" || len(id) > 80 {
		return false
	}
	for _, c := range id {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
			return false
		}
	}
	return true
}

// guardar escribe el registro de forma atómica y con permisos de solo el dueño.
func (e *Ejecutor) guardar(r *registro) error {
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	ruta := e.rutaRegistro(r.ID)
	tmp, err := os.CreateTemp(filepath.Dir(ruta), ".reg-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), ruta)
}

func nuevoID(nombre string) string {
	var sb strings.Builder
	for _, c := range strings.ToLower(nombre) {
		switch {
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9':
			sb.WriteRune(c)
		case sb.Len() > 0 && !strings.HasSuffix(sb.String(), "-"):
			sb.WriteByte('-')
		}
		if sb.Len() >= 40 {
			break
		}
	}
	base := strings.Trim(sb.String(), "-")
	if base == "" {
		base = "u"
	}
	var r [4]byte
	_, _ = rand.Read(r[:])
	return base + "-" + hex.EncodeToString(r[:])
}

// Arrancar lanza el proceso de la Spec y devuelve enseguida. El proceso queda
// en su propio grupo, con stdout y stderr en el log y stdin en /dev/null; no
// muere con la petición que lo pidió ni con el daemon.
func (e *Ejecutor) Arrancar(ctx context.Context, s contratos.Spec) (contratos.Unidad, error) {
	if err := ctx.Err(); err != nil {
		return contratos.Unidad{}, err
	}
	if s.Compose != nil {
		return contratos.Unidad{}, fmt.Errorf("ejecutar: compose lo maneja el nivel compose, no el proceso propio: %w", contratos.ErrNoSoportado)
	}
	if len(s.Cmd) == 0 || s.Cmd[0] == "" {
		return contratos.Unidad{}, errors.New("ejecutar: falta el comando")
	}
	if s.Dir != "" {
		if fi, err := os.Stat(s.Dir); err != nil || !fi.IsDir() {
			return contratos.Unidad{}, fmt.Errorf("ejecutar: la carpeta de trabajo no existe: %s", s.Dir)
		}
	}

	id := nuevoID(s.Nombre)
	logRuta := s.Log
	if logRuta == "" {
		logRuta = filepath.Join(e.cfg.Dir, "logs", id+".log")
	}
	if err := os.MkdirAll(filepath.Dir(logRuta), 0o700); err != nil {
		return contratos.Unidad{}, fmt.Errorf("ejecutar: %w", err)
	}
	logf, err := os.OpenFile(logRuta, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return contratos.Unidad{}, fmt.Errorf("ejecutar: no se pudo abrir el log: %w", err)
	}
	defer logf.Close() // el hijo conserva su copia del descriptor

	env := e.entorno(s)
	env = append(env, marcaUnidad(id))
	var caps Capacidades // solo se sondea systemd si alguien pide un límite
	if s.Limites.MemoriaMB > 0 || s.Limites.CPUs > 0 {
		caps = e.caps()
	}
	argv, scope, avisos := envoltorio(caps, id, s.Limites, s.Cmd)
	if scope != "" {
		env = conSesion(env)
	}
	prog, err := buscar(argv[0], env)
	if err != nil {
		return contratos.Unidad{}, fmt.Errorf("ejecutar: %w", err)
	}

	cmd := exec.Command(prog, argv[1:]...)
	cmd.Dir = s.Dir
	cmd.Env = env
	cmd.Stdin = nil
	cmd.Stdout = logf
	cmd.Stderr = logf
	aislar(cmd)
	if err := cmd.Start(); err != nil {
		return contratos.Unidad{}, fmt.Errorf("ejecutar: no arrancó %s: %w", s.Cmd[0], err)
	}

	pid := cmd.Process.Pid
	inicio, err := horaInicio(pid)
	if err != nil { // ya terminó: la hora de ahora basta, el registro saldrá terminado
		inicio = inicioAhora()
	}
	u := &unidad{
		hijo:  cmd,
		hecho: make(chan struct{}),
		reg: registro{
			ID: id, Nombre: s.Nombre, Dueno: s.Dueño, Dir: s.Dir,
			Cmd: slices.Clone(s.Cmd), PID: pid, Inicio: inicio, Arranque: idArranque(), Creado: time.Now(),
			Log: logRuta, Limites: s.Limites, Scope: scope, Avisos: avisos,
		},
	}
	// Sin registro no habría readopción tras un reinicio del daemon: si no se
	// puede escribir, no dejamos corriendo algo que se perdería.
	if err := e.guardar(&u.reg); err != nil {
		senalarGrupo(pid, syscall.SIGKILL)
		senalar(pid, syscall.SIGKILL)
		_ = cmd.Wait()
		if scope != "" {
			detenerScope(ctx, scope)
		}
		return contratos.Unidad{}, fmt.Errorf("ejecutar: no se pudo guardar el registro de la unidad (el proceso se detuvo): %w", err)
	}
	e.podar()
	e.mu.Lock()
	e.unidades[id] = u
	e.mu.Unlock()
	go e.esperar(u)

	return contratos.Unidad{ID: id, PIDs: []int{pid}, Log: logRuta, Avisos: slices.Clone(avisos)}, nil
}

// esperar recoge al hijo cuando termina (evita zombis) y anota cómo salió. La
// unidad solo queda terminada si además no queda nadie de su árbol.
func (e *Ejecutor) esperar(u *unidad) {
	_ = u.hijo.Wait()
	cod := u.hijo.ProcessState.ExitCode() // -1 si murió por señal
	u.mu.Lock()
	u.reg.Salida = &cod
	e.persistir(u)
	u.mu.Unlock()
	close(u.hecho)
	e.examinar(u)
}

// persistir guarda el registro (con u.mu tomado). Si falla lo anota en los
// avisos de la unidad: no hay a quién devolver el error, pero no se calla.
func (e *Ejecutor) persistir(u *unidad) {
	if err := e.guardar(&u.reg); err != nil {
		const pref = "no se pudo guardar el registro: "
		if n := len(u.reg.Avisos); n == 0 || !strings.HasPrefix(u.reg.Avisos[n-1], pref) {
			u.reg.Avisos = append(u.reg.Avisos, pref+err.Error())
		}
	}
}

// terminar deja la unidad marcada como terminada (una sola vez).
func (e *Ejecutor) terminar(u *unidad) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if !u.reg.Terminado {
		u.reg.Terminado = true
		u.reg.Fin = time.Now()
		e.persistir(u)
	}
}

// raizViva dice si el proceso raíz de la unidad sigue siendo el mismo y está vivo.
func (e *Ejecutor) raizViva(u *unidad, r registro) bool {
	if u.hijo != nil {
		select {
		case <-u.hecho:
			return false
		default:
			return true
		}
	}
	return !r.deOtroArranque() && procesoVivo(r.PID, r.Inicio)
}

// examinar mira qué queda de la unidad. Mientras viva alguien de su árbol está
// viva, aunque la raíz ya haya salido; cuando no queda nadie queda terminada
// (y ya no se vuelve a mirar: nada puede unirse a una unidad vacía).
func (e *Ejecutor) examinar(u *unidad) (raizViva bool, ms []miembroProc, terminada bool) {
	u.mu.Lock()
	r := u.reg
	u.mu.Unlock()
	if r.Terminado {
		return false, nil, true
	}
	if r.deOtroArranque() {
		// Los PID de otro arranque no significan nada hoy: nada se señala.
		e.terminar(u)
		return false, nil, true
	}
	if e.raizViva(u, r) {
		// Se suma lo marcado: quien hizo doble fork con setsid ya no cuelga de la
		// raíz ni de su grupo, pero sigue siendo de la unidad.
		return true, arbol(r.PID, append([]int{r.PID}, e.marcadosCacheados(u, r)...)), false
	}
	if ms = miembrosSinRaiz(r); len(ms) > 0 {
		return false, ms, false
	}
	e.terminar(u)
	return false, nil, true
}

// marcadosCacheados es marcados con una caché corta por unidad. Solo la usa
// examinar con la raíz viva, donde lo marcado es un complemento (quien escapó
// del árbol con setsid): un escapado nuevo o uno que murió se refleja con el
// retraso de Config.IntervaloBarrido; arbol descarta los PID que ya no existen.
// Con la raíz muerta, y en Parar, se barre siempre en fresco.
func (e *Ejecutor) marcadosCacheados(u *unidad, r registro) []int {
	iv := e.cfg.IntervaloBarrido
	if iv == 0 {
		iv = intervaloBarridoPorDefecto
	}
	if iv > 0 {
		u.mu.Lock()
		if !u.marcadosT.IsZero() && time.Since(u.marcadosT) < iv {
			pids := slices.Clone(u.marcados)
			u.mu.Unlock()
			return pids
		}
		u.mu.Unlock()
	}
	pids := marcados(r)
	if iv > 0 {
		u.mu.Lock()
		u.marcados, u.marcadosT = slices.Clone(pids), time.Now()
		u.mu.Unlock()
	}
	return pids
}

func (e *Ejecutor) entorno(s contratos.Spec) []string {
	if e.cfg.Entorno != nil {
		return slices.Clone(e.cfg.Entorno(s))
	}
	return workspace.EntornoMinimo(s.Env)
}

// buscar resuelve el programa con el PATH del entorno del hijo (no el del daemon).
func buscar(prog string, env []string) (string, error) {
	if strings.ContainsRune(prog, '/') {
		return prog, nil
	}
	path := ""
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, "PATH="); ok {
			path = v
		}
	}
	if path == "" {
		path = pathPorDefecto
	}
	for _, d := range filepath.SplitList(path) {
		if d == "" {
			continue
		}
		p := filepath.Join(d, prog)
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() && fi.Mode()&0o111 != 0 {
			return p, nil
		}
	}
	return "", fmt.Errorf("no encuentro el programa %q en el PATH del entorno", prog)
}

func (e *Ejecutor) unidad(id string) (*unidad, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	u, ok := e.unidades[id]
	if !ok {
		return nil, contratos.ErrNoEncontrado
	}
	return u, nil
}

// Estado dice si la unidad sigue viva y qué procesos la componen. Está viva
// mientras quede alguien de su árbol, aunque el proceso raíz ya haya salido.
func (e *Ejecutor) Estado(ctx context.Context, id string) (contratos.Estado, error) {
	u, err := e.unidad(id)
	if err != nil {
		return contratos.Estado{}, err
	}
	raizViva, ms, terminada := e.examinar(u)
	u.mu.Lock()
	r := u.reg
	u.mu.Unlock()
	if terminada {
		return contratos.Estado{Salida: r.Salida, Desde: r.Creado}, nil
	}
	var pids []int
	if raizViva {
		pids = append(pids, r.PID)
	}
	var resto []int
	for _, m := range ms {
		if m.pid != r.PID {
			resto = append(resto, m.pid)
		}
	}
	slices.Sort(resto)
	return contratos.Estado{Vivo: true, PIDs: append(pids, resto...), Desde: r.Creado}, nil
}

// Logs devuelve el log de la unidad desde el desplazamiento dado. El log sigue
// existiendo después de que la unidad termina.
func (e *Ejecutor) Logs(_ context.Context, id string, desde int64) (io.ReadCloser, error) {
	u, err := e.unidad(id)
	if err != nil {
		return nil, err
	}
	if desde < 0 {
		return nil, errors.New("ejecutar: desplazamiento negativo")
	}
	u.mu.Lock()
	ruta := u.reg.Log
	u.mu.Unlock()
	f, err := os.Open(ruta)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return io.NopCloser(strings.NewReader("")), nil
		}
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

// PararDueño para todas las unidades vivas que pidió ese dueño.
func (e *Ejecutor) PararDueño(ctx context.Context, dueño string) error {
	if dueño == "" {
		return errors.New("ejecutar: falta el dueño")
	}
	e.mu.Lock()
	var ids []string
	for id, u := range e.unidades {
		u.mu.Lock()
		if u.reg.Dueno == dueño {
			ids = append(ids, id)
		}
		u.mu.Unlock()
	}
	e.mu.Unlock()
	slices.Sort(ids)
	var errs []error
	for _, id := range ids {
		if err := e.Parar(ctx, id); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// horaInicio lee la hora de inicio (ver inicioDe) del proceso pid.
func horaInicio(pid int) (int64, error) {
	p, err := process.NewProcess(int32(pid))
	if err != nil {
		return 0, err
	}
	return inicioDe(p)
}

// procesoVivo dice si pid es el proceso que arrancó a la hora dada y no es un
// zombi. Un PID reutilizado por otro proceso no cuenta como el mismo.
func procesoVivo(pid int, inicio int64) bool {
	if pid <= 0 || !existe(pid) {
		return false
	}
	p, err := process.NewProcess(int32(pid))
	if err != nil {
		return false
	}
	ct, err := inicioDe(p)
	if err != nil {
		return false
	}
	if tol := toleranciaMisma(); ct-inicio > tol || inicio-ct > tol {
		return false
	}
	return !esZombi(p)
}

func esZombi(p *process.Process) bool {
	st, err := p.Status()
	if err != nil {
		return false
	}
	for _, s := range st {
		if s == process.Zombie || s == "Z" {
			return true
		}
	}
	return false
}
