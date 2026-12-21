// Package orqapi expone el orquestador: hosts, Mesa, despertar y el proxy
// /h/<host>/… hacia el daemon de otro host (HTTP y WebSocket, por loopback).
package orqapi

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/antoniojosev/amnesia/internal/acceso"
	"net/http"
	"net/http/httputil"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/coder/websocket"

	"github.com/antoniojosev/amnesia/internal/agente"
	"github.com/antoniojosev/amnesia/internal/distros"
	"github.com/antoniojosev/amnesia/internal/orquestador"
	"github.com/antoniojosev/amnesia/internal/transport/httpapi"
	"github.com/antoniojosev/amnesia/internal/transport/termws"
)

// Despertador arranca la distro de un host dormido (distros.Servicio.Despertar:
// `wsl.exe -d <distro> --exec true`).
type Despertador func(ctx context.Context, distro string) error

// FilaMesa es una sesión de agente de cualquier host, con su tarjeta si la
// tiene. La Mesa lista sesiones: una sesión sin tarjeta (Tarjeta y Tablero
// vacíos) aparece igual, ubicada por su workspace y repo. Una tarjeta hecha hoy
// sin agente vivo es una fila sin Agente.
type FilaMesa struct {
	Host      string                  `json:"host"`
	Workspace string                  `json:"workspace,omitempty"`
	Repo      string                  `json:"repo,omitempty"`
	Tablero   string                  `json:"tablero,omitempty"`
	Tarjeta   *httpapi.TarjetaResumen `json:"tarjeta,omitempty"`
	Agente    *agente.Sesion          `json:"agente,omitempty"`
	Gris      bool                    `json:"gris"` // el host no está despierto: dato de la última foto
}

// fecha ordena las filas: el último movimiento del agente o, sin él, de la tarjeta.
func (f FilaMesa) fecha() time.Time {
	if f.Agente != nil && !f.Agente.Desde.IsZero() {
		return f.Agente.Desde
	}
	if f.Tarjeta != nil {
		return f.Tarjeta.Actualizada
	}
	return time.Time{}
}

// Mesa agrupa lo que pide atención en todos los hosts.
type Mesa struct {
	Generada    time.Time          `json:"generada"`
	Hosts       []HostResumen      `json:"hosts"`
	TeNecesitan []FilaMesa         `json:"te_necesitan"`
	Trabajando  []FilaMesa         `json:"trabajando"`
	Idle        []FilaMesa         `json:"idle"`
	HechoHoy    []FilaMesa         `json:"hecho_hoy"`
	Contadores  map[string]int     `json:"contadores"`
	Tableros    []TableroHostResum `json:"tableros"`
}

// HostResumen es la línea de un host en la Mesa y en /api/hosts.
type HostResumen struct {
	Host      string                 `json:"host"`
	Distro    string                 `json:"distro,omitempty"`
	Propio    bool                   `json:"propio"`
	Estado    orquestador.EstadoHost `json:"estado"`
	Visto     time.Time              `json:"visto,omitempty"`
	VistoHace string                 `json:"visto_hace,omitempty"`
	Version   string                 `json:"version,omitempty"`
	Error     string                 `json:"error,omitempty"`
	// Etiqueta (nombre para mostrar), Tipo de entorno y vínculo: ver orquestador.Host.
	Etiqueta  string `json:"etiqueta,omitempty"`
	Tipo      string `json:"tipo,omitempty"`
	Vinculado bool   `json:"vinculado,omitempty"`
	Alcance   string `json:"alcance,omitempty"`
}

// TableroHostResum cuenta tarjetas por columna de un tablero.
type TableroHostResum struct {
	Host      string         `json:"host"`
	ID        string         `json:"id"`
	Nombre    string         `json:"nombre"`
	PorEstado map[string]int `json:"por_estado"`
	Gris      bool           `json:"gris"`
}

