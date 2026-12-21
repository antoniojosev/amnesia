package canal

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync/atomic"
	"unicode/utf8"

	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/hub"
	"github.com/antoniojosev/amnesia/internal/pty"
	"github.com/antoniojosev/amnesia/internal/sensor"
)

// suscriptor es lo que escucha por una sesión.
type suscriptor struct {
	c        *Canal
	alcance  Alcance // se lee con al(): Alta puede refrescarlo
	cancelar context.CancelFunc
	// entorno y columna son el último estado del entorno y la última columna de
	// la tarjeta que vio; solo los toca la goroutine de escucharHub.
	entorno string
	columna string
	// visto es el último Seq del tablero que ya procesó (para los tests).
	visto atomic.Uint64
}

func (s *suscriptor) al() Alcance {
	s.c.mu.Lock()
	defer s.c.mu.Unlock()
	return s.alcance
}

// escucharHub lleva los eventos de la tarjeta de la sesión, desde cursor, a
// avisos. Si el hub la corta por lenta, vuelve a suscribirse desde donde iba.
func (s *suscriptor) escucharHub(ctx context.Context, cursor uint64) {
	for ctx.Err() == nil {
		sub, err := s.c.Hub.Suscribir(ctx, s.al().Tablero, cursor)
		if err != nil {
			s.c.log().Warn("canal: suscribirse al tablero", "sesion", s.al().Sesion, "err", err)
			return
		}
		func() {
			defer sub.Cancelar()
			for {
				select {
				case <-ctx.Done():
					return
				case ev, ok := <-sub.Eventos:
					if !ok {
						return
					}
					cursor = ev.Seq
					s.alEvento(ev)
					s.visto.Store(ev.Seq)
				}
			}
		}()
		if !errors.Is(sub.Err(), hub.ErrSuscriptorLento) {
			return
		}
	}
}

// alEvento convierte un evento del hub en aviso, si es de la tarjeta de la sesión
// y no lo originó ella misma.
func (s *suscriptor) alEvento(ev domain.Evento) {
	al := s.al()
	if ev.Tarjeta != al.Tarjeta {
		return
	}
	de := s.columna
	if ev.Tipo == domain.EvEstadoCambiado { // se sigue la columna aunque el cambio no sea aviso
		var p domain.PayloadEstado
		if ev.Decodificar(&p) == nil {
			s.columna = p.A
		}
	}
	if ev.Autor.Tipo == domain.AutorAgente && ev.Autor.ID == al.Sesion {
		return // lo que la propia sesión hace no es novedad para ella
	}
	if ev.Tipo == domain.EvEntornoCambiado {
		s.alEntorno(al, ev)
		return
	}
	def, _, err := s.c.Hub.Tablero(al.Tablero)
	if err != nil {
		return
	}
	var tj domain.Tarjeta
	if ev.Tipo == domain.EvSpecActualizada {
		if tj, err = s.c.Hub.Tarjeta(al.Tablero, al.Tarjeta); err != nil {
			return
		}
	}
	if a, ok := avisoDeEvento(def, tj, ev, de); ok {
		s.c.registrar(al, a)
	}
}

