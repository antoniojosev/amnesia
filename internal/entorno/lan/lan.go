// Package lan expone la app de un entorno en la red local (E3.4): el teléfono
// o la tablet de la persona llegan al backend que la tarjeta tiene corriendo.
//
// Es un listener aparte del daemon, en la IP de la red local y en un puerto
// propio por entorno. Nunca sirve la API ni la interfaz de amnesia: solo hace de
// proxy inverso hacia el puerto de loopback de la app del entorno. Se entra con
// un token de un solo uso:
//
//   - La primera petición que lo presenta (en «?amnesia_token=…» o en la
//     cabecera X-Amnesia-Token) lo gasta y recibe una sesión: una cookie
//     «amnesia_lan_<puerto>» (HttpOnly) y la cabecera de respuesta
//     X-Amnesia-Sesion, que un cliente sin cookies manda de vuelta en sus
//     peticiones siguientes.
//   - La sesión solo vale desde la IP que gastó el token.
//   - Cualquier otra petición, o un token ya gastado o caducado, responde 401.
//
// Ni el token ni la sesión llegan a la app (se quitan antes de reenviar) y
// ninguno de los dos se escribe en logs.
//
// Quién decide exponer y cuándo se apaga es de quien usa el paquete (ver
// app.RedEntorno): aquí solo hay listeners, tokens y el proxy.
package lan

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"log/slog"
	"net"
	"sort"
	"strconv"
	"sync"
	"time"
)

// Nombres de lo que viaja entre el cliente y el listener.
const (
	// ParamToken es el parámetro de consulta con el token de un uso.
	ParamToken = "amnesia_token"
	// CabeceraToken es la cabecera alternativa con el token (para clientes que
	// no quieren ponerlo en la URL).
	CabeceraToken = "X-Amnesia-Token"
	// CabeceraSesion lleva la sesión: la respuesta que gasta el token la trae y
	// el cliente la devuelve en cada petición si no guarda cookies.
	CabeceraSesion = "X-Amnesia-Sesion"
	// prefijoCookie se completa con el puerto del listener: las cookies no
	// distinguen puertos y dos entornos expuestos no deben pisarse.
	prefijoCookie = "amnesia_lan_"
)

// TTLTokenPorDefecto es lo que vale un token sin gastar.
const TTLTokenPorDefecto = 30 * time.Minute

// maxSesiones acota los dispositivos que un entorno expuesto admite a la vez.
const maxSesiones = 16

// Errores del paquete.
var (
	// ErrNoExpuesto: el entorno no está expuesto en la red local.
	ErrNoExpuesto = errors.New("el entorno no está expuesto en la red local")
	// ErrTokenUsado: no hay token pendiente (ya se usó o caducó); hay que pedir otro.
	ErrTokenUsado = errors.New("el token de esta exposición ya se usó o caducó: pide uno nuevo")
	// ErrCerrado: el gestor ya se cerró (el daemon se apaga).
	ErrCerrado = errors.New("el gestor de la red local está cerrado")
	// ErrDestino: el puerto de destino no es un puerto válido.
	ErrDestino = errors.New("el puerto de la app no es válido")
)

// Estado es cómo está expuesto un entorno.
type Estado struct {
	Activa bool `json:"activa"`
	// IP y Puerto son donde escucha el listener.
	IP     string `json:"ip,omitempty"`
	Puerto int    `json:"puerto,omitempty"`
	// Direccion es la base, sin token: http://<ip>:<puerto>.
	Direccion string `json:"direccion,omitempty"`
	// URL es la dirección con el token de un uso, lista para abrir o para el QR.
	// Vacía si no hay token pendiente (ya se gastó o caducó).
	URL            string    `json:"url,omitempty"`
	TokenPendiente bool      `json:"token_pendiente"`
	TokenCaduca    time.Time `json:"token_caduca,omitzero"`
	// Sesiones son los dispositivos que ya entraron.
	Sesiones int `json:"sesiones"`
	// Destino es el puerto de loopback de la app a la que se llega.
	Destino int       `json:"destino,omitempty"`
	Desde   time.Time `json:"desde,omitzero"`
}

