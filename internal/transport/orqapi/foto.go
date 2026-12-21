package orqapi

import (
	"context"
	"encoding/json"
	"github.com/antoniojosev/amnesia/internal/acceso"
	"net/http"
	"time"

	"github.com/coder/websocket"

	"github.com/antoniojosev/amnesia/internal/orquestador"
	"github.com/antoniojosev/amnesia/internal/transport/termws"
)

// Foto es todo lo que la interfaz necesita para el riel, la barra lateral, el
// tablero y la Mesa: cada host con sus workspaces, tableros, tarjetas y sesiones.
type Foto struct {
	Generada time.Time          `json:"generada"`
	Hosts    []orquestador.Host `json:"hosts"`
	Resumen  []HostResumen      `json:"resumen"`
}

func armarFoto(o *orquestador.Orquestador, ahora time.Time) Foto {
	hs := o.Hosts()
	f := Foto{Generada: ahora.UTC(), Hosts: hs}
	for _, h := range hs {
		f.Resumen = append(f.Resumen, resumen(h, ahora))
	}
	return f
}

// RegistrarFoto monta GET /api/foto y /api/foto/ws (foto completa al conectar y
// en cada cambio, como mucho cada 150 ms; y cada 30 s para el "visto hace").
func RegistrarFoto(mux *http.ServeMux, o *orquestador.Orquestador, reloj func() time.Time) {
	if reloj == nil {
		reloj = time.Now
	}
	mux.HandleFunc("GET /api/foto", func(w http.ResponseWriter, r *http.Request) {
		f := armarFoto(o, reloj())
		if q, ok := acceso.DeContexto(r.Context()); ok && q.EsAgenteGeneral() {
			f.Hosts = SinOcultos(f.Hosts)
		}
		responder(w, http.StatusOK, f)
	})
	mux.HandleFunc("GET /api/foto/ws", func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{OriginPatterns: termws.OrigenesPermitidos, CompressionMode: websocket.CompressionDisabled})
		if err != nil {
			return
		}
		conn.SetReadLimit(1 << 10)
		ctx := conn.CloseRead(r.Context())
		cambios, cancelar := o.Suscribir()
		defer cancelar()
		enviar := func() error {
			b, _ := json.Marshal(armarFoto(o, reloj()))
			wctx, c := context.WithTimeout(ctx, 5*time.Second)
			defer c()
			return conn.Write(wctx, websocket.MessageText, b)
		}
		if enviar() != nil {
			return
		}
		t := time.NewTicker(30 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				conn.Close(websocket.StatusNormalClosure, "")
				return
			case <-cambios:
				time.Sleep(150 * time.Millisecond)
			case <-t.C:
			}
			if enviar() != nil {
				return
			}
		}
	})
}
