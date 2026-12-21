package memoria

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/adapters/memstore"
	"github.com/antoniojosev/amnesia/internal/domain"
)

// ---- repos git temporales ----

func gitEn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func repoTemporal(t *testing.T) string {
	t.Helper()
	d := t.TempDir()
	gitEn(t, d, "init", "-q", "-b", "main")
	gitEn(t, d, "config", "user.email", "dev@example.com")
	gitEn(t, d, "config", "user.name", "Dev")
	gitEn(t, d, "config", "commit.gpgsign", "false")
	return d
}

func commitEn(t *testing.T, d, archivo, msg string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(filepath.Join(d, archivo)), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(d, archivo), []byte(msg+time.Now().String()), 0o644); err != nil {
		t.Fatal(err)
	}
	gitEn(t, d, "add", "-A")
	gitEn(t, d, "commit", "-q", "-m", msg)
	return gitEn(t, d, "rev-parse", "HEAD")
}

func nuevoCommits(t *testing.T) (Commits, *reflejoFalso) {
	t.Helper()
	s := nuevoServicio(t)
	rf := &reflejoFalso{}
	s.Reflejo = rf
	return Commits{Memoria: s}, rf
}

func guardarSesion(t *testing.T, c Commits, se domain.Sesion) {
	t.Helper()
	if se.Herramienta == "" {
		se.Herramienta = domain.HerramientaClaude
	}
	if se.Origen == "" {
		se.Origen = domain.OrigenAmnesia
	}
	mem, err := c.Memoria.Almacenes.De(se.Workspace)
	if err != nil {
		t.Fatal(err)
	}
	if err := mem.GuardarSesion(context.Background(), se); err != nil {
		t.Fatal(err)
	}
}

func hechos(t *testing.T, c Commits, ws, sesion string) []domain.Observacion {
	t.Helper()
	rs, err := c.Memoria.Buscar(context.Background(), ws, memstore.Consulta{Sesion: sesion, Tipos: []domain.TipoObs{domain.ObsHecho}, Limite: 100})
	if err != nil {
		t.Fatal(err)
	}
	var out []domain.Observacion
	for _, r := range rs {
		out = append(out, r.Observacion)
	}
	return out
}

// Sesión de una tarjeta: los commits de su rama (base..HEAD) quedan como hechos,
// con su sesión, repo, tarjeta y archivos, y se reflejan en la tarjeta. Los
// mensajes no llevan ninguna marca: es el modo invisible.
func TestRegistrarCommitsDeLaRamaDeLaTarjeta(t *testing.T) {
	c, rf := nuevoCommits(t)
	ctx := context.Background()
	d := repoTemporal(t)
	commitEn(t, d, "base.txt", "base")
	gitEn(t, d, "checkout", "-q", "-b", "feature/ls-001-mapa")
	c1 := commitEn(t, d, "src/mapa.go", "añade el mapa\n\nUsa una cuadrícula de 8x8.")
	c2 := commitEn(t, d, "src/mapa_test.go", "prueba el mapa")
	guardarSesion(t, c, domain.Sesion{ID: "s1", Workspace: "personal", Repo: "catalogo", Dir: d, Tablero: "ls", Tarjeta: "LS-001", Inicio: time.Now().Add(-time.Hour)})

	res, err := c.Registrar(ctx, PeticionCommits{Workspace: "personal", Sesion: "s1", Dir: d, Base: "main", Hilo: "h1"})
	if err != nil || res.ErrReflejo != nil {
		t.Fatalf("%v %v", err, res.ErrReflejo)
	}
	if res.Rama != "feature/ls-001-mapa" || len(res.Registrados) != 2 || res.Existentes != 0 {
		t.Fatalf("resultado: %+v", res)
	}
	hs := hechos(t, c, "personal", "s1")
	if len(hs) != 2 {
		t.Fatalf("un hecho por commit: %+v", hs)
	}
	porTitulo := map[string]domain.Observacion{}
	for _, h := range hs {
		porTitulo[h.Titulo] = h
		if h.Autor != domain.AutorObsCommit || h.Tipo != domain.ObsHecho || h.Estado != domain.ObsVigente ||
			h.Repo != "catalogo" || h.Tarjeta != "LS-001" || h.Sesion != "s1" || h.Hilo != "h1" {
			t.Errorf("vínculos del hecho: %+v", h)
		}
	}
	h1 := porTitulo["commit "+c1[:7]+": añade el mapa"]
	if h1.ID == "" || !strings.Contains(h1.Texto, "cuadrícula de 8x8") || !strings.Contains(h1.Texto, c1) ||
		!strings.Contains(h1.Texto, "feature/ls-001-mapa") || len(h1.Archivos) != 1 || h1.Archivos[0] != "src/mapa.go" {
		t.Fatalf("hecho del primer commit: %+v", h1)
	}
	if h2 := porTitulo["commit "+c2[:7]+": prueba el mapa"]; h2.ID == "" || !h2.TS.After(h1.TS) && !h2.TS.Equal(h1.TS) {
		t.Fatalf("hecho del segundo commit: %+v", h2)
	}

	// Con tarjeta se reflejan en su bitácora, con el sha como autor (así el
	// reflejo reconoce lo que ya está y la tarjeta no repite la nota).
	if len(rf.llamadas) != 2 {
		t.Fatalf("reflejos: %d", len(rf.llamadas))
	}
	for _, l := range rf.llamadas {
		if l.tablero != "ls" || l.autor.Tipo != domain.AutorCommit || len(l.autor.ID) != 40 || l.autor.Persona != "Dev" || l.obs.Tipo != domain.ObsHecho {
			t.Errorf("reflejo: %+v", l)
		}
	}

	// Idempotente: repetir el cierre no duplica nada, y los nuevos sí entran.
	res, err = c.Registrar(ctx, PeticionCommits{Workspace: "personal", Sesion: "s1", Dir: d, Base: "main"})
	if err != nil || len(res.Registrados) != 0 || res.Existentes != 2 || len(rf.llamadas) != 2 {
		t.Fatalf("repetido: %+v %v (%d reflejos)", res, err, len(rf.llamadas))
	}
	commitEn(t, d, "src/otro.go", "otro más")
	if res, err = c.Registrar(ctx, PeticionCommits{Workspace: "personal", Sesion: "s1", Dir: d, Base: "main"}); err != nil || len(res.Registrados) != 1 || res.Existentes != 2 {
		t.Fatalf("uno nuevo: %+v %v", res, err)
	}
	if n := len(hechos(t, c, "personal", "s1")); n != 3 {
		t.Fatalf("tres hechos: %d", n)
	}
}

