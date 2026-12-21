package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/antoniojosev/amnesia/internal/adapters/memstore"
	"github.com/antoniojosev/amnesia/internal/agente"
	"github.com/antoniojosev/amnesia/internal/canal"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/memoria"
)

// El paquete de memoria que recibe cada sesión al abrirse (SessionStart) y al
// compactar (SessionStart con source «compact»), el contexto por mensaje (UserPromptSubmit) y la
// configuración que los gobierna. La memoria arma el paquete; aquí se le da el
// texto de la tarjeta, que solo esta capa sabe leer.

// textoTarjeta devuelve el armado de la sección de tarjeta (recortable al tope
// que le toque) y la versión de spec que incluye.
func (s *Servicio) textoTarjeta(tablero, tarjeta string) (func(tope int) string, int, error) {
	tj, err := s.Tarjeta(tablero, tarjeta)
	if err != nil {
		return nil, 0, err
	}
	def, _, err := s.hub.Tablero(tablero)
	if err != nil {
		return nil, 0, err
	}
	v := 0
	if sp, ok := tj.SpecVigente(); ok {
		v = sp.Version
	}
	return func(tope int) string { return ContextoTarjeta(tj, def, tope) }, v, nil
}

// entradaPaquete arma lo que la memoria necesita para una sesión viva. La
// memoria manda sobre el registro del agente en lo que puede haber cambiado
// después de lanzarla (el hilo).
func (t *Trabajo) entradaPaquete(ctx context.Context, s agente.Sesion) memoria.EntradaPaquete {
	in := memoria.EntradaPaquete{Workspace: s.Workspace, Sesion: s.ID, Repo: s.Repo, Hilo: s.Hilo, Tarjeta: s.Tarjeta}
	if t.Memoria == nil {
		return in
	}
	if m, err := t.Memoria.De(s.Workspace); err == nil {
		if se, err := m.Sesion(ctx, s.ID); err == nil {
			if se.Repo != "" {
				in.Repo = se.Repo
			}
			in.Hilo = se.Hilo
		}
	}
	return in
}

// Inicio da el contexto de arranque de una sesión del agente: el paquete
// de memoria del workspace (con la tarjeta como una sección, si la hay) y la
// versión de spec que incluye. Sin memoria (este daemon no la tiene, o la
// sesión no es de un workspace) devuelve solo lo de la tarjeta. Si el paquete
// no se puede armar, cae a eso mismo: el agente arranca igual. Anota como
// enviado lo que entrega. Al final suma el estado del entorno de la tarjeta, si
// este daemon lanza entornos (ver seccionEntorno). Si la sesión arrancó de un
// relevo, su hoja va primero.
func (c Contextos) Inicio(s agente.Sesion) (string, int, error) {
	texto, version, err := c.inicioBase(s)
	if err != nil {
		return texto, version, err
	}
	entorno := c.seccionEntorno(s)
	if c.Trabajo != nil && entorno != "" {
		c.Trabajo.registrarEntrega(s, canal.BloqueEntorno, canal.Tokens(entorno))
	}
	// Una sesión que sigue a otra (relevo) empieza por su hoja.
	relevo := ""
	if c.Trabajo != nil {
		relevo = c.Trabajo.seccionRelevo(s)
	}
	return relevo + texto + entorno, version, nil
}

