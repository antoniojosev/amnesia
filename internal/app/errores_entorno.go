package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/entorno/contratos"
	"github.com/antoniojosev/amnesia/internal/entorno/proveedor"
	puertosentorno "github.com/antoniojosev/amnesia/internal/entorno/puertos"
	"github.com/antoniojosev/amnesia/internal/integraciones"
	"github.com/antoniojosev/amnesia/internal/workspace"
)

// Errores de la herramienta de errores del entorno (E3.1). La capa HTTP los
// traduce a códigos.
var (
	// ErrErroresProveedor: la herramienta de errores (trapline o el comando del
	// workspace) no pudo atender la petición. El mensaje no cita secretos.
	ErrErroresProveedor = errors.New("la herramienta de errores falló")
	// ErrErroresNoDisponible: hay una herramienta configurada pero no se puede
	// usar en este host (trapline sin instalar, por ejemplo); el mensaje dice cómo arreglarlo.
	ErrErroresNoDisponible = errors.New("la herramienta de errores no está disponible")
	// ErrErroresSinProyecto: el entorno no tiene proyecto de errores que borrar.
	ErrErroresSinProyecto = errors.New("el entorno no tiene proyecto de errores")
)

// VariableDSN es la variable con que el entorno de una tarjeta recibe el DSN de
// su proyecto de errores: la que leen los SDK de Sentry (y de trapline, que
// habla el mismo protocolo).
const VariableDSN = "SENTRY_DSN"

// Proveedores de errores que declara la respuesta.
const (
	ErroresTrapline = integraciones.PresetTrapline
	ErroresComando  = "comando"
)

// plazoErrores es lo más que dura una operación contra la herramienta de
// errores: arrancar trapline la primera vez cuenta.
const plazoErrores = 60 * time.Second

// ErroresPreset es un adaptador de primera mano del contrato Errores (trapline).
// Además de las tres operaciones sabe decir, sin lanzar nada, si se puede usar
// en este host y cómo instalarlo si no.
type ErroresPreset interface {
	contratos.Errores
	Disponibilidad(ctx context.Context) (disponible bool, motivo, ayuda string)
}

// ErroresEntorno es la herramienta de errores de los entornos (E3.1): da a cada
// entorno un proyecto en trapline (o en lo que el workspace configure), inyecta
// su DSN como SENTRY_DSN cuando amnesia lanza el entorno y devuelve el resumen
// de errores sin resolver con el enlace al panel. No reconstruye la interfaz de
// ninguna herramienta: lo profundo se mira en su panel.
//
// Qué herramienta atiende lo decide la configuración integraciones.errores del
// workspace (o del daemon): `proveedor: trapline` es el adaptador de primera
// mano; `comando: …` es un proveedor por comando. Sin
// configuración no hace nada y la API lo dice. Con trapline configurado y sin
// instalar, la API explica cómo instalarlo y el entorno arranca igual, sin DSN.
//
// Seguridad: la herramienta sale solo de la configuración; ninguna petición
// aporta texto a un comando. El DSN solo viaja al proceso del entorno y a quien
// consulta la API (detrás de proteger); nunca se escribe en logs. Lo que se
// guarda en disco del enlace (id, DSN y panel) va con permisos 0600.
type ErroresEntorno struct {
	// Trabajo da tarjetas y workspaces.
	Trabajo *Trabajo
	// Config da la configuración efectiva de integraciones de un workspace.
	Config func(workspace string) (integraciones.Config, error)
	// Trapline arma el adaptador de trapline para una ruta de binario
	// configurada (vacía = el del PATH). Nil = este daemon no lo trae.
	Trapline func(ruta string) ErroresPreset
	// Dir es la carpeta donde se guarda el enlace de cada entorno con su proyecto
	// (<Dir>/<workspace>/<slug>.json). Vacía = no se guarda: se vuelve a pedir el
	// proyecto (que es idempotente) cuando haga falta.
	Dir string
	// Plazo acota cada operación (0 = un minuto).
	Plazo time.Duration
	// Log es el registro (nil = slog.Default()).
	Log *slog.Logger

	mu      sync.Mutex
	enlaces map[string]*enlaceErrores // clave tablero/tarjeta; nil dentro = sin proyecto
	cerrojo map[string]*sync.Mutex
}

