package hub

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/antoniojosev/amnesia/internal/domain"
)

var (
	ErrTableroNoExiste = errors.New("el tablero no existe")
	ErrTableroExiste   = errors.New("el tablero ya existe")
	ErrSuscriptorLento = errors.New("suscriptor lento: reconecta desde tu cursor")
	ErrColumnaOcupada  = errors.New("hay tarjetas en una columna que se quiere quitar")
)

// Resultado de publicar: el evento tal como quedó en el log y los avisos de regla.
type Resultado struct {
	Evento domain.Evento
	Avisos []domain.Aviso
}

// Hub mantiene un estado por tablero. Cada tablero se serializa con su propio
// mutex: el orden de aceptación es el orden del log (Seq), y "último gana por
// campo" se resuelve solo por ese orden.
type Hub struct {
	store Store
	host  string
	reloj func() time.Time

	mu       sync.RWMutex
	tableros map[string]*estadoTablero
	// saltados son los eventos del log que no se pudieron proyectar al abrir.
	saltados []EventoSaltado
}

// EventoSaltado es un evento del log que Abrir no pudo proyectar y saltó.
type EventoSaltado struct {
	Tablero, Tipo, Tarjeta, Error string
	Seq                           uint64
}

// Saltados devuelve los eventos que no se pudieron proyectar al abrir el hub.
func (h *Hub) Saltados() []EventoSaltado { return append([]EventoSaltado(nil), h.saltados...) }

type estadoTablero struct {
	mu       sync.Mutex
	def      domain.Tablero
	seq      uint64
	ultimoN  int // último correlativo de tarjeta
	tarjetas map[string]*domain.Tarjeta
	subs     map[*Suscripcion]struct{}
}

// Opcion configura el hub.
type Opcion func(*Hub)

// ConReloj fija el reloj (tests).
func ConReloj(f func() time.Time) Opcion { return func(h *Hub) { h.reloj = f } }

// ConHost fija el host_origen por defecto de los eventos sin él.
func ConHost(host string) Opcion { return func(h *Hub) { h.host = host } }

// Abrir reconstruye el estado de todos los tableros a partir del log.
func Abrir(ctx context.Context, s Store, opts ...Opcion) (*Hub, error) {
	h := &Hub{store: s, reloj: time.Now, tableros: map[string]*estadoTablero{}}
	for _, o := range opts {
		o(h)
	}
	ids, err := s.Tableros(ctx)
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		evs, err := s.Desde(ctx, id, 0, 0)
		if err != nil {
			return nil, fmt.Errorf("reconstruir %s: %w", id, err)
		}
		et := &estadoTablero{tarjetas: map[string]*domain.Tarjeta{}, subs: map[*Suscripcion]struct{}{}}
		for _, ev := range evs {
			if err := et.aplicar(ev); err != nil {
				// Un evento que ya está en el log y no se puede proyectar (entró antes de
				// que se validara su forma) se salta: el log manda, pero un solo evento
				// no puede dejar el daemon sin arrancar.
				slog.Default().Warn("reconstruir: evento que no se puede proyectar, se salta",
					"tablero", id, "seq", ev.Seq, "tipo", ev.Tipo, "tarjeta", ev.Tarjeta, "err", err)
				h.saltados = append(h.saltados, EventoSaltado{Tablero: id, Seq: ev.Seq, Tipo: string(ev.Tipo), Tarjeta: ev.Tarjeta, Error: err.Error()})
				et.seq = ev.Seq
			}
		}
		h.tableros[id] = et
	}
	return h, nil
}

// CrearTablero publica tablero.creado.
func (h *Hub) CrearTablero(ctx context.Context, def domain.Tablero, autor domain.Autor) (domain.Evento, error) {
	if err := def.Validar(); err != nil {
		return domain.Evento{}, err
	}
	h.mu.Lock()
	if _, ok := h.tableros[def.ID]; ok {
		h.mu.Unlock()
		return domain.Evento{}, ErrTableroExiste
	}
	ev, err := domain.NuevoEvento(def.ID, domain.EvTableroCreado, "", autor, domain.PayloadTablero{Tablero: def})
	if err != nil {
		h.mu.Unlock()
		return domain.Evento{}, err
	}
	// Se toma el lock del tablero antes de hacerlo visible: nadie publica en él
	// hasta que tablero.creado esté en el log.
	et := &estadoTablero{tarjetas: map[string]*domain.Tarjeta{}, subs: map[*Suscripcion]struct{}{}}
	et.mu.Lock()
	defer et.mu.Unlock()
	h.tableros[def.ID] = et
	h.mu.Unlock()

	r, err := h.confirmar(ctx, et, ev)
	if err != nil {
		h.mu.Lock()
		delete(h.tableros, def.ID)
		h.mu.Unlock()
	}
	return r, err
}