// inicioBase es el contexto de arranque sin el entorno: tarjeta y memoria.
func (c Contextos) inicioBase(s agente.Sesion) (string, int, error) {
	var tarjeta func(int) string
	version := 0
	var errTarjeta error
	if s.Tarjeta != "" {
		tarjeta, version, errTarjeta = c.Svc.textoTarjeta(s.Tablero, s.Tarjeta)
	}
	solo := func() string {
		if tarjeta == nil {
			return ""
		}
		return tarjeta(LimiteContexto)
	}
	if c.Trabajo == nil || s.Workspace == "" {
		if errTarjeta != nil { // no hay otra cosa que entregar
			return "", 0, errTarjeta
		}
		return solo(), version, nil
	}
	m := c.Trabajo.ServicioMemoria()
	if m == nil {
		if errTarjeta != nil {
			return "", 0, errTarjeta
		}
		return solo(), version, nil
	}
	if errTarjeta != nil {
		// La tarjeta no se pudo leer (borrada, hub caído): el agente arranca igual,
		// con la memoria del workspace y sin la sección de tarjeta.
		slog.Default().Warn("leer la tarjeta para el paquete de memoria", "sesion", s.ID, "tarjeta", s.Tarjeta, "err", errTarjeta)
		tarjeta, version = nil, 0
	}
	in := c.Trabajo.entradaPaquete(context.Background(), s)
	in.TextoTarjeta = tarjeta
	p, err := m.EntregarPaquete(context.Background(), in)
	if err != nil {
		slog.Default().Warn("armar el paquete de memoria", "sesion", s.ID, "workspace", s.Workspace, "err", err)
		if p.Texto == "" {
			return solo(), version, nil
		}
	}
	// La memoria son las secciones menos la tarjeta (la primera); la línea de
	// commits va siempre y no es memoria. Sin nada de memoria no hay entrega.
	if chars := charsDeMemoria(p.Secciones); chars > 0 {
		c.Trabajo.registrarEntrega(s, canal.BloqueMemoria, (chars+3)/4)
	}
	return p.Texto, version, nil
}

// charsDeMemoria suma lo que ocupan las secciones de memoria del paquete: todas
// menos la primera, que es la tarjeta.
func charsDeMemoria(secs []memoria.SeccionPaquete) int {
	n := 0
	for i, sc := range secs {
		if i > 0 && sc.Items > 0 {
			n += sc.Chars
		}
	}
	return n
}

// Sugerencia da las líneas de memoria relacionadas con el mensaje de la
// persona (ver memoria.Servicio.Sugerencia). Nunca falla hacia el agente: un
// error se registra y no se manda nada.
func (c Contextos) Sugerencia(s agente.Sesion, prompt string) string {
	if c.Trabajo == nil || s.Workspace == "" {
		return ""
	}
	m := c.Trabajo.ServicioMemoria()
	if m == nil {
		return ""
	}
	plazo := m.PlazoSugerencia
	if plazo <= 0 {
		plazo = memoria.PlazoSugerencia
	}
	texto, err := sugerirConPlazo(plazo, func(ctx context.Context) (memoria.Sugerida, error) {
		in := c.Trabajo.entradaPaquete(ctx, s)
		return m.Sugerir(ctx, s.Workspace, s.ID, in.Repo, prompt)
	}, func(ids []string) error { return m.DeshacerSugerencia(s.Workspace, s.ID, ids) })
	if err != nil {
		slog.Default().Warn("sugerencia de memoria", "sesion", s.ID, "workspace", s.Workspace, "err", err)
		return ""
	}
	if texto != "" {
		c.Trabajo.registrarEntrega(s, canal.BloqueMemoria, canal.Tokens(texto))
	}
	return texto
}

// sugerirConPlazo corre sugerir con un plazo que cubre todo: leer la sesión (que
// puede abrir la base del workspace) y la búsqueda. Si no termina a tiempo no se
// manda nada y el agente sigue. «Anotado implica entregado»: sugerir anota lo
// que devuelve como enviado, así que la decisión de entregar o abandonar se
// toma bajo un candado. Si la espera se abandona, lo que llegue tarde lo deshace
// la propia goroutine (deshacer); si el resultado llegó antes, se entrega aunque
// el plazo venza justo en ese instante.
func sugerirConPlazo(plazo time.Duration, sugerir func(context.Context) (memoria.Sugerida, error), deshacer func(ids []string) error) (string, error) {
	ctx, cancelar := context.WithTimeout(context.Background(), plazo)
	defer cancelar()

	type resultado struct {
		sug memoria.Sugerida
		err error
	}
	var (
		mu         sync.Mutex
		abandonado bool
		listo      *resultado
	)
	hecho := make(chan struct{})
	go func() {
		defer close(hecho)
		sug, err := sugerir(ctx)
		mu.Lock()
		defer mu.Unlock()
		if abandonado {
			if len(sug.IDs) > 0 {
				if err := deshacer(sug.IDs); err != nil {
					slog.Default().Warn("deshacer una sugerencia de memoria abandonada", "err", err)
				}
			}
			return
		}
		listo = &resultado{sug, err}
	}()
	select {
	case <-hecho:
	case <-ctx.Done():
	}
	mu.Lock()
	defer mu.Unlock()
	if listo == nil {
		abandonado = true
		return "", nil
	}
	return listo.sug.Texto, listo.err
}

