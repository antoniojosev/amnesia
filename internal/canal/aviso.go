// Package canal lleva a cada sesión de agente lo que le pasó a lo que sigue
// (su tarjeta, su entorno, su hilo, las terminales de su workspace) mientras
// trabajaba. Un aviso es un hecho guardado en la memoria del workspace
// (memstore); el canal decide cuál se guarda, cómo se agrupa, cuándo deja de
// aplicar y cuánto se entrega de una vez.
//
// Este archivo son las reglas puras (agrupar, descartar, repartir el
// presupuesto y dar forma al texto); canal.go es el servicio con el
// almacenamiento y suscriptor.go lo que escucha cada sesión.
package canal

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/antoniojosev/amnesia/internal/domain"
)

// Aviso es un aviso del canal.
type Aviso = domain.AvisoCanal

// Presupuesto por defecto (canal.max_por_hora y canal.max_tokens en config.yaml).
const (
	MaxPorHoraPorDefecto = 6
	MaxTokensPorDefecto  = 400
)

// Caducidad es cuánto vive un aviso pendiente: pasado ese tiempo ya no es una
// novedad y se descarta en vez de entregarse.
const Caducidad = 24 * time.Hour

// reservaPista son los tokens que se guardan, en el tope de cada entrega, para
// la pista de cómo pedir el detalle en la línea de resumen.
const reservaPista = 24

// maxResumen acota el texto de un aviso (en runas): un aviso es una línea, el
// detalle se pide con la herramienta.
const maxResumen = 280

// Presupuesto es lo que se le entrega a una sesión como máximo.
type Presupuesto struct {
	// MaxPorHora es cuántos avisos con su texto se le dan en una hora corrida.
	MaxPorHora int
	// MaxTokens acota cada entrega (estimado: un token cada cuatro caracteres).
	MaxTokens int
}

// ConDefectos rellena con los valores por defecto lo que valga cero o menos.
func (p Presupuesto) ConDefectos() Presupuesto {
	if p.MaxPorHora <= 0 {
		p.MaxPorHora = MaxPorHoraPorDefecto
	}
	if p.MaxTokens <= 0 {
		p.MaxTokens = MaxTokensPorDefecto
	}
	return p
}

// Tokens estima los tokens de un texto: uno cada cuatro caracteres, por arriba.
func Tokens(s string) int { return (utf8.RuneCountInString(s) + 3) / 4 }

// Vista es lo que la sesión ya sabe y puede dejar sin efecto un aviso.
type Vista struct {
	// SpecVista es la última versión de la spec que la sesión recibió (0 = no se sabe).
	SpecVista int
}

// Vigencia dice qué hacer con un aviso pendiente antes de entregarlo.
type Vigencia int

const (
	// Vigente: sigue valiendo, se entrega.
	Vigente Vigencia = iota
	// YaVisto: la sesión ya lo supo por otro camino (la spec que recibió con su
	// mensaje); se da por entregado sin repetirlo ni gastar cuota.
	YaVisto
	// Caduco: pasó demasiado tiempo para que sea una novedad; se descarta.
	Caduco
)

// Evaluar dice si el aviso sigue valiendo para la sesión.
func Evaluar(a Aviso, v Vista, ahora time.Time) Vigencia {
	if !a.Fecha.IsZero() && ahora.Sub(a.Fecha) > Caducidad {
		return Caduco
	}
	if a.Tipo == domain.AvisoTipoSpec && v.SpecVista > 0 {
		if n, err := strconv.Atoi(a.Datos); err == nil && n <= v.SpecVista {
			return YaVisto
		}
	}
	return Vigente
}

// Fusionar suma un aviso nuevo al pendiente de su misma clave: queda el texto
// más nuevo, la cuenta de cambios y, salvo en las columnas (donde manda a dónde
// fue al final), la prioridad más alta. ok=false: los cambios se anulan entre sí
// (la tarjeta volvió a la columna de la que salió) y no queda nada que avisar.
func Fusionar(previo, nuevo Aviso) (Aviso, bool) {
	if esMandado(previo) && !esMandado(nuevo) {
		return previo, true // lo que una persona mandó a propósito no lo pisa un aviso automático de la misma terminal
	}
	f := nuevo
	f.ID, f.Sesion = previo.ID, previo.Sesion
	f.Cuenta = max(previo.Cuenta, 1) + max(nuevo.Cuenta, 1)
	if esMandado(nuevo) {
		f.Cuenta = 1 // la salida mandada más nueva sustituye a la anterior: no son «cambios seguidos»
	}
	switch nuevo.Tipo {
	case domain.AvisoTipoColumna:
		p, n := leerColumnas(previo.Datos), leerColumnas(nuevo.Datos)
		if p.De == n.A {
			return Aviso{}, false
		}
		n.De, n.NombreDe = p.De, p.NombreDe
		f.Datos = n.codificar()
		f.Resumen = ResumenColumna(nuevo.Ref, n.NombreDe, n.NombreA, nuevo.Prioridad)
	default:
		if previo.Prioridad.Peso() < nuevo.Prioridad.Peso() {
			f.Prioridad = previo.Prioridad
		}
	}
	return f, true
}

// datosColumna es el estado de un aviso de columna: de dónde salió la tarjeta y
// adónde llegó (ids para comparar, nombres para el texto).
type datosColumna struct {
	De       string `json:"de"`
	A        string `json:"a"`
	NombreDe string `json:"nde,omitempty"`
	NombreA  string `json:"na,omitempty"`
}

func (d datosColumna) codificar() string {
	b, _ := json.Marshal(d)
	return string(b)
}

func leerColumnas(datos string) datosColumna {
	var d datosColumna
	_ = json.Unmarshal([]byte(datos), &d)
	return d
}

