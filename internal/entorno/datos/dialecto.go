package datos

import (
	"context"
	"database/sql"
	"net"
	"strings"
)

// dialecto es lo que cambia de una base a otra. Todo lo que protege la lectura
// vive aquí, y se reafirma antes de cada sentencia (ver Conexion.consultar, en conexion.go).
type dialecto struct {
	driver string
	// abrir abre un pool: de solo lectura (con la protección de la base puesta ya
	// al conectar) o de escritura.
	abrir func(escritura bool) (*sql.DB, error)
	// proteger reafirma, sobre la conexión dedicada de una sentencia, lo que la
	// protege: nada de lo que una sentencia anterior hiciera con la sesión
	// (SET, PRAGMA…) sobrevive a la siguiente.
	proteger func(ctx context.Context, c *sql.Conn, lectura bool) error
	// txLectura: la sentencia de lectura corre en una transacción READ ONLY.
	txLectura bool
	// comillas cita un identificador.
	comillas func(string) string
	// listar es la consulta que da las tablas: esquema, nombre, tipo («tabla» o «vista»).
	listar string
	// limitar arma una consulta de muestra de una tabla ya citada.
	limitar func(tabla string, n int) string
	// secretos son los textos que nunca deben salir en un mensaje (la contraseña y el DSN).
	secretos []string
	// destino y usuario son lo que se muestra de la conexión.
	destino, usuario string
	// remoto: el destino no es de este equipo.
	remoto bool
}

// esLocal dice si host es de este equipo: vacío (socket), una ruta de socket,
// localhost, *.localhost o una IP de loopback.
func esLocal(host string) bool {
	h := strings.ToLower(strings.Trim(host, "[]"))
	switch {
	case h == "", strings.HasPrefix(h, "/"), h == "localhost", strings.HasSuffix(h, ".localhost"):
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

// citar cita un identificador con la comilla dada, duplicándola dentro.
func citar(s, comilla string) string {
	return comilla + strings.ReplaceAll(s, comilla, comilla+comilla) + comilla
}

// limpiar quita de un mensaje los secretos de la conexión.
func (d *dialecto) limpiar(msg string) string {
	for _, s := range d.secretos {
		if s != "" {
			msg = strings.ReplaceAll(msg, s, "***")
		}
	}
	return msg
}
