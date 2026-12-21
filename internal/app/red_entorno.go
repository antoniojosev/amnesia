package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/entorno/lan"
	"github.com/antoniojosev/amnesia/internal/hub"
)

// Errores de la exposición en la red local (E3.4). La capa HTTP los traduce a códigos.
var (
	// ErrRedNoPermitida: exponer en la red local exige permitir_red: true.
	ErrRedNoPermitida = errors.New("exponer el entorno en la red local no está permitido")
	// ErrRedSinApp: el entorno no tiene una app en marcha que exponer.
	ErrRedSinApp = errors.New("el entorno no tiene una app en marcha que exponer")
	// ErrRedNoDisponible: no hay dónde escuchar (sin IP de red local, o el puerto
	// no se pudo abrir). El mensaje dice por qué.
	ErrRedNoDisponible = errors.New("no se puede exponer el entorno en la red local")
	// ErrRedNoActiva: el entorno no está expuesto.
	ErrRedNoActiva = errors.New("el entorno no está expuesto en la red local")
	// ErrRedTokenUsado: el token de la exposición ya se usó o caducó.
	ErrRedTokenUsado = errors.New("el token ya se usó o caducó")
)

// RedEntorno expone en la red local la app que corre en el entorno de una
// tarjeta (E3.4): para llegar al backend desde la app del teléfono, por ejemplo.
//
// Seguridad: solo con permitir_red: true en la configuración del daemon. La
// exposición no es la del daemon: es un listener propio por entorno en la IP de
// la red local, que no sirve la API ni la interfaz de amnesia y solo hace de
// proxy hacia el puerto de la app, con un token de un solo uso (ver
// entorno/lan). Se apaga con el entorno (down, destroy) y con el daemon. La
// petición no aporta direcciones ni puertos: el destino sale del entorno de la
// tarjeta, y nunca puede ser el puerto del propio daemon. El token solo lo
// devuelven POST y GET …/entorno/red; no está en la proyección del entorno,
// que no lo lleva, ni en logs.
type RedEntorno struct {
	// Trabajo da tarjetas y el entorno de cada una.
	Trabajo *Trabajo
	// Gestor abre los listeners. Nil = este daemon no expone nada.
	Gestor *lan.Gestor
	// Permitida es permitir_red de la configuración del daemon.
	Permitida bool
	// Log es el registro (nil = slog.Default()).
	Log *slog.Logger
	// PlazoBarrido es lo que BarrerHuerfanas espera a leer el entorno de cada
	// exposición (0 = plazoBarridoRed).
	PlazoBarrido time.Duration
}

// plazoBarridoRed acota la lectura del entorno de una exposición en el barrido:
// un descubrimiento colgado no debe dejar tomado el cerrojo del barrido de limpieza.
const plazoBarridoRed = 5 * time.Second

// RespuestaRed es la respuesta de GET, POST y DELETE …/entorno/red.
type RespuestaRed struct {
	// Permitida: permitir_red está activo en este daemon.
	Permitida bool `json:"permitida"`
	// Estado de la exposición. URL lleva el token de un uso mientras no se gaste:
	// es lo que se abre o se escanea en el dispositivo.
	lan.Estado
	// Motivo explica en una frase por qué no se puede exponer, y Ayuda cómo arreglarlo.
	Motivo string `json:"motivo,omitempty"`
	Ayuda  string `json:"ayuda,omitempty"`
	// QR es la ruta de la API que da el PNG con el QR de URL (la pone la capa HTTP).
	QR string `json:"qr,omitempty"`
	// Avisos son cosas del host que la persona debe saber (red virtual de WSL2).
	Avisos []string `json:"avisos,omitempty"`
}

const ayudaPermitirRed = "Pon `allow_network: true` en ~/.amnesia/config.yaml y reinicia el daemon. " +
	"Con eso se puede exponer la app de un entorno en tu red local; la interfaz y la API de amnesia siguen solo en loopback."

func (s *RedEntorno) log() *slog.Logger {
	if s.Log != nil {
		return s.Log
	}
	return slog.Default()
}

func (s *RedEntorno) disponible() bool { return s != nil && s.Gestor != nil }

// tarjetaDeRed valida la tarjeta y da la clave de su exposición.
func (s *RedEntorno) tarjetaDeRed(tablero, tarjeta string) (string, error) {
	tj, err := s.Trabajo.Svc.Tarjeta(tablero, tarjeta)
	if err != nil {
		return "", err
	}
	return claveEntorno(tablero, tj.ID), nil
}

// base arma la respuesta con lo que se sabe sin tocar nada.
func (s *RedEntorno) base(clave string) RespuestaRed {
	r := RespuestaRed{Permitida: s.Permitida}
	if s.disponible() {
		r.Estado = s.Gestor.Estado(clave)
	}
	switch {
	case !s.disponible():
		r.Motivo = "este daemon no puede exponer entornos en la red local"
	case !s.Permitida:
		r.Motivo = "exponer en la red local está apagado: falta allow_network en la configuración del daemon"
		r.Ayuda = ayudaPermitirRed
	}
	if r.Activa && os.Getenv("WSL_DISTRO_NAME") != "" {
		r.Avisos = append(r.Avisos, "En WSL2 con red NAT la IP es la de una red virtual a la que otros dispositivos no llegan: "+
			"activa «mirrored networking» en .wslconfig o reenvía el puerto desde Windows.")
	}
	return r
}

