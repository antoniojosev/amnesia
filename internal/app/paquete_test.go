package app

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/antoniojosev/amnesia/internal/adapters/memstore"
	"github.com/antoniojosev/amnesia/internal/agente"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/memoria"
	"github.com/antoniojosev/amnesia/internal/workspace"
)

// entornoPaquete es un Trabajo con memoria, un workspace con tablero y una tarjeta.
type entornoPaquete struct {
	tr  *Trabajo
	ctx context.Context
	tj  domain.Tarjeta
}

func nuevoEntornoPaquete(t *testing.T) *entornoPaquete {
	t.Helper()
	svc, ctx := servicio(t)
	tj, err := svc.CrearTarjeta(ctx, "ls", olga, NuevaTarjeta{Titulo: "Mapa", Responsable: "olga", Spec: notionV1})
	if err != nil {
		t.Fatal(err)
	}
	tr := &Trabajo{Svc: svc, Sesiones: agente.NuevoRegistro(), Memoria: &memstore.Almacenes{Dir: t.TempDir()}}
	t.Cleanup(func() { _ = tr.Memoria.Cerrar() })
	tr.UsarWorkspaces([]workspace.Workspace{
		{Nombre: "personal", Host: "h", Raiz: t.TempDir(), Tablero: workspace.Tablero{ID: "ls", Prefijo: "LS"}},
		{Nombre: "empresa", Host: "h", Raiz: t.TempDir()},
	})
	return &entornoPaquete{tr: tr, ctx: ctx, tj: tj}
}

func (e *entornoPaquete) observar(t *testing.T, ws string, o domain.Observacion) domain.Observacion {
	t.Helper()
	o.Workspace, o.Autor = ws, domain.AutorObsCierre
	r, err := e.tr.ServicioMemoria().Observar(e.ctx, memoria.Peticion{Observacion: o})
	if err != nil {
		t.Fatal(err)
	}
	return r.Observacion
}

func (e *entornoPaquete) sesion(t *testing.T, ws string, mutar func(*domain.Sesion)) domain.Sesion {
	t.Helper()
	se := domain.Sesion{ID: "s-" + ws, Workspace: ws, Herramienta: domain.HerramientaClaude, Origen: domain.OrigenAmnesia, Inicio: time.Now()}
	mutar(&se)
	m, err := e.tr.Memoria.De(ws)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.GuardarSesion(e.ctx, se); err != nil {
		t.Fatal(err)
	}
	return se
}

func TestInicioSinMemoriaEsSoloLaTarjeta(t *testing.T) {
	e := nuevoEntornoPaquete(t)
	c := Contextos{Svc: e.tr.Svc} // sin Trabajo: como antes de la memoria
	txt, v, err := c.Inicio(agente.Sesion{ID: "x", Tablero: "ls", Tarjeta: e.tj.ID, Workspace: "personal"})
	if err != nil || v != 1 || !strings.Contains(txt, "# Tarjeta "+e.tj.ID+": Mapa") || !strings.Contains(txt, "Cómo trabajar con esta tarjeta") {
		t.Fatalf("%q %d %v", txt, v, err)
	}
	if txt, v, err := c.Inicio(agente.Sesion{ID: "x", Workspace: "personal"}); txt != "" || v != 0 || err != nil {
		t.Fatalf("sin tarjeta ni memoria: %q %d %v", txt, v, err)
	}
	if _, _, err := c.Inicio(agente.Sesion{ID: "x", Tablero: "ls", Tarjeta: "LS-999"}); err == nil {
		t.Fatal("una tarjeta que no existe es un error")
	}
	// Con Trabajo pero sin memoria en el daemon, igual.
	sinMem := Contextos{Svc: e.tr.Svc, Trabajo: &Trabajo{Svc: e.tr.Svc}}
	if txt, _, err := sinMem.Inicio(agente.Sesion{ID: "x", Tablero: "ls", Tarjeta: e.tj.ID, Workspace: "personal"}); err != nil || !strings.Contains(txt, "# Tarjeta") {
		t.Fatalf("sin memoria en el daemon: %q %v", txt, err)
	}
}