// enlaceErrores es el proyecto de errores de un entorno.
type enlaceErrores struct {
	domain.ErroresEntorno
}

// RespuestaErrores es la respuesta de GET, POST y DELETE …/entorno/errores.
type RespuestaErrores struct {
	// Proveedor es la herramienta configurada: «trapline» o «comando». Vacío si no
	// hay ninguna.
	Proveedor string `json:"proveedor,omitempty"`
	// Configurado: el workspace (o el daemon) declara una herramienta de errores.
	Configurado bool `json:"configurado"`
	// Disponible: se puede usar ahora en este host.
	Disponible bool `json:"disponible"`
	// Motivo explica en una frase por qué no está configurado o disponible, o que
	// el entorno aún no tiene proyecto.
	Motivo string `json:"motivo,omitempty"`
	// Ayuda dice cómo arreglarlo (instalar trapline, configurarlo).
	Ayuda string `json:"ayuda,omitempty"`
	// ProyectoID, DSN y Panel son el proyecto del entorno: el DSN va al SDK de la
	// app y Panel es el enlace al proyecto en la herramienta.
	ProyectoID string `json:"proyecto_id,omitempty"`
	DSN        string `json:"dsn,omitempty"`
	Panel      string `json:"panel,omitempty"`
	// Resumen son los errores sin resolver; nil si no hay proyecto o no se pudo leer.
	Resumen *contratos.ResumenErrores `json:"resumen,omitempty"`
	// Borrado solo lo responde DELETE.
	Borrado bool `json:"borrado,omitempty"`
}

func (s *ErroresEntorno) log() *slog.Logger {
	if s.Log != nil {
		return s.Log
	}
	return slog.Default()
}

func (s *ErroresEntorno) plazo() time.Duration {
	if s.Plazo > 0 {
		return s.Plazo
	}
	return plazoErrores
}

