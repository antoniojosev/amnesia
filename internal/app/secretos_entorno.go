package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/entorno/contratos"
	"github.com/antoniojosev/amnesia/internal/entorno/proveedor"
	"github.com/antoniojosev/amnesia/internal/entorno/secretos"
	"github.com/antoniojosev/amnesia/internal/integraciones"
	"github.com/antoniojosev/amnesia/internal/workspace"
)

// Errores de los secretos del entorno (E3.2). La capa HTTP los traduce a códigos.
var (
	// ErrSecretosNoDisponible: no hay con qué atender la operación (compartir o
	// importar sin proveedor configurado, o kip sin instalar). Envuelve también a
	// contratos.ErrNoSoportado; el mensaje explica por qué y cómo arreglarlo.
	ErrSecretosNoDisponible = errors.New("los secretos no están disponibles para esto")
	// ErrSecretosProveedor: el proveedor (kip o el comando del workspace) falló.
	// El mensaje no cita secretos.
	ErrSecretosProveedor = errors.New("el proveedor de secretos falló")
	// ErrSecretosPendiente: la importación pendiente no existe, caducó o es de otra tarjeta.
	ErrSecretosPendiente = errors.New("no hay una importación pendiente con ese identificador")
	// ErrSecretosEnv: el .env del workspace no se puede leer ni escribir.
	ErrSecretosEnv = errors.New("no se pudo trabajar con el .env del workspace")
)

// Orígenes que declara la respuesta.
const (
	SecretosEnv     = "env"     // el .env del workspace
	SecretosComando = "comando" // un proveedor por comando
	SecretosKip     = integraciones.PresetKip
)

// Valores por defecto y topes de compartir. El preset de kip del plan es una
// lectura y un día.
const (
	TTLCompartirPorDefecto = 24 * time.Hour
	ttlCompartirMin        = time.Minute
	ttlCompartirMax        = 30 * 24 * time.Hour
	LecturasPorDefecto     = 1
	lecturasMax            = 100
	// maxEnlaceImportar acota el enlace de una petición de importar.
	maxEnlaceImportar = 4096
	// maxCompartidos acota cuántos enlaces compartidos se recuerdan por workspace.
	maxCompartidos = 50
	// plazoSecretos es lo más que dura una operación contra un proveedor.
	plazoSecretos = 60 * time.Second
	// vidaPendiente es cuánto espera en memoria una importación por confirmar.
	vidaPendiente = 10 * time.Minute
	// maxPendientes acota las importaciones por confirmar a la vez.
	maxPendientes = 16
	// nombresEnNota acota los nombres de variables que se listan en la bitácora.
	nombresEnNota = 12
	// autorSecretos es el id con que la bitácora firma estas notas.
	autorSecretos = "secretos"
)

// SecretosPreset es un adaptador de primera mano del contrato Secretos (kip).
// Además de las operaciones sabe decir, sin ejecutar nada, si se puede usar en
// este host y cómo instalarlo si no.
type SecretosPreset interface {
	contratos.Secretos
	Disponibilidad(ctx context.Context) (disponible bool, motivo, ayuda string)
}

// SecretosEntorno son los secretos de los entornos (E3.2). Las variables
// sensibles del workspace salen, por defecto, de su .env; un comando de
// `integraciones.secretos.cargar` (JSON o texto K=V) lo sustituye. Se entregan a
// los procesos que amnesia lanza, y se pueden compartir con un enlace (kip, u
// otro proveedor por comando) e importar de uno, viendo antes qué cambia.
//
// Seguridad:
//   - Quién atiende cada operación sale solo de la configuración; ninguna
//     petición aporta texto a un comando.
//   - Los valores nunca salen de aquí más que hacia el proceso del entorno: ni
//     logs, ni bitácora, ni memoria, ni respuestas de la API. La API habla de
//     NOMBRES de variables y de diferencias por nombre. La única excepción es el
//     enlace de compartir, que se entrega una vez a quien lo pidió (detrás de
//     proteger) con su clave, porque para eso se pidió.
//   - Del enlace solo se guarda (en disco y en la bitácora) lo que viene antes del
//     fragmento: sin la clave no descifra nada.
//   - Lo importado, si no se aplica en el acto, espera como mucho diez minutos
//     en la memoria del daemon (nunca en disco) para que la persona confirme.
type SecretosEntorno struct {
	// Trabajo da tarjetas y workspaces.
	Trabajo *Trabajo
	// Config da la configuración efectiva de integraciones de un workspace.
	Config func(workspace string) (integraciones.Config, error)
	// Kip arma el adaptador de kip para una ruta de binario configurada (vacía =
	// el del PATH). Nil = este daemon no lo trae.
	Kip func(ruta string) SecretosPreset
	// Dir es la carpeta donde se recuerdan los enlaces compartidos
	// (<Dir>/<workspace>/compartidos.json, permisos 0600). Vacía = no se guardan.
	Dir string
	// Plazo acota cada operación (0 = un minuto).
	Plazo time.Duration
	// Log es el registro (nil = slog.Default()).
	Log *slog.Logger
	// Ahora da la hora (nil = time.Now); se fija en los tests.
	Ahora func() time.Time

	mu         sync.Mutex
	escritura  sync.Mutex                  // serializa lo que toca el .env y el archivo de compartidos
	pendientes map[string]*pendienteImport // por identificador
}