// ResumenColumna es el texto de un cambio de columna.
func ResumenColumna(tarjeta, de, a string, p domain.PrioridadAviso) string {
	s := fmt.Sprintf("%s pasó de «%s» a «%s».", tarjeta, de, a)
	if p == domain.PrioridadAlta {
		s += " Revisa si lo que estás haciendo sigue valiendo."
	}
	return s
}

// recortar deja un texto en una línea de a lo sumo max runas.
func recortar(s string, max int) string {
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	r := []rune(s)
	return strings.TrimSpace(string(r[:max-1])) + "…"
}

// Linea es el aviso como lo lee el agente.
func Linea(a Aviso) string {
	s := "- [" + string(a.Prioridad) + "] " + a.Resumen
	if a.Cuenta > 1 {
		s += fmt.Sprintf(" (%d cambios seguidos)", a.Cuenta)
	}
	if salida, ok := Mandado(a); ok {
		s += "\n" + cuerpoMandado(salida)
	}
	return s
}

// Entrega es lo que se le da a una sesión en un momento: los avisos que caben,
// con su texto, y el resto, que solo va contado en una línea.
type Entrega struct {
	Completos []Aviso `json:"avisos"`
	Resumidos []Aviso `json:"resumidos"`
}

// Vacia dice si no hay nada que entregar.
func (e Entrega) Vacia() bool { return len(e.Completos) == 0 && len(e.Resumidos) == 0 }

const cabecera = "Avisos de amnesia desde tu último mensaje:"

// lineaResumen cuenta los avisos que no cupieron; pista dice cómo pedir el detalle.
func lineaResumen(resumidos []Aviso, pista string) string {
	var tipos []string
	vistos := map[string]bool{}
	for _, a := range resumidos {
		if !vistos[a.Tipo] {
			vistos[a.Tipo] = true
			tipos = append(tipos, a.Tipo)
		}
	}
	plural := "s"
	if len(resumidos) == 1 {
		plural = ""
	}
	s := fmt.Sprintf("Y %d aviso%s más sin detalle por el límite (%s)", len(resumidos), plural, strings.Join(tipos, ", "))
	if pista != "" {
		s += ": " + pista
	}
	return s + "."
}

// Texto es la entrega como se le inyecta al agente; vacío si no hay nada.
// pista dice cómo pedir el detalle de los resumidos.
func (e Entrega) Texto(pista string) string {
	if e.Vacia() {
		return ""
	}
	var b strings.Builder
	b.WriteString(cabecera + "\n")
	for _, a := range e.Completos {
		b.WriteString(Linea(a) + "\n")
	}
	if len(e.Resumidos) > 0 {
		b.WriteString(lineaResumen(e.Resumidos, pista) + "\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

// cabeceraInmediata encabeza lo que llega al momento, sin esperar al siguiente
// mensaje de la persona.
const cabeceraInmediata = "Aviso urgente de amnesia (te llega ahora, sin esperar a tu siguiente mensaje):"

// TextoInmediato es la entrega como llega al agente por el canal de entrega
// inmediata: lo mismo que Texto, con otra cabecera. Vacío si no hay nada.
func (e Entrega) TextoInmediato(pista string) string {
	t := e.Texto(pista)
	if t == "" {
		return ""
	}
	return cabeceraInmediata + strings.TrimPrefix(t, cabecera)
}

// ordenar deja los avisos por prioridad (la alta primero) y, a igual
// prioridad, por antigüedad.
func ordenar(as []Aviso) []Aviso {
	out := append([]Aviso(nil), as...)
	sort.SliceStable(out, func(i, j int) bool {
		if pi, pj := out[i].Prioridad.Peso(), out[j].Prioridad.Peso(); pi != pj {
			return pi < pj
		}
		if !out[i].Fecha.Equal(out[j].Fecha) {
			return out[i].Fecha.Before(out[j].Fecha)
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// Seleccionar reparte los avisos pendientes: da con su texto los más
// importantes mientras quede cuota en la hora (yaEntregados son los que ya se le
// dieron enteros en la última hora) y quepan en MaxTokens, y deja el resto para
// la línea de resumen. La línea de resumen también entra en el tope de tokens.
func Seleccionar(pendientes []Aviso, yaEntregados int, p Presupuesto) Entrega {
	p = p.ConDefectos()
	cuota := max(p.MaxPorHora-yaEntregados, 0)
	var e Entrega
	conCuota := 0 // los completos que gastan cuota (todos menos los mandados)
	usados := Tokens(cabecera)
	for _, a := range ordenar(pendientes) {
		coste := Tokens(Linea(a))
		if esMandado(a) {
			// Lo pidió una persona: va entero y fuera del presupuesto (ni gasta la cuota ni los tokens de
			// los demás avisos: su tamaño ya lo acota NuevoMandado).
			e.Completos = append(e.Completos, a)
			continue
		}
		if conCuota < cuota && usados+coste <= p.MaxTokens {
			e.Completos = append(e.Completos, a)
			conCuota++
			usados += coste
			continue
		}
		e.Resumidos = append(e.Resumidos, a)
	}
	// La línea de resumen también gasta tokens: si no cabe, cede el último de los completos.
	for len(e.Resumidos) > 0 && usados+Tokens(lineaResumen(e.Resumidos, ""))+reservaPista > p.MaxTokens {
		k := len(e.Completos) - 1
		for k >= 0 && esMandado(e.Completos[k]) {
			k-- // el último que no sea una salida mandada: esa nunca se resume
		}
		if k < 0 {
			break
		}
		ced := e.Completos[k]
		e.Completos = append(e.Completos[:k], e.Completos[k+1:]...)
		e.Resumidos = append([]Aviso{ced}, e.Resumidos...)
		usados -= Tokens(Linea(ced))
	}
	return e
}
