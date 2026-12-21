package app

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/agente"
	"github.com/antoniojosev/amnesia/internal/canal"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/entorno/contratos"
	"github.com/antoniojosev/amnesia/internal/entorno/contratos/fakes"
	"github.com/antoniojosev/amnesia/internal/hub"
	"github.com/antoniojosev/amnesia/internal/integraciones"
	"github.com/antoniojosev/amnesia/internal/pty"
)

// hora14y32 es una hora fija (en la zona local, que es en la que se escribe la
// hora de las líneas).
var hora14y32 = time.Date(2026, 10, 21, 14, 32, 0, 0, time.Local)

// lineasFechadas cuenta las líneas de un texto que empiezan con una hora «[HH:MM]».
func lineasFechadas(texto string) []string {
	var out []string
	for _, l := range strings.Split(texto, "\n") {
		if len(l) > 7 && l[0] == '[' && l[3] == ':' && l[6] == ']' {
			out = append(out, l)
		}
	}
	return out
}

// Un entorno sano no deja ninguna línea, sea cual sea su estado mientras no esté caído
// y no falle nada.
func TestSenalEntornoSanoNoDiceNada(t *testing.T) {
	for _, estado := range []string{"", domain.EntornoVacio, domain.EntornoObservado, domain.EntornoArrancando,
		domain.EntornoListo, domain.EntornoApagado, domain.EntornoNoDisponible} {
		d := DatosSenalEntorno{Estado: estado, Motivo: "algo que contar", Tests: &TestsVistos{Cuando: hora14y32, Paso: true, Resumen: "42 ok, 0 falló"}}
		if ls := SenalEntorno(d, hora14y32); len(ls) != 0 {
			t.Errorf("estado %q: no debía decir nada y dijo %q", estado, ls)
		}
		if h := HechoEntorno(d, hora14y32); h.Mal || len(h.Lineas) != 0 {
			t.Errorf("estado %q: el hecho no debe estar mal: %+v", estado, h)
		}
	}
}

// Caído: una línea con la hora y el motivo, sin URL ni puerto.
func TestSenalEntornoCaidoEsUnaLineaConHora(t *testing.T) {
	ls := SenalEntorno(DatosSenalEntorno{Estado: domain.EntornoCaido, Motivo: "el proceso terminó con código 1", Desde: hora14y32}, time.Now())
	if len(ls) != 1 || ls[0] != "[14:32] Entorno caído: el proceso terminó con código 1." {
		t.Fatalf("caído: %q", ls)
	}
	// Sin hora conocida usa la de la lectura; sin motivo, no inventa uno.
	ls = SenalEntorno(DatosSenalEntorno{Estado: domain.EntornoCaido}, hora14y32)
	if len(ls) != 1 || ls[0] != "[14:32] Entorno caído." {
		t.Fatalf("sin motivo: %q", ls)
	}
	// Lo que sea dirección o puerto no sale en la señal.
	for _, motivo := range []string{
		"dejó de responder en el puerto 41234",
		"no contesta http://acme-142.localhost:9810/salud",
		"falló la conexión a 127.0.0.1:5432 y a localhost:8080",
		"el servicio escucha en :3000",
	} {
		l := SenalEntorno(DatosSenalEntorno{Estado: domain.EntornoCaido, Motivo: motivo, Desde: hora14y32}, hora14y32)[0]
		for _, prohibido := range []string{"41234", "9810", "localhost", "127.0.0.1", "5432", "8080", "3000", "http"} {
			if strings.Contains(l, prohibido) {
				t.Errorf("motivo %q: %q no debe llevar %q", motivo, l, prohibido)
			}
		}
	}
	if l := SenalEntorno(DatosSenalEntorno{Estado: domain.EntornoCaido, Motivo: "dejó de responder en el puerto 41234", Desde: hora14y32}, hora14y32)[0]; l != "[14:32] Entorno caído: dejó de responder en su puerto." {
		t.Errorf("la frase se conserva sin el número: %q", l)
	}
}