// Publicar valida, numera, persiste, proyecta y reparte un evento.
// Para tarjeta.creada sin Tarjeta, el hub asigna el siguiente PREFIJO-NNN.
func (h *Hub) Publicar(ctx context.Context, ev domain.Evento) (Resultado, error) {
	et, err := h.tablero(ev.Tablero)
	if err != nil {
		return Resultado{}, err
	}
	et.mu.Lock()
	defer et.mu.Unlock()

	var avisos []domain.Aviso
	switch ev.Tipo {
	case domain.EvTableroCreado:
		return Resultado{}, ErrTableroExiste
	case domain.EvTableroConfigurado:
		if err := et.validarConfig(ev); err != nil {
			return Resultado{}, err
		}
	default:
		if ev.Tipo == domain.EvTarjetaCreada && ev.Tarjeta == "" {
			ev.Tarjeta = fmt.Sprintf("%s-%03d", et.def.Prefijo, et.ultimoN+1)
		}
		if ev.Tarjeta == "" {
			return Resultado{}, fmt.Errorf("evento %s sin tarjeta", ev.Tipo)
		}
		avisos, err = domain.Validar(et.def, et.tarjetas[ev.Tarjeta], ev)
		if err == nil {
			if padre, ok := domain.PadreDeEvento(ev); ok {
				err = domain.ValidarPadre(func(id string) *domain.Tarjeta { return et.tarjetas[id] }, ev.Tarjeta, padre)
			}
		}
		if err != nil {
			return Resultado{}, fmt.Errorf("%s %s: %w", ev.Tarjeta, ev.Tipo, err)
		}
	}
	final, err := h.confirmar(ctx, et, ev)
	return Resultado{Evento: final, Avisos: avisos}, err
}

// confirmar asigna Seq/Ts/ID, persiste, aplica y reparte. Requiere et.mu tomado.
func (h *Hub) confirmar(ctx context.Context, et *estadoTablero, ev domain.Evento) (domain.Evento, error) {
	ev.Seq = et.seq + 1
	ev.Ts = h.reloj().UTC()
	if ev.ID == "" {
		ev.ID = domain.NuevoID()
	}
	if ev.HostOrigen == "" {
		ev.HostOrigen = h.host
	}
	if err := h.store.Append(ctx, ev.Tablero, []domain.Evento{ev}); err != nil {
		return domain.Evento{}, fmt.Errorf("persistir: %w", err)
	}
	if err := et.aplicar(ev); err != nil {
		// El evento ya está en el log y pasó la validación: un fallo aquí es un bug
		// de proyección. Se devuelve para que se vea, el log manda.
		return ev, fmt.Errorf("proyectar seq %d: %w", ev.Seq, err)
	}
	et.repartir(ev)
	return ev, nil
}

func (et *estadoTablero) aplicar(ev domain.Evento) error {
	et.seq = ev.Seq
	switch ev.Tipo {
	case domain.EvTableroCreado, domain.EvTableroConfigurado:
		var p domain.PayloadTablero
		if err := ev.Decodificar(&p); err != nil {
			return err
		}
		et.def = p.Tablero
		return nil
	case domain.EvTarjetaCreada:
		t := &domain.Tarjeta{ID: ev.Tarjeta}
		if err := domain.Aplicar(et.def, t, ev); err != nil {
			return err
		}
		et.tarjetas[t.ID] = t
		if n := correlativo(et.def.Prefijo, t.ID); n > et.ultimoN {
			et.ultimoN = n
		}
		return nil
	}
	t, ok := et.tarjetas[ev.Tarjeta]
	if !ok {
		return domain.ErrTarjetaNoExiste
	}
	return domain.Aplicar(et.def, t, ev)
}

// validarConfig impide quitar columnas con tarjetas dentro o cambiar el prefijo.
func (et *estadoTablero) validarConfig(ev domain.Evento) error {
	var p domain.PayloadTablero
	if err := ev.Decodificar(&p); err != nil {
		return err
	}
	if err := p.Tablero.Validar(); err != nil {
		return err
	}
	if p.Tablero.ID != et.def.ID || p.Tablero.Prefijo != et.def.Prefijo {
		return fmt.Errorf("no se puede cambiar el id ni el prefijo del tablero")
	}
	for _, t := range et.tarjetas {
		if p.Tablero.Indice(t.Estado) < 0 {
			return fmt.Errorf("%w: %s en %s", ErrColumnaOcupada, t.ID, t.Estado)
		}
	}
	return nil
}

func correlativo(prefijo, id string) int {
	n, err := strconv.Atoi(strings.TrimPrefix(id, prefijo+"-"))
	if err != nil {
		return 0
	}
	return n
}

func (h *Hub) tablero(id string) (*estadoTablero, error) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	et, ok := h.tableros[id]
	if !ok {
		return nil, ErrTableroNoExiste
	}
	return et, nil
}

// ---- Lecturas (devuelven copias) ----

// Tablero devuelve la definición y el cursor actual.
func (h *Hub) Tablero(id string) (domain.Tablero, uint64, error) {
	et, err := h.tablero(id)
	if err != nil {
		return domain.Tablero{}, 0, err
	}
	et.mu.Lock()
	defer et.mu.Unlock()
	return et.def, et.seq, nil
}

// Tarjeta devuelve una copia profunda de la tarjeta.
func (h *Hub) Tarjeta(tablero, id string) (domain.Tarjeta, error) {
	et, err := h.tablero(tablero)
	if err != nil {
		return domain.Tarjeta{}, err
	}
	et.mu.Lock()
	defer et.mu.Unlock()
	t, ok := et.tarjetas[id]
	if !ok {
		return domain.Tarjeta{}, domain.ErrTarjetaNoExiste
	}
	return copiar(t), nil
}

// Tarjetas devuelve copias de todas las tarjetas del tablero, ordenadas por id.
func (h *Hub) Tarjetas(tablero string) ([]domain.Tarjeta, error) {
	et, err := h.tablero(tablero)
	if err != nil {
		return nil, err
	}
	et.mu.Lock()
	defer et.mu.Unlock()
	out := make([]domain.Tarjeta, 0, len(et.tarjetas))
	for _, t := range et.tarjetas {
		out = append(out, copiar(t))
	}
	sort.Slice(out, func(i, j int) bool {
		ci, cj := correlativo(et.def.Prefijo, out[i].ID), correlativo(et.def.Prefijo, out[j].ID)
		if ci != cj {
			return ci < cj
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}
