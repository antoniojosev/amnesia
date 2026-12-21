package archivos

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
}

func escribir(t *testing.T, ruta, c string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(ruta), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ruta, []byte(c), 0o644); err != nil {
		t.Fatal(err)
	}
}

// repoTemporal: repo con a.txt, src/main.go y .env commiteados.
func repoTemporal(t *testing.T) Raiz {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range [][]string{{"init", "-b", "main"}, {"config", "user.email", "a@b.c"}, {"config", "user.name", "T"}, {"config", "commit.gpgsign", "false"}} {
		git(t, dir, a...)
	}
	escribir(t, filepath.Join(dir, "a.txt"), "uno\ndos\ntres\ncuatro\n")
	escribir(t, filepath.Join(dir, "src", "main.go"), "package main\n")
	escribir(t, filepath.Join(dir, ".env"), "X=1\n")
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-m", "init")
	return Raiz{Dir: dir, Tipo: TipoWorktree}
}

func TestRutasPeligrosasRechazadas(t *testing.T) {
	r := repoTemporal(t)
	for _, p := range []string{"../x", "a/../../x", "/etc/passwd", ".git/config", "src/../.git/HEAD", "a\x00b", `\etc`} {
		if _, err := r.Leer(p); !errors.Is(err, ErrRutaInvalida) {
			t.Errorf("Leer(%q) = %v, quiero ErrRutaInvalida", p, err)
		}
		if err := r.Escribir(p, "x", true); !errors.Is(err, ErrRutaInvalida) {
			t.Errorf("Escribir(%q) = %v", p, err)
		}
		if err := r.Crear(p, false); !errors.Is(err, ErrRutaInvalida) {
			t.Errorf("Crear(%q) = %v", p, err)
		}
	}
	if _, err := r.Listar(".git"); !errors.Is(err, ErrRutaInvalida) {
		t.Errorf("Listar(.git) = %v", err)
	}
}

func TestSymlinkFueraDeLaRaiz(t *testing.T) {
	r := repoTemporal(t)
	fuera := t.TempDir()
	escribir(t, filepath.Join(fuera, "secreto.txt"), "no")
	if err := os.Symlink(fuera, filepath.Join(r.Dir, "enlace")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(fuera, "secreto.txt"), filepath.Join(r.Dir, "s.txt")); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"enlace/secreto.txt", "s.txt"} {
		if _, err := r.Leer(p); !errors.Is(err, ErrRutaInvalida) {
			t.Errorf("Leer(%q) = %v", p, err)
		}
		if err := r.Escribir(p, "x", false); !errors.Is(err, ErrRutaInvalida) {
			t.Errorf("Escribir(%q) = %v", p, err)
		}
	}
	if err := r.Crear("enlace/nuevo.txt", false); !errors.Is(err, ErrRutaInvalida) {
		t.Errorf("Crear por symlink = %v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(fuera, "secreto.txt")); string(b) != "no" {
		t.Fatal("se escribió fuera de la raíz")
	}
	if _, err := r.Listar("enlace"); !errors.Is(err, ErrRutaInvalida) {
		t.Errorf("Listar(enlace) = %v", err)
	}
}