// Registrar monta las rutas.
func Registrar(mux *http.ServeMux, o *orquestador.Orquestador, despertar Despertador, reloj func() time.Time) {
	if reloj == nil {
		reloj = time.Now
	}
	mux.HandleFunc("GET /api/hosts", func(w http.ResponseWriter, r *http.Request) {
		hs := o.Hosts()
		out := make([]HostResumen, 0, len(hs))
		for _, h := range hs {
			out = append(out, resumen(h, reloj()))
		}
		responder(w, http.StatusOK, out)
	})
	mux.HandleFunc("GET /api/mesa", func(w http.ResponseWriter, r *http.Request) {
		responder(w, http.StatusOK, ArmarMesa(hostsPara(r, o), reloj()))
	})
	mux.HandleFunc("GET /api/mesa/ws", func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{OriginPatterns: termws.OrigenesPermitidos, CompressionMode: websocket.CompressionDisabled})
		if err != nil {
			return
		}
		ctx := conn.CloseRead(r.Context())
		cambios, cancelar := o.Suscribir()
		defer cancelar()
		enviar := func() error {
			b, _ := json.Marshal(ArmarMesa(o.Hosts(), reloj()))
			wctx, c := context.WithTimeout(ctx, 5*time.Second)
			defer c()
			return conn.Write(wctx, websocket.MessageText, b)
		}
		if enviar() != nil {
			return
		}
		// "visto hace X" envejece aunque no cambie nada: se reenvía cada 30 s.
		t := time.NewTicker(30 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				conn.Close(websocket.StatusNormalClosure, "")
				return
			case <-cambios:
				// Ráfagas de cambios = un envío.
				time.Sleep(150 * time.Millisecond)
			case <-t.C:
			}
			if enviar() != nil {
				return
			}
		}
	})
	mux.HandleFunc("POST /api/hosts/{host}/despertar", func(w http.ResponseWriter, r *http.Request) {
		a, ok := o.Anuncio(r.PathValue("host"))
		if !ok {
			responder(w, http.StatusNotFound, map[string]string{"error": "host desconocido"})
			return
		}
		if a.Distro == "" || despertar == nil {
			responder(w, http.StatusUnprocessableEntity, map[string]string{"error": "el host no anuncia una distro WSL que despertar"})
			return
		}
		if err := despertar(r.Context(), a.Distro); err != nil {
			// Lo que la persona puede corregir (la distro anunciada ya no existe, es
			// docker-desktop o es la propia) es un 422; lo que falló en wsl.exe, un 502.
			if errors.Is(err, distros.ErrDistro) {
				responder(w, http.StatusUnprocessableEntity, map[string]string{"error": err.Error()})
				return
			}
			responder(w, http.StatusBadGateway, map[string]string{"error": "wsl.exe: " + err.Error()})
			return
		}
		responder(w, http.StatusOK, map[string]any{"ok": true, "distro": a.Distro})
	})
	mux.HandleFunc("/h/{host}/{resto...}", func(w http.ResponseWriter, r *http.Request) {
		a, ok := o.Anuncio(r.PathValue("host"))
		if !ok {
			responder(w, http.StatusNotFound, map[string]string{"error": "host desconocido: " + r.PathValue("host")})
			return
		}
		if motivo := o.Conflicto(a.Host); motivo != "" {
			responder(w, http.StatusBadGateway, map[string]string{"error": "el host " + a.Host + " " + motivo})
			return
		}
		destino, err := url.Parse(a.URL) // validada como loopback por peers.Leer
		if err != nil {
			responder(w, http.StatusBadGateway, map[string]string{"error": "url del host inválida"})
			return
		}
		if strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
			// El servidor pone ReadTimeout a la conexión; tras el Upgrade la
			// conexión secuestrada lo heredaría y una terminal se cortaría a los 30 s.
			rc := http.NewResponseController(w)
			_ = rc.SetReadDeadline(time.Time{})
			_ = rc.SetWriteDeadline(time.Time{})
		}
		p := &httputil.ReverseProxy{
			Rewrite: func(pr *httputil.ProxyRequest) {
				pr.SetURL(destino)
				pr.Out.URL.Path = "/" + r.PathValue("resto")
				pr.Out.URL.RawPath = ""
				pr.Out.Host = destino.Host
				// El peer sabe que la petición no nació en su equipo (ajustes solo locales).
				pr.SetXForwarded()
				// Credenciales: ni la cookie ni el token de este daemon salen hacia otro;
				// va el token del vínculo con ese host, y quién está detrás (la persona
				// desde la interfaz, el asistente…) para que el host aplique lo suyo.
				pr.Out.Header.Del("Cookie")
				pr.Out.Header.Del("Authorization")
				if t := o.TokenDe(a.Host); t != "" {
					pr.Out.Header.Set("Authorization", "Bearer "+t)
				}
				pr.Out.Header.Set(acceso.CabeceraOrigen, origenDe(r))
				if !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
					// Este daemon ya validó el origen; el peer ve otro Host y lo rechazaría.
					pr.Out.Header.Del("Origin")
					pr.Out.Header.Del("Sec-Fetch-Site")
				}
			},
			ErrorHandler: func(w http.ResponseWriter, _ *http.Request, err error) {
				responder(w, http.StatusBadGateway, map[string]string{"error": "el host " + a.Host + " no responde: " + err.Error()})
			},
		}
		p.ServeHTTP(w, r)
		if cambiaLaFoto(r.Method, r.PathValue("resto")) {
			o.Revisar(a.Host)
		}
	})
}