// pendienteImport es una importación traída y por confirmar.
type pendienteImport struct {
	tablero, tarjeta string
	proveedor        string
	vars             map[string]string
	caduca           time.Time
}

// Compartido es un enlace que se compartió: lo que se recuerda de él. Nunca
// lleva el fragmento del enlace (la clave) ni los valores.
type Compartido struct {
	// Enlace es el enlace SIN su fragmento: no descifra nada.
	Enlace      string    `json:"enlace"`
	Proveedor   string    `json:"proveedor"`
	Tarjeta     string    `json:"tarjeta,omitempty"`
	Creado      time.Time `json:"creado"`
	Caduca      time.Time `json:"caduca,omitzero"`
	MaxLecturas int       `json:"max_lecturas"`
	// Variables son los nombres de lo compartido.
	Variables []string `json:"variables"`
}

// OperacionSecretos dice quién atiende una operación y si se puede usar.
type OperacionSecretos struct {
	// Proveedor es «kip» o «comando»; vacío si no hay ninguno configurado.
	Proveedor   string `json:"proveedor,omitempty"`
	Configurado bool   `json:"configurado"`
	Disponible  bool   `json:"disponible"`
	Motivo      string `json:"motivo,omitempty"`
	Ayuda       string `json:"ayuda,omitempty"`
}

// RespuestaSecretos es la respuesta de GET …/entorno/secretos.
type RespuestaSecretos struct {
	// Origen es de dónde salen las variables del entorno: «env» (el .env del
	// workspace) o «comando».
	Origen string `json:"origen"`
	// Variables son los NOMBRES de las variables que el entorno recibe al
	// lanzarse. Nunca sus valores.
	Variables []string `json:"variables"`
	// Omitidas son nombres que se cargaron pero no se entregan al entorno porque
	// los fija amnesia (AMNESIA_*, PORT).
	Omitidas []string `json:"omitidas,omitempty"`
	// ErrorCarga dice por qué no se pudieron cargar (el .env no se puede leer, el
	// comando falló). Sin valores.
	ErrorCarga  string            `json:"error_carga,omitempty"`
	Compartir   OperacionSecretos `json:"compartir"`
	Importar    OperacionSecretos `json:"importar"`
	Compartidos []Compartido      `json:"compartidos"`
}

// PeticionCompartir pide un enlace con variables del entorno.
type PeticionCompartir struct {
	// Variables son los nombres que se comparten; vacío = todas las cargadas.
	Variables []string
	// TTL es cuánto vive el enlace (0 = un día).
	TTL time.Duration
	// MaxLecturas son las veces que se puede abrir (0 = una).
	MaxLecturas int
}

// RespuestaCompartir es lo que devuelve compartir.
type RespuestaCompartir struct {
	Proveedor string `json:"proveedor"`
	// Enlace es el enlace completo, con su clave en el fragmento. Se entrega solo
	// aquí: amnesia guarda únicamente la parte anterior al fragmento.
	Enlace      string    `json:"enlace"`
	Caduca      time.Time `json:"caduca,omitzero"`
	MaxLecturas int       `json:"max_lecturas"`
	Variables   []string  `json:"variables"`
}

// PeticionImportar trae variables de un enlace al .env del workspace.
type PeticionImportar struct {
	// Enlace es el enlace completo (con su clave). Traerlo puede gastarlo: uno de
	// una lectura no se puede volver a pedir.
	Enlace string
	// Aplicar escribe en el .env en el acto. Sin Aplicar, la importación queda
	// pendiente y se confirma con su identificador.
	Aplicar bool
	// Pendiente confirma una importación que quedó pendiente (sin Enlace).
	Pendiente string
}

