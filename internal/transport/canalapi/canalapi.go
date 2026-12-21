// Package canalapi expone los avisos por sesión del canal (internal/canal) y el
// hook con que un agente abierto a mano en una terminal de amnesia los pide.
// Las rutas van en el mux del daemon, detrás de proteger como todo lo demás.
package canalapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/antoniojosev/amnesia/internal/agente"
	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/canal"
	"github.com/antoniojosev/amnesia/internal/domain"
)

// desdePorDefecto es hasta dónde mira atrás la lista de avisos si no se dice.
const desdePorDefecto = 24 * time.Hour

// limiteLista es el tope de avisos que devuelve la lista.
const limiteLista = 200

// PeticionEntregados es el cuerpo de POST /api/sesiones/{id}/avisos/entregados.
type PeticionEntregados struct {
	// IDs son los avisos que se entregaron con su texto.
	IDs []string `json:"ids,omitempty"`
	// Resumidos son los que solo se entregaron en la línea de resumen.
	Resumidos []string `json:"resumidos,omitempty"`
}

// RespuestaPendientes es la de GET …/avisos?pendientes=1: lo que se le entregaría
// ahora a la sesión, sin darlo por entregado.
type RespuestaPendientes struct {
	Avisos    []domain.AvisoCanal `json:"avisos"`
	Resumidos []domain.AvisoCanal `json:"resumidos"`
	Texto     string              `json:"texto"`
}

// Registrar monta (id es el de la sesión del agente o, en un agente abierto a
// mano, el de su terminal):
//   - GET  /api/sesiones/{id}/avisos?pendientes=1[&spec_vista=N]  lo que se le
//     entregaría ahora: {avisos, resumidos, texto}. No lo da por entregado.
//   - GET  /api/sesiones/{id}/avisos[?desde=<RFC3339|duración>&limite=N]  los
//     avisos desde entonces (por defecto 24 h), entregados o no: {avisos}.
//   - POST /api/sesiones/{id}/avisos/entregados  {ids, resumidos}: los da por
//     entregados. Responde {marcados}.
//   - POST /hooks/terminal/avisos  {terminal, cwd, agente}: el hook de un agente
//     abierto a mano; responde como un hook UserPromptSubmit. Con "ver": true
//     no los da por entregados y añade en «amnesia» los ids {ids, resumidos}
//     para que quien los pidió los confirme con …/avisos/entregados.
//   - GET  /api/sesiones/{id}/avisos/altas  (text/event-stream): la entrega
//     inmediata. Solo para sesiones que lanzó este daemon: por cada aviso de
//     prioridad alta (los que ya esperan y los que lleguen) manda un evento
//     «aviso» con {texto}; lo que no se pudo escribir sigue pendiente para el
//     siguiente mensaje. Lo lee el servidor de canal de Claude (mcpcanal).
//
// c nil: no monta nada. av nil: el hook responde siempre vacío.
func Registrar(mux *http.ServeMux, c *canal.Canal, av *app.Avisos) {
	if c == nil {
		return
	}
	mux.HandleFunc("GET /api/sesiones/{id}/avisos", func(w http.ResponseWriter, r *http.Request) {
		id, q := r.PathValue("id"), r.URL.Query()
		if q.Get("pendientes") == "1" || q.Get("pendientes") == "true" {
			vista, _ := strconv.Atoi(q.Get("spec_vista"))
			e, err := c.Pendientes(r.Context(), id, canal.Opciones{Vista: canal.Vista{SpecVista: vista}})
			if err != nil {
				fallo(w, err)
				return
			}
			responder(w, http.StatusOK, RespuestaPendientes{
				Avisos: noNil(e.Completos), Resumidos: noNil(e.Resumidos),
				Texto: e.Texto("pídelo con GET /api/sesiones/" + id + "/avisos"),
			})
			return
		}
		desde, err := ParsearDesde(q.Get("desde"), time.Now(), desdePorDefecto)
		if err != nil {
			responder(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		limite, _ := strconv.Atoi(q.Get("limite"))
		if limite <= 0 || limite > limiteLista {
			limite = limiteLista
		}
		as, err := c.Cambios(r.Context(), id, desde, limite)
		if err != nil {
			fallo(w, err)
			return
		}
		responder(w, http.StatusOK, map[string]any{"avisos": noNil(as)})
	})
	mux.HandleFunc("POST /api/sesiones/{id}/avisos/entregados", func(w http.ResponseWriter, r *http.Request) {
		var p PeticionEntregados
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&p); err != nil {
			responder(w, http.StatusBadRequest, map[string]string{"error": "cuerpo inválido"})
			return
		}
		n, err := c.MarcarEntregados(r.Context(), r.PathValue("id"), p.IDs, p.Resumidos)
		if err != nil {
			fallo(w, err)
			return
		}
		responder(w, http.StatusOK, map[string]int{"marcados": n})
	})
	mux.HandleFunc("GET /api/sesiones/{id}/avisos/altas", func(w http.ResponseWriter, r *http.Request) {
		// Es el único GET que cambia estado (gasta los avisos alta) y proteger no
		// mira el Origin de los GET: una página de otro sitio no lo abre. El
		// servidor de canal no manda Origin ni Sec-Fetch-Site.
		if r.Header.Get("Origin") != "" || !sitioPropio(r.Header.Get("Sec-Fetch-Site")) {
			responder(w, http.StatusForbidden, map[string]string{"error": "el flujo de avisos alta no se abre desde un navegador"})
			return
		}
		if !av.ConoceSesion(r.PathValue("id")) {
			responder(w, http.StatusNotFound, map[string]string{"error": "la entrega inmediata solo existe para sesiones que lanzó este daemon"})
			return
		}
		flujoAltas(w, r, av)
	})
	mux.HandleFunc("POST /hooks/terminal/avisos", func(w http.ResponseWriter, r *http.Request) {
		var p app.PeticionAvisosTerminal
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&p); err != nil {
			responder(w, http.StatusBadRequest, map[string]string{"error": "cuerpo inválido"})
			return
		}
		var salida agente.SalidaHook
		if p.Ver {
			if v := av.VerTerminal(p); v.Texto != "" {
				salida.HookSpecificOutput = &agente.Especifica{HookEventName: "UserPromptSubmit", AdditionalContext: v.Texto}
				salida.Amnesia = &agente.MarcasAvisos{IDs: v.IDs, Resumidos: v.Resumidos}
			}
		} else if texto := av.EntregarTerminal(p); texto != "" {
			salida.HookSpecificOutput = &agente.Especifica{HookEventName: "UserPromptSubmit", AdditionalContext: texto}
		}
		responder(w, http.StatusOK, salida)
	})
}

