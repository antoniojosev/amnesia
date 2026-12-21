package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/antoniojosev/amnesia/internal/adapters/docker"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/entorno/correo"
	"github.com/antoniojosev/amnesia/internal/integraciones"
)

// Errores del atrapa-correos del entorno (E3.5). La capa HTTP los traduce a códigos.
var (
	// ErrCorreoNoDisponible: no se puede tener atrapa-correos en este host (sin
	// Docker, con el daemon parado). El mensaje dice por qué.
	ErrCorreoNoDisponible = errors.New("el atrapa-correos no está disponible")
	// ErrCorreoArranque: Docker está, pero el atrapa-correos no arrancó (la
	// imagen no se pudo descargar, no respondió a tiempo).
	ErrCorreoArranque = errors.New("el atrapa-correos no arrancó")
	// ErrCorreoNoActivo: el entorno no tiene atrapa-correos en marcha.
	ErrCorreoNoActivo = errors.New("el entorno no tiene el atrapa-correos en marcha")
	// ErrCorreoPeticion: la petición a la bandeja no está permitida.
	ErrCorreoPeticion = correo.ErrNoPermitida
	// ErrCorreoBandeja: el atrapa-correos no respondió.
	ErrCorreoBandeja = correo.ErrBandeja
)

// Tiempos por defecto del atrapa-correos.
const (
	// plazoCorreo es lo más que dura levantarlo: la primera vez incluye descargar
	// la imagen.
	plazoCorreo = 3 * time.Minute
	// esperaCorreo es lo más que se espera a que Mailpit responda tras arrancar.
	esperaCorreo = 15 * time.Second
	// plazoRetirar es lo más que dura quitar el contenedor.
	plazoRetirar = 30 * time.Second
	// pasoCorreo es cada cuánto se pregunta si Mailpit ya responde.
	pasoCorreo = 100 * time.Millisecond
)

const ayudaSinDocker = "El atrapa-correos corre en un contenedor de Mailpit: instala Docker (https://docs.docker.com/get-docker/) " +
	"y comprueba que `docker version` responde. Sin él, el entorno funciona igual pero su correo no se atrapa."

const avisoEntornoCorriendo = "El entorno ya está en marcha y no recibe SMTP_HOST ni SMTP_PORT hasta que lo apagues (down) y " +
	"lo arranques de nuevo (up): up no relanza lo que ya corre. La activación se recuerda hasta destroy o DELETE."

const ayudaActivar = "Actívalo con POST …/entorno/correo, o pon `integraciones.correo: { activo: true }` en config.yaml " +
	"(o en el archivo del workspace) para que cada entorno lo arranque."

