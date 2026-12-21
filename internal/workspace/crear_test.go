package workspace

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func arbol(t *testing.T) (home, raiz string) {
	t.Helper()
	home = t.TempDir()
	raiz = filepath.Join(home, "proy")
	for _, r := range []string{"a", "b"} {
		os.MkdirAll(filepath.Join(raiz, r, ".git"), 0o755)
	}
	os.MkdirAll(filepath.Join(raiz, "sin-git"), 0o755)
	os.MkdirAll(filepath.Join(raiz, "wt"), 0o755)
	os.WriteFile(filepath.Join(raiz, "wt", ".git"), []byte("gitdir: x"), 0o644) // worktree: archivo
	return
}

func TestConstruirValidaciones(t *testing.T) {
	home, raiz := arbol(t)
	ok := Nuevo{Nombre: "mi-ws", Prefijo: "MW", Raiz: raiz, Repos: []string{"a"}}
	ws, err := Construir(ok, "h", home, nil)
	if err != nil {
		t.Fatal(err)
	}
	if ws.Tablero.ID != "mw" || ws.Worktrees.Ruta != "{repo}/.claude/worktrees/{slug}" || ws.Puertos != (Puertos{4700, 4799}) || ws.Cierre.Modelo != "haiku" || ws.Host != "h" {
		t.Fatalf("%+v", ws)
	}
	casos := map[string]func(n *Nuevo){
		"nombre":    func(n *Nuevo) { n.Nombre = "Mi WS" },
		"prefijo":   func(n *Nuevo) { n.Prefijo = "m" },
		"raiz rel":  func(n *Nuevo) { n.Raiz = "proy" },
		"fuera":     func(n *Nuevo) { n.Raiz = os.TempDir() },
		"no existe": func(n *Nuevo) { n.Raiz = filepath.Join(home, "no") },
		"sin git":   func(n *Nuevo) { n.Repos = []string{"sin-git"} },
		"worktree":  func(n *Nuevo) { n.Repos = []string{"wt"} },
		"escape":    func(n *Nuevo) { n.Repos = []string{"../proy/a"} },
	}
	for k, mut := range casos {
		n := ok
		mut(&n)
		if _, err := Construir(n, "h", home, nil); !errors.Is(err, ErrInvalido) {
			t.Errorf("%s: %v", k, err)
		}
	}
	ex := []Workspace{ws}
	n := ok
	if _, err := Construir(n, "h", home, ex); !errors.Is(err, ErrDuplicado) {
		t.Errorf("nombre dup: %v", err)
	}
	n.Nombre = "otro"
	if _, err := Construir(n, "h", home, ex); !errors.Is(err, ErrDuplicado) {
		t.Errorf("prefijo dup: %v", err)
	}
	n.Prefijo = "OT"
	w2, err := Construir(n, "h", home, ex)
	if err != nil || w2.Puertos != (Puertos{4800, 4899}) {
		t.Errorf("%+v %v", w2.Puertos, err)
	}
}

func TestAsignarPuertosSaltaSolapes(t *testing.T) {
	ex := []Workspace{{Puertos: Puertos{4600, 4699}}, {Puertos: Puertos{4750, 4760}}}
	if p := AsignarPuertos(ex); p != (Puertos{4800, 4899}) {
		t.Fatalf("%+v", p)
	}
}

func TestSugerirYEscribir(t *testing.T) {
	home, raiz := arbol(t)
	rs, err := SugerirRepos(raiz, home)
	if err != nil || len(rs) != 2 || rs[0] != "a" || rs[1] != "b" {
		t.Fatalf("%v %v", rs, err)
	}
	if _, err := SugerirRepos(os.TempDir(), home); err == nil {
		t.Fatal("fuera de home")
	}
	ws, _ := Construir(Nuevo{Nombre: "x", Prefijo: "XX", Raiz: raiz, Repos: rs}, "h", home, nil)
	dir := filepath.Join(t.TempDir(), "workspaces")
	if err := Escribir(dir, ws); err != nil {
		t.Fatal(err)
	}
	if err := Escribir(dir, ws); !errors.Is(err, ErrDuplicado) {
		t.Fatalf("segunda escritura: %v", err)
	}
	cargados, err := Cargar(dir)
	if err != nil || len(cargados) != 1 || cargados[0].Tablero.ID != "xx" || Validar(cargados[0]) != nil {
		t.Fatalf("%+v %v", cargados, err)
	}
}

func TestConstruirSinReposYRaizGestionada(t *testing.T) {
	home := t.TempDir()
	raiz := RaizGestionada(home, "personal")
	if raiz != filepath.Join(home, "amnesia", "personal") {
		t.Fatalf("raíz gestionada = %s", raiz)
	}
	if err := os.MkdirAll(raiz, 0o755); err != nil {
		t.Fatal(err)
	}
	ws, err := Construir(Nuevo{Nombre: "personal", Prefijo: "PER", Raiz: raiz}, "h", home, nil)
	if err != nil || len(ws.Repos.Gestionados) != 0 {
		t.Fatalf("sin repos: %+v %v", ws.Repos, err)
	}
}
