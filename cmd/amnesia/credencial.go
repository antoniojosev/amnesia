package main

import (
	"net/http"
	"net/url"
	"os"
	"strings"

	"github.com/antoniojosev/amnesia/internal/acceso"
)

// homeCLI es el --home de esta ejecución (lo fija main al definir la bandera).
var homeCLI *string

// tokenPara da el token con que la CLI habla con el daemon de base. Dentro de una
// terminal de amnesia, AMNESIA_TOKEN es el del daemon de AMNESIA_URL; para
// cualquier otra dirección (o fuera de una terminal) se lee el archivo del token
// de --home, que solo puede leer quien corre ese daemon.
func tokenPara(base string) string {
	if t := os.Getenv(acceso.EnvToken); t != "" && mismoDaemon(base, os.Getenv("AMNESIA_URL")) {
		return t
	}
	home := ""
	if homeCLI != nil {
		home = *homeCLI
	}
	if home == "" {
		return os.Getenv(acceso.EnvToken)
	}
	t, err := acceso.Leer(acceso.RutaToken(home))
	if err != nil {
		// Sin archivo (otro usuario, daemon nunca arrancado): lo que haya en el
		// entorno, si hay; si no, la petición irá sin credencial y el daemon dirá 401.
		return os.Getenv(acceso.EnvToken)
	}
	return t
}

// mismoDaemon compara el host:puerto de dos URLs (la ruta /h/<host> no cuenta:
// va al mismo daemon, que la reenvía).
func mismoDaemon(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	ua, err1 := url.Parse(a)
	ub, err2 := url.Parse(b)
	if err1 != nil || err2 != nil {
		return false
	}
	return strings.EqualFold(normalizarDir(ua.Host), normalizarDir(ub.Host))
}

func normalizarDir(h string) string {
	return strings.Replace(strings.ToLower(h), "localhost:", "127.0.0.1:", 1)
}

// autorizar pone el token del daemon de req en la petición.
func autorizar(req *http.Request) {
	if t := tokenPara(req.URL.Scheme + "://" + req.URL.Host); t != "" {
		req.Header.Set("Authorization", "Bearer "+t)
	}
}

// cabecerasDaemon son las cabeceras de un WebSocket al daemon de base.
func cabecerasDaemon(base string) http.Header {
	h := http.Header{}
	if t := tokenPara(base); t != "" {
		h.Set("Authorization", "Bearer "+t)
	}
	return h
}
