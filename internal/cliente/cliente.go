// Package cliente es el cliente HTTP del daemon de amnesia y el formato de
// salida de la CLI. Usa los mismos DTOs que el transporte httpapi.
package cliente

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"time"

	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/transport/httpapi"
)

// ErrDaemonApagado se devuelve cuando no hay nadie escuchando en la dirección.
type ErrDaemonApagado struct{ Dir string }

func (e *ErrDaemonApagado) Error() string {
	return fmt.Sprintf("el daemon no responde en %s; arráncalo con amnesia serve", e.Dir)
}

// ErrAPI es un error devuelto por el daemon.
type ErrAPI struct {
	Estado  int
	Mensaje string
}

func (e *ErrAPI) Error() string { return e.Mensaje }

// Cliente habla con el daemon. Autor va en la cabecera X-Amnesia-Autor; si es
// vacío, el daemon usa su persona por defecto.
type Cliente struct {
	Base  string // p. ej. http://127.0.0.1:9810
	Autor string
	// Token es el del daemon (internal/acceso); vacío = sin credencial.
	Token string
	HTTP  *http.Client
}

// Nuevo crea un cliente para la dirección "host:puerto" del daemon.
func Nuevo(escuchar, autor string) *Cliente {
	return &Cliente{Base: "http://" + escuchar, Autor: autor, HTTP: &http.Client{Timeout: 15 * time.Second}}
}

func (c *Cliente) hacer(ctx context.Context, metodo, ruta string, cuerpo, salida any) error {
	var rd io.Reader
	if cuerpo != nil {
		b, err := json.Marshal(cuerpo)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, metodo, c.Base+ruta, rd)
	if err != nil {
		return err
	}
	if cuerpo != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.Autor != "" {
		req.Header.Set(httpapi.CabeceraAutor, c.Autor)
	}
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		var op *net.OpError
		if errors.As(err, &op) && op.Op == "dial" {
			return &ErrDaemonApagado{Dir: req.URL.Host}
		}
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		var e httpapi.ErrorCuerpo
		if json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&e) != nil || e.Error == "" {
			e.Error = resp.Status
		}
		return &ErrAPI{Estado: resp.StatusCode, Mensaje: e.Error}
	}
	if salida == nil {
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(salida)
}

func ruta(tablero string, resto ...string) string {
	r := "/api/tableros/" + url.PathEscape(tablero)
	for _, s := range resto {
		r += "/" + url.PathEscape(s)
	}
	return r
}

// Tableros lista los tableros.
func (c *Cliente) Tableros(ctx context.Context) ([]httpapi.TableroResumen, error) {
	var out []httpapi.TableroResumen
	return out, c.hacer(ctx, "GET", "/api/tableros", nil, &out)
}

// NuevoTablero crea un tablero.
func (c *Cliente) NuevoTablero(ctx context.Context, req httpapi.NuevoTableroReq) (httpapi.TableroDetalle, error) {
	var out httpapi.TableroDetalle
	return out, c.hacer(ctx, "POST", "/api/tableros", req, &out)
}

// Tarjetas lista las tarjetas de un tablero.
func (c *Cliente) Tarjetas(ctx context.Context, tablero string) ([]httpapi.TarjetaResumen, error) {
	var out []httpapi.TarjetaResumen
	return out, c.hacer(ctx, "GET", ruta(tablero, "tarjetas"), nil, &out)
}

// Tarjeta devuelve una tarjeta completa.
func (c *Cliente) Tarjeta(ctx context.Context, tablero, id string) (domain.Tarjeta, error) {
	var out domain.Tarjeta
	return out, c.hacer(ctx, "GET", ruta(tablero, "tarjetas", id), nil, &out)
}

// NuevaTarjeta crea una tarjeta.
func (c *Cliente) NuevaTarjeta(ctx context.Context, tablero string, req httpapi.NuevaTarjetaReq) (domain.Tarjeta, error) {
	var out domain.Tarjeta
	return out, c.hacer(ctx, "POST", ruta(tablero, "tarjetas"), req, &out)
}

// NuevaSubtarea crea una tarjeta hija de padre.
func (c *Cliente) NuevaSubtarea(ctx context.Context, tablero, padre string, req httpapi.SubtareaReq) (domain.Tarjeta, error) {
	var out domain.Tarjeta
	return out, c.hacer(ctx, "POST", ruta(tablero, "tarjetas", padre, "subtareas"), req, &out)
}

// Hijas devuelve las subtareas de una tarjeta, con lo que su daemon sabe en vivo de
// ellas (estado del agente, sensor y archivos que tocan). Un daemon antiguo no las
// trae: la lista sale vacía.
func (c *Cliente) Hijas(ctx context.Context, tablero, id string) ([]app.Hija, error) {
	var out struct {
		Hijas []app.Hija `json:"hijas"`
	}
	return out.Hijas, c.hacer(ctx, "GET", ruta(tablero, "tarjetas", id), nil, &out)
}

// Accion ejecuta POST .../tarjetas/{id}/{accion} con el cuerpo dado.
func (c *Cliente) Accion(ctx context.Context, tablero, id, accion string, cuerpo any) (httpapi.Respuesta, error) {
	var out httpapi.Respuesta
	return out, c.hacer(ctx, "POST", ruta(tablero, "tarjetas", id, accion), cuerpo, &out)
}