func TestInicioArmaElPaqueteConLaTarjetaComoUnaSeccion(t *testing.T) {
	e := nuevoEntornoPaquete(t)
	e.observar(t, "personal", domain.Observacion{Tipo: domain.ObsConvencion, Titulo: "Tests con tablas", Texto: "Los tests usan tablas.", Repo: "catalogo"})
	e.observar(t, "personal", domain.Observacion{Tipo: domain.ObsResumenSesion, Titulo: "r", Texto: "Se armó el carrito.", Repo: "catalogo", Sesion: "anterior"})
	e.sesion(t, "personal", func(se *domain.Sesion) { se.Repo, se.Tablero, se.Tarjeta = "catalogo", "ls", e.tj.ID })
	c := Contextos{Svc: e.tr.Svc, Trabajo: e.tr}

	s := agente.Sesion{ID: "s-personal", Workspace: "personal", Repo: "catalogo", Tablero: "ls", Tarjeta: e.tj.ID}
	txt, v, err := c.Inicio(s)
	if err != nil || v != 1 {
		t.Fatalf("%v v=%d", err, v)
	}
	for _, quiere := range []string{"# Tarjeta " + e.tj.ID + ": Mapa", "## Convenciones vigentes", "Los tests usan tablas.", "## Últimas sesiones", "Se armó el carrito.", "Commits: no escribas ids de tarjeta"} {
		if !strings.Contains(txt, quiere) {
			t.Errorf("falta %q:\n%s", quiere, txt)
		}
	}
	if utf8.RuneCountInString(txt) > domain.PaqueteCharsDefecto {
		t.Fatalf("supera el presupuesto: %d", utf8.RuneCountInString(txt))
	}
	// Lo enviado queda anotado: el contexto por mensaje no lo repite.
	m, _ := e.tr.Memoria.De("personal")
	if env, _ := m.Enviadas(e.ctx, "s-personal"); len(env) != 2 {
		t.Fatalf("enviadas: %v", env)
	}
	if sug := c.Sugerencia(s, "¿cuáles eran los tests con tablas?"); sug != "" {
		t.Fatalf("lo del paquete no se repite: %q", sug)
	}
	// Tras compactar, SessionStart recalcula el mismo paquete.
	if otra, _, _ := c.Inicio(s); otra != txt {
		t.Fatal("el paquete reenviado debe ser el mismo")
	}
}

func TestInicioDeUnaSesionSinTarjetaEsElPaqueteDelWorkspace(t *testing.T) {
	e := nuevoEntornoPaquete(t)
	e.observar(t, "empresa", domain.Observacion{Tipo: domain.ObsDecision, Titulo: "Usar cola para el webhook", Texto: "reintenta", Repo: "api"})
	e.observar(t, "personal", domain.Observacion{Tipo: domain.ObsDecision, Titulo: "Decisión personal", Texto: "otra", Repo: "api"})
	c := Contextos{Svc: e.tr.Svc, Trabajo: e.tr}
	txt, v, err := c.Inicio(agente.Sesion{ID: "s1", Workspace: "empresa", Repo: "api"})
	if err != nil || v != 0 {
		t.Fatalf("%v %d", err, v)
	}
	if !strings.Contains(txt, "Usar cola para el webhook") || strings.Contains(txt, "Decisión personal") || strings.Contains(txt, "# Tarjeta") {
		t.Fatalf("paquete del workspace:\n%s", txt)
	}
}

func TestInicioTomaElHiloDeLaMemoria(t *testing.T) {
	e := nuevoEntornoPaquete(t)
	e.observar(t, "personal", domain.Observacion{Tipo: domain.ObsResumenSesion, Titulo: "r", Texto: "Lunes: carrito.", Repo: "catalogo", Hilo: "h1", Sesion: "lunes"})
	e.observar(t, "personal", domain.Observacion{Tipo: domain.ObsResumenSesion, Titulo: "r", Texto: "Otro tema del repo.", Repo: "catalogo", Sesion: "otro"})
	// El registro del agente no sabe del hilo (se asignó después): la memoria sí.
	e.sesion(t, "personal", func(se *domain.Sesion) { se.ID, se.Repo, se.Hilo = "viernes", "catalogo", "h1" })
	c := Contextos{Svc: e.tr.Svc, Trabajo: e.tr}
	txt, _, err := c.Inicio(agente.Sesion{ID: "viernes", Workspace: "personal", Repo: "catalogo"})
	if err != nil || !strings.Contains(txt, "Lunes: carrito.") || strings.Contains(txt, "Otro tema del repo.") {
		t.Fatalf("el hilo manda:\n%s\n%v", txt, err)
	}
}

