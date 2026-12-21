package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/antoniojosev/amnesia/internal/canal"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/entorno/manifiesto"
	"github.com/antoniojosev/amnesia/internal/entorno/nivel"
	"github.com/antoniojosev/amnesia/internal/entorno/pruebas"
	"github.com/antoniojosev/amnesia/internal/integraciones"
	"github.com/antoniojosev/amnesia/internal/memoria"
)

// Errores de las pruebas de una tarjeta (E2.5). La capa HTTP los traduce a códigos.
var (
	// ErrTestsSinComando: el manifiesto del repo no declara tests.
	ErrTestsSinComando = errors.New("el manifiesto no declara tests")
	// ErrTestsEnCurso: la tarjeta ya tiene una corrida de pruebas en marcha.
	ErrTestsEnCurso = errors.New("la tarjeta ya está corriendo sus tests")
)

// MiembroLogTests es el nombre con que la salida de las pruebas aparece entre
// los logs del entorno (el archivo tests.log de la carpeta de estado).
const MiembroLogTests = "tests"

// archivoLogTests es el log de las pruebas dentro de la carpeta de estado del
// entorno. Los logs unificados lo recogen por ser un *.log de esa carpeta.
const archivoLogTests = MiembroLogTests + ".log"

// PeticionTests identifica de qué tarjeta se corren las pruebas.
type PeticionTests struct {
	Tablero string
	Tarjeta string
	// Repo es el repo de la tarjeta cuyas pruebas se corren. Vacío: el único de
	// la tarjeta; si tiene varios, hay que decirlo.
	Repo string
	// Sesion es la sesión de agente que pide la corrida, si la pide una: ya recibe
	// el resultado como respuesta y el canal no se lo repite como aviso.
	Sesion string
}

// ResultadoTests es lo que devuelve correr las pruebas de una tarjeta.
type ResultadoTests struct {
	Tarjeta string `json:"tarjeta"`
	Repo    string `json:"repo"`
	pruebas.Resultado
	// Linea es el resumen de una frase («tests: 42 ok, 1 falló»), el mismo que
	// quedó en la bitácora y que lleva el cierre de la tarjeta.
	Linea string `json:"linea"`
	// Observacion es el id de la observación «hecho» que quedó en la memoria
	// (vacío si este daemon no tiene memoria).
	Observacion string `json:"observacion,omitempty"`
	// Log es el miembro de los logs del entorno donde está la salida completa.
	Log string `json:"log"`
}

