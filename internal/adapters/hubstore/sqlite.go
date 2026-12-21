// Package hubstore implementa hub.Store sobre SQLite (modernc.org/sqlite, sin cgo).
package hubstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite" // registra el driver "sqlite"

	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/hub"
)

// versionEsquema es la versión actual del esquema; migrar() la sube paso a paso.
const versionEsquema = 1

// ErrSeqNoContiguo indica que el Seq a guardar no es último+1: normalmente hay
// otro hub escribiendo el mismo archivo.
var ErrSeqNoContiguo = errors.New("seq no contiguo con el último guardado del tablero")

// SQLite es un hub.Store persistente en un único archivo.
//
// Usa dos pools: escritura con una sola conexión (SQLite admite un escritor a
// la vez; así se serializa en Go en vez de pelear por el lock con SQLITE_BUSY)
// y lectura de solo lectura con varias conexiones (en WAL los lectores no
// bloquean al escritor).
type SQLite struct {
	esc *sql.DB
	lec *sql.DB
}

var _ hub.Store = (*SQLite)(nil)

// ValidaSecuencia declara a la suite de conformidad que este store rechaza Seq no contiguos.
func (s *SQLite) ValidaSecuencia() bool { return true }

// Abrir crea (si hace falta) y abre el almacén en ruta. Directorio 0700, archivo 0600.
func Abrir(ruta string) (*SQLite, error) {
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
	return &SQLite{esc: esc, lec: lec}, nil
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

// Close cierra ambos pools.
func (s *SQLite) Close() error {
	return errors.Join(s.lec.Close(), s.esc.Close())
}

// migrar lleva el esquema a versionEsquema. Cada paso corre en su transacción.
func migrar(db *sql.DB) error {
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS meta (clave TEXT PRIMARY KEY, valor TEXT NOT NULL)`); err != nil {
		return fmt.Errorf("crear meta: %w", err)
	}
	var v int
	err := db.QueryRow(`SELECT CAST(valor AS INTEGER) FROM meta WHERE clave='version_esquema'`).Scan(&v)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("leer versión de esquema: %w", err)
	}
	if v > versionEsquema {
		return fmt.Errorf("el esquema es v%d, este binario solo entiende hasta v%d", v, versionEsquema)
	}
	pasos := []string{
		// v1
		`CREATE TABLE eventos (
			tablero TEXT NOT NULL, seq INTEGER NOT NULL, id TEXT NOT NULL UNIQUE,
			tipo TEXT NOT NULL, tarjeta TEXT NOT NULL DEFAULT '',
			autor_tipo TEXT NOT NULL, autor_id TEXT NOT NULL, autor_persona TEXT NOT NULL DEFAULT '',
			ts TEXT NOT NULL, host_origen TEXT NOT NULL DEFAULT '', payload BLOB,
			PRIMARY KEY (tablero, seq)
		) WITHOUT ROWID;
		CREATE INDEX eventos_tarjeta ON eventos (tablero, tarjeta, seq);`,
	}
	for i := v; i < len(pasos); i++ {
		tx, err := db.Begin()
		if err != nil {
			return err
		}
		if _, err := tx.Exec(pasos[i]); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("migración v%d: %w", i+1, err)
		}
		if _, err := tx.Exec(`INSERT INTO meta (clave, valor) VALUES ('version_esquema', ?)
			ON CONFLICT(clave) DO UPDATE SET valor=excluded.valor`, fmt.Sprint(i+1)); err != nil {
			_ = tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

// Tableros devuelve los ids de tablero con eventos, ordenados.
func (s *SQLite) Tableros(ctx context.Context) ([]string, error) {
	rows, err := s.lec.QueryContext(ctx, `SELECT DISTINCT tablero FROM eventos ORDER BY tablero`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var t string
		if err := rows.Scan(&t); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// Append guarda evs en una transacción. Exige que sus Seq sean último+1, +2...
// (el primero del tablero es 1): si no, otro escritor tocó el archivo.
func (s *SQLite) Append(ctx context.Context, tablero string, evs []domain.Evento) error {
	if len(evs) == 0 {
		return nil
	}
	tx, err := s.esc.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var ultimo uint64
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(seq), 0) FROM eventos WHERE tablero = ?`, tablero).Scan(&ultimo); err != nil {
		return fmt.Errorf("leer último seq de %s: %w", tablero, err)
	}
	st, err := tx.PrepareContext(ctx, `INSERT INTO eventos
		(tablero, seq, id, tipo, tarjeta, autor_tipo, autor_id, autor_persona, ts, host_origen, payload)
		VALUES (?,?,?,?,?,?,?,?,?,?,?)`)
	if err != nil {
		return err
	}
	defer st.Close()
	for _, e := range evs {
		if e.Tablero != tablero {
			return fmt.Errorf("evento %s es del tablero %q, no de %q", e.ID, e.Tablero, tablero)
		}
		if e.Seq != ultimo+1 {
			return fmt.Errorf("%w: tablero %s, esperado %d, recibido %d (¿otro hub escribe este archivo?)",
				ErrSeqNoContiguo, tablero, ultimo+1, e.Seq)
		}
		var payload []byte
		if e.Payload != nil {
			payload = e.Payload
		}
		if _, err := st.ExecContext(ctx, e.Tablero, e.Seq, e.ID, string(e.Tipo), e.Tarjeta,
			string(e.Autor.Tipo), e.Autor.ID, e.Autor.Persona,
			e.Ts.UTC().Format(time.RFC3339Nano), e.HostOrigen, payload); err != nil {
			return fmt.Errorf("insertar seq %d de %s: %w", e.Seq, tablero, err)
		}
		ultimo = e.Seq
	}
	return tx.Commit()
}

// Desde devuelve los eventos con Seq > cursor, en orden, hasta limite (0 = todos).
func (s *SQLite) Desde(ctx context.Context, tablero string, cursor uint64, limite int) ([]domain.Evento, error) {
	q := `SELECT tablero, seq, id, tipo, tarjeta, autor_tipo, autor_id, autor_persona, ts, host_origen, payload
		FROM eventos WHERE tablero = ? AND seq > ? ORDER BY seq`
	args := []any{tablero, cursor}
	if limite > 0 {
		q += ` LIMIT ?`
		args = append(args, limite)
	}
	rows, err := s.lec.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.Evento
	for rows.Next() {
		var (
			e              domain.Evento
			tipo, autorTip string
			ts             string
			payload        []byte
		)
		if err := rows.Scan(&e.Tablero, &e.Seq, &e.ID, &tipo, &e.Tarjeta, &autorTip,
			&e.Autor.ID, &e.Autor.Persona, &ts, &e.HostOrigen, &payload); err != nil {
			return nil, err
		}
		e.Tipo = domain.TipoEvento(tipo)
		e.Autor.Tipo = domain.AutorTipo(autorTip)
		if e.Ts, err = time.Parse(time.RFC3339Nano, ts); err != nil {
			return nil, fmt.Errorf("ts inválido en %s seq %d: %w", tablero, e.Seq, err)
		}
		if payload != nil {
			e.Payload = json.RawMessage(payload)
		}
		out = append(out, e)
	}
	return out, rows.Err()
}
