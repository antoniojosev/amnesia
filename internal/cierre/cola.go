// Package cierre es la cola en segundo plano que escribe el cierre narrativo de
// una sesión en la memoria de su workspace (resumen, decisiones con tema,
// convenciones, problemas) y, si la sesión cuelga de una tarjeta, también en
// ella (casillas cumplidas y el reflejo al tablero), sin frenar el trabajo: el
// hook Stop nunca bloquea; encola y vuelve.
package cierre

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite"
)

// Estado de un trabajo de cierre.
type Estado string

const (
	Pendiente Estado = "pendiente"
	Corriendo Estado = "corriendo"
	Hecho     Estado = "hecho"
	Fallido   Estado = "fallido"
)

// Trabajo es un cierre por sesión. Solo hay uno pendiente por sesión: encolar
// otra vez actualiza el último mensaje y pospone la ejecución (debounce).
//
// Workspace, Repo y Hilo ubican la sesión en la memoria; Tablero y Tarjeta son
// opcionales (vacíos en una sesión sin tarjeta). Un trabajo encolado antes de
// que existiera Workspace lo trae vacío: el worker lo deduce del tablero.
type Trabajo struct {
	ID        int64  `json:"id"`
	Sesion    string `json:"sesion"`
	Workspace string `json:"workspace,omitempty"`
	Repo      string `json:"repo,omitempty"`
	Hilo      string `json:"hilo,omitempty"`
	Tablero   string `json:"tablero,omitempty"`
	Tarjeta   string `json:"tarjeta,omitempty"`
	Worktree  string `json:"worktree"`
	UltimoMsg string `json:"-"`
	// Aplicado es el resultado del modelo que ya quedó escrito en la memoria cuando
	// el cierre falló después, al pasarlo al tablero. En el reintento se reutiliza
	// (no se vuelve a llamar al modelo). Nil si el cierre no llegó a ese punto.
	Aplicado *Aplicado `json:"-"`
	Estado   Estado    `json:"estado"`
	// Intentos cuenta los intentos que no son culpa del tablero (la llamada al
	// modelo, el diff, los turnos); elige el modelo y limita sus reintentos.
	Intentos int `json:"intentos"`
	// IntentosTablero cuenta aparte los reintentos por un fallo del tablero
	// (workspace, tarjeta, casillas, reflejo): no gastan los del modelo.
	IntentosTablero int       `json:"intentos_tablero"`
	Ejecutar        time.Time `json:"ejecutar"`
	Error           string    `json:"error,omitempty"`
	Creado          time.Time `json:"creado"`
}

// Aplicado es un resultado del modelo ya escrito en la memoria, con el último
// turno de la conversación que cubre.
type Aplicado struct {
	Resultado   Resultado `json:"resultado"`
	UltimoTurno int       `json:"ultimo_turno"`
}

// Cola persiste los trabajos en SQLite (sobrevive a reinicios del daemon).
type Cola struct{ db *sql.DB }

