// Package orquestador sigue a los daemons de todos los hosts (distros) y
// mantiene una caché en memoria de sus tableros, tarjetas y sesiones (opción C):
// nada de otro host se escribe en el disco de este. Un host apagado conserva su
// última foto en gris con "visto hace X".
package orquestador

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/antoniojosev/amnesia/internal/acceso"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/antoniojosev/amnesia/internal/agente"
	"github.com/antoniojosev/amnesia/internal/peers"
	"github.com/antoniojosev/amnesia/internal/transport/httpapi"
	"github.com/antoniojosev/amnesia/internal/transport/trabajoapi"
)

// EstadoHost es la disponibilidad de un host visto desde el orquestador.
type EstadoHost string

const (
	Despierto   EstadoHost = "despierto"
	Dormido     EstadoHost = "dormido"     // paró limpio o su latido es viejo
	Inaccesible EstadoHost = "inaccesible" // late pero no responde
)

// Tablero es la foto cacheada de un tablero remoto.
type Tablero struct {
	httpapi.TableroResumen
	Tarjetas []httpapi.TarjetaResumen `json:"tarjetas"`
}

// Host es la foto cacheada de un host.
type Host struct {
	Host     string          `json:"host"`
	URL      string          `json:"url"`
	Distro   string          `json:"distro,omitempty"`
	Version  string          `json:"version,omitempty"`
	Propio   bool            `json:"propio"`
	Estado   EstadoHost      `json:"estado"`
	Visto    time.Time       `json:"visto,omitempty"` // último contacto correcto
	Error    string          `json:"error,omitempty"`
	Tableros []Tablero       `json:"tableros"`
	Sesiones []agente.Sesion `json:"sesiones"`
	// Workspaces son los del host (GET /api/workspaces); vacío si el daemon es antiguo.
	Workspaces []trabajoapi.WorkspaceDTO `json:"workspaces"`
	// Etiqueta es el nombre para mostrar (vacío = Host); Tipo, el de entorno
	// (wsl, linux, darwin, windows); Vinculado y Alcance, si se le habla por un
	// vínculo (internal/acceso).
	Etiqueta  string `json:"etiqueta,omitempty"`
	Tipo      string `json:"tipo,omitempty"`
	Vinculado bool   `json:"vinculado,omitempty"`
	Alcance   string `json:"alcance,omitempty"`
}

// Orquestador descubre hosts en el directorio de peers y los sigue.
type Orquestador struct {
	Dir    string        // directorio de anuncios (puede ser "")
	Propio peers.Anuncio // este daemon: siempre se sigue aunque no haya Dir
	HTTP   *http.Client
	Log    *slog.Logger
	Reloj  func() time.Time
	// CadaDescubrir: cada cuánto se relee el directorio (por defecto 3 s).
	CadaDescubrir time.Duration
	// Reintento entre intentos de conexión a un host caído (por defecto 3 s).
	Reintento time.Duration
	// CadaSalud: cada cuánto se comprueba /healthz y se relee la lista de
	// tableros de un host conectado (por defecto 10 s).
	CadaSalud time.Duration
	// Token es el del propio daemon (para seguirse a sí mismo por HTTP) y
	// Vinculos los que guarda para hablar con los demás. Un host del directorio
	// de anuncios sin vínculo se ve, pero no se le puede hablar (401).
	Token    string
	Vinculos *acceso.Vinculos

	mu        sync.RWMutex
	hosts     map[string]*seguido
	cambios   map[chan struct{}]struct{}
	iniciado  bool
	cancelSeg map[string]context.CancelFunc
	ya        chan struct{} // Descubrir: releer ahora, sin esperar al ciclo
}

type seguido struct {
	anuncio peers.Anuncio
	foto    Host
	// conflicto no está vacío cuando el anuncio apunta a la dirección de este
	// mismo daemon (ver mismaDireccion): no se sigue ni se le hace de proxy.
	conflicto string
	// revisar pide releer ya sus tableros y workspaces (ver Revisar), sin esperar
	// al siguiente CadaSalud. Con búfer 1: varios avisos seguidos son una revisión.
	revisar chan struct{}
}

