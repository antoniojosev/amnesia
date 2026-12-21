package memoria

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/antoniojosev/amnesia/internal/adapters/memstore"
	"github.com/antoniojosev/amnesia/internal/domain"
)

// Hilos: crear, cerrar, asignar una sesión a uno, sugerir uno al cierre y
// pasarlo a tarjeta. Un hilo agrupa las sesiones de un mismo tema que no llegan
// a ser tarjeta: la sesión que se abre en un hilo recibe lo de las anteriores
// (ver Paquete). Sin modelo: la sugerencia es por coincidencia de términos con
// lo que cada hilo abierto ya tiene (plan B8).

// Errores de los hilos. Un hilo que no existe es memstore.ErrNoEncontrado.
var (
	ErrHiloCerrado   = errors.New("el hilo está confirmado (cerrado)")
	ErrHiloDuplicado = errors.New("ya hay un hilo abierto con ese nombre")
	ErrYaEsTarjeta   = errors.New("ya se convirtió en tarjeta")
)

// maxSugeridos son los hilos que se devuelven al sugerir.
const maxSugeridos = 3

// Topes de lo que se lee de una sesión para decidir qué hilo le toca.
const (
	maxTurnosParaHilo  = 30
	maxPromptParaHilo  = 400 // bytes de cada mensaje
	maxObsParaHilo     = 50
	obsPorHiloSugerido = 10
)

// ClaveHiloTarjeta es la clave de meta que anota en qué tarjeta se convirtió un hilo.
func ClaveHiloTarjeta(hilo string) string { return "hilo_tarjeta:" + hilo }

// CrearHilo da de alta un hilo abierto en el workspace. El nombre no puede
// repetir el de otro hilo abierto (sin importar mayúsculas ni acentos).
func (s *Servicio) CrearHilo(ctx context.Context, workspace, nombre string, repos []string) (domain.Hilo, error) {
	mem, err := s.Almacenes.De(workspace)
	if err != nil {
		return domain.Hilo{}, err
	}
	h, err := domain.NuevoHilo(workspace, nombre, repos, s.ahora())
	if err != nil {
		return domain.Hilo{}, err
	}
	s.muHilos.Lock()
	defer s.muHilos.Unlock()
	abiertos, err := mem.ListarHilos(ctx, workspace, domain.HiloAbierto)
	if err != nil {
		return domain.Hilo{}, err
	}
	for _, a := range abiertos {
		if domain.MismoNombreDeHilo(a.Nombre, h.Nombre) {
			return domain.Hilo{}, fmt.Errorf("%w: «%s» (%s)", ErrHiloDuplicado, a.Nombre, a.ID)
		}
	}
	if err := mem.GuardarHilo(ctx, h); err != nil {
		return domain.Hilo{}, err
	}
	return releerHilo(ctx, mem, h), nil
}

// releerHilo devuelve el hilo tal como quedó guardado (con su número y su última
// actividad); si no se puede leer, el que se tenía.
func releerHilo(ctx context.Context, mem *memstore.Store, h domain.Hilo) domain.Hilo {
	if x, err := mem.Hilo(ctx, h.ID); err == nil {
		return x
	}
	return h
}

// HiloNuevo es un hilo que se abre desde la interfaz («Nuevo · Hilo»).
type HiloNuevo struct {
	// Nombre es el del hilo; vacío = sale del primer mensaje (Mensaje o, si no
	// hay, el primero que escriba la persona en su sesión) y mientras tanto lleva
	// uno provisional con el nombre de la carpeta o del repo.
	Nombre string
	Repos  []string
	// Carpeta es donde se trabaja (la del repo o un worktree propio).
	Carpeta string
	// Repo es el repo del hilo, para el nombre provisional.
	Repo string
	// Mensaje es el primer mensaje que recibirá el agente, si lo hay.
	Mensaje string
}

