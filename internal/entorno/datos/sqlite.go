package datos

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"

	"modernc.org/sqlite"
)

// limiteAdjuntos es SQLITE_LIMIT_ATTACHED: a 0, ATTACH falla, y con él VACUUM INTO
// (que adjunta el archivo de salida). Sin esto, una consulta de «solo lectura»
// leería cualquier otra base SQLite que el daemon pueda abrir o crearía archivos.
const limiteAdjuntos = 7

// errRutaCambio es lo que dice una apertura cuando el archivo SQLite ya no es el
// que se validó al registrar la conexión (ahora es un enlace simbólico, falta o
// salió de donde debía estar).
var errRutaCambio = errors.New("el archivo SQLite ya no es el que se registró")

// revisarRuta comprueba, justo antes de abrir el archivo, que sigue siendo el
// archivo regular que se validó al registrar: no un enlace simbólico puesto
// después ni algo que ya no está. Con Spec.Revisar, además, la revisión de
// quien registró (que conoce el worktree) se repite entera.
func revisarRuta(s Spec) error {
	st, err := os.Lstat(s.Ruta)
	if err != nil || !st.Mode().IsRegular() {
		return errRutaCambio
	}
	if s.Revisar != nil {
		if err := s.Revisar(); err != nil {
			return errRutaCambio
		}
	}
	return nil
}

// conector es el driver.Connector de SQLite que revisa la ruta en CADA apertura
// de una conexión del pool (el pool suelta y vuelve a abrir el archivo por
// ruta: ConnMaxIdleTime y ConnMaxLifetime), no solo al registrarla.
type conector struct {
	base    driver.Connector
	revisar func() error
}

func (c conector) Connect(ctx context.Context) (driver.Conn, error) {
	if err := c.revisar(); err != nil {
		return nil, err
	}
	return c.base.Connect(ctx)
}

func (c conector) Driver() driver.Driver { return c.base.Driver() }

func dialectoSQLite(s Spec) (*dialecto, error) {
	if !filepath.IsAbs(s.Ruta) {
		return nil, fmt.Errorf("%w: la ruta del archivo SQLite debe ser absoluta", ErrSpec)
	}
	st, err := os.Lstat(s.Ruta)
	if err != nil {
		return nil, fmt.Errorf("%w: no se encuentra el archivo SQLite", ErrSpec)
	}
	if !st.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: la ruta no es un archivo", ErrSpec)
	}
	destino := s.Destino
	if destino == "" {
		destino = filepath.Base(s.Ruta)
	}
	return &dialecto{
		driver: DriverSQLite,
		abrir: func(escritura bool) (*sql.DB, error) {
			q := url.Values{}
			q.Add("_pragma", "busy_timeout(3000)")
			if escritura {
				q.Set("mode", "rw") // sin «c»: no crea el archivo si no está
			} else {
				q.Set("mode", "ro") // la base no puede escribir, diga lo que diga la sesión
				q.Add("_pragma", "query_only(1)")
			}
			u := url.URL{Scheme: "file", Path: s.Ruta, RawQuery: q.Encode()}
			base, err := sqlite.NewConnector(u.String())
			if err != nil {
				return nil, err
			}
			return sql.OpenDB(conector{base: base, revisar: func() error { return revisarRuta(s) }}), nil
		},
		proteger: func(ctx context.Context, c *sql.Conn, lectura bool) error {
			if _, err := sqlite.Limit(c, limiteAdjuntos, 0); err != nil {
				return err
			}
			if lectura {
				_, err := c.ExecContext(ctx, "PRAGMA query_only = 1")
				return err
			}
			return nil
		},
		txLectura: false,
		comillas:  func(id string) string { return citar(id, `"`) },
		listar: `SELECT '' AS esquema, name, CASE type WHEN 'view' THEN 'vista' ELSE 'tabla' END
			FROM sqlite_master WHERE type IN ('table','view') AND name NOT LIKE 'sqlite\_%' ESCAPE '\' ORDER BY name`,
		limitar: func(t string, n int) string { return "SELECT * FROM " + t + " LIMIT " + strconv.Itoa(n) },
		destino: destino,
	}, nil
}
