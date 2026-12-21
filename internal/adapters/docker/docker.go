// Package docker es un cliente mínimo del socket de Docker: net/http plano
// sobre un socket unix, sin el SDK de Docker. Docker es recomendado, no
// requerido: sin socket, Disponible devuelve un error que explica por qué y el
// resto de amnesia sigue sin contenedores.
package docker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// EtiquetaTarjeta marca los contenedores que pertenecen a una tarjeta; su
// valor es el id de la tarjeta.
const EtiquetaTarjeta = "amnesia.tarjeta"

// EtiquetaWorkspace marca el workspace de un contenedor de amnesia.
const EtiquetaWorkspace = "amnesia.workspace"

// maxRespuesta acota lo que se lee de la API: la lista de contenedores de una
// máquina normal pesa unos KB.
const maxRespuesta = 8 << 20

// ErrNoDisponible indica que no hay un socket de Docker al que hablar.
var ErrNoDisponible = errors.New("docker no está disponible")

// Cliente habla con la API de Docker por su socket.
type Cliente struct {
	socket string
	http   *http.Client
	// largo es para lo que dura (logs con follow): sin tope de tiempo propio, lo
	// acota el contexto de quien llama.
	largo *http.Client
}

// Nuevo crea un cliente para el socket indicado ("unix:///ruta", "/ruta" o
// vacío para detectarlo: DOCKER_HOST si es unix://, y los sockets habituales de
// Linux, Docker rootless y Docker Desktop). No abre ninguna conexión.
func Nuevo(host string) (*Cliente, error) {
	socket, err := resolverSocket(host)
	if err != nil {
		return nil, err
	}
	tr := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", socket)
		},
		DisableKeepAlives: true,
	}
	return &Cliente{
		socket: socket,
		http:   &http.Client{Transport: tr, Timeout: 10 * time.Second},
		largo:  &http.Client{Transport: tr},
	}, nil
}

// Socket es la ruta del socket que usa el cliente.
func (c *Cliente) Socket() string { return c.socket }

func resolverSocket(host string) (string, error) {
	if host == "" {
		host = os.Getenv("DOCKER_HOST")
	}
	if host != "" {
		s, ok := strings.CutPrefix(host, "unix://")
		if !ok && strings.HasPrefix(host, "/") {
			s, ok = host, true
		}
		if !ok {
			return "", fmt.Errorf("%w: DOCKER_HOST=%q no es un socket unix (solo se admite unix://)", ErrNoDisponible, host)
		}
		return s, nil
	}
	cands := []string{"/var/run/docker.sock"}
	if d := os.Getenv("XDG_RUNTIME_DIR"); d != "" {
		cands = append(cands, filepath.Join(d, "docker.sock"))
	}
	if h, err := os.UserHomeDir(); err == nil {
		cands = append(cands, filepath.Join(h, ".docker", "run", "docker.sock"))
	}
	for _, c := range cands {
		if fi, err := os.Stat(c); err == nil && fi.Mode()&os.ModeSocket != 0 {
			return c, nil
		}
	}
	return "", fmt.Errorf("%w: no hay socket en %s", ErrNoDisponible, strings.Join(cands, ", "))
}

// Disponible comprueba que el daemon de Docker responde.
func (c *Cliente) Disponible(ctx context.Context) error {
	_, err := c.get(ctx, "/_ping", nil)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrNoDisponible, err)
	}
	return nil
}

// Puerto de un contenedor, tal como lo da /containers/json.
type Puerto struct {
	IP          string `json:"IP"`
	PrivatePort int    `json:"PrivatePort"`
	PublicPort  int    `json:"PublicPort"`
	Type        string `json:"Type"`
}

// Contenedor es lo que de un contenedor interesa a amnesia.
type Contenedor struct {
	ID      string            `json:"Id"`
	Names   []string          `json:"Names"`
	Image   string            `json:"Image"`
	Command string            `json:"Command"`
	State   string            `json:"State"`
	Labels  map[string]string `json:"Labels"`
	Ports   []Puerto          `json:"Ports"`
}

// Nombre es el nombre del contenedor sin la barra inicial.
func (c Contenedor) Nombre() string {
	if len(c.Names) > 0 {
		return strings.TrimPrefix(c.Names[0], "/")
	}
	return c.ID
}

// Contenedores lista los contenedores en ejecución que cumplen todas las
// etiquetas ("clave" o "clave=valor").
func (c *Cliente) Contenedores(ctx context.Context, etiquetas ...string) ([]Contenedor, error) {
	q := url.Values{}
	if len(etiquetas) > 0 {
		f, _ := json.Marshal(map[string][]string{"label": etiquetas, "status": {"running"}})
		q.Set("filters", string(f))
	}
	b, err := c.get(ctx, "/containers/json", q)
	if err != nil {
		return nil, err
	}
	var out []Contenedor
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, fmt.Errorf("docker: respuesta inválida: %w", err)
	}
	return out, nil
}

func (c *Cliente) get(ctx context.Context, ruta string, q url.Values) ([]byte, error) {
	u := "http://docker" + ruta
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	res, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, maxRespuesta))
	if err != nil {
		return nil, err
	}
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("docker %s: %s", ruta, res.Status)
	}
	return b, nil
}
