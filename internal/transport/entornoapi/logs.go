package entornoapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/coder/websocket"

	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/entorno/logs"
	"github.com/antoniojosev/amnesia/internal/hub"
)

const (
	// limiteLogsPorDefecto y maxLimiteLogs acotan GET …/logs.
	limiteLogsPorDefecto = 500
	maxLimiteLogs        = 5000
	// colaWSPorDefecto y maxColaWS acotan las líneas con las que arranca el WebSocket.
	colaWSPorDefecto = 200
	maxColaWS        = 2000
	// lote es lo que el WebSocket junta antes de enviar: hasta tantas líneas o
	// hasta que pasen esperaLote, lo que ocurra antes.
	lote       = 200
	esperaLote = 50 * time.Millisecond
)

// RegistrarLogs monta los logs unificados del entorno de una tarjeta, con la
// forma de ruta de /api/tarjetas/… y la de /api/tableros/…/tarjetas/…:
//   - GET …/entorno/logs          las últimas líneas (o las posteriores a «desde») con los miembros;
//     parámetros: miembro, nivel (aviso|error = ese nivel o más grave), desde (Seq), limite
//   - GET …/entorno/logs/buscar   búsqueda de texto literal; parámetros: q, miembro, nivel, limite, sensible
//   - GET …/entorno/logs/ws       WebSocket: un mensaje «inicio» (miembros, cola, último Seq) y luego
//     «lineas» por lotes, «miembros» cuando cambian y «perdidas» si el cliente no daba abasto;
//     parámetros: miembro, nivel, cola
//
// Como toda la API, viven detrás de proteger (Host local o permitido); el
// WebSocket valida además el Origin de su handshake. Solo leen: ninguna lanza,
// para ni escribe nada, y nada de lo que llega por parámetro se usa como ruta ni
// como comando (solo filtra o se compara).
func RegistrarLogs(mux *http.ServeMux, l *app.LogsEntorno) {
	for _, base := range []struct {
		prefijo, tablero string
	}{
		{"/api/tarjetas/{tablero}/{id}/entorno/logs", "tablero"},
		{"/api/tableros/{t}/tarjetas/{id}/entorno/logs", "t"},
	} {
		campo := base.tablero
		ids := func(r *http.Request) (string, string) { return r.PathValue(campo), r.PathValue("id") }

		mux.HandleFunc("GET "+base.prefijo, func(w http.ResponseWriter, r *http.Request) {
			q := r.URL.Query()
			desde, err := uintParam(q.Get("desde"))
			if err != nil {
				responder(w, http.StatusBadRequest, map[string]string{"error": "desde inválido: debe ser el número de una línea"})
				return
			}
			limite, err := enteroParam(q.Get("limite"), limiteLogsPorDefecto, maxLimiteLogs)
			if err != nil {
				responder(w, http.StatusBadRequest, map[string]string{"error": "limite inválido"})
				return
			}
			tab, id := ids(r)
			res, err := l.Leer(r.Context(), tab, id, logs.Filtro{Miembro: q.Get("miembro"), Nivel: q.Get("nivel")}, desde, limite)
			if err != nil {
				responder(w, codigoLogs(err), map[string]string{"error": err.Error()})
				return
			}
			responder(w, http.StatusOK, res)
		})

		mux.HandleFunc("GET "+base.prefijo+"/buscar", func(w http.ResponseWriter, r *http.Request) {
			q := r.URL.Query()
			limite, err := enteroParam(q.Get("limite"), 0, logs.MaxLimite)
			if err != nil {
				responder(w, http.StatusBadRequest, map[string]string{"error": "limite inválido"})
				return
			}
			tab, id := ids(r)
			res, err := l.Buscar(r.Context(), tab, id, logs.Consulta{
				Texto: q.Get("q"), Miembro: q.Get("miembro"), Nivel: q.Get("nivel"),
				Sensible: q.Get("sensible") == "1" || q.Get("sensible") == "true", Limite: limite,
			})
			if err != nil {
				responder(w, codigoLogs(err), map[string]string{"error": err.Error()})
				return
			}
			responder(w, http.StatusOK, res)
		})

		mux.HandleFunc("GET "+base.prefijo+"/ws", func(w http.ResponseWriter, r *http.Request) {
			q := r.URL.Query()
			cola, err := enteroParam(q.Get("cola"), colaWSPorDefecto, maxColaWS)
			if err != nil {
				responder(w, http.StatusBadRequest, map[string]string{"error": "cola inválida"})
				return
			}
			tab, id := ids(r)
			flujo, err := l.Seguir(r.Context(), tab, id, logs.Filtro{Miembro: q.Get("miembro"), Nivel: q.Get("nivel")}, cola)
			if err != nil {
				responder(w, codigoLogs(err), map[string]string{"error": err.Error()})
				return
			}
			defer flujo.Cerrar()
			servirLogs(w, r, flujo)
		})
	}
}