// cambiaLaFoto dice si una petición al host puede crear o cambiar sus workspaces o
// tableros, que el orquestador solo relee cada CadaSalud: tras ella se revisa ya.
func cambiaLaFoto(metodo, resto string) bool {
	if metodo == http.MethodGet || metodo == http.MethodHead || metodo == http.MethodOptions {
		return false
	}
	return strings.HasPrefix(resto, "api/workspaces") || strings.HasPrefix(resto, "api/tableros")
}

func resumen(h orquestador.Host, ahora time.Time) HostResumen {
	out := HostResumen{Host: h.Host, Distro: h.Distro, Propio: h.Propio, Estado: h.Estado, Visto: h.Visto, Version: h.Version, Error: h.Error,
		Etiqueta: h.Etiqueta, Tipo: h.Tipo, Vinculado: h.Vinculado, Alcance: h.Alcance}
	if !h.Visto.IsZero() && h.Estado != orquestador.Despierto {
		out.VistoHace = Hace(ahora.Sub(h.Visto))
	}
	return out
}

// Hace da "hace 12 min" de forma corta.
func Hace(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "hace segundos"
	case d < time.Hour:
		return "hace " + itoa(int(d/time.Minute)) + " min"
	case d < 48*time.Hour:
		return "hace " + itoa(int(d/time.Hour)) + " h"
	}
	return "hace " + itoa(int(d/(24*time.Hour))) + " días"
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