// El patrón de los puertos no se come las horas ni los conteos del motivo.
func TestSenalEntornoNoSeComeLasHorasDelMotivo(t *testing.T) {
	for motivo, quiero := range map[string]string{
		"reinició a las 14:32":              "reinició a las 14:32",
		"falló la prueba 12:45 de 99":       "falló la prueba 12:45 de 99",
		"no responde en app.local:3000 hoy": "no responde en hoy",
		"el servicio escucha en :3000":      "el servicio escucha en",
	} {
		l := SenalEntorno(DatosSenalEntorno{Estado: domain.EntornoCaido, Motivo: motivo, Desde: hora14y32}, hora14y32)[0]
		if want := "[14:32] Entorno caído: " + quiero + "."; l != want {
			t.Errorf("motivo %q: %q, quería %q", motivo, l, want)
		}
	}
}

// Tests 41 ok / 1 falló: una línea con el nombre de la prueba.
func TestSenalEntornoTestsFallidosNombraLaPrueba(t *testing.T) {
	d := DatosSenalEntorno{Estado: domain.EntornoListo, Tests: &TestsVistos{Cuando: hora14y32, Resumen: "41 ok, 1 falló", Fallidos: []string{"TestPagosRedondea"}, Total: 1}}
	ls := SenalEntorno(d, time.Now())
	if len(ls) != 1 || ls[0] != "[14:32] Tests fallidos: 41 ok, 1 falló («TestPagosRedondea»)." {
		t.Fatalf("tests: %q", ls)
	}
	// Sin nombres conocidos, solo el conteo; con más fallos que nombres, «y N más».
	d.Tests = &TestsVistos{Cuando: hora14y32, Resumen: "falló (sin conteo, salida 2)"}
	if ls := SenalEntorno(d, time.Now()); len(ls) != 1 || ls[0] != "[14:32] Tests fallidos: falló (sin conteo, salida 2)." {
		t.Fatalf("sin nombres: %q", ls)
	}
	d.Tests = &TestsVistos{Cuando: hora14y32, Resumen: "40 ok, 5 falló", Fallidos: []string{"A", "B"}, Total: 5}
	if ls := SenalEntorno(d, time.Now()); !strings.Contains(ls[0], "(«A», «B» y 3 más)") {
		t.Fatalf("más fallos que nombres: %q", ls)
	}
}

// La señal nunca pasa de tres líneas, una por cosa, cada una fechada.
func TestSenalEntornoSonComoMuchoTresLineas(t *testing.T) {
	d := DatosSenalEntorno{
		Estado: domain.EntornoCaido, Motivo: "el proceso terminó", Desde: hora14y32,
		Tests:         &TestsVistos{Cuando: hora14y32.Add(time.Minute), Resumen: "1 ok, 1 falló", Fallidos: []string{"TestX"}, Total: 1},
		ErroresNuevos: 2, Ultimo: hora14y32.Add(2 * time.Minute),
	}
	ls := SenalEntorno(d, hora14y32)
	if len(ls) != maxLineasSenalEntorno || len(lineasFechadas(strings.Join(ls, "\n"))) != 3 {
		t.Fatalf("tres líneas fechadas: %q", ls)
	}
	if !strings.HasPrefix(ls[0], "[14:32] Entorno caído") || !strings.HasPrefix(ls[1], "[14:33] Tests fallidos") ||
		ls[2] != "[14:34] Errores nuevos desde que empezó la sesión: 2 (env_errors)." {
		t.Fatalf("orden y horas: %q", ls)
	}
}

// montarContexto es un Trabajo con memoria, una tarjeta con worktree y entornos, y
// los contextos de las sesiones sobre él.
func montarContexto(t *testing.T) (*mundoTests, Contextos, agente.Sesion) {
	t.Helper()
	m := montarMundoTests(t, ejecutorPropio(t), true)
	c := Contextos{Svc: m.tr.Svc, Trabajo: m.tr}
	return m, c, agente.Sesion{ID: "s1", Tablero: "ls", Tarjeta: m.tj.ID, Workspace: "personal"}
}

func (m *mundoTests) estadoDelEntorno(en domain.Entorno) {
	m.t.Helper()
	if en.Slug == "" {
		en.Slug = strings.ToLower(m.tj.ID)
	}
	if _, err := m.tr.Svc.publicar(m.ctx, "ls", domain.EvEntornoCambiado, m.tj.ID, agenteA, domain.PayloadEntorno{Entorno: en}); err != nil {
		m.t.Fatal(err)
	}
}

