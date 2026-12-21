package daemon

import (
	"net"
	"net/http"
	"net/url"
	"strings"
)

// proteger cierra el daemon a las páginas web ajenas que corren en el mismo
// navegador que la interfaz:
//
//   - Host: sólo se atienden nombres locales (localhost, *.localhost), IPs
//     literales y los nombres de hosts_permitidos. Así un dominio ajeno que
//     resuelva a 127.0.0.1 (DNS rebinding) no puede leer la API.
//   - Origin: lo que no es GET/HEAD/OPTIONS y viene de un navegador debe venir
//     del mismo origen (Origin == Host), de amnesia.localhost (o un subdominio)
//     o de hosts_permitidos. Ni otra app local (localhost:5173 de un repo
//     clonado, foo.localhost) ni un sitio en una IP pública cuentan: un fetch
//     "no-cors" de otra página no puede descartar cambios, hacer push ni abrir
//     terminales. Sin Origin (CLI, hooks, MCP, peers) pasa: no es un navegador.
//
// Los WebSockets además validan el Origin en su handshake.
//
// El proxy hacia entornos (Enrutador) va por dentro de esta comprobación: su
// Host ya está validado, pero lo que atiende queda exento de la regla de Origin
// porque sirve páginas ajenas con su propio Origin. La exención es solo para lo
// que el Enrutador dice atender; la API y la interfaz del daemon no se alcanzan
// por ahí. Por prefijo (/e/<slug>/) la app comparte origen con el daemon, así
// que el Enrutador la aísla con «Content-Security-Policy: sandbox» (origen
// opaco, «Origin: null», que origenValido y los WebSockets rechazan): sin eso la
// exención le daría a la app la confianza de la interfaz. Los nombres de
// hosts_permitidos siguen siendo del daemon aunque acaben en .localhost.
func proteger(h http.Handler, extra []string) http.Handler {
	return protegerCon(h, extra, nil)
}

// Enrutador es el proxy hacia las apps de los entornos (ver entorno/puertos).
type Enrutador interface {
	http.Handler
	// Atiende dice si la petición es suya (por host o por prefijo). Lo que
	// atiende, lo responde él, exista o no el entorno.
	Atiende(r *http.Request) bool
}

func protegerCon(h http.Handler, extra []string, enr Enrutador) http.Handler {
	enExtra := func(host string) bool {
		for _, e := range extra {
			if strings.EqualFold(host, e) {
				return true
			}
		}
		return false
	}
	hostValido := func(host string) bool {
		host = strings.ToLower(strings.TrimSuffix(host, "."))
		return host == "localhost" || strings.HasSuffix(host, ".localhost") || net.ParseIP(strings.Trim(host, "[]")) != nil || enExtra(host)
	}
	origenPropio := func(host string) bool {
		host = strings.ToLower(strings.TrimSuffix(host, "."))
		return host == "amnesia.localhost" || strings.HasSuffix(host, ".amnesia.localhost") || enExtra(host)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !hostValido(soloHost(r.Host)) {
			http.Error(w, `{"error":"host no permitido"}`, http.StatusMisdirectedRequest)
			return
		}
		if enr != nil && enr.Atiende(r) {
			enr.ServeHTTP(w, r)
			return
		}
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
		default:
			if !origenValido(r, origenPropio) {
				http.Error(w, `{"error":"origen no permitido"}`, http.StatusForbidden)
				return
			}
		}
		h.ServeHTTP(w, r)
	})
}

func origenValido(r *http.Request, permitido func(string) bool) bool {
	o := r.Header.Get("Origin")
	if o == "" {
		// Un navegador siempre manda Origin en un POST entre sitios; si sólo
		// dejó Sec-Fetch-Site, que no sea de otro sitio.
		s := r.Header.Get("Sec-Fetch-Site")
		return s == "" || s == "same-origin" || s == "none"
	}
	u, err := url.Parse(o)
	if err != nil || u.Host == "" { // "null" (sandbox, file://) incluido
		return false
	}
	return strings.EqualFold(u.Host, r.Host) || permitido(u.Hostname())
}

func soloHost(hostport string) string {
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		return h
	}
	return hostport
}
