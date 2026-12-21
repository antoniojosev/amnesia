package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/antoniojosev/amnesia/internal/commits"
	"github.com/antoniojosev/amnesia/internal/config"
	"github.com/antoniojosev/amnesia/internal/domain"
)

// comandoSetupRepo: `amnesia setup repo <ruta> --workspace <ws>`. Deja el repo
// como pide el modo de commits del workspace: en visible instala el gancho
// post-commit; en invisible (el defecto) no instala nada y quita el de amnesia
// si una configuración anterior lo dejó.
func comandoSetupRepo(home *string) *cobra.Command {
	var ws, modo string
	c := &cobra.Command{
		Use:   "repo <ruta>",
		Short: "Prepara un repo según el modo de commits del workspace (invisible: no instala nada)",
		Long: "Lee el modo de commits del workspace (commits: invisible | visible, en su yaml o en la configuración\n" +
			"de memoria) y deja el repo en consecuencia:\n" +
			"  invisible  no instala nada en el repo; quita el gancho post-commit de amnesia si lo hubiera.\n" +
			"  visible    instala el gancho post-commit, que le avisa al daemon de cada commit.\n" +
			"Un post-commit que no es de amnesia, o un core.hooksPath compartido, no se tocan.\n" +
			"Con --mode se fija el modo sin preguntarle al daemon.",
		Args: cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			ruta, err := filepath.Abs(args[0])
			if err != nil {
				return err
			}
			if modo == "" {
				if ws == "" {
					return fmt.Errorf("indica el workspace (--workspace) o el modo (--mode invisible|visible)")
				}
				cfg, err := config.Cargar(*home)
				if err != nil {
					return err
				}
				var conf domain.ConfigMemoria
				if err := pedir(c.Context(), http.MethodGet, urlDaemon(cfg)+"/api/workspaces/"+url.PathEscape(ws)+"/memoria/config", nil, &conf, ""); err != nil {
					return err
				}
				modo = conf.Normalizada().Commits
			}
			if modo != domain.CommitsInvisible && modo != domain.CommitsVisible {
				return fmt.Errorf("modo %q no válido (invisible o visible)", modo)
			}
			bin, err := os.Executable()
			if err != nil {
				return err
			}
			if bin, err = filepath.EvalSymlinks(bin); err != nil {
				return err
			}
			return configurarRepo(c.Context(), c.OutOrStdout(), ruta, bin, modo, *home)
		},
	}
	c.Flags().StringVar(&ws, "workspace", "", "workspace del repo: de él sale el modo de commits")
	c.Flags().StringVar(&modo, "mode", "", "modo de commits (invisible | visible); por defecto el del workspace")
	return c
}

// configurarRepo aplica el modo al repo y cuenta qué pasó.
func configurarRepo(ctx context.Context, out io.Writer, ruta, bin, modo, home string) error {
	r, err := commits.Ganchos{Home: homeParaGancho(home)}.AplicarModo(ctx, ruta, bin, modo)
	switch {
	case err != nil && r.Ruta != "":
		return fmt.Errorf("%w (%s)", err, r.Ruta)
	case err != nil:
		return err
	}
	switch r.Accion {
	case commits.GanchoInstalado:
		fmt.Fprintf(out, "Modo visible: instalé el gancho post-commit en %s\n", r.Ruta)
	case commits.GanchoActualizado:
		fmt.Fprintf(out, "Modo visible: el gancho post-commit de %s ya estaba; lo actualicé\n", r.Ruta)
	case commits.GanchoQuitado:
		fmt.Fprintf(out, "Modo invisible: quité el gancho post-commit de amnesia (%s)\n", r.Ruta)
	default:
		if modo == domain.CommitsVisible {
			fmt.Fprintln(out, "Modo visible: no hay nada que instalar aquí.")
		} else {
			fmt.Fprintln(out, "Modo invisible: no instalo nada en el repo; los commits de cada tarjeta se leen de su rama.")
		}
	}
	return nil
}

// homeParaGancho dice qué home embeber en el gancho post-commit: vacío con el
// home estándar (~/.amnesia), que el comando ya usa solo, y la ruta absoluta
// con cualquier otro, porque el gancho corre bajo git y no hereda ni
// AMNESIA_HOME ni el --home con el que se instaló.
func homeParaGancho(home string) string {
	abs, err := filepath.Abs(home)
	if err != nil || abs == config.HomeEstandar() {
		return ""
	}
	return abs
}
