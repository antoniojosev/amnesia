package app

import (
	"reflect"
	"strings"
	"testing"

	"github.com/antoniojosev/amnesia/internal/shellq"
)

func conWindows(t *testing.T, v bool) {
	t.Helper()
	antes := shellq.Windows
	shellq.Windows = v
	t.Cleanup(func() { shellq.Windows = antes })
}

// Un daemon arrancado desde Git Bash hereda SHELL=/usr/bin/bash, una ruta de MSYS
// que CreateProcess no ejecuta: en Windows se ignora.
func TestShellDelEntornoEnWindows(t *testing.T) {
	existe := func(r string) bool { return r == `C:\Program Files\Git\bin\bash.exe` }
	for valor, quiero := range map[string]string{
		"/usr/bin/bash":                     "",
		"/usr/bin/bash.exe":                 "",
		"bash":                              "",
		`C:\Program Files\Git\bin\bash.exe`: `C:\Program Files\Git\bin\bash.exe`,
		`C:\no\existe\pwsh.exe`:             "",
		"":                                  "",
	} {
		if got := shellDelEntorno(valor, true, existe); got != quiero {
			t.Errorf("windows: SHELL=%q -> %q, quiero %q", valor, got, quiero)
		}
	}
	// Fuera de Windows vale tal cual.
	if got := shellDelEntorno("/usr/bin/zsh", false, existe); got != "/usr/bin/zsh" {
		t.Errorf("linux: %q", got)
	}
}

func TestEntornoShellIgnoraRutaMSYSEnWindows(t *testing.T) {
	conWindows(t, true)
	t.Setenv("SHELL", "/usr/bin/bash")
	if got := entornoShell(); got != "" {
		t.Fatalf("SHELL de MSYS en Windows debe ignorarse: %q", got)
	}
	conWindows(t, false)
	if got := entornoShell(); got != "/usr/bin/bash" {
		t.Fatalf("en Linux vale: %q", got)
	}
}

func TestNombreShell(t *testing.T) {
	for in, want := range map[string]string{
		"/bin/bash":                              "bash",
		`C:\Program Files\PowerShell\7\pwsh.exe`: "pwsh",
		`C:\WINDOWS\System32\cmd.EXE`:            "cmd",
		"zsh":                                    "zsh",
	} {
		if got := nombreShell(in); got != want {
			t.Errorf("nombreShell(%q) = %q, quiero %q", in, got, want)
		}
	}
}

// En Linux y macOS toda shell va con -l, como siempre (también pwsh, donde -l es -Login).
func TestArgsShellEnLinuxNoCambia(t *testing.T) {
	conWindows(t, false)
	for _, r := range []string{"/bin/bash", "/usr/bin/zsh", "/usr/bin/fish", "/usr/bin/pwsh", "bash"} {
		if got := argsShell(r); !reflect.DeepEqual(got, []string{"-l"}) {
			t.Errorf("argsShell(%q) = %v", r, got)
		}
	}
	if got := cmdShell("/bin/zsh"); !reflect.DeepEqual(got, []string{"/bin/zsh", "-l"}) {
		t.Errorf("cmdShell = %v", got)
	}
}

func TestArgsShellWindows(t *testing.T) {
	conWindows(t, true)
	casos := map[string][]string{
		`C:\Program Files\PowerShell\7\pwsh.exe`:                    {"-NoLogo"},
		`C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`: {"-NoLogo"},
		`C:\Windows\System32\cmd.exe`:                               nil,
		`C:\Program Files\Git\bin\bash.exe`:                         {"-l", "-i"},
		`C:\msys64\usr\bin\zsh.exe`:                                 {"-l"},
	}
	for r, want := range casos {
		if got := argsShell(r); !reflect.DeepEqual(got, want) {
			t.Errorf("argsShell(%q) = %v, quiero %v", r, got, want)
		}
	}
	// Una ruta con .exe cuenta como de Windows aunque el daemon no lo sea (p. ej. un perfil que llega de otro host).
	conWindows(t, false)
	if got := argsShell(`C:\Windows\System32\cmd.exe`); got != nil {
		t.Errorf("cmd.exe: %v", got)
	}
}

func dondeFalso(m map[string][]string) func(string) []string {
	return func(n string) []string { return m[n] }
}

