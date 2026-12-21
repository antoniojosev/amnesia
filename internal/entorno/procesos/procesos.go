// Package procesos elige, en cada operación, entre la implementación propia de
// Descubrir, Ejecutar y Puertos y la del adaptador de pm (internal/adapters/pm),
// según integraciones.procesos (auto, propio o pm) y si pm responde ahora.
//
//   - auto: pm si responde; si no, lo propio.
//   - propio: siempre lo propio, aunque pm esté.
//   - pm: pm; si no responde, lo propio (y se avisa en el registro).
//
// La decisión se toma por llamada con el estado vigente de pm (la detección está
// cacheada unos segundos), así que arrancar o apagar pm se nota sin reiniciar el
// daemon. El workspace sale del dueño (amnesia/<workspace>/<tarjeta>), de modo
// que cada workspace puede configurar lo suyo.
//
// Con pm apagado todo funciona igual con lo propio: ningún selector falla por
// la ausencia de pm.
package procesos

import (
	"context"
	"errors"
	"io"
	"log/slog"

	adaptadorpm "github.com/antoniojosev/amnesia/internal/adapters/pm"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/entorno/contratos"
	puertosentorno "github.com/antoniojosev/amnesia/internal/entorno/puertos"
	"github.com/antoniojosev/amnesia/internal/integraciones"
)

// Config dice cómo decidir. Sus campos son opcionales: sin ellos se decide
// «auto» y pm no está disponible, que es lo mismo que no usar pm.
type Config struct {
	// Modo da integraciones.procesos efectivo del workspace (vacío = el del
	// daemon): auto, propio o pm.
	Modo func(workspace string) string
	// EstadoPM da el estado vigente de pm (nil = no disponible).
	EstadoPM func(ctx context.Context) integraciones.Estado
	// Log recibe los avisos de degradación (nil = slog.Default).
	Log *slog.Logger
}

func (c Config) log() *slog.Logger {
	if c.Log != nil {
		return c.Log
	}
	return slog.Default()
}

// UsaPM dice si lo del workspace (vacío = el daemon) debe ir por pm ahora.
func (c Config) UsaPM(ctx context.Context, workspace string) bool {
	pedido := integraciones.ProcesosAuto
	if c.Modo != nil {
		pedido = c.Modo(workspace)
	}
	if pedido == integraciones.ProcesosPropio || c.EstadoPM == nil {
		return false
	}
	efectivo, motivo := integraciones.Procesos(pedido, c.EstadoPM(ctx))
	if motivo != "" {
		c.log().Debug("procesos", "workspace", workspace, "motivo", motivo)
	}
	return efectivo == integraciones.ProcesosPM
}

func (c Config) usaPMDe(ctx context.Context, dueño string) bool {
	return c.UsaPM(ctx, puertosentorno.WorkspaceDe(dueño))
}

// ---------------------------------------------------------------- Descubrir

// Descubrir elige entre el descubrimiento propio y el enriquecido con pm.
// Implementa contratos.Observador para no perder los avisos.
type Descubrir struct {
	Config
	// Propio es el descubrimiento propio. Obligatorio.
	Propio contratos.Descubrir
	// PM es el adaptador de pm. Nil = nunca se usa pm.
	PM contratos.Descubrir
}

var (
	_ contratos.Descubrir  = (*Descubrir)(nil)
	_ contratos.Observador = (*Descubrir)(nil)
)

func (d *Descubrir) elegido(ctx context.Context, b contratos.Busqueda) contratos.Descubrir {
	if d.PM != nil && d.usaPMDe(ctx, b.Dueño) {
		return d.PM
	}
	return d.Propio
}

// Miembros implementa contratos.Descubrir.
func (d *Descubrir) Miembros(ctx context.Context, b contratos.Busqueda) ([]domain.Miembro, error) {
	return d.elegido(ctx, b).Miembros(ctx, b)
}

// Observar usa Observar de la implementación elegida si la tiene.
func (d *Descubrir) Observar(ctx context.Context, b contratos.Busqueda) (contratos.Observacion, error) {
	e := d.elegido(ctx, b)
	if o, ok := e.(contratos.Observador); ok {
		return o.Observar(ctx, b)
	}
	ms, err := e.Miembros(ctx, b)
	return contratos.Observacion{Miembros: ms}, err
}

// ------------------------------------------------------------------ Ejecutar

// Ejecutar elige dónde arrancar cada unidad. Parar, Estado y Logs van a quien
// la lanzó, que se reconoce por el ID (los de pm llevan «pm:»), así que una
// unidad sigue gobernándose aunque cambie la configuración o pm se apague.
type Ejecutar struct {
	Config
	// Propio es la implementación propia. Obligatoria.
	Propio contratos.Ejecutar
	// PM es el adaptador de pm. Nil = nunca se usa pm.
	PM contratos.Ejecutar
}