// CorreoEntorno es el atrapa-correos de los entornos (E3.5): un contenedor de
// Mailpit por tarjeta que recibe el correo que la app del entorno envía por SMTP
// y lo guarda para mirarlo desde amnesia, sin entregárselo a nadie.
//
// Cuándo arranca: con cada entorno que amnesia lanza si la configuración
// integraciones.correo.activo lo pide, o cuando se pide con Activar
// (POST …/entorno/correo). El entorno recibe SMTP_HOST y SMTP_PORT, y esas
// variables mandan sobre las del .env del workspace: así un SMTP real que esté
// en los secretos no recibe el correo de prueba por accidente.
//
// Cuándo se apaga: con el entorno (down o destroy), con DELETE …/entorno/correo,
// o cuando el barrido de limpieza ve que la tarjeta ya no existe. No se apaga
// con el daemon: sigue en marcha y el daemon siguiente lo readopta.
//
// Activación por entorno (POST): se recuerda a través de down, para que el up
// siguiente lo levante y le inyecte SMTP_*; se olvida con destroy, con DELETE y
// cuando el barrido ve que la tarjeta ya no existe. Solo vive en la memoria del
// daemon: tras reiniciarlo, un entorno apagado vuelve a arrancar sin atrapa-correos
// salvo que integraciones.correo.activo lo pida.
//
// De quién es cada contenedor: el nombre lleva una huella de workspace, tablero y
// tarjeta, y las etiquetas llevan el workspace. Varios daemons (o usuarios) que
// comparten un motor Docker no se pisan: el barrido solo toca los contenedores de
// los workspaces cargados en este daemon (como el de proyectos de Compose).
//
// Qué hace que nadie real lo reciba: Mailpit solo guarda lo que le llega, sin
// relay configurado, y sus puertos solo se publican en 127.0.0.1 (ver
// adapters/docker). La bandeja que amnesia expone es un proxy a su API con una
// lista cerrada de peticiones (entorno/correo): no deja liberar un mensaje a un
// SMTP real ni enviar. Mailpit exige una contraseña aleatoria que solo conoce el
// daemon, así que ni una página web con DNS rebinding contra el puerto de
// loopback lee la bandeja.
//
// Sin Docker, o si falla, el entorno arranca igual sin atrapa-correos y la API
// dice por qué. Seguridad: el contenido de los correos solo pasa por la bandeja;
// nunca se escribe en logs.
type CorreoEntorno struct {
	// Trabajo da tarjetas y workspaces.
	Trabajo *Trabajo
	// Docker maneja el contenedor. Nil = este daemon no trae Docker.
	Docker docker.Correo
	// Config da la configuración efectiva de integraciones de un workspace.
	Config func(workspace string) (integraciones.Config, error)
	// Cliente hace las peticiones a Mailpit (nil = uno propio, sin proxy ni
	// redirecciones). Es para pruebas.
	Cliente *http.Client
	// Plazo acota levantar el atrapa-correos (0 = 3 minutos), Espera acota esperar
	// a que Mailpit responda (0 = 15 s) y PlazoQuitar acota quitar el contenedor
	// (0 = 30 s).
	Plazo, Espera, PlazoQuitar time.Duration
	// Log es el registro (nil = slog.Default()).
	Log *slog.Logger

	mu      sync.Mutex
	activos map[string]docker.SidecarCorreo // por clave tablero/tarjeta
	deseado map[string]bool                 // activado a mano (POST): sobrevive a down
	fallos  map[string]string               // último motivo por el que no arrancó
	cerrojo map[string]*sync.Mutex
}

// RespuestaCorreo es la respuesta de GET, POST y DELETE …/entorno/correo.
type RespuestaCorreo struct {
	// Disponible: este host puede tener atrapa-correos (hay Docker).
	Disponible bool `json:"disponible"`
	// Activo: el atrapa-correos de este entorno está en marcha.
	Activo bool `json:"activo"`
	// Configurado: la configuración hace que cada entorno lo arranque.
	Configurado bool `json:"configurado"`
	// Motivo explica en una frase por qué no está disponible o activo, y Ayuda
	// cómo arreglarlo.
	Motivo string `json:"motivo,omitempty"`
	Ayuda  string `json:"ayuda,omitempty"`
	// Aviso es algo que la persona debe saber aunque todo haya ido bien (hoy: el
	// entorno ya corre y no recibirá SMTP_* hasta el siguiente up).
	Aviso string `json:"aviso,omitempty"`
	// Imagen es la de Mailpit con la que se arranca.
	Imagen string `json:"imagen"`
	// SMTPHost y SMTPPuerto son adonde la app envía el correo; Variables, las que
	// recibe el entorno al lanzarse con él.
	SMTPHost   string            `json:"smtp_host,omitempty"`
	SMTPPuerto int               `json:"smtp_puerto,omitempty"`
	Variables  map[string]string `json:"variables,omitempty"`
	// API es la ruta de la API de amnesia que hace de proxy a la API de Mailpit
	// (la pone la capa HTTP); sobre ella valen /messages, /message/{id}, /search…
	API string `json:"api,omitempty"`
}

func (s *CorreoEntorno) log() *slog.Logger {
	if s.Log != nil {
		return s.Log
	}
	return slog.Default()
}

func (s *CorreoEntorno) disponible() bool { return s != nil && s.Docker != nil }