// RespuestaImportar es lo que devuelve importar: qué cambia, por nombre.
type RespuestaImportar struct {
	Proveedor  string              `json:"proveedor,omitempty"`
	Diferencia secretos.Diferencia `json:"diferencia"`
	// Aplicado dice que el .env se escribió. Sin cambios por aplicar es false.
	Aplicado bool `json:"aplicado"`
	// Pendiente es el identificador con que confirmar la importación (solo si no
	// se aplicó y hay cambios); caduca en PendienteCaduca.
	Pendiente       string    `json:"pendiente,omitempty"`
	PendienteCaduca time.Time `json:"pendiente_caduca,omitzero"`
	Avisos          []string  `json:"avisos,omitempty"`
}

func (s *SecretosEntorno) log() *slog.Logger {
	if s.Log != nil {
		return s.Log
	}
	return slog.Default()
}

func (s *SecretosEntorno) plazo() time.Duration {
	if s.Plazo > 0 {
		return s.Plazo
	}
	return plazoSecretos
}

func (s *SecretosEntorno) ahora() time.Time {
	if s.Ahora != nil {
		return s.Ahora()
	}
	return time.Now()
}

func (s *SecretosEntorno) config(ws string) (integraciones.Config, error) {
	if s.Config == nil {
		return integraciones.Config{}, nil
	}
	return s.Config(ws)
}

// entornoSecretos es lo que se sabe de una tarjeta para atender sus secretos.
type entornoSecretos struct {
	tablero  string
	ws       workspace.Workspace
	tj       domain.Tarjeta
	slug     string
	worktree string
	cfg      integraciones.Config
}

func (e entornoSecretos) proveedorCtx() proveedor.Contexto {
	return proveedor.Contexto{
		Workspace: e.ws.Nombre, Tarjeta: e.tj.ID, Entorno: e.slug, Worktree: e.worktree, URL: e.tj.Entorno.URL,
	}
}

func (s *SecretosEntorno) resolver(tablero, tarjeta string) (entornoSecretos, error) {
	tj, err := s.Trabajo.Svc.Tarjeta(tablero, tarjeta)
	if err != nil {
		return entornoSecretos{}, err
	}
	ws, ok := s.Trabajo.Workspace(tablero)
	if !ok {
		return entornoSecretos{}, fmt.Errorf("%w: %s", ErrSinWorkspace, tablero)
	}
	e := entornoSecretos{tablero: tablero, ws: ws, tj: tj, slug: strings.ToLower(tj.ID)}
	_, e.worktree = repoYWorktree(tj, ws)
	if e.cfg, err = s.config(ws.Nombre); err != nil {
		return entornoSecretos{}, err
	}
	return e, nil
}

// ------------------------------------------------------------------ elección

// operacion es lo elegido para una operación: el contrato que la atiende, o por
// qué no hay.
type operacion struct {
	etiqueta string // kip | comando; vacío si no hay
	contrato contratos.Secretos
	// Si no se puede usar, por qué y cómo arreglarlo.
	motivo, ayuda string
}

func (o operacion) configurada() bool { return o.etiqueta != "" }
func (o operacion) usable() bool      { return o.contrato != nil }

func (o operacion) estado() OperacionSecretos {
	return OperacionSecretos{
		Proveedor: o.etiqueta, Configurado: o.configurada(), Disponible: o.usable(),
		Motivo: o.motivo, Ayuda: o.ayuda,
	}
}

// ayudaCompartir explica cómo activar compartir.
const ayudaCompartir = "Para compartir con kip pon `integraciones.secretos.compartir: { proveedor: kip }` en config.yaml " +
	"(o en el archivo del workspace); kip es el servicio de primera mano. Con otro servicio usa " +
	"`integraciones.secretos.compartir: { comando: ./mi-proveedor.sh }`."

// ayudaImportar explica cómo activar importar.
const ayudaImportar = "Para importar enlaces de kip pon `integraciones.secretos.compartir: { proveedor: kip }` " +
	"(o `traer: { proveedor: kip }`) en config.yaml; con otro servicio usa `integraciones.secretos.traer: { comando: … }`."

// cargador elige quién carga las variables: el comando configurado o, por
// defecto, el .env del workspace.
func (e entornoSecretos) cargador() (contratos.Secretos, string) {
	if len(e.cfg.Secretos.Cargar.Comando) > 0 {
		return e.porComando(), SecretosComando
	}
	return secretos.Propio{}, SecretosEnv
}

