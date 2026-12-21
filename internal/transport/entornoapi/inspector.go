package entornoapi

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/entorno/inspector"
	"github.com/antoniojosev/amnesia/internal/hub"
)

// PeticionInspector es el cuerpo de PUT …/entorno/inspector.
type PeticionInspector struct {
	// Activo enciende (true) o apaga (false) el registro de peticiones del entorno.
	Activo *bool `json:"activo"`
}

// PeticionRepetir es el cuerpo, opcional, de POST …/peticiones/{n}/repetir.
type PeticionRepetir struct {
	// Ruta es la ruta de la app (absoluta, sin host) a la que se reenvía un
	// webhook. Solo se admite con webhooks, y entonces es obligatoria.
	Ruta string `json:"ruta,omitempty"`
	// Cabeceras (nombre → valor) aporta el valor de cabeceras sensibles cuyo valor
	// real ya no está (se pierde al reiniciar el daemon), p. ej. Authorization.
	Cabeceras map[string]string `json:"cabeceras,omitempty"`
}

// estadoRe es el valor de «estado»: un código (404) o una clase (5xx).
var estadoRe = regexp.MustCompile(`^([1-5])(xx|\d\d)$`)

// RegistrarInspector monta el inspector de peticiones del entorno de una
// tarjeta, con la forma de ruta de /api/tarjetas/… y la de
// /api/tableros/…/tarjetas/…:
//   - GET    …/entorno/inspector                    estado: {activo, total, perdidas, max_cuerpo, webhooks_url}
//   - PUT    …/entorno/inspector                    enciende o apaga el registro (cuerpo: PeticionInspector)
//   - GET    …/entorno/inspector/peticiones         lista, la más reciente primero; parámetros: limite (100, máx. 500),
//     antes (paginación: el «siguiente» de la página anterior), metodo, estado (404 o 5xx),
//     origen (proxy|webhook|repetida), q (texto en la ruta)
//   - DELETE …/entorno/inspector/peticiones         borra lo guardado del entorno
//   - GET    …/entorno/inspector/peticiones/{n}     la petición y su respuesta completas
//   - POST   …/entorno/inspector/peticiones/{n}/repetir  la envía de nuevo a la app por el proxy; responde la nueva
//     respuesta, el número con el que quedó guardada y si es igual a la original (cuerpo opcional: PeticionRepetir)
//
// Como toda la API, viven detrás de proteger: Host local o permitido y, en
// PUT, POST y DELETE, Origin propio; no abren ninguna excepción. Las cabeceras
// sensibles (Authorization, Cookie, tokens…) y los valores sensibles de la
// consulta salen enmascarados, y los valores de las cabeceras no se guardan en
// disco: Repetir usa los que recuerda en memoria o los de PeticionRepetir.Cabeceras. Repetir llega solo al puerto que el proxy
// resuelve para el entorno: nada de lo que llega por aquí elige el destino.
//
// El receptor de webhooks no vive aquí: lo atiende el proxy del daemon en
// <entorno>/_amnesia/webhooks/<nombre>.
func RegistrarInspector(mux *http.ServeMux, in *app.InspectorEntorno) {
	for _, base := range []struct {
		prefijo, tablero string
	}{
		{"/api/tarjetas/{tablero}/{id}/entorno/inspector", "tablero"},
		{"/api/tableros/{t}/tarjetas/{id}/entorno/inspector", "t"},
	} {
		campo := base.tablero
		ids := func(r *http.Request) (string, string) { return r.PathValue(campo), r.PathValue("id") }

		mux.HandleFunc("GET "+base.prefijo, func(w http.ResponseWriter, r *http.Request) {
			tab, id := ids(r)
			st, err := in.Estado(r.Context(), tab, id)
			respuestaInspector(w, st, err)
		})
		mux.HandleFunc("PUT "+base.prefijo, func(w http.ResponseWriter, r *http.Request) {
			var p PeticionInspector
			if !leerCuerpo(w, r, &p, false) {
				return
			}
			if p.Activo == nil {
				responder(w, http.StatusBadRequest, map[string]string{"error": "falta «activo» (true o false)"})
				return
			}
			tab, id := ids(r)
			st, err := in.Activar(r.Context(), tab, id, *p.Activo)
			respuestaInspector(w, st, err)
		})
		mux.HandleFunc("GET "+base.prefijo+"/peticiones", func(w http.ResponseWriter, r *http.Request) {
			f, msg := filtroInspector(r)
			if msg != "" {
				responder(w, http.StatusBadRequest, map[string]string{"error": msg})
				return
			}
			tab, id := ids(r)
			pg, err := in.Listar(r.Context(), tab, id, f)
			respuestaInspector(w, pg, err)
		})
		mux.HandleFunc("DELETE "+base.prefijo+"/peticiones", func(w http.ResponseWriter, r *http.Request) {
			tab, id := ids(r)
			n, err := in.Limpiar(r.Context(), tab, id)
			respuestaInspector(w, map[string]int64{"borradas": n}, err)
		})
		mux.HandleFunc("GET "+base.prefijo+"/peticiones/{n}", func(w http.ResponseWriter, r *http.Request) {
			n, ok := numeroPeticion(w, r)
			if !ok {
				return
			}
			tab, id := ids(r)
			d, err := in.Detalle(r.Context(), tab, id, n)
			respuestaInspector(w, d, err)
		})
		mux.HandleFunc("POST "+base.prefijo+"/peticiones/{n}/repetir", func(w http.ResponseWriter, r *http.Request) {
			n, ok := numeroPeticion(w, r)
			if !ok {
				return
			}
			var p PeticionRepetir
			if !leerCuerpo(w, r, &p, true) {
				return
			}
			tab, id := ids(r)
			rep, err := in.Repetir(r.Context(), tab, id, n, p.Ruta, p.Cabeceras)
			respuestaInspector(w, rep, err)
		})
	}
}

