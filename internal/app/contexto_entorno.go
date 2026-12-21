package app

import (
	"context"
	"time"

	"github.com/antoniojosev/amnesia/internal/agente"
	"github.com/antoniojosev/amnesia/internal/canal"
	"github.com/antoniojosev/amnesia/internal/domain"
)

// plazoEntornoInicio es lo más que SessionStart espera a observar el entorno: el
// hook tiene un tope de 10 s y el agente debe arrancar aunque el entorno no conteste.
const plazoEntornoInicio = 3 * time.Second

// plazoErroresSenal es lo más que la señal espera a la herramienta de errores: si
// no contesta a tiempo, no hay línea de errores (el agente los pide con env_errors).
const plazoErroresSenal = 1500 * time.Millisecond

// seccionEntorno es lo que el contexto de arranque dice del entorno de la tarjeta
// de la sesión: solo la señal mínima, y solo si hay algo que decir (el entorno
// cayó, fallan los tests, hay errores nuevos desde que empezó la sesión), con cómo
// pedir el detalle. Un entorno sano no deja ni una línea: las herramientas env_*
// ya las tiene el agente en su lista de herramientas. Vacía si la sesión no cuelga
// de una tarjeta o este daemon no lanza entornos. Nunca falla hacia el agente.
func (c Contextos) seccionEntorno(s agente.Sesion) string {
	if c.Trabajo == nil || c.Trabajo.Entornos == nil || s.Tarjeta == "" || s.Tablero == "" {
		return ""
	}
	ctx, cancelar := context.WithTimeout(context.Background(), plazoEntornoInicio)
	defer cancelar()
	o, ok := c.Trabajo.ofertaEntorno(ctx, s.Tablero, s.Tarjeta, s.ID)
	if !ok {
		return ""
	}
	return "\n## Entorno de la tarjeta\n" + o.Linea() + "\n"
}

// ofertaEntorno pregunta al selector del canal si al agente que empieza (o sigue,
// tras compactar) en esa tarjeta hay que decirle algo del entorno. clave
// identifica a quien pregunta (su sesión o su terminal): de ella sale desde cuándo
// empezó, para los errores nuevos. ok=false: nada que decir, o no se pudo saber.
func (t *Trabajo) ofertaEntorno(ctx context.Context, tablero, tarjeta, clave string) (canal.Oferta, bool) {
	ahora := t.ahora()
	inicio := t.inicioDe(clave, ahora) // se fija aunque hoy no haga falta: es el arranque de quien pregunta
	en, err := t.EntornoTarjeta(ctx, tablero, tarjeta)
	if err != nil {
		return canal.Oferta{}, false
	}
	d := DatosSenalEntorno{Estado: en.Estado, Motivo: en.Motivo, Desde: en.UltimaActiv}
	if t.Entornos != nil {
		d.Tests = t.Entornos.UltimosTests(tablero, tarjeta)
		// Preguntar a la herramienta de errores solo tiene sentido si el entorno está
		// (o debería estar) en marcha; así la señal no arranca nada por sí sola.
		if domain.EstadoEnMarcha(en.Estado) {
			d.ErroresNuevos, d.Ultimo = t.Entornos.erroresDesde(ctx, tablero, tarjeta, inicio)
		}
	}
	for _, o := range canal.Elegir(canal.Situacion{Hechos: map[canal.Bloque]canal.Hecho{canal.BloqueEntorno: HechoEntorno(d, ahora)}}) {
		if o.Bloque == canal.BloqueEntorno {
			return o, true
		}
	}
	return canal.Oferta{}, false
}

// inicioDe es cuándo empezó quien pregunta con esa clave: la primera vez que
// preguntó (el arranque), y esa misma hora las siguientes (al compactar o
// reanudar). Se olvida cuando la sesión o la terminal se dan de baja.
func (t *Trabajo) inicioDe(clave string, ahora time.Time) time.Time {
	if clave == "" {
		return ahora
	}
	v, _ := t.iniciosSesion.LoadOrStore(clave, ahora)
	return v.(time.Time)
}

func (t *Trabajo) olvidarInicio(clave string) {
	if t != nil && clave != "" {
		t.iniciosSesion.Delete(clave)
	}
}

// erroresDesde cuenta los errores sin resolver de la tarjeta cuya última aparición
// es posterior a desde, y cuándo fue la última. Cero si no hay herramienta de
// errores, el entorno no tiene proyecto o no contesta antes de plazoErroresSenal.
//
// ErroresEntorno.Estado toma primero el cerrojo del entorno, que también tienen
// Crear (el up, para meter SENTRY_DSN) y el resto de operaciones de errores, cada
// una con plazos de hasta un minuto, y esa espera no mira el contexto. Por eso la
// consulta va en su propia goroutine y aquí solo se espera hasta el plazo: pasado,
// se sigue sin la línea de errores y la goroutine acaba sola cuando suelte el
// cerrojo (su contexto ya está cancelado).
func (e *Entornos) erroresDesde(ctx context.Context, tablero, tarjeta string, desde time.Time) (int, time.Time) {
	if e == nil || e.Errores == nil {
		return 0, time.Time{}
	}
	ctx, cancelar := context.WithTimeout(ctx, plazoErroresSenal)
	defer cancelar()
	type lectura struct {
		r   RespuestaErrores
		err error
	}
	salida := make(chan lectura, 1) // con hueco: la goroutine nunca se queda esperando a nadie
	go func() {
		r, err := e.Errores.Estado(ctx, tablero, tarjeta)
		salida <- lectura{r, err}
	}()
	var l lectura
	select {
	case l = <-salida:
	case <-ctx.Done():
		return 0, time.Time{}
	}
	if l.err != nil || l.r.Resumen == nil {
		return 0, time.Time{}
	}
	n, ultimo := 0, time.Time{}
	for _, x := range l.r.Resumen.Ultimos {
		if x.UltimaVez.After(desde) {
			n++
			if x.UltimaVez.After(ultimo) {
				ultimo = x.UltimaVez
			}
		}
	}
	return n, ultimo
}

// textoEntornoTerminal es la señal del entorno para el agente abierto a mano en
// una terminal: vacío si no hay nada que decir. Anota la entrega.
func (t *Trabajo) textoEntornoTerminal(workspace, terminal, tablero, tarjeta string) string {
	if t.Entornos == nil || tablero == "" || tarjeta == "" {
		return ""
	}
	ctx, cancelar := context.WithTimeout(context.Background(), plazoEntornoInicio)
	defer cancelar()
	o, ok := t.ofertaEntorno(ctx, tablero, tarjeta, terminal)
	if !ok {
		return ""
	}
	// Un agente abierto a mano no tiene las herramientas env_*: el detalle lo da la
	// API. La dirección del daemon no entra en el contexto: la terminal ya la tiene
	// en AMNESIA_URL.
	texto := o.Senal + "\nDetalle: GET $AMNESIA_URL/api/tableros/" + tablero + "/tarjetas/" + tarjeta + "/entorno."
	t.registro().Entrega(workspace, terminal, canal.BloqueEntorno, canal.Tokens(texto))
	return texto
}