// sitioPropio dice si Sec-Fetch-Site viene vacío o de una navegación propia.
func sitioPropio(v string) bool {
	return v == "" || v == "none" || v == "same-origin"
}

// latidoAltas es cada cuánto el flujo escribe un comentario para que se note si
// el otro extremo desapareció.
const latidoAltas = 15 * time.Second

// plazoEscritura acota cada escritura del flujo: se hace con el cerrojo de los
// avisos tomado y un lector atascado no debe dejarlo así.
const plazoEscritura = 2 * time.Second

// EventoAviso es el dato de un evento «aviso» del flujo de avisos alta.
type EventoAviso struct {
	Texto string `json:"texto"`
}

func flujoAltas(w http.ResponseWriter, r *http.Request, av *app.Avisos) {
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Time{}) // el servidor pone ReadTimeout: el flujo es largo
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)

	var mu sync.Mutex
	escribir := func(trozo string) error {
		mu.Lock()
		defer mu.Unlock()
		_ = rc.SetWriteDeadline(time.Now().Add(plazoEscritura))
		if _, err := io.WriteString(w, trozo); err != nil {
			return err
		}
		return rc.Flush()
	}
	if escribir(": conectado\n\n") != nil {
		return
	}
	ctx, cancelar := context.WithCancel(r.Context())
	defer cancelar()
	go func() {
		t := time.NewTicker(latidoAltas)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if escribir(": latido\n\n") != nil {
					cancelar() // nadie lee: se suelta la suscripción
					return
				}
			}
		}
	}()
	_ = av.EmpujarAltas(ctx, r.PathValue("id"), func(texto string) error {
		b, _ := json.Marshal(EventoAviso{Texto: texto})
		return escribir("event: aviso\ndata: " + string(b) + "\n\n")
	})
}

// ParsearDesde lee el «desde» de una consulta: un instante RFC 3339 o una
// duración hacia atrás («30m», «2h»). Vacío = por defecto hacia atrás.
func ParsearDesde(s string, ahora time.Time, defecto time.Duration) (time.Time, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return ahora.Add(-defecto), nil
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, nil
	}
	if d, err := time.ParseDuration(s); err == nil && d >= 0 {
		return ahora.Add(-d), nil
	}
	return time.Time{}, errors.New("«desde» debe ser un instante RFC 3339 o una duración como 30m o 2h")
}

func noNil(as []domain.AvisoCanal) []domain.AvisoCanal {
	if as == nil {
		return []domain.AvisoCanal{}
	}
	return as
}

func fallo(w http.ResponseWriter, err error) {
	codigo := http.StatusInternalServerError
	if errors.Is(err, canal.ErrSesionDesconocida) {
		codigo = http.StatusNotFound
	}
	responder(w, codigo, map[string]string{"error": err.Error()})
}

func responder(w http.ResponseWriter, codigo int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(codigo)
	_ = json.NewEncoder(w).Encode(v)
}
