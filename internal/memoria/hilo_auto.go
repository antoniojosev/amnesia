package memoria

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"

	"github.com/antoniojosev/amnesia/internal/adapters/memstore"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/sensor"
)

// El hilo de trabajo de una sesión suelta. Una sesión que no cuelga de una
// tarjeta ni de un hilo (la que se abre en un workspace sin tarjeta) recibe un
// hilo propio con un
// nombre sugerido y la carpeta donde se trabaja; si algún hilo abierto se parece
// (misma carpeta o palabras en común) se propone unirla a él, y la persona
// decide. Unir la sesión al otro hilo deja vacío el hilo creado solo, y se borra.
// Los hilos que se crean solos se distinguen por una marca en meta, sin columnas
// nuevas.

// ClaveHiloAuto marca un hilo que se creó solo para una sesión suelta. Su valor es
// el número de orden de creación entre los hilos creados solos del workspace (1,
// 2, 3…), que no se repite aunque dos nazcan en el mismo milisegundo.
func ClaveHiloAuto(hilo string) string { return "hilo_auto:" + hilo }

// claveOrdenHilosAuto es el contador de los hilos creados solos.
const claveOrdenHilosAuto = "hilo_auto_orden"

// ordenHiloAuto devuelve el número de orden del hilo creado solo, y false si el
// hilo no se creó solo.
func ordenHiloAuto(ctx context.Context, mem *memstore.Store, hilo string) (int64, bool) {
	v, ok, err := mem.Meta(ctx, ClaveHiloAuto(hilo))
	if err != nil || !ok {
		return 0, false
	}
	n, err := strconv.ParseInt(v, 10, 64)
	return n, err == nil && n > 0
}

// ClaveHiloAutoSesion anota (con el id del hilo) que a esa sesión ya se le creó
// un hilo: si la persona la saca de él, no se le vuelve a crear otro.
func ClaveHiloAutoSesion(sesion string) string { return "hilo_auto_sesion:" + sesion }

// ClaveHiloNombreProvisional guarda el nombre que se le puso a un hilo creado
// solo antes de que hubiera un primer mensaje (el de la carpeta). Cuando el primer
// mensaje llega, el hilo se renombra con él.
func ClaveHiloNombreProvisional(hilo string) string { return "hilo_nombre_provisional:" + hilo }

// HiloAsegurado es lo que dejó AsegurarHilo.
type HiloAsegurado struct {
	// Hilo es el hilo de la sesión (vacío si no le toca: cuelga de una tarjeta,
	// viene de un import, es antigua o la persona ya la sacó de uno creado solo).
	Hilo domain.Hilo `json:"hilo"`
	// Creado dice que este llamado creó el hilo.
	Creado bool `json:"creado"`
	// Propuesto es el hilo abierto al que se propone unir la sesión, si alguno se
	// parece.
	Propuesto *domain.CandidatoHilo `json:"propuesto,omitempty"`
}

// diasArchivarHilos son los días sin actividad del plazo de archivado.
func (s *Servicio) diasArchivarHilos() int {
	if s.ArchivarHilosDias > 0 {
		return s.ArchivarHilosDias
	}
	return domain.ArchivarHiloDias
}

// hiloAutoSolo dice si el hilo de la sesión se creó solo y es solo suyo: nadie
// más se ha unido. Mientras sea así, la sesión sigue admitiendo que se le
// proponga otro hilo.
func hiloAutoSolo(ctx context.Context, mem *memstore.Store, se domain.Sesion) bool {
	if se.Hilo == "" {
		return false
	}
	if _, auto := ordenHiloAuto(ctx, mem, se.Hilo); !auto {
		return false
	}
	ses, err := mem.ListarSesiones(ctx, memstore.FiltroSesiones{Hilo: se.Hilo, Limite: 2})
	return err == nil && len(ses) == 1 && ses[0].ID == se.ID
}

