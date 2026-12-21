package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/pty"
	"github.com/antoniojosev/amnesia/internal/puente"
	"github.com/antoniojosev/amnesia/internal/sensor"
)

// plazoHilosPregunta acota lo que se tarda en buscar el hilo de la carpeta: la
// respuesta a la pregunta de la terminal no debe esperar a una memoria lenta. Muy por
// debajo de los 300 ms que espera quien pregunta (sensor.Preguntar en el hook).
const plazoHilosPregunta = 100 * time.Millisecond

// ResponderPregunta atiende la pregunta de OSC 7600 de un programa de una terminal
// de amnesia y devuelve lo que hay que escribir en la
// terminal, o nil si no se contesta.
//
// Qué se contesta lo decide el proceso en primer plano de la PTY: si es ssh, mosh,
// docker, podman o kubectl, quien pregunta está al otro lado y solo recibe, con la
// confirmación de la persona (la primera vez por destino), un texto mínimo con la
// tarjeta y la carpeta, sin el MCP. Si no, la terminal es local y recibe el mismo
// contexto que un agente abierto a mano (POST /hooks/terminal/contexto), el hilo, la
// dirección del MCP y el alcance.
func (t *Trabajo) ResponderPregunta(p pty.Pregunta) []byte {
	if p.Comando == "" || p.Terminal.ID == "" || !p.Terminal.Viva {
		return nil
	}
	cwd := p.Carpeta
	if cwd == "" {
		cwd = p.Terminal.Dir
	}
	if cwd != "" {
		cwd = filepath.Clean(cwd)
	}
	host := t.Host
	if host == "" {
		host, _ = os.Hostname()
	}
	ctx := sensor.ContextoPregunta{Host: host, Terminal: p.Terminal.ID}
	u, ubicada := ubicacion{}, false
	if cwd != "" {
		u, ubicada = t.ubicar(cwd)
	}
	switch {
	case ubicada && u.Tarjeta != nil:
		ctx.Tarjeta = &sensor.TarjetaPregunta{ID: u.Tarjeta.ID, Titulo: u.Tarjeta.Titulo, Tablero: u.WS.Tablero.ID}
	case p.Terminal.Tarjeta != "":
		ctx.Tarjeta = &sensor.TarjetaPregunta{ID: p.Terminal.Tarjeta}
	}

	if !sensor.EsRemoto(p.Comando) {
		ctx.Permiso = sensor.AlcanceCompleto
		ctx.Texto = t.textoContextoTerminal(PeticionContextoTerminal{Terminal: p.Terminal.ID, Cwd: cwd, Fuente: "terminal"})
		if ubicada {
			ctx.Hilo = t.hiloDeCarpeta(u, cwd)
		}
		if t.URLDaemon != "" {
			ctx.MCP = t.URLDaemon + puente.RutaMCP
		}
		return sensor.CodificarRespuesta7600(ctx)
	}

	// El destino sale de la línea de comando, que puede llevar secretos: DestinoRemoto
	// solo devuelve algo con forma de host o contenedor que Tachar no modifica; si no,
	// la etiqueta es el nombre del programa (y si ni ese sirve, no se contesta).
	comando := sensor.LimpiarDestino(p.Comando)
	destino := sensor.DestinoRemoto(p.Comando, p.Linea)
	if destino == "" {
		destino = comando
	}
	if destino == "" {
		return nil
	}
	workspace := p.Terminal.Workspace
	if ubicada {
		workspace = u.WS.Nombre
	}
	ctx.Permiso = sensor.AlcanceMinimo
	ctx.Texto = textoMinimoRemoto(host, destino, cwd, ctx.Tarjeta)
	if t.Permisos == nil || !t.Permisos.AutorizarContextoRemoto(ContextoRemoto{
		Terminal: p.Terminal.ID, Workspace: workspace, Tarjeta: tarjetaID(ctx.Tarjeta), Programa: comando, Destino: destino,
		Detalle: detalleContextoRemoto(comando, destino, cwd, ctx.Tarjeta),
	}) {
		return nil
	}
	return sensor.CodificarRespuesta7600(ctx)
}

func tarjetaID(t *sensor.TarjetaPregunta) string {
	if t == nil {
		return ""
	}
	return t.ID
}

func descripcionTarjeta(t *sensor.TarjetaPregunta) string {
	switch {
	case t == nil:
		return ""
	case t.Titulo != "":
		return fmt.Sprintf("la tarjeta %s «%s»", t.ID, t.Titulo)
	}
	return "la tarjeta " + t.ID
}

// textoMinimoRemoto es lo único que recibe quien pregunta desde otra máquina.
func textoMinimoRemoto(host, destino, cwd string, tarjeta *sensor.TarjetaPregunta) string {
	s := fmt.Sprintf("Esta sesión corre en una terminal de amnesia (host %s) y está conectada a %s.", host, destino)
	if d := descripcionTarjeta(tarjeta); d != "" {
		s += " La terminal pertenece a " + d + "."
	}
	if cwd != "" {
		s += fmt.Sprintf(" Carpeta de la terminal en el host de amnesia: %s.", cwd)
	}
	return s + " No tienes herramientas de amnesia en este equipo."
}

// detalleContextoRemoto es lo que lee la persona al decidir.
func detalleContextoRemoto(comando, destino, cwd string, tarjeta *sensor.TarjetaPregunta) string {
	s := fmt.Sprintf("Un programa de esta terminal, que está conectada a %s con %s, pregunta qué contexto de amnesia tiene.\nSe le daría solo:\n", destino, comando)
	if d := descripcionTarjeta(tarjeta); d != "" {
		s += "- " + d + "\n"
	} else {
		s += "- (la terminal no es de ninguna tarjeta)\n"
	}
	if cwd != "" {
		s += "- la carpeta de la terminal: " + cwd + "\n"
	}
	return s + "No recibe el hilo, las herramientas (MCP) ni el contexto completo."
}

// hiloDeCarpeta busca el hilo abierto de la carpeta: el que se trabaja en ella o el
// de la tarjeta cuyo worktree es. nil si no hay o la memoria no responde a tiempo.
func (t *Trabajo) hiloDeCarpeta(u ubicacion, cwd string) *sensor.HiloPregunta {
	m := t.memoriaConversacion()
	if m == nil || u.WS.Nombre == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), plazoHilosPregunta)
	defer cancel()
	hs, err := m.Hilos(ctx, u.WS.Nombre, domain.HiloAbierto)
	if err != nil {
		return nil
	}
	for _, h := range hs {
		if domain.MismaCarpeta(h.Carpeta, cwd) {
			return &sensor.HiloPregunta{ID: h.ID, Nombre: h.Nombre, Clave: domain.ClaveHilo(domain.PrefijoHilos(u.WS.Tablero.Prefijo, u.WS.Nombre), h.Numero)}
		}
	}
	if u.Tarjeta == nil {
		return nil
	}
	for _, h := range hs {
		if _, tj, ok, err := m.TarjetaDeHilo(ctx, u.WS.Nombre, h.ID); err == nil && ok && tj == u.Tarjeta.ID {
			return &sensor.HiloPregunta{ID: h.ID, Nombre: h.Nombre, Clave: domain.ClaveHilo(domain.PrefijoHilos(u.WS.Tablero.Prefijo, u.WS.Nombre), h.Numero)}
		}
	}
	return nil
}
