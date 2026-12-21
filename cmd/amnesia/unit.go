package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// generarUnit produce el unit de usuario de systemd. Si home es distinto del
// defecto se fija AMNESIA_HOME en el entorno del servicio. Copia también la
// distro WSL y el PATH Linux de quien lo genera: el gestor de usuario de systemd
// no los tiene, y sin ellos no hay "despertar" ni se encuentra `claude`.
func generarUnit(binario, home, homeDefecto string, env map[string]string) string {
	var b strings.Builder
	b.WriteString("[Unit]\nDescription=amnesia: daemon de tarjetas y workspaces\nAfter=network.target\n\n")
	b.WriteString("[Service]\nType=simple\n")
	fmt.Fprintf(&b, "ExecStart=%s serve\n", binario)
	if home != homeDefecto {
		fmt.Fprintf(&b, "Environment=AMNESIA_HOME=%s\n", home)
	}
	if d := env["WSL_DISTRO_NAME"]; d != "" {
		fmt.Fprintf(&b, "Environment=\"WSL_DISTRO_NAME=%s\"\n", d)
	}
	if p := pathLinux(env["PATH"]); p != "" {
		fmt.Fprintf(&b, "Environment=\"PATH=%s\"\n", p)
	}
	b.WriteString("Restart=on-failure\nRestartSec=2\nKillMode=mixed\n\n")
	b.WriteString("[Install]\nWantedBy=default.target\n")
	return b.String()
}

// pathLinux quita del PATH las rutas de Windows (/mnt/<letra>/…): bajo systemd no
// hay interop y traen espacios.
func pathLinux(p string) string {
	var out []string
	for _, d := range strings.Split(p, ":") {
		if d == "" || strings.HasPrefix(d, "/mnt/") || strings.ContainsAny(d, " \"\\%$") {
			continue
		}
		// fnm pone node (y un claude instalado con npm) en un dir por shell que
		// desaparece; el alias "default" es la ruta estable equivalente.
		if i := strings.Index(d, "/fnm_multishells/"); i >= 0 {
			if fnm := fnmDefault(); fnm != "" {
				d = fnm
			} else {
				continue
			}
		}
		out = append(out, d)
	}
	return strings.Join(out, ":")
}

// fnmDefault devuelve el bin del alias default de fnm si existe.
var fnmDefault = func() string {
	dir := os.Getenv("FNM_DIR")
	if dir == "" {
		h, err := os.UserHomeDir()
		if err != nil {
			return ""
		}
		dir = filepath.Join(h, ".local", "share", "fnm")
	}
	bin := filepath.Join(dir, "aliases", "default", "bin")
	if st, err := os.Stat(bin); err != nil || !st.IsDir() {
		return ""
	}
	return bin
}