// HiloAutoSoloDe dice si el hilo de la sesión se creó solo y es solo suyo (nadie
// más se ha unido). Un hilo así nace vacío: para lo que se muestra por omisión
// (mem_timeline, el paquete de inicio) se trata como si la sesión no tuviera
// hilo, así no esconde lo que el repo ya tiene guardado.
func (s *Servicio) HiloAutoSoloDe(ctx context.Context, workspace, sesion string) (bool, error) {
	mem, err := s.Almacenes.De(workspace)
	if err != nil {
		return false, err
	}
	se, err := mem.Sesion(ctx, sesion)
	if errors.Is(err, memstore.ErrNoEncontrado) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return hiloAutoSolo(ctx, mem, se), nil
}

// HiloEsAuto dice si el hilo se creó solo para una sesión suelta.
func (s *Servicio) HiloEsAuto(ctx context.Context, workspace, hilo string) (bool, error) {
	mem, err := s.Almacenes.De(workspace)
	if err != nil {
		return false, err
	}
	_, auto := ordenHiloAuto(ctx, mem, hilo)
	return auto, nil
}

// AdmiteSugerenciaDeHilo dice si a la sesión se le puede proponer un hilo ahora
// (ver admiteSugerencia). Una sesión que la memoria no conoce, no.
func (s *Servicio) AdmiteSugerenciaDeHilo(ctx context.Context, workspace, sesion string) (bool, error) {
	mem, err := s.Almacenes.De(workspace)
	if err != nil {
		return false, err
	}
	se, err := mem.Sesion(ctx, sesion)
	if errors.Is(err, memstore.ErrNoEncontrado) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return s.admiteSugerencia(ctx, mem, se), nil
}

// admiteSugerencia dice si a la sesión se le puede proponer un hilo: no cuelga de
// una tarjeta y no tiene hilo, o solo tiene el que se creó solo para ella.
func (s *Servicio) admiteSugerencia(ctx context.Context, mem *memstore.Store, se domain.Sesion) bool {
	if se.AdmiteSugerenciaDeHilo() {
		return true
	}
	return se.Tarjeta == "" && hiloAutoSolo(ctx, mem, se)
}

// AsegurarHilo da hilo a una sesión suelta que no lo tiene y deja anotado el hilo
// al que se propone unirla, si alguno se parece (ver SugerenciaDeHilo del
// servicio de la app). Es idempotente y barata cuando no hay nada que hacer: no
// toca una sesión con tarjeta, con hilo, importada ni terminada hace más del
// plazo de archivado (no tendría a la vista un hilo que se archivaría al
// momento), y a una sesión que ya tuvo un hilo creado solo no le crea otro aunque
// la persona la haya sacado de él.
func (s *Servicio) AsegurarHilo(ctx context.Context, workspace, sesion string) (HiloAsegurado, error) {
	mem, err := s.Almacenes.De(workspace)
	if err != nil {
		return HiloAsegurado{}, err
	}
	defer s.bloquear(sesion)()
	se, err := mem.Sesion(ctx, sesion)
	if err != nil {
		return HiloAsegurado{}, err
	}
	if se.Hilo != "" {
		h, err := mem.Hilo(ctx, se.Hilo)
		if errors.Is(err, memstore.ErrNoEncontrado) {
			return HiloAsegurado{}, nil
		}
		return HiloAsegurado{Hilo: h}, err
	}
	if se.Tarjeta != "" || se.Origen == domain.OrigenImport {
		return HiloAsegurado{}, nil
	}
	if _, ya, err := mem.Meta(ctx, ClaveHiloAutoSesion(sesion)); err != nil || ya {
		return HiloAsegurado{}, err
	}
	if !se.Viva() && se.Fin.Before(domain.ArchivarAntesDe(s.ahora(), s.diasArchivarHilos())) {
		return HiloAsegurado{}, nil
	}

	// El candidato se calcula antes de crear el hilo propio, para no encontrarse a sí mismo.
	cands, err := s.SugerirHilos(ctx, workspace, sesion)
	if err != nil {
		return HiloAsegurado{}, err
	}
	prompt := ""
	if ts, err := mem.Turnos(ctx, sesion); err == nil && len(ts) > 0 {
		prompt = ts[0].Prompt
	}
	nombre, delMensaje := nombreSugerido(prompt, domain.CarpetaDeSesion(se), se.Repo)

	s.muHilos.Lock()
	abiertos, err := mem.ListarHilos(ctx, workspace, domain.HiloAbierto)
	if err != nil {
		s.muHilos.Unlock()
		return HiloAsegurado{}, err
	}
	h, err := domain.NuevoHilo(workspace, domain.NombreLibreDeHilo(nombre, abiertos), nil, s.ahora())
	if err != nil {
		s.muHilos.Unlock()
		return HiloAsegurado{}, err
	}
	h.Carpeta, h.UltimoAgente, h.Resumen = domain.CarpetaDeSesion(se), se.Herramienta, se.Resumen
	err = mem.GuardarHilo(ctx, h)
	s.muHilos.Unlock()
	if err != nil {
		return HiloAsegurado{}, err
	}
	// Son varias escrituras, y la marca de la sesión va la última: es la que impide
	// que se le cree otro hilo. Si algo falla antes de que la sesión quede en su
	// hilo, se deshace lo hecho para no dejar un hilo huérfano en la lista ni una
	// sesión que ya no recibe nunca uno.
	if alojada, err := s.alojarEnHiloAuto(ctx, mem, h, sesion, !delMensaje); err != nil {
		if !alojada {
			s.deshacerHiloAuto(ctx, mem, h.ID)
		}
		return HiloAsegurado{}, err
	}
	out := HiloAsegurado{Hilo: releerHilo(ctx, mem, h), Creado: true}
	if len(cands) > 0 {
		out.Propuesto = &cands[0]
		if err := s.SugerirHilo(ctx, workspace, sesion, cands[0].Hilo.ID); err != nil {
			return out, err
		}
	}
	return out, nil
}

