package main

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/spf13/cobra"

	"github.com/antoniojosev/amnesia/internal/config"
)

// comandosWS: leer el código de un workspace desde fuera de sus tarjetas (la
// Terminal general). Va al daemon dueño: el local o, con --host, el de otro host
// por el orquestador. Es lo mismo que usan ws_search, ws_read y ws_git del
// asistente.
func comandosWS(home *string) []*cobra.Command {
	base := func() (string, error) {
		cfg, err := config.Cargar(*home)
		if err != nil {
			return "", err
		}
		return urlDaemon(cfg), nil
	}
	ws := &cobra.Command{Use: "ws", Short: "Leer el código de un workspace (buscar, leer, git) desde fuera de sus tarjetas"}

	var repo string
	var max int
	buscar := &cobra.Command{
		Use:   "search <workspace> <texto>",
		Short: "Busca texto literal en los repos del workspace (git grep; sin secretos)",
		Args:  cobra.ExactArgs(2),
		RunE: func(c *cobra.Command, args []string) error {
			u, err := base()
			if err != nil {
				return err
			}
			v := url.Values{"q": {args[1]}, "max": {fmt.Sprint(max)}}
			if repo != "" {
				v.Set("repo", repo)
			}
			var rs []struct {
				Repo  string `json:"repo"`
				Ruta  string `json:"ruta"`
				Linea int    `json:"linea"`
				Texto string `json:"texto"`
			}
			if err := pedir(c.Context(), http.MethodGet, u+"/api/workspaces/"+url.PathEscape(args[0])+"/codigo/buscar?"+v.Encode(), nil, &rs, ""); err != nil {
				return err
			}
			for _, r := range rs {
				fmt.Fprintf(c.OutOrStdout(), "%s/%s:%d: %s\n", r.Repo, r.Ruta, r.Linea, strings.TrimSpace(r.Texto))
			}
			if len(rs) == 0 {
				fmt.Fprintln(c.ErrOrStderr(), "sin coincidencias")
			}
			return nil
		},
	}
	buscar.Flags().StringVar(&repo, "repo", "", "solo este repo")
	buscar.Flags().IntVar(&max, "max", 100, "coincidencias como mucho")

	leer := &cobra.Command{
		Use:   "read <workspace> <repo> <ruta>",
		Short: "Imprime un archivo del checkout de un repo del workspace",
		Args:  cobra.ExactArgs(3),
		RunE: func(c *cobra.Command, args []string) error {
			u, err := base()
			if err != nil {
				return err
			}
			var r struct {
				Contenido string `json:"contenido"`
				Binario   bool   `json:"binario"`
			}
			v := url.Values{"repo": {args[1]}, "ruta": {args[2]}}
			if err := pedir(c.Context(), http.MethodGet, u+"/api/workspaces/"+url.PathEscape(args[0])+"/codigo/archivo?"+v.Encode(), nil, &r, ""); err != nil {
				return err
			}
			if r.Binario {
				return fmt.Errorf("%s es binario", args[2])
			}
			fmt.Fprint(c.OutOrStdout(), r.Contenido)
			return nil
		},
	}

	git := &cobra.Command{
		Use:   "git <workspace> <repo> <status|log|diff|ramas>",
		Short: "Consulta de git de solo lectura en el checkout de un repo del workspace",
		Args:  cobra.ExactArgs(3),
		RunE: func(c *cobra.Command, args []string) error {
			u, err := base()
			if err != nil {
				return err
			}
			var r struct {
				Salida string `json:"salida"`
			}
			v := url.Values{"repo": {args[1]}, "op": {args[2]}}
			if err := pedir(c.Context(), http.MethodGet, u+"/api/workspaces/"+url.PathEscape(args[0])+"/codigo/git?"+v.Encode(), nil, &r, ""); err != nil {
				return err
			}
			fmt.Fprint(c.OutOrStdout(), r.Salida)
			return nil
		},
	}
	ws.AddCommand(buscar, leer, git)
	return []*cobra.Command{ws}
}
