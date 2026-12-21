package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/antoniojosev/amnesia/internal/entorno/datos"
	"github.com/antoniojosev/amnesia/internal/entorno/inspector"
)

// RepetidorPeticion repite una petición guardada del inspector por el proxy del
// daemon: lo cumple *InspectorEntorno. Es lo que «el antes y el después de una
// petición» usa como petición.
type RepetidorPeticion interface {
	Repetir(ctx context.Context, tablero, tarjeta string, id int64, rutaApp string, cabeceras map[string]string) (inspector.Repeticion, error)
}

// DatosEntorno es el explorador de datos del entorno de una tarjeta (E2.3):
// registrar las bases que la app usa, consultarlas en solo lectura a nivel de
// base, escribir solo con la escritura activada y confirmación por sentencia, y
// comparar el antes y el después de una petición. Resuelve la tarjeta a su
// entorno y delega en entorno/datos, donde está lo que protege la base y lo que
// se guarda (en memoria, nunca el DSN en disco ni en un log).
//
// Los archivos SQLite se piden por ruta relativa al worktree de la tarjeta y se
// validan con la misma regla de las demás superficies de archivos (sin «..»,
// sin .git, sin salirse por symlinks): el explorador no abre un archivo SQLite
// cualquiera del equipo. Si la tarjeta no tiene worktree propio y lo que se ve
// es el checkout principal del repo, la conexión nace de solo lectura para siempre.
type DatosEntorno struct {
	// Trabajo da tarjetas, workspaces y la raíz de archivos de cada tarjeta.
	Trabajo *Trabajo
	// Datos lleva conexiones, escritura y fotos. Obligatorio.
	Datos *datos.Gestor
	// Repetidor repite una petición guardada del inspector (nil: Alrededor no admite «repetir»).
	Repetidor RepetidorPeticion
}

// PeticionConexion es lo que hace falta para registrar una conexión.
type PeticionConexion struct {
	Driver string
	// DSN de postgres o mysql. Lleva la contraseña: nunca se guarda ni se devuelve.
	DSN string
	// Ruta del archivo SQLite, relativa al worktree de la tarjeta.
	Ruta string
	// Remoto permite una base que no está en este equipo.
	Remoto bool
}

// PeticionAlrededor describe una foto antes y después de algo.
type PeticionAlrededor struct {
	// Consultas propias a comparar, además del número de filas de cada tabla.
	Consultas []string
	// Espera entre la respuesta y la foto de después (la app puede escribir en segundo plano).
	Espera time.Duration
	// Repetir es el número de una petición guardada del inspector: se repite entre las dos fotos.
	Repetir int64
	// Ruta y Cabeceras son los de Repetir (ver InspectorEntorno.Repetir).
	Ruta      string
	Cabeceras map[string]string
}

// RespuestaAlrededor es el antes y el después, con la repetición si la hubo.
type RespuestaAlrededor struct {
	*datos.Alrededor
	Repeticion *inspector.Repeticion `json:"repeticion,omitempty"`
}

func (s *DatosEntorno) clave(tablero, tarjeta string) (string, error) {
	if s.Datos == nil {
		return "", ErrEntornosNoDisponibles
	}
	tj, err := s.Trabajo.Svc.Tarjeta(tablero, tarjeta)
	if err != nil {
		return "", err
	}
	return claveEntorno(tablero, strings.ToLower(tj.ID)), nil
}

// Estado devuelve las conexiones del entorno y si la escritura está activada.
func (s *DatosEntorno) Estado(tablero, tarjeta string) (datos.Estado, error) {
	k, err := s.clave(tablero, tarjeta)
	if err != nil {
		return datos.Estado{}, err
	}
	return s.Datos.Estado(k), nil
}

// ActivarEscritura activa o apaga la escritura del entorno.
func (s *DatosEntorno) ActivarEscritura(tablero, tarjeta string, activa bool) (datos.Estado, error) {
	k, err := s.clave(tablero, tarjeta)
	if err != nil {
		return datos.Estado{}, err
	}
	return s.Datos.ActivarEscritura(k, activa)
}

