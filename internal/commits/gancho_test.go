package commits

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/domain"
)

// Lo que entra a la rama por un merge o un pull (aquí, otra rama que la base
// local no tiene, como un origin/main adelantado) no es de la sesión ni de la
// tarjeta: solo cuentan los commits de la propia línea de la rama.
func TestRangoYDesdeNoCuentanLoQueEntraPorMerge(t *testing.T) {
	ctx := context.Background()
	d := repo(t)
	commit(t, d, "a", "base")
	git(t, d, "checkout", "-q", "-b", "ajena")
	commit(t, d, "x", "ajeno uno")
	commit(t, d, "y", "ajeno dos")
	git(t, d, "checkout", "-q", "-b", "feature/x", "main")
	commit(t, d, "f", "propio")
	git(t, d, "merge", "-q", "--no-ff", "-m", "trae lo ajeno", "ajena")
	commit(t, d, "g", "propio dos")

	cs, err := Escaner{}.Rango(ctx, d, "main", 0)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(msgs(cs), "|"); got != "propio|propio dos" {
		t.Fatalf("Rango no debe traer lo del merge: %q", got)
	}
	cs, err = Escaner{}.Desde(ctx, d, time.Now().Add(-time.Hour), 0)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(msgs(cs), "|"); got != "base|propio|propio dos" {
		t.Fatalf("Desde no debe traer lo del merge: %q", got)
	}
}

func TestRangoSoloLosDeLaRama(t *testing.T) {
	ctx := context.Background()
	d := repo(t)
	commit(t, d, "a", "base")
	git(t, d, "checkout", "-q", "-b", "feature/x")
	if cs, err := (Escaner{}).Rango(ctx, d, "main", 0); err != nil || len(cs) != 0 {
		t.Fatalf("recién creada la rama no tiene commits propios: %v %v", cs, err)
	}
	commit(t, d, "f", "uno")
	commit(t, d, "g", "dos")
	// Un merge de main en la rama no cuenta como commit de la tarjeta.
	git(t, d, "checkout", "-q", "main")
	commit(t, d, "m", "de main")
	git(t, d, "checkout", "-q", "feature/x")
	git(t, d, "merge", "-q", "--no-ff", "-m", "merge main", "main")

	cs, err := Escaner{}.Rango(ctx, d, "main", 0)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(msgs(cs), "|"); got != "uno|dos" {
		t.Fatalf("antiguos primero y sin merges: %q", got)
	}
	if cs, _ = (Escaner{}).Rango(ctx, d, "main", 1); len(cs) != 1 || cs[0].Mensaje != "dos" {
		t.Fatalf("con tope quedan los más recientes: %v", msgs(cs))
	}
	if r := (Escaner{}).Rama(ctx, d); r != "feature/x" {
		t.Fatalf("rama: %q", r)
	}
	fs, err := Escaner{}.Archivos(ctx, d, cs[0].SHA)
	if err != nil || len(fs) != 1 || fs[0] != "g" {
		t.Fatalf("archivos: %v %v", fs, err)
	}
}

func TestRangoNoAceptaOpciones(t *testing.T) {
	d := repo(t)
	commit(t, d, "a", "uno")
	for _, malo := range []string{"", "--output=/tmp/x", "-n1", "a b", "main\n--all"} {
		if _, err := (Escaner{}).Rango(context.Background(), d, malo, 0); !errors.Is(err, ErrRefInvalida) {
			t.Errorf("Rango(%q) debía rechazarse: %v", malo, err)
		}
	}
	if (Escaner{}).EsCommit(context.Background(), d, "--all") {
		t.Error("EsCommit no acepta opciones")
	}
	if _, err := (Escaner{}).Archivos(context.Background(), d, "--stat"); !errors.Is(err, ErrRefInvalida) {
		t.Errorf("Archivos no acepta opciones: %v", err)
	}
}

func TestDesdeUnaFecha(t *testing.T) {
	ctx := context.Background()
	d := repo(t)
	// Un commit antiguo (fecha fijada) y uno de hoy.
	t.Setenv("GIT_AUTHOR_DATE", "2020-01-01T10:00:00Z")
	t.Setenv("GIT_COMMITTER_DATE", "2020-01-01T10:00:00Z")
	commit(t, d, "a", "viejo")
	t.Setenv("GIT_AUTHOR_DATE", "")
	t.Setenv("GIT_COMMITTER_DATE", "")
	commit(t, d, "b", "nuevo")
	cs, err := Escaner{}.Desde(ctx, d, time.Now().Add(-time.Hour), 0)
	if err != nil || len(cs) != 1 || cs[0].Mensaje != "nuevo" {
		t.Fatalf("solo lo posterior a la fecha: %v %v", msgs(cs), err)
	}
}