// ArmarMesa agrupa las sesiones de todos los hosts por lo que piden. Cada
// sesión viva es una fila, con o sin tarjeta; de una tarjeta con varias sesiones
// cuenta la más reciente. Además, las tarjetas hechas hoy sin agente vivo.
func ArmarMesa(hs []orquestador.Host, ahora time.Time) Mesa {
	m := Mesa{Generada: ahora.UTC(), Contadores: map[string]int{}}
	y, mo, d := ahora.Local().Date()
	hoy := time.Date(y, mo, d, 0, 0, 0, 0, time.Local)
	for _, h := range hs {
		m.Hosts = append(m.Hosts, resumen(h, ahora))
		gris := h.Estado != orquestador.Despierto
		// La sesión más reciente de cada tarjeta; las sin tarjeta, todas.
		porTarjeta := map[string]agente.Sesion{}
		var sueltas []agente.Sesion
		for _, s := range h.Sesiones {
			if s.Tarjeta == "" {
				sueltas = append(sueltas, s)
				continue
			}
			k := s.Tablero + "\x00" + s.Tarjeta
			if prev, ok := porTarjeta[k]; !ok || s.Desde.After(prev.Desde) {
				porTarjeta[k] = s
			}
		}
		poner := func(f FilaMesa) bool {
			switch f.Agente.Estado {
			case agente.TeNecesita, agente.Fallo:
				m.TeNecesitan = append(m.TeNecesitan, f)
			case agente.Trabajando, agente.Preparando:
				m.Trabajando = append(m.Trabajando, f)
			case agente.Idle:
				m.Idle = append(m.Idle, f)
			default:
				return false
			}
			return true
		}
		fila := func(s agente.Sesion) FilaMesa {
			return FilaMesa{Host: h.Host, Workspace: s.Workspace, Repo: s.Repo, Tablero: s.Tablero, Agente: &s, Gris: gris}
		}
		enMesa := map[string]bool{} // tarjetas que ya tienen fila por su sesión
		for _, t := range h.Tableros {
			tr := TableroHostResum{Host: h.Host, ID: t.ID, Nombre: t.Nombre, PorEstado: map[string]int{}, Gris: gris}
			for _, tj := range t.Tarjetas {
				tr.PorEstado[tj.Estado]++
				tj := tj
				var f FilaMesa
				s, conSesion := porTarjeta[t.ID+"\x00"+tj.ID]
				if conSesion {
					f = fila(s)
					f.Tarjeta = &tj
					if poner(f) {
						enMesa[t.ID+"\x00"+tj.ID] = true
						continue
					}
				}
				// Compara el id de columna "hecho" (ColumnasBase), no el rol: la foto del host
				// no trae las columnas del tablero. Cuando las traiga, resolver por rol `done`.
				if strings.EqualFold(tj.Estado, "hecho") && !tj.Actualizada.Before(hoy) {
					if !conSesion {
						f = FilaMesa{Host: h.Host, Tablero: t.ID, Tarjeta: &tj, Gris: gris}
					}
					m.HechoHoy = append(m.HechoHoy, f)
				}
			}
			m.Tableros = append(m.Tableros, tr)
		}
		// Sesiones de una tarjeta que esta foto no conoce (aún no llegó, o ya no está): se ven igual.
		for k, s := range porTarjeta {
			if !enMesa[k] {
				poner(fila(s))
			}
		}
		for _, s := range sueltas {
			poner(fila(s))
		}
	}
	for _, l := range [][]FilaMesa{m.TeNecesitan, m.Trabajando, m.Idle, m.HechoHoy} {
		sort.SliceStable(l, func(i, j int) bool {
			if l[i].Gris != l[j].Gris {
				return !l[i].Gris
			}
			return l[i].fecha().After(l[j].fecha())
		})
	}
	m.Contadores["te_necesitan"] = len(m.TeNecesitan)
	m.Contadores["trabajando"] = len(m.Trabajando)
	m.Contadores["idle"] = len(m.Idle)
	m.Contadores["hecho_hoy"] = len(m.HechoHoy)
	return m
}

func responder(w http.ResponseWriter, codigo int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(codigo)
	_ = json.NewEncoder(w).Encode(v)
}

// origenDe es quién está detrás de una petición que se reenvía a otro host.
func origenDe(r *http.Request) string {
	q, ok := acceso.DeContexto(r.Context())
	switch {
	case !ok:
		return acceso.OrigenCLI
	case q.Origen != "":
		return q.Origen
	case q.Clase == acceso.ClasePersona:
		return acceso.OrigenPersona
	}
	return acceso.OrigenCLI
}

// hostsPara da la foto de los hosts para quien pide: al asistente de la Terminal
// general, sin los workspaces de nivel none (lo de otros hosts lo trae la foto en
// caché, así que el filtro va aquí y no solo en el daemon dueño).
func hostsPara(r *http.Request, o *orquestador.Orquestador) []orquestador.Host {
	hs := o.Hosts()
	if q, ok := acceso.DeContexto(r.Context()); ok && q.EsAgenteGeneral() {
		return SinOcultos(hs)
	}
	return hs
}

// SinOcultos quita de cada host los workspaces con general_access none, sus
// tableros y sus sesiones.
func SinOcultos(hs []orquestador.Host) []orquestador.Host {
	out := make([]orquestador.Host, 0, len(hs))
	for _, h := range hs {
		ocultos, tableros := map[string]bool{}, map[string]bool{}
		wss := h.Workspaces[:0:0]
		for _, w := range h.Workspaces {
			if w.AccesoGeneral == "none" {
				ocultos[w.Nombre], tableros[w.Tablero] = true, true
				continue
			}
			wss = append(wss, w)
		}
		if len(ocultos) > 0 {
			h.Workspaces = wss
			ts := h.Tableros[:0:0]
			for _, t := range h.Tableros {
				if !tableros[t.ID] {
					ts = append(ts, t)
				}
			}
			h.Tableros = ts
			ss := h.Sesiones[:0:0]
			for _, s := range h.Sesiones {
				if !ocultos[s.Workspace] && !tableros[s.Tablero] {
					ss = append(ss, s)
				}
			}
			h.Sesiones = ss
		}
		out = append(out, h)
	}
	return out
}