// porComando son los proveedores por comando del workspace (solo las
// operaciones con comando responden; las demás son no soportadas).
func (e entornoSecretos) porComando() *proveedor.Secretos {
	return proveedor.SecretosDe(e.cfg.Secretos, e.ws.Raiz, workspace.EntornoProceso(e.ws, nil), e.proveedorCtx())
}

// elegirOperacion decide quién atiende compartir (o traer) con la configuración.
func (s *SecretosEntorno) elegirOperacion(ctx context.Context, e entornoSecretos, traer bool) operacion {
	o, sinConfig := e.cfg.Secretos.Compartir, ayudaCompartir
	if traer {
		sinConfig = ayudaImportar
		if !e.cfg.Secretos.Traer.Vacio() {
			o = e.cfg.Secretos.Traer
		} else if e.cfg.Secretos.Compartir.Proveedor != integraciones.PresetKip {
			// Sin traer propio, solo kip (que sabe las dos cosas) hereda: un comando de
			// compartir no tiene por qué saber traer.
			o = integraciones.Origen{}
		}
	}
	switch {
	case len(o.Comando) > 0:
		return operacion{etiqueta: SecretosComando, contrato: e.porComando()}
	case o.Proveedor == integraciones.PresetKip:
		op := operacion{etiqueta: SecretosKip}
		if s.Kip == nil {
			op.motivo = "este daemon no trae el adaptador de kip"
			return op
		}
		k := s.Kip(o.Ruta)
		if ok, motivo, ayuda := k.Disponibilidad(ctx); !ok {
			op.motivo, op.ayuda = motivo, ayuda
			return op
		}
		op.contrato = k
		return op
	}
	return operacion{motivo: "no hay un proveedor configurado para esto en este workspace", ayuda: sinConfig}
}

// noDisponible es el error de una operación que no se puede atender.
func noDisponible(o operacion) error {
	msg := o.motivo
	if o.ayuda != "" {
		msg += ". " + o.ayuda
	}
	return fmt.Errorf("%w: %w: %s", ErrSecretosNoDisponible, contratos.ErrNoSoportado, msg)
}

// errorOperacion traduce lo que devuelve un proveedor.
func errorOperacion(err error) error {
	if errors.Is(err, contratos.ErrNoSoportado) {
		return fmt.Errorf("%w: %w", ErrSecretosNoDisponible, err)
	}
	return fmt.Errorf("%w: %w", ErrSecretosProveedor, err)
}

// ------------------------------------------------------------------ cargar

// reservada dice si el nombre lo fija amnesia y por tanto no se entrega desde
// los secretos: las AMNESIA_* identifican el entorno y PORT es el puerto que
// amnesia reservó y sondea.
func reservada(nombre string) bool {
	return strings.HasPrefix(nombre, "AMNESIA_") || nombre == "PORT"
}

// inyectables separa lo que se entrega al entorno de lo que fija amnesia.
func inyectables(vars map[string]string) (entregar map[string]string, omitidas []string) {
	entregar = make(map[string]string, len(vars))
	for k, v := range vars {
		if reservada(k) {
			omitidas = append(omitidas, k)
			continue
		}
		entregar[k] = v
	}
	sort.Strings(omitidas)
	return entregar, omitidas
}

func nombresVariables(m map[string]string) []string {
	n := make([]string, 0, len(m))
	for k := range m {
		n = append(n, k)
	}
	sort.Strings(n)
	return n
}

// cargar trae las variables del workspace con el cargador configurado.
func (s *SecretosEntorno) cargar(ctx context.Context, e entornoSecretos) (vars map[string]string, origen string, err error) {
	c, origen := e.cargador()
	vars, err = c.Cargar(ctx, contratos.Workspace{Nombre: e.ws.Nombre, Raiz: e.ws.Raiz})
	return vars, origen, err
}

// Variables son las variables que el entorno recibe al lanzarlo: las del .env
// del workspace (o las del comando de cargar), sin las que fija amnesia. Devuelve
// nil, sin error, si no hay ninguna o si cargar falla: un fallo de los secretos
// nunca impide arrancar el entorno (GET …/entorno/secretos vuelve a cargar y dice
// por qué en error_carga). Se registra que falló, nunca por qué ni qué valores.
func (s *SecretosEntorno) Variables(ctx context.Context, tablero string, pl plan) map[string]string {
	cfg, err := s.config(pl.ws.Nombre)
	if err != nil {
		return nil
	}
	e := entornoSecretos{tablero: tablero, ws: pl.ws, tj: pl.tj, slug: pl.slug, worktree: pl.worktree, cfg: cfg}
	ctx, cancelar := context.WithTimeout(ctx, s.plazo())
	defer cancelar()
	vars, origen, err := s.cargar(ctx, e)
	if err != nil {
		s.log().Warn("el entorno arranca sin los secretos del workspace", "slug", e.slug, "origen", origen)
		return nil
	}
	entregar, _ := inyectables(vars)
	if len(entregar) == 0 {
		return nil
	}
	return entregar
}

