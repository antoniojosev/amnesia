// Package pmcliente es el único punto de amnesia que importa el cliente
// oficial de pm (github.com/antoniojosev/pm/client).
//
// pm es una integración opcional: amnesia funciona entera sin él y solo lo
// usa si el daemon de pm responde. El cliente solo depende de la biblioteca estándar,
// así que importarlo no arrastra otros módulos al binario.
//
// Este paquete no abre ninguna conexión por sí mismo: Nuevo solo construye el
// cliente y no envía nada hasta la primera llamada.
package pmcliente

import (
	"net/http"
	"time"

	"github.com/antoniojosev/pm/client"
)

// TiempoPorDefecto acota cada petición a pm. pm vive en la misma máquina, así
// que una respuesta que tarda más indica un daemon colgado, no una red lenta.
const TiempoPorDefecto = 5 * time.Second

// Nuevo devuelve un cliente para el daemon de pm en urlBase (por ejemplo
// "http://127.0.0.1:9797"). Cada petición tiene como máximo TiempoPorDefecto
// aunque el contexto de la llamada no traiga plazo.
func Nuevo(urlBase string) *client.Client {
	return client.New(urlBase, client.WithHTTPClient(&http.Client{Timeout: TiempoPorDefecto}))
}
