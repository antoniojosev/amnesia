// Package datos es el explorador de datos del entorno de una tarjeta (E2.3):
// consultar las bases que la app del entorno usa (SQLite, PostgreSQL y MySQL),
// ver sus tablas, comparar el antes y el después de una petición y, solo si la
// persona lo activa, escribir.
//
// Solo lectura a nivel de base. Toda consulta corre sobre una conexión que la
// propia base protege, no amnesia filtrando texto SQL:
//   - SQLite: el archivo se abre con mode=ro y PRAGMA query_only=1, y sin poder
//     adjuntar otras bases (ATTACH y VACUUM INTO quedan fuera: ambos necesitan un
//     segundo archivo);
//   - PostgreSQL: default_transaction_read_only=on al conectar, reafirmado con
//     SET SESSION CHARACTERISTICS AS TRANSACTION READ ONLY antes de cada
//     sentencia, dentro de una transacción READ ONLY y por el protocolo extendido
//     (no admite varias sentencias, así que nada puede cerrar la transacción y
//     seguir fuera de ella);
//   - MySQL: SET SESSION TRANSACTION READ ONLY, reafirmado antes de cada
//     sentencia, dentro de START TRANSACTION READ ONLY y sin multiStatements.
//
// Por eso un UPDATE sin activar la escritura falla en la base ("attempt to write
// a readonly database", "cannot execute UPDATE in a read-only transaction"…) y
// no en amnesia: Consultar no mira qué sentencia le llega.
//
// Escribir. La escritura se activa por entorno (Gestor.ActivarEscritura), se
// apaga sola pasado un plazo y cada sentencia pide confirmación: la primera
// llamada devuelve un código de un solo uso ligado al texto exacto de la
// sentencia y a la conexión, y solo ejecuta quien lo devuelve con ese mismo texto.
// Corre por una conexión aparte, abierta solo cuando hace falta.
//
// Qué guarda amnesia. Las conexiones viven en memoria del daemon, por entorno, y
// se pierden al reiniciarlo o al destruir el entorno: el DSN (con su contraseña)
// nunca llega al disco, ni a un log, ni a una respuesta de la API (los errores se
// limpian de él). Las fotos del antes/después también, y contienen datos de la
// base: no se escriben en ningún sitio. Lo que la base devuelve es de la persona
// que la consulta y no se registra.
//
// Dónde. Las bases de PostgreSQL y MySQL deben estar en este equipo (loopback o
// socket): el daemon no es un puente hacia otras redes salvo que la persona lo
// pida con Spec.Remoto. SQLite recibe una ruta que la capa de arriba ya validó
// contra el worktree.
package datos

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// Drivers admitidos.
const (
	DriverSQLite   = "sqlite"
	DriverPostgres = "postgres"
	DriverMySQL    = "mysql"
)

// Límites por defecto de lo que una consulta puede costar y devolver.
const (
	// LimitePorDefecto y MaxLimite son las filas que devuelve una consulta.
	LimitePorDefecto = 200
	MaxLimite        = 5000
	// MaxSentencia es el tamaño máximo del texto de una sentencia.
	MaxSentencia = 64 << 10
	// MaxCelda es lo más que se devuelve de un valor (texto o binario); el resto se recorta.
	MaxCelda = 64 << 10
	// MaxBytesRespuesta acota el total de una respuesta; al pasarse, se corta en una fila.
	MaxBytesRespuesta = 8 << 20
	// PlazoPorDefecto y MaxPlazo son el tiempo que una sentencia puede tardar.
	PlazoPorDefecto = 10 * time.Second
	MaxPlazo        = 60 * time.Second
	// MaxConexiones por entorno.
	MaxConexiones = 8
	// MaxTablasConteo son las tablas que una foto cuenta (las demás se anotan como omitidas).
	MaxTablasConteo = 100
	// MaxFotos por entorno: las más viejas se sueltan.
	MaxFotos = 20
	// MaxConsultasFoto es cuántas consultas propias admite una foto.
	MaxConsultasFoto = 10
	// MaxFilasFoto son las filas que una consulta de foto compara; si hay más, la comparación es aproximada.
	MaxFilasFoto = 1000
	// MaxCambiosPorConsulta son las filas agregadas y las quitadas que se listan por consulta.
	MaxCambiosPorConsulta = 50
	// PlazoConfirmacion es lo que dura el código de confirmación de una sentencia.
	PlazoConfirmacion = 2 * time.Minute
	// PlazoEscrituraPorDefecto es lo que dura la escritura activada de un entorno.
	PlazoEscrituraPorDefecto = 30 * time.Minute
	// PlazoConexion es lo que se espera a poder conectar.
	PlazoConexion = 5 * time.Second
)