// conSecretos añade a env (puede ser nil) los secretos del workspace, sin pisar
// lo que ya hay: lo que amnesia fija para el entorno manda sobre el .env.
func (e *Entornos) conSecretos(ctx context.Context, tablero string, pl plan, env map[string]string) map[string]string {
	if e.Secretos == nil {
		return env
	}
	vars := e.Secretos.Variables(ctx, tablero, pl)
	if len(vars) == 0 {
		return env
	}
	if env == nil {
		env = map[string]string{}
	}
	for k, v := range vars {
		if _, hay := env[k]; !hay {
			env[k] = v
		}
	}
	return env
}

// ------------------------------------------------------------------ estado

// Estado dice de dónde salen los secretos del entorno de la tarjeta, qué
// variables hay (por nombre) y si se puede compartir e importar. Compartir o
// importar sin proveedor no es un error: es la respuesta, con el motivo y cómo
// arreglarlo.
func (s *SecretosEntorno) Estado(ctx context.Context, tablero, tarjeta string) (RespuestaSecretos, error) {
	e, err := s.resolver(tablero, tarjeta)
	if err != nil {
		return RespuestaSecretos{}, err
	}
	ctx, cancelar := context.WithTimeout(ctx, s.plazo())
	defer cancelar()
	vars, origen, errCarga := s.cargar(ctx, e)
	r := RespuestaSecretos{
		Origen:      origen,
		Variables:   []string{},
		Compartir:   s.elegirOperacion(ctx, e, false).estado(),
		Importar:    s.elegirOperacion(ctx, e, true).estado(),
		Compartidos: s.compartidos(e.ws.Nombre),
	}
	if errCarga != nil {
		r.ErrorCarga = errCarga.Error()
		return r, nil
	}
	entregar, omitidas := inyectables(vars)
	r.Variables, r.Omitidas = nombresVariables(entregar), omitidas
	if r.Variables == nil {
		r.Variables = []string{}
	}
	return r, nil
}

// ---------------------------------------------------------------- compartir

// Compartir cifra y publica variables del entorno con el proveedor configurado
// (kip, o un comando) y devuelve el enlace. El enlace completo solo se entrega
// aquí; se recuerda (y se anota en la bitácora de la tarjeta) sin su fragmento.
//
// Sin proveedor, o con kip sin instalar, devuelve ErrSecretosNoDisponible (que
// envuelve contratos.ErrNoSoportado) con el motivo y cómo arreglarlo.
func (s *SecretosEntorno) Compartir(ctx context.Context, tablero, tarjeta string, p PeticionCompartir) (RespuestaCompartir, error) {
	e, err := s.resolver(tablero, tarjeta)
	if err != nil {
		return RespuestaCompartir{}, err
	}
	ttl, lecturas, err := validarOpcionesCompartir(p)
	if err != nil {
		return RespuestaCompartir{}, err
	}
	ctx, cancelar := context.WithTimeout(ctx, s.plazo())
	defer cancelar()
	op := s.elegirOperacion(ctx, e, false)
	if !op.usable() {
		return RespuestaCompartir{}, noDisponible(op)
	}
	vars, _, err := s.cargar(ctx, e)
	if err != nil {
		if errors.Is(err, secretos.ErrArchivo) {
			return RespuestaCompartir{}, fmt.Errorf("%w: %w", ErrSecretosEnv, err)
		}
		return RespuestaCompartir{}, fmt.Errorf("%w: cargar las variables: %w", ErrSecretosProveedor, err)
	}
	elegidas, err := elegirVariables(vars, p.Variables)
	if err != nil {
		return RespuestaCompartir{}, err
	}
	l, err := op.contrato.Compartir(ctx, elegidas, contratos.OpcionesCompartir{TTL: ttl, MaxLecturas: lecturas})
	if err != nil {
		return RespuestaCompartir{}, errorOperacion(err)
	}
	if strings.TrimSpace(l.URL) == "" {
		return RespuestaCompartir{}, fmt.Errorf("%w: el proveedor no devolvió un enlace", ErrSecretosProveedor)
	}
	caduca := l.Caduca
	if caduca.IsZero() {
		caduca = s.ahora().Add(ttl).UTC()
	}
	nombres := nombresVariables(elegidas)
	c := Compartido{
		Enlace: SinFragmento(l.URL), Proveedor: op.etiqueta, Tarjeta: e.tj.ID,
		Creado: s.ahora().UTC(), Caduca: caduca, MaxLecturas: lecturas, Variables: nombres,
	}
	s.recordarCompartido(e.ws.Nombre, c)
	s.nota(ctx, e, fmt.Sprintf("Secretos compartidos con %s: %s. Enlace sin su clave: %s. Caduca %s, máximo %s.",
		op.etiqueta, cuentaNombres(len(nombres), "variable", "variables", nombres), c.Enlace,
		caduca.UTC().Format(time.RFC3339), cuenta(lecturas, "lectura", "lecturas")))
	return RespuestaCompartir{Proveedor: op.etiqueta, Enlace: l.URL, Caduca: caduca, MaxLecturas: lecturas, Variables: nombres}, nil
}

