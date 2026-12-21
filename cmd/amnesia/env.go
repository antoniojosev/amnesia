package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/spf13/cobra"

	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/config"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/transport/entornoapi"
)

// comandosEntorno: `amnesia env up|down|destroy|status|action|tests|clean|orphans`, el entorno de una
// tarjeta: lo que tiene corriendo, lo haya lanzado amnesia o la persona.
func comandosEntorno(home, persona *string) []*cobra.Command {
	rutaEntorno := func(tablero, tarjeta, verbo string) (string, error) {
		cfg, err := config.Cargar(*home)
		if err != nil {
			return "", err
		}
		r := urlDaemon(cfg) + "/api/tableros/" + url.PathEscape(tablero) + "/tarjetas/" + url.PathEscape(tarjeta) + "/entorno"
		if verbo != "" {
			r += "/" + verbo
		}
		return r, nil
	}
	post := func(c *cobra.Command, args []string, verbo string, cuerpo any) (domain.Entorno, error) {
		u, err := rutaEntorno(args[0], args[1], verbo)
		if err != nil {
			return domain.Entorno{}, err
		}
		var b []byte
		if cuerpo != nil {
			b, _ = json.Marshal(cuerpo)
		}
		var en domain.Entorno
		err = pedir(c.Context(), http.MethodPost, u, b, &en, *persona)
		return en, err
	}

	env := &cobra.Command{
		Use:     "env",
		Aliases: []string{"entorno"},
		Short:   "Entorno de una tarjeta: arrancarlo, apagarlo, verlo y pedirle acciones",
		Long: "El entorno es lo que la tarjeta tiene corriendo: lo que amnesia lanza según el manifiesto\n" +
			"del repo (un comando, un compose o una receta) y lo que tú lances en su terminal.",
	}

	// ---- up ----
	var repo string
	var sinEsperar bool
	up := &cobra.Command{
		Use:   "up <tablero> <tarjeta>",
		Short: "Arranca el entorno de la tarjeta según el manifiesto de su repo",
		Long: "Arranca el entorno en el worktree de la tarjeta. Espera a que esté listo; con --no-wait\n" +
			"vuelve en cuanto arrancó. Si ya está arrancando o listo no hace nada. Sale con error si el\n" +
			"entorno cae o no se puede arrancar en este host.",
		Args: cobra.ExactArgs(2),
		RunE: func(c *cobra.Command, args []string) error {
			en, err := post(c, args, "up", entornoapi.PeticionUp{Repo: repo, Esperar: !sinEsperar})
			if err != nil {
				return err
			}
			imprimirEntorno(c.OutOrStdout(), args[1], en)
			return errorDeEstado(en)
		},
	}
	up.Flags().StringVar(&repo, "repo", "", "repo de la tarjeta cuyo entorno se arranca (por defecto el único)")
	up.Flags().BoolVar(&sinEsperar, "no-wait", false, "no esperar a que esté listo")

	// ---- down ----
	down := &cobra.Command{
		Use:   "down <tablero> <tarjeta>",
		Short: "Apaga el entorno de la tarjeta (los datos se conservan)",
		Args:  cobra.ExactArgs(2),
		RunE: func(c *cobra.Command, args []string) error {
			en, err := post(c, args, "down", nil)
			if err != nil {
				return err
			}
			imprimirEntorno(c.OutOrStdout(), args[1], en)
			return nil
		},
	}

	// ---- destroy ----
	destroy := &cobra.Command{
		Use:   "destroy <tablero> <tarjeta>",
		Short: "Apaga el entorno y borra sus datos y lo que amnesia guardó de él",
		Long: "Además de apagarlo, borra los volúmenes del compose del entorno y sus archivos generados.\n" +
			"Solo borra lo que amnesia creó para ese entorno; el worktree y el repo no se tocan.",
		Args: cobra.ExactArgs(2),
		RunE: func(c *cobra.Command, args []string) error {
			en, err := post(c, args, "destroy", nil)
			if err != nil {
				return err
			}
			imprimirEntorno(c.OutOrStdout(), args[1], en)
			return nil
		},
	}

	// ---- status ----
	var comoJSON bool
	status := &cobra.Command{
		Use:   "status <tablero> <tarjeta>",
		Short: "Muestra el estado del entorno de la tarjeta y lo que tiene corriendo",
		Args:  cobra.ExactArgs(2),
		RunE: func(c *cobra.Command, args []string) error {
			u, err := rutaEntorno(args[0], args[1], "")
			if err != nil {
				return err
			}
			var en domain.Entorno
			if err := pedir(c.Context(), http.MethodGet, u, nil, &en, ""); err != nil {
				return err
			}
			if comoJSON {
				enc := json.NewEncoder(c.OutOrStdout())
				enc.SetIndent("", "  ")
				return enc.Encode(en)
			}
			imprimirEntorno(c.OutOrStdout(), args[1], en)
			return nil
		},
	}
	status.Flags().BoolVar(&comoJSON, "json", false, "imprime el entorno completo como JSON")

	// ---- accion ----
	accion := &cobra.Command{
		Use:     "action <tablero> <tarjeta> [nombre]",
		Aliases: []string{"accion"},
		Short:   "Ejecuta una acción del manifiesto en el entorno (sin nombre, lista las que hay)",
		Long: "Las acciones las declara el manifiesto del repo (receta): `acciones: { \"Recargar datos\": seed }`.\n" +
			"Solo se puede pedir una de esas por su nombre; el nombre nunca se vuelve parte de un comando.",
		Args: cobra.RangeArgs(2, 3),
		RunE: func(c *cobra.Command, args []string) error {
			out := c.OutOrStdout()
			if len(args) == 2 {
				u, err := rutaEntorno(args[0], args[1], "")
				if err != nil {
					return err
				}
				var en domain.Entorno
				if err := pedir(c.Context(), http.MethodGet, u, nil, &en, ""); err != nil {
					return err
				}
				if len(en.Acciones) == 0 {
					fmt.Fprintln(out, "El entorno no tiene acciones (solo las declara una receta con el entorno en marcha).")
					return nil
				}
				fmt.Fprintln(out, "Acciones:")
				for _, a := range en.Acciones {
					fmt.Fprintf(out, "  %s\n", a)
				}
				return nil
			}
			if _, err := post(c, args[:2], "accion", entornoapi.PeticionAccion{Nombre: args[2]}); err != nil {
				return err
			}
			fmt.Fprintf(out, "Acción %q hecha en el entorno de %s.\n", args[2], args[1])
			return nil
		},
	}

	// ---- tests ----
	var repoTests string
	tests := &cobra.Command{
		Use:   "tests <tablero> <tarjeta>",
		Short: "Corre los tests del manifiesto del repo en el worktree de la tarjeta",
		Long: "Corre el comando `tests:` del manifiesto del repo (el del workspace, no uno del repo) en el\n" +
			"worktree de la tarjeta, con los límites del manifiesto, y espera a que termine. La salida completa\n" +
			"queda en los logs del entorno (miembro «tests») y el resultado, como «tests: 42 ok, 1 falló», en la\n" +
			"memoria y en la bitácora de la tarjeta. Sale con error si los tests no pasaron.",
		Args: cobra.ExactArgs(2),
		RunE: func(c *cobra.Command, args []string) error {
			u, err := rutaEntorno(args[0], args[1], "tests")
			if err != nil {
				return err
			}
			b, _ := json.Marshal(entornoapi.PeticionTests{Repo: repoTests})
			var res app.ResultadoTests
			if err := pedir(c.Context(), http.MethodPost, u, b, &res, *persona); err != nil {
				return err
			}
			out := c.OutOrStdout()
			fmt.Fprintln(out, res.Linea)
			if len(res.Fallidos) > 0 && res.Fallo > 0 {
				fmt.Fprintf(out, "  fallaron: %s\n", strings.Join(res.Fallidos, ", "))
			}
			for _, a := range res.Avisos {
				fmt.Fprintf(out, "  aviso:    %s\n", a)
			}
			if !res.Paso() {
				return fmt.Errorf("los tests de %s no pasaron (%s)", args[1], res.Estado)
			}
			return nil
		},
	}
	tests.Flags().StringVar(&repoTests, "repo", "", "repo de la tarjeta cuyos tests se corren (por defecto el único)")

	env.AddCommand(up, down, destroy, status, accion, tests)
	env.AddCommand(comandosLimpieza(home, persona)...)
	return []*cobra.Command{env}
}

