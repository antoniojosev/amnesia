package sensor

import (
	"os"
	"time"
)

// gracia es cuánto se sigue esperando la respuesta a la pregunta una vez que llegó
// la de DA1: el daemon contesta desde otra goroutine y la terminal que dibuja
// (xterm.js) contesta DA1 por el navegador, así que no hay garantía de orden. Más
// que un viaje por el WebSocket local, menos que lo que una persona nota.
const gracia = 60 * time.Millisecond

// Preguntar hace la pregunta de OSC 7600 por la terminal f (el /dev/tty de quien
// pregunta) y espera la respuesta como mucho tope. Escribe la pregunta y, detrás,
// DA1: una terminal que no conoce 7600 contesta DA1 y se deja de esperar enseguida.
// ok=false si no hay respuesta (el daemon no contestó, la terminal no es de amnesia,
// no se pudo poner la terminal en modo crudo o la versión no se entiende).
//
// Deja la terminal como estaba y, aunque haya respuesta, no vuelve hasta ver también
// la de DA1 (o hasta agotar el tope): el daemon contesta antes que la terminal, y la
// respuesta a DA1 que llegara después se la leería como teclado quien tenga la terminal
// en modo crudo (un agente). Al volver no queda ninguna goroutine leyendo f si el
// descriptor admite plazos de lectura (una PTY o un terminal los admite); si no los
// admite, quien llama debe cerrar f al terminar, porque la lectura no se puede
// interrumpir y seguiría consumiendo la entrada de la persona.
func Preguntar(f *os.File, tope time.Duration) (ctx ContextoPregunta, ok bool) {
	restaurar, hay := ponerRaw(f)
	if !hay {
		return ContextoPregunta{}, false
	}
	defer restaurar()
	if _, err := f.WriteString(Pregunta7600 + ConsultaDA1); err != nil {
		return ContextoPregunta{}, false
	}
	// La lectura de una terminal se bloquea sin plazo: se hace en otra goroutine con un
	// plazo en el descriptor para poder interrumpirla al salir.
	limite := time.Now().Add(tope)
	conPlazo := f.SetReadDeadline(limite) == nil
	trozos := make(chan []byte, 8)
	go func() {
		defer close(trozos)
		buf := make([]byte, 4096)
		for {
			n, err := f.Read(buf)
			if n > 0 {
				trozos <- append([]byte(nil), buf[:n]...)
			}
			if err != nil {
				return
			}
		}
	}()
	// Al salir se vence el plazo (despierta la lectura en curso), se espera a que la
	// goroutine termine y solo entonces se quita el plazo: así nadie se queda leyendo la
	// entrada de la persona. El tope de la espera cubre un descriptor que no responde.
	defer func() {
		if !conPlazo {
			return
		}
		_ = f.SetReadDeadline(time.Now())
		fin := time.After(100 * time.Millisecond)
		for {
			select {
			case _, abierto := <-trozos:
				if !abierto {
					_ = f.SetReadDeadline(time.Time{})
					return
				}
			case <-fin:
				return
			}
		}
	}()
	espera := time.NewTimer(tope)
	defer espera.Stop()
	var leido []byte
	aDA1 := false
	// respuesta guarda la de 7600 en cuanto está completa: se sigue leyendo hasta DA1.
	var respuesta *ContextoPregunta
	var respuestaOK bool
	for len(leido) < maxRespuesta {
		select {
		case t, abierto := <-trozos:
			if !abierto {
				return resultado(respuesta, respuestaOK)
			}
			leido = append(leido, t...)
		case <-espera.C:
			return resultado(respuesta, respuestaOK)
		}
		if respuesta == nil {
			if c, bien, completa := Respuesta7600(leido); completa {
				respuesta, respuestaOK = &c, bien
			}
		}
		if !aDA1 && TieneRespuestaDA1(leido) {
			aDA1 = true
			if respuesta != nil {
				return resultado(respuesta, respuestaOK)
			}
			// La terminal ya procesó la pregunta: si no hay respuesta, no la habrá (o está en
			// camino, de ahí la gracia). Se acorta la espera, nunca se alarga.
			if g := time.Until(limite); g > gracia {
				g = gracia
				if !espera.Stop() {
					select {
					case <-espera.C:
					default:
					}
				}
				espera.Reset(g)
				if conPlazo {
					_ = f.SetReadDeadline(time.Now().Add(g))
				}
			}
		} else if aDA1 && respuesta != nil {
			return resultado(respuesta, respuestaOK)
		}
	}
	return resultado(respuesta, respuestaOK)
}

func resultado(c *ContextoPregunta, ok bool) (ContextoPregunta, bool) {
	if c == nil {
		return ContextoPregunta{}, false
	}
	return *c, ok
}