// AbrirHilo da de alta un hilo abierto con su carpeta. Con nombre, como
// CrearHilo (sin repetir el de otro abierto); sin él, uno sacado del mensaje o
// uno provisional que el primer mensaje de su sesión reemplaza (el mismo
// mecanismo que el hilo de una sesión suelta). No es un hilo «creado solo»: no se
// propone unirlo a otro.
func (s *Servicio) AbrirHilo(ctx context.Context, workspace string, n HiloNuevo) (domain.Hilo, error) {
	nombre := strings.TrimSpace(n.Nombre)
	if nombre != "" {
		h, err := s.CrearHilo(ctx, workspace, nombre, n.Repos)
		if err != nil || n.Carpeta == "" {
			return h, err
		}
		mem, err := s.Almacenes.De(workspace)
		if err != nil {
			return h, err
		}
		h.Carpeta = n.Carpeta
		if err := mem.GuardarHilo(ctx, h); err != nil {
			return h, err
		}
		return releerHilo(ctx, mem, h), nil
	}
	mem, err := s.Almacenes.De(workspace)
	if err != nil {
		return domain.Hilo{}, err
	}
	sugerido, delMensaje := nombreSugerido(n.Mensaje, n.Carpeta, n.Repo)
	s.muHilos.Lock()
	abiertos, err := mem.ListarHilos(ctx, workspace, domain.HiloAbierto)
	if err != nil {
		s.muHilos.Unlock()
		return domain.Hilo{}, err
	}
	h, err := domain.NuevoHilo(workspace, domain.NombreLibreDeHilo(sugerido, abiertos), n.Repos, s.ahora())
	if err != nil {
		s.muHilos.Unlock()
		return domain.Hilo{}, err
	}
	h.Carpeta = n.Carpeta
	err = mem.GuardarHilo(ctx, h)
	s.muHilos.Unlock()
	if err != nil {
		return domain.Hilo{}, err
	}
	if !delMensaje {
		if err := mem.PonerMeta(ctx, ClaveHiloNombreProvisional(h.ID), h.Nombre); err != nil {
			return releerHilo(ctx, mem, h), err
		}
	}
	return releerHilo(ctx, mem, h), nil
}

// Hilos devuelve los hilos del workspace, el más reciente primero. Con estado
// vacío, todos; con domain.HiloAbierto, los abiertos a la vista; con
// memstore.HiloArchivado, los abiertos archivados por falta de actividad; con
// domain.HiloTerminado o domain.HiloConfirmado («cerrado» también vale), los de
// ese estado.
func (s *Servicio) Hilos(ctx context.Context, workspace, estado string) ([]domain.Hilo, error) {
	estado = domain.NormalizarEstadoHilo(estado)
	switch estado {
	case "", domain.HiloAbierto, domain.HiloTerminado, domain.HiloConfirmado, memstore.HiloArchivado:
	default:
		return nil, fmt.Errorf("%w: estado de hilo %q desconocido (abierto, archivado, terminado o confirmado)", domain.ErrMemoriaInvalida, estado)
	}
	mem, err := s.Almacenes.De(workspace)
	if err != nil {
		return nil, err
	}
	return mem.ListarHilos(ctx, workspace, estado)
}

// Hilo resuelve una referencia a un hilo del workspace: su id, su clave
// («NUB-H12», ver domain.ClaveHilo; el prefijo no se comprueba) o, si no es
// ninguna de las dos, su nombre (sin importar mayúsculas ni acentos). Si el nombre lo llevan
// varios hilos, gana el abierto; dos abiertos con el mismo nombre no pueden
// existir (CrearHilo lo impide). Un id de otro workspace no existe aquí.
func (s *Servicio) Hilo(ctx context.Context, workspace, ref string) (domain.Hilo, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return domain.Hilo{}, fmt.Errorf("%w: falta el hilo", domain.ErrMemoriaInvalida)
	}
	mem, err := s.Almacenes.De(workspace)
	if err != nil {
		return domain.Hilo{}, err
	}
	h, err := mem.Hilo(ctx, ref)
	if err == nil && h.Workspace == workspace {
		return h, nil
	}
	if err != nil && !errors.Is(err, memstore.ErrNoEncontrado) {
		return domain.Hilo{}, err
	}
	if _, n, ok := domain.NumeroDeClaveHilo(ref); ok {
		h, err := mem.HiloPorNumero(ctx, workspace, n)
		if err == nil {
			return h, nil
		}
		if !errors.Is(err, memstore.ErrNoEncontrado) {
			return domain.Hilo{}, err
		}
	}
	todos, err := mem.ListarHilos(ctx, workspace, "")
	if err != nil {
		return domain.Hilo{}, err
	}
	var hallado *domain.Hilo
	for i := range todos { // del más reciente al más antiguo
		if !domain.MismoNombreDeHilo(todos[i].Nombre, ref) {
			continue
		}
		if hallado == nil || (!hallado.Abierto() && todos[i].Abierto()) {
			hallado = &todos[i]
		}
	}
	if hallado == nil {
		return domain.Hilo{}, fmt.Errorf("%w: hilo %q", memstore.ErrNoEncontrado, ref)
	}
	return *hallado, nil
}