// Tests corre las pruebas de la tarjeta: el comando de `tests:` del manifiesto
// de su repo, en el worktree de la tarjeta, sobre el contrato Ejecutar y con los
// límites del manifiesto (memoria y CPU), más un tope de tiempo y de salida. La
// salida va a tests.log en la carpeta de estado del entorno, que los logs del
// entorno ya muestran. Cuando terminan, el resultado queda como observación
// «hecho» en la memoria del workspace y, reflejada, en la bitácora de la tarjeta.
//
// Bloquea hasta que las pruebas terminan; si ctx se cancela las detiene y no
// registra nada. Una sola corrida por tarjeta a la vez: pedir otra mientras
// corre es ErrTestsEnCurso. No hace falta que el entorno esté en marcha.
//
// Seguridad: el comando sale solo del manifiesto (que vive en el workspace, no en
// el repo) y se divide en argumentos sin intérprete; ninguna petición aporta
// texto a él. Lo que se registra es el resumen (conteo, duración y nombres de
// pruebas fallidas); nunca el comando, el entorno del proceso ni líneas de su
// salida, que puede llevar secretos.
func (e *Entornos) Tests(ctx context.Context, p PeticionTests) (ResultadoTests, error) {
	if err := e.abierto(); err != nil {
		return ResultadoTests{}, err
	}
	tj, err := e.Trabajo.Svc.Tarjeta(p.Tablero, p.Tarjeta)
	if err != nil {
		return ResultadoTests{}, err
	}
	if e.Ejecutar == nil {
		return ResultadoTests{}, fmt.Errorf("%w: sin ejecutor de procesos", ErrEntornosNoDisponibles)
	}
	pl, err := e.armar(p.Tablero, tj, p.Repo)
	if err != nil {
		return ResultadoTests{}, err
	}
	if strings.TrimSpace(pl.m.Tests) == "" {
		return ResultadoTests{}, fmt.Errorf("%w de %q: declara tests: en el manifiesto de entorno del repo (por ejemplo «tests: go test ./...»)", ErrTestsSinComando, pl.repo)
	}
	args, err := integraciones.Dividir(pl.m.Tests)
	if err != nil || len(args) == 0 {
		return ResultadoTests{}, fmt.Errorf("%w: tests: no es un comando válido", manifiesto.ErrInvalido)
	}
	dir, err := nivel.Carpeta(pl.worktree, pl.m.Dir)
	if err != nil {
		return ResultadoTests{}, err
	}
	lim, err := nivel.Limites(pl.m.Limites)
	if err != nil {
		return ResultadoTests{}, err
	}

	clave := claveEntorno(p.Tablero, tj.ID)
	if !e.tomarTests(clave) {
		return ResultadoTests{}, fmt.Errorf("%w: espera a que termine", ErrTestsEnCurso)
	}
	defer e.soltarTests(clave)

	if err := os.MkdirAll(pl.estadoDir, 0o700); err != nil {
		return ResultadoTests{}, fmt.Errorf("carpeta de estado del entorno: %w", err)
	}
	log := filepath.Join(pl.estadoDir, archivoLogTests)
	tope := e.MaxLogTests
	if tope <= 0 {
		tope = pruebas.MaxLogPorDefecto
	}
	presupuesto := prepararLogTests(log, tope)
	res, err := pruebas.Correr(ctx, e.Ejecutar, pruebas.Pedido{
		Nombre: pl.slug + "-tests", Dueño: pl.dueño, Dir: dir, Cmd: args, Limites: lim, Log: log,
		Env: map[string]string{
			// Las marcas del entorno, para que el comando sepa de quién es; CI evita los
			// modos interactivos (watch) de los ejecutores de pruebas.
			"AMNESIA_ENV": pl.slug, "AMNESIA_CARD": pl.tj.ID, "AMNESIA_WORKSPACE": pl.ws.Nombre,
			"AMNESIA_WORKTREE": pl.worktree, "CI": "true",
		},
		Tope: e.TopeTests, MaxLog: presupuesto, Paso: e.PasoTests,
	})
	if err != nil {
		return ResultadoTests{}, err
	}

	// Registrar no depende de que quien pidió siga ahí: las pruebas ya corrieron.
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	out := ResultadoTests{Tarjeta: pl.tj.ID, Repo: pl.repo, Resultado: res, Linea: res.Linea(), Log: MiembroLogTests}
	var avisos []string
	out.Observacion, avisos = e.registrarTests(rctx, p.Tablero, pl, res)
	out.Avisos = append(out.Avisos, avisos...)
	e.recordarTests(clave, res)
	// Lo que la corrida dice a las sesiones que siguen la tarjeta (menos a quien la pidió).
	e.Trabajo.Avisos.AlResultadoDeTests(p.Tablero, pl.tj.ID, p.Sesion, canal.ResultadoTests{
		Paso: res.Paso(), Resumen: resumenTests(res), Fallidos: res.Fallidos, Total: res.Fallo, Fecha: e.Trabajo.ahora(),
	})
	return out, nil
}

// resumenTests es el conteo de una corrida sin el prefijo «tests: ».
func resumenTests(res pruebas.Resultado) string { return strings.TrimPrefix(res.Linea(), "tests: ") }

// recordarTests guarda el último resultado de tests de la tarjeta: es lo que la
// señal del entorno cuenta mientras no pasen. Vive en memoria (se pierde al
// reiniciar el daemon).
func (e *Entornos) recordarTests(clave string, res pruebas.Resultado) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.vistos == nil {
		e.vistos = map[string]TestsVistos{}
	}
	e.vistos[clave] = TestsVistos{
		Cuando: e.Trabajo.ahora(), Paso: res.Paso(), Resumen: resumenTests(res),
		Fallidos: append([]string(nil), res.Fallidos...), Total: res.Fallo,
	}
}

func (e *Entornos) olvidarTests(clave string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	delete(e.vistos, clave)
}

