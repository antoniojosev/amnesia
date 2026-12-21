package commits

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

var pref = []string{"PER"}

func TestParsear(t *testing.T) {
	r := func(a, id string) Marca { return Marca{a, id} }
	casos := []struct {
		nombre, msg string
		want        []Marca
		sin         bool
	}{
		{"simple", "feat: algo\n\nrefs PER-012", []Marca{r("refs", "PER-012")}, false},
		{"singular", "ref PER-1", []Marca{r("refs", "PER-1")}, false},
		{"mayusculas", "REFS per-7", []Marca{r("refs", "PER-7")}, false},
		{"asunto", "cierra PER-3: arregla login", []Marca{r("cierra", "PER-3")}, false},
		{"revisa", "revisa PER-5", []Marca{r("revisa", "PER-5")}, false},
		{"closes", "Closes #PER-9", []Marca{r("cierra", "PER-9")}, false},
		{"fixes", "fixes PER-9", []Marca{r("cierra", "PER-9")}, false},
		{"varias coma", "refs PER-1, PER-2", []Marca{r("refs", "PER-1"), r("refs", "PER-2")}, false},
		{"varias y", "refs PER-1 y PER-2 and PER-3", []Marca{r("refs", "PER-1"), r("refs", "PER-2"), r("refs", "PER-3")}, false},
		{"varias espacio", "refs PER-1 PER-2", []Marca{r("refs", "PER-1"), r("refs", "PER-2")}, false},
		{"con almohadilla", "refs #PER-1, #PER-2", []Marca{r("refs", "PER-1"), r("refs", "PER-2")}, false},
		{"trailer", "feat: x\n\nRefs: PER-12", []Marca{r("refs", "PER-12")}, false},
		{"trailer cierra", "x\n\nCloses: PER-4\nRevisa: PER-5", []Marca{r("cierra", "PER-4"), r("revisa", "PER-5")}, false},
		{"prefijo ajeno", "refs ABC-1", nil, false},
		{"prefijo mixto", "refs PER-1, ABC-2", []Marca{r("refs", "PER-1")}, false},
		{"prefijo ajeno primero", "refs ABC-2, PER-1", []Marca{r("refs", "PER-1")}, false},
		{"duplicados", "refs PER-1\nrefs PER-1", []Marca{r("refs", "PER-1")}, false},
		{"misma tarjeta dos acciones", "refs PER-1\ncierra PER-1", []Marca{r("refs", "PER-1"), r("cierra", "PER-1")}, false},
		{"sin tarjeta", "chore: deps [sin-tarjeta]", nil, true},
		{"sin tarjeta mayus", "chore [SIN-TARJETA]", nil, true},
		{"fp prefs", "prefs PER-1", nil, false},
		{"fp referencias", "referencias PER-1 actualizadas", nil, false},
		{"fp suffix", "fix: crossrefs PER-1", nil, false},
		{"fp sin id", "refs al módulo", nil, false},
		{"fp url", "ver https://x.com/PER-1 y https://x.com/refs PER-2", nil, false},
		{"fp url con refs", "mira https://foo/?refs=PER-1", nil, false},
		{"fp ruta", "mover docs/refs PER-1", nil, false},
		{"fp codigo inline", "usa `refs PER-1` en el parser", nil, false},
		{"fp bloque", "ejemplo:\n```\nrefs PER-1\n```\nfin", nil, false},
		{"fp id pegado", "refs XPER-1", nil, false},
		{"fp numero", "refs PER-", nil, false},
		{"fp prefixed", "prefixes PER-1", nil, false},
		{"tras bloque", "```\nx\n```\ncierra PER-8", []Marca{r("cierra", "PER-8")}, false},
		{"en paréntesis", "feat (refs PER-2)", []Marca{r("refs", "PER-2")}, false},
		{"mensaje vacío", "", nil, false},
	}
	for _, c := range casos {
		t.Run(c.nombre, func(t *testing.T) {
			got, sin := Parsear(c.msg, pref)
			if !reflect.DeepEqual(got, c.want) || sin != c.sin {
				t.Fatalf("Parsear(%q) = %v,%v; want %v,%v", c.msg, got, sin, c.want, c.sin)
			}
		})
	}
}

func TestMapeoPorDefecto(t *testing.T) {
	m := MapeoPorDefecto()
	if m["refs"] != "en-curso" || m["revisa"] != "revision" || m["cierra"] != "revision" {
		t.Fatal(m)
	}
}

var ord = map[string]int{"pendiente": 0, "en-curso": 1, "revision": 2, "hecho": 3}

func orden(c string) int {
	if v, ok := ord[c]; ok {
		return v
	}
	return -1
}