func TestPerfilesWindows(t *testing.T) {
	existe := func(r string) bool { return r == `C:\Program Files\Git\bin\bash.exe` }
	donde := dondeFalso(map[string][]string{
		"pwsh":       {`C:\Program Files\PowerShell\7\pwsh.exe`},
		"powershell": {`C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`},
		"cmd":        {`C:\Windows\System32\cmd.exe`},
		"git":        {`C:\Program Files\Git\cmd\git.exe`},
	})
	ps := perfilesWindows(donde, existe, `C:\Program Files\PowerShell\7\pwsh.exe`)
	var nombres []string
	for _, p := range ps {
		nombres = append(nombres, p.Nombre)
	}
	if !reflect.DeepEqual(nombres, []string{"pwsh", "powershell", "cmd", "git-bash"}) {
		t.Fatalf("perfiles: %+v", ps)
	}
	if !ps[0].Defecto || ps[1].Defecto || ps[2].Defecto || ps[3].Defecto {
		t.Fatalf("solo pwsh es la predeterminada: %+v", ps)
	}
	if ps[3].Ruta != `C:\Program Files\Git\bin\bash.exe` {
		t.Fatalf("git bash: %q", ps[3].Ruta)
	}
	// Con cmd de predeterminada va primero, y sin pwsh ni git solo salen las que hay.
	ps = perfilesWindows(dondeFalso(map[string][]string{
		"powershell": {`C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`},
		"cmd":        {`C:\Windows\System32\cmd.exe`},
	}), existe, `C:\Windows\System32\cmd.exe`)
	if len(ps) != 2 || ps[0].Nombre != "cmd" || !ps[0].Defecto || ps[1].Defecto {
		t.Fatalf("sin pwsh: %+v", ps)
	}
}

func TestPerfilesWindowsSinNada(t *testing.T) {
	ps := perfilesWindows(dondeFalso(nil), func(string) bool { return false }, "")
	if len(ps) != 1 || ps[0].Nombre != "cmd" || !ps[0].Defecto {
		t.Fatalf("%+v", ps)
	}
}

// El bash.exe de WSL (System32) no es Git Bash: solo cuenta el que hay junto a git.
func TestGitBashNoEsElDeWSL(t *testing.T) {
	existe := func(r string) bool { return r == `C:\Windows\System32\bash.exe` }
	ps := perfilesWindows(dondeFalso(map[string][]string{
		"cmd":  {`C:\Windows\System32\cmd.exe`},
		"bash": {`C:\Windows\System32\bash.exe`},
		"git":  {`D:\Tools\Git\mingw64\bin\git.exe`},
	}), existe, "")
	for _, p := range ps {
		if p.Nombre == "git-bash" {
			t.Fatalf("no debe inventar Git Bash: %+v", ps)
		}
	}
	if got := bashDeGit(`D:\Tools\Git\mingw64\bin\git.exe`, func(r string) bool { return r == `D:\Tools\Git\bin\bash.exe` }); got != `D:\Tools\Git\bin\bash.exe` {
		t.Fatalf("mingw64\\bin: %q", got)
	}
	if got := bashDeGit(`C:\Git\cmd\git.exe`, func(r string) bool { return r == `C:\Git\bin\bash.exe` }); got != `C:\Git\bin\bash.exe` {
		t.Fatalf("cmd: %q", got)
	}
}

func TestEnvoltorioCmd(t *testing.T) {
	linea := envoltorioCmd([]string{"claude", "--settings", `C:\Users\ana\s.json`, "--append-system-prompt", "hola \"mundo\" & más\nlínea 2"},
		`C:\Users\ana\AppData\Local\amnesia\amnesia.exe`, "http://127.0.0.1:9810", "abc-123", true, `C:\Program Files\PowerShell\7\pwsh.exe`)
	for _, quiero := range []string{
		`set "AMNESIA_MANAGED=1"&& claude --settings C:\Users\ana\s.json`,
		// el texto del agente: comillas escapadas con ^, el & escapado y el salto de línea convertido en espacio
		`--append-system-prompt ^"hola \^"mundo\^" ^& más línea 2^"`,
		` & set "c=!ERRORLEVEL!" & set "AMNESIA_MANAGED=" & `,
		`hook output --url http://127.0.0.1:9810 --session abc-123 --code !c! >NUL 2>&1`,
		`echo [amnesia] la sesion del agente termino ^(codigo !c!^). Esta terminal sigue abierta.`,
		// la shell final con espacios en la ruta: comillas dobles reales (sin ^)
		`& "C:\Program Files\PowerShell\7\pwsh.exe" -NoLogo`,
	} {
		if !strings.Contains(linea, quiero) {
			t.Errorf("falta %q en:\n%s", quiero, linea)
		}
	}
	if strings.Contains(linea, "\n") {
		t.Errorf("una línea de cmd no admite saltos de línea:\n%s", linea)
	}
	// El binario del aviso y el del agente en rutas con espacio (el perfil de «Ana María»):
	// van entre comillas dobles reales, no con ^": con ^" cmd corta el nombre en el espacio.
	l3 := envoltorioCmd([]string{`C:\Program Files\nodejs\claude.cmd`, "--x"}, `C:\Users\Ana María\AppData\Local\amnesia\amnesia.exe`, "http://127.0.0.1:9810", "s", true, `C:\Program Files\Git\bin\bash.exe`)
	for _, quiero := range []string{
		`&& "C:\Program Files\nodejs\claude.cmd" --x & `,
		` & "C:\Users\Ana María\AppData\Local\amnesia\amnesia.exe" hook output --url http://127.0.0.1:9810 --session s --code !c! >NUL 2>&1`,
		`& "C:\Program Files\Git\bin\bash.exe" -l -i`,
	} {
		if !strings.Contains(l3, quiero) {
			t.Errorf("falta %q en:\n%s", quiero, l3)
		}
	}
	if strings.Contains(l3, `^"`) {
		t.Errorf("ningún programa con espacios debe citarse con ^\":\n%s", l3)
	}
	// Sin marca de agente gestionado (OpenCode): ni se pone ni se quita.
	l2 := envoltorioCmd([]string{"opencode"}, "amnesia", "http://x", "s", false, "cmd.exe")
	if strings.Contains(l2, "AMNESIA_MANAGED") {
		t.Errorf("no debe tocar AMNESIA_MANAGED:\n%s", l2)
	}
}