func (s *CorreoEntorno) plazo() time.Duration {
	if s.Plazo > 0 {
		return s.Plazo
	}
	return plazoCorreo
}

func (s *CorreoEntorno) espera() time.Duration {
	if s.Espera > 0 {
		return s.Espera
	}
	return esperaCorreo
}

func (s *CorreoEntorno) plazoRetirar() time.Duration {
	if s.PlazoQuitar > 0 {
		return s.PlazoQuitar
	}
	return plazoRetirar
}

func (s *CorreoEntorno) config(ws string) integraciones.Config {
	if s.Config == nil || ws == "" {
		return integraciones.Config{}
	}
	cfg, err := s.Config(ws)
	if err != nil {
		return integraciones.Config{}
	}
	return cfg
}

func (s *CorreoEntorno) imagen(cfg integraciones.Config) string {
	if cfg.Correo.Imagen != "" {
		return cfg.Correo.Imagen
	}
	return docker.ImagenCorreo
}

// NombreCorreo da el nombre del contenedor de una tarjeta: legible, siempre
// válido para Docker y único por workspace, tablero y tarjeta (lleva una huella
// de los tres: «a-b» + «c» y «a» + «b-c» no comparten nombre, y dos workspaces
// con el mismo id de tablero tampoco). Como nivel.NombreProyecto para Compose,
// el workspace es parte del nombre: un motor Docker compartido por varios amnesia
// no mezcla sus atrapa-correos.
func NombreCorreo(workspace, tablero, tarjeta string) string {
	corto := func(s string) string {
		if len(s) > 30 {
			return s[:30]
		}
		return s
	}
	h := sha256.Sum256([]byte(workspace + "\x00" + tablero + "\x00" + tarjeta))
	return "amnesia-correo-" + corto(carpetaSegura(workspace)) + "-" + corto(carpetaSegura(tablero)) + "-" +
		strings.ToLower(corto(carpetaSegura(tarjeta))) + "-" + hex.EncodeToString(h[:3])
}

// bloquear serializa levantar y quitar el atrapa-correos de una tarjeta.
func (s *CorreoEntorno) bloquear(clave string) func() {
	s.mu.Lock()
	if s.cerrojo == nil {
		s.cerrojo = map[string]*sync.Mutex{}
	}
	l := s.cerrojo[clave]
	if l == nil {
		l = &sync.Mutex{}
		s.cerrojo[clave] = l
	}
	s.mu.Unlock()
	l.Lock()
	return l.Unlock
}

func (s *CorreoEntorno) activo(clave string) (docker.SidecarCorreo, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sc, ok := s.activos[clave]
	return sc, ok
}

func (s *CorreoEntorno) recordar(clave string, sc docker.SidecarCorreo) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.activos == nil {
		s.activos = map[string]docker.SidecarCorreo{}
	}
	s.activos[clave] = sc
	delete(s.fallos, clave)
}

func (s *CorreoEntorno) olvidar(clave string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.activos, clave)
}

// desear anota que la persona pidió el atrapa-correos de esa tarjeta (POST): el
// siguiente up lo levanta aunque la configuración no lo pida.
func (s *CorreoEntorno) desear(clave string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.deseado == nil {
		s.deseado = map[string]bool{}
	}
	s.deseado[clave] = true
}

func (s *CorreoEntorno) desea(clave string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.deseado[clave]
}

// Olvidar suelta lo que el daemon recuerda de la tarjeta: la activación a mano y
// el último motivo de fallo. Lo llama destroy (Entornos.AlDestruir); no toca el
// contenedor (down y destroy ya lo quitan con Apagar).
func (s *CorreoEntorno) Olvidar(tablero, tarjeta string) {
	if s == nil {
		return
	}
	clave := claveEntorno(tablero, tarjeta)
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.deseado, clave)
	delete(s.fallos, clave)
}

func (s *CorreoEntorno) anotarFallo(clave, texto string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fallos == nil {
		s.fallos = map[string]string{}
	}
	if texto == "" {
		delete(s.fallos, clave)
		return
	}
	s.fallos[clave] = texto
}