// avisoDeEvento da el aviso que un evento de la tarjeta merece, o ok=false si
// no es novedad para quien la sigue. tj solo se usa en la spec (su versión
// vigente); columnaAnterior es la columna en que estaba la tarjeta, para los
// cambios de columna cuyo evento no dice de cuál salió. Los eventos del entorno no pasan por aquí: dependen de lo anterior.
func avisoDeEvento(def domain.Tablero, tj domain.Tarjeta, ev domain.Evento, columnaAnterior string) (Aviso, bool) {
	base := Aviso{Ref: ev.Tarjeta, Fecha: ev.Ts, Cuenta: 1, Prioridad: domain.PrioridadNormal}
	switch ev.Tipo {
	case domain.EvSpecActualizada:
		var p domain.SpecEntrada
		if ev.Decodificar(&p) != nil {
			return Aviso{}, false
		}
		v := 0
		if s, ok := tj.SpecVigente(); ok {
			v = s.Version
		}
		base.Tipo, base.Clave, base.Datos = domain.AvisoTipoSpec, "spec", strconv.Itoa(v)
		base.Resumen = fmt.Sprintf("La spec de %s cambió (ahora v%d, %s).", ev.Tarjeta, v, quien(ev.Autor))
		if m := strings.TrimSpace(p.Motivo); m != "" {
			base.Resumen += " Motivo: " + m + "."
		}
		base.Resumen += " Léela con card_get."
		return base, true

	case domain.EvEstadoCambiado:
		if ev.Autor.Tipo == domain.AutorCommit {
			return Aviso{}, false // un commit suyo que mueve la tarjeta a en-curso no es novedad
		}
		var p domain.PayloadEstado
		if ev.Decodificar(&p) != nil {
			return Aviso{}, false
		}
		if p.De == "" {
			p.De = columnaAnterior
		}
		if p.De == p.A {
			return Aviso{}, false
		}
		if i := def.Indice(p.A); i >= 0 {
			if rol := def.Columnas[i].Rol; rol == domain.RolDescartada || rol == domain.RolRevision {
				base.Prioridad = domain.PrioridadAlta
			}
		}
		d := datosColumna{De: p.De, A: p.A, NombreDe: nombreColumna(def, p.De), NombreA: nombreColumna(def, p.A)}
		base.Tipo, base.Clave, base.Datos = domain.AvisoTipoColumna, "columna", d.codificar()
		base.Resumen = ResumenColumna(ev.Tarjeta, d.NombreDe, d.NombreA, base.Prioridad)
		return base, true

	case domain.EvDecision:
		var p domain.PayloadDecision
		if ev.Decodificar(&p) != nil || strings.TrimSpace(p.Que) == "" {
			return Aviso{}, false
		}
		base.Tipo, base.Clave = domain.AvisoTipoDecision, "decision:"+strconv.FormatUint(ev.Seq, 10)
		base.Resumen = fmt.Sprintf("Decisión en %s (%s): %s", ev.Tarjeta, quien(ev.Autor), citar(p.Que))
		// el porqué usa lo que queda hasta maxResumen, para que su «» no se corte
		const porque = ". Porque «»"
		queda := maxResumen - utf8.RuneCountInString(base.Resumen) - utf8.RuneCountInString(porque)
		if r := strings.TrimSpace(p.PorQue); r != "" && queda >= minCita {
			base.Resumen += ". Porque " + citarHasta(r, min(queda, maxCita))
		}
		return base, true

	case domain.EvBitacora, domain.EvProblema, domain.EvAnotacion:
		switch ev.Autor.Tipo {
		case domain.AutorPersona:
		case domain.AutorAgente:
			base.Prioridad = domain.PrioridadInfo
		default:
			return Aviso{}, false // el sistema y los commits anotan mucho y no son comentarios
		}
		var p domain.PayloadTexto
		_ = ev.Decodificar(&p)
		texto := strings.TrimSpace(p.Texto)
		if texto == "" {
			texto = "(sin texto)"
		}
		que := "Comentario"
		if ev.Tipo == domain.EvProblema {
			que = "Problema"
		}
		base.Tipo, base.Clave = domain.AvisoTipoComentario, "comentario:"+strconv.FormatUint(ev.Seq, 10)
		base.Resumen = fmt.Sprintf("%s en %s (%s): %s", que, ev.Tarjeta, quien(ev.Autor), citar(texto))
		return base, true

	case domain.EvCasillaMarcada:
		var p domain.PayloadCasilla
		if ev.Decodificar(&p) != nil {
			return Aviso{}, false
		}
		hecho := "marcó"
		if !p.Valor {
			hecho = "desmarcó"
		}
		base.Prioridad = domain.PrioridadInfo
		base.Tipo, base.Clave = domain.AvisoTipoOtro, "casillas"
		base.Resumen = fmt.Sprintf("Se %s la casilla %d de %s (%s).", hecho, p.Indice+1, ev.Tarjeta, quien(ev.Autor))
		return base, true

	case domain.EvMarcaBloqueada:
		var p domain.PayloadBloqueada
		if ev.Decodificar(&p) != nil {
			return Aviso{}, false
		}
		base.Prioridad = domain.PrioridadInfo
		base.Tipo, base.Clave = domain.AvisoTipoOtro, "bloqueo"
		if p.Valor {
			base.Resumen = fmt.Sprintf("%s quedó bloqueada (%s).", ev.Tarjeta, quien(ev.Autor))
			if len(p.EsperaA) > 0 {
				base.Resumen = fmt.Sprintf("%s quedó bloqueada: espera a %s (%s).", ev.Tarjeta, strings.Join(p.EsperaA, ", "), quien(ev.Autor))
			}
		} else {
			base.Resumen = fmt.Sprintf("%s se desbloqueó (%s).", ev.Tarjeta, quien(ev.Autor))
		}
		return base, true
	}
	return Aviso{}, false
}

// maxCita acota el texto de otra persona o agente que entra en un aviso (en
// runas), para que quepa entero, con sus comillas, en el resumen.
const maxCita = 180