func hookDe(t *testing.T, d string) string {
	t.Helper()
	return filepath.Join(d, ".git", "hooks", "post-commit")
}

func TestGanchoSoloSeInstalaEnVisible(t *testing.T) {
	ctx := context.Background()
	d := repo(t)
	g := Ganchos{}
	bin := "/opt/amne sia/amnesia" // con espacio: se cita

	// Invisible (y el modo vacío, que es el defecto): no se instala nada.
	for _, modo := range []string{domain.CommitsInvisible, ""} {
		r, err := g.AplicarModo(ctx, d, bin, modo)
		if err != nil || r.Accion != GanchoNada {
			t.Fatalf("modo %q: %+v %v", modo, r, err)
		}
		if _, err := os.Stat(hookDe(t, d)); !os.IsNotExist(err) {
			t.Fatalf("en modo %q no debe existir el post-commit: %v", modo, err)
		}
	}

	// Visible: se instala, ejecutable y con el binario citado.
	r, err := g.AplicarModo(ctx, d, bin, domain.CommitsVisible)
	if err != nil || r.Accion != GanchoInstalado || r.Ruta != hookDe(t, d) {
		t.Fatalf("visible: %+v %v", r, err)
	}
	st, err := os.Stat(hookDe(t, d))
	if err != nil || st.Mode().Perm()&0o111 == 0 {
		t.Fatalf("el gancho debe ser ejecutable: %v %v", st, err)
	}
	b, _ := os.ReadFile(hookDe(t, d))
	if !strings.HasPrefix(string(b), "#!/bin/sh\n") || !strings.Contains(string(b), MarcaGancho) || !strings.Contains(string(b), "'/opt/amne sia/amnesia' hook post-commit") || !strings.Contains(string(b), "|| true") {
		t.Fatalf("script: %s", b)
	}
	// Repetir actualiza (por si cambió el binario).
	if r, err = g.AplicarModo(ctx, d, "/otro/amnesia", domain.CommitsVisible); err != nil || r.Accion != GanchoActualizado {
		t.Fatalf("repetir: %+v %v", r, err)
	}
	if b, _ = os.ReadFile(hookDe(t, d)); !strings.Contains(string(b), "/otro/amnesia") {
		t.Fatalf("no se actualizó: %s", b)
	}
	// Pasar a invisible quita el gancho de amnesia: el repo vuelva a no llevar nada.
	if r, err = g.AplicarModo(ctx, d, bin, domain.CommitsInvisible); err != nil || r.Accion != GanchoQuitado {
		t.Fatalf("quitar: %+v %v", r, err)
	}
	if _, err := os.Stat(hookDe(t, d)); !os.IsNotExist(err) {
		t.Fatalf("el gancho debía irse: %v", err)
	}
}