// alojarEnHiloAuto marca el hilo recién creado como creado solo, guarda su nombre
// provisional si hace falta, mete la sesión en él y, al final, anota que a esa
// sesión ya se le creó un hilo. Devuelve si la sesión llegó a quedar en el hilo,
// para que quien falle sepa si todavía puede deshacerlo.
func (s *Servicio) alojarEnHiloAuto(ctx context.Context, mem *memstore.Store, h domain.Hilo, sesion string, provisional bool) (alojada bool, err error) {
	orden, err := mem.ActualizarMeta(ctx, claveOrdenHilosAuto, func(actual string) (string, error) {
		n, _ := strconv.ParseInt(actual, 10, 64)
		return strconv.FormatInt(n+1, 10), nil
	})
	if err != nil {
		return false, err
	}
	if err := mem.PonerMeta(ctx, ClaveHiloAuto(h.ID), orden); err != nil {
		return false, err
	}
	if provisional {
		if err := mem.PonerMeta(ctx, ClaveHiloNombreProvisional(h.ID), h.Nombre); err != nil {
			return false, err
		}
	}
	if _, _, err := mem.AsignarHilo(ctx, sesion, h.ID, s.ahora()); err != nil {
		return false, err
	}
	return true, mem.PonerMeta(ctx, ClaveHiloAutoSesion(sesion), h.ID)
}

// deshacerHiloAuto borra el hilo recién creado (si sigue vacío) y sus marcas. Es de
// mejor esfuerzo: un fallo se anota en el registro.
func (s *Servicio) deshacerHiloAuto(ctx context.Context, mem *memstore.Store, hilo string) {
	if _, err := mem.BorrarHiloVacio(ctx, hilo); err != nil {
		slog.Default().Warn("deshacer el hilo creado solo", "hilo", hilo, "err", err)
		return
	}
	for _, k := range []string{ClaveHiloAuto(hilo), ClaveHiloNombreProvisional(hilo)} {
		if err := mem.BorrarMeta(ctx, k); err != nil {
			slog.Default().Warn("limpiar la marca del hilo deshecho", "hilo", hilo, "err", err)
		}
	}
}

