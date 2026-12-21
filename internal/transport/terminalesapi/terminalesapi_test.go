package terminalesapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/agente"
	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/hub"
	"github.com/antoniojosev/amnesia/internal/pty"
	"github.com/antoniojosev/amnesia/internal/transport/termws"
	"github.com/antoniojosev/amnesia/internal/workspace"
)

type entorno struct {
	srv *httptest.Server
	tr  *app.Trabajo
	wt  string
}

func montar(t *testing.T) *entorno {
	t.Helper()
	ctx := context.Background()
	h, err := hub.Abrir(ctx, hub.NewMemStore())
	if err != nil {
		t.Fatal(err)
	}
	svc := app.NuevoServicio(h)
	yo := domain.Autor{Tipo: domain.AutorPersona, ID: "olga"}
	if _, err := svc.NuevoTablero(ctx, "per", "PER", "Personal", []string{"olga"}, yo); err != nil {
		t.Fatal(err)
	}
	for _, titulo := range []string{"con worktree", "sin worktree", "en otro host"} {
		if _, err := svc.CrearTarjeta(ctx, "per", yo, app.NuevaTarjeta{Titulo: titulo}); err != nil {
			t.Fatal(err)
		}
	}
	wt := t.TempDir()
	if err := svc.Campo(ctx, "per", "PER-001", yo, "repos", []domain.RepoTrabajo{{Repo: "api", Worktree: "mi-host:" + wt}}); err != nil {
		t.Fatal(err)
	}
	if err := svc.Campo(ctx, "per", "PER-003", yo, "repos", []domain.RepoTrabajo{{Repo: "api", Worktree: "otro:" + wt}}); err != nil {
		t.Fatal(err)
	}
	tr := &app.Trabajo{
		Svc: svc, Sesiones: agente.NuevoRegistro(), URLDaemon: "http://127.0.0.1:1", Shell: "/bin/sh",
		PuertoDe: func(tarjeta string) int {
			if tarjeta == "PER-001" {
				return 4301
			}
			return 0
		},
	}
	tr.Terminales = pty.NuevoGestor(tr.AlCerrarTerminal)
	tr.UsarWorkspaces([]workspace.Workspace{{Nombre: "personal", Host: "mi-host", Raiz: "/r", Tablero: workspace.Tablero{ID: "per", Prefijo: "PER"}}})
	t.Cleanup(func() { tr.Terminales.TerminarTodas(time.Second) })
	mux := http.NewServeMux()
	Registrar(mux, tr)
	termws.Registrar(mux, tr.Terminales)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return &entorno{srv: srv, tr: tr, wt: wt}
}

func (e *entorno) llamar(t *testing.T, metodo, ruta string, cuerpo any, salida any) int {
	t.Helper()
	var rd bytes.Reader
	if cuerpo != nil {
		b, _ := json.Marshal(cuerpo)
		rd = *bytes.NewReader(b)
	}
	req, _ := http.NewRequest(metodo, e.srv.URL+ruta, &rd)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if salida != nil {
		_ = json.NewDecoder(res.Body).Decode(salida)
	}
	return res.StatusCode
}

func quiero(t *testing.T, got, want int) {
	t.Helper()
	if got != want {
		t.Fatalf("estado %d, quería %d", got, want)
	}
}

// ejecutar corre un comando en la terminal y espera a ver su salida (con el marcador).
func ejecutar(t *testing.T, e *entorno, id, cmd string) string {
	t.Helper()
	term, err := e.tr.Terminales.Obtener(id)
	if err != nil {
		t.Fatal(err)
	}
	c := term.Enganchar()
	defer c.Soltar()
	_ = c.Escribir([]byte(cmd + "\n"))
	var acc strings.Builder
	fin := time.After(5 * time.Second)
	for {
		select {
		case b, ok := <-c.Salida:
			if !ok {
				t.Fatalf("terminal cerrada; salida: %q", acc.String())
			}
			acc.Write(b)
			if strings.Contains(acc.String(), "]FIN") {
				return acc.String()
			}
		case <-fin:
			t.Fatalf("timeout; salida: %q", acc.String())
		}
	}
}