// SinFragmento quita del enlace el fragmento (#…), que es donde va la clave.
func SinFragmento(enlace string) string {
	base, _, _ := strings.Cut(enlace, "#")
	return base
}

func validarOpcionesCompartir(p PeticionCompartir) (ttl time.Duration, lecturas int, err error) {
	ttl, lecturas = p.TTL, p.MaxLecturas
	if ttl == 0 {
		ttl = TTLCompartirPorDefecto
	}
	if lecturas == 0 {
		lecturas = LecturasPorDefecto
	}
	if ttl < ttlCompartirMin || ttl > ttlCompartirMax {
		return 0, 0, fmt.Errorf("%w: ttl_s debe estar entre %d y %d segundos", ErrEntornoPeticion, int(ttlCompartirMin/time.Second), int(ttlCompartirMax/time.Second))
	}
	if lecturas < 1 || lecturas > lecturasMax {
		return 0, 0, fmt.Errorf("%w: max_lecturas debe estar entre 1 y %d", ErrEntornoPeticion, lecturasMax)
	}
	return ttl, lecturas, nil
}

// elegirVariables aplica la selección por nombre a las cargadas. Sin selección,
// todas (salvo las que fija amnesia: no son secretos de la persona).
func elegirVariables(vars map[string]string, nombres []string) (map[string]string, error) {
	out := map[string]string{}
	if len(nombres) == 0 {
		for k, v := range vars {
			if !reservada(k) {
				out[k] = v
			}
		}
	} else {
		for _, n := range nombres {
			v, hay := vars[n]
			if !hay || reservada(n) {
				// El nombre sí se puede citar: lo escribió quien pregunta y no es un valor.
				return nil, fmt.Errorf("%w: no hay una variable %q para compartir", ErrEntornoPeticion, n)
			}
			out[n] = v
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%w: no hay variables que compartir (el .env del workspace está vacío o no existe)", ErrEntornoPeticion)
	}
	return out, nil
}

// --------------------------------------------------------------- importar

// Importar trae variables de un enlace y las suma al .env del workspace, y dice
// qué cambia por nombre (nuevas, cambiadas, iguales, solo locales; nunca
// valores). Con Aplicar escribe en el acto; sin él, la importación queda
// pendiente (en memoria, diez minutos) y se confirma con su identificador: así
// un enlace de una lectura no se gasta antes de que la persona vea el diff.
// Nunca borra variables del .env.
func (s *SecretosEntorno) Importar(ctx context.Context, tablero, tarjeta string, p PeticionImportar) (RespuestaImportar, error) {
	e, err := s.resolver(tablero, tarjeta)
	if err != nil {
		return RespuestaImportar{}, err
	}
	if p.Pendiente != "" {
		if p.Enlace != "" {
			return RespuestaImportar{}, fmt.Errorf("%w: pasa el enlace o el identificador pendiente, no los dos", ErrEntornoPeticion)
		}
		return s.confirmar(ctx, e, p.Pendiente)
	}
	enlace := strings.TrimSpace(p.Enlace)
	if enlace == "" {
		return RespuestaImportar{}, fmt.Errorf("%w: falta el enlace", ErrEntornoPeticion)
	}
	if len(enlace) > maxEnlaceImportar {
		return RespuestaImportar{}, fmt.Errorf("%w: el enlace es demasiado largo", ErrEntornoPeticion)
	}
	ctx, cancelar := context.WithTimeout(ctx, s.plazo())
	defer cancelar()
	op := s.elegirOperacion(ctx, e, true)
	if !op.usable() {
		return RespuestaImportar{}, noDisponible(op)
	}
	vars, err := op.contrato.Traer(ctx, enlace)
	if err != nil {
		return RespuestaImportar{}, errorOperacion(err)
	}
	vars, _ = inyectables(vars)
	if len(vars) == 0 {
		return RespuestaImportar{}, fmt.Errorf("%w: el enlace no trae variables que importar", ErrSecretosProveedor)
	}
	s.escritura.Lock()
	defer s.escritura.Unlock()
	local, err := secretos.Leer(e.ws.Raiz)
	if err != nil {
		return RespuestaImportar{}, fmt.Errorf("%w: %w", ErrSecretosEnv, err)
	}
	r := RespuestaImportar{Proveedor: op.etiqueta, Diferencia: secretos.Comparar(local, vars), Avisos: s.avisosImportar(e)}
	if p.Aplicar {
		return s.aplicar(ctx, e, op.etiqueta, vars, r)
	}
	if !r.Diferencia.Hay() {
		return r, nil // nada que confirmar
	}
	r.Pendiente, r.PendienteCaduca = s.guardarPendiente(tablero, tarjeta, op.etiqueta, vars)
	return r, nil
}

// confirmar aplica una importación que quedó pendiente. La pendiente solo se
// consume cuando se aplicó (o no había nada que cambiar): si el .env no se lee o
// no se puede escribir, o la pide otra tarjeta, sigue ahí, porque el enlace de
// una lectura ya se gastó al traerla y no habría cómo recuperarla. Se mira y se
// consume con el cerrojo de escritura tomado, así que una confirmación sigue
// valiendo una vez aunque lleguen varias a la vez.
func (s *SecretosEntorno) confirmar(ctx context.Context, e entornoSecretos, id string) (RespuestaImportar, error) {
	s.escritura.Lock()
	defer s.escritura.Unlock()
	pend, ok := s.verPendiente(id)
	if !ok || pend.tablero != e.tablero || pend.tarjeta != e.tj.ID {
		return RespuestaImportar{}, ErrSecretosPendiente
	}
	local, err := secretos.Leer(e.ws.Raiz)
	if err != nil {
		return RespuestaImportar{}, fmt.Errorf("%w: %w", ErrSecretosEnv, err)
	}
	// El .env pudo cambiar desde que se vio el diff: se calcula de nuevo sobre lo de ahora.
	r := RespuestaImportar{Proveedor: pend.proveedor, Diferencia: secretos.Comparar(local, pend.vars), Avisos: s.avisosImportar(e)}
	r, err = s.aplicar(ctx, e, pend.proveedor, pend.vars, r)
	if err != nil {
		return RespuestaImportar{}, err
	}
	s.olvidarPendiente(id)
	return r, nil
}

// aplicar escribe las variables en el .env (con el cerrojo de escritura
// tomado) y lo anota en la bitácora. Sin cambios no toca el archivo.
func (s *SecretosEntorno) aplicar(ctx context.Context, e entornoSecretos, prov string, vars map[string]string, r RespuestaImportar) (RespuestaImportar, error) {
	if !r.Diferencia.Hay() {
		return r, nil
	}
	if err := secretos.Mezclar(e.ws.Raiz, vars); err != nil {
		return RespuestaImportar{}, fmt.Errorf("%w: %w", ErrSecretosEnv, err)
	}
	r.Aplicado = true
	d := r.Diferencia
	partes := []string{}
	if n := len(d.Nuevas); n > 0 {
		partes = append(partes, cuentaNombres(n, "nueva", "nuevas", d.Nuevas))
	}
	if n := len(d.Cambiadas); n > 0 {
		partes = append(partes, cuentaNombres(n, "cambiada", "cambiadas", d.Cambiadas))
	}
	if n := len(d.Iguales); n > 0 {
		partes = append(partes, cuenta(n, "igual", "iguales"))
	}
	s.nota(ctx, e, fmt.Sprintf("Secretos importados con %s al %s del workspace: %s. Sin valores ni enlace en esta nota.",
		prov, secretos.Archivo, strings.Join(partes, ", ")))
	return r, nil
}

// avisosImportar dice lo que la persona debe saber de dónde cae lo importado.
func (s *SecretosEntorno) avisosImportar(e entornoSecretos) []string {
	if _, origen := e.cargador(); origen == SecretosComando {
		return []string{"Este workspace carga sus secretos con un comando (integraciones.secretos.cargar): " +
			"el .env que se escribe no se entrega al entorno mientras siga configurado así."}
	}
	return nil
}

func (s *SecretosEntorno) guardarPendiente(tablero, tarjeta, prov string, vars map[string]string) (string, time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ahora := s.ahora()
	for k, p := range s.pendientes {
		if !p.caduca.After(ahora) {
			delete(s.pendientes, k)
		}
	}
	if s.pendientes == nil {
		s.pendientes = map[string]*pendienteImport{}
	}
	for len(s.pendientes) >= maxPendientes { // se suelta la más antigua en caducar
		var viejo string
		for k, p := range s.pendientes {
			if viejo == "" || p.caduca.Before(s.pendientes[viejo].caduca) {
				viejo = k
			}
		}
		delete(s.pendientes, viejo)
	}
	var b [16]byte
	_, _ = rand.Read(b[:])
	id := hex.EncodeToString(b[:])
	caduca := ahora.Add(vidaPendiente)
	s.pendientes[id] = &pendienteImport{tablero: tablero, tarjeta: tarjeta, proveedor: prov, vars: vars, caduca: caduca}
	return id, caduca.UTC()
}

// verPendiente devuelve la importación pendiente sin consumirla. Una caducada se
// olvida y cuenta como inexistente.
func (s *SecretosEntorno) verPendiente(id string) (*pendienteImport, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.pendientes[id]
	if !ok {
		return nil, false
	}
	if !p.caduca.After(s.ahora()) {
		delete(s.pendientes, id)
		return nil, false
	}
	return p, true
}

// olvidarPendiente consume la importación pendiente (una confirmación vale una vez).
func (s *SecretosEntorno) olvidarPendiente(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.pendientes, id)
}