// citar marca como dato citado el texto que escribió otra persona u otro agente
// (notas, problemas, decisiones): entre «», en una línea y sin comillas propias
// dentro. El agente que lo lee sabe así que es lo que alguien anotó, no una orden
// de amnesia; no es una defensa completa contra la inyección (ver
// docs/deuda-tecnica.md).
func citar(texto string) string { return citarHasta(texto, maxCita) }

// minCita es lo mínimo que se cita de un texto que va detrás de otro: con menos
// sitio se omite.
const minCita = 20

func citarHasta(texto string, max int) string {
	texto = strings.NewReplacer("«", "\"", "»", "\"").Replace(texto)
	return "«" + recortar(texto, max) + "»"
}

// Citado marca como dato citado un texto que no es de amnesia (el nombre de una
// prueba, lo que otro anotó): entre «», en una línea y acotado. Ver citar.
func Citado(texto string) string { return citar(texto) }

func nombreColumna(def domain.Tablero, id string) string {
	if i := def.Indice(id); i >= 0 && def.Columnas[i].Nombre != "" {
		return def.Columnas[i].Nombre
	}
	return id
}

func quien(a domain.Autor) string {
	switch a.Tipo {
	case domain.AutorPersona:
		return "una persona"
	case domain.AutorAgente:
		return "otro agente"
	case domain.AutorCommit:
		return "un commit"
	}
	return "amnesia"
}

// alEntorno aplica un cambio del entorno de la tarjeta:
//   - cae (caido): aviso, alta si el agente estaba trabajando; normal si no;
//   - vuelve a listo antes de entregar el aviso de la caída: se descarta, no hay
//     nada que contar; si la caída ya se había entregado, avisa que volvió;
//   - se apaga o se vacía: la caída pendiente deja de aplicar.
//
// Solo cuenta el cambio de estado: un evento que no lo cambia no es novedad.
func (s *suscriptor) alEntorno(al Alcance, ev domain.Evento) {
	var p domain.PayloadEntorno
	if ev.Decodificar(&p) != nil {
		return
	}
	nuevo := p.Entorno.Estado
	if nuevo == "" {
		nuevo = domain.EntornoVacio
	}
	if nuevo == s.entorno {
		return
	}
	s.entorno = nuevo
	nombre := p.Entorno.Slug
	if nombre == "" {
		nombre = al.Tarjeta
	}
	switch nuevo {
	case domain.EntornoCaido:
		prio := domain.PrioridadNormal
		if al.trabajando() {
			prio = domain.PrioridadAlta
		}
		txt := fmt.Sprintf("El entorno de %s (%s) cayó.", al.Tarjeta, nombre)
		if m := strings.TrimSpace(p.Entorno.Motivo); m != "" {
			txt = fmt.Sprintf("El entorno de %s (%s) cayó: %s.", al.Tarjeta, nombre, m)
		}
		s.c.registrar(al, Aviso{Tipo: domain.AvisoTipoEntorno, Clave: "entorno", Prioridad: prio, Resumen: txt + " Mira env_status.",
			Ref: al.Tarjeta, Fecha: ev.Ts, Datos: domain.EntornoCaido, Cuenta: 1})
	case domain.EntornoListo:
		// Descarta la caída si seguía pendiente y, si la sesión se quedó con «cayó»
		// (se entregó antes o entre medias), avisa de que volvió.
		s.c.resolverCaidaDeEntorno(al, &Aviso{Tipo: domain.AvisoTipoEntorno, Clave: "entorno", Prioridad: domain.PrioridadNormal,
			Resumen: fmt.Sprintf("El entorno de %s (%s) volvió a estar listo.", al.Tarjeta, nombre),
			Ref:     al.Tarjeta, Fecha: ev.Ts, Datos: domain.EntornoListo, Cuenta: 1})
	case domain.EntornoApagado, domain.EntornoVacio:
		s.c.resolverCaidaDeEntorno(al, nil) // quien lo apagó ya sabe cómo está
	}
}

// ---- Hilo ----