// El criterio del hito sobre el contexto de arranque: sano, nada; caído, una línea
// con hora; y la URL no está en el contexto pero sí en el detalle (env_status).
func TestInicioDiceElEntornoSoloSiAplica(t *testing.T) {
	m, c, ses := montarContexto(t)
	const url = "http://ls-001.localhost:9810"
	en := domain.Entorno{Estado: domain.EntornoListo, URL: url, Repo: "api", Motivo: "responde",
		App: &domain.App{Puerto: 41234, URL: "http://localhost:41234"}}
	m.estadoDelEntorno(en)

	texto, _, err := c.Inicio(ses)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(texto, "Entorno") || strings.Contains(texto, "env_") {
		t.Fatalf("un entorno sano no deja ninguna línea en el contexto:\n%s", texto)
	}
	if !strings.Contains(texto, "# Tarjeta "+m.tj.ID) {
		t.Fatalf("la tarjeta sigue en el contexto:\n%s", texto)
	}
	if u := usoDe(t, m.tr, "personal")[domain.BloqueEntorno]; u.Entregas != 0 {
		t.Errorf("no se entregó entorno: %+v", u)
	}

	en.Estado, en.Motivo, en.UltimaActiv = domain.EntornoCaido, "dejó de responder en el puerto 41234", hora14y32
	m.estadoDelEntorno(en)
	texto, _, _ = c.Inicio(ses)
	i := strings.Index(texto, "## Entorno de la tarjeta")
	if i < 0 || i < strings.Index(texto, "# Tarjeta") {
		t.Fatalf("la sección del entorno va después de la tarjeta:\n%s", texto)
	}
	seccion := texto[i:]
	if ls := lineasFechadas(seccion); len(ls) != 1 || !strings.HasPrefix(ls[0], "[14:32] Entorno caído") {
		t.Fatalf("una línea con hora:\n%s", seccion)
	}
	if !strings.Contains(seccion, "Detalle: herramienta env_status.") {
		t.Errorf("dice cómo pedir el detalle:\n%s", seccion)
	}
	for _, prohibido := range []string{url, "9810", "41234", "localhost", "http"} {
		if strings.Contains(texto, prohibido) {
			t.Errorf("%q no debe aparecer en el contexto:\n%s", prohibido, texto)
		}
	}
	if u := usoDe(t, m.tr, "personal")[domain.BloqueEntorno]; u.Entregas != 1 || u.Tokens <= 0 {
		t.Errorf("la señal entregada queda anotada: %+v", u)
	}

	// El detalle (lo que devuelve env_status) sí lleva la URL.
	vivo, err := m.tr.EntornoTarjeta(m.ctx, "ls", m.tj.ID)
	if err != nil {
		t.Fatal(err)
	}
	if d := ResumenEntorno(vivo); !strings.Contains(d, "URL: "+url) || !strings.Contains(d, "App directa: http://localhost:41234") {
		t.Errorf("env_status conserva las direcciones:\n%s", d)
	}
}

// Los tests que corre de verdad el ejecutor: 41 ok y 1 que falla es una línea con el
// nombre; si luego pasan, no queda nada.
func TestInicioConTestsFallidosDeUnaCorridaReal(t *testing.T) {
	m, c, ses := montarContexto(t)
	m.tests(`sh -c 'for i in 1 2 3; do echo "--- PASS: TestOk$i (0.00s)"; done; echo "--- FAIL: TestPagosRedondea (0.00s)"; exit 1'`)
	res, err := m.correr()
	if err != nil || res.Paso() || res.Fallo != 1 {
		t.Fatalf("la corrida debía fallar: %+v %v", res, err)
	}
	texto, _, _ := c.Inicio(ses)
	ls := lineasFechadas(texto)
	if len(ls) != 1 || !strings.Contains(ls[0], "Tests fallidos: 3 ok, 1 falló") || !strings.Contains(ls[0], "«TestPagosRedondea»") {
		t.Fatalf("una línea con el nombre de la prueba:\n%s", texto)
	}

	m.tests(`sh -c 'echo "--- PASS: TestPagosRedondea (0.00s)"'`)
	if res, err = m.correr(); err != nil || !res.Paso() {
		t.Fatalf("la corrida debía pasar: %+v %v", res, err)
	}
	if texto, _, _ = c.Inicio(ses); strings.Contains(texto, "Tests") || strings.Contains(texto, "Entorno") {
		t.Fatalf("con los tests en verde no queda nada:\n%s", texto)
	}
}