var _ contratos.Ejecutar = (*Ejecutar)(nil)

// Arrancar lanza por pm si corresponde. Si pm deja de responder justo al
// arrancar, se usa la implementación propia; un rechazo de pm no se disimula.
func (e *Ejecutar) Arrancar(ctx context.Context, s contratos.Spec) (contratos.Unidad, error) {
	if e.PM == nil || !e.usaPMDe(ctx, s.Dueño) {
		return e.Propio.Arrancar(ctx, s)
	}
	u, err := e.PM.Arrancar(ctx, s)
	if err == nil || ctx.Err() != nil || !errors.Is(err, adaptadorpm.ErrNoResponde) {
		return u, err
	}
	e.log().Warn("pm no respondió al arrancar; se usa la implementación propia", "dueno", s.Dueño)
	return e.Propio.Arrancar(ctx, s)
}

func (e *Ejecutar) de(unidad string) contratos.Ejecutar {
	if e.PM != nil && adaptadorpm.EsUnidadPM(unidad) {
		return e.PM
	}
	return e.Propio
}

// Parar detiene la unidad en quien la lanzó.
func (e *Ejecutar) Parar(ctx context.Context, unidad string) error {
	return e.de(unidad).Parar(ctx, unidad)
}

// Estado consulta a quien lanzó la unidad.
func (e *Ejecutar) Estado(ctx context.Context, unidad string) (contratos.Estado, error) {
	return e.de(unidad).Estado(ctx, unidad)
}

// Logs lee el log en quien lanzó la unidad.
func (e *Ejecutar) Logs(ctx context.Context, unidad string, desde int64) (io.ReadCloser, error) {
	return e.de(unidad).Logs(ctx, unidad, desde)
}

// PararDueño para lo del dueño en las dos implementaciones: puede haber unidades
// de las dos aunque ahora se elija una sola (la configuración cambió, o pm
// cayó). Si pm no responde, lo suyo no se puede parar y se dice, pero lo propio
// se para igual.
func (e *Ejecutar) PararDueño(ctx context.Context, dueño string) error {
	errs := []error{e.Propio.PararDueño(ctx, dueño)}
	if e.PM != nil && e.EstadoPM != nil && e.EstadoPM(ctx).Disponible {
		errs = append(errs, e.PM.PararDueño(ctx, dueño))
	}
	return errors.Join(errs...)
}

// ------------------------------------------------------------------- Puertos

// Puertos elige entre reservar solo con lo propio y reservar además en pm. El
// adaptador de pm decora a la implementación propia: pm solo suma arriendos y
// rutas, así que cambiar de uno a otro no cambia qué puerto se da ni quién
// alimenta el proxy del daemon.
type Puertos struct {
	Config
	// Propio es la implementación propia. Obligatoria.
	Propio contratos.Puertos
	// PM es el adaptador de pm (que envuelve a Propio). Nil = nunca se usa pm.
	PM contratos.Puertos
}

var _ contratos.Puertos = (*Puertos)(nil)

func (p *Puertos) de(ctx context.Context, workspace string) contratos.Puertos {
	if p.PM != nil && p.UsaPM(ctx, workspace) {
		return p.PM
	}
	return p.Propio
}

// Reservar da puertos por la implementación elegida para el workspace del dueño.
func (p *Puertos) Reservar(ctx context.Context, dueño string, n, preferido int) ([]int, error) {
	return p.de(ctx, puertosentorno.WorkspaceDe(dueño)).Reservar(ctx, dueño, n, preferido)
}

// Liberar suelta lo propio siempre, y con pm disponible también lo de pm: la
// reserva pudo hacerse por pm (auto) y después el workspace pasar a «propio», así
// que no se mira la configuración vigente, igual que PararDueño. El adaptador de
// pm ya libera lo propio; si pm no responde, sus fallos no impiden liberar.
func (p *Puertos) Liberar(ctx context.Context, dueño string) error {
	if p.PM != nil && p.EstadoPM != nil && p.EstadoPM(ctx).Disponible {
		return p.PM.Liberar(ctx, dueño)
	}
	return p.Propio.Liberar(ctx, dueño)
}

// Publicar no conoce al dueño (solo el nombre), así que decide con la
// configuración del daemon.
func (p *Puertos) Publicar(ctx context.Context, host string, puerto int) error {
	return p.de(ctx, "").Publicar(ctx, host, puerto)
}
