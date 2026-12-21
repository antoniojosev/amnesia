package main

import (
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/antoniojosev/amnesia/internal/cliente"
	"github.com/antoniojosev/amnesia/internal/config"
	"github.com/antoniojosev/amnesia/internal/transport/orqapi"
)

// hostDestino, si no es vacío, manda la CLI al daemon de otro host a través del
// proxy /h/<host>/ del orquestador local (flag global --host, env AMNESIA_TARGET).
var hostDestino string

// urlDaemon es la base de la API a la que habla la CLI.
func urlDaemon(cfg config.Config) string {
	u := "http://" + cfg.Escuchar
	if hostDestino != "" && hostDestino != cfg.Host {
		u += "/h/" + url.PathEscape(hostDestino)
	}
	return u
}

func clienteDaemon(cfg config.Config, autor string) *cliente.Cliente {
	c := cliente.Nuevo(cfg.Escuchar, autor)
	c.Base = urlDaemon(cfg)
	c.Token = tokenPara(c.Base)
	return c
}

// comandosHosts: hosts, mesa y despertar (solo en el daemon orquestador).
func comandosHosts(home *string) []*cobra.Command {
	local := func() (string, error) {
		cfg, err := config.Cargar(*home)
		if err != nil {
			return "", err
		}
		return "http://" + cfg.Escuchar, nil
	}
	hosts := &cobra.Command{
		Use:   "hosts",
		Short: "Hosts (distros) que ve el orquestador y su estado",
		Args:  cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			u, err := local()
			if err != nil {
				return err
			}
			var hs []orqapi.HostResumen
			if err := pedir(c.Context(), http.MethodGet, u+"/api/hosts", nil, &hs, ""); err != nil {
				return sinOrquestador(err)
			}
			tw := tabwriter.NewWriter(c.OutOrStdout(), 0, 4, 2, ' ', 0)
			fmt.Fprintln(tw, "HOST\tDISTRO\tESTADO\tVERSIÓN\t")
			for _, h := range hs {
				estado := string(h.Estado)
				if h.VistoHace != "" {
					estado += " (visto " + h.VistoHace + ")"
				}
				propio := ""
				if h.Propio {
					propio = "este"
				}
				fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", h.Host, h.Distro, estado, h.Version, propio)
			}
			return tw.Flush()
		},
	}
	mesa := &cobra.Command{
		Use:     "desk",
		Aliases: []string{"mesa"},
		Short:   "Lo que pide atención en todos los hosts: te necesitan, trabajando, idle, hecho hoy",
		Args:    cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			u, err := local()
			if err != nil {
				return err
			}
			var m orqapi.Mesa
			if err := pedir(c.Context(), http.MethodGet, u+"/api/mesa", nil, &m, ""); err != nil {
				return sinOrquestador(err)
			}
			ImprimirMesa(c.OutOrStdout(), m)
			return nil
		},
	}
	despertar := &cobra.Command{
		Use:     "wake <host>",
		Aliases: []string{"despertar"},
		Short:   "Arranca la distro de un host dormido (wsl.exe -d <distro> --exec true)",
		Args:    cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			u, err := local()
			if err != nil {
				return err
			}
			if err := pedir(c.Context(), http.MethodPost, u+"/api/hosts/"+url.PathEscape(args[0])+"/despertar", nil, nil, ""); err != nil {
				return sinOrquestador(err)
			}
			fmt.Fprintf(c.OutOrStdout(), "%s despertando; su daemon arranca con systemd en unos segundos.\n", args[0])
			return nil
		},
	}
	return []*cobra.Command{hosts, mesa, despertar}
}

func sinOrquestador(err error) error {
	if strings.Contains(err.Error(), "404") {
		return fmt.Errorf("%w (¿este daemon tiene peers.orchestrator: true?)", err)
	}
	return err
}

// corto abrevia un id de sesión a sus 8 primeros caracteres.
func corto(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

// ImprimirMesa escribe la Mesa en texto.
func ImprimirMesa(w io.Writer, m orqapi.Mesa) {
	for _, h := range m.Hosts {
		estado := string(h.Estado)
		if h.VistoHace != "" {
			estado += ", visto " + h.VistoHace
		}
		fmt.Fprintf(w, "[%s: %s] ", h.Host, estado)
	}
	fmt.Fprintln(w)
	grupo := func(titulo string, ts []orqapi.FilaMesa) {
		fmt.Fprintf(w, "\n%s (%d)\n", titulo, len(ts))
		for _, t := range ts {
			gris := ""
			if t.Gris {
				gris = "  (gris)"
			}
			extra := ""
			if t.Agente != nil && t.Agente.Motivo != "" {
				extra = "  · " + t.Agente.Motivo
			}
			if t.Tarjeta == nil { // sesión sin tarjeta: se ubica por workspace y repo
				donde := t.Workspace
				if t.Agente != nil && t.Agente.Repo != "" {
					donde += "/" + t.Agente.Repo
				}
				id := ""
				if t.Agente != nil {
					id = corto(t.Agente.ID)
				}
				fmt.Fprintf(w, "  %-16s %-10s %-12s sesión %s%s%s\n", t.Host, "-", "(sin tarjeta)", donde+" "+id, extra, gris)
				continue
			}
			fmt.Fprintf(w, "  %-16s %-10s %-12s %s%s%s\n", t.Host, t.Tablero, t.Tarjeta.ID, t.Tarjeta.Titulo, extra, gris)
		}
	}
	grupo("TE NECESITAN", m.TeNecesitan)
	grupo("TRABAJANDO", m.Trabajando)
	grupo("IDLE", m.Idle)
	grupo("HECHO HOY", m.HechoHoy)
	fmt.Fprintln(w, "\nTABLEROS")
	for _, t := range m.Tableros {
		var partes []string
		for k, v := range t.PorEstado {
			partes = append(partes, fmt.Sprintf("%s %d", k, v))
		}
		gris := ""
		if t.Gris {
			gris = "  (gris)"
		}
		fmt.Fprintf(w, "  %-16s %-10s %s%s\n", t.Host, t.ID, strings.Join(sortStrings(partes), " · "), gris)
	}
}

func sortStrings(s []string) []string { sort.Strings(s); return s }
