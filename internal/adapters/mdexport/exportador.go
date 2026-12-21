package mdexport

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/hub"
)

// Exportador escribe una tarjeta por fichero: <Dir>/<tablero>/<ID>.md.
type Exportador struct {
	Dir string
}

// Ruta devuelve el fichero de una tarjeta.
func (e Exportador) Ruta(tablero, id string) string {
	return filepath.Join(e.Dir, seguro(tablero), seguro(id)+".md")
}

// seguro evita que un id con separadores escape del directorio.
func seguro(s string) string {
	s = strings.NewReplacer("/", "_", "\\", "_").Replace(s)
	if s == "" || s == "." || s == ".." {
		return "_"
	}
	return s
}

// Escribir renderiza la tarjeta y la guarda de forma atómica (tmp + rename)
// solo si el contenido cambió. No toca el fichero (ni su mtime) si es idéntico.
func (e Exportador) Escribir(t domain.Tarjeta, tab domain.Tablero) error {
	if e.Dir == "" {
		return errors.New("exportador sin directorio")
	}
	tablero := firstNonEmpty(tab.ID, t.Tablero)
	ruta := e.Ruta(tablero, t.ID)
	nuevo := Renderizar(t, tab)
	if actual, err := os.ReadFile(ruta); err == nil && bytes.Equal(actual, nuevo) {
		return nil
	}
	dir := filepath.Dir(ruta)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "."+seguro(t.ID)+".*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // no-op tras el rename
	if _, err := tmp.Write(nuevo); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), ruta)
}

// esperaReconexion es la pausa antes de volver a suscribirse tras un corte por lento.
var esperaReconexion = 100 * time.Millisecond

// Seguir se suscribe al tablero desde el seq 0 y reescribe cada tarjeta afectada
// por un evento. Agrupa los eventos que ya están en cola para escribir cada
// tarjeta una sola vez por tanda. Si el hub corta por suscriptor lento, vuelve a
// suscribirse desde el último seq procesado. Devuelve nil al cancelarse ctx.
func (e Exportador) Seguir(ctx context.Context, h *hub.Hub, tablero string) error {
	var cursor uint64
	for {
		sub, err := h.Suscribir(ctx, tablero, cursor)
		if err != nil {
			return err
		}
		cursor, err = e.consumir(ctx, h, tablero, sub, cursor)
		sub.Cancelar()
		if err != nil {
			return err
		}
		if ctx.Err() != nil {
			return nil
		}
		if !errors.Is(sub.Err(), hub.ErrSuscriptorLento) {
			return sub.Err()
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(esperaReconexion):
		}
	}
}

// consumir procesa la suscripción hasta que se cierre y devuelve el último seq tratado.
func (e Exportador) consumir(ctx context.Context, h *hub.Hub, tablero string, sub *hub.Suscripcion, cursor uint64) (uint64, error) {
	for {
		var ev domain.Evento
		var ok bool
		select {
		case <-ctx.Done():
			return cursor, nil
		case ev, ok = <-sub.Eventos:
		}
		if !ok {
			return cursor, nil
		}
		sucias := map[string]struct{}{}
		var orden []string
		marcar := func(ev domain.Evento) {
			cursor = ev.Seq
			if ev.Tarjeta == "" {
				return
			}
			if _, dup := sucias[ev.Tarjeta]; !dup {
				sucias[ev.Tarjeta] = struct{}{}
				orden = append(orden, ev.Tarjeta)
			}
		}
		marcar(ev)
	tanda:
		for {
			select {
			case ev, ok = <-sub.Eventos:
				if !ok {
					break tanda
				}
				marcar(ev)
			default:
				break tanda
			}
		}
		if len(orden) == 0 {
			continue
		}
		tab, _, err := h.Tablero(tablero)
		if err != nil {
			return cursor, err
		}
		for _, id := range orden {
			t, err := h.Tarjeta(tablero, id)
			if err != nil {
				return cursor, fmt.Errorf("exportar %s: %w", id, err)
			}
			if err := e.Escribir(t, tab); err != nil {
				return cursor, fmt.Errorf("exportar %s: %w", id, err)
			}
		}
	}
}
