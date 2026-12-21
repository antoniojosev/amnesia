//go:build !windows

package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/antoniojosev/amnesia/internal/config"
)

// comandoServicio es `amnesia setup systemd`: en Linux y WSL el daemon se instala
// como unit de usuario de systemd.
func comandoServicio(home *string) *cobra.Command {
	var imprimir bool
	sd := &cobra.Command{
		Use:   "systemd",
		Short: "Genera el unit de usuario amnesia.service (no lo activa)",
		RunE: func(c *cobra.Command, _ []string) error {
			bin, err := os.Executable()
			if err != nil {
				return err
			}
			if bin, err = filepath.EvalSymlinks(bin); err != nil {
				return err
			}
			unit := generarUnit(bin, *home, config.HomeEstandar(), map[string]string{"WSL_DISTRO_NAME": os.Getenv("WSL_DISTRO_NAME"), "PATH": os.Getenv("PATH")})
			if imprimir {
				fmt.Fprint(c.OutOrStdout(), unit)
				return nil
			}
			return instalarUnit(c, unit)
		},
	}
	sd.Flags().BoolVar(&imprimir, "print", false, "imprime el unit por stdout sin escribir nada")
	return sd
}

func instalarUnit(c *cobra.Command, unit string) error {
	uh, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	dir := filepath.Join(uh, ".config", "systemd", "user")
	ruta := filepath.Join(dir, "amnesia.service")
	out := c.OutOrStdout()
	if actual, err := os.ReadFile(ruta); err == nil {
		if string(actual) == unit {
			fmt.Fprintln(out, "El unit ya está al día:", ruta)
		} else {
			// Hay diferencias: se muestran y NO se sobrescribe.
			tmp, _ := os.CreateTemp("", "amnesia-unit-*")
			tmp.WriteString(unit)
			tmp.Close()
			defer os.Remove(tmp.Name())
			d, _ := exec.Command("diff", "-u", ruta, tmp.Name()).CombinedOutput()
			fmt.Fprintf(out, "%s ya existe y difiere:\n%s\nNo lo sobrescribo; bórralo o edítalo a mano y repite.\n", ruta, d)
			return errors.New("unit existente con diferencias")
		}
	} else {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(ruta, []byte(unit), 0o644); err != nil {
			return err
		}
		fmt.Fprintln(out, "Escrito", ruta)
	}
	fmt.Fprintln(out, "\nEjecuta tú estos comandos (no los he corrido):")
	fmt.Fprintln(out, "  systemctl --user daemon-reload")
	fmt.Fprintln(out, "  systemctl --user enable --now amnesia.service")
	fmt.Fprintln(out, "  loginctl enable-linger $USER")
	return nil
}
