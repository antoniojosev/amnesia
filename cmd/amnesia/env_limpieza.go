package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"

	"github.com/spf13/cobra"

	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/config"
	"github.com/antoniojosev/amnesia/internal/entorno/limpieza"
)

// comandosLimpieza: `amnesia env limpiar` y `amnesia env huerfanos [borrar <id>]`,
// el ciclo de vida de los entornos y lo que sobra de ellos.
func comandosLimpieza(home, persona *string) []*cobra.Command {
	ruta := func(r string) (string, error) {
		cfg, err := config.Cargar(*home)
		if err != nil {
			return "", err
		}
		return urlDaemon(cfg) + r, nil
	}

	limpiar := &cobra.Command{
		Use:     "clean",
		Aliases: []string{"limpiar"},
		Short:   "Hace un barrido ahora: apaga los entornos de tarjetas hechas o descartadas y destruye los apagados hace tiempo",
		Long: "El daemon lo hace solo cada minuto. Apaga el entorno de toda tarjeta que pasó a hecho o descartada y\n" +
			"destruye el que lleva apagado N días (7 por defecto; `limpieza: {destruir_dias: N}` en el workspace,\n" +
			"-1 para no destruir nunca por tiempo). Destruir borra los datos del entorno y lo que amnesia guardó de él;\n" +
			"el worktree y el repo no se tocan.",
		Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			u, err := ruta("/api/entornos/limpieza")
			if err != nil {
				return err
			}
			var r app.ResultadoBarrido
			if err := pedir(c.Context(), http.MethodPost, u, nil, &r, *persona); err != nil {
				return err
			}
			out := c.OutOrStdout()
			fmt.Fprintf(out, "Revisadas %d tarjetas con entorno.\n", r.Revisadas)
			if len(r.Acciones) == 0 {
				fmt.Fprintln(out, "Nada que hacer.")
			}
			for _, a := range r.Acciones {
				if a.Tarjeta == "" { // un workspace que no se pudo revisar
					fmt.Fprintf(out, "  workspace %s: error: %s\n", a.Workspace, a.Error)
					continue
				}
				if a.Error != "" {
					fmt.Fprintf(out, "  %s (%s): %s: error: %s\n", a.Tarjeta, a.Workspace, a.Accion, a.Error)
					continue
				}
				fmt.Fprintf(out, "  %s (%s): %s -> %s\n", a.Tarjeta, a.Workspace, a.Accion, a.Estado)
			}
			return nil
		},
	}

	var comoJSON bool
	huerfanos := &cobra.Command{
		Use:     "orphans",
		Aliases: []string{"huerfanos"},
		Short:   "Lista lo que sobra de los entornos: lo que amnesia creó (borrable) y las arenas anteriores (solo registro)",
		Long: "Lista carpetas de estado y proyectos de Docker Compose que amnesia creó y ninguna tarjeta reclama\n" +
			"(se borran con `amnesia env orphans rm <id>`) y los worktrees y carpetas de las arenas\n" +
			"anteriores (rama arena/* o carpeta *-arena-*). Estas últimas no las creó amnesia: se listan y no se tocan.",
		Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			u, err := ruta("/api/entornos/huerfanos")
			if err != nil {
				return err
			}
			var l app.ListaHuerfanos
			if err := pedir(c.Context(), http.MethodGet, u, nil, &l, ""); err != nil {
				return err
			}
			if comoJSON {
				enc := json.NewEncoder(c.OutOrStdout())
				enc.SetIndent("", "  ")
				return enc.Encode(l)
			}
			imprimirHuerfanos(c.OutOrStdout(), l)
			return nil
		},
	}
	huerfanos.Flags().BoolVar(&comoJSON, "json", false, "imprime la lista como JSON")

	borrar := &cobra.Command{
		Use:     "rm <id>",
		Aliases: []string{"borrar"},
		Short:   "Borra un huérfano de los que amnesia creó (el id sale de `amnesia env orphans`)",
		Long:    "Solo borra lo que amnesia creó. Una arena anterior responde con error y no se toca.",
		Args:    cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			u, err := ruta("/api/entornos/huerfanos/" + url.PathEscape(args[0]))
			if err != nil {
				return err
			}
			var r struct {
				Borrado limpieza.Huerfano `json:"borrado"`
			}
			if err := pedir(c.Context(), http.MethodDelete, u, nil, &r, *persona); err != nil {
				return err
			}
			fmt.Fprintf(c.OutOrStdout(), "Borrado %s %s.\n", r.Borrado.Tipo, r.Borrado.Nombre)
			return nil
		},
	}
	huerfanos.AddCommand(borrar)
	return []*cobra.Command{limpiar, huerfanos}
}

func imprimirHuerfanos(w io.Writer, l app.ListaHuerfanos) {
	if len(l.Huerfanos) == 0 {
		fmt.Fprintln(w, "No sobra nada.")
	}
	for _, h := range l.Huerfanos {
		marca := "borrable"
		if !h.Borrable {
			marca = "solo registro"
		}
		fmt.Fprintf(w, "%s  %-7s %s", h.ID, h.Tipo, h.Nombre)
		if h.Workspace != "" {
			fmt.Fprintf(w, " (%s)", h.Workspace)
		}
		fmt.Fprintf(w, "  [%s]\n", marca)
		if h.Ruta != "" {
			fmt.Fprintf(w, "    %s\n", h.Ruta)
		}
		if h.Rama != "" {
			fmt.Fprintf(w, "    rama %s\n", h.Rama)
		}
	}
	for _, a := range l.Avisos {
		fmt.Fprintf(w, "aviso: %s\n", a)
	}
}