// CerrarHilo confirma el hilo (lo da por cerrado): deja de ofrecerse al abrir
// sesiones y de sugerirse. Sus sesiones y observaciones siguen siendo suyas.
// Confirmar uno ya confirmado no hace nada. Es lo mismo que ConfirmarHilo.
func (s *Servicio) CerrarHilo(ctx context.Context, workspace, ref string) (domain.Hilo, error) {
	return s.cambiarEstadoHilo(ctx, workspace, ref, domain.HiloConfirmado)
}

// ConfirmarHilo da el hilo por cerrado (de abierto, terminado o archivado).
func (s *Servicio) ConfirmarHilo(ctx context.Context, workspace, ref string) (domain.Hilo, error) {
	return s.cambiarEstadoHilo(ctx, workspace, ref, domain.HiloConfirmado)
}

// TerminarHilo lo marca terminado: el agente dice que ya está y la persona lo
// confirma o lo reabre. Solo se termina uno abierto (también el archivado); uno
// confirmado da ErrHiloCerrado y uno ya terminado no cambia.
func (s *Servicio) TerminarHilo(ctx context.Context, workspace, ref string) (domain.Hilo, error) {
	return s.cambiarEstadoHilo(ctx, workspace, ref, domain.HiloTerminado)
}

// ReabrirHilo lo vuelve a abrir y a la vista (de terminado, confirmado o
// archivado). Un hilo que ya se convirtió en tarjeta no se reabre: su trabajo
// sigue en la tarjeta (ErrYaEsTarjeta).
func (s *Servicio) ReabrirHilo(ctx context.Context, workspace, ref string) (domain.Hilo, error) {
	h, err := s.Hilo(ctx, workspace, ref)
	if err != nil {
		return domain.Hilo{}, err
	}
	if _, tj, ok, err := s.TarjetaDeHilo(ctx, workspace, h.ID); err != nil {
		return domain.Hilo{}, err
	} else if ok {
		return domain.Hilo{}, fmt.Errorf("%w: el hilo «%s» ya es la tarjeta %s", ErrYaEsTarjeta, h.Nombre, tj)
	}
	return s.cambiarEstadoHilo(ctx, workspace, h.ID, domain.HiloAbierto)
}

// cambiarEstadoHilo lleva el hilo al estado pedido, si hace falta.
func (s *Servicio) cambiarEstadoHilo(ctx context.Context, workspace, ref, estado string) (domain.Hilo, error) {
	h, err := s.Hilo(ctx, workspace, ref)
	if err != nil {
		return domain.Hilo{}, err
	}
	switch {
	case estado == domain.HiloTerminado && h.Estado == domain.HiloConfirmado:
		return domain.Hilo{}, fmt.Errorf("%w: «%s» (%s)", ErrHiloCerrado, h.Nombre, h.ID)
	case h.Estado == estado && (estado != domain.HiloAbierto || !h.EstaArchivado()):
		return h, nil
	}
	mem, err := s.Almacenes.De(workspace)
	if err != nil {
		return domain.Hilo{}, err
	}
	return mem.FijarEstadoHilo(ctx, h.ID, estado, s.ahora())
}

// HiloDeSesion devuelve el hilo al que pertenece la sesión según la memoria
// (vacío si no tiene) y si la memoria conoce la sesión: con ok falso el vacío no
// dice nada y quien llama conserva lo que sabía.
func (s *Servicio) HiloDeSesion(ctx context.Context, workspace, sesion string) (hilo string, ok bool, err error) {
	mem, err := s.Almacenes.De(workspace)
	if err != nil {
		return "", false, err
	}
	se, err := mem.Sesion(ctx, sesion)
	if errors.Is(err, memstore.ErrNoEncontrado) {
		return "", false, nil
	}
	return se.Hilo, err == nil, err
}

