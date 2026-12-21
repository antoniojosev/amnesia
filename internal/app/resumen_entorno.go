package app

import (
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/antoniojosev/amnesia/internal/canal"
	"github.com/antoniojosev/amnesia/internal/domain"
)

// maxObservadosResumen acota los miembros observados que lista ResumenEntorno.
const maxObservadosResumen = 8

// El entorno le llega a un agente en dos niveles:
//
//   - la señal mínima (SenalEntorno): hasta tres líneas fechadas y solo cuando hay
//     algo (el entorno cayó, fallan los tests, hay errores nuevos desde que
//     empezó la sesión), sin direcciones ni puertos. Es lo que entra en el
//     contexto de arranque y en el de la terminal, por el selector del canal;
//   - el detalle (ResumenEntorno): lo que da la herramienta env_status cuando el
//     agente lo pide, con las direcciones y todo lo que hay corriendo.

// maxLineasSenalEntorno acota la señal mínima del entorno.
const maxLineasSenalEntorno = 3

// TestsVistos es el último resultado de tests de una tarjeta.
type TestsVistos struct {
	Cuando time.Time
	Paso   bool
	// Resumen es el conteo sin prefijo («41 ok, 1 falló»).
	Resumen  string
	Fallidos []string
	// Total es cuántas pruebas fallaron (puede ser mayor que los nombres conocidos).
	Total int
}

// DatosSenalEntorno es lo que se sabe del entorno de una tarjeta para decidir qué
// señal merece.
type DatosSenalEntorno struct {
	// Estado y Motivo son los del entorno; Desde, cuándo quedó en ese estado (cero:
	// se usa la hora de la lectura).
	Estado, Motivo string
	Desde          time.Time
	// Tests es el último resultado de tests (nil si no se corrieron).
	Tests *TestsVistos
	// ErroresNuevos son los errores sin resolver vistos desde que empezó la sesión
	// y Ultimo, cuándo fue el último.
	ErroresNuevos int
	Ultimo        time.Time
}

// direccion reconoce lo que no debe salir en una señal: URL, direcciones de la
// máquina y puertos.
var direccion = regexp.MustCompile(`(?i)https?://\S+|\b(?:[a-z0-9-]+\.)*localhost\b(?::\d+)?|\b127(?:\.\d{1,3}){3}(?::\d+)?|\b0\.0\.0\.0(?::\d+)?|\[::1\](?::\d+)?|\bpuertos?\s+\d+|\b[a-z][a-z0-9-]*(?:\.[a-z0-9-]+)+:\d{2,5}\b|(?:^|\s):\d{2,5}\b`)

// enPuerto es la frase con que el vigilante del entorno dice que la app dejó de
// responder: se conserva sin el número.
var enPuerto = regexp.MustCompile(`(?i)\ben el puerto \d+`)

// sinDireccion quita de un texto las URL, las direcciones locales y los puertos.
func sinDireccion(s string) string {
	s = enPuerto.ReplaceAllString(s, "en su puerto")
	s = direccion.ReplaceAllString(s, "")
	return strings.Join(strings.Fields(s), " ")
}

func hora(t time.Time) string { return t.Local().Format("15:04") }

// SenalEntorno es la señal mínima del entorno: una línea por cada cosa que está
// mal (hasta tres), cada una con su hora, y ninguna si no hay nada. No lleva URL,
// puerto, variables ni líneas de log: para eso está env_status.
func SenalEntorno(d DatosSenalEntorno, ahora time.Time) []string {
	var out []string
	if d.Estado == domain.EntornoCaido {
		cuando := d.Desde
		if cuando.IsZero() {
			cuando = ahora
		}
		l := "[" + hora(cuando) + "] Entorno caído"
		if m := strings.TrimRight(sinDireccion(d.Motivo), ". "); m != "" {
			l += ": " + m
		}
		out = append(out, l+".")
	}
	if t := d.Tests; t != nil && !t.Paso {
		cuando := t.Cuando
		if cuando.IsZero() {
			cuando = ahora
		}
		l := "[" + hora(cuando) + "] Tests fallidos"
		if t.Resumen != "" {
			l += ": " + t.Resumen
		}
		if n := canal.NombresFallidos(t.Fallidos, t.Total); n != "" {
			l += " (" + n + ")"
		}
		out = append(out, l+".")
	}
	if d.ErroresNuevos > 0 {
		cuando := d.Ultimo
		if cuando.IsZero() {
			cuando = ahora
		}
		out = append(out, fmt.Sprintf("[%s] Errores nuevos desde que empezó la sesión: %d (env_errors).", hora(cuando), d.ErroresNuevos))
	}
	if len(out) > maxLineasSenalEntorno {
		out = out[:maxLineasSenalEntorno]
	}
	return out
}

