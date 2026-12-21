package canal

import (
	"fmt"
	"strings"
	"time"

	"github.com/antoniojosev/amnesia/internal/domain"
)

// Los tests de la tarjeta son parte de su entorno: que fallen es una novedad para
// las sesiones que la siguen, igual que la caída del entorno. El resultado de una
// corrida llega con AlResultadoDeTests (lo llama quien corre los tests); no hay
// evento del hub porque un resultado no cambia el estado del entorno.

const (
	// claveTests agrupa los avisos de tests de una sesión: el último resultado
	// reemplaza al pendiente.
	claveTests = "entorno-tests"
	// datosTestsFallo marca un aviso de tests que dice «fallaron»: es lo que un
	// resultado verde descarta (o, si ya se entregó, contesta con «vuelven a pasar»).
	datosTestsFallo = "tests-fallo"
	// maxNombresTests acota cuántos nombres de pruebas fallidas entran en un aviso.
	maxNombresTests = 3
)

// ResultadoTests es lo que el canal necesita de una corrida de tests.
type ResultadoTests struct {
	// Paso: todas las pruebas pasaron.
	Paso bool
	// Resumen es el conteo en una frase, sin prefijo («41 ok, 1 falló»).
	Resumen string
	// Fallidos son los nombres de las pruebas que fallaron; Total, cuántas fueron
	// (puede ser mayor que los nombres que se conocen).
	Fallidos []string
	Total    int
	Fecha    time.Time
}

// NombresFallidos redacta los nombres de pruebas fallidas para un texto: hasta
// tres, citados como dato (vienen de la salida del comando de tests, que puede
// decir cualquier cosa), y «y N más» si hay más fallos de los que se nombran. Vacío
// si no se sabe ningún nombre.
func NombresFallidos(nombres []string, total int) string {
	var citados []string
	conocidos := 0 // los nombres en blanco no cuentan como fallos
	for _, n := range nombres {
		if strings.TrimSpace(n) == "" {
			continue
		}
		conocidos++
		if len(citados) < maxNombresTests {
			citados = append(citados, Citado(n))
		}
	}
	if len(citados) == 0 {
		return ""
	}
	s := strings.Join(citados, ", ")
	if mas := max(total, conocidos) - len(citados); mas > 0 {
		s += fmt.Sprintf(" y %d más", mas)
	}
	return s
}

// AlResultadoDeTests lleva a las sesiones que siguen la tarjeta el resultado de una
// corrida de tests:
//   - fallaron: aviso, alta si el agente estaba trabajando; normal si no;
//   - pasaron: se descarta el aviso de fallo si seguía pendiente y, si la sesión se
//     quedó con «fallaron», avisa de que vuelven a pasar.
//
// origen es la sesión que pidió la corrida ("" si no fue una sesión): ella ya tiene
// el resultado y no recibe aviso.
func (c *Canal) AlResultadoDeTests(tablero, tarjeta, origen string, r ResultadoTests) {
	if tablero == "" || tarjeta == "" {
		return
	}
	c.arrancar()
	c.mu.Lock()
	var destinos []Alcance
	for _, s := range c.subs {
		al := s.alcance
		if al.Tablero == tablero && al.Tarjeta == tarjeta && al.Sesion != origen {
			destinos = append(destinos, al)
		}
	}
	c.mu.Unlock()
	for _, al := range destinos {
		if r.Paso {
			resumen := fmt.Sprintf("Los tests de %s vuelven a pasar", tarjeta)
			if r.Resumen != "" {
				resumen += ": " + r.Resumen
			}
			c.resolverMalDeEntorno(al, claveTests, datosTestsFallo, &Aviso{Tipo: domain.AvisoTipoEntorno, Clave: claveTests,
				Prioridad: domain.PrioridadNormal, Resumen: resumen + ".", Ref: tarjeta, Fecha: r.Fecha, Cuenta: 1})
			continue
		}
		prio := domain.PrioridadNormal
		if al.trabajando() {
			prio = domain.PrioridadAlta
		}
		resumen := fmt.Sprintf("Los tests de %s fallaron", tarjeta)
		if r.Resumen != "" {
			resumen += ": " + r.Resumen
		}
		if n := NombresFallidos(r.Fallidos, r.Total); n != "" {
			resumen += " (" + n + ")"
		}
		c.registrar(al, Aviso{Tipo: domain.AvisoTipoEntorno, Clave: claveTests, Prioridad: prio,
			Resumen: resumen + ". Salida: env_logs con miembro «tests».", Ref: tarjeta, Fecha: r.Fecha,
			Datos: datosTestsFallo, Cuenta: 1})
	}
}