// InicioDeSesion devuelve cuándo empezó la sesión según la memoria y si la
// memoria la conoce: con ok falso la fecha vacía no dice nada.
func (s *Servicio) InicioDeSesion(ctx context.Context, workspace, sesion string) (inicio time.Time, ok bool, err error) {
	mem, err := s.Almacenes.De(workspace)
	if err != nil {
		return time.Time{}, false, err
	}
	se, err := mem.Sesion(ctx, sesion)
	if errors.Is(err, memstore.ErrNoEncontrado) {
		return time.Time{}, false, nil
	}
	return se.Inicio, err == nil, err
}

// AsignarHilo pone la sesión en el hilo ref (id, clave o nombre). Con ref vacío la
// saca de su hilo. El hilo debe admitir sesiones (abierto o terminado; uno
// terminado se reabre: hay trabajo otra vez). Las observaciones que la sesión
// ya escribió pasan al hilo: así lo que dejó el cierre cuenta para las
// sesiones siguientes del hilo. Borra la sugerencia pendiente de la sesión.
// Un hilo limitado a otros repos que el de la sesión se rechaza con
// domain.ErrMemoriaInvalida, igual que thread_list y la sugerencia no lo ofrecen;
// una sesión sin repo no se compara. Devuelve la sesión ya asignada y el hilo
// (vacío si la sacó).
func (s *Servicio) AsignarHilo(ctx context.Context, workspace, sesion, ref string) (domain.Sesion, domain.Hilo, error) {
	mem, err := s.Almacenes.De(workspace)
	if err != nil {
		return domain.Sesion{}, domain.Hilo{}, err
	}
	anterior := ""
	if prev, err := mem.Sesion(ctx, sesion); err == nil {
		anterior = prev.Hilo
	}
	var h domain.Hilo
	if strings.TrimSpace(ref) != "" {
		if h, err = s.Hilo(ctx, workspace, ref); err != nil {
			return domain.Sesion{}, domain.Hilo{}, err
		}
		if !h.AdmiteSesiones() {
			return domain.Sesion{}, domain.Hilo{}, fmt.Errorf("%w: «%s» (%s)", ErrHiloCerrado, h.Nombre, h.ID)
		}
		cur, err := mem.Sesion(ctx, sesion)
		if err != nil {
			return domain.Sesion{}, domain.Hilo{}, err
		}
		if cur.Repo != "" && !h.AplicaARepo(cur.Repo) {
			return domain.Sesion{}, domain.Hilo{}, fmt.Errorf("%w: el hilo «%s» es de %s y la sesión es del repo %s",
				domain.ErrMemoriaInvalida, h.Nombre, strings.Join(h.Repos, ", "), cur.Repo)
		}
	}
	se, _, err := mem.AsignarHilo(ctx, sesion, h.ID, s.ahora())
	if err != nil {
		return domain.Sesion{}, domain.Hilo{}, err
	}
	if h.Terminado() {
		if x, err := mem.FijarEstadoHilo(ctx, h.ID, domain.HiloAbierto, s.ahora()); err == nil {
			h = x
		}
	}
	if err := mem.PonerMeta(ctx, ClaveHiloSugerido(sesion), ""); err != nil { // la confirmó (o la descartó)
		return se, h, fmt.Errorf("limpiar la sugerencia de hilo: %w", err)
	}
	if anterior != "" && anterior != h.ID {
		s.soltarHiloAuto(ctx, mem, anterior)
	}
	return se, h, nil
}