// PeticionPaquete elige para quién se previsualiza el paquete: una sesión
// existente o, sin ella, el repo, el hilo y la tarjeta que tendría una nueva.
type PeticionPaquete struct {
	Sesion  string
	Repo    string
	Hilo    string
	Tarjeta string
}

// PaqueteMemoria previsualiza el paquete que recibiría una sesión del
// workspace. No anota nada como enviado.
func (t *Trabajo) PaqueteMemoria(ctx context.Context, workspaceNombre string, p PeticionPaquete) (memoria.Paquete, error) {
	m, ws, err := t.memoriaDe(workspaceNombre)
	if err != nil {
		return memoria.Paquete{}, err
	}
	in := memoria.EntradaPaquete{Workspace: ws.Nombre, Repo: p.Repo, Hilo: p.Hilo, Tarjeta: p.Tarjeta}
	tablero := ""
	if p.Sesion != "" {
		mem, err := t.Memoria.De(ws.Nombre)
		if err != nil {
			return memoria.Paquete{}, err
		}
		se, err := mem.Sesion(ctx, p.Sesion)
		if errors.Is(err, memstore.ErrNoEncontrado) || (err == nil && se.Workspace != ws.Nombre) {
			return memoria.Paquete{}, fmt.Errorf("%w: sesión %s en el workspace %s", memstore.ErrNoEncontrado, p.Sesion, ws.Nombre)
		}
		if err != nil {
			return memoria.Paquete{}, err
		}
		in.Sesion, in.Repo, in.Hilo, in.Tarjeta, tablero = se.ID, se.Repo, se.Hilo, se.Tarjeta, se.Tablero
	} else if p.Tarjeta != "" {
		if ws.Tablero.ID == "" {
			return memoria.Paquete{}, peticionMemoria("el workspace %s no tiene tablero: no hay tarjeta %q", ws.Nombre, p.Tarjeta)
		}
		tablero = ws.Tablero.ID
	}
	if in.Tarjeta != "" && tablero != "" {
		f, _, err := t.Svc.textoTarjeta(tablero, in.Tarjeta)
		if err != nil {
			return memoria.Paquete{}, err
		}
		in.TextoTarjeta = f
	} else {
		in.Tarjeta = ""
	}
	return m.Paquete(ctx, in)
}

// ConfigMemoria devuelve la configuración de memoria del workspace (con los
// valores por defecto aplicados).
func (t *Trabajo) ConfigMemoria(ctx context.Context, workspaceNombre string) (domain.ConfigMemoria, error) {
	m, ws, err := t.memoriaDe(workspaceNombre)
	if err != nil {
		return domain.ConfigMemoria{}, err
	}
	return m.Config(ctx, ws.Nombre)
}

// GuardarConfigMemoria valida y guarda la configuración de memoria del workspace.
func (t *Trabajo) GuardarConfigMemoria(ctx context.Context, workspaceNombre string, c domain.ConfigMemoria) (domain.ConfigMemoria, error) {
	m, ws, err := t.memoriaDe(workspaceNombre)
	if err != nil {
		return domain.ConfigMemoria{}, err
	}
	return m.GuardarConfig(ctx, ws.Nombre, c)
}
