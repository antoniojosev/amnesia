package app

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/agente"
	"github.com/antoniojosev/amnesia/internal/permisos"
	"github.com/antoniojosev/amnesia/internal/pty"
	"github.com/antoniojosev/amnesia/internal/workspace"
)

// mundoPermisos es un daemon mínimo: un registro de sesiones, workspaces y los permisos.
type mundoPermisos struct {
	t  *testing.T
	tr *Trabajo
	p  *Permisos
}

func nuevoMundoPermisos(t *testing.T, espera time.Duration, wss ...workspace.Workspace) *mundoPermisos {
	t.Helper()
	tr := &Trabajo{Sesiones: agente.NuevoRegistro()}
	tr.UsarWorkspaces(wss)
	tr.Terminales = pty.NuevoGestor(tr.AlCerrarTerminal)
	t.Cleanup(func() { tr.Terminales.TerminarTodas(time.Second) })
	m := &mundoPermisos{t: t, tr: tr, p: NuevoPermisos(tr, espera, nil)}
	return m
}

// sesion registra una sesión que lanzó amnesia, como la deja SessionStart.
func (m *mundoPermisos) sesion(id, workspace string) {
	m.tr.Sesiones.Registrar(agente.Sesion{ID: id, Agente: "claude", Workspace: workspace, Terminal: "term-" + id})
	m.tr.Sesiones.Actualizar(id, func(s *agente.Sesion) { s.Estado = agente.Trabajando })
}