func TestSugerenciaSegunLaConfigDelWorkspace(t *testing.T) {
	e := nuevoEntornoPaquete(t)
	e.observar(t, "personal", domain.Observacion{Tipo: domain.ObsDecision, Titulo: "Usar cola para el webhook de pagos", Texto: "reintenta", Repo: "api", Tema: "pagos/webhook"})
	c := Contextos{Svc: e.tr.Svc, Trabajo: e.tr}
	s := agente.Sesion{ID: "s1", Workspace: "personal", Repo: "api"}
	p := "¿por qué usamos cola en el webhook de pagos?"

	sug := c.Sugerencia(s, p)
	if lineas := strings.Split(sug, "\n"); sug == "" || len(lineas) > 3 || !strings.HasPrefix(sug, "decision · Usar cola para el webhook de pagos") {
		t.Fatalf("conservador: %q", sug)
	}
	if b := usoDe(t, e.tr, "personal")[domain.BloqueMemoria]; b.Entregas != 1 || b.Tokens <= 0 {
		t.Fatalf("la sugerencia es una entrega de memoria: %+v", b)
	}
	if _, err := e.tr.GuardarConfigMemoria(e.ctx, "personal", domain.ConfigMemoria{PorMensaje: domain.MensajeApagado}); err != nil {
		t.Fatal(err)
	}
	if sug := c.Sugerencia(agente.Sesion{ID: "s2", Workspace: "personal", Repo: "api"}, p); sug != "" {
		t.Fatalf("apagado no agrega nada: %q", sug)
	}
	if b := usoDe(t, e.tr, "personal")[domain.BloqueMemoria]; b.Entregas != 1 {
		t.Fatalf("sin sugerencia no hay entrega: %+v", b)
	}
	// Sin workspace o sin memoria no hay nada que sugerir.
	if c.Sugerencia(agente.Sesion{ID: "s3"}, p) != "" || (Contextos{Svc: e.tr.Svc}).Sugerencia(s, p) != "" {
		t.Fatal("sin workspace o sin memoria")
	}
}

func TestPaqueteMemoriaPrevisualizaSinAnotarNada(t *testing.T) {
	e := nuevoEntornoPaquete(t)
	e.observar(t, "personal", domain.Observacion{Tipo: domain.ObsConvencion, Titulo: "Regla", Texto: "Una regla del repo.", Repo: "catalogo"})
	e.sesion(t, "personal", func(se *domain.Sesion) { se.ID, se.Repo, se.Tablero, se.Tarjeta = "s1", "catalogo", "ls", e.tj.ID })

	p, err := e.tr.PaqueteMemoria(e.ctx, "personal", PeticionPaquete{Sesion: "s1"})
	if err != nil || !strings.Contains(p.Texto, "Una regla del repo.") || !strings.Contains(p.Texto, "# Tarjeta "+e.tj.ID) {
		t.Fatalf("de una sesión existente: %v\n%s", err, p.Texto)
	}
	m, _ := e.tr.Memoria.De("personal")
	if env, _ := m.Enviadas(e.ctx, "s1"); len(env) != 0 {
		t.Fatalf("previsualizar no anota nada: %v", env)
	}
	// Para una sesión que aún no existe: repo (y opcionalmente hilo/tarjeta).
	p, err = e.tr.PaqueteMemoria(e.ctx, "personal", PeticionPaquete{Repo: "catalogo"})
	if err != nil || !strings.Contains(p.Texto, "Una regla del repo.") || strings.Contains(p.Texto, "# Tarjeta") {
		t.Fatalf("por repo: %v\n%s", err, p.Texto)
	}
	if p, err = e.tr.PaqueteMemoria(e.ctx, "personal", PeticionPaquete{Repo: "catalogo", Tarjeta: e.tj.ID}); err != nil || !strings.Contains(p.Texto, "# Tarjeta") {
		t.Fatalf("por repo y tarjeta: %v\n%s", err, p.Texto)
	}

	if _, err := e.tr.PaqueteMemoria(e.ctx, "personal", PeticionPaquete{Sesion: "no-existe"}); !errors.Is(err, memstore.ErrNoEncontrado) {
		t.Fatalf("sesión desconocida: %v", err)
	}
	if _, err := e.tr.PaqueteMemoria(e.ctx, "empresa", PeticionPaquete{Sesion: "s1"}); !errors.Is(err, memstore.ErrNoEncontrado) {
		t.Fatalf("una sesión de otro workspace no se ve: %v", err)
	}
	if _, err := e.tr.PaqueteMemoria(e.ctx, "empresa", PeticionPaquete{Tarjeta: "X-1"}); !errors.Is(err, ErrPeticionMemoria) {
		t.Fatalf("workspace sin tablero: %v", err)
	}
	if _, err := e.tr.PaqueteMemoria(e.ctx, "personal", PeticionPaquete{Tarjeta: "LS-999"}); err == nil {
		t.Fatal("tarjeta inexistente")
	}
	if _, err := e.tr.PaqueteMemoria(e.ctx, "nadie", PeticionPaquete{}); !errors.Is(err, ErrWorkspaceDesconocido) {
		t.Fatalf("workspace desconocido: %v", err)
	}
	sinMem := &Trabajo{Svc: e.tr.Svc}
	sinMem.UsarWorkspaces(e.tr.Workspaces())
	if _, err := sinMem.PaqueteMemoria(e.ctx, "personal", PeticionPaquete{}); !errors.Is(err, ErrSinMemoria) {
		t.Fatalf("sin memoria: %v", err)
	}
}