func TestShellDeTarjeta(t *testing.T) {
	e := montar(t)
	t.Setenv("SECRETO_DEL_DAEMON", "filtrado")
	var i1, i2 pty.Info
	quiero(t, e.llamar(t, "POST", "/api/tableros/per/tarjetas/PER-001/shells", nil, &i1), 201)
	quiero(t, e.llamar(t, "POST", "/api/tableros/per/tarjetas/PER-001/shells", nil, &i2), 201)
	if i1.ID != "per-001-sh1" || i2.ID != "per-001-sh2" || i1.Tarjeta != "PER-001" || i1.Dir != e.wt || !i1.Viva {
		t.Fatalf("infos: %+v %+v", i1, i2)
	}
	out := ejecutar(t, e, i1.ID, `echo "[$AMNESIA_CARD|$PORT|$AMNESIA_TERMINAL|$AMNESIA_WORKSPACE|$AMNESIA_SESSION|$SECRETO_DEL_DAEMON|$(pwd)]F""IN"`)
	if !strings.Contains(out, "[PER-001|4301|per-001-sh1|personal|||"+e.wt+"]FIN") {
		t.Fatalf("entorno del shell: %q", out)
	}
	// hueco: al cerrar sh1 y abrir otro, sh1 se reutiliza solo si fue olvidado.
	quiero(t, e.llamar(t, "DELETE", "/api/terminales/per-001-sh1", nil, nil), 200)
	var i3 pty.Info
	quiero(t, e.llamar(t, "POST", "/api/tableros/per/tarjetas/PER-001/shells", nil, &i3), 201)
	if i3.ID != "per-001-sh1" {
		t.Fatalf("id reutilizado: %s", i3.ID)
	}

	// filtro por tarjeta
	var lista []pty.Info
	quiero(t, e.llamar(t, "GET", "/api/terminales?tarjeta=PER-001", nil, &lista), 200)
	if len(lista) != 2 {
		t.Fatalf("filtro: %+v", lista)
	}
	quiero(t, e.llamar(t, "GET", "/api/terminales?tarjeta=PER-009", nil, &lista), 200)
	if lista == nil || len(lista) != 0 {
		t.Fatalf("filtro vacío: %#v", lista)
	}
}

func TestShellDeTarjetaErrores(t *testing.T) {
	e := montar(t)
	quiero(t, e.llamar(t, "POST", "/api/tableros/per/tarjetas/PER-002/shells", nil, nil), 409) // sin worktree
	quiero(t, e.llamar(t, "POST", "/api/tableros/per/tarjetas/PER-003/shells", nil, nil), 409) // worktree de otro host
	quiero(t, e.llamar(t, "POST", "/api/tableros/per/tarjetas/PER-999/shells", nil, nil), 404)
	quiero(t, e.llamar(t, "POST", "/api/tableros/nada/tarjetas/PER-001/shells", nil, nil), 404)
	var err struct{ Error string }
	e.llamar(t, "POST", "/api/tableros/per/tarjetas/PER-002/shells", nil, &err)
	if !strings.Contains(err.Error, "worktree") {
		t.Fatalf("mensaje: %q", err.Error)
	}
}

func TestShellAislado(t *testing.T) {
	e := montar(t)
	t.Setenv("SECRETO_DEL_DAEMON", "filtrado")
	home := t.TempDir()
	t.Setenv("HOME", home)
	var i1, i2 pty.Info
	quiero(t, e.llamar(t, "POST", "/api/terminales", nil, &i1), 201) // sin cuerpo: $HOME
	quiero(t, e.llamar(t, "POST", "/api/terminales", PeticionAislada{Dir: e.wt}, &i2), 201)
	if i1.ID != "sh-1" || i1.Tarjeta != "" || i1.Dir != home || i2.ID != "sh-2" || i2.Dir != e.wt {
		t.Fatalf("infos: %+v %+v", i1, i2)
	}
	out := ejecutar(t, e, "sh-2", `echo "[$AMNESIA_TERMINAL|$AMNESIA_CARD|$AMNESIA_WORKSPACE|$SECRETO_DEL_DAEMON]F""IN"`)
	if !strings.Contains(out, "[sh-2|||]FIN") {
		t.Fatalf("entorno aislado: %q", out)
	}
	quiero(t, e.llamar(t, "POST", "/api/terminales", PeticionAislada{Dir: "/no/existe/jamas"}, nil), 400)
	f, _ := os.CreateTemp(t.TempDir(), "f")
	quiero(t, e.llamar(t, "POST", "/api/terminales", PeticionAislada{Dir: f.Name()}, nil), 400)
	quiero(t, e.llamar(t, "POST", "/api/terminales", nil, nil), 201)
}

func TestCerrarTerminal(t *testing.T) {
	e := montar(t)
	quiero(t, e.llamar(t, "DELETE", "/api/terminales/no-existe", nil, nil), 404)

	// Terminal "de agente": su sesión en curso bloquea el cierre salvo forzar.
	term, err := e.tr.Terminales.Crear(pty.Opciones{ID: "per-001", Tarjeta: "PER-001", Dir: e.wt, Cmd: []string{"/bin/sh"}, Env: []string{"PATH=" + os.Getenv("PATH")}})
	if err != nil {
		t.Fatal(err)
	}
	e.tr.RegistrarSesionTerminal("per-001", "s1")
	e.tr.Sesiones.Registrar(agente.Sesion{ID: "s1", Tablero: "per", Tarjeta: "PER-001", Terminal: "per-001"})
	for _, est := range []agente.Estado{agente.Preparando, agente.Trabajando, agente.TeNecesita, agente.Idle} {
		est := est
		e.tr.Sesiones.Actualizar("s1", func(s *agente.Sesion) { s.Estado = est })
		quiero(t, e.llamar(t, "DELETE", "/api/terminales/per-001", nil, nil), 409)
	}
	if !term.Info().Viva {
		t.Fatal("el 409 no debe matar la terminal")
	}
	quiero(t, e.llamar(t, "DELETE", "/api/terminales/per-001?forzar=1", nil, nil), 200)
	if _, err := e.tr.Terminales.Obtener("per-001"); err == nil {
		t.Fatal("la terminal debe quedar olvidada")
	}

	// Un shell sin sesión de agente se cierra sin forzar.
	var info pty.Info
	quiero(t, e.llamar(t, "POST", "/api/terminales", nil, &info), 201)
	quiero(t, e.llamar(t, "DELETE", "/api/terminales/"+info.ID, nil, nil), 200)
	var lista []pty.Info
	e.llamar(t, "GET", "/api/terminales", nil, &lista)
	if len(lista) != 0 {
		t.Fatalf("quedan terminales: %+v", lista)
	}
}

