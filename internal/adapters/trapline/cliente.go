package trapline

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/antoniojosev/amnesia/internal/entorno/contratos"
)

// maxRespuesta acota lo que se lee de una respuesta: trapline es de confianza,
// pero un puerto equivocado puede estar sirviendo cualquier cosa.
const maxRespuesta = 4 << 20

// cabeceraPeticion es la defensa CSRF de trapline: toda petición que cambia
// algo debe llevarla, también con token.
const cabeceraPeticion = "X-Trapline-Request"

// ErrNoAutorizado es la credencial que trapline rechazó (401): el token se
// revocó o la base es otra.
var ErrNoAutorizado = errors.New("trapline rechazó la credencial")

// ErrorAPI es una respuesta de error de trapline. El mensaje es el que el
// servidor da en {"error": …}; nunca lleva la credencial con que se pidió.
type ErrorAPI struct {
	Estado  int
	Mensaje string
}

func (e *ErrorAPI) Error() string {
	if e.Mensaje == "" {
		return "trapline respondió " + strconv.Itoa(e.Estado)
	}
	return "trapline respondió " + strconv.Itoa(e.Estado) + ": " + e.Mensaje
}

// Is conecta los códigos HTTP con los errores del contrato.
func (e *ErrorAPI) Is(destino error) bool {
	switch destino {
	case ErrNoAutorizado:
		return e.Estado == http.StatusUnauthorized
	case contratos.ErrNoEncontrado:
		return e.Estado == http.StatusNotFound
	}
	return false
}

// Proyecto es lo que trapline cuenta de un proyecto.
type Proyecto struct {
	ID     int64  `json:"id"`
	Nombre string `json:"name"`
	// URL es la página del proyecto en el panel, construida por trapline con su -origin.
	URL string `json:"url"`
	DSN string `json:"dsn"`
}

// Incidencia es un error agrupado de trapline (lo que trapline llama issue).
type Incidencia struct {
	ID        int64     `json:"id"`
	Titulo    string    `json:"title"`
	Veces     int64     `json:"times"`
	UltimaVez time.Time `json:"last_seen"`
}

// Pendientes son los errores sin resolver de un proyecto: cuántos hay y los
// últimos.
type Pendientes struct {
	SinResolver int
	Incidencias []Incidencia
}

// Cliente habla con un trapline por HTTP: las pocas llamadas que hacen falta
// para embeberlo. No importa código de trapline.
type Cliente struct {
	// Base es la dirección del servidor sin barra final (http://127.0.0.1:41000).
	Base string
	// Token es el bearer con que se piden las llamadas autenticadas.
	Token string
	// HTTP es el cliente (nil = uno con tope de 15 s que no sigue redirecciones).
	HTTP *http.Client
}

func (c *Cliente) http() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return clientePorDefecto
}

// clientePorDefecto no sigue redirecciones: un bearer nunca debe viajar a
// otra dirección que la que se configuró.
var clientePorDefecto = &http.Client{
	Timeout:       15 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// llamar hace la petición y decodifica la respuesta en salida (nil = ignorarla).
// Un estado fuera de 2xx es *ErrorAPI.
func (c *Cliente) llamar(ctx context.Context, metodo, ruta string, entrada, salida any) error {
	var cuerpo io.Reader
	if entrada != nil {
		b, err := json.Marshal(entrada)
		if err != nil {
			return fmt.Errorf("trapline: petición no serializable: %w", err)
		}
		cuerpo = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, metodo, strings.TrimRight(c.Base, "/")+"/api/v1"+ruta, cuerpo)
	if err != nil {
		return fmt.Errorf("trapline: %w", errSinURL(err))
	}
	req.Header.Set("Accept", "application/json")
	if entrada != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if metodo != http.MethodGet {
		req.Header.Set(cabeceraPeticion, "1")
	}
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	res, err := c.http().Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		// El error de net/http cita la URL completa; aquí basta con decir que no respondió.
		return errors.New("trapline no responde")
	}
	defer res.Body.Close()
	crudo, err := io.ReadAll(io.LimitReader(res.Body, maxRespuesta+1))
	if err != nil {
		return errors.New("trapline: se cortó la respuesta")
	}
	if len(crudo) > maxRespuesta {
		return fmt.Errorf("trapline: la respuesta pasa de %d bytes", maxRespuesta)
	}
	if res.StatusCode/100 != 2 {
		var e struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(crudo, &e)
		return &ErrorAPI{Estado: res.StatusCode, Mensaje: textoCorto(e.Error)}
	}
	if salida == nil {
		return nil
	}
	if err := json.Unmarshal(crudo, salida); err != nil {
		return errors.New("trapline: la respuesta no es JSON válido")
	}
	return nil
}