func TestConfigMemoriaDelTrabajo(t *testing.T) {
	e := nuevoEntornoPaquete(t)
	c, err := e.tr.ConfigMemoria(e.ctx, "personal")
	if err != nil || c.PorMensaje != domain.MensajeConservador || c.PaqueteChars != 10000 || c.Commits != domain.CommitsInvisible {
		t.Fatalf("defectos: %+v %v", c, err)
	}
	if c, err = e.tr.GuardarConfigMemoria(e.ctx, "personal", domain.ConfigMemoria{PorMensaje: domain.MensajeAmplio, PaqueteChars: 3000, Commits: domain.CommitsVisible}); err != nil || c.PaqueteChars != 3000 {
		t.Fatalf("guardar: %+v %v", c, err)
	}
	if _, err := e.tr.GuardarConfigMemoria(e.ctx, "personal", domain.ConfigMemoria{PorMensaje: "gritón"}); !errors.Is(err, domain.ErrMemoriaInvalida) {
		t.Fatalf("modo inválido: %v", err)
	}
	if _, err := e.tr.ConfigMemoria(e.ctx, "nadie"); !errors.Is(err, ErrWorkspaceDesconocido) {
		t.Fatalf("workspace desconocido: %v", err)
	}
	if c, _ := e.tr.ConfigMemoria(e.ctx, "empresa"); c.PaqueteChars != 10000 {
		t.Fatalf("la config es por workspace: %+v", c)
	}
}

func TestContextoTarjetaQuitaBloquesDelMenosAlMasImportante(t *testing.T) {
	tj := domain.Tarjeta{ID: "LS-1", Titulo: "Mapa", Spec: []domain.SpecVersion{{Version: 1, Que: "Mostrar el mapa."}}}
	for i := 0; i < 10; i++ {
		tj.Decisiones = append(tj.Decisiones, domain.Decision{Que: "decisión " + strings.Repeat("x", 100), PorQue: "porque sí"})
		tj.Bitacora = append(tj.Bitacora, domain.Entrada{Texto: "hito " + strings.Repeat("y", 100), Ts: time.Now()})
	}
	tab := domain.Tablero{Columnas: domain.ColumnasBase()}
	completo := ContextoTarjeta(tj, tab, 0)
	if !strings.Contains(completo, "Bitácora reciente") || !strings.Contains(completo, "Decisiones tomadas") {
		t.Fatalf("sin tope va todo:\n%s", completo)
	}
	n := utf8.RuneCountInString(completo)
	// Un poco menos: cae la bitácora, no lo demás.
	c := ContextoTarjeta(tj, tab, n-200)
	if strings.Contains(c, "Bitácora reciente") || !strings.Contains(c, "Decisiones tomadas") || !strings.Contains(c, "Cómo trabajar con esta tarjeta") {
		t.Fatalf("primero se quita la bitácora:\n%s", c)
	}
	// Todavía menos: caen las decisiones, queda la cabecera con la spec y la guía.
	c = ContextoTarjeta(tj, tab, 1200)
	if strings.Contains(c, "Decisiones tomadas") || !strings.Contains(c, "Mostrar el mapa.") || !strings.Contains(c, "card_decide") {
		t.Fatalf("luego las decisiones:\n%s", c)
	}
	// Nunca supera el tope, ni siquiera uno ridículo.
	for _, tope := range []int{1, 10, 100, 500, 1000, 5000} {
		if got := ContextoTarjeta(tj, tab, tope); utf8.RuneCountInString(got) > tope || !utf8.ValidString(got) {
			t.Fatalf("tope %d: ocupa %d", tope, utf8.RuneCountInString(got))
		}
	}
}

