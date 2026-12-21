package pruebas

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/entorno/contratos"
)

// Valores por omisión de los límites de una corrida.
const (
	TopePorDefecto   = 15 * time.Minute
	MaxLogPorDefecto = 64 << 20 // bytes de salida de una corrida
	pasoPorDefecto   = 200 * time.Millisecond
	// pasoTamaño es cada cuánto se mira cuánto lleva escrito el log: es barato
	// (un stat) y de él depende cuánto se pasa del tope una salida desbordada.
	pasoTamaño      = 50 * time.Millisecond
	maxFallosEstado = 10 // consultas seguidas en que el ejecutor no responde
)

// Estados de una corrida.
const (
	EstadoPaso        = "paso"
	EstadoFallo       = "fallo"
	EstadoTope        = "tope"        // se cortó por pasar el tiempo máximo
	EstadoExcedido    = "excedido"    // se cortó por escribir más salida que el tope
	EstadoDesconocido = "desconocido" // terminó, pero el ejecutor no dijo cómo
)

// ErrNoArranco lo devuelve Correr cuando el comando de pruebas no pudo
// lanzarse (el programa no está en el PATH, la carpeta no existe…). No es un
// resultado de las pruebas: es la persona quien tiene que arreglar el manifiesto.
var ErrNoArranco = errors.New("no se pudieron lanzar las pruebas")

// Pedido es lo que hace falta para correr las pruebas.
type Pedido struct {
	// Nombre de la unidad (p. ej. «nub-144 tests»).
	Nombre string
	// Dueño es quien lo pide: amnesia/<workspace>/<tarjeta>.
	Dueño string
	// Dir es la carpeta donde corren; ya resuelta y dentro del worktree.
	Dir string
	// Cmd es el programa y sus argumentos, tal como salen del manifiesto.
	Cmd []string
	// Env es el entorno extra del proceso. Nunca se registra.
	Env map[string]string
	// Limites de CPU y memoria del proceso (los aplica el ejecutor).
	Limites domain.Limites
	// Log es el archivo donde va la salida. Si ya existe, la salida de esta
	// corrida es lo que se agrega al final.
	Log string
	// Tope es el tiempo máximo de la corrida (0 = TopePorDefecto).
	Tope time.Duration
	// MaxLog es el máximo de bytes de salida de la corrida (0 = MaxLogPorDefecto).
	// Es un tope blando: se mira cada pocos milisegundos y se corta al pasarlo,
	// así que un proceso que escribe sin pausa lo rebasa por lo que escriba entre
	// dos miradas.
	MaxLog int64
	// Paso es cada cuánto se mira si terminó (0 = 200 ms).
	Paso time.Duration
}

// Resultado es lo que dejó una corrida de pruebas.
type Resultado struct {
	Estado string `json:"estado"`
	Conteo
	// Salida es el código de salida; nulo si el ejecutor no lo supo decir o la
	// corrida se cortó.
	Salida   *int          `json:"salida,omitempty"`
	Duracion time.Duration `json:"duracion_ns"`
	// Tope es el límite de tiempo que regía.
	Tope time.Duration `json:"tope_ns"`
	// Avisos son frases para la persona sobre lo que no se pudo aplicar (un
	// límite de recursos que este host no soporta, por ejemplo).
	Avisos []string `json:"avisos,omitempty"`
}

// Paso dice si las pruebas pasaron todas: terminaron bien y no se cortaron.
func (r Resultado) Paso() bool { return r.Estado == EstadoPaso }

// Linea es el resumen de una frase del resultado, con la forma «tests: 42 ok, 1
// falló» cuando se pudo contar. Es lo que va a la bitácora, a la memoria y al
// cierre de la tarjeta.
func (r Resultado) Linea() string {
	var b strings.Builder
	b.WriteString("tests: ")
	switch {
	case r.Contado:
		fmt.Fprintf(&b, "%d ok, %d falló", r.Ok, r.Fallo)
		if r.Unidad == UnidadPaquetes {
			b.WriteString(" (paquetes)")
		}
	case r.Estado == EstadoPaso:
		b.WriteString("ok (sin conteo)")
	case r.Estado == EstadoFallo:
		b.WriteString("falló (sin conteo")
		if r.Salida != nil {
			fmt.Fprintf(&b, ", salida %d", *r.Salida)
		}
		b.WriteString(")")
	case r.Estado == EstadoTope:
		fmt.Fprintf(&b, "cortados a los %s (sin conteo)", redondear(r.Tope))
	case r.Estado == EstadoExcedido:
		b.WriteString("cortados por exceso de salida (sin conteo)")
	default:
		b.WriteString("terminaron (sin conteo ni código de salida)")
	}
	switch {
	case r.Estado == EstadoTope && r.Contado:
		fmt.Fprintf(&b, " (cortados a los %s)", redondear(r.Tope))
	case r.Estado == EstadoExcedido && r.Contado:
		b.WriteString(" (cortados por exceso de salida)")
	case r.Estado == EstadoFallo && r.Contado && r.Fallo == 0:
		// Nada fallado en el conteo, pero el proceso salió con error: el conteo no lo cuenta todo.
		if r.Salida != nil {
			fmt.Fprintf(&b, " (salió con error %d)", *r.Salida)
		} else {
			b.WriteString(" (salió con error)")
		}
	}
	return b.String()
}