func TestPlanSinRetrocesos(t *testing.T) {
	estado := map[string]string{"PER-1": "pendiente", "PER-2": "revision", "PER-3": "hecho"}
	cs := []Commit{
		{SHA: "aaaaaaaaaa", Autor: "a", Mensaje: "uno\n\nrefs PER-1, PER-2, PER-3, PER-99"},
		{SHA: "bbbbbbbbbb", Autor: "b", Mensaje: "dos\n\ncierra PER-1"},
		{SHA: "cccccccccc", Autor: "c", Mensaje: "tres\n\nrefs PER-1"}, // no retrocede
		{SHA: "dddddddddd", Mensaje: "sin marcas"},
	}
	got := Plan(cs, pref, MapeoPorDefecto(), func(id string) (string, bool) { c, ok := estado[id]; return c, ok }, orden)
	var movs []string
	notas := 0
	for _, a := range got {
		switch a.Tipo {
		case "mover":
			movs = append(movs, a.Tarjeta+"->"+a.Columna+"@"+a.SHA[:1])
		case "nota":
			notas++
			if a.Tarjeta == "PER-99" {
				t.Fatal("tarjeta inexistente")
			}
		}
	}
	if want := []string{"PER-1->en-curso@a", "PER-1->revision@b"}; !reflect.DeepEqual(movs, want) {
		t.Fatalf("movs %v want %v", movs, want)
	}
	if notas != 5 { // 3 + 1 + 1
		t.Fatalf("notas %d", notas)
	}
	if got[0].Texto != "commit aaaaaaa: uno" || got[0].Autor != "a" {
		t.Fatalf("%+v", got[0])
	}
	var nota2 string
	for _, a := range got {
		if a.SHA == "bbbbbbbbbb" && a.Tipo == "nota" {
			nota2 = a.Texto
		}
	}
	if !strings.Contains(nota2, NotaCierra) {
		t.Fatalf("falta nota de cierre: %q", nota2)
	}
}

func TestPlanMismaTarjetaUnCommit(t *testing.T) {
	got := Plan([]Commit{{SHA: "abcdef0123", Mensaje: "x\nrefs PER-1\nrevisa PER-1"}}, pref, MapeoPorDefecto(),
		func(string) (string, bool) { return "pendiente", true }, orden)
	if len(got) != 2 || got[1].Columna != "revision" {
		t.Fatalf("%+v", got)
	}
}

func TestPlanColumnaDesconocida(t *testing.T) {
	got := Plan([]Commit{{SHA: "abcdef0123", Mensaje: "refs PER-1"}}, pref, MapeoPorDefecto(),
		func(string) (string, bool) { return "rara", true }, orden)
	if len(got) != 1 || got[0].Tipo != "nota" {
		t.Fatalf("%+v", got)
	}
}

// ---- repos temporales ----

