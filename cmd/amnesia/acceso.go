package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/antoniojosev/amnesia/internal/acceso"
	"github.com/antoniojosev/amnesia/internal/config"
)

// comandosAcceso: open (entrar desde el navegador) y link (vínculos entre daemons).
func comandosAcceso(home *string) []*cobra.Command {
	local := func() (config.Config, string, error) {
		cfg, err := config.Cargar(*home)
		if err != nil {
			return cfg, "", err
		}
		return cfg, "http://" + cfg.Escuchar, nil
	}

	var base string
	var soloImprimir bool
	open := &cobra.Command{
		Use:   "open",
		Short: "Abre la interfaz en el navegador con un enlace de un solo uso",
		Long: "La API de amnesia pide credencial. `amnesia open` pide al daemon un enlace de un solo\n" +
			"uso (vale " + fmt.Sprint(int(acceso.DuracionCodigo/time.Minute)) + " minutos) y lo abre en el navegador, que queda con sesión.",
		RunE: func(c *cobra.Command, _ []string) error {
			_, u, err := local()
			if err != nil {
				return err
			}
			var res struct {
				Ruta string `json:"ruta"`
			}
			if err := pedir(c.Context(), http.MethodPost, u+"/api/acceso/codigo", nil, &res, ""); err != nil {
				return err
			}
			destino := strings.TrimRight(u, "/")
			if base != "" {
				if _, err := url.Parse(base); err != nil {
					return fmt.Errorf("--base no es una URL: %w", err)
				}
				destino = strings.TrimRight(base, "/")
			}
			enlace := destino + res.Ruta
			fmt.Fprintln(c.OutOrStdout(), enlace)
			if soloImprimir {
				return nil
			}
			if err := abrirNavegador(enlace); err != nil {
				fmt.Fprintln(c.ErrOrStderr(), "No pude abrir el navegador; abre el enlace a mano.")
			}
			return nil
		},
	}
	open.Flags().StringVar(&base, "base", "", "dirección con la que abres la interfaz (p. ej. http://amnesia.localhost:9810); por defecto la de listen")
	open.Flags().BoolVar(&soloImprimir, "print", false, "solo imprime el enlace, sin abrir el navegador")

	link := &cobra.Command{
		Use:   "link",
		Short: "Vínculos entre daemons (otro usuario, otra distro…)",
		Long: "Un vínculo deja que otro daemon (el orquestador) vea y maneje este.\n\n" +
			"  En el daemon que se deja ver:   amnesia link create --scope control\n" +
			"  En el orquestador:              amnesia link add <código>\n\n" +
			"El código lleva un token: pásalo solo a quien corre el orquestador.",
	}

	var alcance, nombre string
	var reemplazar, soloCodigo bool
	crear := &cobra.Command{
		Use:   "create",
		Short: "Da un vínculo a otro daemon e imprime el código para pegar en él",
		RunE: func(c *cobra.Command, _ []string) error {
			_, u, err := local()
			if err != nil {
				return err
			}
			cuerpo, _ := json.Marshal(map[string]any{"nombre": nombre, "alcance": alcance, "reemplazar": reemplazar})
			var res struct {
				Codigo    string              `json:"codigo"`
				Concedido acceso.ConcedidoDTO `json:"concedido"`
			}
			if err := pedir(c.Context(), http.MethodPost, u+"/api/acceso/concedidos", cuerpo, &res, ""); err != nil {
				return err
			}
			out := c.OutOrStdout()
			if soloCodigo {
				fmt.Fprintln(out, res.Codigo)
				return nil
			}
			fmt.Fprintf(out, "Vínculo %s creado para «%s» (alcance %s).\n\n", res.Concedido.ID, res.Concedido.Nombre, res.Concedido.Alcance)
			fmt.Fprintf(out, "En el orquestador, ejecuta:\n\n  amnesia link add %s\n\n", res.Codigo)
			fmt.Fprintln(out, "El código lleva un token: no lo compartas. Revócalo con «amnesia link revoke "+res.Concedido.ID+"».")
			return nil
		},
	}
	crear.Flags().StringVar(&alcance, "scope", acceso.AlcanceControl, "control (todo lo que hace la interfaz) | view (tableros, tarjetas y estado)")
	crear.Flags().StringVar(&nombre, "name", "orquestador", "a quién se da (solo para reconocerlo después)")
	crear.Flags().BoolVar(&reemplazar, "replace", false, "revoca antes los vínculos con el mismo nombre")
	crear.Flags().BoolVar(&soloCodigo, "code-only", false, "imprime solo el código (para scripts)")

	agregar := &cobra.Command{
		Use:   "add <código>",
		Short: "Guarda en este daemon (el orquestador) el vínculo de otro",
		Args:  cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			_, u, err := local()
			if err != nil {
				return err
			}
			cuerpo, _ := json.Marshal(map[string]string{"codigo": args[0]})
			var res struct {
				Host    string `json:"host"`
				Alcance string `json:"alcance"`
				Version string `json:"version"`
			}
			if err := pedir(c.Context(), http.MethodPost, u+"/api/acceso/vinculos", cuerpo, &res, ""); err != nil {
				return err
			}
			fmt.Fprintf(c.OutOrStdout(), "Vinculado con %s (alcance %s, versión %s).\n", res.Host, res.Alcance, res.Version)
			return nil
		},
	}

	listar := &cobra.Command{
		Use:   "list",
		Short: "Lista los vínculos que este daemon dio y los que usa",
		RunE: func(c *cobra.Command, _ []string) error {
			_, u, err := local()
			if err != nil {
				return err
			}
			var dados []acceso.ConcedidoDTO
			if err := pedir(c.Context(), http.MethodGet, u+"/api/acceso/concedidos", nil, &dados, ""); err != nil {
				return err
			}
			var usados []struct {
				Host     string `json:"host"`
				Etiqueta string `json:"etiqueta"`
				URL      string `json:"url"`
				Alcance  string `json:"alcance"`
				Tipo     string `json:"tipo"`
			}
			errUsados := pedir(c.Context(), http.MethodGet, u+"/api/acceso/vinculos", nil, &usados, "")
			out := tabwriter.NewWriter(c.OutOrStdout(), 0, 4, 2, ' ', 0)
			fmt.Fprintln(out, "DADOS POR ESTE DAEMON")
			if len(dados) == 0 {
				fmt.Fprintln(out, "  (ninguno)")
			}
			for _, d := range dados {
				uso := "nunca"
				if d.UltimoUso != nil {
					uso = d.UltimoUso.Local().Format("2006-01-02 15:04")
				}
				fmt.Fprintf(out, "  %s\t%s\t%s\túltimo uso: %s\n", d.ID, d.Nombre, d.Alcance, uso)
			}
			fmt.Fprintln(out, "USADOS POR ESTE DAEMON")
			switch {
			case errUsados != nil:
				fmt.Fprintln(out, "  (este daemon no es el orquestador)")
			case len(usados) == 0:
				fmt.Fprintln(out, "  (ninguno)")
			}
			for _, v := range usados {
				fmt.Fprintf(out, "  %s\t%s\t%s\t%s\n", v.Host, v.URL, v.Alcance, v.Tipo)
			}
			return out.Flush()
		},
	}

	revocar := &cobra.Command{
		Use:   "revoke <id|nombre>",
		Short: "Revoca un vínculo que dio este daemon (el otro deja de poder entrar)",
		Args:  cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			_, u, err := local()
			if err != nil {
				return err
			}
			if err := pedir(c.Context(), http.MethodDelete, u+"/api/acceso/concedidos/"+url.PathEscape(args[0]), nil, nil, ""); err != nil {
				return err
			}
			fmt.Fprintln(c.OutOrStdout(), "Revocado.")
			return nil
		},
	}

	quitar := &cobra.Command{
		Use:   "remove <host>",
		Short: "Olvida en el orquestador el vínculo con un host",
		Args:  cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			_, u, err := local()
			if err != nil {
				return err
			}
			if err := pedir(c.Context(), http.MethodDelete, u+"/api/acceso/vinculos/"+url.PathEscape(args[0]), nil, nil, ""); err != nil {
				return err
			}
			fmt.Fprintln(c.OutOrStdout(), "Olvidado. Para que el otro daemon lo invalide también: amnesia link revoke allí.")
			return nil
		},
	}

	link.AddCommand(crear, agregar, listar, revocar, quitar)
	return []*cobra.Command{open, link}
}

// abrirNavegador abre url con lo que tenga el sistema. En WSL prueba wslview y
// el navegador de Windows.
func abrirNavegador(u string) error {
	var candidatos [][]string
	switch runtime.GOOS {
	case "darwin":
		candidatos = [][]string{{"open", u}}
	case "windows":
		candidatos = [][]string{{"rundll32", "url.dll,FileProtocolHandler", u}}
	default:
		if os.Getenv("WSL_DISTRO_NAME") != "" {
			candidatos = append(candidatos, []string{"wslview", u}, []string{"cmd.exe", "/c", "start", "", strings.ReplaceAll(u, "&", "^&")})
		}
		candidatos = append(candidatos, []string{"xdg-open", u})
	}
	var ultimo error
	for _, c := range candidatos {
		if _, err := exec.LookPath(c[0]); err != nil {
			ultimo = err
			continue
		}
		cmd := exec.Command(c[0], c[1:]...)
		cmd.Stdout, cmd.Stderr = io.Discard, io.Discard
		if err := cmd.Start(); err != nil {
			ultimo = err
			continue
		}
		_ = cmd.Process.Release()
		return nil
	}
	return ultimo
}
