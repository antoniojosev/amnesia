package pty

// anillo es un buffer circular de tamaño fijo que guarda los últimos bytes de
// salida de una terminal para reproducirlos al reengancharse. No es seguro para
// uso concurrente: lo protege el mutex de la terminal.
type anillo struct {
	buf   []byte
	ini   int    // posición del byte más antiguo
	n     int    // bytes válidos
	total uint64 // bytes escritos desde el principio (sirve de cursor)
}

func nuevoAnillo(tam int) *anillo { return &anillo{buf: make([]byte, tam)} }

func (a *anillo) escribir(p []byte) {
	a.total += uint64(len(p))
	tam := len(a.buf)
	if len(p) >= tam {
		copy(a.buf, p[len(p)-tam:])
		a.ini, a.n = 0, tam
		return
	}
	fin := (a.ini + a.n) % tam
	k := copy(a.buf[fin:], p)
	if k < len(p) {
		copy(a.buf, p[k:])
	}
	a.n += len(p)
	if a.n > tam {
		a.ini = (a.ini + a.n - tam) % tam
		a.n = tam
	}
}

// copia devuelve el contenido en orden. Si el anillo ya dio la vuelta, empieza
// tras el primer salto de línea para no arrancar a mitad de una secuencia de escape.
func (a *anillo) copia() []byte {
	out := make([]byte, a.n)
	k := copy(out, a.buf[a.ini:min(a.ini+a.n, len(a.buf))])
	copy(out[k:], a.buf[:a.n-k])
	if a.total > uint64(len(a.buf)) {
		for i, b := range out {
			if b == '\n' {
				return out[i+1:]
			}
		}
	}
	return out
}

// rango devuelve los bytes del flujo entre dos cursores (desplazamientos desde que
// arrancó la terminal, como total). Lo que ya se salió del anillo no está:
// entonces el rango empieza en el byte más antiguo que queda y truncada es true.
// hasta mayor que lo escrito se toma como «hasta ahora».
func (a *anillo) rango(desde, hasta uint64) (b []byte, truncada bool) {
	inicio := a.total - uint64(a.n)
	if desde < inicio {
		desde, truncada = inicio, true
	}
	if hasta > a.total {
		hasta = a.total
	}
	if hasta <= desde {
		return nil, truncada
	}
	tam := len(a.buf)
	out := make([]byte, hasta-desde)
	pos := (a.ini + int(desde-inicio)) % tam
	k := copy(out, a.buf[pos:min(pos+len(out), tam)])
	copy(out[k:], a.buf[:len(out)-k])
	return out, truncada
}