// Gestor administra las exposiciones: una por entorno, identificada por una
// clave opaca para él (tablero/tarjeta). El valor cero sirve: IP por defecto,
// token de 30 minutos, hora real.
type Gestor struct {
	// IP da la dirección en la que escuchar (la de la red local). Nil = IPLAN.
	// Debe ser una IP concreta de red local (ver ValidarIP): nunca 0.0.0.0 ni
	// «::», que abrirían todas las interfaces, ni una IP pública.
	IP func() (string, error)
	// TTLToken es lo que vale un token sin gastar (0 = TTLTokenPorDefecto).
	TTLToken time.Duration
	// Ahora es el reloj (nil = time.Now). Para pruebas.
	Ahora func() time.Time
	// Log es el registro (nil = slog.Default()). Nunca recibe tokens ni sesiones.
	Log *slog.Logger

	mu      sync.Mutex
	exp     map[string]*exposicion
	cerrado bool
}

func (g *Gestor) ahora() time.Time {
	if g.Ahora != nil {
		return g.Ahora()
	}
	return time.Now()
}

func (g *Gestor) ttl() time.Duration {
	if g.TTLToken > 0 {
		return g.TTLToken
	}
	return TTLTokenPorDefecto
}

func (g *Gestor) log() *slog.Logger {
	if g.Log != nil {
		return g.Log
	}
	return slog.Default()
}

// Exponer pone la app de loopback:destino en la red local para esa clave y deja
// un token nuevo sin gastar. Si ya estaba expuesta, no abre otro listener: pone
// un token nuevo (el anterior, si seguía sin gastar, deja de valer), conserva
// las sesiones y apunta al destino indicado.
func (g *Gestor) Exponer(clave string, destino int) (Estado, error) {
	if destino < 1 || destino > 65535 {
		return Estado{}, ErrDestino
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.cerrado {
		return Estado{}, ErrCerrado
	}
	if e := g.exp[clave]; e != nil {
		e.renovar(destino)
		return e.estado(), nil
	}
	ip, err := g.direccion()
	if err != nil {
		return Estado{}, err
	}
	e, err := abrir(g, clave, ip, destino)
	if err != nil {
		return Estado{}, err
	}
	if g.exp == nil {
		g.exp = map[string]*exposicion{}
	}
	g.exp[clave] = e
	g.log().Info("entorno expuesto en la red local", "entorno", clave, "ip", ip, "puerto", e.puerto)
	return e.estado(), nil
}

// direccion es la IP de escucha, validada.
func (g *Gestor) direccion() (string, error) {
	f := g.IP
	if f == nil {
		f = IPLAN
	}
	ip, err := f()
	if err != nil {
		return "", err
	}
	return ValidarIP(ip)
}

// Estado dice cómo está expuesta la clave (Activa=false si no lo está).
func (g *Gestor) Estado(clave string) Estado {
	g.mu.Lock()
	e := g.exp[clave]
	g.mu.Unlock()
	if e == nil {
		return Estado{}
	}
	return e.estado()
}

// Claves son las claves de las exposiciones activas.
func (g *Gestor) Claves() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	cs := make([]string, 0, len(g.exp))
	for k := range g.exp {
		cs = append(cs, k)
	}
	sort.Strings(cs)
	return cs
}

// QR devuelve el PNG con el QR de la URL con token. ErrNoExpuesto si la clave no
// está expuesta; ErrTokenUsado si no queda token pendiente.
func (g *Gestor) QR(clave string) ([]byte, error) {
	st := g.Estado(clave)
	if !st.Activa {
		return nil, ErrNoExpuesto
	}
	if st.URL == "" {
		return nil, ErrTokenUsado
	}
	return QRPNG(st.URL)
}

// Apagar cierra la exposición de la clave: el listener se cierra, las
// conexiones abiertas se cortan y las sesiones dejan de valer. Es idempotente.
func (g *Gestor) Apagar(clave string) {
	g.mu.Lock()
	e := g.exp[clave]
	delete(g.exp, clave)
	g.mu.Unlock()
	if e != nil {
		e.cerrar()
		g.log().Info("entorno retirado de la red local", "entorno", clave)
	}
}

// Cerrar apaga todas las exposiciones y no admite más.
func (g *Gestor) Cerrar() {
	g.mu.Lock()
	g.cerrado = true
	todas := g.exp
	g.exp = nil
	g.mu.Unlock()
	for _, e := range todas {
		e.cerrar()
	}
}

// token y sesión: 256 bits al azar.
func aleatorio() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic("lan: sin fuente de aleatoriedad: " + err.Error())
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// urlBase es http://<ip>:<puerto> con IPv6 entre corchetes.
func urlBase(ip string, puerto int) string {
	return "http://" + net.JoinHostPort(ip, strconv.Itoa(puerto))
}
