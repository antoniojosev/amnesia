package datos

import (
	"context"
	"encoding/json"
	"fmt"
	"time"
)

// Conteo es cuántas filas tiene una tabla.
type Conteo struct {
	// Tabla es el nombre completo (esquema.tabla en postgres).
	Tabla string `json:"tabla"`
	Filas int64  `json:"filas"`
	// Error dice por qué no se pudo contar (Filas vale -1).
	Error string `json:"error,omitempty"`
}

// ConsultaFoto es el resultado de una de las consultas propias de una foto.
type ConsultaFoto struct {
	SQL       string     `json:"sql"`
	Resultado *Resultado `json:"resultado,omitempty"`
	Error     string     `json:"error,omitempty"`
}

// Foto es el estado de la base en un momento: las filas de cada tabla y el
// resultado de las consultas que la persona quiso mirar. Es lo que se compara
// antes y después de una petición. Vive en memoria.
type Foto struct {
	ID       string    `json:"id"`
	Conexion string    `json:"conexion"`
	Tomada   time.Time `json:"tomada"`
	Conteos  []Conteo  `json:"conteos"`
	// Omitidas son las tablas que no se contaron por pasar de MaxTablasConteo.
	Omitidas  int            `json:"omitidas,omitempty"`
	Consultas []ConsultaFoto `json:"consultas,omitempty"`

	// origen es la conexión de la que se tomó: comparar contra otra (el nombre se
	// reutilizó) no tiene sentido. No sale en JSON.
	origen *Conexion
}

// CambioConteo es una tabla cuyo número de filas cambió.
type CambioConteo struct {
	Tabla   string `json:"tabla"`
	Antes   int64  `json:"antes"`
	Despues int64  `json:"despues"`
	Delta   int64  `json:"delta"`
	// Nueva y Quitada: la tabla no estaba antes o ya no está.
	Nueva   bool `json:"nueva,omitempty"`
	Quitada bool `json:"quitada,omitempty"`
}

// CambioConsulta es lo que cambió en el resultado de una consulta propia.
type CambioConsulta struct {
	SQL       string  `json:"sql"`
	Agregadas [][]any `json:"agregadas,omitempty"`
	Quitadas  [][]any `json:"quitadas,omitempty"`
	// MasAgregadas y MasQuitadas son las que no se listan por pasar de MaxCambiosPorConsulta.
	MasAgregadas int `json:"mas_agregadas,omitempty"`
	MasQuitadas  int `json:"mas_quitadas,omitempty"`
	// Aproximada: algún lado tenía más filas de las que se comparan.
	Aproximada bool   `json:"aproximada,omitempty"`
	Error      string `json:"error,omitempty"`
}

// Diferencia es lo que cambió entre dos fotos.
type Diferencia struct {
	SinCambios bool             `json:"sin_cambios"`
	Conteos    []CambioConteo   `json:"conteos,omitempty"`
	Consultas  []CambioConsulta `json:"consultas,omitempty"`
}

// Tomar saca una foto de la base: cuenta las filas de cada tabla (hasta
// MaxTablasConteo) y ejecuta las consultas dadas, todas de solo lectura. No la
// guarda; el ID lo pone quien la guarda.
func (c *Conexion) Tomar(ctx context.Context, consultas []string) (Foto, error) {
	if len(consultas) > MaxConsultasFoto {
		return Foto{}, fmt.Errorf("%w: una foto admite hasta %d consultas", ErrSentencia, MaxConsultasFoto)
	}
	for _, q := range consultas {
		if err := sentenciaValida(q); err != nil {
			return Foto{}, err
		}
	}
	tablas, err := c.Tablas(ctx)
	if err != nil {
		return Foto{}, err
	}
	f := Foto{Conexion: c.info.Nombre, Tomada: time.Now().UTC(), Conteos: []Conteo{}}
	for _, t := range tablas {
		if t.Tipo != "tabla" {
			continue // contar una vista puede costar lo que cuesta la vista
		}
		if len(f.Conteos) >= MaxTablasConteo {
			f.Omitidas++
			continue
		}
		nombre := t.Nombre
		if t.Esquema != "" {
			nombre = t.Esquema + "." + t.Nombre
		}
		cuenta := Conteo{Tabla: nombre}
		cctx, cancelar := context.WithTimeout(ctx, PlazoPorDefecto)
		res, err := c.consultar(cctx, "SELECT count(*) FROM "+c.nombreTabla(t), 1)
		cancelar()
		if ctx.Err() != nil { // se acabó el plazo total (o se fue quien pidió): la foto no vale
			return Foto{}, fmt.Errorf("la foto no terminó: %w", ctx.Err())
		}
		switch {
		case err != nil:
			cuenta.Filas, cuenta.Error = -1, err.Error()
		case len(res.Filas) == 1 && len(res.Filas[0]) == 1:
			cuenta.Filas = entero(res.Filas[0][0])
		default:
			cuenta.Filas, cuenta.Error = -1, "la base no devolvió un conteo"
		}
		f.Conteos = append(f.Conteos, cuenta)
	}
	for _, q := range consultas {
		cf := ConsultaFoto{SQL: q}
		cctx, cancelar := context.WithTimeout(ctx, PlazoPorDefecto)
		res, err := c.consultar(cctx, q, MaxFilasFoto)
		cancelar()
		if ctx.Err() != nil {
			return Foto{}, fmt.Errorf("la foto no terminó: %w", ctx.Err())
		}
		if err != nil {
			cf.Error = err.Error()
		} else {
			cf.Resultado = &res
		}
		f.Consultas = append(f.Consultas, cf)
	}
	return f, nil
}