// errSinURL quita la URL de un error de construcción de la petición.
func errSinURL(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		return ue.Err
	}
	return err
}

func textoCorto(s string) string {
	s = strings.ToValidUTF8(strings.TrimSpace(s), "")
	if len(s) > 300 {
		s = s[:300] + "…"
	}
	return s
}

// Salud dice si el servidor responde y está vivo.
func (c *Cliente) Salud(ctx context.Context) error {
	var r struct {
		Estado string `json:"status"`
	}
	if err := c.llamar(ctx, http.MethodGet, "/health", nil, &r); err != nil {
		return err
	}
	if r.Estado != "ok" {
		return errors.New("trapline no está sano")
	}
	return nil
}

// NecesitaSetup dice si la base está sin tocar (falta el primer administrador).
func (c *Cliente) NecesitaSetup(ctx context.Context) (bool, error) {
	var r struct {
		Necesita bool `json:"needs_setup"`
	}
	if err := c.llamar(ctx, http.MethodGet, "/setup", nil, &r); err != nil {
		return false, err
	}
	return r.Necesita, nil
}

// Setup crea el primer administrador y devuelve el bootstrap_token: un token que
// solo puede acuñar otros. trapline lo muestra una sola vez.
func (c *Cliente) Setup(ctx context.Context, usuario, clave string) (string, error) {
	var r struct {
		Bootstrap string `json:"bootstrap_token"`
	}
	err := c.llamar(ctx, http.MethodPost, "/setup", map[string]string{"username": usuario, "password": clave}, &r)
	if err != nil {
		return "", err
	}
	if r.Bootstrap == "" {
		return "", errors.New("trapline no devolvió el bootstrap_token")
	}
	return r.Bootstrap, nil
}

// CrearToken acuña un token con los permisos dados; el cliente debe llevar un
// token con tokens:write (el de bootstrap).
func (c *Cliente) CrearToken(ctx context.Context, nombre string, permisos []string) (string, error) {
	var r struct {
		Token string `json:"token"`
	}
	err := c.llamar(ctx, http.MethodPost, "/tokens", map[string]any{"name": nombre, "scopes": permisos}, &r)
	if err != nil {
		return "", err
	}
	if r.Token == "" {
		return "", errors.New("trapline no devolvió el token")
	}
	return r.Token, nil
}

// Proyectos lista los proyectos.
func (c *Cliente) Proyectos(ctx context.Context) ([]Proyecto, error) {
	var ps []Proyecto
	if err := c.llamar(ctx, http.MethodGet, "/projects", nil, &ps); err != nil {
		return nil, err
	}
	return ps, nil
}

// CrearProyecto crea un proyecto y devuelve su DSN y su página del panel.
func (c *Cliente) CrearProyecto(ctx context.Context, nombre string) (Proyecto, error) {
	var p Proyecto
	if err := c.llamar(ctx, http.MethodPost, "/projects", map[string]string{"name": nombre}, &p); err != nil {
		return Proyecto{}, err
	}
	if p.ID == 0 || p.DSN == "" {
		return Proyecto{}, errors.New("trapline devolvió un proyecto incompleto")
	}
	return p, nil
}

// Proyecto lee un proyecto.
func (c *Cliente) Proyecto(ctx context.Context, id int64) (Proyecto, error) {
	var p Proyecto
	err := c.llamar(ctx, http.MethodGet, "/projects/"+strconv.FormatInt(id, 10), nil, &p)
	return p, err
}

// SinResolver lee los errores sin resolver del proyecto: cuántos hay y hasta
// limite de los últimos.
func (c *Cliente) SinResolver(ctx context.Context, id int64, limite int) (Pendientes, error) {
	var r struct {
		Contadores map[string]int64 `json:"counts"`
		Issues     []Incidencia     `json:"issues"`
	}
	q := url.Values{"status": {"unresolved"}, "limit": {strconv.Itoa(limite)}}
	err := c.llamar(ctx, http.MethodGet, "/projects/"+strconv.FormatInt(id, 10)+"/issues?"+q.Encode(), nil, &r)
	if err != nil {
		return Pendientes{}, err
	}
	p := Pendientes{SinResolver: int(r.Contadores["unresolved"]), Incidencias: r.Issues}
	if p.SinResolver < len(p.Incidencias) {
		p.SinResolver = len(p.Incidencias) // sin contadores, al menos los que vinieron
	}
	return p, nil
}

// BorrarProyecto borra el proyecto y todo lo que guarda.
func (c *Cliente) BorrarProyecto(ctx context.Context, id int64) error {
	return c.llamar(ctx, http.MethodDelete, "/projects/"+strconv.FormatInt(id, 10), nil, nil)
}