// ------------------------------------------------------- enlaces compartidos

func (s *SecretosEntorno) archivoCompartidos(ws string) string {
	if s.Dir == "" {
		return ""
	}
	return filepath.Join(s.Dir, carpetaSegura(ws), "compartidos.json")
}

func (s *SecretosEntorno) leerCompartidos(ws string) []Compartido {
	ruta := s.archivoCompartidos(ws)
	if ruta == "" {
		return nil
	}
	b, err := os.ReadFile(ruta)
	if err != nil {
		return nil
	}
	var l []Compartido
	if json.Unmarshal(b, &l) != nil {
		return nil // dañado: se empieza de nuevo
	}
	return l
}

// compartidos son los enlaces que se compartieron en el workspace, el más
// reciente primero.
func (s *SecretosEntorno) compartidos(ws string) []Compartido {
	s.escritura.Lock()
	defer s.escritura.Unlock()
	l := s.leerCompartidos(ws)
	slices.Reverse(l)
	if l == nil {
		l = []Compartido{}
	}
	return l
}

func (s *SecretosEntorno) recordarCompartido(ws string, c Compartido) {
	ruta := s.archivoCompartidos(ws)
	if ruta == "" {
		return
	}
	s.escritura.Lock()
	defer s.escritura.Unlock()
	l := append(s.leerCompartidos(ws), c)
	if len(l) > maxCompartidos {
		l = l[len(l)-maxCompartidos:]
	}
	if err := escribirPrivado(ruta, l); err != nil {
		s.log().Warn("guardar los enlaces compartidos del workspace", "workspace", ws, "err", err)
	}
}

