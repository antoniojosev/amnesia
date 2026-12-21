package app

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/antoniojosev/amnesia/internal/pty"
	"github.com/antoniojosev/amnesia/internal/workspace"
)

// claudePuente anota, en el worktree, las variables del puente con que lo lanzaron.
const claudePuente = `#!/bin/sh
d="$AMNESIA_WORKTREE"
{ printf 'gestionada=%s\n' "$AMNESIA_MANAGED"; printf 'plugins=%s\n' "$CLAUDE_CODE_PLUGIN_DIRS"; } > "$d/.puente.tmp"
mv "$d/.puente.tmp" "$d/.puente"
exit 0
`

func envPuente() map[string]string {
	return map[string]string{"CLAUDE_CODE_PLUGIN_DIRS": "/amnesia/agentes/claude", "OPENCODE_CONFIG_CONTENT": `{"plugin":[]}`}
}

// salidaDe escribe un comando en el shell de la terminal y espera ver buscado en
// lo que imprime.
func salidaDe(t *testing.T, term *pty.Terminal, comando, buscado string) {
	t.Helper()
	c := term.Enganchar()
	defer c.Soltar()
	if err := term.Escribir([]byte(comando + "\n")); err != nil {
		t.Fatalf("escribir en el shell: %v", err)
	}
	var visto strings.Builder
	limite := time.After(10 * time.Second)
	for !strings.Contains(visto.String(), buscado) {
		select {
		case b, ok := <-c.Salida:
			if !ok {
				t.Fatalf("el shell se cerró; salida: %q", visto.String())
			}
			visto.Write(b)
		case <-limite:
			t.Fatalf("no apareció %q; salida: %q", buscado, visto.String())
		}
	}
}

// Un shell de la terminal general lleva las variables del puente: un claude u
// opencode que la persona abra ahí (o en otra shell o carpeta desde ahí) las ve.
func TestElShellDeLaTerminalGeneralLlevaElPuente(t *testing.T) {
	t.Setenv("SHELL", "/bin/sh")
	e := nuevoEntornoSesiones(t)
	e.tr.EnvAgentes = envPuente
	info, err := e.tr.AbrirShellAisladoCon(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	term, err := e.tr.Terminales.Obtener(info.ID)
	if err != nil {
		t.Fatal(err)
	}
	// Desde otra shell y otra carpeta, como cuando la persona cambia de shell.
	salidaDe(t, term, `cd / && sh -c 'echo "P=$CLAUDE_CODE_PLUGIN_DIRS T=$AMNESIA_TERMINAL"'`, "P=/amnesia/agentes/claude T="+info.ID)
}

// El agente que lanza Trabajar trae su propio contexto: lleva AMNESIA_MANAGED
// para que el hook del plugin calle. El shell que queda cuando el agente termina
// no la lleva, y un claude abierto ahí a mano recibe el contexto del puente.
func TestLaSesionDeLaTarjetaNoDuplicaElPuenteYElShellDespuesSi(t *testing.T) {
	t.Setenv("SHELL", "/bin/sh")
	e := nuevoEntornoSesiones(t)
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte(claudePuente), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	e.tr.EnvAgentes = envPuente
	e.tr.Preparador = preparadorFalso{dir: e.repo}
	tj, err := e.tr.Svc.CrearTarjeta(e.ctx, "ls", olga, NuevaTarjeta{Titulo: "algo"})
	if err != nil {
		t.Fatal(err)
	}
	res, err := e.tr.Trabajar(e.ctx, PeticionTrabajo{Tablero: "ls", Tarjeta: tj.ID, Repo: "catalogo", Autor: olga})
	if err != nil {
		t.Fatal(err)
	}
	var anotado string
	for limite := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if b, err := os.ReadFile(filepath.Join(e.repo, ".puente")); err == nil {
			anotado = string(b)
			break
		}
		if time.Now().After(limite) {
			t.Fatal("el agente no arrancó")
		}
	}
	if !strings.Contains(anotado, "gestionada=1\n") || !strings.Contains(anotado, "plugins=/amnesia/agentes/claude\n") {
		t.Fatalf("el agente gestionado se lanzó con: %q", anotado)
	}
	shell := terminarAgente(t, e, res)
	salidaDe(t, shell, `echo "G=[$AMNESIA_MANAGED] P=$CLAUDE_CODE_PLUGIN_DIRS"`, "G=[] P=/amnesia/agentes/claude")
}

