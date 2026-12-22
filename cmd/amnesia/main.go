// Comando amnesia: binario único (daemon + CLI).
package main

import (
	"fmt"
	"github.com/antoniojosev/amnesia/internal/entornovar"
	"github.com/antoniojosev/amnesia/internal/shellenv"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/antoniojosev/amnesia/internal/config"
	"github.com/antoniojosev/amnesia/internal/gitvista"
	"github.com/antoniojosev/amnesia/internal/version"
)

func main() {
	// git y ssh llaman al binario como askpass (GIT_ASKPASS/SSH_ASKPASS) con la
	// pregunta como único argumento: se la pasa al daemon y escribe la respuesta.
	if sock := os.Getenv(gitvista.EnvAskpass); sock != "" {
		texto := ""
		if len(os.Args) > 1 {
			texto = os.Args[1]
		}
		if err := gitvista.Ayudar(sock, texto, os.Stdout); err != nil {
			os.Exit(1)
		}
		return
	}
	if err := raiz().Execute(); err != nil {
		os.Exit(1)
	}
}

// banderasAntiguas: nombre en español → nombre actual. Los nombres antiguos
// siguen valiendo una versión más como alias ocultos (no salen en la ayuda).
// Las variables AMNESIA_* no cambian.
var banderasAntiguas = map[string]string{
	"abiertos": "open", "alternativa": "alternative", "archivados": "archived", "autor": "author",
	"cerrados": "closed", "codigo": "code", "columna": "column", "conservar-ids": "keep-ids",
	"desde": "since", "espera": "wait", "estado": "state", "etiquetas": "labels", "hilo": "thread",
	"imprimir": "print", "mapa": "map", "modelo": "model", "modo": "mode", "motivo": "reason",
	"no-esperar": "no-wait", "nombre": "name", "origen": "origin", "persona": "person",
	"personas": "people", "porque": "reason", "prefijo": "prefix", "prioridad": "priority",
	"quitar": "remove", "responsable": "assignee", "seco": "dry-run", "sesion": "session",
	"tablero": "board", "tipo": "type", "titulo": "title", "vivas": "alive",
}

// normalizarBandera traduce una bandera antigua a la actual en todos los comandos.
func normalizarBandera(f *pflag.FlagSet, nombre string) pflag.NormalizedName {
	if nuevo, ok := banderasAntiguas[nombre]; ok {
		return pflag.NormalizedName(nuevo)
	}
	return pflag.NormalizedName(nombre)
}

func raiz() *cobra.Command {
	var home, persona, autor string
	var debug bool
	cmd := &cobra.Command{
		Use:           "amnesia",
		Short:         "amnesia: daemon y CLI",
		SilenceUsage:  true,
		SilenceErrors: false,
	}
	cmd.SetGlobalNormalizationFunc(normalizarBandera)
	cmd.PersistentFlags().StringVar(&home, "home", config.HomePorDefecto(), "directorio raíz de amnesia (env AMNESIA_HOME)")
	homeCLI = &home
	cmd.PersistentFlags().StringVar(&persona, "person", entornovar.Leer("AMNESIA_PERSON", "AMNESIA_PERSONA"), "persona por defecto (env AMNESIA_PERSON): autor del daemon y de la CLI si falta --author")
	cmd.PersistentFlags().StringVar(&autor, "author", entornovar.Leer("AMNESIA_AUTHOR", "AMNESIA_AUTOR"), "autor de la CLI: persona:<id> o agente:<session_id>:<persona> (env AMNESIA_AUTHOR)")
	cmd.PersistentFlags().BoolVar(&debug, "debug", false, "log de depuración también a stderr")
	cmd.PersistentFlags().StringVar(&hostDestino, "host", entornovar.Leer("AMNESIA_TARGET", "AMNESIA_DESTINO"), "host destino de la CLI vía el orquestador local (env AMNESIA_TARGET)")

	cmd.AddCommand(&cobra.Command{
		Use:   "serve",
		Short: "Arranca el daemon en primer plano",
		RunE: func(c *cobra.Command, _ []string) error {
			cfg, err := config.Cargar(home)
			if err != nil {
				return err
			}
			if cfg, err = primerArranque(home, cfg); err != nil {
				return err
			}
			ctx, stop := signal.NotifyContext(c.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			reinicio.Armar(stop)
			if err := servir(ctx, cfg, config.Rutas(home), persona, debug); err != nil {
				return err
			}
			if reinicio.Pedido() {
				slog.Info("reiniciando el daemon")
				return reejecutar()
			}
			return nil
		},
	})
	cmd.AddCommand(&cobra.Command{
		Use:    "__entorno",
		Short:  "Vuelca el entorno del proceso en JSON (uso interno: lo corre la shell de la persona)",
		Hidden: true,
		RunE: func(c *cobra.Command, _ []string) error {
			return shellenv.Volcar(c.OutOrStdout(), os.Environ())
		},
	})
	cmd.AddCommand(&cobra.Command{
		Use:   "version",
		Short: "Muestra la versión",
		Run:   func(c *cobra.Command, _ []string) { fmt.Fprintln(c.OutOrStdout(), version.Version) },
	})

	cmd.AddCommand(comandosCLI(&home, &persona, &autor)...)
	cmd.AddCommand(comandosTrabajo(&home, &persona)...)
	cmd.AddCommand(comandosSesion(&home, &persona)...)
	cmd.AddCommand(comandosEntorno(&home, &persona)...)
	cmd.AddCommand(comandosHilo(&home, &persona)...)
	cmd.AddCommand(comandosRelevo(&home, &persona)...)
	cmd.AddCommand(comandoExportar(&home))
	cmd.AddCommand(comandosMem(&home, &persona)...)
	cmd.AddCommand(comandosHosts(&home)...)
	cmd.AddCommand(comandosAcceso(&home)...)
	cmd.AddCommand(comandosWS(&home)...)
	cmd.AddCommand(comandoActualizar(&home))
	cmd.AddCommand(comandoDoctor(&home))

	setup := &cobra.Command{Use: "setup", Short: "Utilidades de instalación"}
	setup.AddCommand(comandoServicio(&home), comandoSetupRepo(&home))
	cmd.AddCommand(setup)
	return cmd
}