// Estado dice si el entorno de la tarjeta está expuesto y, si lo está, dónde y
// con qué URL (con el token de un uso, mientras no se haya gastado).
func (s *RedEntorno) Estado(_ context.Context, tablero, tarjeta string) (RespuestaRed, error) {
	clave, err := s.tarjetaDeRed(tablero, tarjeta)
	if err != nil {
		return RespuestaRed{}, err
	}
	return s.base(clave), nil
}

// Exponer pone la app del entorno en la red local y deja un token nuevo de un
// uso. Con la exposición ya activa, no abre otra: renueva el token (otro
// dispositivo puede entrar) y sigue el puerto actual de la app.
func (s *RedEntorno) Exponer(ctx context.Context, tablero, tarjeta string) (RespuestaRed, error) {
	clave, err := s.tarjetaDeRed(tablero, tarjeta)
	if err != nil {
		return RespuestaRed{}, err
	}
	r := s.base(clave)
	if !s.disponible() {
		return r, fmt.Errorf("%w: %s", ErrRedNoDisponible, r.Motivo)
	}
	if !s.Permitida {
		return r, fmt.Errorf("%w: %s", ErrRedNoPermitida, r.Motivo)
	}
	// Comprobar que hay app y abrir el listener es una sola decisión: con el
	// cerrojo del ciclo de vida del entorno, un down no puede terminar entre la
	// lectura y la apertura (AlApagar correría antes de que exista la exposición
	// y esta quedaría abierta apuntando a un puerto muerto). Un down que llegue
	// después espera, y su AlApagar cierra lo que se abrió.
	if s.Trabajo.Entornos != nil {
		defer s.Trabajo.Entornos.bloquear(clave)()
	}
	en, err := s.Trabajo.EntornoTarjeta(ctx, tablero, tarjeta)
	if err != nil {
		return r, err
	}
	if en.App == nil || en.App.Puerto <= 0 {
		r.Motivo = "no hay una app en marcha en el entorno de esta tarjeta"
		r.Ayuda = "Levanta el entorno (up) o arranca la app en una terminal de la tarjeta, y vuelve a exponerlo."
		return r, fmt.Errorf("%w: %s", ErrRedSinApp, r.Motivo)
	}
	if en.App.Puerto == s.puertoDaemon() {
		r.Motivo = "el puerto de la app es el del propio daemon de amnesia: no se expone"
		return r, fmt.Errorf("%w: %s", ErrRedSinApp, r.Motivo)
	}
	st, err := s.Gestor.Exponer(clave, en.App.Puerto)
	if err != nil {
		r.Motivo = err.Error()
		if errors.Is(err, lan.ErrSinIP) {
			r.Ayuda = "Conecta el equipo a una red local o fija la IP con `ip_red` en ~/.amnesia/config.yaml."
		}
		if errors.Is(err, lan.ErrIPNoLocal) {
			r.Ayuda = "Pon en `ip_red` (~/.amnesia/config.yaml) una IP de tu red local, no una pública."
		}
		return r, fmt.Errorf("%w: %w", ErrRedNoDisponible, err)
	}
	s.log().Info("exposición del entorno en la red local", "tarjeta", tarjeta, "ip", st.IP, "puerto", st.Puerto)
	return s.base(clave), nil
}

// Retirar cierra la exposición del entorno. Es idempotente: sin exposición
// responde como Estado.
//
// Actúa por clave aunque la tarjeta ya no exista: una exposición que quedó
// huérfana (la tarjeta o el tablero desaparecieron con ella abierta) se puede
// cerrar igual, en vez de quedar abierta hasta reiniciar el daemon.
func (s *RedEntorno) Retirar(_ context.Context, tablero, tarjeta string) (RespuestaRed, error) {
	clave, err := s.tarjetaDeRed(tablero, tarjeta)
	if err != nil {
		huerfana := s.disponible() && s.Gestor.Estado(claveEntorno(tablero, tarjeta)).Activa
		if !huerfana || !tarjetaDesaparecida(err) {
			return RespuestaRed{}, err
		}
		clave = claveEntorno(tablero, tarjeta)
	}
	if s.disponible() {
		s.Gestor.Apagar(clave)
	}
	return s.base(clave), nil
}