func (o *Orquestador) init() {
	if o.iniciado {
		return
	}
	o.iniciado = true
	o.hosts = map[string]*seguido{}
	o.cancelSeg = map[string]context.CancelFunc{}
	o.cambios = map[chan struct{}]struct{}{}
	o.ya = make(chan struct{}, 1)
	if o.HTTP == nil {
		o.HTTP = &http.Client{Timeout: 3 * time.Second}
	}
	if o.Log == nil {
		o.Log = slog.Default()
	}
	if o.Reloj == nil {
		o.Reloj = time.Now
	}
	if o.CadaDescubrir == 0 {
		o.CadaDescubrir = 3 * time.Second
	}
	if o.Reintento == 0 {
		o.Reintento = 3 * time.Second
	}
	if o.CadaSalud == 0 {
		o.CadaSalud = 10 * time.Second
	}
}

// Correr descubre y sigue hosts hasta que ctx se cancela.
func (o *Orquestador) Correr(ctx context.Context) {
	o.mu.Lock()
	o.init()
	o.mu.Unlock()
	t := time.NewTicker(o.CadaDescubrir)
	defer t.Stop()
	for {
		o.descubrir(ctx)
		select {
		case <-o.ya:
		case <-ctx.Done():
			o.mu.Lock()
			for _, c := range o.cancelSeg {
				c()
			}
			o.mu.Unlock()
			return
		case <-t.C:
		}
	}
}