// presetErrores es una herramienta de errores de mentira sobre los fakes del contrato.
type presetErrores struct{ *fakes.Errores }

func (presetErrores) Disponibilidad(context.Context) (bool, string, string) { return true, "", "" }

// Los errores nuevos se cuentan desde que empezó la sesión: los que ya había al
// arrancar no, y compactar o reanudar no mueve ese punto de partida.
func TestInicioDiceLosErroresNuevosDesdeQueEmpezoLaSesion(t *testing.T) {
	m, c, ses := montarContexto(t)
	ahora := hora14y32
	m.tr.Reloj = func() time.Time { return ahora }
	fk := &fakes.Errores{Pendientes: map[string]contratos.ResumenErrores{}}
	m.en.Errores = &ErroresEntorno{
		Trabajo: m.tr, Dir: t.TempDir(),
		Config: func(string) (integraciones.Config, error) {
			return integraciones.Config{Errores: integraciones.Origen{Proveedor: integraciones.PresetTrapline}}, nil
		},
		Trapline: func(string) ErroresPreset { return presetErrores{fk} },
	}
	if _, err := m.en.Errores.Crear(m.ctx, "ls", m.tj.ID); err != nil {
		t.Fatal(err)
	}
	slug := strings.ToLower(m.tj.ID)
	m.estadoDelEntorno(domain.Entorno{Estado: domain.EntornoListo, URL: "http://" + slug + ".localhost:9810"})
	// Un error viejo, de antes de que empezara la sesión.
	fk.Pendientes[slug] = contratos.ResumenErrores{SinResolver: 1, Ultimos: []contratos.ErrorVisto{{Titulo: "viejo", Veces: 9, UltimaVez: ahora.Add(-time.Hour)}}}

	if texto, _, _ := c.Inicio(ses); strings.Contains(texto, "Errores") || strings.Contains(texto, "Entorno") {
		t.Fatalf("al arrancar no hay errores nuevos:\n%s", texto)
	}

	// Pasan 10 minutos y aparece un error nuevo; la sesión compacta y vuelve a pedir su contexto.
	ahora = ahora.Add(10 * time.Minute)
	fk.Pendientes[slug] = contratos.ResumenErrores{SinResolver: 2, Ultimos: []contratos.ErrorVisto{
		{Titulo: "nuevo", Veces: 1, UltimaVez: ahora.Add(-time.Minute)},
		{Titulo: "viejo", Veces: 9, UltimaVez: ahora.Add(-time.Hour)},
	}}
	texto, _, _ := c.Inicio(ses)
	ls := lineasFechadas(texto)
	if len(ls) != 1 || ls[0] != "[14:41] Errores nuevos desde que empezó la sesión: 1 (env_errors)." {
		t.Fatalf("un error nuevo desde el inicio:\n%s", texto)
	}
	if strings.Contains(texto, "nuevo\"") || strings.Contains(texto, "viejo") || strings.Contains(texto, "localhost") {
		t.Errorf("la señal no cita los errores ni la URL:\n%s", texto)
	}

	// Otra sesión que empieza ahora parte de cero: el error de hace un minuto es anterior.
	if texto, _, _ := c.Inicio(agente.Sesion{ID: "s2", Tablero: "ls", Tarjeta: m.tj.ID, Workspace: "personal"}); strings.Contains(texto, "Errores") {
		t.Fatalf("la sesión nueva no ve como nuevo lo anterior a ella:\n%s", texto)
	}
	// Dar de baja la sesión olvida su punto de partida.
	m.tr.olvidarInicio("s1")
	if _, ok := m.tr.iniciosSesion.Load("s1"); ok {
		t.Error("la baja olvida el inicio")
	}
}