// HiloSugerido devuelve el hilo que el cierre (o el alta de la sesión suelta)
// dejó sugerido, si sigue valiendo: la sesión admite sugerencia (ver
// admiteSugerencia) y el hilo sigue abierto y a la vista.
func (s *Servicio) HiloSugerido(ctx context.Context, workspace, sesion string) (domain.Hilo, bool, error) {
	mem, err := s.Almacenes.De(workspace)
	if err != nil {
		return domain.Hilo{}, false, err
	}
	id, ok, err := mem.Meta(ctx, ClaveHiloSugerido(sesion))
	if err != nil || !ok || id == "" {
		return domain.Hilo{}, false, err
	}
	se, err := mem.Sesion(ctx, sesion)
	if errors.Is(err, memstore.ErrNoEncontrado) || (err == nil && !s.admiteSugerencia(ctx, mem, se)) {
		return domain.Hilo{}, false, nil
	}
	if err != nil {
		return domain.Hilo{}, false, err
	}
	h, err := mem.Hilo(ctx, id)
	if errors.Is(err, memstore.ErrNoEncontrado) || (err == nil && (!h.Activo() || h.Workspace != workspace || h.ID == se.Hilo)) {
		return domain.Hilo{}, false, nil
	}
	return h, err == nil, err
}

// CandidatosDeHilo puntúa los hilos abiertos del repo de la sesión según lo que
// se trabajó en ella: su resumen (si el cierre ya lo hizo), lo que escribió y lo
// que pidió la persona. Cada hilo acumula los términos que acertaron en su
// nombre y, con una búsqueda FTS5 acotada al hilo, en lo que ya guarda; un hilo
// que se trabaja en la carpeta de la sesión cuenta aunque no coincidan palabras.
// Vacío si la sesión no admite sugerencia (ya tiene hilo, salvo uno creado solo
// para ella, o cuelga de una tarjeta) o si no hay nada que comparar. Devuelve todos los candidatos con su puntaje, no solo
// los que llegan al mínimo (ver HilosSugeridos).
func (s *Servicio) CandidatosDeHilo(ctx context.Context, workspace, sesion string) ([]domain.CandidatoHilo, error) {
	mem, err := s.Almacenes.De(workspace)
	if err != nil {
		return nil, err
	}
	se, err := mem.Sesion(ctx, sesion)
	if err != nil {
		return nil, err
	}
	if !s.admiteSugerencia(ctx, mem, se) {
		return nil, nil
	}
	carpeta := domain.CarpetaDeSesion(se)
	terminos := TerminosDePrompt(s.textoDeSesionParaHilo(ctx, mem, se))
	if len(terminos) == 0 && carpeta == "" {
		return nil, nil
	}
	hilos, err := s.HilosAbiertos(ctx, workspace, se.Repo)
	if err != nil {
		return nil, err
	}
	// Una sesión con el hilo que se creó solo para ella no se une a otro hilo creado
	// solo y más nuevo: si no, dos sesiones de la misma carpeta se propondrían
	// mutuamente. (Uno hecho a mano sí cuenta, sea cual sea su edad.)
	propio, esAuto := int64(0), false
	if se.Hilo != "" {
		propio, esAuto = ordenHiloAuto(ctx, mem, se.Hilo)
	}
	consulta := strings.Join(terminos, " ")
	tokens := memstore.TokensConsulta(consulta)
	out := make([]domain.CandidatoHilo, 0, len(hilos))
	for _, h := range hilos {
		if h.ID == se.Hilo { // el hilo que se creó solo para esta sesión no es candidato de sí mismo
			continue
		}
		if esAuto {
			if orden, auto := ordenHiloAuto(ctx, mem, h.ID); auto && orden > propio {
				continue // otro hilo creado solo y más nuevo: es él quien se une a este
			}
		}
		c := domain.CandidatoHilo{Hilo: h, MismaCarpeta: domain.MismaCarpeta(h.Carpeta, carpeta)}
		if len(terminos) > 0 {
			enNombre := tokensAcertados(tokens, h.Nombre)
			rs, err := mem.Buscar(ctx, memstore.Consulta{
				Workspace: workspace, Q: consulta, Cualquiera: true, Hilo: h.ID, Limite: obsPorHiloSugerido,
			})
			if err != nil {
				return nil, err
			}
			enContenido := map[string]bool{}
			for _, r := range rs {
				for t := range tokensAcertados(tokens, r.Observacion.Titulo+" "+r.Observacion.Texto+" "+r.Observacion.Tema) {
					if !enNombre[t] {
						enContenido[t] = true
					}
				}
			}
			c.EnNombre, c.EnContenido = len(enNombre), len(enContenido)
		}
		out = append(out, c)
	}
	return out, nil
}