func TestListarOrdenOcultosYMarcas(t *testing.T) {
	r := repoTemporal(t)
	escribir(t, filepath.Join(r.Dir, "a.txt"), "uno\nDOS\ntres\ncuatro\n") // M
	escribir(t, filepath.Join(r.Dir, "src", "nuevo.go"), "package main\n") // U (carpeta con seguimiento)
	escribir(t, filepath.Join(r.Dir, "carpeta", "x.txt"), "x")             // carpeta entera sin seguimiento
	escribir(t, filepath.Join(r.Dir, "Zeta.txt"), "z")                     // U
	escribir(t, filepath.Join(r.Dir, "add.txt"), "a")                      // A
	git(t, r.Dir, "add", "add.txt")

	l, err := r.Listar("")
	if err != nil {
		t.Fatal(err)
	}
	if l.Rama != "main" || l.Tipo != TipoWorktree || l.SoloLectura || l.Carpeta != r.Dir {
		t.Fatalf("meta: %+v", l)
	}
	var nombres []string
	marca := map[string]string{}
	for _, e := range l.Entradas {
		nombres = append(nombres, e.Nombre)
		marca[e.Nombre] = e.Marca
	}
	if got := strings.Join(nombres, ","); got != "carpeta,src,.env,a.txt,add.txt,Zeta.txt" {
		t.Fatalf("orden: %s", got)
	}
	for k, v := range map[string]string{"a.txt": "M", "add.txt": "A", "Zeta.txt": "U", "carpeta": "U", "src": "M", ".env": ""} {
		if marca[k] != v {
			t.Errorf("marca %s = %q, quiero %q", k, marca[k], v)
		}
	}
	sub, err := r.Listar("src")
	if err != nil {
		t.Fatal(err)
	}
	if len(sub.Entradas) != 2 || sub.Entradas[1].Ruta != "src/nuevo.go" || sub.Entradas[1].Marca != "U" || sub.Entradas[0].Marca != "" {
		t.Fatalf("src: %+v", sub.Entradas)
	}
	ca, _ := r.Listar("carpeta")
	if ca.Entradas[0].Marca != "U" {
		t.Fatalf("hijo de carpeta sin seguimiento: %+v", ca.Entradas)
	}
}

func TestLeerLineasCambiadasYBinario(t *testing.T) {
	r := repoTemporal(t)
	escribir(t, filepath.Join(r.Dir, "a.txt"), "uno\nDOS\ntres\ncuatro\ncinco\nseis\n")
	c, err := r.Leer("a.txt")
	if err != nil {
		t.Fatal(err)
	}
	if got := c.LineasCambiadas; len(got) != 3 || got[0] != 2 || got[1] != 5 || got[2] != 6 || c.Nuevo {
		t.Fatalf("lineas: %+v", c)
	}
	if c.Lenguaje != "texto" || c.Binario || !strings.HasPrefix(c.Contenido, "uno") {
		t.Fatalf("contenido: %+v", c)
	}
	escribir(t, filepath.Join(r.Dir, "n.go"), "package n\n")
	if c, _ := r.Leer("n.go"); !c.Nuevo || c.Lenguaje != "go" || len(c.LineasCambiadas) != 0 {
		t.Fatalf("sin seguimiento: %+v", c)
	}
	escribir(t, filepath.Join(r.Dir, "b.bin"), "ab\x00cd")
	if c, _ := r.Leer("b.bin"); !c.Binario || c.Contenido != "" {
		t.Fatalf("binario: %+v", c)
	}
	escribir(t, filepath.Join(r.Dir, "grande.txt"), strings.Repeat("x", MaxTam+1))
	if _, err := r.Leer("grande.txt"); !errors.Is(err, ErrGrande) {
		t.Fatalf("grande: %v", err)
	}
	if _, err := r.Leer("src"); !errors.Is(err, ErrEsDir) {
		t.Fatalf("dir: %v", err)
	}
	if _, err := r.Leer("nada.txt"); !errors.Is(err, ErrNoExiste) {
		t.Fatalf("no existe: %v", err)
	}
}