func TestGanchoNoPisaLoAjeno(t *testing.T) {
	ctx := context.Background()
	d := repo(t)
	ajeno := "#!/bin/sh\necho mio\n"
	if err := os.MkdirAll(filepath.Dir(hookDe(t, d)), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hookDe(t, d), []byte(ajeno), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := (Ganchos{}).AplicarModo(ctx, d, "/bin/amnesia", domain.CommitsVisible); !errors.Is(err, ErrGanchoAjeno) {
		t.Fatalf("un post-commit ajeno no se pisa: %v", err)
	}
	// En invisible tampoco se quita lo ajeno.
	if r, err := (Ganchos{}).AplicarModo(ctx, d, "/bin/amnesia", domain.CommitsInvisible); err != nil || r.Accion != GanchoNada {
		t.Fatalf("invisible con gancho ajeno: %+v %v", r, err)
	}
	if b, _ := os.ReadFile(hookDe(t, d)); string(b) != ajeno {
		t.Fatalf("el gancho ajeno cambió: %s", b)
	}
}

func TestGanchoRespetaHooksPathYWorktrees(t *testing.T) {
	ctx := context.Background()
	d := repo(t)
	git(t, d, "config", "core.hooksPath", ".husky")
	if _, err := (Ganchos{}).AplicarModo(ctx, d, "/bin/amnesia", domain.CommitsVisible); !errors.Is(err, ErrGanchosCompartidos) {
		t.Fatalf("core.hooksPath: %v", err)
	}
	if r, err := (Ganchos{}).AplicarModo(ctx, d, "/bin/amnesia", domain.CommitsInvisible); err != nil || r.Accion != GanchoNada {
		t.Fatalf("invisible con hooksPath: %+v %v", r, err)
	}
	git(t, d, "config", "--unset", "core.hooksPath")

	// Desde un worktree el gancho va al directorio git común.
	commit(t, d, "a", "base")
	wt := filepath.Join(t.TempDir(), "wt")
	git(t, d, "worktree", "add", "-q", "-b", "rama", wt)
	r, err := Ganchos{}.AplicarModo(ctx, wt, "/bin/amnesia", domain.CommitsVisible)
	if err != nil || r.Ruta != hookDe(t, d) {
		t.Fatalf("worktree: %+v %v (esperaba %s)", r, err, hookDe(t, d))
	}
	if _, err := (Ganchos{}).AplicarModo(ctx, t.TempDir(), "/bin/amnesia", domain.CommitsVisible); err == nil {
		t.Fatal("una carpeta sin git debe fallar")
	}
	if _, err := (Ganchos{}).AplicarModo(ctx, d, "relativo/amnesia", domain.CommitsVisible); err == nil {
		t.Fatal("el binario debe ser ruta absoluta")
	}
}

// El gancho instalado corre de verdad al hacer commit, le pasa a amnesia el
// worktree y no estorba si amnesia falla.
func TestGanchoCorreAlHacerCommit(t *testing.T) {
	ctx := context.Background()
	d := repo(t)
	salida := filepath.Join(t.TempDir(), "args.txt")
	falso := filepath.Join(t.TempDir(), "amnesia-falso")
	if err := os.WriteFile(falso, []byte("#!/bin/sh\necho \"$@\" > "+salida+"\nexit 3\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := (Ganchos{}).AplicarModo(ctx, d, falso, domain.CommitsVisible); err != nil {
		t.Fatal(err)
	}
	commit(t, d, "a", "uno\n\nrefs PER-1") // amnesia-falso sale con 3: el commit sigue valiendo
	b, err := os.ReadFile(salida)
	if err != nil {
		t.Fatalf("el gancho no corrió: %v", err)
	}
	real, _ := filepath.EvalSymlinks(d)
	if got := strings.TrimSpace(string(b)); got != "hook post-commit --worktree "+real {
		t.Fatalf("argumentos del gancho: %q (quería el worktree %q)", got, real)
	}
}

// Con Home el gancho lleva `--home`, citado, para que el aviso llegue al daemon
// de ese home; sin Home no lleva nada (el estándar lo resuelve el comando).
func TestGanchoLlevaElHomeSiNoEsElEstandar(t *testing.T) {
	ctx := context.Background()
	d := repo(t)
	salida := filepath.Join(t.TempDir(), "args.txt")
	falso := filepath.Join(t.TempDir(), "amnesia-falso")
	if err := os.WriteFile(falso, []byte("#!/bin/sh\necho \"$@\" > "+salida+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(t.TempDir(), "mi home") // con espacio: se cita
	if _, err := (Ganchos{Home: home}).AplicarModo(ctx, d, falso, domain.CommitsVisible); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(hookDe(t, d)); !strings.Contains(string(b), "hook post-commit --home '"+home+"' --worktree") {
		t.Fatalf("el gancho no lleva --home: %s", b)
	}
	commit(t, d, "a", "uno")
	b, err := os.ReadFile(salida)
	if err != nil {
		t.Fatalf("el gancho no corrió: %v", err)
	}
	real, _ := filepath.EvalSymlinks(d)
	if got := strings.TrimSpace(string(b)); got != "hook post-commit --home "+home+" --worktree "+real {
		t.Fatalf("argumentos del gancho: %q", got)
	}
	// Sin Home, el gancho vuelve a no llevarlo.
	if _, err := (Ganchos{}).AplicarModo(ctx, d, falso, domain.CommitsVisible); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(hookDe(t, d)); strings.Contains(string(b), "--home") {
		t.Fatalf("sin Home no debe llevar --home: %s", b)
	}
}
