package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/antoniojosev/amnesia/internal/agente"
	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/config"
	"github.com/antoniojosev/amnesia/internal/transport/memoriaapi"
	"github.com/antoniojosev/amnesia/internal/transport/trabajoapi"
)

// comandosSesion: `amnesia session new|ls|resume|to-card`, las sesiones de claude de un
// workspace, con o sin tarjeta.
func comandosSesion(home, persona *string) []*cobra.Command {
	base := func() (string, error) {
		cfg, err := config.Cargar(*home)
		if err != nil {
			return "", err
		}
		return urlDaemon(cfg), nil
	}
	sesion := &cobra.Command{Use: "session", Aliases: []string{"sesion"}, Short: "Sesiones de claude de un workspace, con o sin tarjeta"}

	// ---- new ----
	var repo, dir, hilo, tarjeta, modelo string
	var engancharTras bool
	nueva := &cobra.Command{
		Use:   "new <workspace>",
		Short: "Abre claude en una terminal nueva del workspace, sin tarjeta",
		Long: "Lanza claude con un id de sesión propio, la configuración del workspace y su modelo\n" +
			"(el del workspace, opusplan por defecto; --model lo cambia). La sesión no necesita\n" +
			"tarjeta: queda en la memoria del workspace y en la Mesa. Con --card cuelga de una tarjeta.\n" +
			"Sin --repo ni --dir corre en la raíz del workspace.",
		Args: cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			u, err := base()
			if err != nil {
				return err
			}
			cuerpo, _ := json.Marshal(trabajoapi.PeticionSesion{Workspace: args[0], Repo: repo, Dir: dir, Hilo: hilo, Tarjeta: tarjeta, Modelo: modelo})
			var res app.ResultadoSesion
			if err := pedir(c.Context(), http.MethodPost, u+"/api/sesiones", cuerpo, &res, *persona); err != nil {
				return err
			}
			return contarSesion(c.Context(), c.OutOrStdout(), u, res, engancharTras)
		},
	}
	nueva.Flags().StringVar(&repo, "repo", "", "repo del workspace donde trabajar (gestionado o de contexto)")
	nueva.Flags().StringVar(&dir, "dir", "", "carpeta dentro del repo (o de la raíz del workspace); por defecto la raíz del repo")
	nueva.Flags().StringVar(&hilo, "thread", "", "id de un hilo abierto del workspace")
	nueva.Flags().StringVar(&tarjeta, "card", "", "id de una tarjeta del workspace a la que colgar la sesión")
	nueva.Flags().StringVar(&modelo, "model", "", "modelo de claude (por defecto el del workspace, opusplan si no fija otro)")
	nueva.Flags().BoolVarP(&engancharTras, "attach", "a", false, "engancharse a la terminal al terminar")

	// ---- ls ----
	var fRepo, fHilo, fTarjeta, fEstado string
	var fVivas bool
	ls := &cobra.Command{
		Use:   "ls [workspace]",
		Short: "Lista las sesiones: las en curso (las que te necesitan primero) y luego el historial",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			u, err := base()
			if err != nil {
				return err
			}
			q := url.Values{}
			if len(args) == 1 {
				q.Set("workspace", args[0])
			}
			for k, v := range map[string]string{"repo": fRepo, "hilo": fHilo, "tarjeta": fTarjeta, "estado": fEstado} {
				if v != "" {
					q.Set(k, v)
				}
			}
			if fVivas {
				q.Set("vivas", "1")
			}
			var ss []app.SesionVista
			if err := pedir(c.Context(), http.MethodGet, u+"/api/sesiones?"+q.Encode(), nil, &ss, ""); err != nil {
				return err
			}
			imprimirSesiones(c.OutOrStdout(), ss)
			return nil
		},
	}
	ls.Flags().StringVar(&fRepo, "repo", "", "solo este repo")
	ls.Flags().StringVar(&fHilo, "thread", "", "solo este hilo")
	ls.Flags().StringVar(&fTarjeta, "card", "", "solo esta tarjeta")
	ls.Flags().StringVar(&fEstado, "state", "", "solo este estado del agente (trabajando, idle, te-necesita, terminada…)")

	ls.Flags().BoolVar(&fVivas, "alive", false, "solo las que están en marcha en este daemon (sin el historial)")

	// ---- resume ----
	var rModelo string
	var rAttach bool
	resume := &cobra.Command{
		Use:   "resume <id>",
		Short: "Retoma una sesión (claude --resume) en su carpeta y su workspace",
		Args:  cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			u, err := base()
			if err != nil {
				return err
			}
			cuerpo, _ := json.Marshal(trabajoapi.PeticionRetomar{Modelo: rModelo})
			var res app.ResultadoSesion
			if err := pedir(c.Context(), http.MethodPost, u+"/api/sesiones/"+url.PathEscape(args[0])+"/retomar", cuerpo, &res, *persona); err != nil {
				return err
			}
			return contarSesion(c.Context(), c.OutOrStdout(), u, res, rAttach)
		},
	}
	resume.Flags().StringVar(&rModelo, "model", "", "modelo de claude (por defecto el del workspace)")
	resume.Flags().BoolVarP(&rAttach, "attach", "a", false, "engancharse a la terminal al terminar")

	// ---- to-card ----
	var tTitulo string
	aTarjeta := &cobra.Command{
		Use:   "to-card <workspace> <id>",
		Short: "Convierte una sesión en tarjeta: le cuelga la sesión y lo que escribió",
		Long: "Crea una tarjeta en el tablero del workspace y le asigna la sesión y sus observaciones.\n" +
			"Sin --title, el título sale de la primera línea del resumen de la sesión.",
		Args: cobra.ExactArgs(2),
		RunE: func(c *cobra.Command, args []string) error {
			u, err := base()
			if err != nil {
				return err
			}
			cuerpo, _ := json.Marshal(memoriaapi.PeticionConversion{Titulo: tTitulo})
			var res app.ResultadoConversion
			ruta := u + "/api/workspaces/" + url.PathEscape(args[0]) + "/sesiones/" + url.PathEscape(args[1]) + "/tarjeta"
			if err := pedir(c.Context(), http.MethodPost, ruta, cuerpo, &res, *persona); err != nil {
				return err
			}
			contarConversion(c.OutOrStdout(), res)
			return nil
		},
	}
	aTarjeta.Flags().StringVar(&tTitulo, "title", "", "título de la tarjeta (por defecto, el resumen de la sesión)")

	sesion.AddCommand(nueva, ls, resume, aTarjeta)
	return []*cobra.Command{sesion}
}

