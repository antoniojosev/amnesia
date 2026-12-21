package descubrir

import (
	"strconv"
	"strings"
)

// parsearLsof lee la salida de `lsof -nP -iTCP -sTCP:LISTEN -F pn`: una línea
// «p<pid>» abre el proceso y cada «n<dirección:puerto>» es uno de sus sockets.
// Está fuera de escuchas_darwin.go para poder probarla en cualquier sistema.
func parsearLsof(s string) []escucha {
	var out []escucha
	pid := 0
	for _, l := range strings.Split(s, "\n") {
		l = strings.TrimSpace(l)
		if len(l) < 1 {
			continue
		}
		switch l[0] {
		case 'p':
			pid, _ = strconv.Atoi(l[1:])
		case 'n':
			if pid == 0 {
				continue
			}
			nombre := l[1:]
			if i := strings.Index(nombre, " ("); i >= 0 { // «(LISTEN)» si viniera
				nombre = nombre[:i]
			}
			i := strings.LastIndexByte(nombre, ':')
			if i < 0 {
				continue
			}
			puerto, err := strconv.Atoi(nombre[i+1:])
			if err != nil || puerto <= 0 {
				continue
			}
			host := strings.Trim(nombre[:i], "[]")
			if host == "*" {
				host = ""
			}
			out = append(out, escucha{puerto: puerto, local: host, pid: pid})
		}
	}
	return out
}