// Lo que no se pide se toma de la sesión guardada.
func TestRegistrarTomaLoDeLaSesionGuardada(t *testing.T) {
	c, rf := nuevoCommits(t)
	d := repoTemporal(t)
	commitEn(t, d, "a", "base")
	gitEn(t, d, "checkout", "-q", "-b", "rama")
	commitEn(t, d, "b", "trabajo")
	guardarSesion(t, c, domain.Sesion{ID: "s1", Workspace: "personal", Repo: "api", Dir: d, Hilo: "h-pagos", Tablero: "ls", Tarjeta: "LS-009"})
	res, err := c.Registrar(context.Background(), PeticionCommits{Workspace: "personal", Sesion: "s1", Base: "main"})
	if err != nil || len(res.Registrados) != 1 {
		t.Fatalf("%+v %v", res, err)
	}
	o := res.Registrados[0]
	if o.Repo != "api" || o.Hilo != "h-pagos" || o.Tarjeta != "LS-009" || len(rf.llamadas) != 1 || rf.llamadas[0].tablero != "ls" {
		t.Fatalf("%+v %+v", o, rf.llamadas)
	}
}

// Una sesión sin tarjeta parte del HEAD que tenía el repo al empezar: registra
// lo que hizo ella, no la historia previa, y no toca el hub.
func TestRegistrarSesionSinTarjetaPartiendoDelHeadDeInicio(t *testing.T) {
	c, rf := nuevoCommits(t)
	ctx := context.Background()
	d := repoTemporal(t)
	commitEn(t, d, "a", "historia 1")
	commitEn(t, d, "b", "historia 2")
	guardarSesion(t, c, domain.Sesion{ID: "libre", Workspace: "personal", Repo: "catalogo", Dir: d, Hilo: "h-checkout", Inicio: time.Now()})
	if err := c.AnotarInicio(ctx, "personal", "libre", d); err != nil {
		t.Fatal(err)
	}
	commitEn(t, d, "c", "arregla el checkout")
	commitEn(t, d, "d", "agrega el test")
	// Retomar no mueve el punto de partida.
	if err := c.AnotarInicio(ctx, "personal", "libre", d); err != nil {
		t.Fatal(err)
	}

	res, err := c.Registrar(ctx, PeticionCommits{Workspace: "personal", Sesion: "libre"})
	if err != nil || len(res.Registrados) != 2 {
		t.Fatalf("solo los commits de la sesión: %+v %v", res, err)
	}
	for _, o := range res.Registrados {
		if o.Tarjeta != "" || o.Repo != "catalogo" || o.Sesion != "libre" || o.Hilo != "h-checkout" {
			t.Errorf("ligado a repo + sesión + hilo, sin tarjeta: %+v", o)
		}
	}
	if len(rf.llamadas) != 0 {
		t.Fatalf("sin tarjeta no hay reflejo: %+v", rf.llamadas)
	}
}

