// Package termws expone las terminales del daemon por WebSocket.
//
// Protocolo de /api/terminales/{id}/ws:
//   - servidor → cliente, binario: bytes de salida del PTY (frames ≤ 64 KiB).
//   - servidor → cliente, texto JSON: {"tipo":"fin","codigo":n} cuando el proceso
//     termina, o {"tipo":"lento"} antes de cortar a un cliente que no drena; en ambos
//     casos el servidor cierra después. Tras "lento" el cliente se reengancha y
//     recibe el anillo.
//   - servidor → cliente, texto JSON: {"tipo":"estado","estado":{…}} con lo que el
//     sensor sabe de la terminal (agente, comando en primer plano, título; ver
//     sensor.EstadoTerminal): una vez al conectar y después en cada cambio. Un cliente
//     que no lo conoce lo ignora.
//   - cliente → servidor, binario: entrada para el proceso.
//   - cliente → servidor, texto JSON: {"tipo":"tam","cols":c,"rows":r}.
//
// GET /api/terminales[?tarjeta=<id>] lista las terminales (ordenadas por id).
package termws

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"time"

	"github.com/coder/websocket"

	"github.com/antoniojosev/amnesia/internal/pty"
	"github.com/antoniojosev/amnesia/internal/sensor"
)

const maxFrame = 64 << 10

// OrigenesPermitidos para el handshake: solo la propia app en loopback.
var OrigenesPermitidos = []string{"127.0.0.1:*", "localhost:*", "amnesia.localhost", "amnesia.localhost:*"}

// Registrar añade las rutas de terminales al mux.
func Registrar(mux *http.ServeMux, g *pty.Gestor) {
	mux.HandleFunc("GET /api/terminales", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(filtrar(g.Listar(), r.URL.Query().Get("tarjeta")))
	})
	mux.HandleFunc("GET /api/terminales/{id}/ws", func(w http.ResponseWriter, r *http.Request) {
		t, err := g.Obtener(r.PathValue("id"))
		if err != nil {
			http.Error(w, `{"error":"la terminal no existe"}`, http.StatusNotFound)
			return
		}
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
			OriginPatterns:  OrigenesPermitidos,
			CompressionMode: websocket.CompressionDisabled,
		})
		if err != nil {
			return
		}
		conn.SetReadLimit(1 << 20)
		servir(r.Context(), conn, t)
	})
}

// filtrar deja las terminales de una tarjeta (vacío = todas); siempre devuelve lista, no null.
func filtrar(infos []pty.Info, tarjeta string) []pty.Info {
	out := make([]pty.Info, 0, len(infos))
	for _, i := range infos {
		if tarjeta == "" || i.Tarjeta == tarjeta {
			out = append(out, i)
		}
	}
	sort.Slice(out, func(a, b int) bool { return out[a].ID < out[b].ID })
	return out
}

type control struct {
	Tipo   string `json:"tipo"`
	Cols   uint16 `json:"cols,omitempty"`
	Rows   uint16 `json:"rows,omitempty"`
	Codigo int    `json:"codigo,omitempty"`
	// Estado acompaña a tipo "estado".
	Estado *sensor.EstadoTerminal `json:"estado,omitempty"`
}

func servir(ctx context.Context, conn *websocket.Conn, t *pty.Terminal) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	c := t.Enganchar()
	defer c.Soltar()
	estados, soltarEstado := t.SuscribirEstado()
	defer soltarEstado()
	if !enviarEstado(ctx, conn, t.Estado()) {
		return
	}

	// Entrada: del navegador al PTY.
	go func() {
		defer cancel()
		for {
			tipo, datos, err := conn.Read(ctx)
			if err != nil {
				return
			}
			switch tipo {
			case websocket.MessageBinary:
				if err := c.Escribir(datos); err != nil {
					return
				}
			case websocket.MessageText:
				var m control
				if json.Unmarshal(datos, &m) == nil && m.Tipo == "tam" {
					_ = c.Redimensionar(m.Cols, m.Rows)
				}
			}
		}
	}()

	// Salida: del PTY al navegador. Agrupa frames pendientes hasta 64 KiB.
	for {
		select {
		case <-ctx.Done():
			conn.Close(websocket.StatusNormalClosure, "")
			return
		case e := <-estados:
			if !enviarEstado(ctx, conn, e) {
				return
			}
		case b, ok := <-c.Salida:
			if !ok {
				cerrarCon(ctx, conn, c.Err(), t)
				return
			}
			b = agrupar(b, c.Salida)
			for len(b) > 0 {
				n := min(len(b), maxFrame)
				wctx, wcancel := context.WithTimeout(ctx, 10*time.Second)
				err := conn.Write(wctx, websocket.MessageBinary, b[:n])
				wcancel()
				if err != nil {
					return
				}
				b = b[n:]
			}
		}
	}
}

// enviarEstado manda el estado del sensor como mensaje de texto; false si no se pudo escribir.
func enviarEstado(ctx context.Context, conn *websocket.Conn, e sensor.EstadoTerminal) bool {
	b, err := json.Marshal(control{Tipo: "estado", Estado: &e})
	if err != nil {
		return true
	}
	wctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return conn.Write(wctx, websocket.MessageText, b) == nil
}

// agrupar junta lo que ya esté en cola sin esperar, hasta maxFrame.
func agrupar(b []byte, ch <-chan []byte) []byte {
	for len(b) < maxFrame {
		select {
		case m, ok := <-ch:
			if !ok {
				return b
			}
			b = append(b, m...)
		default:
			return b
		}
	}
	return b
}

func cerrarCon(ctx context.Context, conn *websocket.Conn, motivo error, t *pty.Terminal) {
	var m control
	switch {
	case errors.Is(motivo, pty.ErrClienteLento):
		m = control{Tipo: "lento"}
	case errors.Is(motivo, pty.ErrTerminada):
		m = control{Tipo: "fin", Codigo: t.Info().Codigo}
	default:
		conn.Close(websocket.StatusNormalClosure, "")
		return
	}
	b, _ := json.Marshal(m)
	wctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	_ = conn.Write(wctx, websocket.MessageText, b)
	conn.Close(websocket.StatusNormalClosure, m.Tipo)
}
