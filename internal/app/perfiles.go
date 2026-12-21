package app

import (
	"bufio"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// ErrShellDesconocida: la shell pedida no está entre los perfiles del host.
var ErrShellDesconocida = errors.New("esa shell no está disponible en este host")

// PerfilShell es una shell que la Terminal general puede abrir.
type PerfilShell struct {
	Nombre  string `json:"nombre"` // zsh, bash…
	Ruta    string `json:"ruta"`
	Defecto bool   `json:"defecto"`
}

// noPerfil son entradas de /etc/shells que no son shells interactivas útiles
// (sh y dash son POSIX mínimas: en Ubuntu sh es dash).
var noPerfil = map[string]bool{"sh": true, "dash": true, "rbash": true, "tmux": true, "screen": true, "git-shell": true, "nologin": true, "false": true}

// Perfiles son las shells que ofrece este host. En Linux y macOS salen de
// /etc/shells (una por nombre, la primera ruta que exista); en Windows, de
// PowerShell, pwsh, cmd y Git Bash, que se buscan con where.exe. Marca como
// predeterminada la de los shells extra ($SHELL o bash; en Windows pwsh,
// PowerShell o cmd).
func (t *Trabajo) Perfiles() []PerfilShell { return perfilesSO(t.shell()[0]) }

func perfilesDe(archivo, defecto string) []PerfilShell {
	var out []PerfilShell
	vistos := map[string]bool{}
	if f, err := os.Open(archivo); err == nil {
		defer f.Close()
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			ruta := strings.TrimSpace(sc.Text())
			nombre := filepath.Base(ruta)
			if ruta == "" || strings.HasPrefix(ruta, "#") || vistos[nombre] || noPerfil[nombre] {
				continue
			}
			if st, err := os.Stat(ruta); err != nil || st.IsDir() || st.Mode()&0o111 == 0 {
				continue
			}
			vistos[nombre] = true
			out = append(out, PerfilShell{Nombre: nombre, Ruta: ruta, Defecto: nombre == defecto})
		}
	}
	if len(out) == 0 {
		out = append(out, PerfilShell{Nombre: "bash", Ruta: "bash", Defecto: true})
	}
	// La predeterminada primero; el resto en el orden de /etc/shells.
	for i, p := range out {
		if p.Defecto && i > 0 {
			out = append([]PerfilShell{p}, append(out[:i:i], out[i+1:]...)...)
			break
		}
	}
	return out
}

// rutaShell valida un nombre de shell contra los perfiles ("" = la predeterminada).
func (t *Trabajo) rutaShell(nombre string) (string, error) {
	if nombre == "" {
		return t.shell()[0], nil
	}
	for _, p := range t.Perfiles() {
		if p.Nombre == nombre {
			return p.Ruta, nil
		}
	}
	return "", ErrShellDesconocida
}
