package pm

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
)

// prefijoDueno abre el dueño de todo lo que amnesia le da a pm.
const prefijoDueno = "amnesia."

// maxDueno es el largo máximo de un dueño en pm.
const maxDueno = 64

// DueñoPM traduce un dueño de amnesia (amnesia/<workspace>/<tarjeta>) al dueño
// que pm acepta. pm solo admite letras, dígitos, '.', '_' y '-', empezando por
// letra o dígito y hasta 64 caracteres: no admite la barra, así que cada barra
// se escribe «.» y, dentro de un segmento, cualquier carácter que pm no
// admita (incluido el punto) se escribe «_». Así amnesia/nimbo/NUB-144 se ve en
// `pm ls` como amnesia.nimbo.NUB-144 y el separador es inequívoco.
//
// Un dueño que no cabe en 64 caracteres se acorta y lleva al final una huella
// de sí mismo, para que dos dueños largos no choquen; ya no se puede leer de
// vuelta con TarjetaDe, pero sigue siendo reconocible por igualdad.
func DueñoPM(dueño string) string {
	partes := strings.Split(dueño, "/")
	for i, p := range partes {
		partes[i] = segmentoPM(p)
	}
	s := strings.Join(partes, ".")
	if s == "" || !alfanum(s[0]) {
		s = "x" + s
	}
	if len(s) > maxDueno {
		h := sha256.Sum256([]byte(dueño))
		s = s[:maxDueno-9] + "-" + hex.EncodeToString(h[:4])
	}
	return s
}

// segmentoPM reescribe un segmento con los caracteres que pm admite.
func segmentoPM(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if alfanum(c) || c == '-' || c == '_' {
			b.WriteByte(c)
		} else {
			b.WriteByte('_')
		}
	}
	return b.String()
}

func alfanum(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
}

// TarjetaDe devuelve el workspace y la tarjeta de un dueño de pm con la forma
// que produce DueñoPM para amnesia/<workspace>/<tarjeta>. ok=false si el dueño
// no es de amnesia, o es uno acortado.
func TarjetaDe(ownerPM string) (workspace, tarjeta string, ok bool) {
	resto, ok := cortarPrefijo(ownerPM)
	if !ok {
		return "", "", false
	}
	ws, tj, ok := strings.Cut(resto, ".")
	if !ok || ws == "" || tj == "" || strings.Contains(tj, ".") {
		return "", "", false
	}
	return ws, tj, true
}

// esDeAmnesia dice si el dueño de pm lo puso amnesia.
func esDeAmnesia(ownerPM string) bool {
	_, ok := cortarPrefijo(ownerPM)
	return ok
}

func cortarPrefijo(ownerPM string) (string, bool) {
	if len(ownerPM) <= len(prefijoDueno) || !strings.EqualFold(ownerPM[:len(prefijoDueno)], prefijoDueno) {
		return "", false
	}
	return ownerPM[len(prefijoDueno):], true
}