// textoDeSesionParaHilo junta lo que dice de qué trató la sesión: el resumen
// del cierre, los títulos de lo que escribió y los mensajes de la persona.
func (s *Servicio) textoDeSesionParaHilo(ctx context.Context, mem *memstore.Store, se domain.Sesion) string {
	var b strings.Builder
	b.WriteString(se.Resumen + "\n")
	if rs, err := mem.Buscar(ctx, memstore.Consulta{Workspace: se.Workspace, Sesion: se.ID, Limite: maxObsParaHilo}); err == nil {
		for _, r := range rs {
			b.WriteString(r.Observacion.Tema + " " + r.Observacion.Titulo + "\n")
		}
	}
	if ts, err := mem.Turnos(ctx, se.ID); err == nil {
		if len(ts) > maxTurnosParaHilo {
			ts = ts[:maxTurnosParaHilo]
		}
		for _, t := range ts {
			b.WriteString(recortar(t.Prompt, maxPromptParaHilo) + "\n")
		}
	}
	return b.String()
}

// SugerirHilos devuelve los hilos abiertos que más se parecen a lo trabajado en
// la sesión (a lo sumo tres), el mejor primero. No asigna nada.
func (s *Servicio) SugerirHilos(ctx context.Context, workspace, sesion string) ([]domain.CandidatoHilo, error) {
	cands, err := s.CandidatosDeHilo(ctx, workspace, sesion)
	if err != nil {
		return nil, err
	}
	return domain.HilosSugeridos(cands, maxSugeridos), nil
}

// SugerirHiloPorTerminos deja anotado el mejor hilo candidato para la sesión
// (ver SugerirHilos) para que la persona lo confirme. Devuelve su id, o "" si
// ninguno alcanza el puntaje mínimo (en ese caso no toca la sugerencia que hubiera).
func (s *Servicio) SugerirHiloPorTerminos(ctx context.Context, workspace, sesion string) (string, error) {
	sug, err := s.SugerirHilos(ctx, workspace, sesion)
	if err != nil || len(sug) == 0 {
		return "", err
	}
	return sug[0].Hilo.ID, s.SugerirHilo(ctx, workspace, sesion, sug[0].Hilo.ID)
}

// TarjetaDeHilo dice en qué tarjeta se convirtió el hilo («tablero/tarjeta»
// descompuesto), si ya se convirtió.
func (s *Servicio) TarjetaDeHilo(ctx context.Context, workspace, hilo string) (tablero, tarjeta string, ok bool, err error) {
	mem, err := s.Almacenes.De(workspace)
	if err != nil {
		return "", "", false, err
	}
	v, hay, err := mem.Meta(ctx, ClaveHiloTarjeta(hilo))
	if err != nil || !hay {
		return "", "", false, err
	}
	tablero, tarjeta, ok = strings.Cut(v, "/")
	return tablero, tarjeta, ok && tarjeta != "", nil
}

// AsignarATarjeta cuelga de la tarjeta, retroactivamente, lo del hilo (o de la
// sesión) que aún no tiene tarjeta: sus sesiones y sus observaciones. Si el
// origen es un hilo, anota en cuál tarjeta quedó, para no convertirlo dos
// veces. Devuelve lo que cambió, para que quien llama lo refleje en el tablero.
func (s *Servicio) AsignarATarjeta(ctx context.Context, workspace string, o memstore.OrigenTarjeta, tablero, tarjeta string) (memstore.Traspaso, error) {
	mem, err := s.Almacenes.De(workspace)
	if err != nil {
		return memstore.Traspaso{}, err
	}
	t, err := mem.AsignarTarjeta(ctx, o, tablero, tarjeta)
	if err != nil {
		return memstore.Traspaso{}, err
	}
	if o.Hilo != "" {
		if err := mem.PonerMeta(ctx, ClaveHiloTarjeta(o.Hilo), tablero+"/"+tarjeta); err != nil {
			return t, fmt.Errorf("anotar la tarjeta del hilo: %w", err)
		}
	}
	return t, nil
}