// errorDeEstado convierte un entorno que no quedó en pie en un error de la
// CLI, para que un script lo vea en el código de salida.
func errorDeEstado(en domain.Entorno) error {
	switch en.Estado {
	case domain.EntornoCaido, domain.EntornoNoDisponible:
		m := en.Motivo
		if m == "" {
			m = "sin motivo"
		}
		return fmt.Errorf("el entorno no arrancó (%s): %s", en.Estado, m)
	}
	return nil
}

// imprimirEntorno cuenta el entorno en una pantalla corta: estado y motivo, por
// dónde se entra, qué lanzó amnesia y qué más hay corriendo.
func imprimirEntorno(w io.Writer, tarjeta string, en domain.Entorno) {
	nombre := en.Slug
	if nombre == "" {
		nombre = strings.ToLower(tarjeta)
	}
	fmt.Fprintf(w, "%s: %s", nombre, en.Estado)
	if en.Motivo != "" {
		fmt.Fprintf(w, " (%s)", en.Motivo)
	}
	fmt.Fprintln(w)
	if en.URL != "" {
		fmt.Fprintf(w, "  url:       %s\n", en.URL)
	}
	if en.App != nil && en.App.URL != "" && en.App.URL != en.URL {
		fmt.Fprintf(w, "  app:       %s\n", en.App.URL)
	}
	if m := en.Manifiesto; m != nil {
		fmt.Fprintf(w, "  manifiesto: nivel %d (%s)\n", m.Nivel, m.Origen)
	}
	for _, l := range en.Lanzados {
		fmt.Fprintf(w, "  lanzado:   %s (%s)", l.Nombre, l.Tipo)
		if l.Log != "" {
			fmt.Fprintf(w, ", log %s", l.Log)
		}
		fmt.Fprintln(w)
	}
	if n := len(en.Observados); n > 0 {
		fmt.Fprintf(w, "  observados: %d\n", n)
		for _, m := range en.Observados {
			quien := m.Nombre
			if quien == "" {
				quien = m.Comando
			}
			fmt.Fprintf(w, "    - %s %s", m.Tipo, quien)
			if len(m.Puertos) > 0 {
				fmt.Fprintf(w, " :%v", m.Puertos)
			}
			fmt.Fprintln(w)
		}
	}
	if len(en.Acciones) > 0 {
		fmt.Fprintf(w, "  acciones:  %s\n", strings.Join(en.Acciones, ", "))
	}
	for _, a := range en.Avisos {
		fmt.Fprintf(w, "  aviso:     %s\n", a)
	}
}