// Si la tarjeta no se puede leer (borrada, hub caído), SessionStart igual entrega
// la memoria del workspace, sin la sección de tarjeta.
func TestInicioConTarjetaIlegibleEntregaLaMemoriaSinLaSeccionDeTarjeta(t *testing.T) {
	e := nuevoEntornoPaquete(t)
	e.observar(t, "personal", domain.Observacion{Tipo: domain.ObsConvencion, Titulo: "Tests con tablas", Texto: "Los tests usan tablas.", Repo: "catalogo"})
	c := Contextos{Svc: e.tr.Svc, Trabajo: e.tr}
	txt, v, err := c.Inicio(agente.Sesion{ID: "s-x", Workspace: "personal", Repo: "catalogo", Tablero: "ls", Tarjeta: "LS-999"})
	if err != nil || v != 0 {
		t.Fatalf("no debe fallar: %v v=%d", err, v)
	}
	if !strings.Contains(txt, "Los tests usan tablas.") || strings.Contains(txt, "# Tarjeta") {
		t.Fatalf("memoria sin tarjeta:\n%s", txt)
	}
}

// El plazo de 50 ms cubre también la lectura de la sesión: sin tiempo no se
// manda nada ni se anota nada.
func TestSugerenciaDeContextosRespetaElPlazoCompleto(t *testing.T) {
	e := nuevoEntornoPaquete(t)
	e.observar(t, "personal", domain.Observacion{Tipo: domain.ObsDecision, Titulo: "Usar cola para el webhook de pagos", Texto: "reintenta", Repo: "api", Tema: "pagos/webhook"})
	e.sesion(t, "personal", func(se *domain.Sesion) { se.Repo = "api" })
	c := Contextos{Svc: e.tr.Svc, Trabajo: e.tr}
	s := agente.Sesion{ID: "s-personal", Workspace: "personal", Repo: "api"}
	p := "¿por qué usamos cola en el webhook de pagos?"

	e.tr.ServicioMemoria().PlazoSugerencia = time.Nanosecond
	ini := time.Now()
	if got := c.Sugerencia(s, p); got != "" {
		t.Fatalf("sin tiempo no se manda nada: %q", got)
	}
	if d := time.Since(ini); d > 200*time.Millisecond {
		t.Fatalf("no debe esperar de más: %v", d)
	}
	time.Sleep(50 * time.Millisecond) // deja terminar el trabajo abandonado
	m, _ := e.tr.Memoria.De("personal")
	if env, _ := m.Enviadas(e.ctx, "s-personal"); len(env) != 0 {
		t.Fatalf("lo no entregado no se anota: %v", env)
	}

	e.tr.ServicioMemoria().PlazoSugerencia = 0
	if got := c.Sugerencia(s, p); !strings.HasPrefix(got, "decision · Usar cola") {
		t.Fatalf("con tiempo sí: %q", got)
	}
}