// Errores que la capa HTTP traduce a códigos.
var (
	// ErrNoExiste: no hay una conexión (o una foto) con ese nombre.
	ErrNoExiste = errors.New("no existe")
	// ErrSpec: la conexión pedida no sirve (nombre, driver, DSN o archivo).
	ErrSpec = errors.New("conexión inválida")
	// ErrRemoto: la base no está en este equipo y no se pidió permitirlo.
	ErrRemoto = errors.New("la base no está en este equipo")
	// ErrConexion: no se pudo conectar a la base.
	ErrConexion = errors.New("no se pudo conectar a la base")
	// ErrSentencia: la sentencia no sirve (vacía, enorme, con bytes nulos) o un parámetro está fuera de rango.
	ErrSentencia = errors.New("sentencia inválida")
	// ErrSQL: la base rechazó la sentencia o falló al ejecutarla; el texto es el de la base.
	ErrSQL = errors.New("la base rechazó la sentencia")
	// ErrEscrituraInactiva: la escritura de este entorno no está activada.
	ErrEscrituraInactiva = errors.New("la escritura de este entorno está apagada")
	// ErrSoloLectura: la conexión nunca admite escritura (p. ej. un archivo del checkout principal).
	ErrSoloLectura = errors.New("esta conexión es de solo lectura")
	// ErrConfirmacion: el código de confirmación no sirve (no existe, caducó, ya se usó o es de otra sentencia).
	ErrConfirmacion = errors.New("la confirmación no es válida")
	// ErrCerrado: el explorador está cerrado.
	ErrCerrado = errors.New("el explorador de datos no está disponible")
	// ErrMuchas: el entorno ya tiene el máximo de conexiones.
	ErrMuchas = errors.New("el entorno ya tiene demasiadas conexiones")
)

var nombreRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)

// NombreValido dice si s sirve de nombre de conexión: minúsculas, dígitos, «-» y «_».
func NombreValido(s string) bool { return nombreRe.MatchString(s) }

// Spec describe una conexión a registrar.
type Spec struct {
	// Nombre identifica la conexión dentro del entorno.
	Nombre string
	// Driver es sqlite, postgres o mysql.
	Driver string
	// DSN es la cadena de conexión de postgres y mysql. Lleva la contraseña: no
	// se guarda ni se devuelve nunca.
	DSN string
	// Ruta es el archivo de SQLite, absoluto. Quien llama ya lo validó contra el
	// worktree: este paquete no sabe de worktrees.
	Ruta string
	// Destino es lo que se muestra de dónde está la base (sqlite: la ruta
	// relativa; vacío: se deduce). Nunca debe llevar contraseñas.
	Destino string
	// Remoto permite una base que no está en loopback ni en un socket.
	Remoto bool
	// SoloLectura impide activar la escritura de esta conexión.
	SoloLectura bool
	// Revisar (solo SQLite, opcional) es la revisión que quien registra hizo de la
	// ruta (que sigue dentro del worktree, sin enlaces simbólicos que la saquen).
	// Se repite en cada apertura de una conexión del pool, no solo al registrar:
	// un error la rechaza. Sin ella, este paquete solo exige que Ruta siga siendo
	// un archivo regular (no un enlace simbólico).
	Revisar func() error
}

// Info es lo que se dice de una conexión: nada de lo que lleva el DSN salvo
// dónde y como quién se conecta.
type Info struct {
	Nombre  string `json:"nombre"`
	Driver  string `json:"driver"`
	Destino string `json:"destino"`
	Usuario string `json:"usuario,omitempty"`
	// SoloLectura: la conexión nunca admite escritura.
	SoloLectura bool `json:"solo_lectura,omitempty"`
	Remoto      bool `json:"remoto,omitempty"`
}