func (s *CorreoEntorno) fallo(clave string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.fallos[clave]
}

func (s *CorreoEntorno) bandeja(sc docker.SidecarCorreo) correo.Bandeja {
	return correo.Bandeja{Puerto: sc.HTTP, Credencial: sc.Credencial, Cliente: s.Cliente}
}

// motivoSinDocker da la frase que explica por qué no hay Docker.
func motivoSinDocker(err error) string {
	if m := docker.Motivo(err); m != "" {
		return m
	}
	return err.Error()
}

// asegurar deja en marcha el atrapa-correos de la tarjeta (adoptando el que ya
// esté) y espera a que Mailpit responda. Si no responde lo quita: no deja un
// contenedor que nadie puede usar.
func (s *CorreoEntorno) asegurar(ctx context.Context, tablero, ws, tarjeta string, cfg integraciones.Config) (docker.SidecarCorreo, error) {
	if !s.disponible() {
		return docker.SidecarCorreo{}, fmt.Errorf("%w: este daemon no trae Docker", ErrCorreoNoDisponible)
	}
	clave := claveEntorno(tablero, tarjeta)
	defer s.bloquear(clave)()
	ctx, cancelar := context.WithTimeout(ctx, s.plazo())
	defer cancelar()
	if err := s.Docker.DockerDisponible(ctx); err != nil {
		return docker.SidecarCorreo{}, fmt.Errorf("%w: %s", ErrCorreoNoDisponible, motivoSinDocker(err))
	}
	nombre := NombreCorreo(ws, tablero, tarjeta)
	sc, err := s.Docker.LevantarCorreo(ctx, docker.OrdenCorreo{Nombre: nombre, Imagen: s.imagen(cfg), Entorno: clave, Workspace: ws})
	if err != nil {
		if errors.Is(err, docker.ErrNoDisponible) {
			return docker.SidecarCorreo{}, fmt.Errorf("%w: %s", ErrCorreoNoDisponible, motivoSinDocker(err))
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return docker.SidecarCorreo{}, fmt.Errorf("%w: tardó más de %s (¿se está descargando la imagen %s?)", ErrCorreoArranque, s.plazo(), s.imagen(cfg))
		}
		return docker.SidecarCorreo{}, fmt.Errorf("%w: %v", ErrCorreoArranque, err)
	}
	if err := s.esperarListo(ctx, sc); err != nil {
		s.quitarSinPlazo(nombre)
		s.olvidar(clave)
		return docker.SidecarCorreo{}, fmt.Errorf("%w: Mailpit no respondió: %v", ErrCorreoArranque, err)
	}
	s.recordar(clave, sc)
	return sc, nil
}

// esperarListo sondea la API de Mailpit hasta que responde o se agota la espera.
func (s *CorreoEntorno) esperarListo(ctx context.Context, sc docker.SidecarCorreo) error {
	ctx, cancelar := context.WithTimeout(ctx, s.espera())
	defer cancelar()
	var ultimo error
	for {
		if ultimo = s.bandeja(sc).Lista(ctx); ultimo == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return ultimo
		case <-time.After(pasoCorreo):
		}
	}
}

// quitarSinPlazo quita el contenedor con un plazo propio (el contexto de quien
// llama puede estar vencido).
func (s *CorreoEntorno) quitarSinPlazo(nombre string) {
	ctx, cancelar := context.WithTimeout(context.Background(), s.plazoRetirar())
	defer cancelar()
	if err := s.Docker.QuitarCorreo(ctx, nombre); err != nil {
		s.log().Warn("no se pudo quitar el atrapa-correos", "contenedor", nombre, "err", err)
	}
}

