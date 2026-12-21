package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/antoniojosev/amnesia/internal/adapters/mdexport"
	"github.com/antoniojosev/amnesia/internal/cliente"
	"github.com/antoniojosev/amnesia/internal/config"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/transport/httpapi"
)

// comandoExportar escribe las tarjetas de un tablero como markdown (una pasada,
// leyendo del daemon por HTTP): amnesia export <dir> --board ls.
func comandoExportar(home *string) *cobra.Command {
	var tablero string
	c := &cobra.Command{
		Use:   "export <dir>",
		Short: "Exporta las tarjetas de un tablero a <dir>/<tablero>/<ID>.md (solo reescribe lo que cambió)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := config.Cargar(*home)
			if err != nil {
				return err
			}
			d := &exportOrigenHTTP{c: clienteDaemon(cfg, "")}
			tab, err := d.Tablero(cmd.Context(), tablero)
			if err != nil {
				return err
			}
			ts, err := d.Tarjetas(cmd.Context(), tablero)
			if err != nil {
				return err
			}
			e := mdexport.Exportador{Dir: args[0]}
			for _, t := range ts {
				if err := e.Escribir(t, tab); err != nil {
					return err
				}
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%d tarjetas exportadas a %s\n", len(ts), filepath.Join(args[0], tablero))
			return nil
		},
	}
	c.Flags().StringVar(&tablero, "board", "", "tablero a exportar (obligatorio)")
	_ = c.MarkFlagRequired("board")
	return c
}

// exportOrigenHTTP lee del daemon el tablero y sus tarjetas completas.
type exportOrigenHTTP struct {
	c *cliente.Cliente
}

func (d *exportOrigenHTTP) Tablero(ctx context.Context, id string) (domain.Tablero, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", d.c.Base+"/api/tableros/"+url.PathEscape(id), nil)
	if err != nil {
		return domain.Tablero{}, err
	}
	autorizar(req)
	resp, err := d.c.HTTP.Do(req)
	if err != nil {
		return domain.Tablero{}, &cliente.ErrDaemonApagado{Dir: d.c.Base}
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		var e httpapi.ErrorCuerpo
		_ = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&e)
		if e.Error == "" {
			e.Error = resp.Status
		}
		return domain.Tablero{}, fmt.Errorf("%s", e.Error)
	}
	var out httpapi.TableroDetalle
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return domain.Tablero{}, err
	}
	return out.Tablero, nil
}

func (d *exportOrigenHTTP) Tarjetas(ctx context.Context, tablero string) ([]domain.Tarjeta, error) {
	res, err := d.c.Tarjetas(ctx, tablero)
	if err != nil {
		return nil, err
	}
	out := make([]domain.Tarjeta, 0, len(res))
	for _, r := range res {
		t, err := d.c.Tarjeta(ctx, tablero, r.ID)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, nil
}