func (o *Orquestador) descubrir(ctx context.Context) {
	anuncios := map[string]peers.Anuncio{o.Propio.Host: o.Propio}
	if o.Dir != "" {
		as, avisos := peers.Leer(o.Dir)
		for _, e := range avisos {
			o.Log.Debug("peers", "aviso", e.Error())
		}
		for _, a := range as {
			if a.Host != o.Propio.Host {
				anuncios[a.Host] = a
			}
		}
	}
	// Los vinculados: no tienen latido (otro usuario no escribe en este
	// directorio), así que se dan por vivos y el seguimiento dice si responden.
	// Si además se anuncian, manda el anuncio (trae latido) y el vínculo pone el token.
	vinculados := map[string]acceso.Vinculo{}
	for _, v := range o.Vinculos.Listar() {
		if v.Host == o.Propio.Host {
			continue
		}
		vinculados[v.Host] = v
		if _, ya := anuncios[v.Host]; !ya {
			anuncios[v.Host] = peers.Anuncio{Host: v.Host, URL: v.URL, Latido: o.Reloj()}
		}
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	for h, a := range anuncios {
		s, ok := o.hosts[h]
		if !ok {
			s = &seguido{foto: Host{Host: h, Propio: h == o.Propio.Host, Estado: Inaccesible}, revisar: make(chan struct{}, 1)}
			o.hosts[h] = s
		}
		if v, ok := vinculados[h]; ok {
			s.foto.Vinculado, s.foto.Alcance, s.foto.Etiqueta, s.foto.Tipo = true, v.Alcance, v.Etiqueta, v.Tipo
			if a.Distro == "" && a.Version == "" {
				a.Latido = o.Reloj()
			}
		} else {
			s.foto.Vinculado, s.foto.Alcance = false, ""
			if a.Distro != "" {
				s.foto.Tipo = "wsl"
			}
		}
		s.anuncio = a
		s.foto.URL, s.foto.Distro = a.URL, a.Distro
		if a.Version != "" {
			s.foto.Version = a.Version
		}
		if h != o.Propio.Host && mismaDireccion(a.URL, o.Propio.URL) && o.estadoCaido(a) == Dormido {
			// Anuncio viejo o de un daemon parado con la dirección de este: no hay nada
			// que seguir ni nadie a quien avisar. El host queda dormido sin error; si
			// despierta con esa dirección, el siguiente anuncio ya sí es un conflicto.
			s.conflicto = ""
			if c := o.cancelSeg[h]; c != nil {
				c()
				delete(o.cancelSeg, h)
			}
			s.foto.Estado, s.foto.Error = Dormido, ""
			s.foto.Tableros, s.foto.Sesiones, s.foto.Workspaces = nil, nil, nil
			continue
		}
		if h != o.Propio.Host && mismaDireccion(a.URL, o.Propio.URL) {
			// Otro host que anuncia la dirección de este daemon (p. ej. una distro
			// con la config antigua en el 9810 del orquestador de Windows): seguirlo
			// o hacerle de proxy mostraría los datos de este daemon con su nombre.
			nuevo := s.conflicto == ""
			if nuevo {
				o.Log.Warn("peers: el anuncio usa la dirección de este daemon; se ignora", "host", h, "url", a.URL)
			}
			s.conflicto = fmt.Sprintf("anuncia %s, que es la dirección del orquestador: cambia «listen» en el config.yaml de ese host a otro puerto y reinicia su daemon", a.URL)
			if c := o.cancelSeg[h]; c != nil {
				c()
				delete(o.cancelSeg, h)
			}
			s.foto.Estado, s.foto.Error = Inaccesible, s.conflicto
			s.foto.Tableros, s.foto.Sesiones, s.foto.Workspaces = nil, nil, nil
			if nuevo {
				// Nunca se sigue, así que nadie más avisará: la foto cambia ahora.
				o.avisarLocked()
			}
			continue
		}
		s.conflicto = ""
		if s.foto.Estado != Despierto {
			s.foto.Estado = o.estadoCaido(a)
		}
		if _, sigue := o.cancelSeg[h]; !sigue {
			c, cancel := context.WithCancel(ctx)
			o.cancelSeg[h] = cancel
			go o.seguir(c, h)
		}
	}
	for h := range o.hosts {
		if _, ok := anuncios[h]; !ok { // el anuncio desapareció: se olvida el host
			if c := o.cancelSeg[h]; c != nil {
				c()
			}
			delete(o.cancelSeg, h)
			delete(o.hosts, h)
			o.avisarLocked()
		}
	}
}

// Descubrir pide releer ya los anuncios y los vínculos (p. ej. tras añadir o
// quitar un vínculo), sin esperar al siguiente ciclo.
func (o *Orquestador) Descubrir() {
	o.mu.Lock()
	o.init()
	ya := o.ya
	o.mu.Unlock()
	select {
	case ya <- struct{}{}:
	default:
	}
}

// estadoCaido decide entre dormido e inaccesible para un host que no responde.
func (o *Orquestador) estadoCaido(a peers.Anuncio) EstadoHost {
	if a.Apagado || o.Reloj().Sub(a.Latido) > 3*peers.CadaLatido {
		return Dormido
	}
	return Inaccesible
}

// seguir mantiene la conexión con un host: foto inicial + suscripciones; al
// caer, marca el estado y reintenta.
func (o *Orquestador) seguir(ctx context.Context, host string) {
	for {
		err := o.conectar(ctx, host)
		if ctx.Err() != nil {
			return
		}
		o.mu.Lock()
		if s, ok := o.hosts[host]; ok {
			s.foto.Estado = o.estadoCaido(s.anuncio)
			if err != nil {
				s.foto.Error = err.Error()
			}
			o.avisarLocked()
		}
		o.mu.Unlock()
		select {
		case <-ctx.Done():
			return
		case <-time.After(o.Reintento):
		}
	}
}

// Revisar pide releer ya los tableros y workspaces de un host seguido: lo llama
// el proxy tras un cambio que los crea o modifica, para que la foto lo muestre
// sin esperar a la siguiente revisión periódica. Un host desconocido se ignora.
func (o *Orquestador) Revisar(host string) {
	o.mu.RLock()
	s, ok := o.hosts[host]
	o.mu.RUnlock()
	if !ok || s.revisar == nil {
		return
	}
	select {
	case s.revisar <- struct{}{}:
	default: // ya había una revisión pedida
	}
}

// mismaDireccion dice si dos URL de loopback apuntan al mismo socket: mismo
// puerto y un host equivalente (127.0.0.1 = localhost = [::1]; un daemon que
// escucha en 0.0.0.0 o [::] cubre cualquiera).
func mismaDireccion(a, b string) bool {
	ua, errA := url.Parse(a)
	ub, errB := url.Parse(b)
	if errA != nil || errB != nil || ua.Port() == "" || ua.Port() != ub.Port() {
		return false
	}
	ha, hb := hostLoopback(ua.Hostname()), hostLoopback(ub.Hostname())
	return ha == hb || ha == "*" || hb == "*"
}

func hostLoopback(h string) string {
	switch strings.ToLower(h) {
	case "", "0.0.0.0", "::":
		return "*"
	case "localhost", "127.0.0.1", "::1":
		return "lo"
	}
	return h
}

// Conflicto es el motivo por el que un host no se sigue ni se le hace de proxy
// (su anuncio apunta a la dirección de este daemon); "" si no hay.
func (o *Orquestador) Conflicto(host string) string {
	o.mu.RLock()
	defer o.mu.RUnlock()
	if s, ok := o.hosts[host]; ok {
		return s.conflicto
	}
	return ""
}

// TokenDe es el token con que se le habla a host: el propio o el de su vínculo
// ("" si no hay vínculo).
func (o *Orquestador) TokenDe(host string) string {
	if host == o.Propio.Host {
		return o.Token
	}
	if v, ok := o.Vinculos.De(host); ok {
		return v.Token
	}
	return ""
}

func (o *Orquestador) url(host string) (string, bool) {
	o.mu.RLock()
	defer o.mu.RUnlock()
	s, ok := o.hosts[host]
	if !ok || s.conflicto != "" {
		return "", false
	}
	return s.anuncio.URL, true
}

// conectar bloquea mientras el host esté accesible.
func (o *Orquestador) conectar(ctx context.Context, host string) error {
	base, ok := o.url(host)
	if !ok {
		return errors.New("host olvidado")
	}
	var salud struct {
		Host    string `json:"host"`
		Version string `json:"version"`
	}
	token := o.TokenDe(host)
	if err := o.get(ctx, base+"/healthz", token, &salud); err != nil {
		return err
	}
	if salud.Host != host {
		return fmt.Errorf("en %s responde el host %q, no %q", base, salud.Host, host)
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	errc := make(chan error, 8)

	// Sesiones: snapshot + cambios por WebSocket.
	go func() { errc <- o.seguirSesiones(ctx, host, base, token) }()

	// Tableros: lista inicial y una suscripción por tablero; la lista se relee
	// cada poco para enterarse de tableros nuevos (su creación va a su propio log).
	suscritos := map[string]bool{}
	refrescar := make(chan string, 64)
	revisar := func() error {
		var ts []httpapi.TableroResumen
		if err := o.get(ctx, base+"/api/tableros", token, &ts); err != nil {
			return sinVinculo(err, host, token)
		}
		for _, t := range ts {
			if suscritos[t.ID] {
				continue
			}
			suscritos[t.ID] = true
			if err := o.refrescarTablero(ctx, host, base, token, t.ID); err != nil {
				return err
			}
			cursor := t.Cursor
			go func(id string) { errc <- o.seguirTablero(ctx, base, token, id, cursor, refrescar) }(t.ID)
		}
		wss, err := o.workspaces(ctx, base, token)
		if err != nil {
			return err
		}
		o.mu.Lock()
		if s, ok := o.hosts[host]; ok {
			s.foto.Workspaces = wss
			s.foto.Estado, s.foto.Error, s.foto.Version, s.foto.Visto = Despierto, "", salud.Version, o.Reloj()
			o.avisarLocked()
		}
		o.mu.Unlock()
		return nil
	}
	if err := revisar(); err != nil {
		return err
	}
	o.mu.RLock()
	var pedido chan struct{}
	if s, ok := o.hosts[host]; ok {
		pedido = s.revisar
	}
	o.mu.RUnlock()
	tick := time.NewTicker(o.CadaSalud)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-errc:
			return err
		case id := <-refrescar:
			// Coalescer: varios eventos seguidos = un refresco.
			pend := map[string]bool{id: true}
			for vacio := false; !vacio; {
				select {
				case x := <-refrescar:
					pend[x] = true
				case <-time.After(100 * time.Millisecond):
					vacio = true
				}
			}
			for t := range pend {
				if err := o.refrescarTablero(ctx, host, base, token, t); err != nil {
					return err
				}
			}
		case <-pedido:
			if err := revisar(); err != nil {
				return err
			}
		case <-tick.C:
			if err := o.get(ctx, base+"/healthz", token, nil); err != nil {
				return err
			}
			if err := revisar(); err != nil {
				return err
			}
		}
	}
}