// entero lee un conteo: según la base llega como entero, texto o decimal.
func entero(v any) int64 {
	switch x := v.(type) {
	case int64:
		return x
	case float64:
		return int64(x)
	case string:
		var n int64
		if _, err := fmt.Sscan(x, &n); err == nil {
			return n
		}
	}
	return -1
}

// Diferir compara dos fotos de la misma conexión: las tablas cuyo número de
// filas cambió y, de cada consulta propia, las filas que aparecieron y las que
// desaparecieron (las filas se comparan como un conjunto con repetidos: una fila
// que se modifica sale como una quitada y una agregada).
func Diferir(antes, despues Foto) Diferencia {
	var d Diferencia
	porTabla := map[string]Conteo{}
	for _, c := range antes.Conteos {
		porTabla[c.Tabla] = c
	}
	vistas := map[string]bool{}
	for _, c := range despues.Conteos {
		vistas[c.Tabla] = true
		a, habia := porTabla[c.Tabla]
		if habia && a.Filas == c.Filas {
			continue
		}
		if c.Filas < 0 || (habia && a.Filas < 0) { // no se pudo contar de un lado: no hay delta fiable
			continue
		}
		// Una tabla nueva parte de cero (a es el valor cero de Conteo).
		d.Conteos = append(d.Conteos, CambioConteo{Tabla: c.Tabla, Antes: a.Filas, Despues: c.Filas, Delta: c.Filas - a.Filas, Nueva: !habia})
	}
	for _, c := range antes.Conteos {
		if !vistas[c.Tabla] && c.Filas >= 0 {
			d.Conteos = append(d.Conteos, CambioConteo{Tabla: c.Tabla, Antes: c.Filas, Despues: 0, Delta: -c.Filas, Quitada: true})
		}
	}
	for i, q := range despues.Consultas {
		if i >= len(antes.Consultas) || antes.Consultas[i].SQL != q.SQL {
			continue
		}
		a := antes.Consultas[i]
		cam := CambioConsulta{SQL: q.SQL}
		switch {
		case a.Error != "" || q.Error != "":
			cam.Error = a.Error
			if q.Error != "" {
				cam.Error = q.Error
			}
			d.Consultas = append(d.Consultas, cam)
			continue
		case a.Resultado == nil || q.Resultado == nil:
			continue
		}
		cam.Aproximada = a.Resultado.Truncado || q.Resultado.Truncado
		quitadas, agregadas := restar(a.Resultado.Filas, q.Resultado.Filas)
		cam.Quitadas, cam.MasQuitadas = acotar(quitadas)
		cam.Agregadas, cam.MasAgregadas = acotar(agregadas)
		if len(quitadas) > 0 || len(agregadas) > 0 {
			d.Consultas = append(d.Consultas, cam)
		}
	}
	d.SinCambios = len(d.Conteos) == 0 && len(d.Consultas) == 0
	return d
}

// restar devuelve las filas de a que ya no están en b y las de b que no estaban en a.
func restar(a, b [][]any) (quitadas, agregadas [][]any) {
	cuenta := map[string]int{}
	for _, f := range a {
		cuenta[claveFila(f)]++
	}
	for _, f := range b {
		k := claveFila(f)
		if cuenta[k] > 0 {
			cuenta[k]--
			continue
		}
		agregadas = append(agregadas, f)
	}
	// Lo que queda sin emparejar de a, en su orden.
	for _, f := range a {
		k := claveFila(f)
		if cuenta[k] > 0 {
			cuenta[k]--
			quitadas = append(quitadas, f)
		}
	}
	return quitadas, agregadas
}

func claveFila(f []any) string {
	b, _ := json.Marshal(f)
	return string(b)
}

func acotar(filas [][]any) ([][]any, int) {
	if len(filas) <= MaxCambiosPorConsulta {
		return filas, 0
	}
	return filas[:MaxCambiosPorConsulta], len(filas) - MaxCambiosPorConsulta
}