// UltimosTests es el último resultado de tests de la tarjeta que corrió este daemon
// (nil si no se corrieron).
func (e *Entornos) UltimosTests(tablero, tarjeta string) *TestsVistos {
	if e == nil {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	v, ok := e.vistos[claveEntorno(tablero, tarjeta)]
	if !ok {
		return nil
	}
	return &v
}

// prepararLogTests deja el tests.log listo para otra corrida y devuelve cuántos
// bytes de salida puede escribir esa corrida. Las corridas se agregan al mismo
// archivo, y el tope de salida cuenta lo de cada una: sin más, un archivo de casi
// el tope más una corrida llena llegaba al doble. Por eso, si lo que ya hay pasa
// de la mitad del tope, se descarta antes de empezar (la memoria y la bitácora
// conservan el resumen de cada corrida), y la corrida recibe como presupuesto lo
// que falta hasta el tope: el archivo no pasa de él, y cada corrida tiene al
// menos la mitad. tope es el efectivo (Entornos.MaxLogTests o el de por defecto).
func prepararLogTests(ruta string, tope int64) (presupuesto int64) {
	var previo int64
	if fi, err := os.Stat(ruta); err == nil {
		previo = fi.Size()
	}
	if previo > tope/2 {
		if err := os.Remove(ruta); err != nil && !errors.Is(err, os.ErrNotExist) {
			return tope // no se pudo rotar: la corrida no queda sin salida por eso
		}
		previo = 0
	}
	return max(tope-previo, 1)
}

func (e *Entornos) tomarTests(clave string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.tests[clave] {
		return false
	}
	if e.tests == nil {
		e.tests = map[string]bool{}
	}
	e.tests[clave] = true
	return true
}

func (e *Entornos) soltarTests(clave string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	delete(e.tests, clave)
}

// textoTests es lo que queda escrito del resultado: el resumen, cuánto tardó y,
// si fallaron, los nombres de las pruebas. Una sola línea, para la bitácora.
func textoTests(res pruebas.Resultado) string {
	var b strings.Builder
	b.WriteString(res.Linea())
	fmt.Fprintf(&b, " en %s", res.Duracion.Round(100*time.Millisecond))
	if n := len(res.Fallidos); n > 0 && res.Fallo > 0 {
		fmt.Fprintf(&b, ". Fallaron: %s", strings.Join(res.Fallidos, ", "))
		if res.Fallo > n {
			fmt.Fprintf(&b, " y %d más", res.Fallo-n)
		}
	}
	fmt.Fprintf(&b, ". Salida completa en los logs del entorno (%s).", MiembroLogTests)
	return b.String()
}

// registrarTests deja el resultado en la memoria del workspace como observación
// «hecho» de la tarjeta (de autor «tests»), que se refleja en su bitácora. Sin
// memoria, o si esta falla, la nota va directo a la bitácora de la tarjeta.
// Devuelve el id de la observación y los avisos de lo que no se pudo guardar.
func (e *Entornos) registrarTests(ctx context.Context, tablero string, pl plan, res pruebas.Resultado) (string, []string) {
	texto := textoTests(res)
	autor := domain.Autor{Tipo: domain.AutorSistema, ID: domain.AutorObsTests}
	notaDirecta := func() error { return e.Trabajo.Svc.Nota(ctx, tablero, pl.tj.ID, autor, texto) }

	mem := e.Trabajo.ServicioMemoria()
	if mem == nil {
		if err := notaDirecta(); err != nil {
			return "", []string{"No se pudo anotar el resultado en la bitácora de la tarjeta: " + err.Error()}
		}
		return "", []string{"Este daemon no tiene memoria: el resultado solo quedó en la bitácora de la tarjeta."}
	}
	r, err := mem.Observar(ctx, memoria.Peticion{
		Observacion: domain.Observacion{
			Workspace: pl.ws.Nombre, Autor: domain.AutorObsTests, Tipo: domain.ObsHecho,
			Titulo: res.Linea(), Texto: texto, Repo: pl.repo, Tarjeta: pl.tj.ID,
		},
		Tablero: tablero, Autor: autor,
	})
	if err != nil {
		e.log().Warn("guardar el resultado de los tests en la memoria", "tarjeta", pl.tj.ID, "err", err)
		avisos := []string{"No se pudo guardar el resultado en la memoria: " + err.Error()}
		if err := notaDirecta(); err != nil {
			avisos = append(avisos, "Tampoco en la bitácora de la tarjeta: "+err.Error())
		}
		return "", avisos
	}
	if r.ErrReflejo != nil {
		e.log().Warn("reflejar el resultado de los tests en la tarjeta", "tarjeta", pl.tj.ID, "err", r.ErrReflejo)
		return r.Observacion.ID, []string{"El resultado quedó en la memoria pero no en la bitácora de la tarjeta: " + r.ErrReflejo.Error()}
	}
	return r.Observacion.ID, nil
}
