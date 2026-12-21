package app

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	gitad "github.com/antoniojosev/amnesia/internal/adapters/git"
	"github.com/antoniojosev/amnesia/internal/agente"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/workspace"
)

func TestCrearSubtareaNaceConSuMadreYLaMadreLoAnota(t *testing.T) {
	s, ctx := servicio(t)
	madre, err := s.CrearTarjeta(ctx, "ls", olga, NuevaTarjeta{Titulo: "Mapa por estado"})
	if err != nil {
		t.Fatal(err)
	}
	hija, err := s.CrearSubtarea(ctx, "ls", agenteA, NuevaSubtarea{Padre: madre.ID, Titulo: "Endpoint de estados", Spec: "Qué\nel endpoint\n\nHecho cuando\n- [ ] responde 200"})
	if err != nil {
		t.Fatal(err)
	}
	if hija.Padre != madre.ID || hija.Tipo != domain.TipoTrabajo || len(hija.Spec) != 1 || len(hija.Spec[0].HechoCuando) != 1 {
		t.Fatalf("hija: %+v", hija)
	}
	m, _ := s.Tarjeta("ls", madre.ID)
	if len(m.Bitacora) != 1 || !strings.Contains(m.Bitacora[0].Texto, hija.ID) || m.Bitacora[0].Autor.Tipo != domain.AutorAgente {
		t.Fatalf("la madre debe anotar la subtarea: %+v", m.Bitacora)
	}
	hs, err := s.Hijas("ls", madre.ID)
	if err != nil || len(hs) != 1 || hs[0].ID != hija.ID {
		t.Fatalf("hijas: %v %+v", err, hs)
	}

	// Una subtarea de una subtarea vale; de una tarjeta que no existe, no; sin título, no.
	nieta, err := s.CrearSubtarea(ctx, "ls", olga, NuevaSubtarea{Padre: hija.ID, Titulo: "Test del endpoint"})
	if err != nil || nieta.Padre != hija.ID {
		t.Fatalf("nieta: %v %+v", err, nieta)
	}
	if !s.EsDescendiente("ls", nieta.ID, madre.ID) || s.EsDescendiente("ls", madre.ID, nieta.ID) || s.EsDescendiente("ls", madre.ID, madre.ID) {
		t.Fatal("EsDescendiente: la nieta cuelga de la madre, no al revés ni de sí misma")
	}
	if _, err := s.CrearSubtarea(ctx, "ls", olga, NuevaSubtarea{Padre: "LS-099", Titulo: "x"}); err == nil {
		t.Fatal("la madre debe existir")
	}
	if _, err := s.CrearSubtarea(ctx, "ls", olga, NuevaSubtarea{Padre: madre.ID, Titulo: "  "}); err == nil {
		t.Fatal("sin título no hay subtarea")
	}
	if _, err := s.CrearSubtarea(ctx, "ls", olga, NuevaSubtarea{Titulo: "x"}); err == nil {
		t.Fatal("sin madre no es una subtarea")
	}
	// Ciclo: la madre no puede colgar de su nieta.
	if err := s.FijarPadre(ctx, "ls", madre.ID, olga, nieta.ID); err == nil {
		t.Fatal("la madre de la madre no puede ser su nieta")
	}
}

