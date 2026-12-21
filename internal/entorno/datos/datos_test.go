package datos

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

// baseSQLite crea un archivo SQLite de verdad con dos tablas y devuelve su ruta.
func baseSQLite(t *testing.T, extra ...string) string {
	t.Helper()
	ruta := filepath.Join(t.TempDir(), "app.db")
	db, err := sql.Open("sqlite", ruta)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	sentencias := append([]string{
		`CREATE TABLE usuarios (id INTEGER PRIMARY KEY, nombre TEXT NOT NULL, saldo REAL, foto BLOB, nota TEXT)`,
		`CREATE TABLE pedidos (id INTEGER PRIMARY KEY, usuario_id INTEGER, total INTEGER)`,
		`CREATE VIEW grandes AS SELECT * FROM pedidos WHERE total > 100`,
		`INSERT INTO usuarios (id, nombre, saldo, foto) VALUES (1, 'ana', 10.5, x'DEADBEEF'), (2, 'beto', NULL, NULL)`,
		`INSERT INTO pedidos (id, usuario_id, total) VALUES (1, 1, 50), (2, 1, 500)`,
	}, extra...)
	for _, s := range sentencias {
		if _, err := db.Exec(s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	return ruta
}

func abrirSQLite(t *testing.T, ruta string) *Conexion {
	t.Helper()
	c, err := Abrir(context.Background(), Spec{Nombre: "app", Driver: DriverSQLite, Ruta: ruta})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Cerrar)
	return c
}

// contar lee el número de filas de una tabla directamente, sin pasar por el explorador.
func contar(t *testing.T, ruta, tabla string) int {
	t.Helper()
	db, err := sql.Open("sqlite", ruta)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var n int
	if err := db.QueryRow("SELECT count(*) FROM " + tabla).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestConsultarSQLiteDevuelveFilasYTipos(t *testing.T) {
	c := abrirSQLite(t, baseSQLite(t))
	res, err := c.Consultar(context.Background(), `SELECT id, nombre, saldo, foto FROM usuarios ORDER BY id`, OpcionesConsulta{})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Columnas) != 4 || res.Columnas[1].Nombre != "nombre" {
		t.Fatalf("columnas: %+v", res.Columnas)
	}
	if len(res.Filas) != 2 || res.Truncado {
		t.Fatalf("filas: %+v", res.Filas)
	}
	f := res.Filas[0]
	if f[0] != int64(1) || f[1] != "ana" || f[2] != 10.5 {
		t.Fatalf("fila 1: %#v", f)
	}
	if b, ok := f[3].(Binario); !ok || b.Bytes != 4 || b.Hex != "deadbeef" {
		t.Fatalf("un binario sale como su tamaño y su comienzo: %#v", f[3])
	}
	if res.Filas[1][2] != nil || res.Filas[1][3] != nil {
		t.Fatalf("NULL es null: %#v", res.Filas[1])
	}
	if _, err := json.Marshal(res); err != nil {
		t.Fatalf("la respuesta debe poder ir como JSON: %v", err)
	}
}

func TestConsultarLimiteYCeldasGrandes(t *testing.T) {
	c := abrirSQLite(t, baseSQLite(t, `INSERT INTO usuarios (id, nombre, nota) VALUES (3, 'cris', '`+strings.Repeat("ñ", MaxCelda)+`')`))
	res, err := c.Consultar(context.Background(), `SELECT id FROM usuarios ORDER BY id`, OpcionesConsulta{Limite: 2})
	if err != nil || len(res.Filas) != 2 || !res.Truncado {
		t.Fatalf("con más filas que el límite, se corta y se dice: %v %+v", err, res)
	}
	res, err = c.Consultar(context.Background(), `SELECT nota FROM usuarios WHERE id = 3`, OpcionesConsulta{})
	if err != nil {
		t.Fatal(err)
	}
	nota := res.Filas[0][0].(string)
	if len(nota) > MaxCelda || res.CeldasRecortadas != 1 {
		t.Fatalf("una celda grande se recorta (%d bytes, recortadas %d)", len(nota), res.CeldasRecortadas)
	}
	if !strings.HasSuffix(nota, "ñ") || strings.ContainsRune(nota, '�') {
		t.Fatal("el recorte no parte un carácter")
	}
	for _, o := range []OpcionesConsulta{{Limite: -1}, {Limite: MaxLimite + 1}, {Plazo: -time.Second}, {Plazo: time.Hour}} {
		if _, err := c.Consultar(context.Background(), "SELECT 1", o); !errors.Is(err, ErrSentencia) {
			t.Errorf("%+v debe ser ErrSentencia, fue %v", o, err)
		}
	}
	for _, q := range []string{"", "  \n ", "SELECT 1\x00", strings.Repeat("x", MaxSentencia+1)} {
		if _, err := c.Consultar(context.Background(), q, OpcionesConsulta{}); !errors.Is(err, ErrSentencia) {
			t.Errorf("sentencia inválida %.20q: %v", q, err)
		}
	}
}

// El criterio del hito: un UPDATE sin activar la escritura falla en la base, no
// solo en amnesia. Consultar no mira la sentencia: cada una de estas llega a
// SQLite, y SQLite la rechaza. El archivo queda intacto.
func TestSentenciasQueEscribenFallanEnLaBase(t *testing.T) {
	ruta := baseSQLite(t)
	c := abrirSQLite(t, ruta)
	ctx := context.Background()

	res, err := c.Consultar(ctx, `UPDATE usuarios SET nombre = 'x'`, OpcionesConsulta{})
	if !errors.Is(err, ErrSQL) || !strings.Contains(err.Error(), "readonly") {
		t.Fatalf("el UPDATE debe fallar con el error de la base («attempt to write a readonly database»): %v %+v", err, res)
	}

	for _, q := range []string{
		`INSERT INTO usuarios (id, nombre) VALUES (9, 'z')`,
		`DELETE FROM pedidos`,
		`DROP TABLE pedidos`,
		`CREATE TABLE nueva (a int)`,
		`ALTER TABLE usuarios ADD COLUMN z int`,
		// Intentos de saltarse la protección con la propia sesión.
		`PRAGMA query_only = 0; UPDATE usuarios SET nombre = 'x'`,
		`SELECT 1; UPDATE usuarios SET nombre = 'x'`,
		`COMMIT; UPDATE usuarios SET nombre = 'x'`,
		`WITH t AS (SELECT 1) UPDATE usuarios SET nombre = 'x'`,
		// Sin escribir en la base, escribir en otro sitio o leer otra base.
		`ATTACH DATABASE '` + ruta + `' AS otra`,
		`VACUUM INTO '` + filepath.Join(t.TempDir(), "copia.db") + `'`,
	} {
		if _, err := c.Consultar(ctx, q, OpcionesConsulta{}); !errors.Is(err, ErrSQL) {
			t.Errorf("%q debe rechazarla la base, fue %v", q, err)
		}
	}

	// Tras todo eso la sesión sigue protegida (las sentencias anteriores no la cambian).
	if _, err := c.Consultar(ctx, `PRAGMA query_only = 0`, OpcionesConsulta{}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Consultar(ctx, `DELETE FROM usuarios`, OpcionesConsulta{}); !errors.Is(err, ErrSQL) {
		t.Fatalf("apagar query_only en una sentencia no vale para la siguiente: %v", err)
	}
	if n := contar(t, ruta, "usuarios"); n != 2 {
		t.Fatalf("los datos no se tocaron: %d usuarios", n)
	}
	res, err = c.Consultar(ctx, `SELECT nombre FROM usuarios WHERE id = 1`, OpcionesConsulta{})
	if err != nil || res.Filas[0][0] != "ana" {
		t.Fatalf("%v %+v", err, res)
	}
}

// La protección es de la conexión, no del código que arma la sentencia: el pool
// de lectura rechaza el UPDATE aunque se lo dé quien se salte a Consultar.
func TestElPoolDeLecturaEsDeSoloLectura(t *testing.T) {
	ruta := baseSQLite(t)
	c := abrirSQLite(t, ruta)
	if _, err := c.lectura.Exec(`UPDATE usuarios SET nombre = 'x'`); err == nil || !strings.Contains(err.Error(), "readonly") {
		t.Fatalf("la base, con la conexión de lectura abierta tal cual, rechaza escribir: %v", err)
	}
	if _, err := c.lectura.Exec(`PRAGMA query_only = 0`); err != nil {
		t.Fatal(err)
	}
	if _, err := c.lectura.Exec(`INSERT INTO pedidos VALUES (9, 1, 1)`); err == nil {
		t.Fatal("ni apagando query_only: el archivo está abierto de solo lectura")
	}
}

func TestSQLiteEnWALSeLee(t *testing.T) {
	ruta := baseSQLite(t, `PRAGMA journal_mode = WAL`)
	// Quien escribe en la app tiene la base abierta en WAL mientras se explora.
	app, err := sql.Open("sqlite", ruta)
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	if _, err := app.Exec(`INSERT INTO pedidos VALUES (3, 2, 7)`); err != nil {
		t.Fatal(err)
	}
	c := abrirSQLite(t, ruta)
	res, err := c.Consultar(context.Background(), `SELECT count(*) FROM pedidos`, OpcionesConsulta{})
	if err != nil || res.Filas[0][0] != int64(3) {
		t.Fatalf("%v %+v", err, res)
	}
	if _, err := c.Consultar(context.Background(), `INSERT INTO pedidos VALUES (4, 2, 7)`, OpcionesConsulta{}); !errors.Is(err, ErrSQL) {
		t.Fatalf("en WAL también es de solo lectura: %v", err)
	}
}

func TestTablasYMuestra(t *testing.T) {
	c := abrirSQLite(t, baseSQLite(t))
	ts, err := c.Tablas(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, tb := range ts {
		got[tb.Nombre] = tb.Tipo
	}
	if len(got) != 3 || got["usuarios"] != "tabla" || got["grandes"] != "vista" {
		t.Fatalf("tablas: %+v", ts)
	}
	res, err := c.Muestra(context.Background(), "", "pedidos", 1)
	if err != nil || len(res.Filas) != 1 || !res.Truncado {
		t.Fatalf("muestra de una fila: %v %+v", err, res)
	}
	// Un nombre que no está en el listado no llega a la base (y no se arma SQL con él).
	for _, malo := range []string{"nada", `pedidos"; DROP TABLE pedidos; --`, "sqlite_master"} {
		if _, err := c.Muestra(context.Background(), "", malo, 5); !errors.Is(err, ErrNoExiste) {
			t.Errorf("%q: %v", malo, err)
		}
	}
	// Los identificadores raros se citan.
	c2 := abrirSQLite(t, baseSQLite(t, `CREATE TABLE "raro ""nombre" (a int)`, `INSERT INTO "raro ""nombre" VALUES (1)`))
	if res, err := c2.Muestra(context.Background(), "", `raro "nombre`, 5); err != nil || len(res.Filas) != 1 {
		t.Fatalf("%v %+v", err, res)
	}
}

func TestSpecInvalida(t *testing.T) {
	ruta := baseSQLite(t)
	ctx := context.Background()
	casos := []Spec{
		{Nombre: "App", Driver: DriverSQLite, Ruta: ruta},       // mayúsculas
		{Nombre: "", Driver: DriverSQLite, Ruta: ruta},          //
		{Nombre: "a b", Driver: DriverSQLite, Ruta: ruta},       //
		{Nombre: "app", Driver: "oracle", Ruta: ruta},           // driver
		{Nombre: "app", Driver: DriverSQLite, Ruta: "app.db"},   // relativa
		{Nombre: "app", Driver: DriverSQLite, Ruta: ruta + "x"}, // no existe: no se crea
		{Nombre: "app", Driver: DriverSQLite, Ruta: filepath.Dir(ruta)},
		{Nombre: "app", Driver: DriverPostgres, DSN: "esto no es un dsn ::"},
		{Nombre: "app", Driver: DriverMySQL, DSN: "esto no es un dsn"},
	}
	for _, s := range casos {
		if _, err := Abrir(ctx, s); !errors.Is(err, ErrSpec) {
			t.Errorf("%+v: debe ser ErrSpec, fue %v", s, err)
		}
	}
	if _, err := os.Stat(ruta + "x"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("un archivo que no existe no se crea: %v", err)
	}
}

func TestBasesAjenasNoSeAbrenSinPermiso(t *testing.T) {
	ctx := context.Background()
	for _, s := range []Spec{
		{Nombre: "x", Driver: DriverPostgres, DSN: "postgres://u:secreta@db.ejemplo.com:5432/app"},
		{Nombre: "x", Driver: DriverPostgres, DSN: "postgres://u:secreta@10.0.0.5/app"},
		{Nombre: "x", Driver: DriverPostgres, DSN: "postgres://u:secreta@127.0.0.1,db.ejemplo.com/app"},
		{Nombre: "x", Driver: DriverMySQL, DSN: "u:secreta@tcp(db.ejemplo.com:3306)/app"},
		{Nombre: "x", Driver: DriverMySQL, DSN: "u:secreta@tcp(192.168.1.9:3306)/app"},
	} {
		_, err := Abrir(ctx, s)
		if !errors.Is(err, ErrRemoto) {
			t.Errorf("%s: una base de otra máquina no se abre sin permiso: %v", s.DSN, err)
		}
		if err != nil && strings.Contains(err.Error(), "secreta") {
			t.Errorf("el error no puede llevar la contraseña: %v", err)
		}
	}
}

func TestLoopbackCuenta(t *testing.T) {
	for h, quiero := range map[string]bool{
		"": true, "localhost": true, "LOCALHOST": true, "app.localhost": true, "127.0.0.1": true, "127.5.5.5": true, "::1": true, "[::1]": true,
		"/var/run/postgresql": true, "db": false, "10.0.0.1": false, "localhost.evil.com": false, "evil-localhost": false, "0.0.0.0": false,
	} {
		if esLocal(h) != quiero {
			t.Errorf("esLocal(%q) debía ser %v", h, quiero)
		}
	}
}

// Sin servidor al que llegar, el error dice dónde y no lleva la contraseña ni el DSN.
func TestErroresDeConexionNoFiltranElDSN(t *testing.T) {
	ctx := context.Background()
	for _, s := range []Spec{
		{Nombre: "x", Driver: DriverPostgres, DSN: "postgres://usuario:secretisima@127.0.0.1:1/app?sslmode=disable&connect_timeout=2"},
		{Nombre: "x", Driver: DriverMySQL, DSN: "usuario:secretisima@tcp(127.0.0.1:1)/app"},
	} {
		_, err := Abrir(ctx, s)
		if !errors.Is(err, ErrConexion) {
			t.Fatalf("%s: %v", s.Driver, err)
		}
		if strings.Contains(err.Error(), "secretisima") || strings.Contains(err.Error(), s.DSN) {
			t.Errorf("%s: el error filtra el DSN: %v", s.Driver, err)
		}
	}
}

func TestLimpiarQuitaLosSecretos(t *testing.T) {
	d := &dialecto{secretos: []string{"", "clave123", "postgres://u:clave123@h/db"}}
	got := d.limpiar("fallo con postgres://u:clave123@h/db y clave123")
	if strings.Contains(got, "clave123") {
		t.Fatal(got)
	}
}

func TestInfoNoLlevaElDSN(t *testing.T) {
	// Sin servidor no hay Info: se comprueba con el dialecto, que es de donde sale.
	d, err := dialectoPostgres(Spec{Driver: DriverPostgres, DSN: "postgres://usuario:secretisima@localhost:5555/mi_base"})
	if err != nil {
		t.Fatal(err)
	}
	if d.destino != "localhost:5555/mi_base" || d.usuario != "usuario" {
		t.Fatalf("destino %q usuario %q", d.destino, d.usuario)
	}
	m, err := dialectoMySQL(Spec{Driver: DriverMySQL, DSN: "usuario:secretisima@tcp(127.0.0.1:3307)/mi_base"})
	if err != nil {
		t.Fatal(err)
	}
	if m.destino != "127.0.0.1:3307/mi_base" || m.usuario != "usuario" {
		t.Fatalf("destino %q usuario %q", m.destino, m.usuario)
	}
	for _, x := range []string{d.destino, d.usuario, m.destino, m.usuario} {
		if strings.Contains(x, "secretisima") {
			t.Fatal("el destino no puede llevar la contraseña")
		}
	}
}

func TestLaRutaSQLiteSeRevisaEnCadaApertura(t *testing.T) {
	ruta := baseSQLite(t)
	otra := baseSQLite(t)
	revisiones := 0
	valida := true
	c, err := Abrir(context.Background(), Spec{Nombre: "app", Driver: DriverSQLite, Ruta: ruta, Revisar: func() error {
		revisiones++
		if !valida {
			return errors.New("fuera del worktree")
		}
		return nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Cerrar()
	if revisiones == 0 {
		t.Fatal("al abrir se revisa")
	}
	// El pool suelta sus conexiones y la siguiente reabre el archivo por ruta.
	c.lectura.SetMaxIdleConns(0)
	c.lectura.SetMaxIdleConns(1)
	antes := revisiones
	if _, err := c.Consultar(context.Background(), "SELECT 1", OpcionesConsulta{}); err != nil {
		t.Fatal(err)
	}
	if revisiones <= antes {
		t.Fatal("una conexión nueva del pool vuelve a revisar la ruta")
	}
	// Ahora la ruta ya no es válida: una conexión nueva no abre el archivo.
	valida = false
	c.lectura.SetMaxIdleConns(0)
	c.lectura.SetMaxIdleConns(1)
	_, err = c.Consultar(context.Background(), "SELECT 1", OpcionesConsulta{})
	if !errors.Is(err, ErrConexion) || strings.Contains(err.Error(), ruta) {
		t.Fatalf("la apertura falla sin decir la ruta: %v", err)
	}
	// Y la de escritura también.
	if _, err := c.escribir(context.Background(), "DELETE FROM pedidos", time.Second); err == nil {
		t.Fatal("la escritura también revisa")
	}
	if contar(t, otra, "pedidos") != 2 || contar(t, ruta, "pedidos") != 2 {
		t.Fatal("nada se escribió")
	}
}

func TestUnEnlaceSimbolicoPuestoDespuesNoSeAbre(t *testing.T) {
	ruta := baseSQLite(t)
	fuera := baseSQLite(t)
	c := abrirSQLite(t, ruta)
	if _, err := c.Consultar(context.Background(), "SELECT 1", OpcionesConsulta{}); err != nil {
		t.Fatal(err)
	}
	// El archivo se reemplaza por un enlace a otra base, fuera de donde estaba.
	if err := os.Remove(ruta); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(fuera, ruta); err != nil {
		t.Skip("sin enlaces simbólicos:", err)
	}
	c.lectura.SetMaxIdleConns(0)
	c.lectura.SetMaxIdleConns(1)
	if _, err := c.Consultar(context.Background(), "SELECT 1", OpcionesConsulta{}); !errors.Is(err, ErrConexion) {
		t.Fatalf("no se abre lo que ya es un enlace: %v", err)
	}
	if _, err := Abrir(context.Background(), Spec{Nombre: "x", Driver: DriverSQLite, Ruta: ruta}); !errors.Is(err, ErrSpec) {
		t.Fatalf("tampoco se registra: %v", err)
	}
}