// workspaces lee los workspaces del host; un daemon antiguo (404) cuenta como sin ninguno.
func (o *Orquestador) workspaces(ctx context.Context, base, token string) ([]trabajoapi.WorkspaceDTO, error) {
	wss := []trabajoapi.WorkspaceDTO{}
	if err := o.get(ctx, base+"/api/workspaces", token, &wss); err != nil {
		var e *errEstado
		if errors.As(err, &e) && e.codigo == http.StatusNotFound {
			return []trabajoapi.WorkspaceDTO{}, nil
		}
		return nil, err
	}
	return wss, nil
}

func (o *Orquestador) refrescarTablero(ctx context.Context, host, base, token, id string) error {
	var det httpapi.TableroDetalle
	if err := o.get(ctx, base+"/api/tableros/"+url.PathEscape(id), token, &det); err != nil {
		return err
	}
	var ts []httpapi.TarjetaResumen
	if err := o.get(ctx, base+"/api/tableros/"+url.PathEscape(id)+"/tarjetas", token, &ts); err != nil {
		return err
	}
	nuevo := Tablero{TableroResumen: httpapi.TableroResumen{ID: det.ID, Nombre: det.Nombre, Prefijo: det.Prefijo, Cursor: det.Cursor}, Tarjetas: ts}
	o.mu.Lock()
	defer o.mu.Unlock()
	s, ok := o.hosts[host]
	if !ok {
		return nil
	}
	s.foto.Visto = o.Reloj()
	for i := range s.foto.Tableros {
		if s.foto.Tableros[i].ID == id {
			s.foto.Tableros[i] = nuevo
			o.avisarLocked()
			return nil
		}
	}
	s.foto.Tableros = append(s.foto.Tableros, nuevo)
	sort.Slice(s.foto.Tableros, func(i, j int) bool { return s.foto.Tableros[i].ID < s.foto.Tableros[j].ID })
	o.avisarLocked()
	return nil
}