// Variables son las variables que el entorno recibe al lanzarlo: SMTP_HOST y
// SMTP_PORT del atrapa-correos de su tarjeta. Devuelve nil, sin error, si no
// toca tener atrapa-correos (no está configurado ni se activó) y si falla: un
// fallo del atrapa-correos nunca impide arrancar el entorno; el motivo queda
// anotado para GET …/entorno/correo y en el registro.
func (s *CorreoEntorno) Variables(ctx context.Context, tablero string, pl plan) map[string]string {
	if s == nil {
		return nil
	}
	clave := claveEntorno(tablero, pl.tj.ID)
	cfg := s.config(pl.ws.Nombre)
	_, conocido := s.activo(clave)
	if !cfg.ArrancaCorreoConElEntorno() && !conocido && !s.desea(clave) {
		return nil
	}
	sc, err := s.asegurar(ctx, tablero, pl.ws.Nombre, pl.tj.ID, cfg)
	if err != nil {
		s.anotarFallo(clave, err.Error())
		s.log().Warn("el entorno arranca sin atrapa-correos", "slug", pl.slug, "err", err)
		return nil
	}
	return correo.Variables(sc.SMTP)
}

// conCorreo añade a env (puede ser nil) SMTP_HOST y SMTP_PORT del atrapa-correos
// de la tarjeta, si lo hay. Mandan sobre lo que ya hubiera: se aplica antes de
// los secretos, que no pisan lo que amnesia fija, y así un SMTP real del .env no
// recibe el correo de prueba.
func (e *Entornos) conCorreo(ctx context.Context, tablero string, pl plan, env map[string]string) map[string]string {
	if e.Correo == nil {
		return env
	}
	vars := e.Correo.Variables(ctx, tablero, pl)
	if len(vars) == 0 {
		return env
	}
	if env == nil {
		env = map[string]string{}
	}
	for k, v := range vars {
		env[k] = v
	}
	return env
}

// tarjetaDeCorreo valida la tarjeta y da su workspace. Sin workspace cargado en
// este daemon (ErrSinWorkspace) no hay atrapa-correos que dar ni que tocar: el
// nombre del contenedor y su pertenencia dependen de él.
func (s *CorreoEntorno) tarjetaDeCorreo(tablero, tarjeta string) (id, ws string, err error) {
	tj, err := s.Trabajo.Svc.Tarjeta(tablero, tarjeta)
	if err != nil {
		return "", "", err
	}
	w, ok := s.Trabajo.Workspace(tablero)
	if !ok {
		return "", "", fmt.Errorf("%w: %s", ErrSinWorkspace, tablero)
	}
	return tj.ID, w.Nombre, nil
}

// respuesta arma la respuesta con lo que se sabe sin tocar Docker.
func (s *CorreoEntorno) respuesta(clave string, cfg integraciones.Config) RespuestaCorreo {
	r := RespuestaCorreo{Configurado: cfg.ArrancaCorreoConElEntorno(), Imagen: s.imagen(cfg)}
	if sc, ok := s.activo(clave); ok {
		r.Activo = true
		r.SMTPHost, r.SMTPPuerto = correo.Host, sc.SMTP
		r.Variables = correo.Variables(sc.SMTP)
	}
	return r
}

// Estado dice si el entorno de la tarjeta tiene atrapa-correos y dónde. Pregunta
// a Docker (y readopta el que un daemon anterior dejó en marcha): GET
// …/entorno no pasa por aquí, usa CorreoDe.
func (s *CorreoEntorno) Estado(ctx context.Context, tablero, tarjeta string) (RespuestaCorreo, error) {
	id, ws, err := s.tarjetaDeCorreo(tablero, tarjeta)
	if err != nil {
		return RespuestaCorreo{}, err
	}
	clave := claveEntorno(tablero, id)
	cfg := s.config(ws)
	if !s.disponible() {
		r := s.respuesta(clave, cfg)
		r.Motivo, r.Ayuda = "este daemon no trae Docker, que el atrapa-correos necesita", ayudaSinDocker
		return r, nil
	}
	ctx, cancelar := context.WithTimeout(ctx, s.plazoRetirar())
	defer cancelar()
	if err := s.Docker.DockerDisponible(ctx); err != nil {
		s.olvidar(clave)
		r := s.respuesta(clave, cfg)
		r.Motivo, r.Ayuda = motivoSinDocker(err), ayudaSinDocker
		return r, nil
	}
	sc, ok, err := s.Docker.BuscarCorreo(ctx, NombreCorreo(ws, tablero, id))
	if err != nil {
		return s.respuesta(clave, cfg), fmt.Errorf("%w: %v", ErrCorreoNoDisponible, err)
	}
	if ok {
		s.recordar(clave, sc)
	} else {
		s.olvidar(clave)
	}
	r := s.respuesta(clave, cfg)
	r.Disponible = true
	if !r.Activo {
		r.Motivo, r.Ayuda = "el atrapa-correos no está en marcha en este entorno", ayudaActivar
		if f := s.fallo(clave); f != "" {
			r.Motivo = "no arrancó con el entorno: " + f
		}
	}
	return r, nil
}