func numeroPeticion(w http.ResponseWriter, r *http.Request) (int64, bool) {
	n, err := strconv.ParseInt(r.PathValue("n"), 10, 64)
	if err != nil || n < 1 {
		responder(w, http.StatusBadRequest, map[string]string{"error": "número de petición inválido"})
		return 0, false
	}
	return n, true
}

// filtroInspector lee los parámetros de GET …/peticiones. Si alguno no sirve
// devuelve el motivo.
func filtroInspector(r *http.Request) (inspector.Filtro, string) {
	q := r.URL.Query()
	var f inspector.Filtro
	lim, err := enteroParam(q.Get("limite"), inspector.LimitePorDefecto, inspector.MaxLimite)
	if err != nil {
		return f, "limite inválido"
	}
	f.Limite = lim
	if s := q.Get("antes"); s != "" {
		n, err := strconv.ParseInt(s, 10, 64)
		if err != nil || n < 1 {
			return f, "antes inválido: debe ser el número de una petición"
		}
		f.Antes = n
	}
	if m := q.Get("metodo"); m != "" {
		if !soloTokenHTTP(m) {
			return f, "metodo inválido"
		}
		f.Metodo = m
	}
	if s := strings.ToLower(q.Get("estado")); s != "" {
		m := estadoRe.FindStringSubmatch(s)
		if m == nil {
			return f, "estado inválido: un código (404) o una clase (5xx)"
		}
		if m[2] == "xx" {
			c := int(m[1][0] - '0')
			f.EstadoMin, f.EstadoMax = c*100, c*100+99
		} else {
			c, _ := strconv.Atoi(m[1] + m[2])
			f.EstadoMin, f.EstadoMax = c, c
		}
	}
	switch o := q.Get("origen"); o {
	case "", inspector.OrigenProxy, inspector.OrigenWebhook, inspector.OrigenRepetida:
		f.Origen = o
	default:
		return f, "origen inválido: proxy, webhook o repetida"
	}
	f.Texto = q.Get("q")
	if len(f.Texto) > 200 {
		return f, "q es demasiado largo"
	}
	return f, ""
}

func soloTokenHTTP(s string) bool {
	if s == "" || len(s) > 20 {
		return false
	}
	for _, c := range s {
		if !(c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
			return false
		}
	}
	return true
}

func respuestaInspector(w http.ResponseWriter, v any, err error) {
	if err != nil {
		responder(w, codigoInspector(err), map[string]string{"error": err.Error()})
		return
	}
	responder(w, http.StatusOK, v)
}

// codigoInspector traduce los errores del inspector a códigos HTTP.
func codigoInspector(err error) int {
	switch {
	case errors.Is(err, domain.ErrTarjetaNoExiste), errors.Is(err, hub.ErrTableroNoExiste), errors.Is(err, inspector.ErrNoExiste):
		return http.StatusNotFound
	case errors.Is(err, app.ErrEntornoPeticion), errors.Is(err, inspector.ErrPeticion):
		return http.StatusBadRequest
	case errors.Is(err, inspector.ErrNoRepetible), errors.Is(err, inspector.ErrSinEntorno):
		return http.StatusConflict
	case errors.Is(err, context.DeadlineExceeded):
		return http.StatusGatewayTimeout
	case errors.Is(err, inspector.ErrNoDisponible), errors.Is(err, app.ErrEntornosNoDisponibles):
		return http.StatusServiceUnavailable
	}
	return http.StatusInternalServerError
}
