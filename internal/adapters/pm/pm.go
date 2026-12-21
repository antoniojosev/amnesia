// Package pm adapta el daemon de pm a los contratos de entorno: Descubrir
// (atribución de procesos con /api/v1/ps), Ejecutar (run, stop y logs) y
// Puertos (arriendos y rutas).
//
// pm es una integración opcional (ver CLAUDE.md): amnesia funciona entera sin
// él. Por eso cada adaptador es un decorador de la implementación propia, o un
// complemento de ella, y degrada sin fallar cuando pm no responde o es más viejo
// de lo que hace falta:
//
//   - Puertos decora a la implementación propia (que sigue siendo quien decide
//     y quien alimenta el proxy del daemon) y refleja sus reservas en pm como
//     arriendos y sus nombres como rutas.
//   - Descubrir decora al descubrimiento propio y le añade el dueño y la unidad
//     que pm conoce de cada proceso.
//   - Ejecutor lanza con /api/v1/run; qué implementación de procesos se usa (pm o
//     la propia) lo decide el paquete entorno/procesos según integraciones.procesos.
//
// Solo se importa github.com/antoniojosev/pm/client. PS y Routes del cliente
// llegan con pm v0.2.1 (aún sin tag): hasta entonces este paquete compila solo
// con un go.work local que apunte a una copia de pm, y degrada con un pm cuyo
// daemon responde 404 en /api/v1/ps o /api/v1/routes.
package pm

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/antoniojosev/pm/client"
)

// ErrNoResponde envuelve los errores de Ejecutor.Arrancar que indican que no se
// pudo hablar con pm (apagado, caído, otra API): quien tiene una alternativa
// propia puede usarla. Un rechazo de pm (400, 409…) no lo lleva: es un error
// real de la petición.
var ErrNoResponde = errors.New("pm no responde")

// ErrSinCliente lo devuelven los adaptadores creados sin cliente de pm.
var ErrSinCliente = errors.New("pm: falta el cliente del daemon")

// EsTransporte dice si err indica que no se pudo hablar con el daemon de pm
// (apagado, caído, otra API o plazo vencido), no que pm rechazara la petición.
// Quien tiene una alternativa propia puede usarla; un rechazo de pm (400, 409…)
// es un error real que no se arregla cambiando de implementación.
func EsTransporte(err error) bool {
	if err == nil {
		return false
	}
	var ae *client.Error
	return !errors.As(err, &ae)
}

// noResponde marca con ErrNoResponde un error de transporte; el resto pasa igual.
func noResponde(err error) error {
	if EsTransporte(err) {
		return fmt.Errorf("%w: %w", ErrNoResponde, err)
	}
	return err
}

// esNoExiste dice si pm respondió 404: el daemon es más viejo que la ruta pedida.
func esNoExiste(err error) bool {
	var ae *client.Error
	return errors.As(err, &ae) && ae.Status == http.StatusNotFound
}

// sinRutaEnPM es el aviso, en frases para la persona, de un daemon de pm que
// no ofrece una ruta que el adaptador usa.
func sinRutaEnPM(que string) string {
	return "pm no ofrece " + que + " (es anterior a 0.2.1): se sigue con lo propio de amnesia"
}