// Sin base ni HEAD de inicio (una sesión heredada), el recurso es la fecha de inicio.
func TestRegistrarSinPuntoDePartidaUsaLaFechaDeInicio(t *testing.T) {
	c, _ := nuevoCommits(t)
	d := repoTemporal(t)
	t.Setenv("GIT_AUTHOR_DATE", "2020-01-01T10:00:00Z")
	t.Setenv("GIT_COMMITTER_DATE", "2020-01-01T10:00:00Z")
	commitEn(t, d, "a", "viejo")
	t.Setenv("GIT_AUTHOR_DATE", "")
	t.Setenv("GIT_COMMITTER_DATE", "")
	commitEn(t, d, "b", "de la sesión")
	guardarSesion(t, c, domain.Sesion{ID: "s1", Workspace: "personal", Dir: d, Inicio: time.Now().Add(-time.Hour)})
	res, err := c.Registrar(context.Background(), PeticionCommits{Workspace: "personal", Sesion: "s1"})
	if err != nil || len(res.Registrados) != 1 || !strings.Contains(res.Registrados[0].Titulo, "de la sesión") {
		t.Fatalf("%+v %v", res, err)
	}
	// Sin inicio conocido no se adivina nada.
	guardarSesion(t, c, domain.Sesion{ID: "s2", Workspace: "personal", Dir: d})
	if res, err = c.Registrar(context.Background(), PeticionCommits{Workspace: "personal", Sesion: "s2"}); err != nil || len(res.Registrados) != 0 {
		t.Fatalf("sin punto de partida: %+v %v", res, err)
	}
}

// Dos sesiones sobre los mismos commits (retomar, o dos terminales en un
// worktree) no los registran dos veces.
func TestRegistrarUnCommitUnaSolaVezEntreSesiones(t *testing.T) {
	c, _ := nuevoCommits(t)
	ctx := context.Background()
	d := repoTemporal(t)
	commitEn(t, d, "a", "base")
	gitEn(t, d, "checkout", "-q", "-b", "rama")
	commitEn(t, d, "b", "trabajo")
	guardarSesion(t, c, domain.Sesion{ID: "s1", Workspace: "personal", Dir: d})
	guardarSesion(t, c, domain.Sesion{ID: "s2", Workspace: "personal", Dir: d})
	r1, _ := c.Registrar(ctx, PeticionCommits{Workspace: "personal", Sesion: "s1", Base: "main"})
	r2, _ := c.Registrar(ctx, PeticionCommits{Workspace: "personal", Sesion: "s2", Base: "main"})
	if len(r1.Registrados) != 1 || len(r2.Registrados) != 0 || r2.Existentes != 1 {
		t.Fatalf("%+v %+v", r1, r2)
	}
}

func TestRegistrarSinNadaQueRegistrar(t *testing.T) {
	c, _ := nuevoCommits(t)
	ctx := context.Background()
	// Carpeta sin git y repo sin commits: sin error y sin observaciones.
	sinGit := t.TempDir()
	vacio := repoTemporal(t)
	for _, d := range []string{sinGit, vacio, ""} {
		guardarSesion(t, c, domain.Sesion{ID: "s-" + filepath.Base(d), Workspace: "personal", Dir: d})
		res, err := c.Registrar(ctx, PeticionCommits{Workspace: "personal", Sesion: "s-" + filepath.Base(d), Base: "main"})
		if err != nil || len(res.Registrados) != 0 {
			t.Errorf("dir %q: %+v %v", d, res, err)
		}
	}
	if _, err := c.Registrar(ctx, PeticionCommits{Workspace: "personal"}); !errors.Is(err, domain.ErrMemoriaInvalida) {
		t.Errorf("sin sesión: %v", err)
	}
	// Una base que el repo no conoce es un error (el llamador lo registra y sigue).
	d := repoTemporal(t)
	commitEn(t, d, "a", "uno")
	if _, err := c.Registrar(ctx, PeticionCommits{Workspace: "personal", Sesion: "x", Dir: d, Base: "no-existe"}); err == nil {
		t.Error("una base desconocida debe fallar")
	}
	if _, err := c.Registrar(ctx, PeticionCommits{Workspace: "personal", Sesion: "x", Dir: d, Base: "--all"}); err == nil {
		t.Error("una base con forma de opción debe fallar")
	}
}

// Si el hub falla, la observación queda en la memoria (la fuente) y el fallo se avisa.
func TestRegistrarConservaLaMemoriaSiFallaElReflejo(t *testing.T) {
	c, rf := nuevoCommits(t)
	rf.err = errors.New("hub caído")
	d := repoTemporal(t)
	commitEn(t, d, "a", "base")
	gitEn(t, d, "checkout", "-q", "-b", "rama")
	commitEn(t, d, "b", "trabajo")
	guardarSesion(t, c, domain.Sesion{ID: "s1", Workspace: "personal", Dir: d, Tablero: "ls", Tarjeta: "LS-1"})
	res, err := c.Registrar(context.Background(), PeticionCommits{Workspace: "personal", Sesion: "s1", Base: "main"})
	if err != nil || len(res.Registrados) != 1 || res.ErrReflejo == nil {
		t.Fatalf("%+v %v", res, err)
	}
	if n := len(hechos(t, c, "personal", "s1")); n != 1 {
		t.Fatalf("la memoria conserva el hecho: %d", n)
	}
}
