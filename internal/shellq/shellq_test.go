package shellq

import "testing"

func TestPosix(t *testing.T) {
	if got := Posix("it's"); got != `'it'\''s'` {
		t.Fatalf("%q", got)
	}
}

func TestRutaSegunSistema(t *testing.T) {
	antes := Windows
	defer func() { Windows = antes }()
	Windows = false
	if got := Ruta("/usr/bin/amnesia"); got != "'/usr/bin/amnesia'" {
		t.Fatalf("posix: %q", got)
	}
	Windows = true
	if got := Ruta(`C:\Users\ana\AppData\Local\amnesia\amnesia.exe`); got != `"C:\Users\ana\AppData\Local\amnesia\amnesia.exe"` {
		t.Fatalf("windows: %q", got)
	}
}

// arg cita s como un argumento (no el programa) de un comando sin !… del llamador.
func arg(s string) string { return CmdComando(false, "x", s)[1] }

func TestCmdArgumentos(t *testing.T) {
	casos := []struct{ in, want string }{
		{"claude", "claude"},
		{"", `^"^"`},
		{"con espacio", `^"con espacio^"`},
		{`dice "hola"`, `^"dice \^"hola\^"^"`},
		{`C:\Program Files\x\`, `^"C:\Program Files\x\\^"`},
		{"a&b|c<d>e", "a^&b^|c^<d^>e"},
		{"(x)", "^(x^)"},
		{"100%", "100%^"},
		{"%PATH%", "%^PATH%^"},
		{"hola!", "hola^^!"},
		{"a^b", "a^^b"},
		{`C:\a^b`, `C:\a^^b`},
		{"a^b!", "a^^^^b^^!"},
		{"linea 1\nlinea 2", `^"linea 1 linea 2^"`},
		{"un\r\ndos", `^"un dos^"`},
	}
	for _, c := range casos {
		if got := arg(c.in); got != c.want {
			t.Errorf("arg(%q) = %q, quiero %q", c.in, got, c.want)
		}
	}
}

// Las comillas nunca quedan sin escapar: cmd no debe entrar en «modo comillas».
func TestCmdArgumentosNoDejanComillasSueltas(t *testing.T) {
	for _, s := range []string{`a"b`, `"x" & calc`, "\" | echo hola", `\"`} {
		q := arg(s)
		for i := 0; i < len(q); i++ {
			if q[i] == '"' && (i == 0 || q[i-1] != '^') {
				t.Errorf("arg(%q) = %q: comilla sin ^ en %d", s, q, i)
			}
		}
	}
}

// El ^ se escribe distinto según el token se relea o no en la expansión retardada
// (cmd solo vuelve a procesar los ^ si hay un !), y el token del comando va aparte
// de los argumentos: lo comprobado en un cmd.exe real (TestConPTYCaretEnArgumentos).
func TestCmdComandoCaretSegunExpansionRetardada(t *testing.T) {
	// Sin ! en ningún argumento: ^ -> ^^ (una sola lectura).
	if got := CmdComando(false, "claude", `C:\a^b`); got[0] != "claude" || got[1] != `C:\a^^b` {
		t.Fatalf("sin !: %q", got)
	}
	// Un ! en un argumento: todos los argumentos se leen dos veces, pero el token del
	// comando no (su ^ sigue con una sola lectura).
	if got := CmdComando(false, `C:\a^b`, `C:\c^d`, "hola!"); got[0] != `C:\a^^b` || got[1] != `C:\c^^^^d` || got[2] != "hola^^!" {
		t.Fatalf("con ! en un argumento: %q", got)
	}
	// El llamador añade un !…! propio entre los argumentos: se releen los argumentos,
	// no el comando.
	if got := CmdComando(true, `C:\a^b`, `x^y`); got[0] != `C:\a^^b` || got[1] != `x^^^^y` {
		t.Fatalf("retardada: %q", got)
	}
	// El comando con un ! propio sí se relee (^^^^), pero eso no hace releer los
	// argumentos.
	if got := CmdComando(false, `C:\a!b^c\p.exe`, `x^y`); got[0] != `C:\a^^!b^^^^c\p.exe` || got[1] != `x^^y` {
		t.Fatalf("! en el comando: %q", got)
	}
	// Un comando no contagia a otro.
	_ = CmdComando(false, "x", "y!")
	if got := CmdComando(false, "a^b"); got[0] != "a^^b" {
		t.Fatalf("contagio: %q", got)
	}
}

// El token del comando (el programa) con espacios va entre comillas dobles reales,
// sin ^: cmd entra en «modo comillas» y el espacio no corta el nombre (comprobado en
// un cmd.exe real, ver TestCmdComandoEnUnCmdReal). Una ruta de Windows no lleva ", así
// que las comillas que hubiera se descartan. Dentro de las comillas el ^ y los
// operadores son literales: solo cuentan el ! (^! ) y el % (se saca de las comillas).
func TestCmdComandoProgramaConEspacios(t *testing.T) {
	casos := []struct{ in, want string }{
		{`C:\Program Files\PowerShell\7\pwsh.exe`, `"C:\Program Files\PowerShell\7\pwsh.exe"`},
		{`C:\Users\Ana María\amnesia.exe`, `"C:\Users\Ana María\amnesia.exe"`},
		{"C:\\a\tb\\x.exe", "\"C:\\a\tb\\x.exe\""},
		// dentro de las comillas los operadores y el ^ son literales (una sola lectura)
		{`C:\a b^c\x.exe`, `"C:\a b^c\x.exe"`},
		{`C:\a b&(c)\x.exe`, `"C:\a b&(c)\x.exe"`},
		// un ! propio hace releer la línea: ^! y el ^ se duplica
		{`C:\a b!c\x.exe`, `"C:\a b^!c\x.exe"`},
		{`C:\a b^c!d\x.exe`, `"C:\a b^^c^!d\x.exe"`},
		// el % sale de las comillas escapado: "^%" (cmd lo ve fuera de ellas)
		{`C:\a b\50%\x.exe`, `"C:\a b\50"^%"\x.exe"`},
		{`C:\a b%PATH%\x.exe`, `"C:\a b"^%"PATH"^%"\x.exe"`},
		// comillas: se descartan; saltos de línea: espacios
		{`C:\a "b\x.exe`, `"C:\a b\x.exe"`},
		{"C:\\a\nb\\x.exe", `"C:\a b\x.exe"`},
		// sin espacios: sin comillas y con ^ delante de lo que cmd interpreta
		{`C:\a^b\x.exe`, `C:\a^^b\x.exe`},
		{`C:\ab\x.exe`, `C:\ab\x.exe`},
	}
	for _, c := range casos {
		if got := CmdComando(false, c.in, "arg")[0]; got != c.want {
			t.Errorf("CmdComando(%q)[0] = %q, quiero %q", c.in, got, c.want)
		}
	}
	// Los argumentos no cambian por ello: con espacios siguen con ^".
	if got := CmdComando(false, `C:\a b\x.exe`, "con espacio"); got[1] != `^"con espacio^"` {
		t.Fatalf("argumento: %q", got)
	}
}
