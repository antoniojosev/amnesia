package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/user"
	"runtime"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/antoniojosev/amnesia/internal/actualizacion"
	"github.com/antoniojosev/amnesia/internal/config"
	dg "github.com/antoniojosev/amnesia/internal/diagnostico"
	"github.com/antoniojosev/amnesia/internal/version"
)

// medico son las dependencias de doctor (las pruebas las sustituyen).
type medico struct {
	goos      string
	version   string
	home      string
	escuchar  string
	ultima    func(ctx context.Context) (string, error)
	salud     func(ctx context.Context) (salud, error)
	daemonVe  func(ctx context.Context) ([]dg.Herramienta, error) // GET /api/diagnostico
	aquiVe    func(ctx context.Context) []dg.Herramienta          // PATH de esta terminal
	puertoUso func() bool                                         // algo escucha en escuchar
	correr    func(ctx context.Context, nombre string, args ...string) (string, error)
	libre     func(ruta string) (uint64, bool)
	permisos  func(ruta string) (os.FileMode, error)
}

func comandoDoctor(home *string) *cobra.Command {
	var comoJSON bool
	cmd := &cobra.Command{
		Use:   "doctor",
		Short: "Revisa la instalación y dice qué falla y cómo arreglarlo",
		Long: `Revisa la versión, el daemon, el servicio que lo arranca, las herramientas que usa (git, claude,
opencode, gh: tal como las ve el daemon, que con systemd no tiene el PATH de tu terminal) y la
carpeta de datos. Sale con código 1 si algo falla. Pega su salida en los reportes de fallos.`,
		Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			cfg, err := config.Cargar(*home)
			if err != nil {
				return err
			}
			m := medicoReal(*home, cfg)
			chequeos := m.revisar(c.Context())
			if comoJSON {
				enc := json.NewEncoder(c.OutOrStdout())
				enc.SetIndent("", "  ")
				if err := enc.Encode(map[string]any{"version": m.version, "sistema": m.goos + "/" + runtime.GOARCH, "chequeos": chequeos}); err != nil {
					return err
				}
			} else {
				imprimirChequeos(c.OutOrStdout(), chequeos)
			}
			if n := contar(chequeos, dg.Fallo); n > 0 {
				c.SilenceErrors = comoJSON
				return fmt.Errorf("%d %s", n, map[bool]string{true: "problema", false: "problemas"}[n == 1])
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&comoJSON, "json", false, "salida en JSON")
	return cmd
}

func medicoReal(home string, cfg config.Config) *medico {
	base := "http://" + cfg.Escuchar
	return &medico{
		goos: runtime.GOOS, version: version.Version, home: home, escuchar: cfg.Escuchar,
		ultima: func(ctx context.Context) (string, error) {
			ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
			defer cancel()
			d := &actualizacion.Descargador{Agente: "amnesia/" + version.Version, Cliente: &http.Client{Timeout: 8 * time.Second}}
			rel, err := d.Buscar(ctx, "")
			return rel.Tag, err
		},
		salud: func(ctx context.Context) (salud, error) { return saludDaemon(ctx, base) },
		daemonVe: func(ctx context.Context) ([]dg.Herramienta, error) {
			ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
			defer cancel()
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/api/diagnostico", nil)
			if err != nil {
				return nil, err
			}
			if t := tokenPara(base); t != "" {
				req.Header.Set("Authorization", "Bearer "+t)
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				return nil, err
			}
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				return nil, fmt.Errorf("el daemon respondió %s", resp.Status)
			}
			var hs []dg.Herramienta
			return hs, json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&hs)
		},
		aquiVe: func(ctx context.Context) []dg.Herramienta { return dg.Herramientas(ctx, dg.HerramientasDeAmnesia) },
		puertoUso: func() bool {
			ln, err := net.Listen("tcp", cfg.Escuchar)
			if err != nil {
				return true
			}
			ln.Close()
			return false
		},
		correr: func(ctx context.Context, nombre string, args ...string) (string, error) {
			ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			b, err := exec.CommandContext(ctx, nombre, args...).CombinedOutput()
			return strings.TrimSpace(string(b)), err
		},
		libre: dg.EspacioLibre,
		permisos: func(ruta string) (os.FileMode, error) {
			fi, err := os.Stat(ruta)
			if err != nil {
				return 0, err
			}
			return fi.Mode().Perm(), nil
		},
	}
}