func git(t *testing.T, dir string, args ...string) string {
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

func repo(t *testing.T) string {
	d := t.TempDir()
	git(t, d, "init", "-q", "-b", "main")
	git(t, d, "config", "user.email", "olga@example.com")
	git(t, d, "config", "user.name", "Olga")
	git(t, d, "config", "commit.gpgsign", "false")
	return d
}

func commit(t *testing.T, d, file, msg string) string {
	t.Helper()
	if err := os.WriteFile(filepath.Join(d, file), []byte(msg+time.Now().String()), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, d, "add", "-A")
	git(t, d, "commit", "-q", "-m", msg)
	return git(t, d, "rev-parse", "HEAD")
}

func msgs(cs []Commit) []string {
	var o []string
	for _, c := range cs {
		o = append(o, c.Mensaje)
	}
	return o
}

func TestEscaner(t *testing.T) {
	ctx := context.Background()
	d := repo(t)
	e := Escaner{}

	if cs, h, err := e.Nuevos(ctx, d, ""); err != nil || len(cs) != 0 || h != "" {
		t.Fatalf("repo vacío: %v %v %v", cs, h, err)
	}
	c1 := commit(t, d, "a", "uno\n\nrefs PER-1")
	commit(t, d, "b", "dos")
	c3 := commit(t, d, "c", "tres\n\ncierra PER-1, PER-2")

	cs, head, err := e.Nuevos(ctx, d, "")
	if err != nil || head != c3 || len(cs) != 1 || cs[0].SHA != c3 {
		t.Fatalf("solo HEAD: %v %v %v", cs, head, err)
	}
	if cs[0].Email != "olga@example.com" || cs[0].Autor != "Olga" || cs[0].Fecha == "" || !strings.Contains(cs[0].Mensaje, "cierra PER-1, PER-2") {
		t.Fatalf("%+v", cs[0])
	}
	cs, _, _ = e.Nuevos(ctx, d, c1)
	if want := []string{"dos", "tres\n\ncierra PER-1, PER-2"}; !reflect.DeepEqual(msgs(cs), want) {
		t.Fatalf("%q", msgs(cs))
	}
	if cs, h, _ := e.Nuevos(ctx, d, c3); len(cs) != 0 || h != c3 {
		t.Fatal("sin cambios")
	}
	// SHA inexistente: solo HEAD
	if cs, _, err := e.Nuevos(ctx, d, strings.Repeat("0", 40)); err != nil || len(cs) != 1 {
		t.Fatalf("sha desconocido %v %v", cs, err)
	}

	// amend: el mensaje nuevo con marcas debe verse
	git(t, d, "commit", "-q", "--amend", "-m", "tres amend\n\ncierra PER-7")
	cs, head2, _ := e.Nuevos(ctx, d, c3)
	if head2 == c3 || len(cs) != 1 || !strings.Contains(cs[0].Mensaje, "PER-7") {
		t.Fatalf("amend: %v", msgs(cs))
	}
}

func TestEscanerRebase(t *testing.T) {
	ctx := context.Background()
	d := repo(t)
	base := commit(t, d, "a", "base")
	git(t, d, "checkout", "-q", "-b", "feat")
	commit(t, d, "f", "feat uno\n\nrefs PER-1")
	old := commit(t, d, "g", "feat dos\n\nrevisa PER-1")
	git(t, d, "checkout", "-q", "main")
	commit(t, d, "m", "main avanza")
	git(t, d, "checkout", "-q", "feat")
	git(t, d, "rebase", "-q", "main")
	_ = base
	cs, head, err := Escaner{}.Nuevos(ctx, d, old)
	if err != nil || head == old {
		t.Fatalf("%v %v", err, head)
	}
	// documentado: reprocesa lo reescrito y lo que entró del upstream (desde..HEAD), no la historia anterior a la base
	if want := []string{"main avanza", "feat uno\n\nrefs PER-1", "feat dos\n\nrevisa PER-1"}; !reflect.DeepEqual(msgs(cs), want) {
		t.Fatalf("%q", msgs(cs))
	}
}

func TestCursorArchivo(t *testing.T) {
	p := filepath.Join(t.TempDir(), "sub", "cursor.json")
	c := NuevoCursorArchivo(p)
	if c.Leer("/w") != "" {
		t.Fatal()
	}
	c.Guardar("/w", "abc")
	c.Guardar("/x", "def")
	c2 := NuevoCursorArchivo(p)
	if c2.Leer("/w") != "abc" || c2.Leer("/x") != "def" {
		t.Fatal("no persistió")
	}
	ents, _ := os.ReadDir(filepath.Dir(p))
	if len(ents) != 1 {
		t.Fatalf("quedaron temporales: %v", ents)
	}
	os.WriteFile(p, []byte("{corrupto"), 0o644)
	if NuevoCursorArchivo(p).Leer("/w") != "" {
		t.Fatal("corrupto")
	}
}

type recibido struct {
	o  Objetivo
	cs []Commit
}

func TestVigilante(t *testing.T) {
	d := repo(t)
	commit(t, d, "a", "viejo")
	cur := NuevoCursorArchivo(filepath.Join(t.TempDir(), "c.json"))
	v := &Vigilante{Cursor: cur}

	var mu sync.Mutex
	var got []recibido
	aplicar := func(o Objetivo, cs []Commit) {
		mu.Lock()
		got = append(got, recibido{o, cs})
		mu.Unlock()
	}
	n := func() int { mu.Lock(); defer mu.Unlock(); return len(got) }
	esperar := func(want int) {
		t.Helper()
		for i := 0; i < 300; i++ {
			if n() >= want {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("esperaba %d aplicaciones, hay %d", want, n())
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		v.Vigilar(ctx, func() []Objetivo { return []Objetivo{{Tablero: "tb", Worktree: d}} }, time.Hour, aplicar)
		close(done)
	}()
	esperar(1) // arranque: solo HEAD
	if len(got[0].cs) != 1 || got[0].o.Tablero != "tb" {
		t.Fatalf("%+v", got[0])
	}
	h1 := git(t, d, "rev-parse", "HEAD")
	if cur.Leer(d) != h1 {
		t.Fatal("cursor no guardado")
	}

	commit(t, d, "b", "nuevo\n\nrefs PER-1")
	v.Forzar(d)
	esperar(2)
	mu.Lock()
	if got[1].o.UltimoSHA != h1 || len(got[1].cs) != 1 || !strings.Contains(got[1].cs[0].Mensaje, "PER-1") {
		t.Fatalf("%+v", got[1])
	}
	mu.Unlock()

	v.Forzar(d) // sin cambios: no re-aplica
	time.Sleep(100 * time.Millisecond)
	if n() != 2 {
		t.Fatalf("re-aplicó: %d", n())
	}
	cancel()
	<-done
}

func TestVigilanteIntervalo(t *testing.T) {
	d := repo(t)
	commit(t, d, "a", "viejo")
	v := &Vigilante{} // sin cursor; parte de Objetivo.UltimoSHA
	head := git(t, d, "rev-parse", "HEAD")
	var mu sync.Mutex
	cnt := 0
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go v.Vigilar(ctx, func() []Objetivo { return []Objetivo{{Worktree: d, UltimoSHA: head}} }, 20*time.Millisecond,
		func(Objetivo, []Commit) { mu.Lock(); cnt++; mu.Unlock() })
	time.Sleep(80 * time.Millisecond)
	mu.Lock()
	if cnt != 0 {
		t.Fatal("no debía aplicar")
	}
	mu.Unlock()
	commit(t, d, "b", "nuevo")
	for i := 0; i < 100; i++ {
		mu.Lock()
		c := cnt
		mu.Unlock()
		if c == 1 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("no detectó el commit por intervalo")
}
