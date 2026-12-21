package descubrir

import (
	"context"
	"fmt"
	"html"
	"io"
	"mime"
	"net"
	"net/http"
	"regexp"
	"strings"
	"time"
)

var reTitulo = regexp.MustCompile(`(?is)<title[^>]*>(.*?)</title>`)

// sondear hace GET / al puerto y acepta solo respuestas HTML; devuelve el
// <title> si lo hay. Solo habla con la dirección en la que el proceso escucha
// (loopback salvo que el proceso esté atado a otra IP de esta máquina).
func sondear(ctx context.Context, e escucha, espera time.Duration) (string, bool) {
	ctx, cancel := context.WithTimeout(ctx, espera)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("http://%s/", net.JoinHostPort(hostSondeo(e.local), fmt.Sprint(e.puerto))), nil)
	if err != nil {
		return "", false
	}
	req.Header.Set("Accept", "text/html")
	cli := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return nil
	}}
	res, err := cli.Do(req)
	if err != nil {
		return "", false
	}
	defer res.Body.Close()
	tipo, _, _ := mime.ParseMediaType(res.Header.Get("Content-Type"))
	if tipo != "text/html" {
		return "", false
	}
	b, _ := io.ReadAll(io.LimitReader(res.Body, 64<<10))
	if m := reTitulo.FindSubmatch(b); m != nil {
		return strings.Join(strings.Fields(html.UnescapeString(string(m[1]))), " "), true
	}
	return "", true
}

// hostSondeo elige a qué dirección conectar según dónde escucha el socket.
func hostSondeo(local string) string {
	ip := net.ParseIP(local)
	switch {
	case ip == nil || ip.IsUnspecified():
		return "127.0.0.1"
	default:
		return ip.String()
	}
}
