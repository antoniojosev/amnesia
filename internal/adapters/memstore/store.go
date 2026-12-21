// Package memstore es el almacén de la memoria de un workspace: sesiones,
// turnos, observaciones, hilos y temas, con búsqueda de texto (FTS5) sobre
// observaciones y turnos. Es una base SQLite por workspace
// (~/.amnesia/workspaces/<ws>/memoria.db), distinta del log del hub, que es por
// tablero. Usa modernc.org/sqlite (sin cgo).
package memstore

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite" // registra el driver "sqlite"
)

// ErrNoEncontrado indica que la sesión, observación o hilo pedido no existe.
var ErrNoEncontrado = errors.New("memoria: no encontrado")

// Memoria es la ruta especial para una base en memoria (tests y pruebas).
const Memoria = ":memory:"

// Store es el almacén de memoria. Usa dos pools como hubstore: escritura con una
// sola conexión (SQLite admite un escritor a la vez; se serializa en Go en vez de
// pelear por el lock) y lectura de solo lectura con varias (en WAL los lectores
// no bloquean al escritor).
type Store struct {
	esc *sql.DB
	lec *sql.DB
}

// Abrir crea (si hace falta) y abre el almacén en ruta, y lo migra al esquema
// actual. Directorio 0700, archivo 0600. Con la ruta Memoria abre una base
// efímera (un solo pool).
func Abrir(ruta string) (*Store, error) {
	if ruta == Memoria {
		db, err := sql.Open("sqlite", "file::memory:?_pragma=foreign_keys(ON)")
		if err != nil {
			return nil, err
		}
		db.SetMaxOpenConns(1) // ":memory:" es por conexión
		if err := migrar(db); err != nil {
			_ = db.Close()
			return nil, err
		}
		return &Store{esc: db, lec: db}, nil
	}
	if err := os.MkdirAll(filepath.Dir(ruta), 0o700); err != nil {
		return nil, fmt.Errorf("crear directorio: %w", err)
	}
	// Se crea el archivo con 0600 antes de que SQLite lo cree con la umask.
	f, err := os.OpenFile(ruta, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, fmt.Errorf("crear archivo: %w", err)
	}
	_ = f.Close()

	esc, err := sql.Open("sqlite", dsn(ruta, false))
	if err != nil {
		return nil, err
	}
	esc.SetMaxOpenConns(1)
	if err := esc.Ping(); err != nil {
		_ = esc.Close()
		return nil, fmt.Errorf("abrir %s: %w", ruta, err)
	}
	if err := migrar(esc); err != nil {
		_ = esc.Close()
		return nil, err
	}
	// El lector se abre después: en modo ro el archivo ya debe estar en WAL.
	lec, err := sql.Open("sqlite", dsn(ruta, true))
	if err != nil {
		_ = esc.Close()
		return nil, err
	}
	lec.SetMaxOpenConns(4)
	if err := lec.Ping(); err != nil {
		_ = esc.Close()
		_ = lec.Close()
		return nil, fmt.Errorf("abrir lector %s: %w", ruta, err)
	}
	return &Store{esc: esc, lec: lec}, nil
}

func dsn(ruta string, soloLectura bool) string {
	q := url.Values{}
	if soloLectura {
		q.Set("mode", "ro")
		q.Add("_pragma", "query_only(1)")
	} else {
		q.Add("_pragma", "journal_mode(WAL)")
		q.Add("_pragma", "synchronous(NORMAL)")
	}
	q.Add("_pragma", "busy_timeout(5000)")
	q.Add("_pragma", "foreign_keys(ON)")
	return (&url.URL{Scheme: "file", Opaque: ruta, RawQuery: q.Encode()}).String()
}

// Close cierra los pools.
func (s *Store) Close() error {
	if s.lec == s.esc {
		return s.esc.Close()
	}
	return errors.Join(s.lec.Close(), s.esc.Close())
}

// ---- conversiones ----

// ms guarda un instante como milisegundos Unix UTC; el instante cero es 0.
func ms(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMilli()
}

func tiempo(v int64) time.Time {
	if v == 0 {
		return time.Time{}
	}
	return time.UnixMilli(v).UTC()
}

// listaJSON guarda una lista de textos como arreglo JSON («[]» si no hay).
func listaJSON(l []string) string {
	if len(l) == 0 {
		return "[]"
	}
	b, _ := json.Marshal(l)
	return string(b)
}

func jsonLista(s string) []string {
	if s == "" || s == "[]" {
		return nil
	}
	var l []string
	if err := json.Unmarshal([]byte(s), &l); err != nil {
		return nil
	}
	return l
}
