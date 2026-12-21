// Package shellq cita texto para pasárselo a una shell: comillas simples para
// las shells POSIX (bash, zsh) y, en Windows, comillas dobles y el escape de
// cmd.exe. Es texto puro: las dos formas se generan (y se prueban) en cualquier sistema.
package shellq

import (
	"runtime"
	"strings"
)

// Windows dice si el sistema en que corre el daemon es Windows. Es una variable
// para que las pruebas puedan comprobar las dos formas sin cambiar de sistema.
var Windows = runtime.GOOS == "windows"

// Posix cita s con comillas simples, para bash y zsh.
func Posix(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// Ruta cita la ruta de un ejecutable para un comando que ejecuta una shell que no
// se conoce (el «command» de un hook de Claude): comillas simples en Linux y
// macOS, comillas dobles en Windows, que valen en cmd y en Git Bash (una ruta de
// Windows no puede llevar comillas dobles).
func Ruta(s string) string {
	if Windows {
		return `"` + strings.ReplaceAll(s, `"`, "") + `"`
	}
	return Posix(s)
}

// metaCmd son los caracteres que cmd.exe interpreta en una línea: se escapan con ^.
const metaCmd = "()!^\"<>&|"

// CmdComando cita los argumentos de UN comando de una línea que ejecuta
// `cmd.exe /S /V:ON /C "…"` (lo que queda entre dos `&`). Primero se cita cada uno
// para el programa que lo recibe (las reglas de CommandLineToArgvW: comillas dobles
// y barras invertidas delante de comillas) y después cada carácter que cmd.exe
// interpretaría se antepone con ^ (el % se escribe %^), también las comillas, de modo
// que cmd nunca entra en «modo comillas» y no ve operadores dentro del texto (salvo el
// programa con espacios, que va entre comillas reales: ver más abajo). Los
// saltos de línea no caben en una línea de cmd y se convierten en espacios.
//
// El ^ y el ! dependen de la expansión retardada (/V:ON): cmd quita los ^ en la fase
// de caracteres especiales y, solo si hay un !, los vuelve a procesar al expandir. Esa
// segunda lectura no es por línea sino por token, y el token del comando (args[0]) va
// aparte de los argumentos (comprobado en un cmd.exe real):
//
//   - los argumentos (args[1:]) se releen todos si alguno de ellos lleva un ! (o si
//     retardada es true, que indica al llamador que añade por su cuenta un !…! entre los
//     argumentos de este comando, como el !c! de un código de salida);
//   - el token del comando se relee solo si lleva él mismo un !: un ! en un argumento no
//     lo toca, y el suyo no hace releer los argumentos.
//
// Por eso un ! lleva siempre ^^ delante (se escribe ^^!) y un ^ lleva ^^ en un token
// de una sola lectura (a^b se escribe a^^b) y ^^^^ en uno de dos (a^^^^b). Una ruta
// con ^ como comando de un aviso `ruta … !c!` se cita con una sola lectura, mientras
// que los mismos ^ en sus argumentos van con dos. No se sabe de cada redirección
// (>fichero) más que lo que dice la regla por token: el llamador no las construye con
// ^ ni !.
//
// El token del comando con espacios (`C:\Program Files\…\pwsh.exe`, el perfil
// `C:\Users\Ana María\…`) es la excepción al «nunca comillas»: va entre comillas dobles
// reales, sin ^ (comprobado en un cmd.exe real). Con ^" cmd no entra en «modo comillas» y
// el espacio corta el nombre del programa («'"C:\…\a' no se reconoce como un comando»);
// y una ruta de Windows no puede llevar ", así que las que hubiera se descartan. Dentro de
// las comillas cmd deja literales los operadores y el ^, y solo hay que tratar dos cosas:
// el ! (se escribe ^!, y entonces el ^ propio se duplica, porque la expansión retardada
// relee el token) y el % (se saca de las comillas, "^%", para que cmd no lo expanda).
func CmdComando(retardada bool, args ...string) []string {
	limpios := make([]string, len(args))
	for i, a := range args {
		limpios[i] = strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ").Replace(a)
		if i > 0 && strings.Contains(limpios[i], "!") {
			retardada = true
		}
	}
	out := make([]string, len(args))
	for i, a := range limpios {
		// El token del comando se relee solo por un ! propio; los argumentos, por
		// cualquier ! de los argumentos o el !…! del llamador.
		relee := retardada
		if i == 0 {
			a = strings.ReplaceAll(a, `"`, "")
			if a == "" || strings.ContainsAny(a, " \t\v") {
				out[i] = comillasCmd(a)
				continue
			}
			relee = strings.Contains(a, "!")
		}
		out[i] = escaparCmd(argv(a), relee)
	}
	return out
}

// comillasCmd cita el programa de un comando de cmd.exe con comillas dobles reales
// (la ruta no lleva comillas): ver CmdComando.
func comillasCmd(s string) string {
	relee := strings.Contains(s, "!")
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch {
		case r == '%':
			b.WriteString(`"^%"`)
		case r == '!':
			b.WriteString("^!")
		case r == '^' && relee:
			b.WriteString("^^")
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// escaparCmd antepone ^ a lo que cmd interpreta en q; retardada dice si el comando
// pasa por la expansión retardada (segunda lectura de los ^).
func escaparCmd(q string, retardada bool) string {
	var b strings.Builder
	for _, r := range q {
		if r == '%' {
			// %^ evita que cmd expanda %VAR% (no hay variable llamada ^VAR) y el ^ se
			// quita después, así que el programa recibe el % tal cual.
			b.WriteString("%^")
			continue
		}
		if strings.ContainsRune(metaCmd, r) {
			b.WriteByte('^')
			switch {
			case r == '!':
				b.WriteByte('^')
			case r == '^' && retardada:
				b.WriteString("^^")
			}
		}
		b.WriteRune(r)
	}
	return b.String()
}

// argv cita s según CommandLineToArgvW: sin comillas si no hace falta, con comillas
// dobles si lleva espacios, tabuladores o comillas (o está vacío).
func argv(s string) string {
	if s != "" && !strings.ContainsAny(s, " \t\v\"") {
		return s
	}
	var b strings.Builder
	b.WriteByte('"')
	barras := 0
	for _, r := range s {
		switch r {
		case '\\':
			barras++
			b.WriteByte('\\')
		case '"':
			b.WriteString(strings.Repeat(`\`, barras+1))
			b.WriteByte('"')
			barras = 0
		default:
			barras = 0
			b.WriteRune(r)
		}
	}
	b.WriteString(strings.Repeat(`\`, barras)) // las barras finales se duplican antes de la comilla de cierre
	b.WriteByte('"')
	return b.String()
}
