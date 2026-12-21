package datos

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// Conexion es una base conectada: un pool de solo lectura y, abierto solo si hace
// falta escribir, otro de escritura. Es seguro para usar desde varias goroutines.
type Conexion struct {
	info Info
	d    *dialecto

	mu       sync.Mutex
	lectura  *sql.DB
	escritor *sql.DB
	cerrada  bool
	uso      int // operaciones en curso: los pools se sueltan cuando terminan
}

// Abrir prepara una conexión y comprueba que la base responde. Es lo único que
// mira el DSN: devuelve errores sin él.
func Abrir(ctx context.Context, s Spec) (*Conexion, error) {
	if !NombreValido(s.Nombre) {
		return nil, fmt.Errorf("%w: el nombre debe ser minúsculas, dígitos, «-» o «_» (hasta 32)", ErrSpec)
	}
	var d *dialecto
	var err error
	switch s.Driver {
	case DriverSQLite:
		d, err = dialectoSQLite(s)
	case DriverPostgres:
		d, err = dialectoPostgres(s)
	case DriverMySQL:
		d, err = dialectoMySQL(s)
	default:
		return nil, fmt.Errorf("%w: driver %q (admitidos: sqlite, postgres, mysql)", ErrSpec, s.Driver)
	}
	if err != nil {
		return nil, err
	}
	c := &Conexion{d: d, info: Info{
		Nombre: s.Nombre, Driver: s.Driver, Destino: d.destino, Usuario: d.usuario,
		SoloLectura: s.SoloLectura, Remoto: d.remoto,
	}}
	db, err := d.abrir(false)
	if err != nil {
		return nil, c.errorDe(ErrConexion, err)
	}
	ajustarPool(db)
	c.lectura = db
	pctx, cancelar := context.WithTimeout(ctx, PlazoConexion)
	defer cancelar()
	if err := db.PingContext(pctx); err != nil {
		db.Close()
		return nil, c.errorDe(ErrConexion, err)
	}
	return c, nil
}

// ajustarPool acota lo que una conexión de la persona le cuesta a su base: pocas
// conexiones abiertas y las ociosas se sueltan.
func ajustarPool(db *sql.DB) {
	db.SetMaxOpenConns(4)
	db.SetMaxIdleConns(1)
	db.SetConnMaxIdleTime(time.Minute)
	db.SetConnMaxLifetime(10 * time.Minute)
}

// Info describe la conexión (sin secretos).
func (c *Conexion) Info() Info { return c.info }

// Cerrar cierra la conexión. Lo que está en curso termina; lo nuevo es ErrCerrado.
func (c *Conexion) Cerrar() {
	c.mu.Lock()
	c.cerrada = true
	libre := c.uso == 0
	c.mu.Unlock()
	if libre {
		c.soltar()
	}
}

// empezar anota una operación en curso, para que Cerrar no suelte los pools bajo ella.
func (c *Conexion) empezar() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cerrada {
		return ErrCerrado
	}
	c.uso++
	return nil
}

func (c *Conexion) terminar() {
	c.mu.Lock()
	c.uso--
	libre := c.cerrada && c.uso == 0
	c.mu.Unlock()
	if libre {
		c.soltar()
	}
}

// soltar cierra los pools (se puede llamar más de una vez).
func (c *Conexion) soltar() {
	c.mu.Lock()
	l, e := c.lectura, c.escritor
	c.mu.Unlock()
	if l != nil {
		l.Close()
	}
	if e != nil {
		e.Close()
	}
}

// errorDe envuelve un error de la base: su texto, sin los secretos de la conexión.
func (c *Conexion) errorDe(base, err error) error {
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("%w: se acabó el plazo (%w)", base, context.DeadlineExceeded)
	}
	if errors.Is(err, context.Canceled) {
		return err
	}
	return fmt.Errorf("%w: %s", base, c.d.limpiar(err.Error()))
}

// poolEscritura abre el pool de escritura la primera vez que hace falta. Solo se
// llama dentro de empezar/terminar.
func (c *Conexion) poolEscritura() (*sql.DB, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.escritor == nil {
		db, err := c.d.abrir(true)
		if err != nil {
			return nil, c.errorDe(ErrConexion, err)
		}
		ajustarPool(db)
		c.escritor = db
	}
	return c.escritor, nil
}