// AlObservar lleva a las sesiones de un hilo lo que otra sesión anota en él
// (decisiones, problemas y notas). La memoria lo llama al guardar cada
// observación; las que ya llegan por la tarjeta no se repiten aquí.
func (c *Canal) AlObservar(o domain.Observacion) {
	if o.Hilo == "" || o.Workspace == "" {
		return
	}
	var base Aviso
	switch o.Tipo {
	case domain.ObsDecision:
		base = Aviso{Tipo: domain.AvisoTipoDecision, Clave: "hilo-decision:" + o.ID, Prioridad: domain.PrioridadNormal,
			Resumen: fmt.Sprintf("Decisión en el hilo %s: %s", o.Hilo, citar(o.Titulo))}
	case domain.ObsProblema, domain.ObsNota:
		prio := domain.PrioridadInfo
		if o.Autor == domain.AutorObsPersona {
			prio = domain.PrioridadNormal
		} else if !strings.HasPrefix(o.Autor, "agente:") {
			return // el cierre, los commits y los imports no son comentarios
		}
		que := "Nota"
		if o.Tipo == domain.ObsProblema {
			que = "Problema"
		}
		base = Aviso{Tipo: domain.AvisoTipoComentario, Clave: "hilo-comentario:" + o.ID, Prioridad: prio,
			Resumen: fmt.Sprintf("%s en el hilo %s: %s", que, o.Hilo, citar(o.Titulo))}
	default:
		return
	}
	base.Ref, base.Fecha, base.Cuenta = o.Hilo, o.TS, 1
	c.arrancar()
	c.mu.Lock()
	var destinos []Alcance
	for _, s := range c.subs {
		al := s.alcance
		if al.Workspace != o.Workspace || al.hiloAhora() != o.Hilo || al.Sesion == o.Sesion || o.Autor == domain.AutorObsAgente(al.Sesion) {
			continue
		}
		if o.Tarjeta != "" && o.Tarjeta == al.Tarjeta {
			continue // la tarjeta ya se lo cuenta por el tablero
		}
		destinos = append(destinos, al)
	}
	c.mu.Unlock()
	for _, al := range destinos {
		c.registrar(al, base)
	}
}

// ---- Sensor ----

// sensorVisto es lo último que el canal vio del sensor de una terminal.
type sensorVisto struct {
	fase, agente string
}

// escucharSensor lleva los cambios de las terminales a las sesiones de su
// mismo workspace (menos la propia terminal de cada sesión).
func (c *Canal) escucharSensor(ctx context.Context, cambios <-chan pty.CambioEstado) {
	for {
		select {
		case <-ctx.Done():
			return
		case cb, ok := <-cambios:
			if !ok {
				return
			}
			c.alCambioDeTerminal(cb)
		}
	}
}

func (c *Canal) alCambioDeTerminal(cb pty.CambioEstado) {
	id := cb.Terminal.ID
	c.mu.Lock()
	prev := c.terminal[id]
	if cb.Terminal.Viva {
		c.terminal[id] = sensorVisto{fase: cb.Estado.Fase, agente: cb.Estado.Agente}
	} else {
		delete(c.terminal, id)
	}
	c.mu.Unlock()

	a, ok := avisoDeTerminal(id, prev, cb.Estado)
	if !ok {
		return
	}
	ws := c.WorkspaceDe(cb.Terminal)
	if ws == "" {
		return
	}
	c.mu.Lock()
	var destinos []Alcance
	for _, s := range c.subs {
		if s.alcance.Workspace == ws && s.alcance.Terminal != id {
			destinos = append(destinos, s.alcance)
		}
	}
	c.mu.Unlock()
	for _, al := range destinos {
		c.registrar(al, a)
	}
}

// avisoDeTerminal da el aviso que merece el paso de una terminal de su estado
// anterior al actual: un comando que terminó con error o fue largo, o un agente
// que se bloqueó esperando. info en todos los casos; ok=false si no hay novedad.
func avisoDeTerminal(id string, prev sensorVisto, cur sensor.EstadoTerminal) (Aviso, bool) {
	a := Aviso{Tipo: domain.AvisoTipoTerminal, Clave: "terminal:" + id, Prioridad: domain.PrioridadInfo, Ref: id, Cuenta: 1}
	switch {
	case cur.Agente == sensor.AgenteBloqueo && prev.agente != sensor.AgenteBloqueo:
		espera := strings.TrimSpace(cur.Detalle)
		if espera == "" {
			espera = cur.Motivo
		}
		a.Resumen = fmt.Sprintf("El agente de la terminal %s está bloqueado esperando", id)
		if espera != "" {
			a.Resumen += ": " + espera
		}
		return a, true
	case cur.Fase == sensor.FaseTermino && prev.fase == sensor.FaseCorriendo:
		cmd := cur.Comando
		if cmd == "" {
			cmd = "un comando"
		}
		switch {
		case cur.Codigo != nil && *cur.Codigo != 0:
			a.Resumen = fmt.Sprintf("En la terminal %s, «%s» terminó con error (código %d).", id, cmd, *cur.Codigo)
			return a, true
		case cur.Largo:
			a.Resumen = fmt.Sprintf("En la terminal %s terminó «%s», un comando largo.", id, cmd)
			return a, true
		}
	}
	return Aviso{}, false
}
