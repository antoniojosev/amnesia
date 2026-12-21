package datos

import (
	"context"
	"database/sql"
	"fmt"
	"net"
	"strconv"

	"github.com/go-sql-driver/mysql"
)

func dialectoMySQL(s Spec) (*dialecto, error) {
	cfg, err := mysql.ParseDSN(s.DSN)
	if err != nil {
		return nil, fmt.Errorf("%w: el DSN de mysql no se entiende", ErrSpec)
	}
	secretos := []string{s.DSN, cfg.Passwd}
	remoto := false
	destino := cfg.Addr
	if cfg.Net != "unix" {
		host, _, err := net.SplitHostPort(cfg.Addr)
		if err != nil {
			host = cfg.Addr
		}
		remoto = !esLocal(host)
		if remoto && !s.Remoto {
			return nil, fmt.Errorf("%w: %s; solo se conecta a bases de este equipo (loopback o socket) salvo que lo permitas", ErrRemoto, host)
		}
	}
	if cfg.DBName != "" {
		destino += "/" + cfg.DBName
	}
	// Lo que haría escapar de «una sentencia por llamada» o leer archivos del
	// daemon, apagado pase lo que pase en el DSN.
	cfg.MultiStatements = false
	cfg.AllowAllFiles = false
	cfg.ParseTime = true
	cfg.Timeout = PlazoConexion
	return &dialecto{
		driver: DriverMySQL,
		abrir: func(escritura bool) (*sql.DB, error) {
			conn, err := mysql.NewConnector(cfg.Clone())
			if err != nil {
				return nil, err
			}
			db := sql.OpenDB(conn)
			return db, nil
		},
		proteger: func(ctx context.Context, c *sql.Conn, lectura bool) error {
			if !lectura {
				return nil
			}
			_, err := c.ExecContext(ctx, "SET SESSION TRANSACTION READ ONLY")
			return err
		},
		txLectura: true,
		comillas:  func(id string) string { return citar(id, "`") },
		listar: `SELECT table_schema, table_name, CASE table_type WHEN 'VIEW' THEN 'vista' ELSE 'tabla' END
			FROM information_schema.tables WHERE table_schema = DATABASE() ORDER BY table_name`,
		limitar:  func(t string, n int) string { return "SELECT * FROM " + t + " LIMIT " + strconv.Itoa(n) },
		secretos: secretos,
		destino:  destino,
		usuario:  cfg.User,
		remoto:   remoto,
	}, nil
}