// El agente abierto a mano en una terminal recibe la misma señal, y su detalle es la
// API (no tiene las herramientas env_*).
func TestContextoDeTerminalDiceElEntornoSoloSiAplica(t *testing.T) {
	m := montarMundoTests(t, ejecutorPropio(t), true)
	m.tr.URLDaemon = "http://127.0.0.1:7000"
	m.estadoDelEntorno(domain.Entorno{Estado: domain.EntornoListo, URL: "http://ls-001.localhost:9810"})
	p := PeticionContextoTerminal{Terminal: "t-1", Cwd: m.wt, Agente: "claude", Fuente: "startup"}

	sano := m.tr.ContextoTerminal(p)
	if strings.Contains(sano, "Entorno de la tarjeta") || strings.Contains(sano, "env_") || !strings.Contains(sano, "worktree de la tarjeta") {
		t.Fatalf("sano: sin entorno en el contexto:\n%s", sano)
	}

	m.estadoDelEntorno(domain.Entorno{Estado: domain.EntornoCaido, Motivo: "el proceso terminó con código 2", UltimaActiv: hora14y32, URL: "http://ls-001.localhost:9810"})
	texto := m.tr.ContextoTerminal(p)
	if ls := lineasFechadas(texto); len(ls) != 1 || ls[0] != "[14:32] Entorno caído: el proceso terminó con código 2." {
		t.Fatalf("caído: una línea con hora:\n%s", texto)
	}
	if !strings.Contains(texto, "Detalle: GET $AMNESIA_URL/api/tableros/ls/tarjetas/"+m.tj.ID+"/entorno.") {
		t.Errorf("el detalle de un agente a mano es la API, por la variable de su terminal:\n%s", texto)
	}
	if strings.Contains(texto, "9810") || strings.Contains(texto, "7000") || strings.Contains(texto, "127.0.0.1") || strings.Contains(texto, "ls-001.localhost") || strings.Contains(texto, "env_status") {
		t.Errorf("ni la URL del entorno ni herramientas que ese agente no tiene:\n%s", texto)
	}
	if u := usoDe(t, m.tr, "personal")[domain.BloqueEntorno]; u.Entregas != 1 {
		t.Errorf("la entrega a la terminal queda anotada: %+v", u)
	}

	// Una carpeta que no es el worktree de una tarjeta no trae entorno.
	otro := m.tr.ContextoTerminal(PeticionContextoTerminal{Terminal: "t-2", Cwd: t.TempDir()})
	if strings.Contains(otro, "Entorno de la tarjeta") {
		t.Errorf("fuera de una tarjeta no hay entorno:\n%s", otro)
	}
}