func contarSesion(ctx context.Context, out io.Writer, u string, res app.ResultadoSesion, conEnganche bool) error {
	switch {
	case res.Existia:
		fmt.Fprintf(out, "La sesión %s ya estaba abierta: %s\n", res.Sesion.ID, res.Terminal)
	case res.Retomada:
		fmt.Fprintf(out, "Retomada la sesión %s en %s (modelo %s)\n", res.Sesion.ID, res.Sesion.Dir, res.Modelo)
	default:
		fmt.Fprintf(out, "Sesión nueva %s en %s (modelo %s)\n", res.Sesion.ID, res.Sesion.Dir, res.Modelo)
	}
	if res.Sesion.Tarjeta == "" {
		fmt.Fprintln(out, "Sin tarjeta: se ve en la Mesa y queda en la memoria del workspace.")
	}
	if conEnganche {
		return enganchar(ctx, u, res.Terminal, out)
	}
	fmt.Fprintf(out, "Engánchate con: amnesia term attach %s\n", res.Terminal)
	return nil
}

func imprimirSesiones(w io.Writer, ss []app.SesionVista) {
	if len(ss) == 0 {
		fmt.Fprintln(w, "No hay sesiones.")
		return
	}
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tESTADO\tWORKSPACE\tREPO\tTARJETA\tHILO\tINICIO\t")
	for _, s := range ss {
		estado := string(s.Estado)
		if s.Motivo != "" {
			estado += ": " + s.Motivo
		}
		if s.Estado == agente.Terminada && s.Resultado != "" && s.Resultado != string(agente.Terminada) {
			estado += " (" + s.Resultado + ")" // historial: cómo acabó, p. ej. «terminada (falló)»
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t\n",
			s.ID, estado, s.Workspace, guion(s.Repo), guion(s.Tarjeta), guion(s.Hilo), s.Inicio.Local().Format(time.DateTime))
	}
	_ = tw.Flush()
}

func guion(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
