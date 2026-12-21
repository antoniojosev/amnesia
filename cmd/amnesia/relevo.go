package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/spf13/cobra"

	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/config"
	"github.com/antoniojosev/amnesia/internal/transport/memoriaapi"
	"github.com/antoniojosev/amnesia/internal/transport/trabajoapi"
)

// comandosRelevo: `amnesia handoff <hilo|tarjeta>` arma el relevo de un hilo o de
// una tarjeta: la hoja (hasta 40 líneas) que lleva lo que otra sesión necesita
// para seguir, y su anexo en <home>/relevos. Para seguir con otro agente, usa
// «Seguir con…» en la interfaz.
func comandosRelevo(home, persona *string) []*cobra.Command {
	var ws, tablero, repo string
	cmd := &cobra.Command{
		Use:     "handoff <hilo|tarjeta>",
		Aliases: []string{"relevo"},
		Short:   "Arma el relevo de un hilo o de una tarjeta: la hoja para que otra sesión siga y su anexo",
		Long: "Arma la hoja de relevo de un hilo (su id o su nombre) o de una tarjeta (su id): objetivo, lo hecho,\n" +
			"decisiones, pendiente, cómo probarlo, qué cuidar y dónde está el detalle. La imprime y deja el anexo\n" +
			"(diff por archivo, el porqué de cada decisión, los momentos clave) en la carpeta de relevos de amnesia,\n" +
			"nunca dentro de un repo.\n\n" +
			"Primero se busca un hilo con ese id o nombre y, si no hay, una tarjeta con ese id en los tableros de\n" +
			"los workspaces de este host. --workspace y --board acotan la búsqueda.",
		Args: cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			cfg, err := config.Cargar(*home)
			if err != nil {
				return err
			}
			r, err := buscarRelevo(c.Context(), urlDaemon(cfg), args[0], ws, tablero, repo, *persona)
			if err != nil {
				return err
			}
			out := c.OutOrStdout()
			fmt.Fprint(out, r.Hoja)
			if r.RutaAnexo != "" {
				fmt.Fprintf(out, "\nAnexo: %s\n", r.RutaAnexo)
			}
			for _, a := range r.Avisos {
				fmt.Fprintf(out, "Aviso: %s\n", a)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&ws, "workspace", "", "workspace donde buscar el hilo")
	cmd.Flags().StringVar(&tablero, "board", "", "tablero donde buscar la tarjeta")
	cmd.Flags().StringVar(&repo, "repo", "", "repo de la tarjeta, si tiene worktree en varios")
	return []*cobra.Command{cmd}
}

// buscarRelevo pide el relevo del hilo y, si no existe, el de la tarjeta.
func buscarRelevo(ctx context.Context, base, ref, ws, tablero, repo, persona string) (app.Relevo, error) {
	var cuerpo []byte
	if repo != "" {
		cuerpo, _ = json.Marshal(memoriaapi.PeticionRelevo{Repo: repo})
	}
	if tablero == "" {
		ruta := base + "/api/hilos/" + url.PathEscape(ref) + "/relevo"
		if ws != "" {
			ruta += "?workspace=" + url.QueryEscape(ws)
		}
		r, codigo, err := pedirRelevo(ctx, ruta, cuerpo, persona)
		if codigo != http.StatusNotFound {
			return r, err
		}
	}
	tableros := []string{tablero}
	if tablero == "" {
		var wss []trabajoapi.WorkspaceDTO
		if err := pedir(ctx, http.MethodGet, base+"/api/workspaces", nil, &wss, ""); err != nil {
			return app.Relevo{}, err
		}
		tableros = nil
		for _, w := range wss {
			if w.Tablero != "" && (ws == "" || w.Nombre == ws) {
				tableros = append(tableros, w.Tablero)
			}
		}
	}
	for _, t := range tableros {
		ruta := base + "/api/tableros/" + url.PathEscape(t) + "/tarjetas/" + url.PathEscape(ref) + "/relevo"
		r, codigo, err := pedirRelevo(ctx, ruta, cuerpo, persona)
		if codigo != http.StatusNotFound {
			return r, err
		}
	}
	return app.Relevo{}, fmt.Errorf("no hay un hilo ni una tarjeta «%s» (prueba con --workspace o --board)", ref)
}

// pedirRelevo hace POST de una ruta de relevo y devuelve también el código HTTP
// (0 si el daemon no respondió): quien llama distingue un 404 de un fallo.
func pedirRelevo(ctx context.Context, ruta string, cuerpo []byte, persona string) (app.Relevo, int, error) {
	var body io.Reader
	if cuerpo != nil {
		body = bytes.NewReader(cuerpo)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, ruta, body)
	if err != nil {
		return app.Relevo{}, 0, err
	}
	if cuerpo != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if persona != "" {
		req.Header.Set("X-Amnesia-Autor", "persona:"+persona)
	}
	autorizar(req)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return app.Relevo{}, 0, fmt.Errorf("el daemon no responde en %s; arráncalo con amnesia serve", req.URL.Host)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(res.Body, 8<<20))
	if res.StatusCode >= 300 {
		var e struct{ Error string }
		if json.Unmarshal(b, &e) == nil && e.Error != "" {
			return app.Relevo{}, res.StatusCode, fmt.Errorf("%s", strings.TrimSpace(e.Error))
		}
		return app.Relevo{}, res.StatusCode, fmt.Errorf("POST %s: %s", req.URL.Path, res.Status)
	}
	var r app.Relevo
	return r, res.StatusCode, json.Unmarshal(b, &r)
}
