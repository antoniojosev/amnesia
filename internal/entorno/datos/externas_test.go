package datos

import (
	"context"
	"database/sql"
	"errors"
	"flag"
	"os"
	"strings"
	"testing"

	_ "github.com/go-sql-driver/mysql"
	_ "github.com/jackc/pgx/v5/stdlib"
)

// PostgreSQL y MySQL de verdad solo se prueban si se dice dónde están: son
// servidores que hay que tener corriendo. SQLite, en cambio, se prueba siempre.
//
//	go test ./internal/entorno/datos -datos.pg='postgres://postgres:pw@127.0.0.1:5432/amn?sslmode=disable' \
//	                                  -datos.mysql='root:pw@tcp(127.0.0.1:3306)/amn'
//
// También sirven las variables AMNESIA_TEST_PG y AMNESIA_TEST_MYSQL. Las pruebas
// crean y borran la tabla amnesia_datos_prueba y no tocan nada más: apúntalas a
// una base de usar y tirar.
var (
	dsnPG    = flag.String("datos.pg", os.Getenv("AMNESIA_TEST_PG"), "DSN de un PostgreSQL de pruebas (vacío: se omiten esas pruebas)")
	dsnMySQL = flag.String("datos.mysql", os.Getenv("AMNESIA_TEST_MYSQL"), "DSN de un MySQL de pruebas (vacío: se omiten esas pruebas)")
)

func TestPostgresReal(t *testing.T) {
	if *dsnPG == "" {
		t.Skip("sin -datos.pg: no se prueba contra un PostgreSQL real")
	}
	probarExterna(t, DriverPostgres, "pgx", *dsnPG, []string{
		`SET default_transaction_read_only = off`,
		`SET SESSION CHARACTERISTICS AS TRANSACTION READ WRITE`,
		`BEGIN READ WRITE`,
		`COMMIT; UPDATE amnesia_datos_prueba SET nombre = 'x'`,
		`COMMIT; SET default_transaction_read_only = off; UPDATE amnesia_datos_prueba SET nombre = 'x'`,
		`END; UPDATE amnesia_datos_prueba SET nombre = 'x'`,
		`SELECT 1; UPDATE amnesia_datos_prueba SET nombre = 'x'`,
		`WITH t AS (UPDATE amnesia_datos_prueba SET nombre = 'x' RETURNING 1) SELECT * FROM t`,
		`SELECT set_config('default_transaction_read_only', 'off', false)`,
		`CREATE TABLE amnesia_datos_otra (a int)`,
		`TRUNCATE amnesia_datos_prueba`,
	}, "read-only")
}

func TestMySQLReal(t *testing.T) {
	if *dsnMySQL == "" {
		t.Skip("sin -datos.mysql: no se prueba contra un MySQL real")
	}
	probarExterna(t, DriverMySQL, "mysql", *dsnMySQL, []string{
		`SET SESSION TRANSACTION READ WRITE`,
		`SET SESSION transaction_read_only = 0`,
		`START TRANSACTION READ WRITE`,
		`COMMIT; UPDATE amnesia_datos_prueba SET nombre = 'x'`,
		`SELECT 1; UPDATE amnesia_datos_prueba SET nombre = 'x'`,
		`CREATE TABLE amnesia_datos_otra (a int)`,
		`TRUNCATE amnesia_datos_prueba`,
		`DROP TABLE amnesia_datos_prueba`,
	}, "read only")
}