func (m *medico) revisar(ctx context.Context) []dg.Chequeo {
	var out []dg.Chequeo
	out = append(out, m.chequeoVersion(ctx))
	daemon, s := m.chequeoDaemon(ctx)
	out = append(out, daemon)
	out = append(out, m.chequeosServicio(ctx)...)
	out = append(out, m.chequeosHerramientas(ctx, s.OK)...)
	out = append(out, m.chequeosDatos()...)
	if m.goos == "windows" {
		out = append(out, m.chequeoWSL(ctx))
	}
	return out
}

func (m *medico) chequeoVersion(ctx context.Context) dg.Chequeo {
	c := dg.Chequeo{ID: "version", Nombre: "Versión", Estado: dg.OK, Detalle: m.version}
	ultima, err := m.ultima(ctx)
	switch {
	case err != nil:
		c.Estado, c.Detalle = dg.Aviso, m.version+" · no se pudo consultar la última en GitHub ("+err.Error()+")"
	case actualizacion.MasNueva(ultima, m.version):
		c.Estado, c.Detalle, c.Arreglo = dg.Aviso, m.version+" · hay una más nueva: "+ultima, "amnesia update"
	case ultima == m.version:
		c.Detalle = m.version + " (la última)"
	default:
		c.Detalle = m.version + " · la última publicada es " + ultima
	}
	return c
}

func (m *medico) chequeoDaemon(ctx context.Context) (dg.Chequeo, salud) {
	c := dg.Chequeo{ID: "daemon", Nombre: "Daemon"}
	s, err := m.salud(ctx)
	if err == nil {
		c.Estado, c.Detalle = dg.OK, fmt.Sprintf("responde en %s · %s", m.escuchar, s.Version)
		if s.Version != m.version {
			c.Estado = dg.Aviso
			c.Detalle += " · este binario es " + m.version
			c.Arreglo = "reinicia el daemon para que corra esta versión: " + m.reiniciar()
		}
		return c, s
	}
	c.Estado = dg.Fallo
	if m.puertoUso() {
		c.Detalle = m.escuchar + " está ocupado por otro programa que no es amnesia"
		c.Arreglo = "cierra ese programa o cambia «listen» en " + m.home + "/config.yaml"
		return c, s
	}
	c.Detalle = "no está corriendo (nada escucha en " + m.escuchar + ")"
	c.Arreglo = m.arrancar()
	return c, s
}

func (m *medico) arrancar() string {
	if m.goos == "windows" {
		return "schtasks /Run /TN " + nombreTarea + "   (o «amnesia serve» para probar)"
	}
	return "systemctl --user start amnesia   (o «amnesia serve» para probar)"
}

func (m *medico) reiniciar() string {
	if m.goos == "windows" {
		return "schtasks /End /TN " + nombreTarea + " y luego schtasks /Run /TN " + nombreTarea
	}
	return "systemctl --user restart amnesia"
}