func (o *Orquestador) seguirTablero(ctx context.Context, base, token, id string, desde uint64, refrescar chan<- string) error {
	c, _, err := websocket.Dial(ctx, ws(base)+"/api/tableros/"+url.PathEscape(id)+"/ws?desde="+fmt.Sprint(desde), dialCon(token))
	if err != nil {
		return err
	}
	defer c.CloseNow()
	c.SetReadLimit(4 << 20)
	for {
		if _, _, err := c.Read(ctx); err != nil {
			return fmt.Errorf("tablero %s: %w", id, err)
		}
		select {
		case refrescar <- id:
		default: // ya hay refrescos pendientes
		}
	}
}

func (o *Orquestador) seguirSesiones(ctx context.Context, host, base, token string) error {
	c, _, err := websocket.Dial(ctx, ws(base)+"/api/sesiones/ws", dialCon(token))
	if err != nil {
		return err
	}
	defer c.CloseNow()
	c.SetReadLimit(4 << 20)
	for {
		_, b, err := c.Read(ctx)
		if err != nil {
			return fmt.Errorf("sesiones: %w", err)
		}
		var m struct {
			Tipo     string          `json:"tipo"`
			Sesiones []agente.Sesion `json:"sesiones"`
			Cambio   agente.Cambio   `json:"cambio"`
		}
		if json.Unmarshal(b, &m) != nil {
			continue
		}
		o.mu.Lock()
		if s, ok := o.hosts[host]; ok {
			switch m.Tipo {
			case "snapshot":
				s.foto.Sesiones = s.foto.Sesiones[:0]
				for _, x := range m.Sesiones {
					s.foto.Sesiones = append(s.foto.Sesiones, limpiar(x))
				}
			case "cambio":
				x, puesto := limpiar(m.Cambio.Sesion), false
				for i := range s.foto.Sesiones {
					if s.foto.Sesiones[i].ID == x.ID {
						s.foto.Sesiones[i], puesto = x, true
					}
				}
				if !puesto {
					s.foto.Sesiones = append(s.foto.Sesiones, x)
				}
			}
			s.foto.Visto = o.Reloj()
			o.avisarLocked()
		}
		o.mu.Unlock()
	}
}