// Registrar abre una conexión y la deja en el entorno con su nombre.
func (s *DatosEntorno) Registrar(ctx context.Context, tablero, tarjeta, nombre string, p PeticionConexion) (datos.Info, error) {
	k, err := s.clave(tablero, tarjeta)
	if err != nil {
		return datos.Info{}, err
	}
	spec := datos.Spec{Nombre: nombre, Driver: p.Driver, Remoto: p.Remoto}
	switch p.Driver {
	case datos.DriverSQLite:
		if p.DSN != "" {
			return datos.Info{}, fmt.Errorf("%w: SQLite se pide por «ruta», sin DSN", datos.ErrSpec)
		}
		if p.Ruta == "" {
			return datos.Info{}, fmt.Errorf("%w: falta «ruta»: el archivo SQLite, relativo al worktree de la tarjeta", datos.ErrSpec)
		}
		raiz, err := NuevoArchivos(s.Trabajo).Raiz(tablero, tarjeta)
		if err != nil {
			return datos.Info{}, err
		}
		abs, limpia, err := raiz.RutaSegura(p.Ruta)
		if err != nil {
			return datos.Info{}, err
		}
		spec.Ruta, spec.Destino, spec.SoloLectura = abs, limpia, raiz.SoloLectura
		// El pool reabre el archivo por ruta más tarde: se vuelve a validar contra
		// el worktree en cada apertura, y tiene que seguir siendo el mismo archivo.
		rel := p.Ruta
		spec.Revisar = func() error {
			ahora, _, err := raiz.RutaSegura(rel)
			if err != nil {
				return err
			}
			if ahora != abs {
				return errors.New("la ruta apunta ahora a otro archivo")
			}
			return nil
		}
	case datos.DriverPostgres, datos.DriverMySQL:
		if p.Ruta != "" {
			return datos.Info{}, fmt.Errorf("%w: «ruta» es solo de SQLite", datos.ErrSpec)
		}
		if p.DSN == "" {
			return datos.Info{}, fmt.Errorf("%w: falta «dsn»", datos.ErrSpec)
		}
		spec.DSN = p.DSN
	default:
		return datos.Info{}, fmt.Errorf("%w: driver %q (admitidos: sqlite, postgres, mysql)", datos.ErrSpec, p.Driver)
	}
	return s.Datos.Registrar(ctx, k, spec)
}

// Soltar cierra una conexión sin olvidarla (ver datos.Gestor.Soltar): hay que
// volver a registrarla para usarla.
func (s *DatosEntorno) Soltar(tablero, tarjeta, nombre string) {
	if k, err := s.clave(tablero, tarjeta); err == nil {
		s.Datos.Soltar(k, nombre)
	}
}

// Quitar cierra y olvida una conexión.
func (s *DatosEntorno) Quitar(tablero, tarjeta, nombre string) error {
	k, err := s.clave(tablero, tarjeta)
	if err != nil {
		return err
	}
	return s.Datos.Quitar(k, nombre)
}

// Consultar ejecuta una sentencia sobre la conexión de solo lectura. Es lo que
// usa también el agente (env_sql): solo lectura siempre.
func (s *DatosEntorno) Consultar(ctx context.Context, tablero, tarjeta, nombre, sentencia string, o datos.OpcionesConsulta) (datos.Resultado, error) {
	k, err := s.clave(tablero, tarjeta)
	if err != nil {
		return datos.Resultado{}, err
	}
	return s.Datos.Consultar(ctx, k, nombre, sentencia, o)
}

// Tablas lista las tablas y vistas de una conexión.
func (s *DatosEntorno) Tablas(ctx context.Context, tablero, tarjeta, nombre string) ([]datos.Tabla, error) {
	k, err := s.clave(tablero, tarjeta)
	if err != nil {
		return nil, err
	}
	return s.Datos.Tablas(ctx, k, nombre)
}

