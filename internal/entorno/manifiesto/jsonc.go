package manifiesto

import "bytes"

// quitarJSONC convierte JSON con comentarios (// y /* */) y comas finales, que
// es lo que admite devcontainer.json, en JSON estándar. Respeta las cadenas:
// un «//» dentro de una URL no es un comentario. Quita también el BOM.
func quitarJSONC(b []byte) []byte {
	b = bytes.TrimPrefix(b, []byte("\xef\xbb\xbf"))
	sin := make([]byte, 0, len(b))
	enCadena := false
	for i := 0; i < len(b); i++ {
		c := b[i]
		if enCadena {
			sin = append(sin, c)
			switch c {
			case '\\':
				if i+1 < len(b) {
					i++
					sin = append(sin, b[i])
				}
			case '"':
				enCadena = false
			}
			continue
		}
		switch {
		case c == '"':
			enCadena = true
			sin = append(sin, c)
		case c == '/' && i+1 < len(b) && b[i+1] == '/':
			for i < len(b) && b[i] != '\n' {
				i++
			}
			if i < len(b) {
				sin = append(sin, '\n')
			}
		case c == '/' && i+1 < len(b) && b[i+1] == '*':
			i += 2
			for i+1 < len(b) && !(b[i] == '*' && b[i+1] == '/') {
				i++
			}
			i++ // el «/» final
			sin = append(sin, ' ')
		default:
			sin = append(sin, c)
		}
	}
	return quitarComasFinales(sin)
}

// quitarComasFinales borra las comas que preceden a un «}» o «]».
func quitarComasFinales(b []byte) []byte {
	out := make([]byte, 0, len(b))
	enCadena := false
	for i := 0; i < len(b); i++ {
		c := b[i]
		if enCadena {
			out = append(out, c)
			switch c {
			case '\\':
				if i+1 < len(b) {
					i++
					out = append(out, b[i])
				}
			case '"':
				enCadena = false
			}
			continue
		}
		switch c {
		case '"':
			enCadena = true
			out = append(out, c)
		case ',':
			j := i + 1
			for j < len(b) && (b[j] == ' ' || b[j] == '\t' || b[j] == '\n' || b[j] == '\r') {
				j++
			}
			if j < len(b) && (b[j] == '}' || b[j] == ']') {
				continue // coma final
			}
			out = append(out, c)
		default:
			out = append(out, c)
		}
	}
	return out
}
