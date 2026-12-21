//go:build windows

package main

import (
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"unicode/utf16"

	"github.com/spf13/cobra"

	"github.com/antoniojosev/amnesia/internal/config"
)

// comandoServicio es `amnesia setup task`: en Windows el daemon arranca con una
// tarea del Programador de tareas que se dispara al iniciar sesión (no hay
// systemd). Igual que con systemd, el comando escribe la definición y dice qué
// ejecutar; no registra nada por su cuenta.
func comandoServicio(home *string) *cobra.Command {
	var imprimir bool
	c := &cobra.Command{
		Use:     "task",
		Aliases: []string{"tarea"},
		Short:   "Genera la tarea de inicio de sesión de Windows que arranca el daemon (no la registra)",
		RunE: func(c *cobra.Command, _ []string) error {
			bin, err := os.Executable()
			if err != nil {
				return err
			}
			if bin, err = filepath.EvalSymlinks(bin); err != nil {
				return err
			}
			usuario := ""
			if u, err := user.Current(); err == nil {
				usuario = u.Username // DOMINIO\nombre
			}
			def := generarTarea(bin, *home, config.HomeEstandar(), usuario)
			if imprimir {
				fmt.Fprint(c.OutOrStdout(), def)
				return nil
			}
			if err := os.MkdirAll(*home, 0o700); err != nil {
				return err
			}
			ruta := filepath.Join(*home, "amnesia-tarea.xml")
			if err := os.WriteFile(ruta, utf16ConBOM(def), 0o600); err != nil {
				return err
			}
			out := c.OutOrStdout()
			fmt.Fprintln(out, "Escrito", ruta)
			fmt.Fprintln(out, "\nEjecuta tú este comando en PowerShell (no lo he corrido):")
			fmt.Fprintf(out, "  schtasks /Create /TN %s /XML \"%s\" /F\n", nombreTarea, ruta)
			fmt.Fprintf(out, "Para arrancarla ya: schtasks /Run /TN %s\n", nombreTarea)
			return nil
		},
	}
	c.Flags().BoolVar(&imprimir, "print", false, "imprime la definición por stdout sin escribir nada")
	return c
}

// utf16ConBOM codifica s como UTF-16 little endian con marca de orden, que es lo
// que el Programador de tareas espera de un XML declarado UTF-16.
func utf16ConBOM(s string) []byte {
	u := utf16.Encode([]rune(s))
	b := make([]byte, 0, 2+2*len(u))
	b = append(b, 0xFF, 0xFE)
	for _, c := range u {
		b = append(b, byte(c), byte(c>>8))
	}
	return b
}
