// Package permisosapi expone los permisos de los agentes que decide la persona
// desde la interfaz (internal/app/permisos.go) y el hook con que el agente los
// pide. Las rutas van en el mux del daemon, detrás de proteger como todo lo demás:
// quien decide es un navegador con el origen de la propia interfaz.
package permisosapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/coder/websocket"

	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/transport/termws"
)

// maxCuerpoHook acota lo que manda el hook: la entrada de una herramienta puede
// llevar un archivo entero (Write); el detalle que llega a la persona se corta
// aparte.
const maxCuerpoHook = 8 << 20

// PeticionDecision es el cuerpo de POST /api/permisos/{id}/decision.
type PeticionDecision struct {
	// Decision es aprobar, rechazar o siempre; en una pregunta, responder (con
	// Respuestas: texto de la pregunta → respuesta) o terminal.
	Decision   string            `json:"decision"`
	Respuestas map[string]string `json:"respuestas,omitempty"`
}

// RespuestaDecision responde a la decisión. Regla dice si «siempre» dejó una
// regla (no la deja en lo destructivo: vale solo esta vez).
type RespuestaDecision struct {
	OK    bool `json:"ok"`
	Regla bool `json:"regla"`
}

// MensajeEstado es lo que el WebSocket manda a la interfaz: el estado completo al
// conectar y cada vez que cambia algo.
type MensajeEstado struct {
	Tipo string `json:"tipo"` // "estado"
	app.VistaPermisos
}

// Registrar monta:
//   - POST   /hooks/permiso  {sesion|terminal, sesion_agente, cwd, agente, herramienta,
//     entrada|detalle}: lo pide el hook del agente (`amnesia hook permiso`, el plugin
//     de OpenCode). Espera la decisión de la persona hasta permisos.espera_s con la
//     interfaz conectada y responde {decision: "allow"|"deny"|"", mensaje}; vacía =
//     el agente pregunta en su terminal. Sin interfaz conectada responde al instante.
//   - GET    /api/permisos[?workspace=&terminal=]  lo pendiente, las reglas «siempre»
//     vivas y los destructivos de cada workspace.
//   - GET    /api/permisos/ws  (WebSocket): la interfaz abierta. Mientras esté
//     conectada el hook espera; manda el estado al conectar y en cada cambio.
//   - POST   /api/permisos/{id}/decision  {decision: aprobar|rechazar|siempre}: solo
//     una persona (un agente con X-Amnesia-Autor «agente:…» recibe 403).
//   - DELETE /api/permisos/reglas/{id}  retira un «siempre».
//
// p nil: no monta nada.
func Registrar(mux *http.ServeMux, p *app.Permisos) {
	if p == nil {
		return
	}
	mux.HandleFunc("POST /hooks/permiso", func(w http.ResponseWriter, r *http.Request) {
		var pet app.PeticionPermiso
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxCuerpoHook)).Decode(&pet); err != nil {
			responder(w, http.StatusBadRequest, map[string]string{"error": "cuerpo inválido"})
			return
		}
		// El servidor pone ReadTimeout a la conexión y el hook espera mucho más. Go ya
		// quita el plazo al terminar de leer el cuerpo; esto lo asegura por si no se leyó
		// hasta el final (un cuerpo troceado), porque un plazo vencido cortaría la
		// conexión y con ella el contexto de la petición.
		_ = http.NewResponseController(w).SetReadDeadline(time.Time{})
		responder(w, http.StatusOK, p.Pedir(r.Context(), pet))
	})
	mux.HandleFunc("GET /api/permisos", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		responder(w, http.StatusOK, p.Vista(app.FiltroPermisos{Workspace: q.Get("workspace"), Terminal: q.Get("terminal")}))
	})
	mux.HandleFunc("GET /api/permisos/ws", func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{OriginPatterns: termws.OrigenesPermitidos, CompressionMode: websocket.CompressionDisabled})
		if err != nil {
			return
		}
		servirWS(r.Context(), conn, p)
	})
	mux.HandleFunc("POST /api/permisos/{id}/decision", func(w http.ResponseWriter, r *http.Request) {
		// La decisión es de una persona. No es una barrera contra un proceso que
		// miente en la cabecera (el daemon confía en lo que corre en el mismo
		// equipo), pero un agente que usa la CLI con su
		// identidad no puede aprobarse a sí mismo.
		if strings.HasPrefix(r.Header.Get("X-Amnesia-Autor"), "agente:") {
			responder(w, http.StatusForbidden, map[string]string{"error": "los permisos los decide una persona, no un agente"})
			return
		}
		var d PeticionDecision
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&d); err != nil {
			responder(w, http.StatusBadRequest, map[string]string{"error": "cuerpo inválido"})
			return
		}
		regla, err := p.DecidirCon(r.PathValue("id"), d.Decision, d.Respuestas)
		switch {
		case errors.Is(err, app.ErrDecisionInvalida):
			responder(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		case errors.Is(err, app.ErrPermisoNoExiste):
			responder(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		case err != nil:
			responder(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		default:
			responder(w, http.StatusOK, RespuestaDecision{OK: true, Regla: regla})
		}
	})
	mux.HandleFunc("DELETE /api/permisos/reglas/{id}", func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.Header.Get("X-Amnesia-Autor"), "agente:") {
			responder(w, http.StatusForbidden, map[string]string{"error": "las reglas las gestiona una persona, no un agente"})
			return
		}
		if err := p.QuitarRegla(r.PathValue("id")); err != nil {
			responder(w, http.StatusNotFound, map[string]string{"error": err.Error()})
			return
		}
		responder(w, http.StatusOK, map[string]bool{"ok": true})
	})
}

// latidoWS es cada cuánto se comprueba que la pestaña sigue ahí: una conexión
// muerta que se contara como interfaz haría esperar al hook para nada.
const latidoWS = 20 * time.Second

func servirWS(ctx context.Context, conn *websocket.Conn, p *app.Permisos) {
	soltar := p.ConectarUI()
	defer soltar()
	ctx = conn.CloseRead(ctx)
	cambios, cancelar := p.Suscribir()
	defer cancelar()
	enviar := func() error {
		b, _ := json.Marshal(MensajeEstado{Tipo: "estado", VistaPermisos: p.Vista(app.FiltroPermisos{})})
		wctx, c := context.WithTimeout(ctx, 5*time.Second)
		defer c()
		return conn.Write(wctx, websocket.MessageText, b)
	}
	if enviar() != nil {
		return
	}
	t := time.NewTicker(latidoWS)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			conn.Close(websocket.StatusNormalClosure, "")
			return
		case <-cambios:
			if enviar() != nil {
				return
			}
		case <-t.C:
			pctx, c := context.WithTimeout(ctx, 5*time.Second)
			err := conn.Ping(pctx)
			c()
			if err != nil {
				return
			}
		}
	}
}

func responder(w http.ResponseWriter, codigo int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(codigo)
	_ = json.NewEncoder(w).Encode(v)
}