// «Anotado implica entregado» sin ventana de carrera: o el texto llega al
// llamador, o lo anotado se deshace. Se provoca el empate con una sugerencia que
// termina justo cuando vence el plazo.
func TestSugerirConPlazoNuncaDejaAnotadoLoNoEntregado(t *testing.T) {
	for i := 0; i < 300; i++ {
		var mu sync.Mutex
		var deshechos [][]string
		deshacer := func(ids []string) error {
			mu.Lock()
			defer mu.Unlock()
			deshechos = append(deshechos, ids)
			return nil
		}
		sugerir := func(ctx context.Context) (memoria.Sugerida, error) {
			<-ctx.Done() // termina exactamente al vencer el plazo, con la anotación ya hecha
			return memoria.Sugerida{Texto: "decision · algo", IDs: []string{"o1"}}, nil
		}
		texto, err := sugerirConPlazo(time.Millisecond, sugerir, deshacer)
		if err != nil {
			t.Fatal(err)
		}
		// Si se espera lo suficiente para que la goroutine termine, lo anotado y lo
		// entregado coinciden: texto entregado ⇒ nada deshecho; sin texto ⇒ deshecho.
		deadline := time.Now().Add(time.Second)
		for texto == "" && time.Now().Before(deadline) {
			mu.Lock()
			n := len(deshechos)
			mu.Unlock()
			if n > 0 {
				break
			}
			time.Sleep(time.Millisecond)
		}
		mu.Lock()
		n := len(deshechos)
		mu.Unlock()
		switch {
		case texto != "" && n != 0:
			t.Fatalf("iteración %d: se entregó y además se deshizo", i)
		case texto == "" && n != 1:
			t.Fatalf("iteración %d: no se entregó y quedó anotado (deshechos: %d)", i, n)
		}
	}
}

func TestSugerirConPlazoCasosBasicos(t *testing.T) {
	sin := func([]string) error { t.Error("no debía deshacer"); return nil }
	if got, err := sugerirConPlazo(time.Second, func(context.Context) (memoria.Sugerida, error) {
		return memoria.Sugerida{Texto: "x", IDs: []string{"a"}}, nil
	}, sin); err != nil || got != "x" {
		t.Fatalf("a tiempo se entrega: %q %v", got, err)
	}
	boom := errors.New("boom")
	if got, err := sugerirConPlazo(time.Second, func(context.Context) (memoria.Sugerida, error) {
		return memoria.Sugerida{}, boom
	}, sin); !errors.Is(err, boom) || got != "" {
		t.Fatalf("el error se propaga: %q %v", got, err)
	}
	// Tarde: no se espera, y lo que llega después se deshace.
	hecho := make(chan []string, 1)
	ini := time.Now()
	got, err := sugerirConPlazo(5*time.Millisecond, func(context.Context) (memoria.Sugerida, error) {
		time.Sleep(100 * time.Millisecond)
		return memoria.Sugerida{Texto: "tarde", IDs: []string{"a", "b"}}, nil
	}, func(ids []string) error { hecho <- ids; return nil })
	if err != nil || got != "" || time.Since(ini) > 80*time.Millisecond {
		t.Fatalf("tarde no espera ni entrega: %q %v %v", got, err, time.Since(ini))
	}
	select {
	case ids := <-hecho:
		if len(ids) != 2 {
			t.Fatalf("ids deshechos: %v", ids)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("lo que llegó tarde debía deshacerse")
	}
}

// Los valores por defecto del workspace salen de su yaml (`memoria:`); lo que se
// guarda por la API manda campo a campo, de modo que M1.8 no tenga dos fuentes
// que reconciliar para el modo de commits.
func TestConfigMemoriaTomaLosDefectosDelYamlDelWorkspace(t *testing.T) {
	e := nuevoEntornoPaquete(t)
	e.tr.UsarWorkspaces([]workspace.Workspace{
		{Nombre: "personal", Host: "h", Raiz: t.TempDir(), Tablero: workspace.Tablero{ID: "ls", Prefijo: "LS"},
			Memoria: workspace.Memoria{PaqueteChars: 4000, Commits: "visible"}},
	})
	c, err := e.tr.ConfigMemoria(e.ctx, "personal")
	if err != nil || c.PaqueteChars != 4000 || c.Commits != domain.CommitsVisible || c.PorMensaje != domain.MensajeConservador {
		t.Fatalf("defectos del yaml: %+v %v", c, err)
	}
	if c, err = e.tr.GuardarConfigMemoria(e.ctx, "personal", domain.ConfigMemoria{PorMensaje: domain.MensajeAmplio}); err != nil ||
		c.PorMensaje != domain.MensajeAmplio || c.PaqueteChars != 4000 || c.Commits != domain.CommitsVisible {
		t.Fatalf("lo guardado manda solo en lo que fija: %+v %v", c, err)
	}
	// El paquete respeta el modo de commits del yaml.
	p, err := e.tr.PaqueteMemoria(e.ctx, "personal", PeticionPaquete{Repo: "catalogo"})
	if err != nil || !strings.Contains(p.Texto, "cita") {
		t.Fatalf("el paquete usa commits visible del yaml: %v\n%s", err, p.Texto)
	}
}
