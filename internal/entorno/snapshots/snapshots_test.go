package snapshots

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	_ "modernc.org/sqlite"

	"github.com/antoniojosev/amnesia/internal/adapters/docker"
	"github.com/antoniojosev/amnesia/internal/adapters/docker/falso"
	"github.com/antoniojosev/amnesia/internal/archivos"
	"github.com/antoniojosev/amnesia/internal/domain"
)

// entornoDePrueba arma un worktree real y un almacén de copias fuera de él.
func entornoDePrueba(t *testing.T) (Entorno, string) {
	t.Helper()
	wt := t.TempDir()
	return Entorno{
		Dir:  filepath.Join(t.TempDir(), "snapshots"),
		Raiz: archivos.Raiz{Dir: wt, Tipo: archivos.TipoWorktree},
	}, wt
}

func escribir(t *testing.T, ruta, contenido string, modo os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(ruta), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ruta, []byte(contenido), modo); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(ruta, modo); err != nil {
		t.Fatal(err)
	}
}

func leer(t *testing.T, ruta string) string {
	t.Helper()
	b, err := os.ReadFile(ruta)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// arbol describe una carpeta: ruta → "tipo modo contenido o destino".
func arbol(t *testing.T, raiz string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(raiz, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(raiz, p)
		if rel == "." {
			return nil
		}
		fi, err := os.Lstat(p)
		if err != nil {
			return err
		}
		switch {
		case fi.Mode()&os.ModeSymlink != 0:
			dest, _ := os.Readlink(p)
			out[rel] = "enlace -> " + dest
		case fi.IsDir():
			out[rel] = "carpeta " + fi.Mode().Perm().String()
		default:
			b, _ := os.ReadFile(p)
			out[rel] = "archivo " + fi.Mode().Perm().String() + " " + string(b)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func igual(t *testing.T, got, want map[string]string, ctx string) {
	t.Helper()
	for k, w := range want {
		if g, ok := got[k]; !ok || g != w {
			t.Errorf("%s: %s = %q, quería %q", ctx, k, g, w)
		}
	}
	for k, g := range got {
		if _, ok := want[k]; !ok {
			t.Errorf("%s: sobra %s (%q)", ctx, k, g)
		}
	}
}

func sinResiduos(t *testing.T, dirs ...string) {
	t.Helper()
	for _, d := range dirs {
		filepath.WalkDir(d, func(p string, de fs.DirEntry, err error) error {
			if err == nil && (strings.HasPrefix(de.Name(), prefijoPaso) || strings.HasSuffix(de.Name(), ".tmp")) {
				t.Errorf("quedó un residuo: %s", p)
			}
			return nil
		})
	}
}

// Guardar, romper, volver, repetir con una carpeta real: la copia no se consume.
func TestCarpetaGuardarRomperVolverRepetir(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("modos y symlinks de Unix")
	}
	ctx := context.Background()
	e, wt := entornoDePrueba(t)
	datos := filepath.Join(wt, "data")
	escribir(t, filepath.Join(datos, "a.txt"), "uno", 0o644)
	escribir(t, filepath.Join(datos, "sub", "b.txt"), "dos", 0o600)
	escribir(t, filepath.Join(datos, "sub", "profundo", "run.sh"), "#!/bin/sh\n", 0o755)
	escribir(t, filepath.Join(datos, ".oculto"), "x", 0o644)
	if err := os.Symlink("a.txt", filepath.Join(datos, "enlace")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(datos, "vacia"), 0o750); err != nil {
		t.Fatal(err)
	}
	fuera := filepath.Join(wt, "codigo.go")
	escribir(t, fuera, "package x", 0o644)
	original := arbol(t, datos)

	g := &Gestor{}
	s, err := g.Guardar(ctx, e, Pedido{Tipo: "carpeta", Ruta: "data", Nombre: "  antes de migrar \n"})
	if err != nil {
		t.Fatal(err)
	}
	if s.Tipo != domain.SnapshotCarpeta || s.Fuente != "data" || s.Nombre != "antes de migrar" || s.Bytes <= 0 || s.EnMarcha {
		t.Fatalf("metadatos: %+v", s)
	}

	for ronda := 1; ronda <= 3; ronda++ {
		// Romper: cambiar, borrar y añadir de formas distintas cada vuelta.
		escribir(t, filepath.Join(datos, "a.txt"), "ROTO "+string(rune('0'+ronda)), 0o600)
		os.RemoveAll(filepath.Join(datos, "sub"))
		os.Remove(filepath.Join(datos, "enlace"))
		escribir(t, filepath.Join(datos, "nuevo", "basura.bin"), "zzz", 0o644)
		escribir(t, filepath.Join(datos, ".amnesia-restaurar-ajeno", "x"), "no es mio", 0o644)
		os.RemoveAll(filepath.Join(datos, ".amnesia-restaurar-ajeno"))

		res, err := g.Restaurar(ctx, e, s.ID)
		if err != nil {
			t.Fatalf("ronda %d: %v", ronda, err)
		}
		if res.Snapshot.ID != s.ID || len(res.Avisos) != 0 {
			t.Errorf("ronda %d: %+v", ronda, res)
		}
		igual(t, arbol(t, datos), original, "tras volver")
	}
	if got := leer(t, fuera); got != "package x" {
		t.Errorf("lo de fuera de la carpeta se tocó: %q", got)
	}
	ss, err := g.Listar(e)
	if err != nil || len(ss) != 1 || ss[0].ID != s.ID {
		t.Fatalf("la copia debe seguir: %v %v", ss, err)
	}
	sinResiduos(t, wt, e.Dir)
}

// Con el entorno en marcha, la copia lo anota y volver avisa.
func TestEnMarchaSeAnotaYAvisa(t *testing.T) {
	ctx := context.Background()
	e, wt := entornoDePrueba(t)
	e.EnMarcha = true
	escribir(t, filepath.Join(wt, "data", "a"), "1", 0o644)
	g := &Gestor{}
	s, err := g.Guardar(ctx, e, Pedido{Ruta: "data"})
	if err != nil || !s.EnMarcha {
		t.Fatalf("%+v %v", s, err)
	}
	res, err := g.Restaurar(ctx, e, s.ID)
	if err != nil || len(res.Avisos) != 1 || !strings.Contains(res.Avisos[0], "en marcha") {
		t.Fatalf("%+v %v", res, err)
	}
}

// Una base SQLite real: guardar el archivo, romper la base, volver y consultar.
func TestSQLiteRealGuardarRomperVolverRepetir(t *testing.T) {
	ctx := context.Background()
	e, wt := entornoDePrueba(t)
	ruta := filepath.Join(wt, "database", "app.sqlite")
	if err := os.MkdirAll(filepath.Dir(ruta), 0o755); err != nil {
		t.Fatal(err)
	}
	escribir(t, filepath.Join(wt, "database", "migraciones.sql"), "create table t", 0o644)

	contar := func() int {
		db, err := sql.Open("sqlite", ruta)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		var n int
		if err := db.QueryRow(`SELECT count(*) FROM t`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	ejecutar := func(q string) {
		db, err := sql.Open("sqlite", ruta)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	ejecutar(`CREATE TABLE t (id INTEGER PRIMARY KEY, v TEXT); INSERT INTO t (v) VALUES ('a'),('b'),('c')`)

	g := &Gestor{}
	s, err := g.Guardar(ctx, e, Pedido{Tipo: "carpeta", Ruta: "database/app.sqlite"})
	if err != nil {
		t.Fatal(err)
	}
	if s.Tipo != domain.SnapshotArchivo || s.Fuente != "database/app.sqlite" {
		t.Fatalf("un archivo se detecta como archivo: %+v", s)
	}
	for i := 0; i < 2; i++ {
		ejecutar(`DELETE FROM t`)
		ejecutar(`INSERT INTO t (v) VALUES ('roto')`)
		if _, err := g.Restaurar(ctx, e, s.ID); err != nil {
			t.Fatal(err)
		}
		if n := contar(); n != 3 {
			t.Fatalf("vuelta %d: la base tiene %d filas, quería 3", i, n)
		}
	}
	// Lo demás de la carpeta no se tocó: solo se restauró el archivo.
	if got := leer(t, filepath.Join(wt, "database", "migraciones.sql")); got != "create table t" {
		t.Errorf("el hermano se tocó: %q", got)
	}
	sinResiduos(t, wt)
}

// Los modos y la carpeta borrada: volver la recrea.
func TestVolverRecreaLaCarpetaBorrada(t *testing.T) {
	ctx := context.Background()
	e, wt := entornoDePrueba(t)
	escribir(t, filepath.Join(wt, "datos", "x", "y.txt"), "hola", 0o640)
	g := &Gestor{}
	s, err := g.Guardar(ctx, e, Pedido{Ruta: "datos"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(wt, "datos")); err != nil {
		t.Fatal(err)
	}
	if _, err := g.Restaurar(ctx, e, s.ID); err != nil {
		t.Fatal(err)
	}
	if got := leer(t, filepath.Join(wt, "datos", "x", "y.txt")); got != "hola" {
		t.Errorf("contenido: %q", got)
	}
	sinResiduos(t, wt)
}

// Si la ruta cambió de clase (de carpeta a archivo), volver se niega y no toca nada.
func TestConflictoDeClase(t *testing.T) {
	ctx := context.Background()
	e, wt := entornoDePrueba(t)
	escribir(t, filepath.Join(wt, "d", "a"), "1", 0o644)
	g := &Gestor{}
	s, err := g.Guardar(ctx, e, Pedido{Ruta: "d"})
	if err != nil {
		t.Fatal(err)
	}
	os.RemoveAll(filepath.Join(wt, "d"))
	escribir(t, filepath.Join(wt, "d"), "ahora soy un archivo", 0o644)
	if _, err := g.Restaurar(ctx, e, s.ID); !errors.Is(err, ErrConflicto) {
		t.Fatalf("quería ErrConflicto: %v", err)
	}
	if leer(t, filepath.Join(wt, "d")) != "ahora soy un archivo" {
		t.Error("el archivo se tocó")
	}
}

// El checkout principal (solo lectura) no se restaura.
func TestSoloLecturaNoSeRestaura(t *testing.T) {
	ctx := context.Background()
	e, wt := entornoDePrueba(t)
	escribir(t, filepath.Join(wt, "d", "a"), "1", 0o644)
	g := &Gestor{}
	s, err := g.Guardar(ctx, e, Pedido{Ruta: "d"})
	if err != nil {
		t.Fatal(err)
	}
	escribir(t, filepath.Join(wt, "d", "a"), "2", 0o644)
	e.Raiz.SoloLectura = true
	if _, err := g.Restaurar(ctx, e, s.ID); !errors.Is(err, ErrSoloLectura) {
		t.Fatalf("quería ErrSoloLectura: %v", err)
	}
	if leer(t, filepath.Join(wt, "d", "a")) != "2" {
		t.Error("se tocó el checkout")
	}
}

func TestRutasInvalidasSeRechazan(t *testing.T) {
	ctx := context.Background()
	e, wt := entornoDePrueba(t)
	escribir(t, filepath.Join(wt, "d", "a"), "1", 0o644)
	if err := os.MkdirAll(filepath.Join(wt, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	fuera := t.TempDir()
	escribir(t, filepath.Join(fuera, "secreto"), "s", 0o644)
	if err := os.Symlink(fuera, filepath.Join(wt, "escape")); err != nil {
		t.Fatal(err)
	}
	g := &Gestor{}
	for _, ruta := range []string{"", ".", "..", "../x", "/etc", ".git", "d/../../x", "escape", "escape/secreto", "no-existe"} {
		if _, err := g.Guardar(ctx, e, Pedido{Tipo: "carpeta", Ruta: ruta}); err == nil {
			t.Errorf("ruta %q: debía rechazarse", ruta)
		}
	}
	// Un archivo especial tampoco.
	if runtime.GOOS != "windows" {
		fifo := filepath.Join(wt, "tuberia")
		if err := exec.Command("mkfifo", fifo).Run(); err == nil {
			if _, err := g.Guardar(ctx, e, Pedido{Ruta: "tuberia"}); !errors.Is(err, ErrFuente) {
				t.Errorf("una tubería no es una fuente: %v", err)
			}
		}
	}
	// Tipo desconocido y combinaciones incoherentes.
	for _, p := range []Pedido{{Tipo: "base", Ruta: "d"}, {Tipo: "carpeta", Ruta: "d", Volumen: "v"}, {Tipo: "volumen", Ruta: "d", Volumen: "v"}} {
		if _, err := g.Guardar(ctx, e, p); !errors.Is(err, ErrFuente) {
			t.Errorf("%+v: quería ErrFuente: %v", p, err)
		}
	}
	if ss, _ := g.Listar(e); len(ss) != 0 {
		t.Errorf("un pedido inválido no deja copias: %v", ss)
	}
	if _, err := os.Stat(e.Dir); err == nil {
		sinResiduos(t, e.Dir)
	}
	// Sin worktree no hay carpeta que copiar.
	sin := e
	sin.Raiz = archivos.Raiz{}
	if _, err := g.Guardar(ctx, sin, Pedido{Ruta: "d"}); !errors.Is(err, ErrFuente) {
		t.Errorf("sin worktree: %v", err)
	}
}

func TestTopeDeCopiasYDeBytes(t *testing.T) {
	ctx := context.Background()
	e, wt := entornoDePrueba(t)
	escribir(t, filepath.Join(wt, "d", "a"), "1", 0o644)
	g := &Gestor{Config: Config{MaxPorEntorno: 2}}
	var ids []string
	for i := 0; i < 2; i++ {
		s, err := g.Guardar(ctx, e, Pedido{Ruta: "d"})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, s.ID)
	}
	if _, err := g.Guardar(ctx, e, Pedido{Ruta: "d"}); !errors.Is(err, ErrTope) {
		t.Fatalf("la tercera debía chocar con el tope: %v", err)
	}
	if ss, _ := g.Listar(e); len(ss) != 2 {
		t.Fatalf("el tope no borra nada por su cuenta: %v", ss)
	}
	u, _ := g.Uso(e)
	if u.Copias != 2 || u.MaxCopias != 2 || u.CopiasLibres != 0 || u.MaxBytes != DefectoMaxBytes {
		t.Errorf("uso: %+v", u)
	}
	// Borrar libera sitio.
	if err := g.Borrar(e, ids[0]); err != nil {
		t.Fatal(err)
	}
	if _, err := g.Guardar(ctx, e, Pedido{Ruta: "d"}); err != nil {
		t.Fatalf("tras borrar cabe otra: %v", err)
	}
	if err := g.Borrar(e, ids[0]); !errors.Is(err, ErrNoExiste) {
		t.Errorf("borrar dos veces: %v", err)
	}
	sinResiduos(t, e.Dir)

	// Tope de bytes: datos que no comprimen no caben en 4 KB.
	e2, wt2 := entornoDePrueba(t)
	ruido := make([]byte, 64<<10)
	rand.Read(ruido)
	escribir(t, filepath.Join(wt2, "grande", "r.bin"), string(ruido), 0o644)
	escribir(t, filepath.Join(wt2, "chica", "a"), "a", 0o644)
	g2 := &Gestor{Config: Config{MaxBytes: 4 << 10}}
	if _, err := g2.Guardar(ctx, e2, Pedido{Ruta: "grande"}); !errors.Is(err, ErrTope) {
		t.Fatalf("no cabe: %v", err)
	}
	sinResiduos(t, e2.Dir)
	if ss, _ := g2.Listar(e2); len(ss) != 0 {
		t.Errorf("lo que no cabe no deja copia: %v", ss)
	}
	if _, err := g2.Guardar(ctx, e2, Pedido{Ruta: "chica"}); err != nil {
		t.Fatalf("lo chico cabe: %v", err)
	}
}

func TestTopeConcurrente(t *testing.T) {
	ctx := context.Background()
	e, wt := entornoDePrueba(t)
	escribir(t, filepath.Join(wt, "d", "a"), "1", 0o644)
	g := &Gestor{Config: Config{MaxPorEntorno: 3}}
	var wg sync.WaitGroup
	var mu sync.Mutex
	hechas := 0
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := g.Guardar(ctx, e, Pedido{Ruta: "d"}); err == nil {
				mu.Lock()
				hechas++
				mu.Unlock()
			} else if !errors.Is(err, ErrTope) {
				t.Errorf("error inesperado: %v", err)
			}
		}()
	}
	wg.Wait()
	if ss, _ := g.Listar(e); hechas != 3 || len(ss) != 3 {
		t.Fatalf("hechas=%d listadas=%d, quería 3", hechas, len(ss))
	}
}

// El almacén persiste, con permisos privados, y otro gestor lo ve.
func TestPersistenciaYPermisos(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("permisos de Unix")
	}
	ctx := context.Background()
	e, wt := entornoDePrueba(t)
	escribir(t, filepath.Join(wt, "d", "a"), "1", 0o644)
	s, err := (&Gestor{}).Guardar(ctx, e, Pedido{Ruta: "d"})
	if err != nil {
		t.Fatal(err)
	}
	otro := &Gestor{}
	got, err := otro.Detalle(e, s.ID)
	if err != nil || got.ID != s.ID || got.Fuente != "d" {
		t.Fatalf("%+v %v", got, err)
	}
	if _, err := otro.Detalle(e, "000000000000"); !errors.Is(err, ErrNoExiste) {
		t.Errorf("copia inexistente: %v", err)
	}
	if _, err := otro.Detalle(e, "../../etc/passwd"); !errors.Is(err, ErrNoExiste) {
		t.Errorf("un id con ruta no existe: %v", err)
	}
	di, _ := os.Stat(e.Dir)
	if di.Mode().Perm() != 0o700 {
		t.Errorf("carpeta: %v", di.Mode().Perm())
	}
	ents, _ := os.ReadDir(e.Dir)
	if len(ents) != 2 {
		t.Errorf("índice y copia: %v", ents)
	}
	for _, en := range ents {
		fi, _ := en.Info()
		if fi.Mode().Perm() != 0o600 {
			t.Errorf("%s: %v", en.Name(), fi.Mode().Perm())
		}
	}
	// Una copia cuyo archivo desapareció no se lista; un índice roto es un error.
	os.Remove(filepath.Join(e.Dir, s.ID+".tar.gz"))
	if ss, err := otro.Listar(e); err != nil || len(ss) != 0 {
		t.Errorf("sin archivo: %v %v", ss, err)
	}
	if _, err := otro.Restaurar(ctx, e, s.ID); !errors.Is(err, ErrNoExiste) {
		t.Errorf("restaurar sin archivo: %v", err)
	}
	escribir(t, filepath.Join(e.Dir, nombreIndice), "{no es json", 0o600)
	if _, err := otro.Listar(e); !errors.Is(err, ErrCorrupto) {
		t.Errorf("índice roto: %v", err)
	}
}

// Una copia dañada no toca lo que hay.
func TestCopiaDanadaNoTocaNada(t *testing.T) {
	ctx := context.Background()
	e, wt := entornoDePrueba(t)
	escribir(t, filepath.Join(wt, "d", "a"), "original", 0o644)
	escribir(t, filepath.Join(wt, "d", "b"), strings.Repeat("relleno ", 4096), 0o644)
	g := &Gestor{}
	s, err := g.Guardar(ctx, e, Pedido{Ruta: "d"})
	if err != nil {
		t.Fatal(err)
	}
	escribir(t, filepath.Join(wt, "d", "a"), "cambiado", 0o644)
	p := filepath.Join(e.Dir, s.ID+".tar.gz")
	b, _ := os.ReadFile(p)
	if err := os.WriteFile(p, b[:len(b)/2], 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := g.Restaurar(ctx, e, s.ID); !errors.Is(err, ErrCorrupto) {
		t.Fatalf("quería ErrCorrupto: %v", err)
	}
	if got := leer(t, filepath.Join(wt, "d", "a")); got != "cambiado" {
		t.Errorf("una copia rota tocó la carpeta: %q", got)
	}
	sinResiduos(t, wt)
}

// Un tar con nombres hostiles no escribe fuera ni a través de un symlink.
func TestExtraerNoSaleDeSuDestino(t *testing.T) {
	ctx := context.Background()
	hacer := func(entradas func(tw *tar.Writer)) *bytes.Reader {
		var b bytes.Buffer
		tw := tar.NewWriter(&b)
		entradas(tw)
		tw.Close()
		return bytes.NewReader(b.Bytes())
	}
	reg := func(tw *tar.Writer, nombre, c string) {
		tw.WriteHeader(&tar.Header{Name: nombre, Mode: 0o644, Size: int64(len(c)), Typeflag: tar.TypeReg})
		io.WriteString(tw, c)
	}
	casos := map[string]*bytes.Reader{
		"punto punto": hacer(func(tw *tar.Writer) { reg(tw, "../evil", "x") }),
		"anidado":     hacer(func(tw *tar.Writer) { reg(tw, "a/../../evil", "x") }),
		"absoluto":    hacer(func(tw *tar.Writer) { reg(tw, "/tmp/evil-amnesia", "x") }),
		// Una entrada de carpeta con el nombre de un symlink que ya está: el chmod y
		// el chtimes del final seguirían el enlace y tocarían lo de fuera.
		"carpeta sobre enlace": hacer(func(tw *tar.Writer) {
			tw.WriteHeader(&tar.Header{Name: "l", Typeflag: tar.TypeSymlink, Linkname: "../fuera", Mode: 0o777})
			tw.WriteHeader(&tar.Header{Name: "l/", Typeflag: tar.TypeDir, Mode: 0o777})
		}),
		"por enlace": hacer(func(tw *tar.Writer) {
			tw.WriteHeader(&tar.Header{Name: "l", Typeflag: tar.TypeSymlink, Linkname: "../fuera", Mode: 0o777})
			reg(tw, "l/evil", "x")
		}),
	}
	for nombre, r := range casos {
		t.Run(nombre, func(t *testing.T) {
			base := t.TempDir()
			dest := filepath.Join(base, "dest")
			if err := os.Mkdir(dest, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(filepath.Join(base, "fuera"), 0o755); err != nil {
				t.Fatal(err)
			}
			_, err := extraerCarpeta(ctx, r, dest)
			if err == nil {
				t.Fatal("debía rechazarse")
			}
			if fi, err := os.Stat(filepath.Join(base, "fuera")); err != nil || fi.Mode().Perm() != 0o755 {
				t.Errorf("lo de fuera se tocó: %v %v", fi, err)
			}
			for _, p := range []string{filepath.Join(base, "evil"), filepath.Join(base, "fuera", "evil"), "/tmp/evil-amnesia"} {
				if _, err := os.Lstat(p); err == nil {
					t.Errorf("se escribió fuera: %s", p)
				}
			}
		})
	}
}

// ---------------------------------------------------------------- volúmenes

const proyecto = "amnesia-ws-nub-1"

func entornoCompose(t *testing.T) (Entorno, *falso.Volumenes, *Gestor) {
	e, _ := entornoDePrueba(t)
	e.Proyecto = proyecto
	dk := falso.NuevoVolumenes()
	dk.PonerProyecto(proyecto, docker.Montajes{Volumenes: []docker.VolumenProyecto{
		{Nombre: proyecto + "_pgdata", Driver: "local", Servicios: []string{"db"}},
		{Nombre: proyecto + "_nube", Driver: "rexray/s3fs"},
	}})
	return e, dk, &Gestor{Docker: dk}
}

func TestVolumenGuardarRomperVolverRepetir(t *testing.T) {
	ctx := context.Background()
	e, dk, g := entornoCompose(t)
	vol := proyecto + "_pgdata"
	original := map[string]string{"PG_VERSION": "16", "base/1/1259": "datos de la tabla", "postgresql.conf": "port=5432"}
	dk.PonerVolumen(vol, original)

	s, err := g.Guardar(ctx, e, Pedido{Tipo: "volumen", Volumen: vol, Nombre: "con datos buenos"})
	if err != nil {
		t.Fatal(err)
	}
	if s.Tipo != domain.SnapshotVolumen || s.Fuente != vol || s.Bytes <= 0 || s.EnMarcha {
		t.Fatalf("metadatos: %+v", s)
	}
	for ronda := 1; ronda <= 3; ronda++ {
		dk.PonerVolumen(vol, map[string]string{"PG_VERSION": "16", "base/1/1259": "ROTO", "basura": "x"})
		res, err := g.Restaurar(ctx, e, s.ID)
		if err != nil {
			t.Fatalf("ronda %d: %v", ronda, err)
		}
		if res.Snapshot.ID != s.ID {
			t.Errorf("ronda %d: %+v", ronda, res)
		}
		got := dk.Archivos(vol)
		if len(got) != len(original) {
			t.Fatalf("ronda %d: %v", ronda, got)
		}
		for k, v := range original {
			if got[k] != v {
				t.Errorf("ronda %d: %s = %q, quería %q", ronda, k, got[k], v)
			}
		}
	}
	if ss, _ := g.Listar(e); len(ss) != 1 {
		t.Errorf("la copia sigue: %v", ss)
	}
}

func TestVolumenEnUsoNoSeRestauraYSeAnotaAlGuardar(t *testing.T) {
	ctx := context.Background()
	e, dk, g := entornoCompose(t)
	vol := proyecto + "_pgdata"
	dk.PonerVolumen(vol, map[string]string{"a": "bueno"})
	dk.PonerEnUso(vol, "amnesia-ws-nub-1-db-1")

	s, err := g.Guardar(ctx, e, Pedido{Tipo: "volumen", Volumen: vol})
	if err != nil || !s.EnMarcha {
		t.Fatalf("guardar con el volumen en uso se permite y se anota: %+v %v", s, err)
	}
	dk.PonerVolumen(vol, map[string]string{"a": "roto"})
	if _, err := g.Restaurar(ctx, e, s.ID); !errors.Is(err, ErrEnUso) || !strings.Contains(err.Error(), "amnesia-ws-nub-1-db-1") {
		t.Fatalf("quería ErrEnUso con el contenedor: %v", err)
	}
	if got := dk.Archivos(vol)["a"]; got != "roto" {
		t.Errorf("el volumen en uso no se toca: %q", got)
	}
	dk.PonerEnUso(vol) // se apaga el entorno
	if _, err := g.Restaurar(ctx, e, s.ID); err != nil {
		t.Fatal(err)
	}
	if got := dk.Archivos(vol)["a"]; got != "bueno" {
		t.Errorf("tras apagar sí vuelve: %q", got)
	}
}

func TestVolumenCopiaDanadaNoTocaElVolumen(t *testing.T) {
	ctx := context.Background()
	e, dk, g := entornoCompose(t)
	vol := proyecto + "_pgdata"
	dk.PonerVolumen(vol, map[string]string{"a": strings.Repeat("relleno ", 4096)})
	s, err := g.Guardar(ctx, e, Pedido{Tipo: "volumen", Volumen: vol})
	if err != nil {
		t.Fatal(err)
	}
	dk.PonerVolumen(vol, map[string]string{"a": "actual"})
	p := filepath.Join(e.Dir, s.ID+".tar.gz")
	b, _ := os.ReadFile(p)
	os.WriteFile(p, b[:len(b)-20], 0o600)
	if _, err := g.Restaurar(ctx, e, s.ID); !errors.Is(err, ErrCorrupto) {
		t.Fatalf("quería ErrCorrupto: %v", err)
	}
	if got := dk.Archivos(vol)["a"]; got != "actual" {
		t.Errorf("Docker no debió ni enterarse: %q", got)
	}
	for _, l := range dk.Llamadas() {
		if strings.HasPrefix(l, "restaurar") {
			t.Errorf("no debía llamar a restaurar: %v", dk.Llamadas())
		}
	}
}

// Los datos externos se rechazan con su motivo; Docker ausente se explica.
func TestVolumenesExternosYSinDocker(t *testing.T) {
	ctx := context.Background()
	e, dk, g := entornoCompose(t)
	dk.PonerVolumen("compartido", map[string]string{"a": "de otro"})
	dk.PonerVolumen(proyecto+"_nube", map[string]string{"a": "en la nube"})
	dk.PonerProyecto(proyecto, docker.Montajes{
		Volumenes: []docker.VolumenProyecto{{Nombre: proyecto + "_nube", Driver: "rexray/s3fs"}},
		Ajenos:    []docker.MontajeAjeno{{Tipo: "volume", Origen: "compartido", Destino: "/data", Servicio: "db"}},
	})

	for _, c := range []struct{ vol, quiero string }{
		{"compartido", "externo"},
		{proyecto + "_nube", "driver"},
	} {
		_, err := g.Guardar(ctx, e, Pedido{Tipo: "volumen", Volumen: c.vol})
		if !errors.Is(err, ErrDeshabilitada) || !strings.Contains(err.Error(), c.quiero) {
			t.Errorf("%s: quería ErrDeshabilitada con %q: %v", c.vol, c.quiero, err)
		}
	}
	// Un volumen que no es del entorno ni aparece montado: no hay nada que decir de él.
	for _, vol := range []string{"otro-proyecto_db", "../../etc", "/var/lib/docker", "-v", ""} {
		if _, err := g.Guardar(ctx, e, Pedido{Tipo: "volumen", Volumen: vol}); !errors.Is(err, ErrFuente) {
			t.Errorf("%q: quería ErrFuente: %v", vol, err)
		}
	}
	for _, l := range dk.Llamadas() {
		if strings.HasPrefix(l, "guardar") {
			t.Errorf("no se debió copiar nada: %v", dk.Llamadas())
		}
	}
	// Un entorno sin compose no tiene volúmenes.
	sin := e
	sin.Proyecto = ""
	if _, err := g.Guardar(ctx, sin, Pedido{Tipo: "volumen", Volumen: "x"}); !errors.Is(err, ErrFuente) {
		t.Errorf("sin compose: %v", err)
	}

	// Docker no responde: ErrNoDisponible con el motivo, y Fuentes lo declara.
	dk.Motivo = "el daemon de Docker no responde"
	_, err := g.Guardar(ctx, e, Pedido{Tipo: "volumen", Volumen: proyecto + "_pgdata"})
	if !errors.Is(err, docker.ErrNoDisponible) || docker.Motivo(err) == "" {
		t.Errorf("quería ErrNoDisponible con motivo: %v", err)
	}
	f, err := g.Fuentes(ctx, e)
	if err != nil || !f.Docker.Consultado || f.Docker.Disponible || f.Docker.Motivo != "el daemon de Docker no responde" {
		t.Errorf("fuentes sin docker: %+v %v", f, err)
	}
	// Sin Docker configurado en el daemon, igual.
	g2 := &Gestor{}
	if _, err := g2.Guardar(ctx, e, Pedido{Tipo: "volumen", Volumen: "x"}); !errors.Is(err, docker.ErrNoDisponible) {
		t.Errorf("gestor sin docker: %v", err)
	}
}

func TestFuentesDisponiblesYDeshabilitadas(t *testing.T) {
	ctx := context.Background()
	e, wt := entornoDePrueba(t)
	e.Proyecto = proyecto
	escribir(t, filepath.Join(wt, "storage", "app", "a"), "1", 0o644)
	escribir(t, filepath.Join(wt, "database", "app.sqlite"), "sqlite", 0o644)
	e.Archivos = []string{"database/app.sqlite", "no/existe.db"}
	e.Externas = []Externa{{Nombre: "produccion", Motivo: "está en otro equipo (db.ejemplo.com): amnesia no copia bases de otro servidor"}}
	dk := falso.NuevoVolumenes()
	dk.PonerProyecto(proyecto, docker.Montajes{
		Volumenes: []docker.VolumenProyecto{
			{Nombre: proyecto + "_pgdata", Driver: "local", Servicios: []string{"db"}},
			{Nombre: proyecto + "_nube", Driver: "nfs"},
		},
		Ajenos: []docker.MontajeAjeno{
			{Tipo: "volume", Origen: "compartido", Servicio: "db"},
			{Tipo: "bind", Origen: filepath.Join(wt, "storage", "app"), Servicio: "web"},
			{Tipo: "bind", Origen: wt, Servicio: "web"}, // el repo entero: código, no datos
			{Tipo: "bind", Origen: "/home/otra-persona/.cache", Servicio: "web"},
			{Tipo: "bind", Origen: "/var/run/docker.sock", Servicio: "web"},
		},
	})
	g := &Gestor{Docker: dk}
	f, err := g.Fuentes(ctx, e)
	if err != nil {
		t.Fatal(err)
	}
	if !f.Docker.Consultado || !f.Docker.Disponible {
		t.Errorf("docker: %+v", f.Docker)
	}
	por := map[string]Fuente{}
	for _, x := range f.Lista {
		por[x.Tipo+"|"+x.Nombre] = x
	}
	quiero := map[string]bool{ // clave → disponible
		"archivo|database/app.sqlite":       true,
		"volumen|" + proyecto + "_pgdata":   true,
		"volumen|" + proyecto + "_nube":     false,
		"volumen|compartido":                false,
		"carpeta|storage/app":               true,
		"carpeta|/home/otra-persona/.cache": false,
		"base|produccion":                   false,
	}
	if len(por) != len(quiero) {
		t.Errorf("fuentes: %+v", f.Lista)
	}
	for k, disp := range quiero {
		x, ok := por[k]
		if !ok {
			t.Errorf("falta %s", k)
			continue
		}
		if x.Disponible != disp || (!disp && x.Motivo == "") || (disp && x.Motivo != "") {
			t.Errorf("%s: %+v", k, x)
		}
	}
	if x := por["volumen|"+proyecto+"_pgdata"]; len(x.Servicios) != 1 || x.Servicios[0] != "db" {
		t.Errorf("servicios: %+v", x)
	}
	if x := por["carpeta|storage/app"]; len(x.Servicios) != 1 || x.Servicios[0] != "web" {
		t.Errorf("servicios: %+v", x)
	}
	// Sin compose no se le pregunta nada a Docker.
	e.Proyecto = ""
	dk2 := falso.NuevoVolumenes()
	f, _ = (&Gestor{Docker: dk2}).Fuentes(ctx, e)
	if f.Docker.Consultado || len(dk2.Llamadas()) != 0 {
		t.Errorf("sin compose no se consulta Docker: %+v %v", f.Docker, dk2.Llamadas())
	}
}

func TestFuentesNuncaNil(t *testing.T) {
	e, _ := entornoDePrueba(t)
	f, err := (&Gestor{}).Fuentes(context.Background(), e)
	if err != nil || f.Lista == nil || len(f.Lista) != 0 {
		t.Errorf("%+v %v", f, err)
	}
}

func TestNombreLimpio(t *testing.T) {
	if got := nombreLimpio("  a\x00b\tc\n "); got != "abc" {
		t.Errorf("%q", got)
	}
	if got := nombreLimpio(strings.Repeat("ñ", 300)); len([]rune(got)) != maxNombre {
		t.Errorf("largo %d", len([]rune(got)))
	}
}

func TestCancelarNoDejaResiduos(t *testing.T) {
	e, wt := entornoDePrueba(t)
	for i := 0; i < 50; i++ {
		escribir(t, filepath.Join(wt, "d", strings.Repeat("x", i+1)), "contenido", 0o644)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	g := &Gestor{}
	if _, err := g.Guardar(ctx, e, Pedido{Ruta: "d"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("quería context.Canceled: %v", err)
	}
	sinResiduos(t, e.Dir)
	if ss, _ := g.Listar(e); len(ss) != 0 {
		t.Errorf("una copia cancelada no queda: %v", ss)
	}
}

func TestCopiaEsGzipDeUnTar(t *testing.T) {
	ctx := context.Background()
	e, wt := entornoDePrueba(t)
	escribir(t, filepath.Join(wt, "d", "a.txt"), "hola", 0o644)
	g := &Gestor{}
	s, err := g.Guardar(ctx, e, Pedido{Ruta: "d"})
	if err != nil {
		t.Fatal(err)
	}
	f, _ := os.Open(filepath.Join(e.Dir, s.ID+".tar.gz"))
	defer f.Close()
	zr, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(zr)
	// Primero la raíz (con su modo), luego lo que hay dentro.
	h, err := tr.Next()
	if err != nil || h.Name != "./" || h.Typeflag != tar.TypeDir || h.Uid != 0 {
		t.Errorf("raíz: %+v %v", h, err)
	}
	h, err = tr.Next()
	if err != nil || h.Name != "a.txt" || h.Uid != 0 || h.Uname != "" {
		t.Errorf("%+v %v", h, err)
	}
}

// ---------------------------------------------------------------- SQLite en modo WAL

// abrirWAL abre una base SQLite en modo WAL con un único pool de una conexión,
// sin checkpoint automático: lo escrito se queda en el -wal.
func abrirWAL(t *testing.T, ruta string, soloLectura bool) *sql.DB {
	t.Helper()
	dsn := "file:" + ruta + "?_pragma=busy_timeout(3000)"
	if soloLectura {
		dsn += "&mode=ro"
	} else {
		dsn += "&_pragma=journal_mode(WAL)&_pragma=wal_autocheckpoint(0)"
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	if err := db.Ping(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func filasDe(t *testing.T, ruta string) []string {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+ruta+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rs, err := db.Query(`SELECT v FROM t ORDER BY id`)
	if err != nil {
		t.Fatalf("consultando la base: %v", err)
	}
	defer rs.Close()
	var out []string
	for rs.Next() {
		var v string
		if err := rs.Scan(&v); err != nil {
			t.Fatal(err)
		}
		out = append(out, v)
	}
	return out
}

// Guardar con la app abierta en WAL: lo escrito está solo en el -wal, y la copia
// y la vuelta tienen que llevarlo.
func TestSQLiteWALGuardarConLaAppAbierta(t *testing.T) {
	ctx := context.Background()
	e, wt := entornoDePrueba(t)
	ruta := filepath.Join(wt, "app.sqlite")
	app := abrirWAL(t, ruta, false)
	if _, err := app.Exec(`CREATE TABLE t (id INTEGER PRIMARY KEY, v TEXT); INSERT INTO t (v) VALUES ('a'),('b'),('c')`); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(ruta + "-wal"); err != nil || fi.Size() == 0 {
		t.Fatalf("la prueba necesita datos en el -wal: %v", err)
	}

	g := &Gestor{}
	s, err := g.Guardar(ctx, e, Pedido{Ruta: "app.sqlite"})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		// Romper: la app borra todo y se cierra (el cierre hace checkpoint de lo roto).
		if _, err := app.Exec(`DELETE FROM t; INSERT INTO t (v) VALUES ('roto')`); err != nil {
			t.Fatal(err)
		}
		app.Close()
		if got := filasDe(t, ruta); len(got) != 1 || got[0] != "roto" {
			t.Fatalf("vuelta %d: la prueba no rompió la base: %v", i, got)
		}
		if _, err := g.Restaurar(ctx, e, s.ID); err != nil {
			t.Fatal(err)
		}
		if got := filasDe(t, ruta); strings.Join(got, ",") != "a,b,c" {
			t.Fatalf("vuelta %d: tras volver la base tiene %v, quería a,b,c", i, got)
		}
		app = abrirWAL(t, ruta, false)
	}
	app.Close()
	sinResiduos(t, wt)
}

// Guardar con todo cerrado y volver con un lector abierto (el explorador de
// datos abre con mode=ro y no puede hacer checkpoint): el -wal del estado roto
// no debe volver a aplicarse encima de la base restaurada.
func TestSQLiteWALVolverDescartaElWALRancio(t *testing.T) {
	ctx := context.Background()
	e, wt := entornoDePrueba(t)
	ruta := filepath.Join(wt, "app.sqlite")
	app := abrirWAL(t, ruta, false)
	if _, err := app.Exec(`CREATE TABLE t (id INTEGER PRIMARY KEY, v TEXT); INSERT INTO t (v) VALUES ('a'),('b'),('c')`); err != nil {
		t.Fatal(err)
	}
	app.Close() // el último en cerrar hace checkpoint y borra el -wal
	if _, err := os.Stat(ruta + "-wal"); err == nil {
		t.Fatal("la prueba necesita una base sin -wal al guardar")
	}

	g := &Gestor{}
	s, err := g.Guardar(ctx, e, Pedido{Ruta: "app.sqlite"})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		lector := abrirWAL(t, ruta, true)
		var n int
		if err := lector.QueryRow(`SELECT count(*) FROM t`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		app = abrirWAL(t, ruta, false)
		if _, err := app.Exec(`DELETE FROM t; INSERT INTO t (v) VALUES ('roto')`); err != nil {
			t.Fatal(err)
		}
		app.Close() // con el lector abierto no hay checkpoint: el -wal se queda
		if fi, err := os.Stat(ruta + "-wal"); err != nil || fi.Size() == 0 {
			t.Fatalf("vuelta %d: la prueba necesita un -wal rancio: %v", i, err)
		}
		if _, err := g.Restaurar(ctx, e, s.ID); err != nil {
			t.Fatal(err)
		}
		lector.Close()
		if got := filasDe(t, ruta); strings.Join(got, ",") != "a,b,c" {
			t.Fatalf("vuelta %d: tras volver la base tiene %v, quería a,b,c", i, got)
		}
	}
	sinResiduos(t, wt)
}

// Si el -wal se reinicia mientras se copia (un checkpoint completo), la copia
// sería incoherente: tarRuta lo detecta y no entrega nada.
func TestSQLiteWALReiniciadoDuranteLaCopiaSeRechaza(t *testing.T) {
	wt := t.TempDir()
	ruta := filepath.Join(wt, "app.sqlite")
	app := abrirWAL(t, ruta, false)
	if _, err := app.Exec(`CREATE TABLE t (id INTEGER PRIMARY KEY, v TEXT); INSERT INTO t (v) VALUES ('a')`); err != nil {
		t.Fatal(err)
	}
	// Un escritor que reinicia el -wal justo en medio de la copia: el destino de
	// la copia es quien lo dispara, al recibir el primer byte del -wal.
	w := &disparador{antes: func() {
		if _, err := app.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
			t.Error(err)
		}
		if _, err := app.Exec(`INSERT INTO t (v) VALUES ('b')`); err != nil {
			t.Error(err)
		}
	}}
	err := tarRuta(context.Background(), w, ruta, domain.SnapshotArchivo)
	if !errors.Is(err, ErrCambio) {
		t.Fatalf("quería ErrCambio, salió %v", err)
	}
}

// disparador ejecuta antes una vez, al llegar la entrada del -wal (la segunda
// cabecera del tar), y descarta lo escrito.
type disparador struct {
	antes  func()
	vistos int
	hecho  bool
}

func (d *disparador) Write(p []byte) (int, error) {
	// Una cabecera de tar son 512 bytes que empiezan por el nombre de la entrada.
	if !d.hecho && len(p) >= 512 && strings.HasPrefix(string(p), "app.sqlite-wal") {
		d.hecho = true
		d.antes()
	}
	return len(p), nil
}

// Un archivo que no es SQLite no arrastra ni borra los «-wal» vecinos.
func TestArchivoNoSQLiteNoTocaVecinos(t *testing.T) {
	ctx := context.Background()
	e, wt := entornoDePrueba(t)
	escribir(t, filepath.Join(wt, "notas.txt"), "hola", 0o644)
	escribir(t, filepath.Join(wt, "notas.txt-wal"), "ajeno", 0o644)
	g := &Gestor{}
	s, err := g.Guardar(ctx, e, Pedido{Ruta: "notas.txt"})
	if err != nil {
		t.Fatal(err)
	}
	escribir(t, filepath.Join(wt, "notas.txt"), "roto", 0o644)
	if _, err := g.Restaurar(ctx, e, s.ID); err != nil {
		t.Fatal(err)
	}
	if leer(t, filepath.Join(wt, "notas.txt")) != "hola" || leer(t, filepath.Join(wt, "notas.txt-wal")) != "ajeno" {
		t.Error("un archivo que no es SQLite no debe tocar sus vecinos")
	}
}

// El modo de la carpeta raíz se guarda: borrada, vuelve con el mismo.
func TestVolverRecreaLaRaizConSuModo(t *testing.T) {
	ctx := context.Background()
	e, wt := entornoDePrueba(t)
	escribir(t, filepath.Join(wt, "privado", "x.txt"), "hola", 0o600)
	if err := os.Chmod(filepath.Join(wt, "privado"), 0o750); err != nil {
		t.Fatal(err)
	}
	g := &Gestor{}
	s, err := g.Guardar(ctx, e, Pedido{Ruta: "privado"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(wt, "privado")); err != nil {
		t.Fatal(err)
	}
	if _, err := g.Restaurar(ctx, e, s.ID); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(filepath.Join(wt, "privado"))
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o750 {
		t.Errorf("modo de la raíz recreada: %v, quería 0750", fi.Mode().Perm())
	}
}

// ---------------------------------------------------------------- integridad del gzip

// aleatorio da n bytes incompresibles: el gzip los guarda casi tal cual, así que
// invertir uno a mitad no rompe el flujo deflate y solo lo delata el CRC32 del
// cierre del gzip.
func aleatorio(t *testing.T, n int) string {
	t.Helper()
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// invertirByte cambia un byte a mitad de la copia ya guardada.
func invertirByte(t *testing.T, ruta string) {
	t.Helper()
	b, err := os.ReadFile(ruta)
	if err != nil {
		t.Fatal(err)
	}
	b[len(b)/2] ^= 0xFF
	if err := os.WriteFile(ruta, b, 0o600); err != nil {
		t.Fatal(err)
	}
}

// Una copia con un byte alterado (la carpeta y el archivo) no se restaura ni
// toca lo que hay: el CRC del gzip se comprueba antes de cambiar nada.
func TestCopiaConByteInvertidoNoTocaNada(t *testing.T) {
	for _, tipo := range []string{domain.SnapshotCarpeta, domain.SnapshotArchivo} {
		t.Run(tipo, func(t *testing.T) {
			ctx := context.Background()
			e, wt := entornoDePrueba(t)
			ruta, original := "d", ""
			if tipo == domain.SnapshotArchivo {
				ruta = "datos.bin"
				original = aleatorio(t, 200<<10)
				escribir(t, filepath.Join(wt, ruta), original, 0o644)
			} else {
				original = aleatorio(t, 200<<10)
				escribir(t, filepath.Join(wt, "d", "grande.bin"), original, 0o644)
				escribir(t, filepath.Join(wt, "d", "a.txt"), "original", 0o644)
			}
			g := &Gestor{}
			s, err := g.Guardar(ctx, e, Pedido{Ruta: ruta})
			if err != nil {
				t.Fatal(err)
			}
			if tipo == domain.SnapshotArchivo {
				escribir(t, filepath.Join(wt, ruta), "estado bueno de ahora", 0o644)
			} else {
				escribir(t, filepath.Join(wt, "d", "a.txt"), "estado bueno de ahora", 0o644)
			}
			invertirByte(t, filepath.Join(e.Dir, s.ID+".tar.gz"))

			if _, err := g.Restaurar(ctx, e, s.ID); !errors.Is(err, ErrCorrupto) {
				t.Fatalf("quería ErrCorrupto, salió %v", err)
			}
			donde := filepath.Join(wt, ruta)
			if tipo == domain.SnapshotCarpeta {
				donde = filepath.Join(wt, "d", "a.txt")
				if got := leer(t, filepath.Join(wt, "d", "grande.bin")); got != original {
					t.Error("la carpeta cambió con una copia dañada")
				}
			}
			if got := leer(t, donde); got != "estado bueno de ahora" {
				t.Errorf("una copia dañada pisó el estado bueno: %q", got[:min(len(got), 40)])
			}
			sinResiduos(t, wt)
		})
	}
}

// Defensa en profundidad: aunque verificar no se llamara, extraer también agota
// el gzip y falla con el CRC alterado, antes de dar nada por bueno.
func TestExtraerComprobandoElCRCDelGzip(t *testing.T) {
	var tarBuf bytes.Buffer
	tw := tar.NewWriter(&tarBuf)
	c := aleatorio(t, 200<<10)
	tw.WriteHeader(&tar.Header{Name: "a.bin", Mode: 0o644, Size: int64(len(c)), Typeflag: tar.TypeReg})
	io.WriteString(tw, c)
	tw.Close()
	var gz bytes.Buffer
	zw := gzip.NewWriter(&gz)
	zw.Write(tarBuf.Bytes())
	zw.Close()
	b := gz.Bytes()
	b[len(b)/2] ^= 0xFF

	dest := t.TempDir()
	zr, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := extraerCarpeta(context.Background(), zr, dest); !errors.Is(err, ErrCorrupto) {
		t.Errorf("carpeta: quería ErrCorrupto, salió %v", err)
	}
	zr, _ = gzip.NewReader(bytes.NewReader(b))
	if err := extraerArchivo(context.Background(), zr, filepath.Join(dest, "x.bin")); !errors.Is(err, ErrCorrupto) {
		t.Errorf("archivo: quería ErrCorrupto, salió %v", err)
	}
	if _, err := os.Stat(filepath.Join(dest, "x.bin")); err == nil {
		t.Error("extraerArchivo dejó el archivo a pesar del CRC alterado")
	}
	sinResiduos(t, dest)
}

// ---------------------------------------------------------------- -wal y archivos vacíos

// disparadorEn ejecuta antes una vez, cuando llega la cabecera de tar de la
// entrada con ese nombre exacto, y descarta lo escrito.
type disparadorEn struct {
	nombre string
	antes  func()
	hecho  bool
}

func (d *disparadorEn) Write(p []byte) (int, error) {
	if !d.hecho && len(p) >= 512 && strings.HasPrefix(string(p[:512]), d.nombre+"\x00") {
		d.hecho = true
		d.antes()
	}
	return len(p), nil
}

// Si la app crea el -wal mientras se copia la base (no había -wal al empezar),
// la copia queda incoherente igual que con un -wal reiniciado: se rechaza.
func TestSQLiteWALQueApareceDuranteLaCopiaSeRechaza(t *testing.T) {
	wt := t.TempDir()
	ruta := filepath.Join(wt, "app.sqlite")
	app := abrirWAL(t, ruta, false)
	if _, err := app.Exec(`CREATE TABLE t (id INTEGER PRIMARY KEY, v TEXT); INSERT INTO t (v) VALUES ('a')`); err != nil {
		t.Fatal(err)
	}
	app.Close() // sin conexiones: el cierre hace checkpoint y borra el -wal
	if _, err := os.Stat(ruta + "-wal"); err == nil {
		t.Fatal("la prueba necesita una base sin -wal al empezar")
	}
	var otra *sql.DB
	w := &disparadorEn{nombre: "app.sqlite", antes: func() {
		// La app arranca y escribe: nace el -wal con la base ya a medio copiar.
		otra = abrirWAL(t, ruta, false)
		if _, err := otra.Exec(`INSERT INTO t (v) VALUES ('b')`); err != nil {
			t.Error(err)
		}
	}}
	err := tarRuta(context.Background(), w, ruta, domain.SnapshotArchivo)
	if !w.hecho {
		t.Fatal("el disparador no llegó a ejecutarse")
	}
	if !errors.Is(err, ErrCambio) {
		t.Fatalf("quería ErrCambio, salió %v", err)
	}
}

// Un archivo vacío cuenta como SQLite solo si su -wal empieza con la magia de
// WAL; un texto vacío con un «x-wal» ajeno no arrastra ni borra al vecino.
func TestArchivoVacioNoSQLiteNoTocaVecinos(t *testing.T) {
	ctx := context.Background()
	e, wt := entornoDePrueba(t)
	escribir(t, filepath.Join(wt, "x"), "", 0o644)
	escribir(t, filepath.Join(wt, "x-wal"), "ajeno", 0o644)
	escribir(t, filepath.Join(wt, "x-shm"), "ajeno-shm", 0o644)
	g := &Gestor{}
	s, err := g.Guardar(ctx, e, Pedido{Ruta: "x"})
	if err != nil {
		t.Fatal(err)
	}
	// La copia lleva solo «x»: el vecino ajeno no se arrastra.
	f, err := os.Open(filepath.Join(e.Dir, s.ID+".tar.gz"))
	if err != nil {
		t.Fatal(err)
	}
	zr, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(zr)
	var nombres []string
	for {
		h, err := tr.Next()
		if err != nil {
			break
		}
		nombres = append(nombres, h.Name)
	}
	f.Close()
	if len(nombres) != 1 || nombres[0] != "x" {
		t.Errorf("la copia debía llevar solo x: %v", nombres)
	}
	escribir(t, filepath.Join(wt, "x"), "roto", 0o644)
	if _, err := g.Restaurar(ctx, e, s.ID); err != nil {
		t.Fatal(err)
	}
	if leer(t, filepath.Join(wt, "x")) != "" ||
		leer(t, filepath.Join(wt, "x-wal")) != "ajeno" || leer(t, filepath.Join(wt, "x-shm")) != "ajeno-shm" {
		t.Error("un archivo vacío que no es SQLite no debe tocar sus vecinos")
	}
}

// Un archivo vacío con un -wal de verdad (magia de WAL) sí es una base SQLite:
// el -wal se guarda y, al volver, el estado rancio se sustituye por el guardado.
func TestArchivoVacioConWALSiEsSQLite(t *testing.T) {
	ctx := context.Background()
	e, wt := entornoDePrueba(t)
	cabecera := func(marca byte) string {
		b := make([]byte, 32)
		copy(b, []byte{0x37, 0x7f, 0x06, marca})
		return string(b) + "paginas"
	}
	escribir(t, filepath.Join(wt, "x"), "", 0o644)
	escribir(t, filepath.Join(wt, "x-wal"), cabecera(0x82), 0o644)
	g := &Gestor{}
	s, err := g.Guardar(ctx, e, Pedido{Ruta: "x"})
	if err != nil {
		t.Fatal(err)
	}
	escribir(t, filepath.Join(wt, "x-wal"), cabecera(0x83)+"rancio", 0o644)
	escribir(t, filepath.Join(wt, "x-shm"), "indice", 0o644)
	if _, err := g.Restaurar(ctx, e, s.ID); err != nil {
		t.Fatal(err)
	}
	if got := leer(t, filepath.Join(wt, "x-wal")); got != cabecera(0x82) {
		t.Errorf("el -wal guardado no volvió: %q", got)
	}
	if _, err := os.Stat(filepath.Join(wt, "x-shm")); err == nil {
		t.Error("el -shm del estado rancio debía borrarse")
	}
}

func TestEsBaseSQLite(t *testing.T) {
	dir := t.TempDir()
	conMagia := func(m uint32) string {
		p := filepath.Join(dir, "wal"+strings.Repeat("x", int(m&0xF)))
		b := make([]byte, 40)
		b[0], b[1], b[2], b[3] = byte(m>>24), byte(m>>16), byte(m>>8), byte(m)
		os.WriteFile(p, b, 0o600)
		return p
	}
	ajeno := filepath.Join(dir, "ajeno")
	os.WriteFile(ajeno, []byte("ajeno ajeno ajeno ajeno ajeno ajeno"), 0o600)
	corto := filepath.Join(dir, "corto")
	os.WriteFile(corto, []byte{0x37, 0x7f}, 0o600)
	casos := []struct {
		nombre  string
		prefijo []byte
		wal     string
		quiero  bool
	}{
		{"cabecera", []byte(cabeceraSQLite), filepath.Join(dir, "no-existe"), true},
		{"vacío sin wal", nil, filepath.Join(dir, "no-existe"), false},
		{"vacío con wal ajeno", nil, ajeno, false},
		{"vacío con wal corto", nil, corto, false},
		{"vacío con magia 82", nil, conMagia(0x377f0682), true},
		{"vacío con magia 83", nil, conMagia(0x377f0683), true},
		{"texto", []byte("hola"), conMagia(0x377f0682), false},
	}
	for _, c := range casos {
		if got := esBaseSQLite(c.prefijo, c.wal); got != c.quiero {
			t.Errorf("%s: %v, quería %v", c.nombre, got, c.quiero)
		}
	}
}

// ---------------------------------------------------------------- SQLite con rollback journal

// abrirJournal abre una base SQLite en el modo por defecto (rollback journal,
// «delete»), sin sincronizar y con una caché diminuta: una transacción grande
// vuelca páginas modificadas a la base y deja su -journal en disco.
func abrirJournal(t *testing.T, ruta string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+ruta+"?_pragma=busy_timeout(3000)&_pragma=synchronous(OFF)&_pragma=cache_size(10)")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	if err := db.Ping(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func cuentaFilas(t *testing.T, ruta string) (n int, integridad string) {
	t.Helper()
	// Lectura y escritura: con un -journal caliente, abrir en solo lectura falla en
	// vez de deshacerlo, y lo que se quiere ver es lo que vería la app.
	db, err := sql.Open("sqlite", "file:"+ruta)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.QueryRow(`SELECT count(*) FROM t`).Scan(&n); err != nil {
		t.Fatalf("consultando la base: %v", err)
	}
	if err := db.QueryRow(`PRAGMA integrity_check`).Scan(&integridad); err != nil {
		t.Fatal(err)
	}
	return n, integridad
}

// crearBaseJournal deja en ruta una base con n filas (relleno para varias páginas)
// y sin ninguna conexión abierta.
func crearBaseJournal(t *testing.T, ruta string, n int) {
	t.Helper()
	db := abrirJournal(t, ruta)
	if _, err := db.Exec(`CREATE TABLE t (id INTEGER PRIMARY KEY, v TEXT)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`WITH RECURSIVE c(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM c WHERE i < ?) INSERT INTO t (v) SELECT printf('%0100d', i) FROM c`, n); err != nil {
		t.Fatal(err)
	}
	db.Close()
}

// ponerCaida simula que la app se cayó a mitad de una escritura sobre la base de
// ruta: deja en ella los archivos tal como estaban con la transacción abierta, el
// -journal caliente incluido.
func ponerCaida(t *testing.T, ruta string) {
	t.Helper()
	app := abrirJournal(t, ruta)
	tx, err := app.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(`WITH RECURSIVE c(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM c WHERE i < 3000) INSERT INTO t (v) SELECT printf('%0100d', i) FROM c`); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(ruta + "-journal"); err != nil || fi.Size() == 0 {
		t.Fatalf("la prueba necesita un -journal caliente: %v", err)
	}
	copia := t.TempDir()
	for _, suf := range []string{"", "-journal"} {
		b, err := os.ReadFile(ruta + suf)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(copia, "x"+suf), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	tx.Rollback()
	app.Close()
	for _, suf := range []string{"", "-journal"} {
		b, _ := os.ReadFile(filepath.Join(copia, "x"+suf))
		if err := os.WriteFile(ruta+suf, b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// Romper dejando un -journal caliente (la app cayó a mitad de una escritura) y
// volver: SQLite no debe reaplicar ese -journal encima de la base restaurada.
func TestSQLiteJournalVolverDescartaElJournalCaliente(t *testing.T) {
	ctx := context.Background()
	e, wt := entornoDePrueba(t)
	ruta := filepath.Join(wt, "app.sqlite")
	crearBaseJournal(t, ruta, 2000)
	g := &Gestor{}
	s, err := g.Guardar(ctx, e, Pedido{Ruta: "app.sqlite"})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		// Romper: la base queda con 10 filas y, encima, una transacción cortada.
		db := abrirJournal(t, ruta)
		if _, err := db.Exec(`DELETE FROM t WHERE id > 10`); err != nil {
			t.Fatal(err)
		}
		db.Close()
		ponerCaida(t, ruta)

		if _, err := g.Restaurar(ctx, e, s.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(ruta + "-journal"); err == nil {
			t.Errorf("vuelta %d: el -journal del estado descartado sigue ahí", i)
		}
		if n, ok := cuentaFilas(t, ruta); n != 2000 || ok != "ok" {
			t.Fatalf("vuelta %d: tras volver la base tiene %d filas (integrity_check=%s), quería 2000", i, n, ok)
		}
	}
	sinResiduos(t, wt)
}

// Guardar con un -journal caliente (la base puede estar a mitad de una
// transacción y la copia no lo lleva) se rechaza con ErrJournal.
func TestSQLiteJournalCalienteAlGuardarSeRechaza(t *testing.T) {
	ctx := context.Background()
	e, wt := entornoDePrueba(t)
	ruta := filepath.Join(wt, "app.sqlite")
	crearBaseJournal(t, ruta, 2000)
	ponerCaida(t, ruta)
	g := &Gestor{}
	if _, err := g.Guardar(ctx, e, Pedido{Ruta: "app.sqlite"}); !errors.Is(err, ErrJournal) {
		t.Fatalf("quería ErrJournal, salió %v", err)
	}
	if ents, _ := os.ReadDir(e.Dir); len(ents) != 0 {
		t.Errorf("un guardado rechazado dejó %d archivos en el almacén", len(ents))
	}
}

// Un -journal que aparece mientras se copia la base también la invalida.
func TestSQLiteJournalQueApareceDuranteLaCopiaSeRechaza(t *testing.T) {
	wt := t.TempDir()
	ruta := filepath.Join(wt, "app.sqlite")
	crearBaseJournal(t, ruta, 200)
	w := &disparadorEn{nombre: "app.sqlite", antes: func() {
		// La app abre una transacción: nace el -journal con la base a medio copiar.
		escribir(t, ruta+"-journal", "\xd9\xd5\x05\xf9\x20\xa1\x63\xd7"+strings.Repeat("\x00", 504), 0o644)
	}}
	err := tarRuta(context.Background(), w, ruta, domain.SnapshotArchivo)
	if !w.hecho {
		t.Fatal("el disparador no llegó a ejecutarse")
	}
	if !errors.Is(err, ErrJournal) {
		t.Fatalf("quería ErrJournal, salió %v", err)
	}
}

// Un -journal vacío o con la cabecera a cero (journal_mode PERSIST tras
// confirmar) no es caliente: no impide guardar.
func TestSQLiteJournalFrioNoImpideGuardar(t *testing.T) {
	for nombre, contenido := range map[string]string{"vacio": "", "cabecera a cero": strings.Repeat("\x00", 512)} {
		t.Run(nombre, func(t *testing.T) {
			ctx := context.Background()
			e, wt := entornoDePrueba(t)
			ruta := filepath.Join(wt, "app.sqlite")
			crearBaseJournal(t, ruta, 200)
			escribir(t, ruta+"-journal", contenido, 0o644)
			g := &Gestor{}
			if _, err := g.Guardar(ctx, e, Pedido{Ruta: "app.sqlite"}); err != nil {
				t.Fatalf("un -journal frío no debería impedir guardar: %v", err)
			}
		})
	}
}

// Si el cambio del archivo restaurado falla, lo que había (con su -wal y su
// -shm, que pueden tener transacciones confirmadas) no se toca.
func TestExtraerArchivoSiFallaElRenameNoPierdeElWAL(t *testing.T) {
	var tarBuf bytes.Buffer
	tw := tar.NewWriter(&tarBuf)
	cuerpo := "SQLite format 3\x00" + strings.Repeat("a", 100)
	tw.WriteHeader(&tar.Header{Name: "app.sqlite", Mode: 0o644, Size: int64(len(cuerpo)), Typeflag: tar.TypeReg})
	io.WriteString(tw, cuerpo)
	tw.Close()

	dir := t.TempDir()
	ruta := filepath.Join(dir, "app.sqlite")
	// Un destino que no se puede reemplazar con un rename de archivo: una carpeta con cosas dentro.
	escribir(t, filepath.Join(ruta, "dentro"), "x", 0o644)
	escribir(t, ruta+"-wal", "wal con transacciones confirmadas", 0o644)
	escribir(t, ruta+"-shm", "shm", 0o644)
	escribir(t, ruta+"-journal", "journal", 0o644)

	if err := extraerArchivo(context.Background(), &tarBuf, ruta); err == nil {
		t.Fatal("quería un error al no poder reemplazar el destino")
	}
	for suf, quiero := range map[string]string{"-wal": "wal con transacciones confirmadas", "-shm": "shm", "-journal": "journal"} {
		if got := leer(t, ruta+suf); got != quiero {
			t.Errorf("%s: %q, quería %q", suf, got, quiero)
		}
	}
	sinResiduos(t, dir)
}

// tarDeBaseConWAL arma el tar de una base SQLite con su -wal, como lo guarda tarRuta.
func tarDeBaseConWAL(t *testing.T, base, wal string) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	// En orden fijo: con un map el orden del tar cambiaba en cada corrida y la
	// prueba fallaba una de cada dos.
	for _, f := range []struct{ nombre, cuerpo string }{{"app.sqlite", base}, {"app.sqlite-wal", wal}} {
		if err := tw.WriteHeader(&tar.Header{Name: f.nombre, Mode: 0o644, Size: int64(len(f.cuerpo)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		io.WriteString(tw, f.cuerpo)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	return &buf
}

// Un fallo al poner el -wal de la copia o al poner la base deja el estado de
// antes, entero: nunca la base nueva sin su -wal (antes, si el último paso fallaba
// con la base ya cambiada, la base restaurada quedaba sin lo que solo estaba en su -wal).
func TestExtraerArchivoSiFallaUnCambioDejaElEstadoDeAntes(t *testing.T) {
	for _, falla := range []string{"-wal", ""} { // el cambio que se provoca que falle: el del -wal y el de la base
		t.Run("falla "+strings.TrimPrefix("base"+falla, "base-"), func(t *testing.T) {
			dir := t.TempDir()
			ruta := filepath.Join(dir, "app.sqlite")
			escribir(t, ruta, "SQLite format 3\x00 base de antes", 0o644)
			escribir(t, ruta+"-wal", "wal de antes", 0o644)
			escribir(t, ruta+"-shm", "shm de antes", 0o644)

			original := renombrar
			t.Cleanup(func() { renombrar = original })
			var provocado bool
			renombrar = func(de, a string) error {
				if a == ruta+falla {
					provocado = true
					return errors.New("fallo provocado")
				}
				return original(de, a)
			}
			buf := tarDeBaseConWAL(t, "SQLite format 3\x00 base nueva", "wal nuevo")
			if err := extraerArchivo(context.Background(), buf, ruta); err == nil || !provocado {
				t.Fatalf("quería el error provocado (provocado=%v): %v", provocado, err)
			}
			for suf, quiero := range map[string]string{"": "SQLite format 3\x00 base de antes", "-wal": "wal de antes", "-shm": "shm de antes"} {
				if got := leer(t, ruta+suf); got != quiero {
					t.Errorf("%q: %q, quería %q", "app.sqlite"+suf, got, quiero)
				}
			}
			sinResiduos(t, dir)
		})
	}
}

// Sin fallos, la base y el -wal de la copia quedan puestos y lo apartado se borra.
func TestExtraerArchivoPoneBaseYWALDeLaCopia(t *testing.T) {
	dir := t.TempDir()
	ruta := filepath.Join(dir, "app.sqlite")
	escribir(t, ruta, "SQLite format 3\x00 base de antes", 0o644)
	escribir(t, ruta+"-wal", "wal de antes", 0o644)
	escribir(t, ruta+"-shm", "shm de antes", 0o644)
	buf := tarDeBaseConWAL(t, "SQLite format 3\x00 base nueva", "wal nuevo")
	if err := extraerArchivo(context.Background(), buf, ruta); err != nil {
		t.Fatal(err)
	}
	if leer(t, ruta) != "SQLite format 3\x00 base nueva" || leer(t, ruta+"-wal") != "wal nuevo" {
		t.Fatalf("base %q, wal %q", leer(t, ruta), leer(t, ruta+"-wal"))
	}
	if _, err := os.Stat(ruta + "-shm"); err == nil {
		t.Error("el -shm del estado anterior no debe quedar")
	}
	sinResiduos(t, dir)
}