// Abrir abre (o crea) la cola en ruta.
func Abrir(ruta string) (*Cola, error) {
	if err := os.MkdirAll(filepath.Dir(ruta), 0o700); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", "file:"+ruta+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_txlock=immediate")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS cierres(
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		sesion TEXT NOT NULL, tablero TEXT NOT NULL DEFAULT '', tarjeta TEXT NOT NULL DEFAULT '', worktree TEXT NOT NULL,
		workspace TEXT NOT NULL DEFAULT '', repo TEXT NOT NULL DEFAULT '', hilo TEXT NOT NULL DEFAULT '',
		ultimo_msg TEXT NOT NULL DEFAULT '', aplicado TEXT NOT NULL DEFAULT '', estado TEXT NOT NULL, intentos INTEGER NOT NULL DEFAULT 0, intentos_tablero INTEGER NOT NULL DEFAULT 0,
		ejecutar INTEGER NOT NULL, error TEXT NOT NULL DEFAULT '', creado INTEGER NOT NULL);
		CREATE UNIQUE INDEX IF NOT EXISTS cierres_pendiente ON cierres(sesion) WHERE estado IN ('pendiente','corriendo');
		CREATE INDEX IF NOT EXISTS cierres_ejecutar ON cierres(estado, ejecutar);`); err != nil {
		db.Close()
		return nil, err
	}
	if err := migrar(db); err != nil {
		db.Close()
		return nil, err
	}
	// Un cierre que quedó "corriendo" al morir el daemon vuelve a pendiente.
	if _, err := db.Exec(`UPDATE cierres SET estado='pendiente' WHERE estado='corriendo'`); err != nil {
		db.Close()
		return nil, err
	}
	return &Cola{db: db}, nil
}

// migrar lleva una cola creada antes del cierre v2 (sin workspace, repo, hilo ni
// aplicado) al esquema actual. Es idempotente. Tablero y tarjeta ya aceptan vacío: en la
// cola vieja eran NOT NULL, y una cadena vacía cumple.
func migrar(db *sql.DB) error {
	filas, err := db.Query(`PRAGMA table_info(cierres)`)
	if err != nil {
		return err
	}
	tiene := map[string]bool{}
	for filas.Next() {
		var cid, notnull, pk int
		var nombre, tipo string
		var def sql.NullString
		if err := filas.Scan(&cid, &nombre, &tipo, &notnull, &def, &pk); err != nil {
			filas.Close()
			return err
		}
		tiene[nombre] = true
	}
	if err := filas.Close(); err != nil {
		return err
	}
	for _, col := range []string{"workspace", "repo", "hilo", "aplicado"} {
		if tiene[col] {
			continue
		}
		if _, err := db.Exec(`ALTER TABLE cierres ADD COLUMN ` + col + ` TEXT NOT NULL DEFAULT ''`); err != nil {
			return fmt.Errorf("migrar la cola de cierre (%s): %w", col, err)
		}
	}
	if !tiene["intentos_tablero"] {
		if _, err := db.Exec(`ALTER TABLE cierres ADD COLUMN intentos_tablero INTEGER NOT NULL DEFAULT 0`); err != nil {
			return fmt.Errorf("migrar la cola de cierre (intentos_tablero): %w", err)
		}
	}
	return nil
}

func (c *Cola) Cerrar() error { return c.db.Close() }

// Encolar crea o pospone el cierre pendiente de la sesión.
func (c *Cola) Encolar(t Trabajo, cuando time.Time) error {
	ahora := time.Now().UnixMilli()
	_, err := c.db.Exec(`INSERT INTO cierres(sesion, workspace, repo, hilo, tablero, tarjeta, worktree, ultimo_msg, estado, ejecutar, creado)
		VALUES(?,?,?,?,?,?,?,?,'pendiente',?,?)
		ON CONFLICT(sesion) WHERE estado IN ('pendiente','corriendo')
		DO UPDATE SET ultimo_msg=CASE WHEN excluded.ultimo_msg<>'' THEN excluded.ultimo_msg ELSE ultimo_msg END,
		              ejecutar=CASE WHEN estado='pendiente' THEN excluded.ejecutar ELSE ejecutar END,
		              worktree=excluded.worktree,
		              workspace=CASE WHEN excluded.workspace<>'' THEN excluded.workspace ELSE workspace END,
		              repo=CASE WHEN excluded.repo<>'' THEN excluded.repo ELSE repo END,
		              hilo=CASE WHEN excluded.hilo<>'' THEN excluded.hilo ELSE hilo END`,
		t.Sesion, t.Workspace, t.Repo, t.Hilo, t.Tablero, t.Tarjeta, t.Worktree, t.UltimoMsg, cuando.UnixMilli(), ahora)
	return err
}

// Tomar marca como corriendo y devuelve los trabajos vencidos.
func (c *Cola) Tomar(ahora time.Time, limite int) ([]Trabajo, error) {
	tx, err := c.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	rows, err := tx.Query(`SELECT id, sesion, workspace, repo, hilo, tablero, tarjeta, worktree, ultimo_msg, aplicado, intentos, intentos_tablero, ejecutar, creado
		FROM cierres WHERE estado='pendiente' AND ejecutar<=? ORDER BY ejecutar LIMIT ?`, ahora.UnixMilli(), limite)
	if err != nil {
		return nil, err
	}
	var out []Trabajo
	for rows.Next() {
		var t Trabajo
		var ej, cr int64
		var aplicado string
		if err := rows.Scan(&t.ID, &t.Sesion, &t.Workspace, &t.Repo, &t.Hilo, &t.Tablero, &t.Tarjeta, &t.Worktree, &t.UltimoMsg, &aplicado, &t.Intentos, &t.IntentosTablero, &ej, &cr); err != nil {
			rows.Close()
			return nil, err
		}
		if aplicado != "" {
			var a Aplicado
			if json.Unmarshal([]byte(aplicado), &a) == nil { // ilegible: se trata como si no hubiera
				t.Aplicado = &a
			}
		}
		t.Estado, t.Ejecutar, t.Creado = Corriendo, time.UnixMilli(ej), time.UnixMilli(cr)
		out = append(out, t)
	}
	rows.Close()
	for _, t := range out {
		if _, err := tx.Exec(`UPDATE cierres SET estado='corriendo', intentos=intentos+1 WHERE id=?`, t.ID); err != nil {
			return nil, err
		}
	}
	return out, tx.Commit()
}

// GuardarAplicado anota en el trabajo el resultado ya escrito en la memoria,
// para que un reintento no vuelva a llamar al modelo.
func (c *Cola) GuardarAplicado(id int64, a Aplicado) error {
	b, err := json.Marshal(a)
	if err != nil {
		return err
	}
	_, err = c.db.Exec(`UPDATE cierres SET aplicado=? WHERE id=?`, string(b), id)
	return err
}

// Terminar cierra un trabajo como hecho o fallido.
func (c *Cola) Terminar(id int64, e Estado, errTxt string) error {
	if e != Hecho && e != Fallido {
		return fmt.Errorf("estado final inválido: %s", e)
	}
	_, err := c.db.Exec(`UPDATE cierres SET estado=?, error=? WHERE id=?`, e, errTxt, id)
	return err
}

// Reprogramar devuelve un trabajo a pendiente para más tarde (reintento o sesión activa).
func (c *Cola) Reprogramar(id int64, cuando time.Time, errTxt string, contarIntento bool) error {
	q := `UPDATE cierres SET estado='pendiente', ejecutar=?, error=? WHERE id=?`
	if !contarIntento {
		q = `UPDATE cierres SET estado='pendiente', ejecutar=?, error=?, intentos=MAX(intentos-1,0) WHERE id=?`
	}
	_, err := c.db.Exec(q, cuando.UnixMilli(), errTxt, id)
	return err
}

// ReprogramarTablero devuelve a pendiente un trabajo cuyo tablero falló: el
// intento no cuenta para el modelo (Tomar ya lo sumó, aquí se devuelve) y se
// anota en su propio contador.
func (c *Cola) ReprogramarTablero(id int64, cuando time.Time, errTxt string) error {
	_, err := c.db.Exec(`UPDATE cierres SET estado='pendiente', ejecutar=?, error=?, intentos=MAX(intentos-1,0), intentos_tablero=intentos_tablero+1 WHERE id=?`,
		cuando.UnixMilli(), errTxt, id)
	return err
}

// Listar devuelve los trabajos de una tarjeta (o todos si tarjeta es vacía), recientes primero.
func (c *Cola) Listar(tablero, tarjeta string, limite int) ([]Trabajo, error) {
	q := `SELECT id, sesion, workspace, repo, hilo, tablero, tarjeta, worktree, estado, intentos, intentos_tablero, ejecutar, error, creado FROM cierres`
	var args []any
	if tarjeta != "" {
		q += ` WHERE tablero=? AND tarjeta=?`
		args = append(args, tablero, tarjeta)
	}
	q += ` ORDER BY id DESC LIMIT ?`
	args = append(args, limite)
	rows, err := c.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Trabajo
	for rows.Next() {
		var t Trabajo
		var ej, cr int64
		if err := rows.Scan(&t.ID, &t.Sesion, &t.Workspace, &t.Repo, &t.Hilo, &t.Tablero, &t.Tarjeta, &t.Worktree, &t.Estado, &t.Intentos, &t.IntentosTablero, &ej, &t.Error, &cr); err != nil {
			return nil, err
		}
		t.Ejecutar, t.Creado = time.UnixMilli(ej), time.UnixMilli(cr)
		out = append(out, t)
	}
	return out, rows.Err()
}

// ErrSesionActiva indica que la sesión volvió a trabajar: el cierre se pospone.
var ErrSesionActiva = errors.New("la sesión está activa")

// esperar duerme d o hasta que ctx acabe.
func esperar(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}
