package app

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"strings"

	"github.com/antoniojosev/amnesia/internal/entorno/inspector"
	puertosentorno "github.com/antoniojosev/amnesia/internal/entorno/puertos"
)

// VariableWebhooks es la variable de entorno con la que el entorno de una
// tarjeta recibe la dirección base del receptor de webhooks: la app le añade
// «/<nombre>» y tiene la URL de ese webhook.
const VariableWebhooks = "AMNESIA_WEBHOOKS_URL"

// urlWebhooks es la dirección base del receptor de webhooks del entorno por el
// proxy del daemon: http://<daemon>/e/<slug>/_amnesia/webhooks. Va por prefijo
// y por IP de loopback (no por <slug>.localhost) porque llega a cualquier
// cliente sin depender de cómo resuelva «*.localhost». Sin puerto en la URL del
// daemon no hay dirección (vacía).
func urlWebhooks(urlDaemon, slug string) string {
	u, err := url.Parse(urlDaemon)
	if err != nil || u.Port() == "" {
		return ""
	}
	host := u.Hostname()
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(host, u.Port()) + "/e/" + slug + "/_amnesia/webhooks"
}

// InspectorEntorno es el inspector de peticiones del entorno de una tarjeta
// (E2.2): activar o apagar el registro de lo que pasa por el proxy del daemon,
// listar y ver lo guardado, repetir una petición y recibir webhooks. Resuelve la
// tarjeta a su entorno (el slug) y delega en entorno/inspector.
//
// Lo que se guarda y cómo se protege está en el paquete inspector: los valores de
// las cabeceras sensibles no llegan al disco (viven en memoria), salen
// enmascarados por la API y nada de esto se escribe en logs.
type InspectorEntorno struct {
	// Trabajo da tarjetas y la URL del daemon.
	Trabajo *Trabajo
	// Inspector es el almacén y el receptor. Obligatorio.
	Inspector *inspector.Inspector
}

// EstadoInspector es el estado del inspector de un entorno.
type EstadoInspector struct {
	inspector.Estado
	// WebhooksURL es la dirección base del receptor de webhooks: añadiéndole
	// «/<nombre>» se tiene la de cada webhook. Vacía si el daemon no sabe su puerto.
	WebhooksURL string `json:"webhooks_url,omitempty"`
}

func (s *InspectorEntorno) slug(tablero, tarjeta string) (string, error) {
	if s.Inspector == nil {
		return "", ErrEntornosNoDisponibles
	}
	tj, err := s.Trabajo.Svc.Tarjeta(tablero, tarjeta)
	if err != nil {
		return "", err
	}
	slug := strings.ToLower(tj.ID)
	if !puertosentorno.SlugValido(slug) {
		return "", fmt.Errorf("%w: el id %q no sirve de nombre de entorno", ErrEntornoPeticion, tj.ID)
	}
	return slug, nil
}

// Estado devuelve el estado del inspector del entorno de la tarjeta.
func (s *InspectorEntorno) Estado(ctx context.Context, tablero, tarjeta string) (EstadoInspector, error) {
	slug, err := s.slug(tablero, tarjeta)
	if err != nil {
		return EstadoInspector{}, err
	}
	st, err := s.Inspector.Estado(ctx, slug)
	if err != nil {
		return EstadoInspector{}, err
	}
	return EstadoInspector{Estado: st, WebhooksURL: urlWebhooks(s.Trabajo.URLDaemon, slug)}, nil
}

// Activar enciende o apaga el registro de peticiones del entorno y devuelve su estado.
func (s *InspectorEntorno) Activar(ctx context.Context, tablero, tarjeta string, activo bool) (EstadoInspector, error) {
	slug, err := s.slug(tablero, tarjeta)
	if err != nil {
		return EstadoInspector{}, err
	}
	if err := s.Inspector.Activar(ctx, slug, activo); err != nil {
		return EstadoInspector{}, err
	}
	return s.Estado(ctx, tablero, tarjeta)
}

// Listar devuelve las peticiones guardadas del entorno, la más reciente primero.
func (s *InspectorEntorno) Listar(ctx context.Context, tablero, tarjeta string, f inspector.Filtro) (inspector.Pagina, error) {
	slug, err := s.slug(tablero, tarjeta)
	if err != nil {
		return inspector.Pagina{}, err
	}
	return s.Inspector.Listar(ctx, slug, f)
}

// Detalle devuelve una petición guardada completa (cabeceras enmascaradas).
func (s *InspectorEntorno) Detalle(ctx context.Context, tablero, tarjeta string, id int64) (inspector.Detalle, error) {
	slug, err := s.slug(tablero, tarjeta)
	if err != nil {
		return inspector.Detalle{}, err
	}
	return s.Inspector.Detalle(ctx, slug, id)
}

// Repetir envía de nuevo una petición guardada a la app del entorno. rutaApp
// solo se usa con webhooks: la ruta de la app a la que se reenvían. cabeceras
// son valores (p. ej. de Authorization) que la persona aporta para las cabeceras
// sensibles, cuyo valor real no está en el disco.
func (s *InspectorEntorno) Repetir(ctx context.Context, tablero, tarjeta string, id int64, rutaApp string, cabeceras map[string]string) (inspector.Repeticion, error) {
	slug, err := s.slug(tablero, tarjeta)
	if err != nil {
		return inspector.Repeticion{}, err
	}
	return s.Inspector.Repetir(ctx, slug, id, rutaApp, cabeceras)
}

// Limpiar borra las peticiones guardadas del entorno y devuelve cuántas eran.
func (s *InspectorEntorno) Limpiar(ctx context.Context, tablero, tarjeta string) (int64, error) {
	slug, err := s.slug(tablero, tarjeta)
	if err != nil {
		return 0, err
	}
	return s.Inspector.Limpiar(ctx, slug)
}

// Olvidar suelta todo lo del entorno de una tarjeta (al destruirlo).
func (s *InspectorEntorno) Olvidar(tablero, tarjeta string) {
	if s.Inspector == nil {
		return
	}
	s.Inspector.Olvidar(strings.ToLower(tarjeta))
}
