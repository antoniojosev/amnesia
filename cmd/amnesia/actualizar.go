package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/antoniojosev/amnesia/internal/actualizacion"
	"github.com/antoniojosev/amnesia/internal/config"
	"github.com/antoniojosev/amnesia/internal/version"
)

// comandoActualizar: amnesia update [--check] [--version vX.Y.Z] [--yes].
func comandoActualizar(home *string) *cobra.Command {
	var comprobar, si bool
	var cual string
	cmd := &cobra.Command{
		Use:   "update",
		Short: "Actualiza amnesia a la última versión publicada",
		Long: `Baja de GitHub la última release (o la de --version) para este sistema, comprueba su suma
SHA-256 contra SHA256SUMS, la ejecuta para ver que arranca y reemplaza este binario sin dejarlo
nunca a medias. Si el daemon está corriendo, lo reinicia con la versión nueva: las terminales y
sesiones de agente vivas se cortan, por eso pregunta antes (--yes no pregunta).`,
		Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			return actualizar(c.Context(), c.OutOrStdout(), c.InOrStdin(), *home, cual, comprobar, si)
		},
	}
	cmd.Flags().BoolVar(&comprobar, "check", false, "solo dice si hay una versión nueva, sin instalar nada")
	cmd.Flags().StringVar(&cual, "version", "", "instala esta versión (p. ej. v0.2.0) en vez de la última")
	cmd.Flags().BoolVarP(&si, "yes", "y", false, "no pregunta antes de reiniciar el daemon")
	return cmd
}

func actualizar(ctx context.Context, out io.Writer, in io.Reader, home, cual string, comprobar, si bool) error {
	d := &actualizacion.Descargador{Agente: "amnesia/" + version.Version}
	rel, err := d.Buscar(ctx, cual)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "Instalada: %s\n", version.Version)
	fmt.Fprintf(out, "%s: %s\n", map[bool]string{true: "Pedida", false: "Última publicada"}[cual != ""], rel.Tag)
	switch {
	case rel.Tag == version.Version:
		fmt.Fprintln(out, "Ya la tienes.")
		return nil
	case cual == "" && !actualizacion.MasNueva(rel.Tag, version.Version):
		fmt.Fprintln(out, "Ya tienes la última versión.")
		return nil
	}
	if comprobar {
		fmt.Fprintf(out, "Hay una versión nueva. Notas: %s\nActualiza con: amnesia update\n", rel.URL)
		return nil
	}

	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("¿dónde está este binario?: %w", err)
	}
	if r, err := filepath.EvalSymlinks(exe); err == nil {
		exe = r
	}
	cfg, err := config.Cargar(home)
	if err != nil {
		return err
	}
	base := "http://" + cfg.Escuchar
	antes, _ := saludDaemon(ctx, base)
	corriendo := antes.Version
	if corriendo != "" && !si {
		ok, err := confirmar(in, out, "El daemon se reiniciará con la versión nueva: las terminales y sesiones de agente vivas se cortan. ¿Seguir? [s/N] ")
		if err != nil {
			return err
		}
		if !ok {
			fmt.Fprintln(out, "No se instaló nada.")
			return nil
		}
	}

	fmt.Fprintf(out, "Bajando y verificando %s…\n", rel.Tag)
	datos, err := d.Bajar(ctx, rel)
	if err != nil {
		return err
	}
	if err := actualizacion.Instalar(ctx, exe, datos, rel.Tag); err != nil {
		return err
	}
	fmt.Fprintf(out, "Instalada %s en %s\n", rel.Tag, exe)
	if corriendo == "" {
		fmt.Fprintf(out, "El daemon no está corriendo: arrancará con %s (systemctl --user start amnesia).\n", rel.Tag)
		return nil
	}
	if err := pedirReinicio(ctx, base); err != nil {
		return fmt.Errorf("instalada, pero no se pudo reiniciar el daemon (%w): reinícialo a mano (systemctl --user restart amnesia)", err)
	}
	fmt.Fprint(out, "Reiniciando el daemon…")
	ahora, err := esperarReinicio(ctx, base, antes.Inicio, 60*time.Second)
	fmt.Fprintln(out)
	switch {
	case err != nil:
		return fmt.Errorf("el daemon no volvió en 60 s: mira «journalctl --user -u amnesia»")
	case ahora != rel.Tag:
		return fmt.Errorf("el daemon volvió con %s, no %s: corre otro binario que %s", ahora, rel.Tag, exe)
	}
	fmt.Fprintf(out, "Listo: el daemon corre %s.\n", rel.Tag)
	return nil
}

// salud es lo que dice /healthz: la versión y cuándo arrancó (cambia en cada arranque).
type salud struct {
	OK      bool   `json:"ok"`
	Version string `json:"version"`
	Inicio  string `json:"inicio"`
}

// saludDaemon pregunta a /healthz; error si no hay un daemon de amnesia escuchando.
func saludDaemon(ctx context.Context, base string) (salud, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/healthz", nil)
	if err != nil {
		return salud{}, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return salud{}, err
	}
	defer resp.Body.Close()
	var s salud
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&s); err != nil || !s.OK {
		return salud{}, errors.New("no es amnesia")
	}
	return s, nil
}

func pedirReinicio(ctx context.Context, base string) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/api/daemon/reiniciar", strings.NewReader("{}"))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if t := tokenPara(base); t != "" {
		req.Header.Set("Authorization", "Bearer "+t)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted && resp.StatusCode != http.StatusOK {
		return fmt.Errorf("el daemon respondió %s", resp.Status)
	}
	return nil
}

// esperarReinicio espera a que el daemon vuelva (otro «inicio» en /healthz) y
// devuelve la versión con la que volvió.
func esperarReinicio(ctx context.Context, base, inicioAntes string, plazo time.Duration) (string, error) {
	fin := time.Now().Add(plazo)
	for time.Now().Before(fin) {
		if s, err := saludDaemon(ctx, base); err == nil && s.Inicio != inicioAntes {
			return s.Version, nil
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
	return "", errors.New("sin respuesta")
}

// confirmar pregunta por la terminal; sin terminal hay que decirlo con --yes.
func confirmar(in io.Reader, out io.Writer, pregunta string) (bool, error) {
	if f, ok := in.(*os.File); ok {
		if fi, err := f.Stat(); err == nil && fi.Mode()&os.ModeCharDevice == 0 {
			return false, errors.New("el daemon se reiniciará y no hay terminal para preguntar: usa --yes")
		}
	}
	fmt.Fprint(out, pregunta)
	linea, err := bufio.NewReader(in).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return false, err
	}
	r := strings.ToLower(strings.TrimSpace(linea))
	return r == "s" || r == "si" || r == "sí" || r == "y" || r == "yes", nil
}