// Activar arranca el atrapa-correos del entorno (idempotente: con el atrapa-correos
// en marcha lo adopta) y recuerda la activación para los up siguientes, también
// tras un down. Lo que ya corre en el entorno no lo conoce: up no relanza nada,
// así que recibe SMTP_HOST y SMTP_PORT tras down + up (la respuesta lo avisa) o si
// la persona los usa en su terminal.
func (s *CorreoEntorno) Activar(ctx context.Context, tablero, tarjeta string) (RespuestaCorreo, error) {
	id, ws, err := s.tarjetaDeCorreo(tablero, tarjeta)
	if err != nil {
		return RespuestaCorreo{}, err
	}
	clave := claveEntorno(tablero, id)
	cfg := s.config(ws)
	// «Ya lo recibió»: el daemon recuerda el atrapa-correos, o la configuración lo
	// arranca con cada entorno, el último intento no falló y el contenedor ya
	// existía antes de este POST. Tras un reinicio el mapa en memoria está vacío,
	// pero el contenedor sobrevive y el entorno que arrancó así tiene SMTP_*. Sin
	// contenedor (Retirar lo borró, o la configuración se activó tras el up) el
	// que se levanta ahora es nuevo, con otro puerto, y el entorno no lo conoce.
	_, yaConocido := s.activo(clave)
	if !yaConocido && cfg.ArrancaCorreoConElEntorno() && s.fallo(clave) == "" {
		yaConocido = s.hayContenedor(ctx, ws, tablero, id)
	}
	if _, err := s.asegurar(ctx, tablero, ws, id, cfg); err != nil {
		s.anotarFallo(clave, err.Error())
		r := s.respuesta(clave, cfg)
		r.Motivo = err.Error()
		if errors.Is(err, ErrCorreoNoDisponible) {
			r.Ayuda = ayudaSinDocker
		}
		return r, err
	}
	// La activación se recuerda: el up siguiente (también tras un down) lo levanta.
	s.desear(clave)
	r := s.respuesta(clave, cfg)
	r.Disponible = true
	if !yaConocido && s.Trabajo.Entornos != nil && s.Trabajo.Entornos.enMarcha(clave) {
		r.Aviso = avisoEntornoCorriendo
	}
	return r, nil
}

// Retirar quita el atrapa-correos del entorno y con él los correos que guardó.
// Es idempotente. Actúa aunque la tarjeta ya no exista: un atrapa-correos que
// quedó huérfano se puede quitar igual.
func (s *CorreoEntorno) Retirar(ctx context.Context, tablero, tarjeta string) (RespuestaCorreo, error) {
	id, ws, err := s.tarjetaDeCorreo(tablero, tarjeta)
	if err != nil {
		if !tarjetaDesaparecida(err) {
			return RespuestaCorreo{}, err
		}
		w, ok := s.Trabajo.Workspace(tablero)
		if !ok || !s.hayContenedor(ctx, w.Nombre, tablero, tarjeta) {
			return RespuestaCorreo{}, err
		}
		id, ws = tarjeta, w.Nombre
	}
	clave := claveEntorno(tablero, id)
	cfg := s.config(ws)
	// Quitarlo a mano cancela también la activación recordada.
	s.Olvidar(tablero, id)
	if !s.disponible() {
		r := s.respuesta(clave, cfg)
		r.Motivo, r.Ayuda = "este daemon no trae Docker, que el atrapa-correos necesita", ayudaSinDocker
		return r, nil
	}
	if err := s.quitar(ctx, ws, tablero, id); err != nil {
		r := s.respuesta(clave, cfg)
		r.Motivo = err.Error()
		return r, fmt.Errorf("%w: %v", ErrCorreoNoDisponible, err)
	}
	r := s.respuesta(clave, cfg)
	r.Disponible = true
	r.Motivo, r.Ayuda = "el atrapa-correos no está en marcha en este entorno", ayudaActivar
	return r, nil
}