// alPrimerMensaje se llama con el primer mensaje de una sesión (con su candado
// ya tomado): si su hilo se creó solo con el nombre de la carpeta, lo renombra
// con lo que la persona pidió y vuelve a mirar si algún hilo se parece, ahora que
// hay palabras. Es de mejor esfuerzo: un fallo se anota en el registro y no
// impide registrar el turno.
func (s *Servicio) alPrimerMensaje(ctx context.Context, mem *memstore.Store, workspace, sesion, prompt string) {
	err := func() error {
		se, err := mem.Sesion(ctx, sesion)
		if err != nil || se.Hilo == "" || se.Tarjeta != "" {
			return nil // sin sesión conocida o sin hilo no hay nada que renombrar
		}
		provisional, ok, err := mem.Meta(ctx, ClaveHiloNombreProvisional(se.Hilo))
		if err != nil || !ok {
			return err
		}
		if err := mem.BorrarMeta(ctx, ClaveHiloNombreProvisional(se.Hilo)); err != nil {
			return err
		}
		h, err := mem.Hilo(ctx, se.Hilo)
		if err != nil || h.Nombre != provisional {
			return err // la persona le puso otro nombre: se respeta
		}
		if nombre, delMensaje := nombreSugerido(prompt, "", ""); delMensaje {
			s.muHilos.Lock()
			abiertos, err := mem.ListarHilos(ctx, workspace, domain.HiloAbierto)
			if err == nil {
				otros := abiertos[:0:0]
				for _, a := range abiertos {
					if a.ID != h.ID {
						otros = append(otros, a)
					}
				}
				err = mem.RenombrarHilo(ctx, h.ID, domain.NombreLibreDeHilo(nombre, otros))
			}
			s.muHilos.Unlock()
			if err != nil {
				return err
			}
		}
		_, err = s.SugerirHiloPorTerminos(ctx, workspace, sesion)
		return err
	}()
	if err != nil {
		slog.Default().Warn("nombrar el hilo de la sesión con su primer mensaje", "sesion", sesion, "err", err)
	}
}

// soltarHiloAuto borra el hilo si se creó solo y se quedó sin nadie (la sesión
// que lo originó se unió a otro hilo o la sacaron). Un hilo con sesiones u
// observaciones, o creado a mano, no se toca. Es de mejor esfuerzo.
func (s *Servicio) soltarHiloAuto(ctx context.Context, mem *memstore.Store, hilo string) {
	if _, auto := ordenHiloAuto(ctx, mem, hilo); !auto {
		return
	}
	borrado, err := mem.BorrarHiloVacio(ctx, hilo)
	if err != nil {
		slog.Default().Warn("borrar el hilo creado solo que quedó vacío", "hilo", hilo, "err", err)
		return
	}
	if !borrado {
		return
	}
	for _, k := range []string{ClaveHiloAuto(hilo), ClaveHiloNombreProvisional(hilo)} {
		if err := mem.BorrarMeta(ctx, k); err != nil {
			slog.Default().Warn("limpiar la marca del hilo borrado", "hilo", hilo, "err", err)
		}
	}
}

// ArchivarInactivos archiva los hilos abiertos del workspace sin actividad desde
// hace más de ArchivarHilosDias días (14 por defecto): ninguna sesión viva ni
// iniciada o terminada en ese plazo, ni observaciones nuevas. Archivar solo los
// saca de la lista de hilos abiertos y de lo que se sugiere; no borra nada, y el
// hilo vuelve con la primera actividad (retomar una sesión suya o asignarle
// una). Devuelve los hilos que archivó.
func (s *Servicio) ArchivarInactivos(ctx context.Context, workspace string) ([]domain.Hilo, error) {
	mem, err := s.Almacenes.De(workspace)
	if err != nil {
		return nil, err
	}
	ahora := s.ahora()
	ids, err := mem.HilosInactivos(ctx, workspace, domain.ArchivarAntesDe(ahora, s.diasArchivarHilos()))
	if err != nil {
		return nil, err
	}
	var out []domain.Hilo
	for _, id := range ids {
		cambio, err := mem.ArchivarHilo(ctx, id, ahora)
		if err != nil {
			return out, fmt.Errorf("archivar hilos inactivos: %w", err)
		}
		if !cambio {
			continue
		}
		if h, err := mem.Hilo(ctx, id); err == nil {
			out = append(out, h)
		}
	}
	return out, nil
}

// nombreSugerido es domain.NombreSugeridoDeHilo con el prompt tachado: el nombre
// se ve en la UI y en thread_list, y un token pegado en el primer mensaje no debe
// quedar como nombre del hilo.
func nombreSugerido(prompt, carpeta, repo string) (string, bool) {
	return domain.NombreSugeridoDeHilo(sensor.Tachar(prompt), carpeta, repo)
}