// ------------------------------------------------------------------ bitácora

// nota deja una línea en la bitácora de la tarjeta. Nunca lleva valores, la
// clave del enlace ni el enlace completo.
func (s *SecretosEntorno) nota(ctx context.Context, e entornoSecretos, texto string) {
	autor := domain.Autor{Tipo: domain.AutorSistema, ID: autorSecretos}
	if err := s.Trabajo.Svc.Nota(ctx, e.tablero, e.tj.ID, autor, texto); err != nil {
		s.log().Warn("anotar los secretos en la bitácora de la tarjeta", "tarjeta", e.tj.ID, "err", err)
	}
}

func cuenta(n int, singular, plural string) string {
	if n == 1 {
		return fmt.Sprintf("1 %s", singular)
	}
	return fmt.Sprintf("%d %s", n, plural)
}

// cuentaNombres es «3 variables (A, B, C)» con los nombres acotados.
func cuentaNombres(n int, singular, plural string, nombres []string) string {
	txt := cuenta(n, singular, plural)
	if len(nombres) == 0 {
		return txt
	}
	lista := nombres
	resto := 0
	if len(lista) > nombresEnNota {
		lista, resto = lista[:nombresEnNota], len(lista)-nombresEnNota
	}
	txt += " (" + strings.Join(lista, ", ")
	if resto > 0 {
		txt += fmt.Sprintf(" y %d más", resto)
	}
	return txt + ")"
}