// Consultar ejecuta una sentencia sobre la conexión de solo lectura de la base.
// No mira qué sentencia es: si escribe, la base la rechaza (ErrSQL).
func (c *Conexion) Consultar(ctx context.Context, sentencia string, o OpcionesConsulta) (Resultado, error) {
	if err := sentenciaValida(sentencia); err != nil {
		return Resultado{}, err
	}
	limite, err := o.limite()
	if err != nil {
		return Resultado{}, err
	}
	plazo, err := o.plazo()
	if err != nil {
		return Resultado{}, err
	}
	ctx, cancelar := context.WithTimeout(ctx, plazo)
	defer cancelar()
	return c.consultar(ctx, sentencia, limite)
}

func (c *Conexion) consultar(ctx context.Context, sentencia string, limite int) (Resultado, error) {
	ini := time.Now()
	if err := c.empezar(); err != nil {
		return Resultado{}, err
	}
	defer c.terminar()
	conn, err := c.lectura.Conn(ctx)
	if err != nil {
		return Resultado{}, c.errorDe(ErrConexion, err)
	}
	defer conn.Close()
	// La protección se reafirma en cada sentencia sobre la conexión que va a usarla.
	if err := c.d.proteger(ctx, conn, true); err != nil {
		return Resultado{}, c.errorDe(ErrSQL, err)
	}
	var q interface {
		QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	} = conn
	if c.d.txLectura {
		tx, err := conn.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
		if err != nil {
			return Resultado{}, c.errorDe(ErrSQL, err)
		}
		defer tx.Rollback() //nolint:errcheck // la sentencia pudo cerrarla; no cambia nada
		q = tx
	}
	rows, err := q.QueryContext(ctx, sentencia)
	if err != nil {
		return Resultado{}, c.errorDe(ErrSQL, err)
	}
	defer rows.Close()
	res, err := leerFilas(rows, limite)
	if err != nil {
		return Resultado{}, c.errorDe(ErrSQL, err)
	}
	res.DuracionMS = time.Since(ini).Milliseconds()
	return res, nil
}

// escribir ejecuta una sentencia por la conexión de escritura, en una transacción.
// El texto va tal cual y sin parámetros: en pgx eso fuerza el protocolo simple
// (pgx lo hace siempre que no hay argumentos) y en SQLite se ejecutan todas las
// sentencias del texto, así que un COMMIT dentro del texto sale de la transacción;
// por eso el Gestor confirma el texto exacto.
// No comprueba la activación ni la confirmación: eso es del Gestor, que es quien
// la expone (por eso no es pública).
func (c *Conexion) escribir(ctx context.Context, sentencia string, plazo time.Duration) (Escritura, error) {
	if c.info.SoloLectura {
		return Escritura{}, ErrSoloLectura
	}
	if err := sentenciaValida(sentencia); err != nil {
		return Escritura{}, err
	}
	ctx, cancelar := context.WithTimeout(ctx, plazo)
	defer cancelar()
	ini := time.Now()
	if err := c.empezar(); err != nil {
		return Escritura{}, err
	}
	defer c.terminar()
	db, err := c.poolEscritura()
	if err != nil {
		return Escritura{}, err
	}
	conn, err := db.Conn(ctx)
	if err != nil {
		return Escritura{}, c.errorDe(ErrConexion, err)
	}
	defer conn.Close()
	if err := c.d.proteger(ctx, conn, false); err != nil {
		return Escritura{}, c.errorDe(ErrSQL, err)
	}
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return Escritura{}, c.errorDe(ErrSQL, err)
	}
	defer tx.Rollback() //nolint:errcheck // tras Commit no hace nada
	res, err := tx.ExecContext(ctx, sentencia)
	if err != nil {
		return Escritura{}, c.errorDe(ErrSQL, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		n = -1
	}
	if err := tx.Commit(); err != nil {
		return Escritura{}, c.errorDe(ErrSQL, err)
	}
	return Escritura{FilasAfectadas: n, DuracionMS: time.Since(ini).Milliseconds()}, nil
}

// Tablas lista las tablas y vistas de la base.
func (c *Conexion) Tablas(ctx context.Context) ([]Tabla, error) {
	ctx, cancelar := context.WithTimeout(ctx, PlazoPorDefecto)
	defer cancelar()
	res, err := c.consultar(ctx, c.d.listar, MaxLimite)
	if err != nil {
		return nil, err
	}
	out := make([]Tabla, 0, len(res.Filas))
	for _, f := range res.Filas {
		if len(f) < 3 {
			continue
		}
		esq, _ := f[0].(string)
		nom, _ := f[1].(string)
		tipo, _ := f[2].(string)
		out = append(out, Tabla{Esquema: esq, Nombre: nom, Tipo: tipo})
	}
	return out, nil
}

