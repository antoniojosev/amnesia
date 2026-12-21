package memoria

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"

	"github.com/antoniojosev/amnesia/internal/adapters/memstore"
	"github.com/antoniojosev/amnesia/internal/domain"
)

// Limpieza de lo que dejó el escáner de sesiones externas (eliminado el
// 2026-11-02). El escáner daba de alta con origen «externa» las sesiones que se
// abrían a mano fuera de amnesia y a cada una le creaba un hilo propio (marca
// ClaveHiloAuto). Esos hilos llenan la lista sin que nadie los use: aquí se
// archivan (no se borra nada: el hilo vuelve con la primera actividad) o se
// borran con todo lo suyo.

// maxSesionesImportado es cuántas sesiones se miran por hilo. Un hilo con más no
// es un hilo creado solo para una sesión suelta: no se toca.
const maxSesionesImportado = 500

// HiloImportado es un hilo que se archivó (o se archivaría) por venir solo del escáner.
type HiloImportado struct {
	Hilo     domain.Hilo `json:"hilo"`
	Sesiones int         `json:"sesiones"`
}

// ArchivarImportados archiva los hilos del workspace que trajo el escáner de
// sesiones externas: los que se crearon solos (ClaveHiloAuto), siguen abiertos o
// terminados y sin archivar, tienen al menos una sesión y todas sus sesiones son
// de origen «externa», ya terminadas y sin terminal de amnesia (nunca se
// retomaron desde amnesia). Un hilo terminado se reabre archivado: deja de pedir
// confirmación y sale de la lista igual que uno abierto. Con seco solo devuelve
// lo que haría, sin escribir nada.
func (s *Servicio) ArchivarImportados(ctx context.Context, workspace string, seco bool) ([]HiloImportado, error) {
	mem, err := s.Almacenes.De(workspace)
	if err != nil {
		return nil, err
	}
	elegidos, err := elegirImportados(ctx, mem, workspace, false)
	if err != nil {
		return nil, err
	}
	ahora := s.ahora()
	var out []HiloImportado
	for _, e := range elegidos {
		h := e.hilo
		if !seco {
			if h.Terminado() {
				_, err = mem.FijarEstadoHilo(ctx, h.ID, domain.HiloAbierto, ahora)
			}
			if err == nil {
				_, err = mem.ArchivarHilo(ctx, h.ID, ahora)
			}
			if err != nil {
				return out, fmt.Errorf("archivar el hilo importado %s: %w", h.ID, err)
			}
			if x, err := mem.Hilo(ctx, h.ID); err == nil {
				h = x
			}
		}
		out = append(out, HiloImportado{Hilo: h, Sesiones: len(e.sesiones)})
	}
	return out, nil
}

// HiloBorrado es un hilo importado que se borró (o se borraría) con todo lo suyo.
type HiloBorrado struct {
	Hilo     domain.Hilo      `json:"hilo"`
	Sesiones []string         `json:"sesiones"`
	Borrado  memstore.Borrado `json:"borrado"`
	// Archivos son las copias de transcript de esas sesiones dentro de la carpeta
	// de transcripts del workspace (las de fuera no se tocan nunca).
	Archivos []string `json:"archivos,omitempty"`
}