// hayContenedor dice si la tarjeta tiene un atrapa-correos, en memoria o en Docker.
func (s *CorreoEntorno) hayContenedor(ctx context.Context, ws, tablero, tarjeta string) bool {
	if _, ok := s.activo(claveEntorno(tablero, tarjeta)); ok {
		return true
	}
	if !s.disponible() {
		return false
	}
	ctx, cancelar := context.WithTimeout(ctx, s.plazoRetirar())
	defer cancelar()
	_, ok, err := s.Docker.BuscarCorreo(ctx, NombreCorreo(ws, tablero, tarjeta))
	return err == nil && ok
}

// quitar borra el contenedor de la tarjeta y olvida su estado. Sin Docker no hay
// nada que quitar.
func (s *CorreoEntorno) quitar(ctx context.Context, ws, tablero, tarjeta string) error {
	clave := claveEntorno(tablero, tarjeta)
	defer s.bloquear(clave)()
	ctx, cancelar := context.WithTimeout(ctx, s.plazoRetirar())
	defer cancelar()
	if err := s.Docker.QuitarCorreo(ctx, NombreCorreo(ws, tablero, tarjeta)); err != nil {
		return err
	}
	s.olvidar(clave)
	s.anotarFallo(clave, "")
	return nil
}

// Apagar quita el atrapa-correos de la tarjeta sin validar nada: es lo que hace
// el entorno al apagarse (Entornos.AlApagar). Es un intento: si Docker no
// responde queda anotado y el barrido de limpieza lo reintenta si la tarjeta
// desaparece. Recuerda la activación a mano (el up siguiente lo vuelve a
// levantar); destroy la suelta con Olvidar.
func (s *CorreoEntorno) Apagar(tablero, tarjeta string) {
	if !s.disponible() {
		return
	}
	w, ok := s.Trabajo.Workspace(tablero)
	if !ok {
		return // sin workspace en este daemon no hay contenedor suyo que quitar
	}
	err := s.quitar(context.Background(), w.Nombre, tablero, tarjeta)
	switch {
	case err == nil:
	case errors.Is(err, docker.ErrNoDisponible):
		// Sin Docker no hay contenedor que quitar: lo normal en un equipo que no lo usa.
		s.log().Debug("sin Docker: no hay atrapa-correos que quitar", "tarjeta", tarjeta)
	default:
		s.log().Warn("no se pudo quitar el atrapa-correos al apagar el entorno", "tarjeta", tarjeta, "err", err)
	}
}

