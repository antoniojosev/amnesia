// Package aislamiento revisa lo que, en el sistema donde corre un daemon, deja
// que un proceso de este usuario (un agente, un script de npm…) alcance más de lo
// que amnesia separa: el grupo docker (equivale a root), sudo, un home que otros
// leen, el daemon expuesto en la red o la API sin credencial.
//
// Solo mira; no cambia nada ni ejecuta sudo. Lo que no se puede saber en un
// sistema (Windows, macOS sin /etc/group…) no sale como problema.
package aislamiento

import (
	"os"
	"os/user"
	"runtime"
)

// Nivel de un hallazgo.
const (
	Riesgo = "riesgo" // rompe la separación entre entornos
	Aviso  = "aviso"  // conviene saberlo
)

// Hallazgo es algo que conviene revisar.
type Hallazgo struct {
	Clave   string `json:"clave"`
	Nivel   string `json:"nivel"`
	Texto   string `json:"texto"`
	Arreglo string `json:"arreglo,omitempty"`
}

// Datos son las entradas de la revisión que no salen del sistema.
type Datos struct {
	AuthPermisivo bool
	PermiteRed    bool
	// Home de la persona (vacío = el de os.UserHomeDir).
	Home string
	// Grupos del usuario (nil = preguntarle al sistema). Para pruebas.
	Grupos []string
	// GOOS (vacío = runtime.GOOS). Para pruebas.
	GOOS string
}

// Revisar devuelve los hallazgos, los de riesgo primero.
func Revisar(d Datos) []Hallazgo {
	goos := d.GOOS
	if goos == "" {
		goos = runtime.GOOS
	}
	var out []Hallazgo
	if d.AuthPermisivo {
		out = append(out, Hallazgo{Clave: "auth", Nivel: Riesgo,
			Texto:   "La API acepta peticiones sin credencial (auth: permissive): cualquier proceso de este equipo puede manejar este daemon.",
			Arreglo: "Pon auth: enforce en config.yaml cuando el log ya no muestre clientes sin credencial."})
	}
	if d.PermiteRed {
		out = append(out, Hallazgo{Clave: "red", Nivel: Aviso,
			Texto:   "El daemon escucha en la red (allow_network). Pide credencial, pero va por HTTP sin cifrar.",
			Arreglo: "Úsalo solo en una red de confianza o detrás de un túnel (ssh, VPN de malla)."})
	}
	if goos == "windows" {
		return out
	}
	grupos := d.Grupos
	if grupos == nil {
		grupos = gruposDelUsuario()
	}
	tiene := func(g string) bool {
		for _, x := range grupos {
			if x == g {
				return true
			}
		}
		return false
	}
	if tiene("docker") {
		out = append(out, Hallazgo{Clave: "docker", Nivel: Riesgo,
			Texto:   "Este usuario está en el grupo docker: cualquier proceso suyo puede montar el disco entero en un contenedor y leer los archivos de otros usuarios.",
			Arreglo: "Usa Docker sin root (rootless) para cada usuario y sácalo del grupo docker."})
	}
	for _, g := range []string{"wheel", "sudo", "admin"} {
		if tiene(g) {
			out = append(out, Hallazgo{Clave: "sudo", Nivel: Aviso,
				Texto:   "Este usuario puede usar sudo (grupo " + g + "). Si no pide contraseña, un agente puede hacer cualquier cosa en el sistema.",
				Arreglo: "Comprueba con «sudo -l» que no tenga NOPASSWD."})
			break
		}
	}
	home := d.Home
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	if st, err := os.Stat(home); err == nil && st.Mode().Perm()&0o007 != 0 {
		out = append(out, Hallazgo{Clave: "home", Nivel: Riesgo,
			Texto:   "Otros usuarios pueden entrar en " + home + " (permisos " + st.Mode().Perm().String() + ").",
			Arreglo: "chmod 750 " + home + " (o 700)."})
	}
	ordenar(out)
	return out
}

func ordenar(hs []Hallazgo) {
	i := 0
	for j := range hs {
		if hs[j].Nivel == Riesgo {
			hs[i], hs[j] = hs[j], hs[i]
			i++
		}
	}
}

// gruposDelUsuario da los nombres de los grupos del usuario actual (nil si no se
// pueden saber).
func gruposDelUsuario() []string {
	u, err := user.Current()
	if err != nil {
		return nil
	}
	ids, err := u.GroupIds()
	if err != nil {
		return nil
	}
	var out []string
	for _, id := range ids {
		if g, err := user.LookupGroupId(id); err == nil {
			out = append(out, g.Name)
		}
	}
	return out
}