// QR devuelve el PNG con el QR de la URL con token. ErrRedNoActiva si no está
// expuesto; ErrRedTokenUsado si el token ya se gastó o caducó (se pide otro con
// Exponer).
func (s *RedEntorno) QR(_ context.Context, tablero, tarjeta string) ([]byte, error) {
	clave, err := s.tarjetaDeRed(tablero, tarjeta)
	if err != nil {
		return nil, err
	}
	if !s.disponible() {
		return nil, ErrRedNoActiva
	}
	b, err := s.Gestor.QR(clave)
	switch {
	case errors.Is(err, lan.ErrNoExpuesto):
		return nil, ErrRedNoActiva
	case errors.Is(err, lan.ErrTokenUsado):
		return nil, fmt.Errorf("%w: pide uno nuevo con POST …/entorno/red", ErrRedTokenUsado)
	case err != nil:
		return nil, err
	}
	return b, nil
}

// Apagar cierra la exposición de la tarjeta sin validar nada: es lo que hace el
// entorno al apagarse (Entornos.AlApagar).
func (s *RedEntorno) Apagar(tablero, tarjeta string) {
	if s.disponible() {
		s.Gestor.Apagar(claveEntorno(tablero, tarjeta))
	}
}

// tarjetaDesaparecida dice si el error es que la tarjeta o su tablero ya no existen.
func tarjetaDesaparecida(err error) bool {
	return errors.Is(err, domain.ErrTarjetaNoExiste) || errors.Is(err, hub.ErrTableroNoExiste)
}

// BarrerHuerfanas cierra las exposiciones cuyo entorno ya no existe: la tarjeta
// o el tablero desaparecieron, o ya no queda ninguna app que exponer (el entorno
// se apagó por un camino que no pasó por Entornos.apagar, como el barrido de
// huérfanos de Docker). Es la red de seguridad de «se apaga con el entorno».
//
// Decide con el mismo criterio que Exponer: el entorno vivo (EntornoTarjeta, que
// incluye lo observado), no el estado guardado. Así una app que la persona
// arrancó a mano en una terminal de la tarjeta, expuesta tras un down o un
// destroy, no se retira al minuto aunque el estado guardado diga «apagado» o
// «vacio». Un fallo al leer el entorno (el error de la tarjeta o un descubrimiento
// que no respondió, que Trabajo.observar deja en los avisos) no cierra nada: no
// saber no es que no haya app. Devuelve cuántas cerró.
func (s *RedEntorno) BarrerHuerfanas() int {
	if !s.disponible() {
		return 0
	}
	n := 0
	for _, clave := range s.Gestor.Claves() {
		if s.barrerUna(clave) {
			n++
		}
	}
	return n
}

// barrerUna decide y cierra la exposición de una clave. Lo hace con el cerrojo
// del ciclo de vida de la tarjeta, como Exponer: sin él, el barrido podría ver
// «sin app», la persona arrancarla y renovar el token (Exponer responde 200), y
// el barrido cerrar justo después. Si el cerrojo está tomado (un up, un down o un
// Exponer en curso) no espera —un up puede tardar minutos y el barrido de
// limpieza va en serie—: lo deja para la ronda siguiente.
func (s *RedEntorno) barrerUna(clave string) bool {
	tablero, tarjeta, ok := strings.Cut(clave, "/")
	if !ok {
		return false
	}
	if s.Trabajo.Entornos != nil {
		suelta, libre := s.Trabajo.Entornos.intentarBloquear(clave)
		if !libre {
			return false
		}
		defer suelta()
	}
	// Con el cerrojo, vuelve a mirar: puede haberse cerrado mientras se esperaba.
	if !s.Gestor.Estado(clave).Activa {
		return false
	}
	plazo := s.PlazoBarrido
	if plazo <= 0 {
		plazo = plazoBarridoRed
	}
	ctx, cancelar := context.WithTimeout(context.Background(), plazo)
	defer cancelar()
	en, err := s.Trabajo.EntornoTarjeta(ctx, tablero, tarjeta)
	switch {
	case err != nil && !tarjetaDesaparecida(err):
		return false
	case err == nil && en.App != nil && en.App.Puerto > 0:
		return false
	case err == nil && observacionFallida(en.Avisos):
		return false
	}
	s.Gestor.Apagar(clave)
	s.log().Info("exposición en la red local sin entorno: retirada", "entorno", clave)
	return true
}

// RedDe es la proyección para GET …/entorno: si está expuesto y dónde, sin token.
// Nil si no lo está. No toca nada: es lo que hay en memoria.
func (s *RedEntorno) RedDe(tablero, tarjeta string) *domain.RedEntorno {
	if !s.disponible() {
		return nil
	}
	st := s.Gestor.Estado(claveEntorno(tablero, tarjeta))
	if !st.Activa {
		return nil
	}
	return &domain.RedEntorno{Activa: true, Direccion: st.Direccion}
}

// Cerrar apaga todas las exposiciones (el daemon se apaga).
func (s *RedEntorno) Cerrar() {
	if s.disponible() {
		s.Gestor.Cerrar()
	}
}

// puertoDaemon es el puerto en el que escucha el daemon (0 si no se sabe).
func (s *RedEntorno) puertoDaemon() int {
	u, err := url.Parse(s.Trabajo.URLDaemon)
	if err != nil {
		return 0
	}
	p, _ := strconv.Atoi(u.Port())
	return p
}