// uintParam lee un entero sin signo opcional ("" = 0).
func uintParam(s string) (uint64, error) {
	if s == "" {
		return 0, nil
	}
	return strconv.ParseUint(s, 10, 64)
}

// enteroParam lee un entero positivo opcional ("" = por defecto), acotado a max.
func enteroParam(s string, porDefecto, max int) (int, error) {
	if s == "" {
		return porDefecto, nil
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 {
		return 0, errors.New("entero inválido")
	}
	return min(n, max), nil
}

func codigoLogs(err error) int {
	switch {
	case errors.Is(err, domain.ErrTarjetaNoExiste), errors.Is(err, hub.ErrTableroNoExiste):
		return http.StatusNotFound
	case errors.Is(err, app.ErrLogsPeticion):
		return http.StatusBadRequest
	case errors.Is(err, app.ErrEntornosNoDisponibles):
		return http.StatusServiceUnavailable
	}
	return http.StatusInternalServerError
}

// MensajeLogs es lo que el WebSocket de logs envía.
type MensajeLogs struct {
	// Tipo: inicio | lineas | miembros | perdidas.
	Tipo     string         `json:"tipo"`
	Miembros []logs.Miembro `json:"miembros,omitempty"`
	Lineas   []logs.Linea   `json:"lineas,omitempty"`
	Ultimo   uint64         `json:"ultimo,omitempty"`
	Avisos   []string       `json:"avisos,omitempty"`
	N        int            `json:"n,omitempty"`
}

func servirLogs(w http.ResponseWriter, r *http.Request, f *app.FlujoLogs) {
	c, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		OriginPatterns:  origenesPermitidos,
		CompressionMode: websocket.CompressionDisabled,
	})
	if err != nil {
		return // Accept ya respondió
	}
	defer c.CloseNow()
	ctx := c.CloseRead(r.Context())
	enviar := func(m MensajeLogs) bool {
		b, err := json.Marshal(m)
		if err != nil {
			_ = c.Close(websocket.StatusInternalError, "mensaje no serializable")
			return false
		}
		wctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		return c.Write(wctx, websocket.MessageText, b) == nil
	}
	in := f.Inicial
	if !enviar(MensajeLogs{Tipo: "inicio", Miembros: in.Miembros, Lineas: in.Lineas, Ultimo: in.Ultimo, Avisos: in.Avisos}) {
		return
	}
	refresco := time.NewTicker(app.PasoRefresco)
	defer refresco.Stop()
	var pendientes []logs.Linea
	var temporizador <-chan time.Time
	vaciar := func() bool {
		temporizador = nil
		if len(pendientes) == 0 {
			return true
		}
		ok := enviar(MensajeLogs{Tipo: "lineas", Lineas: pendientes})
		pendientes = nil
		if p := f.Lineas.Perdidas(); ok && p > 0 {
			ok = enviar(MensajeLogs{Tipo: "perdidas", N: p})
		}
		return ok
	}
	for {
		select {
		case <-ctx.Done():
			return
		case l, ok := <-f.Lineas.C:
			if !ok {
				return
			}
			if pendientes = append(pendientes, l); len(pendientes) >= lote {
				if !vaciar() {
					return
				}
			} else if temporizador == nil {
				temporizador = time.After(esperaLote)
			}
		case <-temporizador:
			if !vaciar() {
				return
			}
		case <-refresco.C:
			if ms, cambio := f.Refrescar(ctx); cambio && !enviar(MensajeLogs{Tipo: "miembros", Miembros: ms}) {
				return
			}
		}
	}
}
