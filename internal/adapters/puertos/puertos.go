// Package puertos reserva puertos TCP por tarjeta en un SQLite propio.
package puertos

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"sync"
	"time"

	_ "modernc.org/sqlite" // registra el driver "sqlite"
)

// ErrSinPuertos indica que el rango está agotado.
var ErrSinPuertos = errors.New("no quedan puertos libres en el rango")

// Lease es una reserva puerto -> tarjeta.
type Lease struct {
	Puerto    int
	Workspace string
	Tarjeta   string
	Creado    time.Time
}

// Reservas gestiona los leases.
type Reservas struct {
	db *sql.DB
	// escuchando decide si el puerto está en uso ahora mismo; sustituible en tests.
	escuchando func(p int) bool
	// Excluidos, si no es nil, lista puertos que otro componente ya reservó
	// (los de los entornos) y que no hay que dar a una tarjeta aunque nadie
	// escuche todavía.
	Excluidos func() []int
	// Exclusion, si no es nil, se toma durante todo Reservar (también el commit).
	// Se comparte con el reservador de los entornos: Excluidos lee sus reservas y
	// sin esta exclusión podría colarse entre que se elige el puerto y se
	// confirma, y entregar ese mismo puerto a un entorno.
	Exclusion sync.Locker
}

// Abrir abre (creando si hace falta) el archivo SQLite de reservas.
func Abrir(ruta string) (*Reservas, error) {
	q := url.Values{}
	q.Add("_txlock", "immediate") // las transacciones toman el lock de escritura al empezar
	q.Add("_pragma", "busy_timeout(10000)")
	q.Add("_pragma", "journal_mode(WAL)")
	db, err := sql.Open("sqlite", "file:"+ruta+"?"+q.Encode())
	if err != nil {
		return nil, err
	}
	_, err = db.Exec(`CREATE TABLE IF NOT EXISTS leases(
		puerto INTEGER PRIMARY KEY,
		workspace TEXT NOT NULL,
		tarjeta TEXT NOT NULL UNIQUE,
		creado INTEGER NOT NULL)`)
	if err != nil {
		db.Close()
		return nil, fmt.Errorf("crear tabla leases: %w", err)
	}
	return &Reservas{db: db, escuchando: ocupado}, nil
}

// Cerrar libera la conexión.
func (r *Reservas) Cerrar() error { return r.db.Close() }

// timeoutConexion es lo que espera ocupado a que un puerto de loopback conteste.
// En loopback responder o rechazar es inmediato.
const timeoutConexion = 250 * time.Millisecond

// ocupado comprueba si algo usa el puerto en loopback: no se puede abrir en
// 127.0.0.1 (bind) o algo contesta en 127.0.0.1/::1 (conexión).
func ocupado(p int) bool { return ocupadoCon(p, noSePuedeAbrir, contesta) }

// ocupadoCon separa las dos comprobaciones para poder probarlas por separado.
func ocupadoCon(p int, noAbre, conecta func(int) bool) bool {
	return noAbre(p) || conecta(p)
}

func noSePuedeAbrir(p int) bool {
	l, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(p)))
	if err != nil {
		return true
	}
	l.Close()
	return false
}

// contesta dice si algo acepta conexiones en 127.0.0.1:p o [::1]:p. El bind no
// basta en macOS/BSD: Go activa SO_REUSEADDR y abrir una dirección concreta
// funciona aunque otro proceso escuche en 0.0.0.0:<p> o [::]:<p> (Docker
// Desktop, un servidor de desarrollo en «*»). Conectar sí lo delata.
func contesta(p int) bool {
	d := net.Dialer{Timeout: timeoutConexion}
	for _, h := range []string{"127.0.0.1", "::1"} {
		c, err := d.Dial("tcp", net.JoinHostPort(h, strconv.Itoa(p)))
		if err == nil {
			c.Close()
			return true
		}
	}
	return false
}

// Reservar devuelve el puerto de la tarjeta: el mismo si ya tenía uno, o el
// primero libre del rango [desde, hasta] que no esté escuchando.
func (r *Reservas) Reservar(ctx context.Context, ws, tarjeta string, desde, hasta int) (int, error) {
	if desde < 1 || hasta > 65535 || desde > hasta {
		return 0, fmt.Errorf("rango inválido %d-%d", desde, hasta)
	}
	if r.Exclusion != nil {
		r.Exclusion.Lock()
		defer r.Exclusion.Unlock()
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	var p int
	err = tx.QueryRowContext(ctx, `SELECT puerto FROM leases WHERE tarjeta=?`, tarjeta).Scan(&p)
	if err == nil {
		return p, tx.Commit()
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT puerto FROM leases WHERE puerto BETWEEN ? AND ?`, desde, hasta)
	if err != nil {
		return 0, err
	}
	tomados := map[int]bool{}
	for rows.Next() {
		var q int
		if err := rows.Scan(&q); err != nil {
			rows.Close()
			return 0, err
		}
		tomados[q] = true
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, err
	}
	rows.Close()
	if r.Excluidos != nil {
		for _, q := range r.Excluidos() {
			tomados[q] = true
		}
	}

	for c := desde; c <= hasta; c++ {
		if tomados[c] || r.escuchando(c) {
			continue
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO leases(puerto,workspace,tarjeta,creado) VALUES(?,?,?,?)`,
			c, ws, tarjeta, time.Now().Unix()); err != nil {
			return 0, err
		}
		return c, tx.Commit()
	}
	return 0, ErrSinPuertos
}

// Liberar elimina la reserva de la tarjeta (idempotente).
func (r *Reservas) Liberar(ctx context.Context, tarjeta string) error {
	_, err := r.db.ExecContext(ctx, `DELETE FROM leases WHERE tarjeta=?`, tarjeta)
	return err
}

// Listar devuelve todas las reservas ordenadas por puerto.
func (r *Reservas) Listar(ctx context.Context) ([]Lease, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT puerto,workspace,tarjeta,creado FROM leases ORDER BY puerto`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var res []Lease
	for rows.Next() {
		var l Lease
		var c int64
		if err := rows.Scan(&l.Puerto, &l.Workspace, &l.Tarjeta, &c); err != nil {
			return nil, err
		}
		l.Creado = time.Unix(c, 0)
		res = append(res, l)
	}
	return res, rows.Err()
}