// limpiar quita de la caché lo que no hace falta para la Mesa: el último
// mensaje del agente puede traer contenido del trabajo.
func limpiar(s agente.Sesion) agente.Sesion {
	s.UltimoMsg = ""
	return s
}

func (o *Orquestador) get(ctx context.Context, u, token string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := o.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return &errEstado{ruta: req.URL.Path, estado: res.Status, codigo: res.StatusCode}
	}
	if out == nil {
		_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 1<<20))
		return nil
	}
	return json.NewDecoder(io.LimitReader(res.Body, 32<<20)).Decode(out)
}

// errEstado es una respuesta HTTP no 200.
type errEstado struct {
	ruta, estado string
	codigo       int
}

func (e *errEstado) Error() string { return fmt.Sprintf("GET %s: %s", e.ruta, e.estado) }

func ws(base string) string { return "ws" + strings.TrimPrefix(base, "http") }

// dialCon son las opciones de un WebSocket con el token del host.
func dialCon(token string) *websocket.DialOptions {
	if token == "" {
		return nil
	}
	return &websocket.DialOptions{HTTPHeader: http.Header{"Authorization": []string{"Bearer " + token}}}
}

// sinVinculo explica un 401 de un host al que no se le tiene vínculo.
func sinVinculo(err error, host, token string) error {
	var e *errEstado
	if errors.As(err, &e) && e.codigo == http.StatusUnauthorized {
		if token == "" {
			return fmt.Errorf("sin vínculo con %s: en ese host ejecuta «amnesia link create» y pega el código aquí con «amnesia link add»", host)
		}
		return fmt.Errorf("%s rechaza el vínculo (¿revocado?): vuelve a crearlo allí con «amnesia link create»", host)
	}
	return err
}

// ---- Lecturas ----

// Hosts devuelve una copia de la foto de cada host, el propio primero.
func (o *Orquestador) Hosts() []Host {
	o.mu.RLock()
	defer o.mu.RUnlock()
	out := make([]Host, 0, len(o.hosts))
	for _, s := range o.hosts {
		h := s.foto
		h.Tableros = append([]Tablero(nil), h.Tableros...)
		for i := range h.Tableros {
			h.Tableros[i].Tarjetas = append([]httpapi.TarjetaResumen(nil), h.Tableros[i].Tarjetas...)
		}
		h.Sesiones = append([]agente.Sesion(nil), h.Sesiones...)
		h.Workspaces = append([]trabajoapi.WorkspaceDTO{}, h.Workspaces...)
		out = append(out, h)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Propio != out[j].Propio {
			return out[i].Propio
		}
		return out[i].Host < out[j].Host
	})
	return out
}

// Anuncio devuelve el anuncio vigente de un host (para el proxy y despertar).
func (o *Orquestador) Anuncio(host string) (peers.Anuncio, bool) {
	o.mu.RLock()
	defer o.mu.RUnlock()
	s, ok := o.hosts[host]
	if !ok {
		return peers.Anuncio{}, false
	}
	return s.anuncio, true
}

// Suscribir avisa (sin datos) cada vez que cambia algo; el lector relee Hosts.
func (o *Orquestador) Suscribir() (<-chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	o.mu.Lock()
	o.init()
	o.cambios[ch] = struct{}{}
	o.mu.Unlock()
	return ch, func() {
		o.mu.Lock()
		delete(o.cambios, ch)
		o.mu.Unlock()
	}
}

func (o *Orquestador) avisarLocked() {
	for ch := range o.cambios {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}
