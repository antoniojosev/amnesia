package ejecutar

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/workspace"
)

// Capacidades dice qué límites de recursos puede aplicar este host a un proceso
// lanzado. Sin systemd (macOS, contenedores, WSL sin systemd) los procesos
// arrancan igual, sin límites, y quien los pide recibe el motivo en frases.
type Capacidades struct {
	Scope   bool   `json:"scope"`   // `systemd-run --user --scope` funciona
	Memoria bool   `json:"memoria"` // acepta MemoryMax
	CPU     bool   `json:"cpu"`     // acepta CPUQuota
	Motivo  string `json:"motivo,omitempty"`
	// Ruta es la ruta absoluta de systemd-run tal como la halló Detectar: así
	// el arranque no depende del PATH del entorno del hijo. No se serializa
	// (es un dato de la máquina donde corre el daemon).
	Ruta string `json:"-"`
}

// Detectar sondea el host: lanza un scope de usuario trivial con cada propiedad
// que luego se usaría. El controlador de CPU, por ejemplo, no siempre está
// delegado al usuario aunque systemd esté.
func Detectar(ctx context.Context) Capacidades {
	if runtime.GOOS != "linux" {
		return Capacidades{Motivo: "los límites de recursos usan systemd y solo existen en Linux"}
	}
	ruta, err := exec.LookPath("systemd-run")
	if err != nil {
		return Capacidades{Motivo: "systemd-run no está instalado: los procesos corren sin límites de recursos"}
	}
	if err := sondear(ctx, ruta); err != nil {
		return Capacidades{Motivo: "systemd de usuario no está disponible (" + err.Error() + "): los procesos corren sin límites de recursos"}
	}
	c := Capacidades{Scope: true, Ruta: ruta}
	c.Memoria = sondear(ctx, ruta, "-p", "MemoryMax=64M") == nil
	c.CPU = sondear(ctx, ruta, "-p", "CPUQuota=100%") == nil
	var faltan []string
	if !c.Memoria {
		faltan = append(faltan, "memoria")
	}
	if !c.CPU {
		faltan = append(faltan, "CPU")
	}
	if len(faltan) > 0 {
		c.Motivo = "este systemd no delega el límite de " + strings.Join(faltan, " ni ") + " al usuario"
	}
	return c
}

func sondear(ctx context.Context, ruta string, props ...string) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	args := append([]string{"--user", "--scope", "--quiet", "--collect"}, props...)
	args = append(args, "--", "true")
	cmd := exec.CommandContext(ctx, ruta, args...)
	cmd.Env = conSesion(workspace.EntornoMinimo(nil))
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("sin respuesta en 5 s")
		}
		if l := primeraLinea(stderr.String()); l != "" {
			return fmt.Errorf("%s", l)
		}
		return err
	}
	return nil
}

func primeraLinea(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	return s
}

// conSesion garantiza que el entorno lleve lo que systemd-run necesita para
// hablar con el systemd del usuario.
func conSesion(env []string) []string {
	tiene := func(k string) bool {
		for _, e := range env {
			if strings.HasPrefix(e, k+"=") {
				return true
			}
		}
		return false
	}
	for _, k := range []string{"XDG_RUNTIME_DIR", "DBUS_SESSION_BUS_ADDRESS"} {
		if v, ok := os.LookupEnv(k); ok && !tiene(k) {
			env = append(env, k+"="+v)
		}
	}
	return env
}

// envoltorio arma el comando con los límites que este host puede aplicar y
// devuelve el nombre de la unidad de systemd (vacío si no se envolvió), lo que
// no se pudo aplicar y por qué. Si no hay límites que pedir, no envuelve: un
// scope solo se paga cuando hace falta.
func envoltorio(caps Capacidades, id string, l domain.Limites, cmd []string) (argv []string, unidad string, avisos []string) {
	pedirMem, pedirCPU := l.MemoriaMB > 0, l.CPUs > 0
	if !pedirMem && !pedirCPU {
		return cmd, "", nil
	}
	var props []string
	if pedirMem {
		if caps.Scope && caps.Memoria {
			props = append(props, fmt.Sprintf("MemoryMax=%dM", l.MemoriaMB))
		} else {
			avisos = append(avisos, aviso("memoria", caps))
		}
	}
	if pedirCPU {
		if caps.Scope && caps.CPU {
			pct := int(l.CPUs*100 + 0.5)
			if pct < 1 {
				pct = 1
			}
			props = append(props, fmt.Sprintf("CPUQuota=%d%%", pct))
		} else {
			avisos = append(avisos, aviso("CPU", caps))
		}
	}
	if len(props) == 0 {
		return cmd, "", avisos
	}
	unidad = "amnesia-" + id + ".scope"
	prog := "systemd-run"
	if caps.Ruta != "" {
		prog = caps.Ruta // la que halló Detectar, no la del PATH del hijo
	}
	argv = []string{prog, "--user", "--scope", "--quiet", "--collect", "--unit=" + unidad}
	for _, p := range props {
		argv = append(argv, "-p", p)
	}
	argv = append(argv, "--")
	return append(argv, cmd...), unidad, avisos
}

func aviso(que string, caps Capacidades) string {
	m := caps.Motivo
	if m == "" {
		m = "no disponible en este host"
	}
	return "sin límite de " + que + ": " + m
}