// HechoEntorno es lo que el entorno le dice al selector del canal: hay algo mal si
// la señal tiene líneas, y esas líneas son la señal.
func HechoEntorno(d DatosSenalEntorno, ahora time.Time) canal.Hecho {
	ls := SenalEntorno(d, ahora)
	return canal.Hecho{Mal: len(ls) > 0, Lineas: ls}
}

// ResumenEntorno es el detalle del entorno de una tarjeta: cuenta en texto, para
// un agente, estado, direcciones, lo que amnesia lanzó, lo que observa, las
// acciones del manifiesto y los avisos. No incluye variables de entorno, el DSN
// de errores ni nada del log: solo lo que sirve para decidir el siguiente paso.
// Es lo que devuelve env_status; en el contexto solo entra la señal mínima
// (SenalEntorno).
func ResumenEntorno(en domain.Entorno) string {
	var b strings.Builder
	titulo := "Entorno"
	if en.Slug != "" {
		titulo += " " + en.Slug
	}
	if en.Repo != "" {
		titulo += " (repo " + en.Repo + ")"
	}
	estado := en.Estado
	if estado == "" {
		estado = domain.EntornoVacio
	}
	fmt.Fprintf(&b, "%s: %s\n", titulo, estado)
	if en.Motivo != "" {
		fmt.Fprintf(&b, "Motivo: %s\n", en.Motivo)
	}
	if en.URL != "" {
		fmt.Fprintf(&b, "URL: %s\n", en.URL)
	}
	if en.App != nil && en.App.URL != "" && en.App.URL != en.URL {
		fmt.Fprintf(&b, "App directa: %s\n", en.App.URL)
	}
	for _, l := range en.Lanzados {
		fmt.Fprintf(&b, "Lanzado por amnesia: %s [%s]%s\n", l.Nombre, l.Tipo, puertosTexto(l.Puertos))
	}
	for i, m := range en.Observados {
		if i == maxObservadosResumen {
			fmt.Fprintf(&b, "Observados: y %d más\n", len(en.Observados)-i)
			break
		}
		nombre := m.Nombre
		if nombre == "" {
			nombre = m.Comando
		}
		if m.Tipo == domain.MiembroContenedor {
			fmt.Fprintf(&b, "Observado: contenedor %s%s\n", nombre, puertosTexto(m.Puertos))
		} else {
			fmt.Fprintf(&b, "Observado: pid %d %s%s\n", m.PID, nombre, puertosTexto(m.Puertos))
		}
	}
	if len(en.Acciones) > 0 {
		fmt.Fprintf(&b, "Acciones (env_action): %s\n", strings.Join(en.Acciones, ", "))
	}
	if e := en.Errores; e != nil && e.Proveedor != "" {
		fmt.Fprintf(&b, "Errores: %s", e.Proveedor)
		if e.Panel != "" {
			fmt.Fprintf(&b, " · panel %s", e.Panel)
		}
		b.WriteString(" (env_errors da el resumen)\n")
	}
	if n := len(en.Snapshots); n > 0 {
		fmt.Fprintf(&b, "Snapshots: %d (env_snapshot los lista)\n", n)
	}
	for _, a := range en.Avisos {
		fmt.Fprintf(&b, "Aviso: %s\n", a)
	}
	return b.String()
}

func puertosTexto(ps []int) string {
	if len(ps) == 0 {
		return ""
	}
	t := make([]string, len(ps))
	for i, p := range ps {
		t[i] = fmt.Sprint(p)
	}
	return " puertos " + strings.Join(t, ",")
}