func TestContextoTerminalDiceLaTarjetaDeSuWorktree(t *testing.T) {
	t.Setenv("SHELL", "/bin/sh")
	e := nuevoEntornoSesiones(t)
	e.tr.Host = "h"
	wt := filepath.Join(e.ws.Raiz, "catalogo-ls-001")
	if err := os.MkdirAll(filepath.Join(wt, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	e.tr.Preparador = preparadorFalso{dir: wt}
	tj, err := e.tr.Svc.CrearTarjeta(e.ctx, "ls", olga, NuevaTarjeta{Titulo: "Roles para fotos"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.tr.Trabajar(e.ctx, PeticionTrabajo{Tablero: "ls", Tarjeta: tj.ID, Repo: "catalogo", Autor: olga}); err != nil {
		t.Fatal(err)
	}
	leerLanzamiento(t, wt)

	txt := e.tr.ContextoTerminal(PeticionContextoTerminal{Terminal: "sh-1", Cwd: filepath.Join(wt, "src")})
	for _, debe := range []string{"terminal de amnesia (host h)", "ui_focus", "worktree de la tarjeta " + tj.ID + " «Roles para fotos»", "tablero ls", "workspace personal"} {
		if !strings.Contains(txt, debe) {
			t.Fatalf("falta %q en el contexto:\n%s", debe, txt)
		}
	}

	// En el checkout del repo (no es el worktree de ninguna tarjeta): el workspace y el repo.
	txt = e.tr.ContextoTerminal(PeticionContextoTerminal{Terminal: "sh-1", Cwd: filepath.Join(e.repo, "web")})
	if !strings.Contains(txt, "Está dentro del workspace personal (tablero ls), en el repo catalogo.") || strings.Contains(txt, "worktree de la tarjeta") {
		t.Fatalf("contexto en el repo:\n%s", txt)
	}

	// Fuera de todo: solo qué es amnesia y sus herramientas.
	fuera := t.TempDir()
	txt = e.tr.ContextoTerminal(PeticionContextoTerminal{Terminal: "sh-1", Cwd: fuera})
	if strings.Contains(txt, "workspace personal") || strings.Contains(txt, "worktree de la tarjeta") || !strings.Contains(txt, "Carpeta de la terminal: "+fuera+".") {
		t.Fatalf("contexto fuera de los workspaces:\n%s", txt)
	}
}

// Las variables del puente son del proceso, no órdenes de una shell: la Terminal
// general las pone igual con PowerShell, pwsh, cmd o Git Bash, y un claude u opencode
// abierto en cualquiera las ve. El entorno no depende de qué shell se elija.
func TestElEntornoDeLaShellAisladaEsElMismoConPowerShellYCmd(t *testing.T) {
	conWindows(t, true)
	puente := func() map[string]string {
		return map[string]string{
			"CLAUDE_CODE_PLUGIN_DIRS": `C:\Users\ana\AppData\Local\amnesia\agentes\claude`,
			// el JSON de OpenCode lleva comillas, llaves y barras: va tal cual, sin citar para ninguna shell
			"OPENCODE_CONFIG_CONTENT": `{"plugin":["file:///C:/Users/ana/amnesia.js"],"mcp":{"amnesia":{"url":"http://127.0.0.1:9810/mcp-admin"}}}`,
		}
	}
	entorno := func(shell string) map[string]string {
		tr := &Trabajo{URLDaemon: "http://127.0.0.1:9810", Shell: shell, EnvAgentes: puente}
		m := map[string]string{}
		for _, kv := range tr.entornoShellAislado("sh-1") {
			k, v, _ := strings.Cut(kv, "=")
			m[k] = v
		}
		return m
	}
	pwsh := entorno(`C:\Program Files\PowerShell\7\pwsh.exe`)
	cmd := entorno(`C:\Windows\System32\cmd.exe`)
	powershell := entorno(`C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`)
	for _, otro := range []map[string]string{cmd, powershell} {
		if len(otro) != len(pwsh) {
			t.Fatalf("el entorno cambia con la shell: %v / %v", pwsh, otro)
		}
		for k, v := range pwsh {
			if otro[k] != v {
				t.Errorf("%s cambia con la shell: %q / %q", k, v, otro[k])
			}
		}
	}
	for k, v := range map[string]string{
		"AMNESIA_TERMINAL":        "sh-1",
		"AMNESIA_URL":             "http://127.0.0.1:9810",
		"CLAUDE_CODE_PLUGIN_DIRS": puente()["CLAUDE_CODE_PLUGIN_DIRS"],
		"OPENCODE_CONFIG_CONTENT": puente()["OPENCODE_CONFIG_CONTENT"],
	} {
		if pwsh[k] != v {
			t.Errorf("falta %s=%q (hay %q)", k, v, pwsh[k])
		}
	}
}

// Un segundo agente en el mismo shell (startup) o un /clear empieza de cero: el
// inicio de la terminal se olvida y los errores de antes no cuentan como nuevos.
// resume y compact lo conservan.
func TestContextoTerminalOlvidaElInicioEnStartupYClear(t *testing.T) {
	tr := &Trabajo{}
	antes := time.Date(2026, 10, 1, 9, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		fuente   string
		conserva bool
	}{{"startup", false}, {"clear", false}, {"resume", true}, {"compact", true}} {
		tr.inicioDe("sh-1", antes)
		tr.ContextoTerminal(PeticionContextoTerminal{Terminal: "sh-1", Fuente: c.fuente})
		_, sigue := tr.iniciosSesion.Load("sh-1")
		if sigue != c.conserva {
			t.Errorf("%s: el inicio sigue=%v, quiero %v", c.fuente, sigue, c.conserva)
		}
		tr.olvidarInicio("sh-1")
	}
}

// «claude» desde la Terminal general: una shell suelta (sh-) que escribe el comando,
// sin sesión ni hilo. Un agente fuera de la lista se rechaza sin abrir nada.
func TestAgenteSueltoAbreLaShellYEscribeElComando(t *testing.T) {
	t.Setenv("SHELL", "/bin/sh")
	// La shell es de login: con el HOME real, su perfil puede anteponer ~/.local/bin
	// al PATH y el claude de verdad taparía al falso.
	t.Setenv("HOME", t.TempDir())
	e := nuevoEntornoSesiones(t)
	bin, marca := t.TempDir(), filepath.Join(t.TempDir(), "marca")
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte("#!/bin/sh\nprintf %s \"$AMNESIA_TERMINAL\" > "+marca+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	info, err := e.tr.AbrirAgenteSuelto(t.TempDir(), "", "claude")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(info.ID, "sh-") {
		t.Fatalf("id = %q, quiero sh-…", info.ID)
	}
	var visto []byte
	for limite := time.Now().Add(10 * time.Second); time.Now().Before(limite); time.Sleep(50 * time.Millisecond) {
		if visto, _ = os.ReadFile(marca); len(visto) > 0 {
			break
		}
	}
	if string(visto) != info.ID {
		t.Fatalf("el agente no corrió en la shell: marca = %q", visto)
	}
	if len(e.tr.Sesiones.Listar()) != 0 {
		t.Fatal("abrió una sesión de amnesia")
	}
	antes := len(e.tr.Terminales.Listar())
	if _, err := e.tr.AbrirAgenteSuelto(t.TempDir(), "", "rm"); !errors.Is(err, ErrAgenteDesconocido) {
		t.Fatalf("err = %v, quiero ErrAgenteDesconocido", err)
	}
	if len(e.tr.Terminales.Listar()) != antes {
		t.Fatal("abrió una terminal con un agente desconocido")
	}
}

func TestLoginGitHubEscribeElComandoConElGHDelWorkspace(t *testing.T) {
	t.Setenv("SHELL", "/bin/sh")
	t.Setenv("HOME", t.TempDir())
	e := nuevoEntornoSesiones(t)
	bin, marca := t.TempDir(), filepath.Join(t.TempDir(), "marca")
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte("#!/bin/sh\nprintf '%s|%s' \"$GH_CONFIG_DIR\" \"$*\" > "+marca+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	cfgGH := t.TempDir()
	ws := e.ws
	ws.Identidad.GhConfigDir = cfgGH
	e.tr.UsarWorkspaces([]workspace.Workspace{ws})

	leer := func() string {
		var visto []byte
		for limite := time.Now().Add(10 * time.Second); time.Now().Before(limite); time.Sleep(50 * time.Millisecond) {
			if visto, _ = os.ReadFile(marca); len(visto) > 0 {
				break
			}
		}
		_ = os.Remove(marca)
		return string(visto)
	}
	if _, err := e.tr.AbrirLoginGitHub(ws.Nombre); err != nil {
		t.Fatal(err)
	}
	if got := leer(); got != cfgGH+"|auth login" {
		t.Fatalf("gh corrió como %q, quiero %q", got, cfgGH+"|auth login")
	}
	if _, err := e.tr.AbrirLoginGitHub(""); err != nil {
		t.Fatal(err)
	}
	if got := leer(); got != "|auth login" {
		t.Fatalf("sin workspace, gh debe usar su configuración por defecto: %q", got)
	}
	if _, err := e.tr.AbrirLoginGitHub("no-existe"); !errors.Is(err, ErrSinWorkspace) {
		t.Fatalf("err = %v, quiero ErrSinWorkspace", err)
	}
	t.Setenv("PATH", t.TempDir())
	if _, err := e.tr.AbrirLoginGitHub(""); !errors.Is(err, ErrSinGH) {
		t.Fatalf("err = %v, quiero ErrSinGH", err)
	}
}
