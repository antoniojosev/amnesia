package diffstat

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func run(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@t", "-c", "commit.gpgsign=false"}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func escribir(t *testing.T, dir, nombre, texto string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, nombre), []byte(texto), 0o644); err != nil {
		t.Fatal(err)
	}
}

func repo(t *testing.T) string {
	t.Helper()
	d := t.TempDir()
	run(t, d, "init", "-q", "-b", "main")
	escribir(t, d, "a.txt", "1\n2\n3\n")
	run(t, d, "add", ".")
	run(t, d, "commit", "-q", "-m", "base")
	run(t, d, "checkout", "-q", "-b", "feat")
	return d
}

func TestCalcularGit(t *testing.T) {
	d := repo(t)
	ctx := context.Background()
	if st, err := CalcularGit(ctx, d, "main"); err != nil || st != (Stat{}) {
		t.Fatalf("limpio: %+v %v", st, err)
	}
	// commit propio: +2 en a.txt (nuevo archivo b.txt de 2 líneas)
	escribir(t, d, "b.txt", "x\ny\n")
	run(t, d, "add", ".")
	run(t, d, "commit", "-q", "-m", "b")
	// sin commitear: a.txt pierde 1 línea y gana 1; más un archivo sin seguimiento
	escribir(t, d, "a.txt", "1\n2\nTRES\n")
	escribir(t, d, "nuevo.txt", "n\n")
	st, err := CalcularGit(ctx, d, "main")
	if err != nil {
		t.Fatal(err)
	}
	if want := (Stat{Anadidas: 3, Quitadas: 1, Archivos: 3}); st != want {
		t.Fatalf("%+v, quiero %+v", st, want)
	}
	// una base inexistente cae a "solo contra HEAD": únicamente lo sin commitear.
	st, err = CalcularGit(ctx, d, "no-existe")
	if err != nil {
		t.Fatal(err)
	}
	if want := (Stat{Anadidas: 1, Quitadas: 1, Archivos: 2}); st != want {
		t.Fatalf("sin base: %+v, quiero %+v", st, want)
	}
	if _, err := CalcularGit(ctx, t.TempDir(), "main"); err == nil {
		t.Fatal("un directorio que no es repo debe dar error")
	}
}

func TestBaseOrigin(t *testing.T) {
	d := repo(t)
	// "origin/dev" existe solo como ref remota.
	run(t, d, "update-ref", "refs/remotes/origin/dev", "main")
	escribir(t, d, "c.txt", "1\n")
	run(t, d, "add", ".")
	run(t, d, "commit", "-q", "-m", "c")
	st, err := CalcularGit(context.Background(), d, "dev")
	if err != nil || st != (Stat{Anadidas: 1, Archivos: 1}) {
		t.Fatalf("%+v %v", st, err)
	}
}

func TestCacheNoBloqueaYRefresca(t *testing.T) {
	var calculos atomic.Int32
	soltar := make(chan struct{})
	var firma atomic.Value
	firma.Store("f1")
	c := &Cache{
		Cada: 20 * time.Millisecond,
		Calcular: func(ctx context.Context, wt, base string) (Stat, error) {
			calculos.Add(1)
			<-soltar
			return Stat{Anadidas: int(calculos.Load())}, nil
		},
		FirmaDe: func(context.Context, string) (string, error) { return firma.Load().(string), nil },
	}
	ini := time.Now()
	if _, ok := c.Consultar("/wt", "main"); ok {
		t.Fatal("la primera consulta no tiene valor")
	}
	if time.Since(ini) > 500*time.Millisecond {
		t.Fatal("Consultar bloqueó")
	}
	close(soltar)
	esperar(t, func() bool { st, ok := c.Consultar("/wt", "main"); return ok && st.Anadidas == 1 })

	// Misma firma: no se recalcula aunque pase el tiempo.
	time.Sleep(60 * time.Millisecond)
	c.Consultar("/wt", "main")
	time.Sleep(60 * time.Millisecond)
	if n := calculos.Load(); n != 1 {
		t.Fatalf("recalculó con la firma igual: %d", n)
	}
	// Firma distinta: recalcula.
	firma.Store("f2")
	esperar(t, func() bool { st, _ := c.Consultar("/wt", "main"); return st.Anadidas == 2 })
}

func TestCacheErrorYWorktreeVacio(t *testing.T) {
	c := &Cache{
		Cada:     time.Millisecond,
		Calcular: func(context.Context, string, string) (Stat, error) { return Stat{}, context.DeadlineExceeded },
		FirmaDe:  func(context.Context, string) (string, error) { return "x", nil },
	}
	if _, ok := c.Consultar("", "main"); ok {
		t.Fatal("worktree vacío")
	}
	c.Consultar("/wt", "main")
	time.Sleep(50 * time.Millisecond)
	if _, ok := c.Consultar("/wt", "main"); ok {
		t.Fatal("un error de git no debe dar valor")
	}
}

func esperar(t *testing.T, f func() bool) {
	t.Helper()
	fin := time.Now().Add(3 * time.Second)
	for !f() {
		if time.Now().After(fin) {
			t.Fatal("timeout")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
