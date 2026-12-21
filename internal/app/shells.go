package app

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/antoniojosev/amnesia/internal/shellq"
)

// entornoShell es la shell que dice el entorno del daemon ($SHELL). Windows no la
// define, salvo en un daemon arrancado desde Git Bash, que hereda una ruta de MSYS
// (/usr/bin/bash) que CreateProcess no puede ejecutar: allí solo vale si es una ruta
// de Windows que existe; si no, queda vacía y se elige por lo que haya instalado.
func entornoShell() string {
	return shellDelEntorno(os.Getenv("SHELL"), shellq.Windows, existeArchivo)
}

// shellDelEntorno filtra el valor de $SHELL: en un sistema que no es Windows vale
// tal cual; en Windows solo una ruta con letra de unidad o .exe que exista.
func shellDelEntorno(valor string, windows bool, existe func(string) bool) string {
	if valor == "" || !windows {
		return valor
	}
	unidad := len(valor) >= 3 && valor[1] == ':' && (valor[2] == '\\' || valor[2] == '/')
	if (unidad || strings.HasSuffix(strings.ToLower(valor), ".exe")) && existe(valor) {
		return valor
	}
	return ""
}

// nombreShell es el nombre de una shell por su ruta: minúsculas y sin .exe, con
// barras de Linux o de Windows (la ruta puede venir de otro sistema).
func nombreShell(ruta string) string {
	if i := strings.LastIndexAny(ruta, `/\`); i >= 0 {
		ruta = ruta[i+1:]
	}
	ruta = strings.ToLower(ruta)
	return strings.TrimSuffix(ruta, ".exe")
}

// argsShell son los argumentos con los que se abre la shell ruta como terminal
// interactiva: -l (de inicio de sesión) para bash, zsh y compañía, -NoLogo para
// PowerShell, ninguno para cmd. bash.exe (Git Bash) además va con -i, porque bajo
// ConPTY no siempre se reconoce a sí mismo como interactivo.
func argsShell(ruta string) []string {
	// En Linux y macOS todo va con -l, también pwsh (donde -l es -Login): solo las
	// rutas de Windows (.exe) o un daemon que corre en Windows usan los argumentos de allí.
	deWindows := shellq.Windows || strings.HasSuffix(strings.ToLower(ruta), ".exe")
	switch n := nombreShell(ruta); {
	case !deWindows:
	case n == "pwsh" || n == "powershell":
		return []string{"-NoLogo"}
	case n == "cmd":
		return nil
	case n == "bash":
		return []string{"-l", "-i"}
	}
	return []string{"-l"}
}

// cmdShell es el comando completo (programa y argumentos) para abrir la shell ruta.
func cmdShell(ruta string) []string { return append([]string{ruta}, argsShell(ruta)...) }

// dondeWindows halla un programa con where.exe y devuelve todas las rutas que
// encuentra, en orden de PATH. Sin where.exe (otro sistema) o sin resultado,
// devuelve nil.
func dondeWindows(nombre string) []string {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	salida, err := exec.CommandContext(ctx, "where.exe", nombre).Output()
	if err != nil {
		return nil
	}
	var rutas []string
	for _, l := range strings.Split(string(salida), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			rutas = append(rutas, l)
		}
	}
	return rutas
}

func existeArchivo(ruta string) bool {
	st, err := os.Stat(ruta)
	return err == nil && !st.IsDir()
}

// perfilesWindows arma los perfiles de shell de Windows. donde halla un programa
// (where.exe) y existe dice si un archivo existe. Git Bash no se busca por
// «bash» (where.exe devolvería el bash.exe de WSL en System32): se deriva de la
// carpeta de instalación de Git, que es la que contiene git.exe y bin\bash.exe.
// defecto es la ruta de la shell predeterminada.
func perfilesWindows(donde func(string) []string, existe func(string) bool, defecto string) []PerfilShell {
	var out []PerfilShell
	vistas := map[string]bool{}
	agregar := func(nombre, ruta string) {
		if ruta == "" || vistas[strings.ToLower(ruta)] {
			return
		}
		vistas[strings.ToLower(ruta)] = true
		esDefecto := strings.EqualFold(ruta, defecto) || (nombre != "git-bash" && nombre == nombreShell(defecto))
		out = append(out, PerfilShell{Nombre: nombre, Ruta: ruta, Defecto: esDefecto})
	}
	for _, n := range []string{"pwsh", "powershell", "cmd"} {
		if r := donde(n); len(r) > 0 {
			agregar(n, r[0])
		}
	}
	for _, g := range donde("git") {
		if b := bashDeGit(g, existe); b != "" {
			agregar("git-bash", b)
			break
		}
	}
	if len(out) == 0 {
		out = append(out, PerfilShell{Nombre: "cmd", Ruta: "cmd.exe", Defecto: true})
	}
	// La predeterminada primero; si ninguna lo es, la primera.
	hay := false
	for i, p := range out {
		if p.Defecto {
			hay = true
			if i > 0 {
				out = append([]PerfilShell{p}, append(out[:i:i], out[i+1:]...)...)
			}
			break
		}
	}
	if !hay {
		out[0].Defecto = true
	}
	return out
}

// bashDeGit deduce la ruta de bash.exe de Git para Windows a partir de la de
// git.exe (…\Git\cmd\git.exe, …\Git\bin\git.exe o …\Git\mingw64\bin\git.exe).
func bashDeGit(git string, existe func(string) bool) string {
	d := strings.ReplaceAll(git, "/", `\`)
	for range 4 {
		i := strings.LastIndex(d, `\`)
		if i <= 0 {
			return ""
		}
		d = d[:i]
		if c := d + `\bin\bash.exe`; existe(c) {
			return c
		}
	}
	return ""
}