// BarrerHuerfanos quita los atrapa-correos cuya tarjeta (o tablero) ya no existe y
// readopta los demás: el atrapa-correos sobrevive al daemon, así que tras un
// reinicio es este barrido el que lo vuelve a conocer. Los fallos transitorios
// no quitan nada. Devuelve cuántos quitó.
//
// Solo actúa sobre lo que es de este daemon: un contenedor cuyo workspace no está
// cargado aquí, o cuyo tablero no es el de ese workspace, o cuyo nombre no es el
// que este daemon le daría, es de otro amnesia que comparte el motor Docker (otra
// distro de WSL, otro usuario) y no sobra. Mismo criterio que el barrido de
// proyectos de Compose (Limpieza.huerfanosDeCompose).
func (s *CorreoEntorno) BarrerHuerfanos() int {
	if !s.disponible() {
		return 0
	}
	ctx, cancelar := context.WithTimeout(context.Background(), plazoCorreo)
	defer cancelar()
	refs, err := s.Docker.ListarCorreos(ctx)
	if err != nil {
		return 0
	}
	n := 0
	for _, ref := range refs {
		tablero, tarjeta, ok := strings.Cut(ref.Entorno, "/")
		if !ok {
			continue
		}
		ws, propio := s.Trabajo.WorkspacePorNombre(ref.Workspace)
		if !propio || ws.Tablero.ID != tablero {
			continue // de otro workspace (otro amnesia): no sobra
		}
		if NombreCorreo(ws.Nombre, tablero, tarjeta) != ref.Nombre {
			continue // no es el contenedor que amnesia pondría a esa tarjeta
		}
		_, err := s.Trabajo.Svc.Tarjeta(tablero, tarjeta)
		switch {
		case err == nil:
			if _, ya := s.activo(ref.Entorno); ya {
				continue
			}
			if sc, ok, err := s.Docker.BuscarCorreo(ctx, ref.Nombre); err == nil && ok {
				s.recordar(ref.Entorno, sc)
			}
		case tarjetaDesaparecida(err):
			if err := s.quitar(ctx, ws.Nombre, tablero, tarjeta); err != nil {
				s.log().Warn("no se pudo quitar el atrapa-correos de una tarjeta que ya no existe", "contenedor", ref.Nombre, "err", err)
				continue
			}
			s.Olvidar(tablero, tarjeta)
			s.log().Info("atrapa-correos sin tarjeta: quitado", "contenedor", ref.Nombre)
			n++
		}
	}
	return n
}

// CorreoDe es la proyección para GET …/entorno: el atrapa-correos que se sabe en
// marcha y dónde. Nil si no hay. No toca nada: es lo que hay en memoria.
func (s *CorreoEntorno) CorreoDe(tablero, tarjeta string) *domain.CorreoEntorno {
	if s == nil {
		return nil
	}
	sc, ok := s.activo(claveEntorno(tablero, tarjeta))
	if !ok {
		return nil
	}
	return &domain.CorreoEntorno{Activo: true, SMTPHost: correo.Host, SMTPPuerto: sc.SMTP}
}

// Bandeja pasa una petición a la API de Mailpit del entorno, si está en la lista
// de lo permitido (ver entorno/correo). El destino sale del atrapa-correos de la
// tarjeta: la petición solo aporta una ruta y unos parámetros conocidos.
func (s *CorreoEntorno) Bandeja(ctx context.Context, tablero, tarjeta string, p correo.Peticion) (correo.Respuesta, error) {
	id, ws, err := s.tarjetaDeCorreo(tablero, tarjeta)
	if err != nil {
		return correo.Respuesta{}, err
	}
	if !correo.Permitida(p.Metodo, p.Ruta) {
		return correo.Respuesta{}, fmt.Errorf("%w: %s /%s", ErrCorreoPeticion, p.Metodo, p.Ruta)
	}
	clave := claveEntorno(tablero, id)
	sc, ok := s.activo(clave)
	if !ok && s.disponible() {
		// Quizá lo dejó un daemon anterior: se readopta si sigue en marcha.
		bctx, cancelar := context.WithTimeout(ctx, s.plazoRetirar())
		var err error
		if sc, ok, err = s.Docker.BuscarCorreo(bctx, NombreCorreo(ws, tablero, id)); err == nil && ok {
			s.recordar(clave, sc)
		}
		cancelar()
	}
	if !ok {
		return correo.Respuesta{}, fmt.Errorf("%w: %s", ErrCorreoNoActivo, ayudaActivar)
	}
	r, err := s.bandeja(sc).Pedir(ctx, p)
	if errors.Is(err, ErrCorreoBandeja) {
		// Mailpit dejó de escuchar (lo quitaron por fuera): la próxima petición
		// vuelve a buscarlo en lugar de insistir con un puerto muerto.
		s.olvidar(clave)
	}
	return r, err
}
