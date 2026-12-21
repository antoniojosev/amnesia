package lan

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// Un WebSocket de la app pasa por la red local con el token (o la sesión) y sin
// ellos no se establece; al apagar la exposición la conexión se corta.
func TestWebSocketPorLaRedLocal(t *testing.T) {
	appWS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
		if err != nil {
			return
		}
		defer c.CloseNow()
		for {
			tipo, b, err := c.Read(r.Context())
			if err != nil {
				return
			}
			if c.Write(r.Context(), tipo, b) != nil {
				return
			}
		}
	}))
	defer appWS.Close()
	n := appWS.Listener.Addr().(*net.TCPAddr).Port

	g := gestorPrueba(t)
	st, _ := g.Exponer("k", n)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// Sin token, el handshake es 401.
	if _, res, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(st.Direccion, "http")+"/ws", nil); err == nil || res == nil || res.StatusCode != 401 {
		t.Fatalf("sin token: %v %v", err, res)
	}
	// Con el token por cabecera, funciona de ida y vuelta.
	cab := http.Header{CabeceraToken: {strings.SplitN(st.URL, "=", 2)[1]}}
	c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(st.Direccion, "http")+"/ws", &websocket.DialOptions{HTTPHeader: cab})
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	if err := c.Write(ctx, websocket.MessageText, []byte("hola")); err != nil {
		t.Fatal(err)
	}
	if _, b, err := c.Read(ctx); err != nil || string(b) != "hola" {
		t.Fatalf("eco: %q %v", b, err)
	}
	// Apagar corta la conexión abierta, y la corta de verdad: la lectura tiene su
	// propio plazo corto, de modo que un error por plazo vencido (la conexión sigue
	// viva y nadie la cortó) no pasa por un corte.
	g.Apagar("k")
	if err := esperarCorte(c, time.Second); err != nil {
		t.Errorf("al apagar la exposición: %v", err)
	}
}

// esperarCorte lee de c hasta que la conexión se corta. Falla si lo que llega es
// el plazo vencido (la conexión seguía viva) y no un cierre.
func esperarCorte(c *websocket.Conn, plazo time.Duration) error {
	ctx, cancel := context.WithTimeout(context.Background(), plazo)
	defer cancel()
	ini := time.Now()
	_, _, err := c.Read(ctx)
	switch {
	case err == nil:
		return errors.New("llegó un mensaje en vez de cortarse")
	case errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil:
		return fmt.Errorf("la conexión seguía viva tras %v: %v", time.Since(ini).Round(time.Millisecond), err)
	}
	return nil
}