// Estado es lo que el explorador tiene de un entorno.
type Estado struct {
	// Escritura: la escritura está activada ahora.
	Escritura bool `json:"escritura"`
	// EscrituraHasta es cuándo se apaga sola (solo con la escritura activada).
	EscrituraHasta *time.Time `json:"escritura_hasta,omitempty"`
	Conexiones     []Info     `json:"conexiones"`
}

// Columna es una columna del resultado.
type Columna struct {
	Nombre string `json:"nombre"`
	Tipo   string `json:"tipo,omitempty"`
}

// Binario es el valor de una celda binaria: no se devuelve entera, solo su
// tamaño y el comienzo en hexadecimal.
type Binario struct {
	Bytes int    `json:"bytes"`
	Hex   string `json:"hex"`
}

// Resultado es lo que devuelve una consulta.
type Resultado struct {
	Columnas []Columna `json:"columnas"`
	// Filas son los valores por columna, en el orden de Columnas: null, número,
	// booleano, texto (las fechas, en RFC 3339) o Binario.
	Filas [][]any `json:"filas"`
	// Truncado: había más filas (o más bytes) de los que se devuelven.
	Truncado bool `json:"truncado,omitempty"`
	// CeldasRecortadas cuenta los valores a los que se les cortó el final por pasar de MaxCelda.
	CeldasRecortadas int   `json:"celdas_recortadas,omitempty"`
	DuracionMS       int64 `json:"duracion_ms"`
}

// OpcionesConsulta ajusta una consulta. Los ceros valen los valores por defecto.
type OpcionesConsulta struct {
	Limite int
	Plazo  time.Duration
}

func (o OpcionesConsulta) limite() (int, error) {
	switch {
	case o.Limite == 0:
		return LimitePorDefecto, nil
	case o.Limite < 0 || o.Limite > MaxLimite:
		return 0, fmt.Errorf("%w: limite fuera de rango (1 a %d)", ErrSentencia, MaxLimite)
	}
	return o.Limite, nil
}

func (o OpcionesConsulta) plazo() (time.Duration, error) {
	switch {
	case o.Plazo == 0:
		return PlazoPorDefecto, nil
	case o.Plazo < 0 || o.Plazo > MaxPlazo:
		return 0, fmt.Errorf("%w: plazo fuera de rango (hasta %s)", ErrSentencia, MaxPlazo)
	}
	return o.Plazo, nil
}

// Tabla es una tabla o vista de la base.
type Tabla struct {
	// Esquema es el esquema (postgres) o la base (mysql); vacío en SQLite.
	Esquema string `json:"esquema,omitempty"`
	Nombre  string `json:"nombre"`
	// Tipo es «tabla» o «vista».
	Tipo string `json:"tipo"`
}

// Escritura es el resultado de una sentencia que escribió.
type Escritura struct {
	// FilasAfectadas es lo que la base dice haber cambiado (-1: no lo informa).
	FilasAfectadas int64 `json:"filas_afectadas"`
	DuracionMS     int64 `json:"duracion_ms"`
}

// Pendiente es una sentencia que espera confirmación.
type Pendiente struct {
	// Confirmacion es el código de un solo uso que hay que devolver con la misma sentencia.
	Confirmacion string    `json:"confirmacion"`
	Conexion     string    `json:"conexion"`
	Sentencia    string    `json:"sentencia"`
	Caduca       time.Time `json:"caduca"`
}

// sentenciaValida comprueba el texto de una sentencia.
func sentenciaValida(s string) error {
	if strings.TrimSpace(s) == "" {
		return fmt.Errorf("%w: está vacía", ErrSentencia)
	}
	if len(s) > MaxSentencia {
		return fmt.Errorf("%w: es demasiado larga (máximo %d bytes)", ErrSentencia, MaxSentencia)
	}
	if strings.ContainsRune(s, 0) {
		return fmt.Errorf("%w: tiene bytes nulos", ErrSentencia)
	}
	return nil
}
