package app

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/agente"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/pty"
)

// tokenDePrueba es un token con la forma de uno de GitHub: debe tacharse.
const tokenDePrueba = "ghp_Ab3Ab3Ab3Ab3Ab3Ab3Ab3Ab3Ab3Ab3Ab3Ab3"

func entornoPTY() []string {
	return []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME"), "TERM=xterm-256color", "LANG=C.UTF-8"}
}

// terminalConGuion abre una PTY real que ejecuta el guion (marcas OSC 133 incluidas,
// como las emite una shell con integración) y se queda viva.
func terminalConGuion(t *testing.T, tr *Trabajo, o pty.Opciones, guion string) *pty.Terminal {
	t.Helper()
	o.Cmd = []string{"bash", "--norc", "--noprofile", "-c", guion + "\nsleep 60"}
	o.Dir, o.Env = t.TempDir(), entornoPTY()
	term, err := tr.Terminales.Crear(o)
	if err != nil {
		t.Fatal(err)
	}
	return term
}

// esperarComandoTerminado espera a que la terminal tenga un comando cerrado.
func esperarComandoTerminado(t *testing.T, term *pty.Terminal) {
	t.Helper()
	tope := time.Now().Add(8 * time.Second)
	for time.Now().Before(tope) {
		cs := term.Comandos()
		if n := len(cs); n > 0 && !cs[n-1].EnCurso {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("la terminal no cerró ningún comando: %+v", term.Comandos())
}

// guionQueFalla imita `GITHUB_TOKEN=… make test` fallando: el token también va en
// la línea tecleada (entre las marcas B y C), mucha salida con otro token en medio,
// los errores y el resumen al final, y el código 2 marcado por la shell.
func guionQueFalla() string {
	return fmt.Sprintf(`printf '\033]133;A\007\033]133;B\007GITHUB_TOKEN=%[1]s make test\r\n\033]133;C\007'
for i in $(seq 1 150); do printf 'compilando paquete %%d\r\n' $i; done
printf 'export GITHUB_TOKEN=%[1]s\r\nclonando con %[1]s listo\r\n'
printf 'main.go:9: undefined: calcular\r\n--- FAIL: TestTotales (0.00s)\r\nFAIL\r\nmake: *** [Makefile:3: test] Error 1\r\n'
printf '\033]133;D;2\007'`, tokenDePrueba)
}

const guionQuePasa = `printf '\033]133;A\007\033]133;B\007go build\r\n\033]133;C\007compilado\r\n\033]133;D;0\007'`

func trabajoConTerminales(t *testing.T) *Trabajo {
	t.Helper()
	tr := &Trabajo{Sesiones: agente.NuevoRegistro(), Persona: "ana"}
	tr.Terminales = pty.NuevoGestor(nil)
	t.Cleanup(func() { tr.Terminales.TerminarTodas(time.Second) })
	return tr
}

// El criterio de hecho del hito: con tres terminales reales (una con un comando que
// falla) y una cuarta de otra persona, `terminales` devuelve solo las del workspace
// y de la persona de la sesión, y la salida del comando fallido llega recortada y
// sin el token que estaba en ella. Una sesión de otro workspace no ve ninguna.
func TestTerminalesDelWorkspaceYSalidaRecortadaSinSecretos(t *testing.T) {
	tr := trabajoConTerminales(t)
	falla := terminalConGuion(t, tr, pty.Opciones{ID: "acme-1-sh1", Tarjeta: "ACME-1", Workspace: "acme", Persona: "ana"}, guionQueFalla())
	bien := terminalConGuion(t, tr, pty.Opciones{ID: "acme-2-sh1", Tarjeta: "ACME-2", Workspace: "acme", Persona: "ana"}, guionQuePasa)
	ajena := terminalConGuion(t, tr, pty.Opciones{ID: "otro-9-sh1", Tarjeta: "OTRO-9", Workspace: "otro", Persona: "ana"}, guionQueFalla())
	deLuis := terminalConGuion(t, tr, pty.Opciones{ID: "acme-3-sh1", Tarjeta: "ACME-3", Workspace: "acme", Persona: "luis"}, guionQueFalla())
	for _, term := range []*pty.Terminal{falla, bien, ajena, deLuis} {
		esperarComandoTerminado(t, term)
	}
	// Una shell suelta, sin workspace, tampoco la ve nadie.
	suelta := terminalConGuion(t, tr, pty.Opciones{ID: "sh-1"}, guionQueFalla())
	esperarComandoTerminado(t, suelta)

	tr.Sesiones.Registrar(agente.Sesion{ID: "s-acme", Agente: "claude", Tarjeta: "ACME-1", Workspace: "acme", Persona: "ana", Terminal: "acme-1"})
	tr.Sesiones.Registrar(agente.Sesion{ID: "s-otro", Agente: "claude", Workspace: "otro", Persona: "ana", Terminal: "otro-1"})
	acme, _ := tr.Sesiones.Obtener("s-acme")
	otro, _ := tr.Sesiones.Obtener("s-otro")

	lista := tr.TerminalesDe(acme)
	var ids []string
	for _, r := range lista {
		ids = append(ids, r.ID)
	}
	if len(ids) != 2 || ids[0] != "acme-1-sh1" || ids[1] != "acme-2-sh1" {
		t.Fatalf("la sesión de acme debe ver solo sus dos terminales (primero la de su tarjeta): %v", ids)
	}
	if r := lista[0]; !r.Fallo || r.Codigo == nil || *r.Codigo != 2 || !strings.HasSuffix(r.Ultimo, " make test") || r.Tarjeta != "ACME-1" {
		t.Fatalf("resumen de la terminal que falló: %+v", r)
	}
	if r := lista[1]; r.Fallo || r.Codigo == nil || *r.Codigo != 0 || r.Ultimo != "go build" {
		t.Fatalf("resumen de la que va bien: %+v", r)
	}
	texto := tr.TextoTerminales(acme)
	if strings.Contains(texto, tokenDePrueba) || strings.Contains(texto, "Ab3Ab3Ab3Ab3") {
		t.Fatalf("el token de la línea del comando llegó a la lista de terminales:\n%s", texto)
	}
	if !strings.Contains(texto, "acme-1-sh1") || !strings.Contains(texto, "FALLÓ con código 2") || strings.Contains(texto, "otro-9") || strings.Contains(texto, "acme-3-sh1") || strings.Contains(texto, "sh-1") {
		t.Fatalf("texto de terminales:\n%s", texto)
	}

	// La salida del comando fallido: recortada, con el error y el resumen, sin el token.
	out, err := tr.TextoSalidaTerminal(acme, "acme-1-sh1", "fallo")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, tokenDePrueba) || strings.Contains(out, "Ab3Ab3Ab3Ab3") {
		t.Fatalf("el token llegó al agente:\n%s", out)
	}
	for _, quiero := range []string{"$ GITHUB_TOKEN=•••••• make test", "falló (código 2)", "undefined: calcular", "--- FAIL: TestTotales", "make: *** [Makefile:3: test] Error 1", "GITHUB_TOKEN=••••••", "líneas omitidas"} {
		if !strings.Contains(out, quiero) {
			t.Errorf("falta %q en:\n%s", quiero, out)
		}
	}
	if n := strings.Count(out, "compilando paquete"); n >= 40 {
		t.Fatalf("la salida no se recortó: %d líneas de compilación", n)
	}
	if lineas := strings.Count(out, "\n"); lineas > 40+12 {
		t.Fatalf("demasiadas líneas (%d):\n%s", lineas, out)
	}

	// Lo que está fuera de su alcance responde igual que lo que no existe.
	for _, id := range []string{"otro-9-sh1", "acme-3-sh1", "sh-1", "no-existe"} {
		if _, err := tr.TextoSalidaTerminal(acme, id, ""); err != ErrTerminalNoVisible {
			t.Errorf("%s: la sesión de acme no debe verla (%v)", id, err)
		}
	}
	// Una sesión de otro workspace no ve las de acme; solo las suyas.
	if _, err := tr.TextoSalidaTerminal(otro, "acme-1-sh1", ""); err != ErrTerminalNoVisible {
		t.Fatalf("una sesión de otro workspace no debe ver la salida: %v", err)
	}
	if rs := tr.TerminalesDe(otro); len(rs) != 1 || rs[0].ID != "otro-9-sh1" {
		t.Fatalf("la sesión de otro workspace ve %+v", rs)
	}
}

func TestSalidaTerminalCuanto(t *testing.T) {
	tr := trabajoConTerminales(t)
	term := terminalConGuion(t, tr, pty.Opciones{ID: "t", Workspace: "acme", Persona: "ana"}, guionQueFalla()+"\n"+guionQuePasa)
	for tope := time.Now().Add(8 * time.Second); len(term.Comandos()) < 2 || term.Comandos()[1].EnCurso; {
		if time.Now().After(tope) {
			t.Fatal("faltan comandos")
		}
		time.Sleep(20 * time.Millisecond)
	}

	ultimo, err := tr.SalidaTerminal("t", Cuanto{Modo: CuantoUltimo})
	if err != nil || len(ultimo.Comandos) != 1 || ultimo.Comandos[0].Comando != "go build" || ultimo.Comandos[0].Fallo {
		t.Fatalf("último: %+v %v", ultimo, err)
	}
	fallo, _ := tr.SalidaTerminal("t", Cuanto{Modo: CuantoFallo})
	if len(fallo.Comandos) != 1 || !strings.HasSuffix(fallo.Comandos[0].Comando, " make test") || !fallo.Comandos[0].Fallo {
		t.Fatalf("fallo: %+v", fallo)
	}
	dos, _ := tr.SalidaTerminal("t", Cuanto{Modo: CuantoN, N: 2})
	if len(dos.Comandos) != 2 || !strings.HasSuffix(dos.Comandos[0].Comando, " make test") || dos.Comandos[1].Comando != "go build" {
		t.Fatalf("dos: %+v", dos)
	}
	pantalla, _ := tr.SalidaTerminal("t", Cuanto{Modo: CuantoPantalla})
	if len(pantalla.Comandos) != 0 || len(pantalla.Pantalla) == 0 || !strings.Contains(pantalla.Texto, "compilado") {
		t.Fatalf("pantalla: %+v", pantalla)
	}
	if strings.Contains(pantalla.Texto, tokenDePrueba) {
		t.Fatal("la pantalla lleva el token")
	}
	// Una terminal sin comandos marcados cae a la pantalla.
	solo := terminalConGuion(t, tr, pty.Opciones{ID: "u", Workspace: "acme", Persona: "ana"}, `printf 'hola desde un script\r\n'`)
	_ = solo
	var o SalidaTerminal
	for tope := time.Now().Add(5 * time.Second); time.Now().Before(tope); time.Sleep(20 * time.Millisecond) {
		o, _ = tr.SalidaTerminal("u", Cuanto{Modo: CuantoUltimo})
		if len(o.Pantalla) > 0 {
			break
		}
	}
	if len(o.Comandos) != 0 || !strings.Contains(o.Texto, "No hay comandos marcados") || !strings.Contains(o.Texto, "hola desde un script") {
		t.Fatalf("sin comandos: %+v", o)
	}
	if _, err := tr.SalidaTerminal("nada", Cuanto{Modo: CuantoUltimo}); err == nil {
		t.Fatal("una terminal inexistente debe fallar")
	}
}

func TestParseCuanto(t *testing.T) {
	for in, quiero := range map[string]Cuanto{
		"": {Modo: CuantoUltimo}, "ultimo": {Modo: CuantoUltimo}, " FALLO ": {Modo: CuantoFallo},
		"pantalla": {Modo: CuantoPantalla}, "3": {Modo: CuantoN, N: 3}, "10": {Modo: CuantoN, N: 10},
	} {
		if got, err := ParseCuanto(in); err != nil || got != quiero {
			t.Errorf("%q: %+v %v", in, got, err)
		}
	}
	for _, mal := range []string{"0", "11", "-1", "todo", "1.5"} {
		if _, err := ParseCuanto(mal); err != ErrCuantoInvalido {
			t.Errorf("%q debe ser inválido: %v", mal, err)
		}
	}
}

// Sin marcas de la shell (el caso normal: ni bash ni zsh las emiten solos) el
// comando se segmenta por el primer plano y, sin código, el fallo se deduce de la salida.
func TestFalloSinCodigoSeDeduceDeLaSalida(t *testing.T) {
	tr := trabajoConTerminales(t)
	term, err := tr.Terminales.Crear(pty.Opciones{ID: "i", Workspace: "acme", Persona: "ana", Cmd: []string{"bash", "--norc", "--noprofile", "-i"}, Dir: t.TempDir(), Env: entornoPTY()})
	if err != nil {
		t.Fatal(err)
	}
	_ = term.Escribir([]byte("bash -c 'echo preparando; echo \"make: *** [test] Error 1\"; sleep 2; exit 1'\n"))
	var o SalidaTerminal
	for tope := time.Now().Add(10 * time.Second); time.Now().Before(tope); time.Sleep(50 * time.Millisecond) {
		o, _ = tr.SalidaTerminal("i", Cuanto{Modo: CuantoUltimo})
		if len(o.Comandos) == 1 && !o.Comandos[0].EnCurso {
			break
		}
	}
	if len(o.Comandos) != 1 {
		t.Fatalf("no se segmentó el comando: %+v", o)
	}
	c := o.Comandos[0]
	if c.Codigo != nil || !c.Fallo || !c.FalloPorLaSalida || !strings.Contains(strings.Join(c.Lineas, "\n"), "make: *** [test] Error 1") {
		t.Fatalf("%+v", c)
	}
	if !strings.Contains(o.Texto, "parece que falló") {
		t.Fatalf("el texto debe decir que se dedujo:\n%s", o.Texto)
	}
	for _, l := range c.Lineas {
		if strings.HasSuffix(strings.TrimSpace(l), "$") {
			t.Errorf("el prompt de la shell se coló en la salida: %q", l)
		}
	}
}

func TestPareceDePrompt(t *testing.T) {
	for l, quiero := range map[string]bool{"ana@pc:~/p$ ": true, "root@x:/# ": true, "❯": true, "listo.": false, "": false, "a > b": false} {
		if got := pareceDePrompt(l); got != quiero {
			t.Errorf("%q: %v", l, got)
		}
	}
}

func TestHaceCuanto(t *testing.T) {
	for d, quiero := range map[time.Duration]string{time.Second: "hace un momento", 30 * time.Second: "hace 30 s", 3 * time.Minute: "hace 3 min", 5 * time.Hour: "hace 5 h", 72 * time.Hour: "hace 3 días"} {
		if got := haceCuanto(d); got != quiero {
			t.Errorf("%v: %q", d, got)
		}
	}
}

// El agente lee la regla de «la otra terminal» en el contexto de su tarjeta.
func TestContextoDeLaTarjetaExplicaLaOtraTerminal(t *testing.T) {
	texto := ContextoTarjeta(domain.Tarjeta{ID: "ACME-1", Titulo: "Algo"}, domain.Tablero{Nombre: "Acme"}, 0)
	for _, quiero := range []string{"la otra terminal", "tu misma tarjeta", "pregunta cuál", "terminal_output"} {
		if !strings.Contains(texto, quiero) {
			t.Errorf("el contexto de la tarjeta no dice %q", quiero)
		}
	}
}

// La terminal de la tarjeta de la sesión va primero aunque otra del workspace haya
// fallado más tarde (la regla de «la otra terminal»: la de la misma tarjeta gana),
// y las que fallan van antes que las que no.
func TestTerminalesLaDeLaTarjetaVaPrimeroAunqueOtraFalleMasTarde(t *testing.T) {
	tr := trabajoConTerminales(t)
	propia := terminalConGuion(t, tr, pty.Opciones{ID: "acme-1-sh1", Tarjeta: "ACME-1", Workspace: "acme", Persona: "ana"}, guionQueFalla())
	esperarComandoTerminado(t, propia)
	time.Sleep(60 * time.Millisecond)
	masTarde := terminalConGuion(t, tr, pty.Opciones{ID: "acme-2-sh1", Tarjeta: "ACME-2", Workspace: "acme", Persona: "ana"}, guionQueFalla())
	esperarComandoTerminado(t, masTarde)
	time.Sleep(60 * time.Millisecond)
	bien := terminalConGuion(t, tr, pty.Opciones{ID: "acme-3-sh1", Tarjeta: "ACME-3", Workspace: "acme", Persona: "ana"}, guionQuePasa)
	esperarComandoTerminado(t, bien)

	tr.Sesiones.Registrar(agente.Sesion{ID: "s-acme", Agente: "claude", Tarjeta: "ACME-1", Workspace: "acme", Persona: "ana", Terminal: "acme-1"})
	acme, _ := tr.Sesiones.Obtener("s-acme")
	lista := tr.TerminalesDe(acme)
	var ids []string
	for _, r := range lista {
		ids = append(ids, r.ID)
	}
	if len(ids) != 3 || ids[0] != "acme-1-sh1" || ids[1] != "acme-2-sh1" || ids[2] != "acme-3-sh1" {
		t.Fatalf("orden: la de la tarjeta, luego la que falló más tarde, luego la que va bien: %v", ids)
	}
	if !lista[1].Cuando.After(lista[0].Cuando) {
		t.Fatalf("la prueba pide que la otra haya fallado más tarde: %v vs %v", lista[1].Cuando, lista[0].Cuando)
	}
}

// Una sesión sin workspace ni tablero no ve las terminales sin workspace (una
// shell suelta, el asistente): «sin workspace» no es un workspace al que pertenecer.
func TestSesionSinWorkspaceNoVeLasShellsSueltas(t *testing.T) {
	tr := trabajoConTerminales(t)
	suelta := terminalConGuion(t, tr, pty.Opciones{ID: "sh-1", Persona: "ana"}, guionQueFalla())
	esperarComandoTerminado(t, suelta)

	tr.Sesiones.Registrar(agente.Sesion{ID: "s-sin", Agente: "claude", Persona: "ana", Terminal: "x"})
	sin, _ := tr.Sesiones.Obtener("s-sin")
	if rs := tr.TerminalesDe(sin); len(rs) != 0 {
		t.Fatalf("una sesión sin workspace ve %+v", rs)
	}
	if txt, err := tr.TextoSalidaTerminal(sin, "sh-1", ""); err != ErrTerminalNoVisible {
		t.Fatalf("una sesión sin workspace leyó una shell suelta (%v):\n%s", err, txt)
	}
}