func jsonEntrada(t *testing.T, v map[string]any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func escribir(t *testing.T, sesion, archivo string) PeticionPermiso {
	return PeticionPermiso{Sesion: sesion, Herramienta: "Write",
		Entrada: jsonEntrada(t, map[string]any{"file_path": archivo, "content": "hola\n"})}
}

func bash(t *testing.T, sesion, comando string) PeticionPermiso {
	return PeticionPermiso{Sesion: sesion, Herramienta: "Bash", Entrada: jsonEntrada(t, map[string]any{"command": comando})}
}

// pedir lanza Pedir en una goroutine y devuelve el canal con su resultado.
func (m *mundoPermisos) pedir(ctx context.Context, pet PeticionPermiso) <-chan ResultadoPermiso {
	c := make(chan ResultadoPermiso, 1)
	go func() { c <- m.p.Pedir(ctx, pet) }()
	return c
}

// pendiente espera a que haya un permiso pendiente y lo devuelve.
func (m *mundoPermisos) pendiente() Permiso {
	m.t.Helper()
	limite := time.Now().Add(5 * time.Second)
	for time.Now().Before(limite) {
		if ps := m.p.Estado(FiltroPermisos{}).Pendientes; len(ps) > 0 {
			return ps[0]
		}
		time.Sleep(5 * time.Millisecond)
	}
	m.t.Fatal("el permiso no quedó pendiente")
	return Permiso{}
}

func (m *mundoPermisos) sinPendientes() {
	m.t.Helper()
	limite := time.Now().Add(2 * time.Second)
	for time.Now().Before(limite) {
		if len(m.p.Estado(FiltroPermisos{}).Pendientes) == 0 {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	m.t.Fatalf("seguían pendientes: %+v", m.p.Estado(FiltroPermisos{}).Pendientes)
}

func resultado(t *testing.T, c <-chan ResultadoPermiso, plazo time.Duration) ResultadoPermiso {
	t.Helper()
	select {
	case r := <-c:
		return r
	case <-time.After(plazo):
		t.Fatal("el hook no respondió a tiempo")
		return ResultadoPermiso{}
	}
}

func TestUnaDecisionRapidaDeLaInterfazPermiteElPermiso(t *testing.T) {
	m := nuevoMundoPermisos(t, 60*time.Second)
	m.sesion("s1", "acme")
	defer m.p.ConectarUI()()

	inicio := time.Now()
	c := m.pedir(context.Background(), escribir(t, "s1", "notas.txt"))
	pd := m.pendiente()
	if pd.Herramienta != "Write" || pd.Sesion != "s1" || pd.Terminal != "term-s1" || pd.Workspace != "acme" || pd.Agente != "claude" {
		t.Fatalf("permiso pendiente: %+v", pd)
	}
	if pd.Detalle != "Escribir notas.txt (contenido completo)\n+hola\n" || pd.ID == "" || pd.Fecha.IsZero() {
		t.Fatalf("el detalle es el diff completo: %+v", pd)
	}
	if s, _ := m.tr.Sesiones.Obtener("s1"); s.Estado != agente.TeNecesita || s.Necesita != agente.NecesitaPermiso {
		t.Fatalf("mientras espera, la sesión te necesita: %+v", s)
	}
	time.Sleep(50 * time.Millisecond)
	if _, err := m.p.Decidir(pd.ID, DecisionAprobar); err != nil {
		t.Fatal(err)
	}
	r := resultado(t, c, 2*time.Second)
	if r.Decision != RespuestaAllow || r.Origen != OrigenPersona {
		t.Fatalf("decidida la aprobación el hook responde allow: %+v", r)
	}
	if time.Since(inicio) > 2*time.Second {
		t.Fatalf("la respuesta tardó %v", time.Since(inicio))
	}
	m.sinPendientes()
	if s, _ := m.tr.Sesiones.Obtener("s1"); s.Estado != agente.Trabajando {
		t.Fatalf("decidido, la sesión vuelve a trabajar: %+v", s)
	}
}

func TestRechazarResponderDeny(t *testing.T) {
	m := nuevoMundoPermisos(t, 60*time.Second)
	m.sesion("s1", "acme")
	defer m.p.ConectarUI()()
	c := m.pedir(context.Background(), bash(t, "s1", "make deploy"))
	if _, err := m.p.Decidir(m.pendiente().ID, DecisionRechazar); err != nil {
		t.Fatal(err)
	}
	r := resultado(t, c, 2*time.Second)
	if r.Decision != RespuestaDeny || r.Mensaje == "" {
		t.Fatalf("rechazar responde deny con un motivo para el agente: %+v", r)
	}
}

func TestSinDecisionNoDecideNadaAlVencerLaEspera(t *testing.T) {
	m := nuevoMundoPermisos(t, 200*time.Millisecond)
	m.sesion("s1", "acme")
	defer m.p.ConectarUI()()

	inicio := time.Now()
	r := resultado(t, m.pedir(context.Background(), bash(t, "s1", "make deploy")), 3*time.Second)
	if !r.Vacio() {
		t.Fatalf("sin decisión no se decide nada (cae a la pregunta del agente): %+v", r)
	}
	if d := time.Since(inicio); d < 200*time.Millisecond {
		t.Fatalf("respondió antes de que venciera la espera: %v", d)
	}
	m.sinPendientes()
	if len(m.p.Estado(FiltroPermisos{}).Reglas) != 0 {
		t.Fatal("vencer la espera no deja reglas")
	}
	// Vencida la espera, una decisión tardía no encuentra nada que decidir.
	if _, err := m.p.Decidir("lo-que-fuera", DecisionAprobar); err != ErrPermisoNoExiste {
		t.Fatalf("decidir un permiso que ya no está: %v", err)
	}
}

func TestSinInterfazConectadaNoEsperaNiDejaPendiente(t *testing.T) {
	m := nuevoMundoPermisos(t, 60*time.Second)
	m.sesion("s1", "acme")
	inicio := time.Now()
	r := resultado(t, m.pedir(context.Background(), bash(t, "s1", "make deploy")), time.Second)
	if !r.Vacio() || time.Since(inicio) > 500*time.Millisecond {
		t.Fatalf("sin pestaña conectada espera 0: %+v en %v", r, time.Since(inicio))
	}
	if ps := m.p.Estado(FiltroPermisos{}).Pendientes; len(ps) != 0 {
		t.Fatalf("no queda nada pendiente que nadie vea: %+v", ps)
	}
	// Con la espera configurada en 0 pasa lo mismo aunque haya pestaña.
	m2 := nuevoMundoPermisos(t, 0)
	m2.sesion("s1", "acme")
	defer m2.p.ConectarUI()()
	if r := resultado(t, m2.pedir(context.Background(), bash(t, "s1", "ls")), time.Second); !r.Vacio() {
		t.Fatalf("espera 0: %+v", r)
	}
	// Y la pestaña cuenta solo mientras está conectada.
	m3 := nuevoMundoPermisos(t, 200*time.Millisecond)
	m3.sesion("s1", "acme")
	soltar := m3.p.ConectarUI()
	soltar()
	soltar() // soltar dos veces no resta dos
	inicio = time.Now()
	resultado(t, m3.pedir(context.Background(), bash(t, "s1", "ls")), time.Second)
	if time.Since(inicio) > 150*time.Millisecond {
		t.Fatal("con la pestaña ya cerrada no espera")
	}
}

func TestSiempreEsPorHerramientaYLoDestructivoSiemprePregunta(t *testing.T) {
	m := nuevoMundoPermisos(t, 60*time.Second)
	m.sesion("s1", "acme")
	defer m.p.ConectarUI()()

	// «siempre Write»: el primer Write pregunta…
	c := m.pedir(context.Background(), escribir(t, "s1", "a.txt"))
	regla, err := m.p.Decidir(m.pendiente().ID, DecisionSiempre)
	if err != nil || !regla {
		t.Fatalf("siempre sobre Write deja una regla: %v %v", regla, err)
	}
	if r := resultado(t, c, 2*time.Second); r.Decision != RespuestaAllow {
		t.Fatalf("siempre también permite esta vez: %+v", r)
	}
	reglas := m.p.Estado(FiltroPermisos{}).Reglas
	if len(reglas) != 1 || reglas[0].Herramienta != "Write" || reglas[0].Sesion != "s1" || reglas[0].Workspace != "acme" || reglas[0].Terminal != "term-s1" {
		t.Fatalf("regla: %+v", reglas)
	}

	// …el segundo Write no pregunta (ni siquiera necesita la interfaz) y es de otro archivo.
	inicio := time.Now()
	r := resultado(t, m.pedir(context.Background(), escribir(t, "s1", "b/otro.txt")), time.Second)
	if r.Decision != RespuestaAllow || r.Origen != OrigenRegla || time.Since(inicio) > time.Second {
		t.Fatalf("el segundo Write lo permite la regla: %+v", r)
	}
	if len(m.p.Estado(FiltroPermisos{}).Pendientes) != 0 {
		t.Fatal("el segundo Write no pregunta")
	}

	// La regla es por herramienta: un Bash cualquiera sigue preguntando.
	cb := m.pedir(context.Background(), bash(t, "s1", "make test"))
	pdBash := m.pendiente()
	if pdBash.Herramienta != "Bash" {
		t.Fatalf("Bash pregunta aunque haya regla de Write: %+v", pdBash)
	}
	// «siempre Bash» sobre un comando que no es destructivo vale para los siguientes.
	if regla, _ := m.p.Decidir(pdBash.ID, DecisionSiempre); !regla {
		t.Fatal("siempre Bash deja regla")
	}
	resultado(t, cb, time.Second)
	if r := resultado(t, m.pedir(context.Background(), bash(t, "s1", "ls -la")), time.Second); r.Origen != OrigenRegla {
		t.Fatalf("con «siempre Bash», ls pasa: %+v", r)
	}

	// …pero `rm -rf` pregunta siempre, aunque haya regla de Bash.
	cd := m.pedir(context.Background(), bash(t, "s1", "rm -rf build"))
	pdRm := m.pendiente()
	if pdRm.Destructivo != "rm -rf" || pdRm.Detalle != "rm -rf build" {
		t.Fatalf("rm -rf marcado como destructivo: %+v", pdRm)
	}
	// «siempre» sobre un destructivo vale solo esta vez: no deja regla (y ya había una de Bash).
	antes := len(m.p.Estado(FiltroPermisos{}).Reglas)
	if regla, _ := m.p.Decidir(pdRm.ID, DecisionSiempre); regla {
		t.Fatal("siempre sobre un destructivo no crea regla")
	}
	if r := resultado(t, cd, time.Second); r.Decision != RespuestaAllow {
		t.Fatalf("esta vez sí: %+v", r)
	}
	if len(m.p.Estado(FiltroPermisos{}).Reglas) != antes {
		t.Fatal("no cambia las reglas")
	}
	// Y la siguiente vez vuelve a preguntar.
	cd = m.pedir(context.Background(), bash(t, "s1", "rm -rf build"))
	m.pendiente()
	m.p.Decidir(m.pendiente().ID, DecisionRechazar)
	resultado(t, cd, time.Second)
}

func TestUnaReglaDeSiempreNoPermiteUnDestructivoSinInterfaz(t *testing.T) {
	m := nuevoMundoPermisos(t, 60*time.Second)
	m.sesion("s1", "acme")
	soltar := m.p.ConectarUI()
	c := m.pedir(context.Background(), bash(t, "s1", "make"))
	m.p.Decidir(m.pendiente().ID, DecisionSiempre)
	resultado(t, c, time.Second)
	soltar() // la persona cierra la pestaña
	r := resultado(t, m.pedir(context.Background(), bash(t, "s1", "git push --force origin main")), time.Second)
	if !r.Vacio() {
		t.Fatalf("un destructivo con regla y sin interfaz no se permite solo: %+v", r)
	}
	if r := resultado(t, m.pedir(context.Background(), bash(t, "s1", "git push origin main")), time.Second); r.Decision != RespuestaAllow {
		t.Fatalf("lo que no es destructivo sigue pasando por la regla: %+v", r)
	}
}

func TestLaReglaMuereConLaSesion(t *testing.T) {
	m := nuevoMundoPermisos(t, 60*time.Second)
	m.sesion("s1", "acme")
	m.sesion("s2", "acme")
	defer m.p.ConectarUI()()
	for _, s := range []string{"s1", "s2"} {
		c := m.pedir(context.Background(), escribir(t, s, "a.txt"))
		m.p.Decidir(m.pendiente().ID, DecisionSiempre)
		resultado(t, c, time.Second)
	}
	if n := len(m.p.Estado(FiltroPermisos{}).Reglas); n != 2 {
		t.Fatalf("una regla por sesión: %d", n)
	}
	// Una regla de una sesión no vale para otra.
	m.sesion("s3", "acme")
	c3 := m.pedir(context.Background(), escribir(t, "s3", "a.txt"))
	if pd := m.pendiente(); pd.Sesion != "s3" {
		t.Fatalf("s3 no hereda la regla de s1: %+v", pd)
	}
	m.p.Decidir(m.pendiente().ID, DecisionRechazar)
	resultado(t, c3, time.Second)

	// La sesión termina (SessionEnd): su regla se olvida; la de la otra sigue.
	m.p.Baja("s1")
	if rs := m.p.Estado(FiltroPermisos{}).Reglas; len(rs) != 1 || rs[0].Sesion != "s2" {
		t.Fatalf("Baja olvida solo las de su sesión: %+v", rs)
	}
	c := m.pedir(context.Background(), escribir(t, "s1", "a.txt"))
	if pd := m.pendiente(); pd.Sesion != "s1" {
		t.Fatalf("muerta la sesión, el Write vuelve a preguntar: %+v", pd)
	}
	m.p.Decidir(m.pendiente().ID, DecisionRechazar)
	resultado(t, c, time.Second)
	if r := resultado(t, m.pedir(context.Background(), escribir(t, "s2", "a.txt")), time.Second); r.Origen != OrigenRegla {
		t.Fatalf("la regla de s2 sigue: %+v", r)
	}

	// Cerrar la terminal también las olvida.
	m.p.BajaTerminal("term-s2")
	if rs := m.p.Estado(FiltroPermisos{}).Reglas; len(rs) != 0 {
		t.Fatalf("cerrada la terminal no quedan reglas: %+v", rs)
	}
}

// Una terminal abierta a mano: la regla es de la sesión que informa el agente, así
// que otra sesión de claude en la misma terminal no la hereda.
func TestAgenteAbiertoAManoPorSuTerminal(t *testing.T) {
	m := nuevoMundoPermisos(t, 60*time.Second)
	dir := t.TempDir()
	if _, err := m.tr.Terminales.Crear(pty.Opciones{ID: "t1", Cmd: []string{"sleep", "30"}, Dir: dir}); err != nil {
		t.Fatal(err)
	}
	defer m.p.ConectarUI()()
	pet := func(sesionAgente string) PeticionPermiso {
		p := escribir(t, "", "x.txt")
		p.Terminal, p.SesionAgente, p.Cwd = "t1", sesionAgente, dir
		return p
	}
	c := m.pedir(context.Background(), pet("claude-A"))
	pd := m.pendiente()
	if pd.Terminal != "t1" || pd.Sesion != "claude-A" {
		t.Fatalf("la sesión es la que informa el agente: %+v", pd)
	}
	m.p.Decidir(pd.ID, DecisionSiempre)
	resultado(t, c, time.Second)
	if r := resultado(t, m.pedir(context.Background(), pet("claude-A")), time.Second); r.Origen != OrigenRegla {
		t.Fatalf("la misma sesión de claude: %+v", r)
	}
	c = m.pedir(context.Background(), pet("claude-B"))
	if pd := m.pendiente(); pd.Sesion != "claude-B" {
		t.Fatalf("otra sesión de claude en la misma terminal no hereda la regla: %+v", pd)
	}
	m.p.Decidir(m.pendiente().ID, DecisionRechazar)
	resultado(t, c, time.Second)

	// Cerrar la terminal (el gestor avisa a AlCerrarTerminal) olvida sus reglas.
	if err := m.tr.CerrarTerminal("t1", true); err != nil {
		t.Fatal(err)
	}
	if rs := m.p.Estado(FiltroPermisos{}).Reglas; len(rs) != 0 {
		t.Fatalf("cerrada la terminal no quedan reglas: %+v", rs)
	}
}

// Nunca se aprueba sin una decisión: lo que no es una sesión ni una terminal viva
// de este daemon, una herramienta vacía, o un pedido cancelado, no dan allow.
func TestNuncaSeApruebaSinDecision(t *testing.T) {
	m := nuevoMundoPermisos(t, 60*time.Second)
	m.sesion("s1", "acme")
	defer m.p.ConectarUI()()

	for nombre, pet := range map[string]PeticionPermiso{
		"sesión desconocida":    bash(t, "no-existe", "ls"),
		"terminal inventada":    {Terminal: "no-existe", Herramienta: "Bash"},
		"sin quién pregunta":    {Herramienta: "Bash"},
		"herramienta vacía":     {Sesion: "s1"},
		"herramienta en blanco": {Sesion: "s1", Herramienta: "  "},
	} {
		if r := resultado(t, m.pedir(context.Background(), pet), time.Second); !r.Vacio() {
			t.Errorf("%s: %+v", nombre, r)
		}
	}
	if len(m.p.Estado(FiltroPermisos{}).Pendientes) != 0 {
		t.Fatal("nada de eso queda pendiente")
	}

	// El agente cierra el hook (la persona contestó en su terminal): sin decisión y sin pendiente.
	ctx, cancelar := context.WithCancel(context.Background())
	c := m.pedir(ctx, bash(t, "s1", "make"))
	m.pendiente()
	cancelar()
	if r := resultado(t, c, time.Second); !r.Vacio() {
		t.Fatalf("cancelado: %+v", r)
	}
	m.sinPendientes()

	// Decisiones que no existen o no valen.
	if _, err := m.p.Decidir("x", DecisionAprobar); err != ErrPermisoNoExiste {
		t.Fatalf("permiso inexistente: %v", err)
	}
	c = m.pedir(context.Background(), bash(t, "s1", "make"))
	pd := m.pendiente()
	for _, mala := range []string{"", "allow", "ALLOW", "aprobar ", "si"} {
		if _, err := m.p.Decidir(pd.ID, mala); err != ErrDecisionInvalida {
			t.Fatalf("decisión %q: %v", mala, err)
		}
	}
	select {
	case r := <-c:
		t.Fatalf("una decisión inválida no resuelve el permiso: %+v", r)
	case <-time.After(50 * time.Millisecond):
	}
	// Dos pestañas deciden a la vez: gana una, la otra no encuentra nada.
	var mu sync.Mutex
	ok := 0
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := m.p.Decidir(pd.ID, DecisionAprobar); err == nil {
				mu.Lock()
				ok++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if ok != 1 {
		t.Fatalf("solo una decisión vale: %d", ok)
	}
	resultado(t, c, time.Second)
}

func TestLosDestructivosSePuedenFijarPorWorkspace(t *testing.T) {
	m := nuevoMundoPermisos(t, 60*time.Second,
		workspace.Workspace{Nombre: "acme", Raiz: "/a", Permisos: workspace.Permisos{Destructivos: []string{"kubectl delete"}}},
		workspace.Workspace{Nombre: "otro", Raiz: "/o"})
	m.sesion("s1", "acme")
	m.sesion("s2", "otro")
	defer m.p.ConectarUI()()

	for _, s := range []string{"s1", "s2"} {
		c := m.pedir(context.Background(), bash(t, s, "make"))
		m.p.Decidir(m.pendiente().ID, DecisionSiempre)
		resultado(t, c, time.Second)
	}
	// En «acme» la lista propia reemplaza a la de por defecto: rm -rf pasa por la regla, kubectl delete pregunta.
	if r := resultado(t, m.pedir(context.Background(), bash(t, "s1", "rm -rf build")), time.Second); r.Origen != OrigenRegla {
		t.Fatalf("en acme rm -rf ya no es destructivo: %+v", r)
	}
	c := m.pedir(context.Background(), bash(t, "s1", "kubectl delete pod web"))
	if pd := m.pendiente(); pd.Destructivo != "kubectl delete" {
		t.Fatalf("kubectl delete es destructivo en acme: %+v", pd)
	}
	m.p.Decidir(m.pendiente().ID, DecisionRechazar)
	resultado(t, c, time.Second)
	// En «otro» rige la de por defecto.
	c = m.pedir(context.Background(), bash(t, "s2", "rm -rf build"))
	if pd := m.pendiente(); pd.Destructivo != "rm -rf" {
		t.Fatalf("en otro rige la lista por defecto: %+v", pd)
	}
	m.p.Decidir(m.pendiente().ID, DecisionRechazar)
	resultado(t, c, time.Second)

	v := m.p.Vista(FiltroPermisos{})
	if len(v.Destructivos["acme"]) != 1 || v.Destructivos["acme"][0] != "kubectl delete" || len(v.Destructivos["otro"]) != 5 || len(v.Destructivos[""]) != 5 || v.EsperaS != 60 {
		t.Fatalf("la vista dice qué rige en cada workspace: %+v", v)
	}
}

func TestLaListaGeneralDelDaemonYElFiltroDeLaVista(t *testing.T) {
	m := nuevoMundoPermisos(t, 60*time.Second, workspace.Workspace{Nombre: "acme", Raiz: "/a"}, workspace.Workspace{Nombre: "otro", Raiz: "/o"})
	m.p.Destructivos = []string{"terraform destroy"}
	m.sesion("s1", "acme")
	m.sesion("s2", "otro")
	defer m.p.ConectarUI()()
	c1 := m.pedir(context.Background(), bash(t, "s1", "terraform destroy"))
	c2 := m.pedir(context.Background(), bash(t, "s2", "ls"))
	deadline := time.Now().Add(2 * time.Second)
	for len(m.p.Estado(FiltroPermisos{}).Pendientes) < 2 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if got := m.p.Estado(FiltroPermisos{Workspace: "acme"}).Pendientes; len(got) != 1 || got[0].Destructivo != "terraform destroy" {
		t.Fatalf("filtro por workspace: %+v", got)
	}
	if got := m.p.Estado(FiltroPermisos{Terminal: "term-s2"}).Pendientes; len(got) != 1 || got[0].Sesion != "s2" {
		t.Fatalf("filtro por terminal: %+v", got)
	}
	if got := m.p.Estado(FiltroPermisos{Workspace: "acme", Terminal: "term-s2"}).Pendientes; len(got) != 0 {
		t.Fatalf("ambos filtros: %+v", got)
	}
	for _, pd := range m.p.Estado(FiltroPermisos{}).Pendientes {
		m.p.Decidir(pd.ID, DecisionRechazar)
	}
	resultado(t, c1, time.Second)
	resultado(t, c2, time.Second)
}

func TestSuscribirAvisaDeCambios(t *testing.T) {
	m := nuevoMundoPermisos(t, 60*time.Second)
	m.sesion("s1", "acme")
	defer m.p.ConectarUI()()
	cambios, soltar := m.p.Suscribir()
	defer soltar()
	espera := func(que string) {
		t.Helper()
		select {
		case <-cambios:
		case <-time.After(2 * time.Second):
			t.Fatalf("sin aviso al %s", que)
		}
	}
	c := m.pedir(context.Background(), escribir(t, "s1", "a.txt"))
	espera("llegar un pedido")
	pd := m.pendiente()
	m.p.Decidir(pd.ID, DecisionSiempre)
	resultado(t, c, time.Second)
	espera("decidir")
	if rs := m.p.Estado(FiltroPermisos{}).Reglas; len(rs) != 1 {
		t.Fatalf("reglas: %+v", rs)
	}
	for len(cambios) > 0 {
		<-cambios
	}
	if err := m.p.QuitarRegla(m.p.Estado(FiltroPermisos{}).Reglas[0].ID); err != nil {
		t.Fatal(err)
	}
	espera("quitar la regla")
	if err := m.p.QuitarRegla("no-existe"); err != ErrReglaNoExiste {
		t.Fatalf("quitar una regla que no está: %v", err)
	}
	// Con la regla quitada el Write vuelve a preguntar.
	c = m.pedir(context.Background(), escribir(t, "s1", "a.txt"))
	m.p.Decidir(m.pendiente().ID, DecisionRechazar)
	resultado(t, c, time.Second)
}

// Un *Permisos nil (un daemon sin él) no rompe nada y no aprueba nada.
func TestPermisosNilNoHaceNada(t *testing.T) {
	var p *Permisos
	if r := p.Pedir(context.Background(), PeticionPermiso{Sesion: "s", Herramienta: "Bash"}); !r.Vacio() {
		t.Fatalf("%+v", r)
	}
	p.Baja("s")
	p.BajaTerminal("t")
	p.ConectarUI()()
	if p.HayUI() || len(p.Estado(FiltroPermisos{}).Pendientes) != 0 || len(p.Vista(FiltroPermisos{}).Destructivos[""]) != 5 {
		t.Fatal("un Permisos nil queda vacío")
	}
}

// El detalle que llega ya armado (OpenCode) manda sobre la entrada, se corta y
// también se compara con los destructivos.
func TestDetalleYaArmadoDeOpenCode(t *testing.T) {
	m := nuevoMundoPermisos(t, 60*time.Second)
	m.sesion("s1", "acme")
	defer m.p.ConectarUI()()
	c := m.pedir(context.Background(), PeticionPermiso{Sesion: "s1", Agente: "opencode", Herramienta: "bash", Detalle: "git reset --hard HEAD~1"})
	pd := m.pendiente()
	if pd.Agente != "opencode" || pd.Detalle != "git reset --hard HEAD~1" || pd.Destructivo != "git reset --hard" {
		t.Fatalf("%+v", pd)
	}
	m.p.Decidir(pd.ID, DecisionRechazar)
	resultado(t, c, time.Second)
}

// Un tope de pedidos pendientes: pasado el tope no se deciden aquí (el agente pregunta en su
// terminal), así que nada llena la ventana de la persona.
func TestHayUnTopeDePermisosPendientes(t *testing.T) {
	m := nuevoMundoPermisos(t, 60*time.Second)
	m.sesion("s1", "acme")
	defer m.p.ConectarUI()()
	ctx, cancelar := context.WithCancel(context.Background())
	defer cancelar()
	for i := 0; i < MaxPermisosPendientes; i++ {
		m.pedir(ctx, bash(t, "s1", "make"))
	}
	limite := time.Now().Add(5 * time.Second)
	for len(m.p.Estado(FiltroPermisos{}).Pendientes) < MaxPermisosPendientes && time.Now().Before(limite) {
		time.Sleep(5 * time.Millisecond)
	}
	if r := resultado(t, m.pedir(context.Background(), bash(t, "s1", "make")), time.Second); !r.Vacio() {
		t.Fatalf("pasado el tope no se decide nada: %+v", r)
	}
	if n := len(m.p.Estado(FiltroPermisos{}).Pendientes); n != MaxPermisosPendientes {
		t.Fatalf("pendientes: %d", n)
	}
}

// «Siempre» sobre un destructivo vale solo esta vez: no deja regla, así que lo siguiente de esa
// herramienta (aunque no sea destructivo) vuelve a preguntar.
func TestSiempreSobreUnDestructivoNoDejaRegla(t *testing.T) {
	m := nuevoMundoPermisos(t, 60*time.Second)
	m.sesion("s1", "acme")
	defer m.p.ConectarUI()()
	c := m.pedir(context.Background(), bash(t, "s1", "rm -rf build"))
	regla, err := m.p.Decidir(m.pendiente().ID, DecisionSiempre)
	if err != nil || regla {
		t.Fatalf("siempre sobre rm -rf no deja regla: %v %v", regla, err)
	}
	if r := resultado(t, c, time.Second); r.Decision != RespuestaAllow {
		t.Fatalf("esta vez sí: %+v", r)
	}
	if rs := m.p.Estado(FiltroPermisos{}).Reglas; len(rs) != 0 {
		t.Fatalf("no debe haber reglas: %+v", rs)
	}
	c = m.pedir(context.Background(), bash(t, "s1", "ls"))
	if pd := m.pendiente(); pd.Herramienta != "Bash" || pd.Destructivo != "" {
		t.Fatalf("el siguiente Bash vuelve a preguntar: %+v", pd)
	}
	m.p.Decidir(m.pendiente().ID, DecisionRechazar)
	resultado(t, c, time.Second)
}

// Un comando destructivo detrás de más de permisos.MaxDetalle bytes de relleno
// sigue siendo destructivo: la comprobación se hace sobre el texto entero y solo
// lo que se muestra se corta.
func TestDestructivoDespuesDelCorteDelDetalleSigueSiendoDestructivo(t *testing.T) {
	largo := "echo " + strings.Repeat("x", permisos.MaxDetalle+6000) + " && rm -rf /tmp/datos"
	casos := map[string]func(sesion string) PeticionPermiso{
		"claude": func(s string) PeticionPermiso { return bash(t, s, largo) },
		"opencode": func(s string) PeticionPermiso {
			return PeticionPermiso{Sesion: s, Agente: "opencode", Herramienta: "bash", Detalle: largo}
		},
	}
	for nombre, pet := range casos {
		t.Run(nombre, func(t *testing.T) {
			// Sin pestaña y con «siempre Bash» vivo: no se permite solo.
			m := nuevoMundoPermisos(t, 60*time.Second)
			m.sesion("s1", "acme")
			soltar := m.p.ConectarUI()
			c := m.pedir(context.Background(), PeticionPermiso{Sesion: "s1", Herramienta: pet("s1").Herramienta, Detalle: "make"})
			m.p.Decidir(m.pendiente().ID, DecisionSiempre)
			resultado(t, c, time.Second)
			soltar()
			if r := resultado(t, m.pedir(context.Background(), pet("s1")), time.Second); !r.Vacio() {
				t.Fatalf("un destructivo tras el corte no lo permite la regla: %+v", r)
			}

			// Con la pestaña abierta: pregunta, marcado como destructivo, con lo mostrado cortado.
			defer m.p.ConectarUI()()
			c = m.pedir(context.Background(), pet("s1"))
			pd := m.pendiente()
			if pd.Destructivo != "rm -rf" || !pd.Truncado || len(pd.Detalle) > permisos.MaxDetalle {
				t.Fatalf("debía marcarse destructivo y mostrarse cortado: destructivo=%q truncado=%v len=%d", pd.Destructivo, pd.Truncado, len(pd.Detalle))
			}
			if regla, _ := m.p.Decidir(pd.ID, DecisionSiempre); regla {
				t.Fatal("«siempre» sobre un destructivo no crea regla")
			}
			resultado(t, c, time.Second)
		})
	}
}

// Lo que resuelve una regla «siempre» no toca a la sesión: no pasa a «te necesita»
// y vuelve, que emitiría dos cambios y reiniciaría Desde (la Mesa ordena por él).
func TestUnaReglaNoRevuelveElEstadoDeLaSesion(t *testing.T) {
	m := nuevoMundoPermisos(t, 60*time.Second)
	m.sesion("s1", "acme")
	defer m.p.ConectarUI()()
	c := m.pedir(context.Background(), escribir(t, "s1", "a.txt"))
	m.p.Decidir(m.pendiente().ID, DecisionSiempre)
	resultado(t, c, time.Second)

	antes, _ := m.tr.Sesiones.Obtener("s1")
	cambios, cancelar := m.tr.Sesiones.Suscribir()
	defer cancelar()
	time.Sleep(10 * time.Millisecond) // que Desde de una vuelta posterior fuera distinto
	for i := 0; i < 3; i++ {
		if r := resultado(t, m.pedir(context.Background(), escribir(t, "s1", "b.txt")), time.Second); r.Origen != OrigenRegla {
			t.Fatalf("lo permite la regla: %+v", r)
		}
	}
	select {
	case ch := <-cambios:
		t.Fatalf("la regla no emite cambios de estado: %+v", ch)
	default:
	}
	despues, _ := m.tr.Sesiones.Obtener("s1")
	if despues.Estado != agente.Trabajando || !despues.Desde.Equal(antes.Desde) {
		t.Fatalf("la sesión sigue igual: antes=%+v despues=%+v", antes, despues)
	}

	// Lo que sí pregunta la marca «te necesita» mientras espera.
	cb := m.pedir(context.Background(), bash(t, "s1", "make"))
	pd := m.pendiente()
	if s, _ := m.tr.Sesiones.Obtener("s1"); s.Estado != agente.TeNecesita || s.Necesita != agente.NecesitaPermiso {
		t.Fatalf("esperando una decisión te necesita: %+v", s)
	}
	m.p.Decidir(pd.ID, DecisionAprobar)
	resultado(t, cb, time.Second)
	if s, _ := m.tr.Sesiones.Obtener("s1"); s.Estado != agente.Trabajando {
		t.Fatalf("decidido, vuelve a trabajar: %+v", s)
	}
}

// En un agente abierto a mano, `claude --resume <id>` en otra terminal informa la
// misma sesión: la regla es de la terminal donde se dio.
func TestLaReglaDeUnAgenteAManoNoLaHeredaOtraTerminalConLaMismaSesion(t *testing.T) {
	m := nuevoMundoPermisos(t, 60*time.Second)
	dir := t.TempDir()
	for _, id := range []string{"t1", "t2"} {
		if _, err := m.tr.Terminales.Crear(pty.Opciones{ID: id, Cmd: []string{"sleep", "30"}, Dir: dir}); err != nil {
			t.Fatal(err)
		}
	}
	defer m.p.ConectarUI()()
	pet := func(terminal string) PeticionPermiso {
		p := escribir(t, "", "x.txt")
		p.Terminal, p.SesionAgente, p.Cwd = terminal, "claude-A", dir
		return p
	}
	c := m.pedir(context.Background(), pet("t1"))
	m.p.Decidir(m.pendiente().ID, DecisionSiempre)
	resultado(t, c, time.Second)
	if r := resultado(t, m.pedir(context.Background(), pet("t1")), time.Second); r.Origen != OrigenRegla {
		t.Fatalf("en su terminal la regla vale: %+v", r)
	}

	c = m.pedir(context.Background(), pet("t2"))
	pd := m.pendiente()
	if pd.Terminal != "t2" || pd.Sesion != "claude-A" {
		t.Fatalf("la misma sesión en otra terminal pregunta: %+v", pd)
	}
	m.p.Decidir(pd.ID, DecisionRechazar)
	resultado(t, c, time.Second)
}

// `claude --resume <id>` de una sesión que lanzó amnesia, abierto en otra terminal:
// no se hace pasar por ella. No deja regla que la sesión gestionada herede ni la
// pone en «te necesita»; pregunta el agente.
func TestUnResumeEnOtraTerminalNoSeHacePasarPorLaSesionGestionada(t *testing.T) {
	m := nuevoMundoPermisos(t, 60*time.Second)
	m.sesion("s1", "acme")
	dir := t.TempDir()
	if _, err := m.tr.Terminales.Crear(pty.Opciones{ID: "t2", Cmd: []string{"sleep", "30"}, Dir: dir}); err != nil {
		t.Fatal(err)
	}
	defer m.p.ConectarUI()()

	manual := escribir(t, "", "x.txt")
	manual.Terminal, manual.SesionAgente, manual.Cwd = "t2", "s1", dir
	if r := resultado(t, m.pedir(context.Background(), manual), time.Second); r.Decision != "" {
		t.Fatalf("el resume en otra terminal no decide nada: %+v", r)
	}
	if s, _ := m.tr.Sesiones.Obtener("s1"); s.Estado != agente.Trabajando {
		t.Fatalf("no toca el estado de la sesión gestionada: %+v", s)
	}
	if e := m.p.Estado(FiltroPermisos{}); len(e.Pendientes) != 0 || len(e.Reglas) != 0 {
		t.Fatalf("ni pendientes ni reglas: %+v", e)
	}
}

// Una regla de la misma sesión dada en otra terminal no la cumple el pedido de la
// sesión gestionada (la terminal se compara siempre, no solo a mano).
func TestLaReglaDeOtraTerminalNoValeParaLaSesionGestionada(t *testing.T) {
	m := nuevoMundoPermisos(t, 60*time.Second)
	m.sesion("s1", "acme")
	m.p.mu.Lock()
	m.p.nuevaRegla(Permiso{Sesion: "s1", Terminal: "t2", Herramienta: "Write"})
	m.p.mu.Unlock()
	defer m.p.ConectarUI()()

	c := m.pedir(context.Background(), escribir(t, "s1", "x.txt"))
	pd := m.pendiente()
	if pd.Terminal != "term-s1" {
		t.Fatalf("pendiente: %+v", pd)
	}
	m.p.Decidir(pd.ID, DecisionSiempre)
	resultado(t, c, time.Second)
	if r := resultado(t, m.pedir(context.Background(), escribir(t, "s1", "x.txt")), time.Second); r.Origen != OrigenRegla {
		t.Fatalf("la de su terminal sí vale: %+v", r)
	}
}

// Una pregunta con opciones (AskUserQuestion) no es un permiso: se pinta con sus
// opciones, se contesta desde la interfaz (allow + respuestas) o se devuelve a la
// terminal (nada decidido). Aprobarla o darle «siempre» no tiene sentido.
func TestUnaPreguntaSeContestaDesdeLaInterfazOVuelveALaTerminal(t *testing.T) {
	m := nuevoMundoPermisos(t, 60*time.Second)
	m.sesion("s1", "acme")
	defer m.p.ConectarUI()()
	pregunta := func() PeticionPermiso {
		return PeticionPermiso{Sesion: "s1", Herramienta: "AskUserQuestion", Entrada: jsonEntrada(t, map[string]any{
			"questions": []map[string]any{{
				"question": "¿Qué base de datos?", "header": "Base", "multiSelect": false,
				"options": []map[string]any{{"label": "Postgres", "description": "la de siempre"}, {"label": "SQLite"}},
			}},
		})}
	}

	c := m.pedir(context.Background(), pregunta())
	pd := m.pendiente()
	if pd.Tipo != TipoPregunta || len(pd.Preguntas) != 1 || pd.Preguntas[0].Texto != "¿Qué base de datos?" || len(pd.Preguntas[0].Opciones) != 2 {
		t.Fatalf("la pregunta se expone con sus opciones: %+v", pd)
	}
	if !strings.Contains(pd.Detalle, "· Postgres") {
		t.Fatalf("el detalle en texto lista las opciones: %q", pd.Detalle)
	}
	if _, err := m.p.Decidir(pd.ID, DecisionAprobar); err != ErrDecisionInvalida {
		t.Fatalf("aprobar una pregunta no vale: %v", err)
	}
	if _, err := m.p.DecidirCon(pd.ID, DecisionResponder, nil); err == nil {
		t.Fatal("responder sin respuestas no vale")
	}
	if _, err := m.p.DecidirCon(pd.ID, DecisionResponder, map[string]string{"¿Qué base de datos?": "Postgres"}); err != nil {
		t.Fatal(err)
	}
	r := resultado(t, c, 2*time.Second)
	if r.Decision != RespuestaAllow || r.Respuestas["¿Qué base de datos?"] != "Postgres" {
		t.Fatalf("contestar = allow con las respuestas: %+v", r)
	}
	m.sinPendientes()

	c = m.pedir(context.Background(), pregunta())
	pd = m.pendiente()
	if _, err := m.p.DecidirCon(pd.ID, DecisionTerminal, nil); err != nil {
		t.Fatal(err)
	}
	if r := resultado(t, c, 2*time.Second); !r.Vacio() {
		t.Fatalf("«terminal» no decide nada: el agente pregunta en su consola: %+v", r)
	}
	// Un permiso corriente no admite «responder» ni «terminal».
	c = m.pedir(context.Background(), bash(t, "s1", "ls"))
	pd = m.pendiente()
	if _, err := m.p.DecidirCon(pd.ID, DecisionTerminal, nil); err != ErrDecisionInvalida {
		t.Fatalf("«terminal» en un permiso: %v", err)
	}
	if _, err := m.p.Decidir(pd.ID, DecisionAprobar); err != nil {
		t.Fatal(err)
	}
	resultado(t, c, 2*time.Second)
}