// Muestra devuelve las primeras filas de una tabla que está en el listado de la
// base (el nombre se compara con él antes de usarlo, y se cita).
func (c *Conexion) Muestra(ctx context.Context, esquema, tabla string, limite int) (Resultado, error) {
	lim, err := OpcionesConsulta{Limite: limite}.limite()
	if err != nil {
		return Resultado{}, err
	}
	ts, err := c.Tablas(ctx)
	if err != nil {
		return Resultado{}, err
	}
	var t *Tabla
	for i := range ts {
		if ts[i].Nombre == tabla && (esquema == "" || ts[i].Esquema == esquema) {
			t = &ts[i]
			break
		}
	}
	if t == nil {
		return Resultado{}, fmt.Errorf("%w: no hay una tabla %q", ErrNoExiste, tabla)
	}
	// Una fila de más para saber si había más que mostrar (Truncado).
	return c.Consultar(ctx, c.d.limitar(c.nombreTabla(*t), lim+1), OpcionesConsulta{Limite: lim})
}

// nombreTabla es el nombre citado de una tabla, con su esquema si lo tiene.
func (c *Conexion) nombreTabla(t Tabla) string {
	if t.Esquema == "" {
		return c.d.comillas(t.Nombre)
	}
	return c.d.comillas(t.Esquema) + "." + c.d.comillas(t.Nombre)
}

// leerFilas recorre rows hasta limite filas, MaxBytesRespuesta bytes o el final.
func leerFilas(rows *sql.Rows, limite int) (Resultado, error) {
	tipos, err := rows.ColumnTypes()
	if err != nil {
		return Resultado{}, err
	}
	res := Resultado{Columnas: make([]Columna, len(tipos)), Filas: [][]any{}}
	binaria := make([]bool, len(tipos))
	for i, t := range tipos {
		tn := strings.ToUpper(t.DatabaseTypeName())
		res.Columnas[i] = Columna{Nombre: t.Name(), Tipo: strings.ToLower(tn)}
		switch tn {
		case "BLOB", "TINYBLOB", "MEDIUMBLOB", "LONGBLOB", "BINARY", "VARBINARY", "BYTEA":
			binaria[i] = true
		}
	}
	bytesTotal := 0
	for rows.Next() {
		if len(res.Filas) >= limite || bytesTotal >= MaxBytesRespuesta {
			res.Truncado = true
			break
		}
		vals := make([]any, len(tipos))
		ptrs := make([]any, len(tipos))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return Resultado{}, err
		}
		fila := make([]any, len(vals))
		for i, v := range vals {
			var recortada bool
			fila[i], recortada = valorJSON(v, binaria[i])
			if recortada {
				res.CeldasRecortadas++
			}
			bytesTotal += tamValor(fila[i])
		}
		res.Filas = append(res.Filas, fila)
	}
	if err := rows.Err(); err != nil {
		return Resultado{}, err
	}
	return res, nil
}

// valorJSON lleva un valor de la base a algo que JSON puede llevar.
func valorJSON(v any, binario bool) (any, bool) {
	switch x := v.(type) {
	case nil:
		return nil, false
	case bool, int64:
		return x, false
	case int:
		return int64(x), false
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) { // JSON no los lleva
			return fmt.Sprint(x), false
		}
		return x, false
	case time.Time:
		return x.Format(time.RFC3339Nano), false
	case string:
		return recortarTexto(x)
	case []byte:
		if !binario && utf8.Valid(x) && !strings.ContainsRune(string(x), 0) {
			return recortarTexto(string(x))
		}
		corte := x
		if len(corte) > 32 {
			corte = corte[:32]
		}
		return Binario{Bytes: len(x), Hex: fmt.Sprintf("%x", corte)}, false
	}
	return recortarTexto(fmt.Sprint(v))
}

func recortarTexto(s string) (any, bool) {
	if len(s) <= MaxCelda {
		return s, false
	}
	corte := MaxCelda
	for corte > 0 && !utf8.RuneStart(s[corte]) { // no partir un carácter
		corte--
	}
	return s[:corte], true
}

func tamValor(v any) int {
	switch x := v.(type) {
	case string:
		return len(x)
	case Binario:
		return 64
	}
	return 8
}