// Muestra devuelve las primeras filas de una tabla.
func (s *DatosEntorno) Muestra(ctx context.Context, tablero, tarjeta, nombre, esquema, tabla string, limite int) (datos.Resultado, error) {
	k, err := s.clave(tablero, tarjeta)
	if err != nil {
		return datos.Resultado{}, err
	}
	return s.Datos.Muestra(ctx, k, nombre, esquema, tabla, limite)
}

// Escribir ejecuta una sentencia que escribe: con la escritura activada y con la
// confirmación de esa sentencia. Sin código devuelve el Pendiente que lo da.
func (s *DatosEntorno) Escribir(ctx context.Context, tablero, tarjeta, nombre, sentencia, confirmacion string) (*datos.Escritura, *datos.Pendiente, error) {
	k, err := s.clave(tablero, tarjeta)
	if err != nil {
		return nil, nil, err
	}
	return s.Datos.Escribir(ctx, k, nombre, sentencia, confirmacion)
}

// Foto saca una foto de la base y la guarda.
func (s *DatosEntorno) Foto(ctx context.Context, tablero, tarjeta, nombre string, consultas []string) (datos.Foto, error) {
	k, err := s.clave(tablero, tarjeta)
	if err != nil {
		return datos.Foto{}, err
	}
	return s.Datos.Foto(ctx, k, nombre, consultas)
}

// Fotos lista las fotos guardadas del entorno.
func (s *DatosEntorno) Fotos(tablero, tarjeta string) ([]datos.Foto, error) {
	k, err := s.clave(tablero, tarjeta)
	if err != nil {
		return nil, err
	}
	return s.Datos.Fotos(k), nil
}

// FotoGuardada devuelve una foto guardada.
func (s *DatosEntorno) FotoGuardada(tablero, tarjeta, id string) (datos.Foto, error) {
	k, err := s.clave(tablero, tarjeta)
	if err != nil {
		return datos.Foto{}, err
	}
	return s.Datos.Detalle(k, id)
}

// Comparar compara una foto guardada con la base de ahora.
func (s *DatosEntorno) Comparar(ctx context.Context, tablero, tarjeta, nombre, id string) (datos.Comparada, error) {
	k, err := s.clave(tablero, tarjeta)
	if err != nil {
		return datos.Comparada{}, err
	}
	return s.Datos.Comparar(ctx, k, nombre, id)
}

// Alrededor saca una foto, repite la petición guardada del inspector que se
// indique (si se indica) y saca otra: devuelve las dos y lo que cambió. Sin
// «Repetir» solo hay antes y después de nada, útil para una espera.
func (s *DatosEntorno) Alrededor(ctx context.Context, tablero, tarjeta, nombre string, p PeticionAlrededor) (RespuestaAlrededor, error) {
	k, err := s.clave(tablero, tarjeta)
	if err != nil {
		return RespuestaAlrededor{}, err
	}
	var rep *inspector.Repeticion
	var peticion func(context.Context) error
	if p.Repetir != 0 {
		if s.Repetidor == nil {
			return RespuestaAlrededor{}, ErrEntornosNoDisponibles
		}
		if p.Repetir < 1 {
			return RespuestaAlrededor{}, fmt.Errorf("%w: número de petición inválido", ErrEntornoPeticion)
		}
		peticion = func(ctx context.Context) error {
			r, err := s.Repetidor.Repetir(ctx, tablero, tarjeta, p.Repetir, p.Ruta, p.Cabeceras)
			if err != nil {
				return err
			}
			rep = &r
			return nil
		}
	}
	al, err := s.Datos.Alrededor(ctx, k, nombre, p.Consultas, p.Espera, peticion)
	if err != nil {
		return RespuestaAlrededor{}, err
	}
	return RespuestaAlrededor{Alrededor: al, Repeticion: rep}, nil
}

// Olvidar suelta todo lo del entorno de una tarjeta (al destruirlo): conexiones,
// escritura activada, fotos y confirmaciones.
func (s *DatosEntorno) Olvidar(tablero, tarjeta string) {
	if s.Datos == nil {
		return
	}
	s.Datos.Olvidar(claveEntorno(tablero, strings.ToLower(tarjeta)))
}