func (m *medico) chequeosServicio(ctx context.Context) []dg.Chequeo {
	switch m.goos {
	case "windows":
		c := dg.Chequeo{ID: "servicio", Nombre: "Arranque con la sesión"}
		if _, err := m.correr(ctx, "schtasks", "/Query", "/TN", nombreTarea); err != nil {
			c.Estado, c.Detalle, c.Arreglo = dg.Aviso, "no hay tarea programada «"+nombreTarea+"»", "amnesia setup task (y los dos schtasks que imprime)"
		} else {
			c.Estado, c.Detalle = dg.OK, "tarea programada «"+nombreTarea+"»"
		}
		return []dg.Chequeo{c}
	case "linux":
	default:
		return []dg.Chequeo{{ID: "servicio", Nombre: "Servicio", Estado: dg.Omitido, Detalle: "sin systemd en " + m.goos}}
	}
	c := dg.Chequeo{ID: "servicio", Nombre: "Servicio"}
	habilitado, err := m.correr(ctx, "systemctl", "--user", "is-enabled", "amnesia.service")
	switch {
	case errors.Is(err, exec.ErrNotFound):
		return []dg.Chequeo{{ID: "servicio", Nombre: "Servicio", Estado: dg.Omitido, Detalle: "systemctl no está: arranca amnesia como prefieras («amnesia serve»)"}}
	case habilitado == "enabled":
		activo, _ := m.correr(ctx, "systemctl", "--user", "is-active", "amnesia.service")
		c.Estado, c.Detalle = dg.OK, "amnesia.service habilitado · "+activo
		if activo != "active" {
			c.Estado, c.Arreglo = dg.Aviso, "systemctl --user start amnesia · el motivo: journalctl --user -u amnesia -n 50"
		}
	default:
		c.Estado, c.Detalle = dg.Aviso, "amnesia.service no está habilitado: amnesia no arrancará solo al iniciar sesión"
		c.Arreglo = "amnesia setup systemd && systemctl --user daemon-reload && systemctl --user enable --now amnesia.service"
	}
	out := []dg.Chequeo{c}
	quien := "$USER"
	if u, err := user.Current(); err == nil {
		quien = u.Username
	}
	l := dg.Chequeo{ID: "linger", Nombre: "Seguir al cerrar sesión"}
	if v, err := m.correr(ctx, "loginctl", "show-user", quien, "--property=Linger", "--value"); err == nil && v == "yes" {
		l.Estado, l.Detalle = dg.OK, "sí (linger)"
	} else {
		l.Estado, l.Detalle, l.Arreglo = dg.Aviso, "no: al cerrar tu última sesión se paran el daemon y sus terminales", "loginctl enable-linger "+quien+"   (opcional)"
	}
	return append(out, l)
}

func (m *medico) chequeosHerramientas(ctx context.Context, daemonVivo bool) []dg.Chequeo {
	var hs []dg.Herramienta
	donde := "en el PATH del daemon"
	if daemonVivo {
		var err error
		if hs, err = m.daemonVe(ctx); err != nil {
			hs = nil
		}
	}
	if hs == nil {
		hs, donde = m.aquiVe(ctx), "en el PATH de esta terminal (el daemon puede tener otro)"
	}
	por := map[string]dg.Herramienta{}
	for _, h := range hs {
		por[h.Nombre] = h
	}
	ver := func(h dg.Herramienta) string {
		if h.Version != "" {
			return h.Version + " · " + h.Ruta
		}
		return h.Ruta
	}
	// El unit de systemd guarda el PATH de la terminal donde se generó: regenerarlo desde una donde
	// la herramienta funciona se lo da al daemon.
	arregloPATH := "instálala o, si ya está, regenera el servicio desde una terminal donde funcione: amnesia setup systemd && systemctl --user daemon-reload && systemctl --user restart amnesia"
	if m.goos == "windows" {
		arregloPATH = "instálala dentro de la distro WSL o añade su carpeta al PATH"
	}
	var out []dg.Chequeo
	git := dg.Chequeo{ID: "git", Nombre: "git"}
	if h := por["git"]; h.Ruta != "" {
		git.Estado, git.Detalle = dg.OK, ver(h)
	} else {
		git.Estado, git.Detalle, git.Arreglo = dg.Fallo, "no está "+donde, arregloPATH
	}
	out = append(out, git)
	hayAgente := por["claude"].Ruta != "" || por["opencode"].Ruta != ""
	for _, n := range []string{"claude", "opencode"} {
		c := dg.Chequeo{ID: n, Nombre: map[string]string{"claude": "Claude Code", "opencode": "OpenCode"}[n]}
		switch h := por[n]; {
		case h.Ruta != "":
			c.Estado, c.Detalle = dg.OK, ver(h)
		case hayAgente:
			c.Estado, c.Detalle = dg.Omitido, "no está "+donde+" · basta con un agente"
		default:
			c.Estado, c.Detalle, c.Arreglo = dg.Fallo, "no está "+donde+": sin agente no hay «Trabajar»", arregloPATH
		}
		out = append(out, c)
	}
	gh := dg.Chequeo{ID: "gh", Nombre: "GitHub CLI"}
	if h := por["gh"]; h.Ruta != "" {
		gh.Estado, gh.Detalle = dg.OK, ver(h)
	} else {
		gh.Estado, gh.Detalle, gh.Arreglo = dg.Aviso, "no está "+donde+": sin pestaña PR (lo demás funciona)", "opcional: instala gh y ejecuta gh auth login"
	}
	return append(out, gh)
}