func gitSalida(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// entornoHijas es el entorno de sesiones con un repo real, dos repos gestionados
// (para que heredar el repo de la madre no sea la salida «el único gestionado») y el
// preparador de verdad.
func entornoHijas(t *testing.T) *entornoSesiones {
	t.Helper()
	t.Setenv("SHELL", "/bin/sh")
	e := nuevoEntornoSesiones(t)
	// Un nombre neutro para el repo de prueba.
	repo := filepath.Join(filepath.Dir(e.repo), "acme-web")
	if err := os.Rename(e.repo, repo); err != nil {
		t.Fatal(err)
	}
	e.repo = repo
	ws := e.ws
	ws.Repos = workspace.Repos{Gestionados: []string{"acme-web", "otro"}}
	ws.Worktrees = workspace.Worktrees{Ruta: "{repo}-{slug}", Rama: "feature/{slug}", BasePorDefecto: "main"}
	e.ws = ws
	e.tr.UsarWorkspaces([]workspace.Workspace{ws})
	e.tr.Preparador = workspace.Preparador{Git: gitad.Cliente{}, Puertos: puertoFijo(4100)}
	return e
}

// El worktree de una subtarea parte de la rama de su madre (repo real): lo que la
// madre ya tenía commiteado está en la hija, la base queda anotada y el repo se
// hereda sin pedirlo. Sin madre con worktree, parte de la base del workspace.
func TestTrabajarUnaHijaParteDeLaRamaDeLaMadre(t *testing.T) {
	e := entornoHijas(t)
	madre, err := e.tr.Svc.CrearTarjeta(e.ctx, "ls", olga, NuevaTarjeta{Titulo: "Mapa por estado"})
	if err != nil {
		t.Fatal(err)
	}
	hija, err := e.tr.Svc.CrearSubtarea(e.ctx, "ls", olga, NuevaSubtarea{Padre: madre.ID, Titulo: "Endpoint de estados"})
	if err != nil {
		t.Fatal(err)
	}

	// La madre aún no tiene worktree: la hija parte de main (la base del workspace)
	// y, sin repo propio ni el de la madre, hay que decir cuál.
	if _, err := e.tr.Trabajar(e.ctx, PeticionTrabajo{Tablero: "ls", Tarjeta: hija.ID, Autor: olga}); err == nil || !strings.Contains(err.Error(), "indica el repo") {
		t.Fatalf("sin repo en la madre ni en la hija: %v", err)
	}

	// La madre trabaja en acme-web y commitea algo en su rama.
	rm, err := e.tr.Trabajar(e.ctx, PeticionTrabajo{Tablero: "ls", Tarjeta: madre.ID, Repo: "acme-web", Autor: olga})
	if err != nil {
		t.Fatal(err)
	}
	leerLanzamiento(t, rm.Worktree)
	if err := os.WriteFile(filepath.Join(rm.Worktree, "de-la-madre.txt"), []byte("hola"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitSalida(t, rm.Worktree, "add", "de-la-madre.txt")
	gitSalida(t, rm.Worktree, "commit", "-q", "-m", "trabajo de la madre")

	// La hija, sin pedir repo ni base, hereda el repo y parte de la rama de la madre.
	rh, err := e.tr.Trabajar(e.ctx, PeticionTrabajo{Tablero: "ls", Tarjeta: hija.ID, Autor: olga})
	if err != nil {
		t.Fatal(err)
	}
	if rh.Base != rm.Rama || rh.Rama == rm.Rama || rh.Worktree == rm.Worktree {
		t.Fatalf("la hija tiene su propia rama y carpeta, con la de la madre por base: madre %+v hija %+v", rm, rh)
	}
	if _, err := os.Stat(filepath.Join(rh.Worktree, "de-la-madre.txt")); err != nil {
		t.Fatalf("la hija debe partir de lo que la madre ya había commiteado: %v", err)
	}
	if got := gitSalida(t, rh.Worktree, "rev-parse", "--abbrev-ref", "HEAD"); got != rh.Rama {
		t.Fatalf("rama del worktree de la hija: %s", got)
	}
	if out, err := exec.Command("git", "-C", rh.Worktree, "merge-base", "--is-ancestor", rm.Rama, "HEAD").CombinedOutput(); err != nil {
		t.Fatalf("la rama de la madre debe ser ancestra de la de la hija: %v\n%s", err, out)
	}
	tj, _ := e.tr.Svc.Tarjeta("ls", hija.ID)
	if len(tj.Repos) != 1 || tj.Repos[0].Repo != "acme-web" || tj.Repos[0].Base != rm.Rama {
		t.Fatalf("la hija registra el repo heredado y la rama de la madre como base: %+v", tj.Repos)
	}
}

// Una base pedida a mano gana sobre la rama de la madre; y con la madre sin
// worktree (o en otro repo) la hija parte de la base del workspace.
func TestTrabajarUnaHijaRespetaLaBasePedidaYLaMadreSinWorktree(t *testing.T) {
	e := entornoHijas(t)
	madre, _ := e.tr.Svc.CrearTarjeta(e.ctx, "ls", olga, NuevaTarjeta{Titulo: "Madre"})
	h1, _ := e.tr.Svc.CrearSubtarea(e.ctx, "ls", olga, NuevaSubtarea{Padre: madre.ID, Titulo: "Con la madre sin worktree"})
	h2, _ := e.tr.Svc.CrearSubtarea(e.ctx, "ls", olga, NuevaSubtarea{Padre: madre.ID, Titulo: "Con base pedida"})

	// Madre sin worktree: la hija parte de main.
	r1, err := e.tr.Trabajar(e.ctx, PeticionTrabajo{Tablero: "ls", Tarjeta: h1.ID, Repo: "acme-web", Autor: olga})
	if err != nil {
		t.Fatal(err)
	}
	if r1.Base != "main" {
		t.Fatalf("sin worktree en la madre, la base es la del workspace: %+v", r1)
	}
	leerLanzamiento(t, r1.Worktree)

	rm, err := e.tr.Trabajar(e.ctx, PeticionTrabajo{Tablero: "ls", Tarjeta: madre.ID, Repo: "acme-web", Autor: olga})
	if err != nil {
		t.Fatal(err)
	}
	leerLanzamiento(t, rm.Worktree)
	r2, err := e.tr.Trabajar(e.ctx, PeticionTrabajo{Tablero: "ls", Tarjeta: h2.ID, Repo: "acme-web", Base: "main", Autor: olga})
	if err != nil {
		t.Fatal(err)
	}
	if r2.Base != "main" {
		t.Fatalf("la base pedida gana sobre la rama de la madre: %+v", r2)
	}
}

// Dos hijas de la misma madre que van a escribir el mismo archivo salen marcadas;
// el archivo que solo toca una no. Los archivos vienen del hook PreToolUse
// (Conversacion.AlTocarArchivo) y el estado del agente, del registro de sesiones.
func TestHijasQueTocanElMismoArchivoSalenMarcadas(t *testing.T) {
	s, ctx := servicio(t)
	tr := &Trabajo{Svc: s, Sesiones: agente.NuevoRegistro()}
	madre, _ := s.CrearTarjeta(ctx, "ls", olga, NuevaTarjeta{Titulo: "Madre"})
	a, _ := s.CrearSubtarea(ctx, "ls", olga, NuevaSubtarea{Padre: madre.ID, Titulo: "A"})
	b, _ := s.CrearSubtarea(ctx, "ls", olga, NuevaSubtarea{Padre: madre.ID, Titulo: "B"})
	c, _ := s.CrearSubtarea(ctx, "ls", olga, NuevaSubtarea{Padre: madre.ID, Titulo: "C"})

	// Cada hija trabaja en su propio worktree: la ruta absoluta difiere, la relativa coincide.
	sa := agente.Sesion{ID: "sa", Tablero: "ls", Tarjeta: a.ID, Worktree: "/ws/repo-a"}
	sb := agente.Sesion{ID: "sb", Tablero: "ls", Tarjeta: b.ID, Worktree: "/ws/repo-b"}
	sc := agente.Sesion{ID: "sc", Tablero: "ls", Tarjeta: c.ID, Worktree: "/ws/repo-c"}
	for _, x := range []agente.Sesion{sa, sb, sc} {
		tr.Sesiones.Registrar(x)
	}
	tr.Sesiones.Actualizar("sb", func(x *agente.Sesion) { x.Estado = agente.Trabajando })
	tr.AlTocarArchivo(sa, "/ws/repo-a/web/mapa.go")
	tr.AlTocarArchivo(sa, "/ws/repo-a/solo-a.go")
	tr.AlTocarArchivo(sb, "/ws/repo-b/web/mapa.go")
	tr.AlTocarArchivo(sb, "/ws/repo-b/web/mapa.go") // repetido
	tr.AlTocarArchivo(sc, "/ws/repo-c/web/otro.go")

	hs, err := tr.HijasDe("ls", madre.ID)
	if err != nil || len(hs) != 3 {
		t.Fatalf("hijas: %v %+v", err, hs)
	}
	porID := map[string]Hija{}
	for _, h := range hs {
		porID[h.ID] = h
	}
	ha, hb, hc := porID[a.ID], porID[b.ID], porID[c.ID]
	if !slices.Equal(ha.Archivos, []string{"solo-a.go", "web/mapa.go"}) || !slices.Equal(hb.Archivos, []string{"web/mapa.go"}) {
		t.Fatalf("archivos relativos a su worktree: %+v %+v", ha.Archivos, hb.Archivos)
	}
	if len(ha.Comparte) != 1 || ha.Comparte[0].Archivo != "web/mapa.go" || !slices.Equal(ha.Comparte[0].Con, []string{b.ID}) {
		t.Fatalf("A comparte web/mapa.go con B: %+v", ha.Comparte)
	}
	if len(hb.Comparte) != 1 || !slices.Equal(hb.Comparte[0].Con, []string{a.ID}) {
		t.Fatalf("B comparte web/mapa.go con A: %+v", hb.Comparte)
	}
	if len(hc.Comparte) != 0 || !slices.Equal(hc.Archivos, []string{"web/otro.go"}) {
		t.Fatalf("C no choca con nadie: %+v", hc)
	}
	if hb.Agente != string(agente.Trabajando) || ha.Agente != string(agente.Preparando) {
		t.Fatalf("estado del agente: A %q B %q", ha.Agente, hb.Agente)
	}
	// Las hijas de otra madre no cuentan.
	otra, _ := s.CrearTarjeta(ctx, "ls", olga, NuevaTarjeta{Titulo: "Otra madre"})
	if hs, _ := tr.HijasDe("ls", otra.ID); len(hs) != 0 {
		t.Fatalf("la otra madre no tiene hijas: %+v", hs)
	}
}

// El estado del sensor de la terminal de la hija y el archivo que OpenCode va a
// escribir (POST /hooks/terminal/archivo) llegan a la vista de la madre. Solo
// cuenta una terminal viva de este daemon y una carpeta que es de una tarjeta.
func TestHijasConSensorYArchivosDeOpenCode(t *testing.T) {
	e := entornoHijas(t)
	madre, _ := e.tr.Svc.CrearTarjeta(e.ctx, "ls", olga, NuevaTarjeta{Titulo: "Madre"})
	hija, _ := e.tr.Svc.CrearSubtarea(e.ctx, "ls", olga, NuevaSubtarea{Padre: madre.ID, Titulo: "Hija"})
	rh, err := e.tr.Trabajar(e.ctx, PeticionTrabajo{Tablero: "ls", Tarjeta: hija.ID, Repo: "acme-web", Autor: olga})
	if err != nil {
		t.Fatal(err)
	}
	leerLanzamiento(t, rh.Worktree)

	if !e.tr.ArchivoTocadoEnTerminal(PeticionArchivoTocado{Terminal: rh.Terminal, Cwd: rh.Worktree, Agente: "opencode", Ruta: filepath.Join(rh.Worktree, "web", "x.go")}) {
		t.Fatal("una terminal viva de una tarjeta debe anotar el archivo")
	}
	// Una ruta relativa es de la carpeta de OpenCode, aunque sea una subcarpeta del worktree.
	sub := filepath.Join(rh.Worktree, "web")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if !e.tr.ArchivoTocadoEnTerminal(PeticionArchivoTocado{Terminal: rh.Terminal, Cwd: sub, Agente: "opencode", Ruta: filepath.Join("c", "uno.go")}) {
		t.Fatal("la ruta relativa también se anota")
	}
	for _, mala := range []PeticionArchivoTocado{
		{Terminal: "no-existe", Cwd: rh.Worktree, Ruta: "a"},
		{Terminal: rh.Terminal, Cwd: "/nada/de/amnesia", Ruta: "a"},
		{Terminal: rh.Terminal, Cwd: rh.Worktree, Ruta: ""},
		{Terminal: rh.Terminal, Cwd: rh.Worktree, Ruta: strings.Repeat("a", maxRutaTocada+1)},
	} {
		if e.tr.ArchivoTocadoEnTerminal(mala) {
			t.Fatalf("no debía anotar %+v", mala)
		}
	}
	hs, err := e.tr.HijasDe("ls", madre.ID)
	if err != nil || len(hs) != 1 {
		t.Fatalf("hijas: %v %+v", err, hs)
	}
	h := hs[0]
	if !slices.Equal(h.Archivos, []string{"web/c/uno.go", "web/x.go"}) {
		t.Fatalf("archivos: %+v", h.Archivos)
	}
	if h.Sensor == nil {
		t.Fatalf("la hija tiene terminal viva: debe traer el estado del sensor: %+v", h)
	}
	// Lo que el agente de la hija informa por OSC 7501 llega a la vista de la madre
	// (el sleep mantiene un comando en primer plano: al volver la shell, el sensor da
	// por terminado al agente).
	term, err := e.tr.Terminales.Obtener(rh.Terminal)
	if err != nil {
		t.Fatal(err)
	}
	if err := term.Escribir([]byte(`printf '\033]7501;state=working:app=claude-code\033\\'; sleep 8` + "\n")); err != nil {
		t.Fatal(err)
	}
	limite := time.Now().Add(10 * time.Second)
	for {
		hs, _ := e.tr.HijasDe("ls", madre.ID)
		if len(hs) == 1 && hs[0].Sensor != nil && hs[0].Sensor.Agente == "working" {
			break
		}
		if time.Now().After(limite) {
			t.Fatalf("el estado working de la hija no llegó a la madre: %+v", hs)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if h.Rama != rh.Rama || h.Agente == "" {
		t.Fatalf("rama y agente: %+v", h)
	}
}