func redondear(d time.Duration) string {
	if d >= time.Second {
		return d.Round(time.Second).String()
	}
	return d.String()
}

// Correr lanza el comando de pruebas por el ejecutor, espera a que termine (o a
// que pase el tope de tiempo o de salida) y cuenta su salida. La salida queda en
// Pedido.Log, que es la que muestran los logs del entorno.
//
// El comando se pasa al ejecutor ya dividido en argumentos: nada de lo que
// llegue por una petición forma parte de él. Si ctx se cancela se detienen las
// pruebas y se devuelve su error. Al terminar siempre se para la unidad, para
// que no quede nada vivo ni listado en el gestor de procesos.
func Correr(ctx context.Context, ej contratos.Ejecutar, p Pedido) (Resultado, error) {
	if ej == nil {
		return Resultado{}, errors.New("pruebas: falta el ejecutor")
	}
	tope, maxLog, paso := p.Tope, p.MaxLog, p.Paso
	if tope <= 0 {
		tope = TopePorDefecto
	}
	if maxLog <= 0 {
		maxLog = MaxLogPorDefecto
	}
	if paso <= 0 {
		paso = pasoPorDefecto
	}
	desde := tamaño(p.Log) // lo que ya había: no es de esta corrida

	inicio := time.Now()
	u, err := ej.Arrancar(ctx, contratos.Spec{
		Nombre: p.Nombre, Dir: p.Dir, Cmd: p.Cmd, Env: p.Env,
		Limites: p.Limites, Log: p.Log, Dueño: p.Dueño,
	})
	if err != nil {
		return Resultado{}, fmt.Errorf("%w: %w", ErrNoArranco, err)
	}
	log := u.Log
	if p.Log == "" {
		desde = 0 // el ejecutor eligió un log nuevo
	}
	parada := false
	parar := func() {
		if parada {
			return
		}
		parada = true
		pctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_ = ej.Parar(pctx, u.ID)
	}
	defer parar()

	res := Resultado{Tope: tope, Avisos: u.Avisos}
	plazo := time.NewTimer(tope)
	defer plazo.Stop()
	tic := time.NewTicker(paso)
	defer tic.Stop()
	ticTamaño := time.NewTicker(min(paso, pasoTamaño))
	defer ticTamaño.Stop()
	fallos := 0
espera:
	for {
		select {
		case <-ctx.Done():
			parar()
			return Resultado{}, ctx.Err()
		case <-plazo.C:
			res.Estado = EstadoTope
			break espera
		case <-ticTamaño.C:
			if log != "" && tamaño(log)-desde > maxLog {
				res.Estado = EstadoExcedido
				break espera
			}
			continue
		case <-tic.C:
		}
		st, err := ej.Estado(ctx, u.ID)
		switch {
		case err == nil:
			fallos = 0
			if !st.Vivo {
				res.Salida = st.Salida
				break espera
			}
		case errors.Is(err, contratos.ErrNoEncontrado):
			break espera // la unidad ya no existe: terminó y se olvidó
		case errors.Is(err, contratos.ErrNoSoportado):
			parar()
			return Resultado{}, fmt.Errorf("pruebas: este ejecutor no sabe decir si las pruebas terminaron: %w", err)
		default:
			if ctx.Err() != nil {
				continue
			}
			if fallos++; fallos >= maxFallosEstado {
				parar()
				return Resultado{}, fmt.Errorf("pruebas: no se pudo comprobar si las pruebas siguen corriendo: %w", err)
			}
		}
	}
	if res.Estado == EstadoTope || res.Estado == EstadoExcedido {
		parar() // lo cortado debe estar muerto antes de leer su salida
	}
	res.Duracion = time.Since(inicio)

	res.Conteo = contarLog(ctx, ej, u.ID, desde, maxLog)
	if res.Estado == "" {
		res.Estado = estadoFinal(res)
	}
	return res, nil
}

// estadoFinal decide si pasó una corrida que terminó sola. El código de salida
// manda; sin él (un ejecutor que no lo guarda) se decide por el conteo.
func estadoFinal(r Resultado) string {
	switch {
	case r.Salida != nil && *r.Salida == 0:
		return EstadoPaso
	case r.Salida != nil:
		return EstadoFallo
	case r.Contado && r.Fallo == 0:
		return EstadoPaso
	case r.Contado:
		return EstadoFallo
	}
	return EstadoDesconocido
}

// contarLog cuenta lo que la unidad escribió desde el desplazamiento dado. Lee
// a lo sumo maxLog bytes: lo que sobre no se examina.
func contarLog(ctx context.Context, ej contratos.Ejecutar, unidad string, desde, maxLog int64) Conteo {
	rc, err := ej.Logs(ctx, unidad, desde)
	if err != nil {
		return Conteo{Unidad: UnidadTests}
	}
	defer rc.Close()
	c, _ := Contar(io.LimitReader(rc, maxLog+1<<20))
	return c
}

// tamaño es lo que mide un archivo (0 si no existe o no se puede ver).
func tamaño(ruta string) int64 {
	if ruta == "" {
		return 0
	}
	fi, err := os.Stat(ruta)
	if err != nil {
		return 0
	}
	return fi.Size()
}
