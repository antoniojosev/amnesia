package datos

import (
	"context"
	"database/sql"
	"fmt"
	"net"
	"strconv"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

func dialectoPostgres(s Spec) (*dialecto, error) {
	cfg, err := pgx.ParseConfig(s.DSN)
	if err != nil {
		return nil, fmt.Errorf("%w: el DSN de postgres no se entiende", ErrSpec)
	}
	secretos := []string{s.DSN, cfg.Password}
	hosts := []string{cfg.Host}
	for _, f := range cfg.Fallbacks {
		hosts = append(hosts, f.Host)
	}
	remoto := false
	for _, h := range hosts {
		if !esLocal(h) {
			remoto = true
		}
	}
	if remoto && !s.Remoto {
		return nil, fmt.Errorf("%w: %s; solo se conecta a bases de este equipo (loopback o socket) salvo que lo permitas", ErrRemoto, cfg.Host)
	}
	destino := net.JoinHostPort(cfg.Host, strconv.Itoa(int(cfg.Port)))
	if len(cfg.Host) > 0 && cfg.Host[0] == '/' {
		destino = cfg.Host
	}
	if cfg.Database != "" {
		destino += "/" + cfg.Database
	}
	return &dialecto{
		driver: DriverPostgres,
		abrir: func(escritura bool) (*sql.DB, error) {
			c := cfg.Copy()
			// Protocolo extendido: una sola sentencia por llamada. Con el simple, un
			// «COMMIT; SET …; UPDATE …» saldría de la transacción de solo lectura.
			c.DefaultQueryExecMode = pgx.QueryExecModeExec
			c.RuntimeParams["application_name"] = "amnesia"
			if !escritura {
				c.RuntimeParams["default_transaction_read_only"] = "on"
			}
			db := stdlib.OpenDB(*c)
			return db, nil
		},
		proteger: func(ctx context.Context, c *sql.Conn, lectura bool) error {
			if !lectura {
				return nil
			}
			_, err := c.ExecContext(ctx, "SET SESSION CHARACTERISTICS AS TRANSACTION READ ONLY")
			return err
		},
		txLectura: true,
		comillas:  func(id string) string { return citar(id, `"`) },
		listar: `SELECT table_schema, table_name, CASE table_type WHEN 'VIEW' THEN 'vista' ELSE 'tabla' END
			FROM information_schema.tables
			WHERE table_schema NOT IN ('pg_catalog','information_schema') AND table_schema NOT LIKE 'pg\_toast%'
			ORDER BY table_schema, table_name`,
		limitar:  func(t string, n int) string { return "SELECT * FROM " + t + " LIMIT " + strconv.Itoa(n) },
		secretos: secretos,
		destino:  destino,
		usuario:  cfg.User,
		remoto:   remoto,
	}, nil
}
