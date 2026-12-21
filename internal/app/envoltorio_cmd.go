package app

import (
	"strings"

	"github.com/antoniojosev/amnesia/internal/shellq"
)

// comandoAgente dice cómo se abre la terminal de un agente que lanza amnesia: el
// programa con sus argumentos y, en Windows, la línea de comandos completa tal
// cual debe llegar a CreateProcess (Go reescribiría las comillas de un argumento
// para cmd.exe, que las entiende de otra manera). En Linux y macOS es `bash -c`
// con el envoltorio POSIX; en Windows, `cmd.exe /S /V:ON /C "…"` con el de cmd.
func (t *Trabajo) comandoAgente(cmd []string, sesion string, gestionada bool) (argv []string, linea string) {
	if shellq.Windows {
		return []string{"cmd.exe"}, `cmd.exe /S /V:ON /C "` + envoltorioCmd(cmd, t.Binario, t.URLDaemon, sesion, gestionada, t.shell()[0]) + `"`
	}
	return []string{"bash", "-c", envoltorioAgente(cmd, t.Binario, t.URLDaemon, sesion, gestionada)}, ""
}

// envoltorioCmd es envoltorioAgente para cmd.exe: corre el agente y, al salir,
// avisa al daemon con su código y deja una shell abierta (la terminal de la
// tarjeta no se cierra cuando el agente acaba). Va para `cmd /S /V:ON /C`: /S hace
// que se quiten solo las comillas de fuera y /V:ON deja leer el código de salida
// (!c!) después de que el agente corrió, no al leer la línea. La marca de agente
// gestionado se pone y se quita alrededor del agente para que no pase a la shell
// final (en bash va solo en el proceso del agente). Los textos van en ASCII: la
// consola de cmd no es UTF-8 por defecto.
func envoltorioCmd(cmd []string, binario, url, sesion string, gestionada bool, shell string) string {
	// Cada comando de la línea (entre &) cita sus ^ por token (ver shellq.CmdComando):
	// los argumentos se releen si alguno lleva un !, y el aviso de salida siempre
	// los lleva (!c!); pero el binario del aviso es el token del comando y solo se
	// relee si su propia ruta lleva un !, así que un ^ en ella se cita con una lectura.
	partes := shellq.CmdComando(false, cmd...)
	aviso := shellq.CmdComando(true, binario, url, sesion)
	final := shellq.CmdComando(false, append([]string{shell}, argsShell(shell)...)...)
	var b strings.Builder
	if gestionada {
		b.WriteString(`set "AMNESIA_MANAGED=1"&& `)
	}
	b.WriteString(strings.Join(partes, " "))
	b.WriteString(` & set "c=!ERRORLEVEL!"`)
	if gestionada {
		b.WriteString(` & set "AMNESIA_MANAGED="`)
	}
	b.WriteString(` & ` + aviso[0] + ` hook output --url ` + aviso[1] + ` --session ` + aviso[2] + ` --code !c! >NUL 2>&1`)
	b.WriteString(` & echo. & echo [amnesia] la sesion del agente termino ^(codigo !c!^). Esta terminal sigue abierta.`)
	b.WriteString(` & ` + strings.Join(final, " "))
	return b.String()
}