// GET /api/terminales/{id}/salida devuelve la salida recortada y sin secretos del
// último comando (o del que pida «cuanto»).
func TestSalidaDeLaTerminal(t *testing.T) {
	e := montar(t)
	token := "ghp_Ab3Ab3Ab3Ab3Ab3Ab3Ab3Ab3Ab3Ab3Ab3Ab3"
	guion := `printf '\033]133;A\007\033]133;B\007GITHUB_TOKEN=` + token + ` make test\r\n\033]133;C\007'
for i in $(seq 1 100); do printf 'compilando %d\r\n' $i; done
printf 'usando ` + token + `\r\nmain.go:9: undefined: calcular\r\nFAIL\r\n\033]133;D;2\007'
sleep 30`
	if _, err := e.tr.Terminales.Crear(pty.Opciones{
		ID: "con-fallo", Cmd: []string{"bash", "--norc", "--noprofile", "-c", guion}, Dir: e.wt,
		Env: []string{"PATH=" + os.Getenv("PATH"), "TERM=xterm-256color", "LANG=C.UTF-8"},
	}); err != nil {
		t.Fatal(err)
	}
	var o app.SalidaTerminal
	for tope := time.Now().Add(8 * time.Second); time.Now().Before(tope); time.Sleep(30 * time.Millisecond) {
		o = app.SalidaTerminal{}
		if e.llamar(t, "GET", "/api/terminales/con-fallo/salida?cuanto=fallo", nil, &o) == http.StatusOK && len(o.Comandos) == 1 {
			break
		}
	}
	if len(o.Comandos) != 1 {
		t.Fatalf("sin comando: %+v", o)
	}
	c := o.Comandos[0]
	if c.Comando != "GITHUB_TOKEN=•••••• make test" || c.Codigo == nil || *c.Codigo != 2 || !c.Fallo || o.Terminal != "con-fallo" {
		t.Fatalf("%+v", c)
	}
	if strings.Contains(o.Texto, token) || strings.Contains(c.Comando, token) || strings.Contains(strings.Join(c.Lineas, "\n"), token) {
		t.Fatalf("el token salió por la API: %s", o.Texto)
	}
	if !strings.Contains(o.Texto, "undefined: calcular") || len(c.Lineas) > 40+3 {
		t.Fatalf("recorte: %d líneas\n%s", len(c.Lineas), o.Texto)
	}
	// Por omisión, el último comando.
	var ult app.SalidaTerminal
	quiero(t, e.llamar(t, "GET", "/api/terminales/con-fallo/salida", nil, &ult), http.StatusOK)
	if ult.Cuanto != "ultimo" || len(ult.Comandos) != 1 {
		t.Fatalf("por omisión: %+v", ult)
	}
	quiero(t, e.llamar(t, "GET", "/api/terminales/con-fallo/salida?cuanto=todo", nil, nil), http.StatusBadRequest)
	quiero(t, e.llamar(t, "GET", "/api/terminales/no-existe/salida", nil, nil), http.StatusNotFound)
}

// Una shell extra de una tarjeta lleva su workspace y su persona: es lo que decide
// qué agentes pueden ver la terminal. Una shell suelta no lleva ninguno.
func TestLasShellsLlevanSuWorkspaceYPersona(t *testing.T) {
	e := montar(t)
	e.tr.Persona = "ana"
	var i pty.Info
	quiero(t, e.llamar(t, "POST", "/api/tableros/per/tarjetas/PER-001/shells", nil, &i), 201)
	if i.Workspace != "personal" || i.Persona != "ana" || i.Tarjeta != "PER-001" {
		t.Fatalf("shell de tarjeta: %+v", i)
	}
	var s pty.Info
	quiero(t, e.llamar(t, "POST", "/api/terminales", map[string]string{"dir": e.wt}, &s), 201)
	if s.Workspace != "" || s.Persona != "" {
		t.Fatalf("una shell suelta no es de ningún workspace: %+v", s)
	}
}
