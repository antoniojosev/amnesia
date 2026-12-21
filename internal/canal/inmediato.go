package canal

import (
	"context"
	"fmt"
	"time"

	"github.com/antoniojosev/amnesia/internal/domain"
)

// Entrega inmediata: los avisos de prioridad alta no esperan al siguiente
// mensaje de la persona si hay a quién empujárselos al momento (el servidor de
// canal de Claude, ver internal/transport/mcpcanal). Lo que no se puede empujar
// —nadie escuchando, el envío falla, la cuota de la hora se agotó— sigue
// pendiente y llega por el camino de siempre.

// SuscribirAltas avisa por el canal devuelto, sin bloquear, cada vez que la
// sesión recibe un aviso alta nuevo. Quien llama lee entonces con EntregarAltas.
// soltar deja de escuchar. El canal es de un solo hueco: varias señales seguidas
// se juntan en una.
func (c *Canal) SuscribirAltas(sesion string) (<-chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	c.muAltas.Lock()
	if c.altas == nil {
		c.altas = map[string]map[chan struct{}]struct{}{}
	}
	if c.altas[sesion] == nil {
		c.altas[sesion] = map[chan struct{}]struct{}{}
	}
	c.altas[sesion][ch] = struct{}{}
	c.muAltas.Unlock()
	return ch, func() {
		c.muAltas.Lock()
		defer c.muAltas.Unlock()
		delete(c.altas[sesion], ch)
		if len(c.altas[sesion]) == 0 {
			delete(c.altas, sesion)
		}
	}
}

func (c *Canal) despertarAltas(sesion string) {
	c.muAltas.Lock()
	defer c.muAltas.Unlock()
	for ch := range c.altas[sesion] {
		select {
		case ch <- struct{}{}:
		default: // ya hay una señal sin leer
		}
	}
}

// EntregarAltas le da a enviar los avisos alta pendientes de la sesión que caben
// en el presupuesto y, solo si enviar no falla, los da por entregados: un envío
// fallido los deja pendientes para el siguiente mensaje. Todo bajo el mismo
// cerrojo que Entregar, así que un aviso nunca llega por los dos caminos. Lo que
// no es alta, y lo alta que no cabe en la cuota de la hora, se queda pendiente
// (nunca se empuja resumido). Devuelve lo enviado; vacío si no había nada.
//
// enviar corre con el cerrojo del canal tomado: debe ser rápido y acotarse con un
// plazo.
func (c *Canal) EntregarAltas(ctx context.Context, sesion string, enviar func(Entrega) error) (Entrega, error) {
	al, ok := c.Alcance(sesion)
	if !ok {
		return Entrega{}, fmt.Errorf("%w: %s", ErrSesionDesconocida, sesion)
	}
	mem, err := c.Memoria.De(al.Workspace)
	if err != nil {
		return Entrega{}, err
	}
	c.muAvisos.Lock()
	defer c.muAvisos.Unlock()
	ahora := c.ahora()
	vigentes, err := c.vigentes(ctx, mem, sesion, Opciones{}, ahora, true)
	if err != nil {
		return Entrega{}, err
	}
	var altas []Aviso
	for _, a := range vigentes {
		if a.Prioridad == domain.PrioridadAlta {
			altas = append(altas, a)
		}
	}
	if len(altas) == 0 {
		return Entrega{}, nil
	}
	ya, err := mem.ContarAvisosEntregados(ctx, sesion, ahora.Add(-time.Hour))
	if err != nil {
		return Entrega{}, err
	}
	e := Seleccionar(altas, ya, c.Presupuesto)
	e.Resumidos = nil
	if len(e.Completos) == 0 {
		return Entrega{}, nil
	}
	if err := enviar(e); err != nil {
		return Entrega{}, err
	}
	if _, err := mem.MarcarAvisosEntregados(ctx, sesion, ids(e.Completos), ahora, false); err != nil {
		return e, err
	}
	return e, nil
}