// El ^ se escribe según el token se relea o no en la expansión retardada: los
// argumentos del agente (sin !) llevan ^^; los del aviso de salida (que lleva !c!)
// llevan ^^^^; pero el binario del aviso es el token del comando, que no se relee
// por el !c! de sus argumentos: lleva ^^ (comprobado en un cmd.exe real).
func TestEnvoltorioCmdCaretPorComando(t *testing.T) {
	linea := envoltorioCmd([]string{"claude", "--add-dir", `C:\a^b`}, `C:\x^y\amnesia.exe`, "http://x", "s", false, "cmd.exe")
	for _, quiero := range []string{
		`claude --add-dir C:\a^^b & `,
		`C:\x^^y\amnesia.exe hook output`,
	} {
		if !strings.Contains(linea, quiero) {
			t.Errorf("falta %q en:\n%s", quiero, linea)
		}
	}
	// Un ! en un argumento del agente hace que ese comando lea los ^ dos veces.
	linea = envoltorioCmd([]string{"claude", "dice!", `C:\a^b`}, "amnesia", "http://x", "s", false, "cmd.exe")
	if !strings.Contains(linea, `claude dice^^! C:\a^^^^b & `) {
		t.Errorf("con !:\n%s", linea)
	}
	// El programa del agente es un token de comando: un ! en un argumento no lo hace
	// releer, así que su ^ lleva ^^ aunque los argumentos lleven ^^^^.
	linea = envoltorioCmd([]string{`C:\a^b\claude.exe`, "dice!", `C:\c^d`}, "amnesia", "http://x", "s", false, "cmd.exe")
	if !strings.Contains(linea, `C:\a^^b\claude.exe dice^^! C:\c^^^^d & `) {
		t.Errorf("programa del agente con ^ y argumento con !:\n%s", linea)
	}
	// Los argumentos del aviso (url, sesión) siempre se releen por el !c!.
	linea = envoltorioCmd([]string{"claude"}, `C:\x^y\amnesia.exe`, "http://a^b", "s^1", false, "cmd.exe")
	if !strings.Contains(linea, `C:\x^^y\amnesia.exe hook output --url http://a^^^^b --session s^^^^1 --code !c!`) {
		t.Errorf("argumentos del aviso con ^:\n%s", linea)
	}
}

func TestComandoAgenteSegunSistema(t *testing.T) {
	tr := &Trabajo{Binario: `C:\amnesia\amnesia.exe`, URLDaemon: "http://127.0.0.1:9810", Shell: `C:\Windows\System32\cmd.exe`}
	conWindows(t, true)
	argv, linea := tr.comandoAgente([]string{"claude", "--session-id", "s1"}, "s1", true)
	if !reflect.DeepEqual(argv, []string{"cmd.exe"}) || !strings.HasPrefix(linea, `cmd.exe /S /V:ON /C "set "AMNESIA_MANAGED=1"&& claude`) || !strings.HasSuffix(linea, `"`) {
		t.Fatalf("windows: %v %q", argv, linea)
	}
	conWindows(t, false)
	argv, linea = tr.comandoAgente([]string{"claude", "--session-id", "s1"}, "s1", true)
	if len(argv) != 3 || argv[0] != "bash" || argv[1] != "-c" || linea != "" || !strings.Contains(argv[2], "AMNESIA_MANAGED=1 'claude'") {
		t.Fatalf("linux: %v %q", argv, linea)
	}
}