func (m *medico) chequeosDatos() []dg.Chequeo {
	c := dg.Chequeo{ID: "datos", Nombre: "Carpeta de datos", Estado: dg.OK, Detalle: m.home}
	perm, err := m.permisos(m.home)
	switch {
	case errors.Is(err, os.ErrNotExist):
		c.Estado, c.Detalle, c.Arreglo = dg.Aviso, m.home+" no existe todavía", "se crea al arrancar el daemon"
		return []dg.Chequeo{c}
	case err != nil:
		c.Estado, c.Detalle = dg.Fallo, m.home+": "+err.Error()
		return []dg.Chequeo{c}
	case m.goos != "windows" && perm&0o077 != 0:
		c.Estado, c.Detalle, c.Arreglo = dg.Aviso, fmt.Sprintf("%s tiene permisos %o: otros usuarios pueden leer tus tableros y tokens", m.home, perm), "chmod 700 "+m.home
	}
	if libre, ok := m.libre(m.home); ok {
		c.Detalle += fmt.Sprintf(" · %s libres", tamano(libre))
		switch {
		case libre < 200<<20:
			c.Estado, c.Arreglo = dg.Fallo, "libera espacio en ese disco: amnesia no podrá guardar"
		case libre < 1<<30 && c.Estado == dg.OK:
			c.Estado, c.Arreglo = dg.Aviso, "queda poco espacio en ese disco"
		}
	}
	return []dg.Chequeo{c}
}

func (m *medico) chequeoWSL(ctx context.Context) dg.Chequeo {
	c := dg.Chequeo{ID: "wsl", Nombre: "WSL2"}
	if _, err := m.correr(ctx, "wsl.exe", "--status"); err != nil {
		c.Estado, c.Detalle, c.Arreglo = dg.Fallo, "WSL no responde", "wsl --install (y reinicia Windows)"
		return c
	}
	c.Estado, c.Detalle = dg.OK, "disponible"
	return c
}

func tamano(b uint64) string {
	if b >= 1<<30 {
		return fmt.Sprintf("%.1f GB", float64(b)/(1<<30))
	}
	return fmt.Sprintf("%d MB", b>>20)
}

func contar(cs []dg.Chequeo, e dg.Estado) int {
	n := 0
	for _, c := range cs {
		if c.Estado == e {
			n++
		}
	}
	return n
}

func imprimirChequeos(w io.Writer, cs []dg.Chequeo) {
	marca := map[dg.Estado]string{dg.OK: "✓", dg.Aviso: "!", dg.Fallo: "✗", dg.Omitido: "-"}
	ancho := 0
	for _, c := range cs {
		ancho = max(ancho, len([]rune(c.Nombre)))
	}
	for _, c := range cs {
		fmt.Fprintf(w, "%s %-*s  %s\n", marca[c.Estado], ancho, c.Nombre, c.Detalle)
		if c.Arreglo != "" && c.Estado != dg.OK {
			fmt.Fprintf(w, "  %*s  → %s\n", ancho, "", c.Arreglo)
		}
	}
	plural := func(n int, uno, varios string) string {
		if n == 1 {
			return fmt.Sprintf("%d %s", n, uno)
		}
		return fmt.Sprintf("%d %s", n, varios)
	}
	fmt.Fprintf(w, "\n%d bien · %s · %s\n", contar(cs, dg.OK), plural(contar(cs, dg.Aviso), "aviso", "avisos"), plural(contar(cs, dg.Fallo), "problema", "problemas"))
}