// Los tests que falla una persona (no la sesión) llegan por el canal a la sesión que
// sigue la tarjeta: alta si trabajaba. Quien los pidió no recibe el aviso.
func TestTestsFallidosLlegaranPorElCanalALasOtrasSesiones(t *testing.T) {
	m := montarMundoTests(t, ejecutorPropio(t), true)
	h, ok := m.tr.Svc.hub.(*hub.Hub)
	if !ok {
		t.Fatalf("el hub de la prueba es %T", m.tr.Svc.hub)
	}
	av, err := NuevoCanal(m.tr, h, canal.Presupuesto{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(av.Canal.Cerrar)
	m.tests(`sh -c 'echo "--- PASS: TestA (0.00s)"; echo "--- FAIL: TestPagosRedondea (0.00s)"; exit 1'`)

	otra := agente.Sesion{ID: "otra", Tablero: "ls", Tarjeta: m.tj.ID, Workspace: "personal"}
	pidio := agente.Sesion{ID: "pidio", Tablero: "ls", Tarjeta: m.tj.ID, Workspace: "personal"}
	av.Alta(otra)
	av.Alta(pidio)

	if _, err := m.en.Tests(m.ctx, PeticionTests{Tablero: "ls", Tarjeta: m.tj.ID, Sesion: "pidio"}); err != nil {
		t.Fatal(err)
	}
	if got := av.Entregar(pidio); got != "" {
		t.Errorf("quien pidió los tests ya los tiene: %q", got)
	}
	got := av.Entregar(otra)
	for _, quiere := range []string{"Los tests de " + m.tj.ID + " fallaron", "«TestPagosRedondea»", "[normal]"} {
		if !strings.Contains(got, quiere) {
			t.Errorf("falta %q en el aviso:\n%s", quiere, got)
		}
	}
	// Tests en verde: el fallo ya entregado se contesta con «vuelven a pasar».
	m.tests(`sh -c 'echo "--- PASS: TestPagosRedondea (0.00s)"'`)
	if _, err := m.en.Tests(m.ctx, PeticionTests{Tablero: "ls", Tarjeta: m.tj.ID}); err != nil {
		t.Fatal(err)
	}
	if got := av.Entregar(otra); !strings.Contains(got, "vuelven a pasar") {
		t.Errorf("el verde también se cuenta:\n%s", got)
	}
}

// Mientras otra operación de errores de la tarjeta tiene el cerrojo del entorno (el
// up metiendo SENTRY_DSN, por ejemplo), el contexto de arranque no la espera: sale
// dentro del plazo del hook, sin línea de errores y sin perder el resto.
func TestInicioNoEsperaAlCerrojoDeErroresDelEntorno(t *testing.T) {
	m, c, ses := montarContexto(t)
	ahora := hora14y32
	m.tr.Reloj = func() time.Time { return ahora }
	fk := &fakes.Errores{Pendientes: map[string]contratos.ResumenErrores{}}
	m.en.Errores = &ErroresEntorno{
		Trabajo: m.tr, Dir: t.TempDir(),
		Config: func(string) (integraciones.Config, error) {
			return integraciones.Config{Errores: integraciones.Origen{Proveedor: integraciones.PresetTrapline}}, nil
		},
		Trapline: func(string) ErroresPreset { return presetErrores{fk} },
	}
	if _, err := m.en.Errores.Crear(m.ctx, "ls", m.tj.ID); err != nil {
		t.Fatal(err)
	}
	slug := strings.ToLower(m.tj.ID)
	m.estadoDelEntorno(domain.Entorno{Estado: domain.EntornoListo})
	fk.Pendientes[slug] = contratos.ResumenErrores{SinResolver: 1, Ultimos: []contratos.ErrorVisto{{Titulo: "x", Veces: 1, UltimaVez: ahora.Add(time.Hour)}}}

	suelta := m.en.Errores.bloquear(claveEntorno("ls", m.tj.ID)) // otra operación de errores en curso
	liberada := false
	liberar := func() {
		if !liberada {
			liberada = true
			suelta()
		}
	}
	defer liberar()

	hecho := make(chan string, 1)
	go func() { texto, _, _ := c.Inicio(ses); hecho <- texto }()
	var texto string
	select {
	case texto = <-hecho:
	case <-time.After(plazoEntornoInicio):
		t.Fatalf("el arranque sigue esperando al cerrojo de errores pasado %s: el hook tiene 10 s", plazoEntornoInicio)
	}
	if strings.TrimSpace(texto) == "" || !strings.Contains(texto, m.tj.ID) {
		t.Errorf("sin la línea de errores, el resto del contexto sigue:\n%s", texto)
	}
	if strings.Contains(texto, "Errores nuevos") {
		t.Errorf("sin respuesta de la herramienta no hay línea de errores:\n%s", texto)
	}

	// Suelta el cerrojo: la consulta que quedó esperando acaba y la siguiente ya responde.
	liberar()
	if n, _ := m.en.erroresDesde(context.Background(), "ls", m.tj.ID, ahora); n != 1 {
		t.Errorf("con el cerrojo libre la señal cuenta el error: %d", n)
	}
}

// El punto de partida de cada sesión y terminal se olvida al cerrarse aunque el
// daemon no tenga canal de avisos (Avisos nil): si no, se acumularían sin límite.
func TestCerrarSesionYTerminalOlvidaSuInicioSinCanal(t *testing.T) {
	m := montarMundoTests(t, ejecutorPropio(t), true)
	if m.tr.Avisos != nil {
		t.Fatal("el mundo de pruebas parte sin canal de avisos")
	}
	m.tr.inicioDe("s-1", hora14y32)
	m.tr.inicioDe("t-1", hora14y32)
	m.tr.inicioDe("s-2", hora14y32)

	m.tr.AlCerrarTerminal(pty.Info{ID: "t-1"})
	if _, ok := m.tr.iniciosSesion.Load("t-1"); ok {
		t.Error("cerrar la terminal olvida su inicio")
	}
	m.tr.AlTerminar(agente.Sesion{ID: "s-1"}, "")
	if _, ok := m.tr.iniciosSesion.Load("s-1"); ok {
		t.Error("el fin de la sesión olvida su inicio")
	}
	m.tr.Sesiones.Registrar(agente.Sesion{ID: "s-2", Agente: "claude", Estado: agente.Trabajando})
	m.tr.AlSalirAgente(context.Background(), "s-2", 0)
	if _, ok := m.tr.iniciosSesion.Load("s-2"); ok {
		t.Error("salir el agente olvida su inicio")
	}
}