func TestEscribirAtomicoYModo(t *testing.T) {
	r := repoTemporal(t)
	sh := filepath.Join(r.Dir, "run.sh")
	escribir(t, sh, "#!/bin/sh\n")
	if err := os.Chmod(sh, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := r.Escribir("run.sh", "#!/bin/sh\necho\n", false); err != nil {
		t.Fatal(err)
	}
	st, _ := os.Stat(sh)
	if st.Mode().Perm() != 0o755 {
		t.Fatalf("modo: %v", st.Mode())
	}
	if b, _ := os.ReadFile(sh); string(b) != "#!/bin/sh\necho\n" {
		t.Fatalf("contenido: %q", b)
	}
	if ents, _ := os.ReadDir(r.Dir); func() bool {
		for _, e := range ents {
			if strings.HasPrefix(e.Name(), ".amnesia-") {
				return true
			}
		}
		return false
	}() {
		t.Fatal("quedó un temporal")
	}
	if err := r.Escribir("nueva/dir/x.txt", "x", false); !errors.Is(err, ErrNoExiste) {
		t.Fatalf("sin crear: %v", err)
	}
	if err := r.Escribir("nueva/dir/x.txt", "x", true); err != nil {
		t.Fatal(err)
	}
	if err := r.Escribir("src", "x", false); !errors.Is(err, ErrEsDir) {
		t.Fatalf("sobre dir: %v", err)
	}
}

func TestSoloLectura(t *testing.T) {
	r := repoTemporal(t)
	r.SoloLectura = true
	if err := r.Escribir("a.txt", "x", false); !errors.Is(err, ErrSoloLectura) {
		t.Fatalf("escribir: %v", err)
	}
	if err := r.Crear("z.txt", false); !errors.Is(err, ErrSoloLectura) {
		t.Fatalf("crear: %v", err)
	}
	if _, err := r.Leer("a.txt"); err != nil {
		t.Fatal(err)
	}
}

func TestCrear(t *testing.T) {
	r := repoTemporal(t)
	if err := r.Crear("src/util.go", false); err != nil {
		t.Fatal(err)
	}
	if err := r.Crear("src/util.go", false); !errors.Is(err, ErrExiste) {
		t.Fatalf("repetido: %v", err)
	}
	if err := r.Crear("a/b/c", true); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(filepath.Join(r.Dir, "a/b/c")); err != nil || !st.IsDir() {
		t.Fatal("carpeta no creada")
	}
	if err := r.Crear("a/b/c", true); !errors.Is(err, ErrExiste) {
		t.Fatalf("carpeta repetida: %v", err)
	}
}

func TestBuscar(t *testing.T) {
	r := repoTemporal(t)
	escribir(t, filepath.Join(r.Dir, "src", "sin seguimiento: raro.txt"), "hay una Aguja aquí\n")
	escribir(t, filepath.Join(r.Dir, "src", "main.go"), "package main\n// Aguja (x)\n"+strings.Repeat("y", 400)+" Aguja\n")
	res, err := r.Buscar("Aguja", 200)
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 3 {
		t.Fatalf("resultados: %+v", res)
	}
	for _, x := range res {
		if x.Linea == 0 || len(x.Texto) > 400 || len([]rune(x.Texto)) > MaxTextoBusqueda {
			t.Errorf("resultado: %+v", x)
		}
	}
	if res, _ := r.Buscar("(x)", 200); len(res) != 1 || res[0].Linea != 2 || res[0].Ruta != "src/main.go" {
		t.Fatalf("literal: %+v", res)
	}
	if res, _ := r.Buscar("Aguja", 1); len(res) != 1 {
		t.Fatalf("max: %+v", res)
	}
	if res, err := r.Buscar("no-existe-jamas", 10); err != nil || len(res) != 0 {
		t.Fatalf("vacío: %+v %v", res, err)
	}
	if _, err := r.Buscar("  ", 10); !errors.Is(err, ErrConsulta) {
		t.Fatalf("consulta vacía: %v", err)
	}
}

func TestParsearHunks(t *testing.T) {
	d := "@@ -1,0 +2,2 @@\n+a\n+b\n@@ -5 +9 @@\n-x\n+y\n@@ -7,2 +10,0 @@\n-p\n-q\n"
	if g := parsearHunks(d); len(g) != 3 || g[0] != 2 || g[1] != 3 || g[2] != 9 {
		t.Fatalf("%v", g)
	}
}
