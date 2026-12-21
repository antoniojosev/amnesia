package inspector

import (
	"encoding/base64"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"
)

// mascara reemplaza el valor de lo sensible en lo que la API devuelve.
const mascara = "••••••"

// pistasSensibles son trozos de nombre (de cabecera o de parámetro de consulta)
// que delatan un secreto.
var pistasSensibles = []string{
	"authorization", "cookie", "token", "secret", "password", "passwd", "apikey", "api-key", "api_key",
	"signature", "credential", "session", "csrf", "xsrf", "auth",
}

func sensible(nombre string) bool {
	n := strings.ToLower(nombre)
	for _, p := range pistasSensibles {
		if strings.Contains(n, p) {
			return true
		}
	}
	return false
}

// enmascararCabeceras devuelve una copia de h con los valores sensibles
// tapados. De Authorization se conserva el esquema («Bearer ••••••»).
func enmascararCabeceras(h http.Header) http.Header {
	out := make(http.Header, len(h))
	for k, vs := range h {
		if !sensible(k) {
			out[k] = append([]string(nil), vs...)
			continue
		}
		tapados := make([]string, len(vs))
		for i, v := range vs {
			tapados[i] = mascara
			if strings.EqualFold(k, "Authorization") || strings.EqualFold(k, "Proxy-Authorization") {
				if esq, _, ok := strings.Cut(strings.TrimSpace(v), " "); ok && esq != "" {
					tapados[i] = esq + " " + mascara
				}
			}
		}
		out[k] = tapados
	}
	return out
}

// enmascararRuta tapa los valores sensibles de la consulta de una ruta
// («?token=abc» → «?token=••••••»). Lo que no se puede interpretar se deja tal cual.
func enmascararRuta(ruta string) string {
	ruta2, q, ok := strings.Cut(ruta, "?")
	if !ok || q == "" {
		return ruta
	}
	partes := strings.Split(q, "&")
	cambio := false
	for i, p := range partes {
		k, _, tieneValor := strings.Cut(p, "=")
		if !tieneValor {
			continue
		}
		nombre, err := url.QueryUnescape(k)
		if err != nil {
			nombre = k
		}
		if sensible(nombre) {
			partes[i] = k + "=" + url.QueryEscape(mascara)
			cambio = true
		}
	}
	if !cambio {
		return ruta
	}
	return ruta2 + "?" + strings.Join(partes, "&")
}

// separarRuta parte la ruta de una petición: lo que va al disco (los valores
// sensibles de la consulta tapados) y, solo si había alguno, la ruta real, que se
// queda en memoria como los secretos de las cabeceras.
func separarRuta(ruta string) (publica, real string) {
	publica = enmascararRuta(ruta)
	if publica == ruta {
		return ruta, ""
	}
	return publica, ruta
}

// quitarEnmascarados quita de la consulta de una ruta guardada los parámetros
// cuyo valor es la máscara (el real ya no se recuerda) y devuelve sus nombres.
// Enviar «token=••••••» a la app sería peor que no enviar nada.
func quitarEnmascarados(ruta string) (limpia string, nombres []string) {
	base, q, ok := strings.Cut(ruta, "?")
	if !ok || q == "" {
		return ruta, nil
	}
	tapado := url.QueryEscape(mascara)
	var quedan []string
	for _, p := range strings.Split(q, "&") {
		k, v, tieneValor := strings.Cut(p, "=")
		if tieneValor && v == tapado {
			nombre, err := url.QueryUnescape(k)
			if err != nil {
				nombre = k
			}
			if sensible(nombre) {
				nombres = append(nombres, nombre)
				continue
			}
		}
		quedan = append(quedan, p)
	}
	if len(nombres) == 0 {
		return ruta, nil
	}
	if len(quedan) == 0 {
		return base, nombres
	}
	return base + "?" + strings.Join(quedan, "&"), nombres
}

// Cuerpo es un cuerpo guardado, listo para la API: texto si es UTF-8 y, si no,
// base64. Tam es el tamaño real; Truncado dice que lo guardado es solo el comienzo.
type Cuerpo struct {
	Tam      int64  `json:"tam"`
	Truncado bool   `json:"truncado,omitempty"`
	Texto    string `json:"texto,omitempty"`
	Base64   string `json:"base64,omitempty"`
}

func cuerpoDe(b []byte, tam int64, truncado bool) Cuerpo {
	c := Cuerpo{Tam: tam, Truncado: truncado}
	if len(b) == 0 {
		return c
	}
	// Un cuerpo cortado a mitad de un carácter sigue siendo texto: se quita la cola rota.
	t := b
	if truncado {
		for n := 0; n < utf8.UTFMax && len(t) > 0 && !utf8.Valid(t); n++ {
			t = t[:len(t)-1]
		}
	}
	if utf8.Valid(t) && !strings.ContainsRune(string(t), 0) {
		c.Texto = string(t)
		return c
	}
	c.Base64 = base64.StdEncoding.EncodeToString(b)
	return c
}