// BorrarImportados borra los hilos que trajo el escáner (el mismo criterio que
// ArchivarImportados, incluidos los ya archivados) con sus sesiones y todo lo que
// cuelga de ellas: cada hilo en su transacción (memstore.BorrarHiloConSesiones) y,
// tras confirmarla, las copias de sus transcripts que estén dentro de la carpeta
// de transcripts del workspace. Con seco no escribe nada y devuelve lo que borraría.
func (s *Servicio) BorrarImportados(ctx context.Context, workspace string, seco bool) ([]HiloBorrado, error) {
	mem, err := s.Almacenes.De(workspace)
	if err != nil {
		return nil, err
	}
	elegidos, err := elegirImportados(ctx, mem, workspace, true)
	if err != nil {
		return nil, err
	}
	dir, err := s.Almacenes.DirTranscripts(workspace)
	if err != nil {
		return nil, err
	}
	var out []HiloBorrado
	for _, e := range elegidos {
		b, err := mem.BorrarHiloConSesiones(ctx, e.hilo.ID, e.sesiones, seco)
		if err != nil {
			return out, fmt.Errorf("borrar el hilo importado %s: %w", e.hilo.ID, err)
		}
		hb := HiloBorrado{Hilo: e.hilo, Sesiones: e.sesiones, Borrado: b}
		for _, ruta := range s.copiasTranscript(workspace, dir, e.sesiones, b.Transcripts) {
			if !seco {
				if err := os.Remove(ruta); err != nil && !errors.Is(err, os.ErrNotExist) {
					return append(out, hb), fmt.Errorf("borrar la copia %s: %w", ruta, err)
				}
			}
			hb.Archivos = append(hb.Archivos, ruta)
		}
		out = append(out, hb)
	}
	return out, nil
}

// copiasTranscript devuelve, sin repetir, los archivos de transcript de las
// sesiones que existen y caen dentro de dir: las copias <id>.jsonl y .jsonl.gz y
// la ruta anotada en la sesión. Lo de fuera de dir no se devuelve nunca.
func (s *Servicio) copiasTranscript(workspace, dir string, sesiones, anotadas []string) []string {
	candidatas := slices.Clone(anotadas)
	for _, id := range sesiones {
		if jsonl, gz, err := s.rutasCopia(workspace, id); err == nil {
			candidatas = append(candidatas, jsonl, gz)
		}
	}
	vistas := map[string]bool{}
	var out []string
	for _, c := range candidatas {
		ruta, ok := dentroDe(dir, c)
		if !ok || vistas[ruta] {
			continue
		}
		vistas[ruta] = true
		out = append(out, ruta)
	}
	return out
}

// importado es un hilo elegido por elegirImportados, con sus sesiones.
type importado struct {
	hilo     domain.Hilo
	sesiones []string
}

// elegirImportados es el criterio único de los hilos que dejó el escáner: creados
// solos, abiertos o terminados (sin archivar, salvo con archivados) y con todas
// sus sesiones (al menos una) externas, terminadas y sin terminal.
func elegirImportados(ctx context.Context, mem *memstore.Store, workspace string, archivados bool) ([]importado, error) {
	hilos, err := mem.ListarHilos(ctx, workspace, "")
	if err != nil {
		return nil, err
	}
	var out []importado
	for _, h := range hilos {
		if (h.EstaArchivado() && !archivados) || (h.Estado != domain.HiloAbierto && h.Estado != domain.HiloTerminado) {
			continue
		}
		ses, ok, err := soloDelEscaner(ctx, mem, h.ID)
		if err != nil {
			return out, err
		}
		if ok {
			out = append(out, importado{hilo: h, sesiones: ses})
		}
	}
	return out, nil
}

// soloDelEscaner dice si el hilo se creó solo y todas sus sesiones (al menos una)
// las trajo el escáner. Devuelve también los ids de sus sesiones.
func soloDelEscaner(ctx context.Context, mem *memstore.Store, hilo string) ([]string, bool, error) {
	if _, auto := ordenHiloAuto(ctx, mem, hilo); !auto {
		return nil, false, nil
	}
	ses, err := mem.ListarSesiones(ctx, memstore.FiltroSesiones{Hilo: hilo, Limite: maxSesionesImportado + 1})
	if err != nil {
		return nil, false, err
	}
	if len(ses) == 0 || len(ses) > maxSesionesImportado {
		return nil, false, nil
	}
	ids := make([]string, 0, len(ses))
	for _, se := range ses {
		if se.Origen != domain.OrigenExterna || se.Viva() || se.Terminal != "" {
			return nil, false, nil
		}
		ids = append(ids, se.ID)
	}
	return ids, true, nil
}