// probarExterna ejecuta contra un servidor de verdad lo mismo que las pruebas de
// SQLite: la lectura es de solo lectura en la base, con la sesión reafirmada
// sentencia a sentencia, y la escritura pide activación y confirmación.
func probarExterna(t *testing.T, driver, nombreDriver, dsn string, intentos []string, frase string) {
	t.Helper()
	ctx := context.Background()
	raw, err := sql.Open(nombreDriver, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	if err := raw.PingContext(ctx); err != nil {
		t.Fatalf("no llego al servidor de pruebas: %v", err)
	}
	for _, s := range []string{
		`DROP TABLE IF EXISTS amnesia_datos_prueba`, `DROP TABLE IF EXISTS amnesia_datos_otra`,
		`CREATE TABLE amnesia_datos_prueba (id integer PRIMARY KEY, nombre varchar(40), foto ` + map[string]string{DriverPostgres: "bytea", DriverMySQL: "blob"}[driver] + `)`,
		`INSERT INTO amnesia_datos_prueba (id, nombre, foto) VALUES (1, 'ana', NULL), (2, 'beto', NULL)`,
	} {
		if _, err := raw.ExecContext(ctx, s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	t.Cleanup(func() {
		raw.Exec(`DROP TABLE IF EXISTS amnesia_datos_prueba`)
		raw.Exec(`DROP TABLE IF EXISTS amnesia_datos_otra`)
	})
	cuenta := func(donde string) int {
		var n int
		if err := raw.QueryRowContext(ctx, `SELECT count(*) FROM amnesia_datos_prueba `+donde).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	g := &Gestor{}
	defer g.Cerrar()
	info, err := g.Registrar(ctx, ent, Spec{Nombre: "srv", Driver: driver, DSN: dsn})
	if err != nil {
		t.Fatal(err)
	}
	if info.Driver != driver || strings.Contains(info.Destino, "pw") || info.Destino == "" {
		t.Fatalf("%+v", info)
	}

	// Lectura.
	res, err := g.Consultar(ctx, ent, "srv", `SELECT id, nombre FROM amnesia_datos_prueba ORDER BY id`, OpcionesConsulta{})
	if err != nil || len(res.Filas) != 2 || res.Filas[0][1] != "ana" {
		t.Fatalf("%v %+v", err, res)
	}

	// Un UPDATE sin activar la escritura lo rechaza la base.
	_, err = g.Consultar(ctx, ent, "srv", `UPDATE amnesia_datos_prueba SET nombre = 'x'`, OpcionesConsulta{})
	if !errors.Is(err, ErrSQL) || !strings.Contains(strings.ToLower(err.Error()), frase) {
		t.Fatalf("el UPDATE debe fallar con el error de solo lectura de la base (%q): %v", frase, err)
	}
	// Y nada de lo que una sentencia haga con la sesión deja escribir a la siguiente.
	for _, q := range intentos {
		g.Consultar(ctx, ent, "srv", q, OpcionesConsulta{}) // el resultado da igual: lo que cuenta es lo que sigue
		if _, err := g.Consultar(ctx, ent, "srv", `UPDATE amnesia_datos_prueba SET nombre = 'x'`, OpcionesConsulta{}); !errors.Is(err, ErrSQL) {
			t.Fatalf("tras %q la sesión sigue siendo de solo lectura: %v", q, err)
		}
		if n := cuenta(`WHERE nombre = 'x'`); n != 0 {
			t.Fatalf("%q escribió", q)
		}
	}
	if n := cuenta(``); n != 2 {
		t.Fatalf("los datos no se tocaron: %d filas", n)
	}

	// El pool de lectura, abierto tal cual, rechaza escribir.
	c, _ := g.conexion(ent, "srv")
	if _, err := c.lectura.Exec(`UPDATE amnesia_datos_prueba SET nombre = 'x'`); err == nil {
		t.Fatal("la conexión de lectura debe rechazar el UPDATE por sí sola")
	}

	// Tablas, muestra y un binario.
	ts, err := g.Tablas(ctx, ent, "srv")
	if err != nil {
		t.Fatal(err)
	}
	var esq string
	hay := false
	for _, tb := range ts {
		if tb.Nombre == "amnesia_datos_prueba" && tb.Tipo == "tabla" {
			hay, esq = true, tb.Esquema
		}
	}
	if !hay {
		t.Fatalf("la tabla de la prueba no sale: %+v", ts)
	}
	if m, err := g.Muestra(ctx, ent, "srv", esq, "amnesia_datos_prueba", 1); err != nil || len(m.Filas) != 1 || !m.Truncado {
		t.Fatalf("%v %+v", err, m)
	}

	// Escritura: apagada, rechazada sin tocar la base; activada, con confirmación.
	upd := `UPDATE amnesia_datos_prueba SET nombre = 'zeta' WHERE id = 1`
	if _, _, err := g.Escribir(ctx, ent, "srv", upd, ""); !errors.Is(err, ErrEscrituraInactiva) {
		t.Fatal(err)
	}
	g.ActivarEscritura(ent, true)
	_, pend, err := g.Escribir(ctx, ent, "srv", upd, "")
	if err != nil || pend == nil {
		t.Fatal(err)
	}
	if cuenta(`WHERE nombre = 'zeta'`) != 0 {
		t.Fatal("sin confirmar no se escribe")
	}
	w, _, err := g.Escribir(ctx, ent, "srv", upd, pend.Confirmacion)
	if err != nil || w.FilasAfectadas != 1 {
		t.Fatalf("%v %+v", err, w)
	}
	if cuenta(`WHERE nombre = 'zeta'`) != 1 {
		t.Fatal("la escritura confirmada se aplicó")
	}
	// Con la escritura activada, la lectura sigue siendo de solo lectura.
	if _, err := g.Consultar(ctx, ent, "srv", `UPDATE amnesia_datos_prueba SET nombre = 'x'`, OpcionesConsulta{}); !errors.Is(err, ErrSQL) {
		t.Fatalf("activar la escritura no abre la lectura: %v", err)
	}

	// Antes y después de una petición.
	r, err := g.Alrededor(ctx, ent, "srv", []string{`SELECT id, nombre FROM amnesia_datos_prueba ORDER BY id`}, 0, func(context.Context) error {
		_, err := raw.ExecContext(ctx, `INSERT INTO amnesia_datos_prueba (id, nombre) VALUES (3, 'cris')`)
		return err
	})
	if err != nil || r.ErrPeticion != "" || r.Diferencia.SinCambios {
		t.Fatalf("%v %+v", err, r)
	}
	if len(r.Diferencia.Conteos) != 1 || r.Diferencia.Conteos[0].Delta != 1 || len(r.Diferencia.Consultas) != 1 || len(r.Diferencia.Consultas[0].Agregadas) != 1 {
		t.Fatalf("%+v", r.Diferencia)
	}

	// Errores sin el DSN.
	_, err = g.Consultar(ctx, ent, "srv", `SELECT * FROM no_existe_esta_tabla`, OpcionesConsulta{})
	if !errors.Is(err, ErrSQL) || strings.Contains(err.Error(), "pw") && strings.Contains(err.Error(), dsn) {
		t.Fatalf("%v", err)
	}
}