// bloquear serializa las operaciones de un mismo entorno: pedir el proyecto dos
// veces a la vez no debe crear dos.
func (s *ErroresEntorno) bloquear(clave string) func() {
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

// entornoErrores es lo que se sabe de un entorno para pedirle a la herramienta
// su proyecto.
type entornoErrores struct {
	tablero  string
	ws       workspace.Workspace
	tj       domain.Tarjeta
	slug     string
	repo     string
	worktree string
	cfg      integraciones.Config
}

func (e entornoErrores) clave() string { return claveEntorno(e.tablero, e.tj.ID) }

// dominio es el Entorno que entiende el contrato Errores.
func (e entornoErrores) dominio() domain.Entorno {
	return domain.Entorno{
		Slug: e.slug, Workspace: e.ws.Nombre, Repo: e.repo,
		URL: e.tj.Entorno.URL, App: e.tj.Entorno.App,
	}
}

// resolver arma el entorno de una tarjeta por su tablero e id.
func (s *ErroresEntorno) resolver(tablero, tarjeta string) (entornoErrores, error) {
	tj, err := s.Trabajo.Svc.Tarjeta(tablero, tarjeta)
	if err != nil {
		return entornoErrores{}, err
	}
	ws, ok := s.Trabajo.Workspace(tablero)
	if !ok {
		return entornoErrores{}, fmt.Errorf("%w: %s", ErrSinWorkspace, tablero)
	}
	slug := strings.ToLower(tj.ID)
	if !puertosentorno.SlugValido(slug) {
		return entornoErrores{}, fmt.Errorf("%w: el id %q no sirve de nombre de entorno", ErrEntornoPeticion, tj.ID)
	}
	e := entornoErrores{tablero: tablero, ws: ws, tj: tj, slug: slug}
	e.repo, e.worktree = repoYWorktree(tj, ws)
	if e.cfg, err = s.config(ws.Nombre); err != nil {
		return entornoErrores{}, err
	}
	return e, nil
}

// repoYWorktree es el repo del entorno de la tarjeta y su worktree en este host,
// si se pueden saber sin ambigüedad. Solo son contexto para un proveedor por
// comando: vacíos no impiden nada.
func repoYWorktree(tj domain.Tarjeta, ws workspace.Workspace) (repo, worktree string) {
	rt, err := repoDeEntorno(tj, "")
	if err != nil {
		return tj.Entorno.Repo, ""
	}
	wt, _ := strings.CutPrefix(rt.Worktree, ws.Host+":")
	if wt == rt.Worktree && ws.Host != "" { // de otro host
		wt = ""
	}
	return rt.Repo, wt
}

func (s *ErroresEntorno) config(ws string) (integraciones.Config, error) {
	if s.Config == nil {
		return integraciones.Config{}, nil
	}
	return s.Config(ws)
}

// proveedorErrores es la herramienta elegida para un entorno.
type proveedorErrores struct {
	etiqueta string // trapline | comando; vacío si no hay
	errores  contratos.Errores
	// Si no se puede usar, por qué y cómo arreglarlo.
	motivo, ayuda string
}

func (p proveedorErrores) configurado() bool { return p.etiqueta != "" }
func (p proveedorErrores) usable() bool      { return p.errores != nil }

// ayudaSinConfigurar explica cómo activar una herramienta de errores.
const ayudaSinConfigurar = "Para activarla pon `integraciones.errores: { proveedor: trapline }` en config.yaml " +
	"(o en el archivo del workspace); trapline es la herramienta de errores de primera mano. " +
	"Con otra herramienta usa `integraciones.errores: { comando: ./mi-errores.sh }`."

// elegir decide qué herramienta atiende al entorno, según la configuración.
func (s *ErroresEntorno) elegir(ctx context.Context, e entornoErrores) proveedorErrores {
	o := e.cfg.Errores
	switch {
	case len(o.Comando) > 0:
		return proveedorErrores{etiqueta: ErroresComando, errores: proveedor.ErroresDe(o, e.ws.Raiz,
			workspace.EntornoProceso(e.ws, nil), proveedor.Contexto{
				Workspace: e.ws.Nombre, Tarjeta: e.tj.ID, Entorno: e.slug, Worktree: e.worktree,
				URL: e.tj.Entorno.URL,
			})}
	case o.Proveedor == integraciones.PresetTrapline:
		p := proveedorErrores{etiqueta: ErroresTrapline}
		if s.Trapline == nil {
			p.motivo = "este daemon no trae el adaptador de trapline"
			return p
		}
		v := s.Trapline(o.Ruta)
		if ok, motivo, ayuda := v.Disponibilidad(ctx); !ok {
			p.motivo, p.ayuda = motivo, ayuda
			return p
		}
		p.errores = v
		return p
	}
	return proveedorErrores{
		motivo: "no hay una herramienta de errores configurada para este workspace",
		ayuda:  ayudaSinConfigurar,
	}
}

// ---------------------------------------------------------------- enlaces

func (s *ErroresEntorno) archivoEnlace(ws, slug string) string {
	if s.Dir == "" {
		return ""
	}
	return filepath.Join(s.Dir, carpetaSegura(ws), slug+".json")
}

// enlace devuelve el proyecto guardado del entorno para esa herramienta; nil si
// no hay o es de otra. Lee el archivo la primera vez.
func (s *ErroresEntorno) enlace(e entornoErrores, etiqueta string) *domain.ErroresEntorno {
	s.mu.Lock()
	defer s.mu.Unlock()
	l, visto := s.enlaces[e.clave()]
	if !visto {
		l = s.leerEnlace(e)
		if s.enlaces == nil {
			s.enlaces = map[string]*enlaceErrores{}
		}
		s.enlaces[e.clave()] = l
	}
	if l == nil || l.Proveedor != etiqueta {
		return nil
	}
	c := l.ErroresEntorno
	return &c
}

func (s *ErroresEntorno) leerEnlace(e entornoErrores) *enlaceErrores {
	ruta := s.archivoEnlace(e.ws.Nombre, e.slug)
	if ruta == "" {
		return nil
	}
	b, err := os.ReadFile(ruta)
	if err != nil {
		return nil
	}
	var l enlaceErrores
	if json.Unmarshal(b, &l.ErroresEntorno) != nil || l.ProyectoID == "" {
		return nil // dañado: se vuelve a pedir el proyecto
	}
	return &l
}

func (s *ErroresEntorno) guardarEnlace(e entornoErrores, v domain.ErroresEntorno) {
	s.mu.Lock()
	if s.enlaces == nil {
		s.enlaces = map[string]*enlaceErrores{}
	}
	s.enlaces[e.clave()] = &enlaceErrores{v}
	s.mu.Unlock()
	ruta := s.archivoEnlace(e.ws.Nombre, e.slug)
	if ruta == "" {
		return
	}
	if err := escribirPrivado(ruta, v); err != nil {
		s.log().Warn("guardar el enlace de errores del entorno", "slug", e.slug, "err", err)
	}
}

func (s *ErroresEntorno) olvidarEnlace(e entornoErrores) {
	s.mu.Lock()
	if s.enlaces == nil {
		s.enlaces = map[string]*enlaceErrores{}
	}
	s.enlaces[e.clave()] = nil
	s.mu.Unlock()
	if ruta := s.archivoEnlace(e.ws.Nombre, e.slug); ruta != "" {
		_ = os.Remove(ruta)
	}
}

// escribirPrivado guarda v como JSON con permisos 0600 en una carpeta 0700.
func escribirPrivado(ruta string, v any) error {
	if err := os.MkdirAll(filepath.Dir(ruta), 0o700); err != nil {
		return err
	}
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(ruta), ".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), ruta)
}

// ErroresDe es el enlace ya conocido del entorno de una tarjeta, para la
// proyección de GET …/entorno. No llama a la herramienta ni lanza nada: solo
// lo que hay en memoria o en disco. Nil si no hay proyecto o la configuración
// ya apunta a otra herramienta.
func (s *ErroresEntorno) ErroresDe(tablero, tarjeta string) *domain.ErroresEntorno {
	e, err := s.resolver(tablero, tarjeta)
	if err != nil {
		return nil
	}
	etiqueta := etiquetaDe(e.cfg.Errores)
	if etiqueta == "" {
		return nil
	}
	return s.enlace(e, etiqueta)
}

func etiquetaDe(o integraciones.Origen) string {
	switch {
	case len(o.Comando) > 0:
		return ErroresComando
	case o.Proveedor == integraciones.PresetTrapline:
		return ErroresTrapline
	}
	return ""
}

// ------------------------------------------------------------------ casos de uso

// asegurar devuelve el proyecto del entorno, pidiéndolo a la herramienta si
// aún no hay uno. Con el cerrojo del entorno tomado. Con verificar, un enlace
// ya guardado se contrasta con la herramienta pidiéndole el proyecto (Proyecto
// es idempotente por nombre): si se borró allí se crea uno nuevo, y si sigue
// pero su DSN o su panel cambiaron (trapline relanzado en otro puerto, p. ej.)
// el enlace se actualiza, para no repartir un DSN que ya no recibe nada.
func (s *ErroresEntorno) asegurar(ctx context.Context, e entornoErrores, p proveedorErrores, verificar bool) (domain.ErroresEntorno, error) {
	if l := s.enlace(e, p.etiqueta); l != nil {
		if !verificar {
			return *l, nil
		}
		pr, err := p.errores.Proyecto(ctx, e.dominio())
		if err != nil {
			// La herramienta no contesta ahora: el enlace guardado es lo mejor que hay.
			return *l, nil
		}
		nuevo := domain.ErroresEntorno{Proveedor: p.etiqueta, ProyectoID: pr.ID, DSN: pr.DSN, Panel: pr.Panel}
		if nuevo != *l {
			s.guardarEnlace(e, nuevo)
		}
		return nuevo, nil
	}
	pr, err := p.errores.Proyecto(ctx, e.dominio())
	if err != nil {
		return domain.ErroresEntorno{}, fmt.Errorf("%w: %w", ErrErroresProveedor, err)
	}
	l := domain.ErroresEntorno{Proveedor: p.etiqueta, ProyectoID: pr.ID, DSN: pr.DSN, Panel: pr.Panel}
	s.guardarEnlace(e, l)
	return l, nil
}

// Olvidar suelta el enlace del entorno con su proyecto (memoria y archivo) al
// destruir el entorno. No borra nada en la herramienta de errores: los errores
// que la persona aún quiera mirar siguen en su panel y, si el entorno vuelve a
// existir, el proyecto se reencuentra por nombre. Borrar es explícito (Borrar).
func (s *ErroresEntorno) Olvidar(tablero, tarjeta string) {
	e, err := s.resolver(tablero, tarjeta)
	if err != nil {
		return
	}
	s.olvidarEnlace(e)
}

// respuestaBase es lo que se responde sin tocar la herramienta.
func respuestaBase(p proveedorErrores) RespuestaErrores {
	return RespuestaErrores{
		Proveedor: p.etiqueta, Configurado: p.configurado(), Disponible: p.usable(),
		Motivo: p.motivo, Ayuda: p.ayuda,
	}
}

func conEnlace(r RespuestaErrores, l domain.ErroresEntorno) RespuestaErrores {
	r.ProyectoID, r.DSN, r.Panel = l.ProyectoID, l.DSN, l.Panel
	return r
}

// Estado dice cómo está la herramienta de errores del entorno de la tarjeta y,
// si ya tiene proyecto, trae su resumen de errores sin resolver y el enlace al
// panel. No crea proyectos: eso es Crear (o el up del entorno).
//
// Una herramienta sin configurar, sin instalar o sin proyecto no es un error: es
// la respuesta, con el motivo y cómo arreglarlo. Solo falla lo que de verdad
// falla (la herramienta no responde: ErrErroresProveedor).
func (s *ErroresEntorno) Estado(ctx context.Context, tablero, tarjeta string) (RespuestaErrores, error) {
	e, err := s.resolver(tablero, tarjeta)
	if err != nil {
		return RespuestaErrores{}, err
	}
	ctx, cancelar := context.WithTimeout(ctx, s.plazo())
	defer cancelar()
	defer s.bloquear(e.clave())()
	p := s.elegir(ctx, e)
	r := respuestaBase(p)
	if !p.usable() {
		return r, nil
	}
	l := s.enlace(e, p.etiqueta)
	if l == nil {
		r.Motivo = "este entorno aún no tiene proyecto de errores: se crea al hacer «up» o con POST …/entorno/errores"
		return r, nil
	}
	r = conEnlace(r, *l)
	res, err := p.errores.Resumen(ctx, l.ProyectoID)
	if errors.Is(err, contratos.ErrNoEncontrado) {
		// Alguien borró el proyecto en la herramienta: el enlace ya no vale.
		s.olvidarEnlace(e)
		r.ProyectoID, r.DSN, r.Panel = "", "", ""
		r.Motivo = "el proyecto de errores de este entorno ya no existe en la herramienta: se vuelve a crear con POST …/entorno/errores"
		return r, nil
	}
	if err != nil {
		return RespuestaErrores{}, fmt.Errorf("%w: %w", ErrErroresProveedor, err)
	}
	// El DSN y el panel guardados pueden haber quedado viejos (trapline relanzado
	// en otro puerto): si la herramienta da el proyecto actual, se refresca.
	if f := res.Proyecto; f.ID == l.ProyectoID && f.DSN != "" && (f.DSN != l.DSN || (f.Panel != "" && f.Panel != l.Panel)) {
		nuevo := *l
		nuevo.DSN = f.DSN
		if f.Panel != "" {
			nuevo.Panel = f.Panel
		}
		s.guardarEnlace(e, nuevo)
		r = conEnlace(r, nuevo)
	}
	r.Resumen = &res
	return r, nil
}

// Crear asegura el proyecto de errores del entorno (idempotente) y responde como
// Estado, ya con su DSN y el resumen. Es lo que hace el up del entorno al
// inyectar SENTRY_DSN; aquí se pide a mano para un entorno que la persona lanzó
// por su cuenta.
func (s *ErroresEntorno) Crear(ctx context.Context, tablero, tarjeta string) (RespuestaErrores, error) {
	e, err := s.resolver(tablero, tarjeta)
	if err != nil {
		return RespuestaErrores{}, err
	}
	err = func() error {
		cctx, cancelar := context.WithTimeout(ctx, s.plazo())
		defer cancelar()
		defer s.bloquear(e.clave())()
		p := s.elegir(cctx, e)
		if !p.usable() {
			return nil // Estado lo cuenta: no configurado o no disponible
		}
		_, err := s.asegurar(cctx, e, p, false)
		return err
	}()
	if err != nil {
		return RespuestaErrores{}, err
	}
	return s.Estado(ctx, tablero, tarjeta)
}

// Borrar borra el proyecto de errores del entorno en la herramienta y olvida el
// enlace. Es lo único que borra datos de la herramienta: destruir el entorno no
// lo hace, para no perder errores que la persona aún quiera mirar.
func (s *ErroresEntorno) Borrar(ctx context.Context, tablero, tarjeta string) (RespuestaErrores, error) {
	e, err := s.resolver(tablero, tarjeta)
	if err != nil {
		return RespuestaErrores{}, err
	}
	ctx, cancelar := context.WithTimeout(ctx, s.plazo())
	defer cancelar()
	defer s.bloquear(e.clave())()
	p := s.elegir(ctx, e)
	if !p.usable() {
		return respuestaBase(p), fmt.Errorf("%w: %s", ErrErroresNoDisponible, p.motivo)
	}
	l := s.enlace(e, p.etiqueta)
	if l == nil {
		return respuestaBase(p), ErrErroresSinProyecto
	}
	if err := p.errores.Borrar(ctx, l.ProyectoID); err != nil && !errors.Is(err, contratos.ErrNoEncontrado) {
		return RespuestaErrores{}, fmt.Errorf("%w: %w", ErrErroresProveedor, err)
	}
	s.olvidarEnlace(e)
	r := respuestaBase(p)
	r.Borrado = true
	return r, nil
}

// Variables son las variables que el entorno recibe al lanzarlo: SENTRY_DSN con
// el DSN de su proyecto. Devuelve nil, sin error, si no hay herramienta
// configurada o disponible, y si falla: un fallo de la herramienta de errores
// nunca impide arrancar el entorno. Se registra el motivo (nunca el DSN).
func (s *ErroresEntorno) Variables(ctx context.Context, tablero string, pl plan) map[string]string {
	cfg, err := s.config(pl.ws.Nombre)
	if err != nil {
		return nil
	}
	e := entornoErrores{tablero: tablero, ws: pl.ws, tj: pl.tj, slug: pl.slug, repo: pl.repo, worktree: pl.worktree, cfg: cfg}
	if etiquetaDe(cfg.Errores) == "" {
		return nil
	}
	ctx, cancelar := context.WithTimeout(ctx, s.plazo())
	defer cancelar()
	defer s.bloquear(e.clave())()
	p := s.elegir(ctx, e)
	if !p.usable() {
		s.log().Warn("el entorno arranca sin herramienta de errores", "slug", e.slug, "herramienta", p.etiqueta, "motivo", p.motivo)
		return nil
	}
	l, err := s.asegurar(ctx, e, p, true)
	if err != nil {
		s.log().Warn("el entorno arranca sin proyecto de errores", "slug", e.slug, "herramienta", p.etiqueta, "err", err)
		return nil
	}
	if strings.TrimSpace(l.DSN) == "" {
		return nil
	}
	return map[string]string{VariableDSN: l.DSN}
}

// conErrores añade a env (puede ser nil) el DSN del proyecto de errores del
// entorno, si hay herramienta de errores.
func (e *Entornos) conErrores(ctx context.Context, tablero string, pl plan, env map[string]string) map[string]string {
	if e.Errores == nil {
		return env
	}
	vars := e.Errores.Variables(ctx, tablero, pl)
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
