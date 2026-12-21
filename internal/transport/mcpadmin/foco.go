package mcpadmin

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Foco es lo que la persona está viendo en la interfaz. La UI lo publica en cada
// cambio de vista; el asistente lo lee para saber a qué se refiere "esto".
type Foco struct {
	Vista       string    `json:"vista"` // mesa | board | card | tray | pm
	Host        string    `json:"host,omitempty"`
	Tablero     string    `json:"tablero,omitempty"`
	Tarjeta     string    `json:"tarjeta,omitempty"`
	Superficie  string    `json:"superficie,omitempty"` // pestaña de la tarjeta: terminal, files, git…
	Workspace   string    `json:"workspace,omitempty"`  // nombre del workspace activo
	Repo        string    `json:"repo,omitempty"`       // filtro de repo del tablero
	Actualizado time.Time `json:"actualizado"`
}

// Navegacion es una orden del asistente a la interfaz: abrir una vista.
type Navegacion struct {
	Vista   string `json:"vista"` // mesa | board | card
	Host    string `json:"host,omitempty"`
	Tablero string `json:"tablero,omitempty"`
	Tarjeta string `json:"tarjeta,omitempty"`
}

// EstadoUI guarda el foco (en memoria: solo vale mientras la UI está abierta) y
// reparte las órdenes de navegación a las pestañas conectadas.
type EstadoUI struct {
	mu   sync.Mutex
	foco Foco
	subs map[chan Navegacion]struct{}
}

// NuevoEstadoUI crea el estado vacío.
func NuevoEstadoUI() *EstadoUI { return &EstadoUI{subs: map[chan Navegacion]struct{}{}} }

// Foco devuelve el último foco publicado (Actualizado cero = nunca).
func (e *EstadoUI) Foco() Foco {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.foco
}

// FijarFoco guarda el foco con la hora actual.
func (e *EstadoUI) FijarFoco(f Foco) {
	f.Actualizado = time.Now()
	e.mu.Lock()
	e.foco = f
	e.mu.Unlock()
}

// Conectadas dice cuántas pestañas de la UI escuchan órdenes.
func (e *EstadoUI) Conectadas() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.subs)
}

// Navegar manda la orden a todas las pestañas; devuelve a cuántas llegó.
func (e *EstadoUI) Navegar(n Navegacion) int {
	e.mu.Lock()
	defer e.mu.Unlock()
	enviadas := 0
	for c := range e.subs {
		select {
		case c <- n:
			enviadas++
		default: // pestaña atascada: se pierde la orden, no se bloquea al asistente
		}
	}
	return enviadas
}

func (e *EstadoUI) suscribir() (chan Navegacion, func()) {
	c := make(chan Navegacion, 4)
	e.mu.Lock()
	e.subs[c] = struct{}{}
	e.mu.Unlock()
	return c, func() {
		e.mu.Lock()
		delete(e.subs, c)
		e.mu.Unlock()
	}
}

// RegistrarUI monta:
//   - GET/PUT /api/ui/foco  (la UI publica qué está viendo)
//   - GET /api/ui/eventos   (SSE: órdenes de navegación del asistente)
func RegistrarUI(mux *http.ServeMux, e *EstadoUI) {
	mux.HandleFunc("GET /api/ui/foco", func(w http.ResponseWriter, r *http.Request) {
		responder(w, http.StatusOK, e.Foco())
	})
	mux.HandleFunc("PUT /api/ui/foco", func(w http.ResponseWriter, r *http.Request) {
		var f Foco
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&f); err != nil {
			responder(w, http.StatusBadRequest, map[string]string{"error": "cuerpo inválido"})
			return
		}
		e.FijarFoco(f)
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /api/ui/eventos", func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.Header.Get("Accept"), "text/event-stream") {
			responder(w, http.StatusNotAcceptable, map[string]string{"error": "solo text/event-stream"})
			return
		}
		rc := http.NewResponseController(w)
		_ = rc.SetReadDeadline(time.Time{}) // el servidor pone ReadTimeout: el stream es largo
		_ = rc.SetWriteDeadline(time.Time{})
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.WriteHeader(http.StatusOK)
		_ = rc.Flush()
		c, cancelar := e.suscribir()
		defer cancelar()
		latido := time.NewTicker(25 * time.Second)
		defer latido.Stop()
		for {
			select {
			case <-r.Context().Done():
				return
			case n := <-c:
				b, _ := json.Marshal(n)
				if _, err := w.Write([]byte("event: navegar\ndata: " + string(b) + "\n\n")); err != nil {
					return
				}
			case <-latido.C:
				if _, err := w.Write([]byte(": latido\n\n")); err != nil {
					return
				}
			}
			if rc.Flush() != nil {
				return
			}
		}
	})
}

func responder(w http.ResponseWriter, codigo int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(codigo)
	_ = json.NewEncoder(w).Encode(v)
}
