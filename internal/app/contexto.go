package app

import (
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/antoniojosev/amnesia/internal/domain"
)

// LimiteContexto acota el texto de la tarjeta que devuelve card_get. En el
// arranque de una sesión, el tope de la sección de tarjeta lo da el
// presupuesto del paquete (memoria.Paquete).
const LimiteContexto = 6000

// ContextoTarjeta construye la sección de tarjeta del paquete de arranque y el
// texto de card_get. Prioriza lo accionable: qué hay que hacer, qué falta, qué se
// decidió y qué falló. Con limite > 0 (en caracteres) quita bloques enteros, del
// menos al más importante, hasta que cabe; limite 0 = sin tope.
func ContextoTarjeta(t domain.Tarjeta, tab domain.Tablero, limite int) string {
	var cab, decisiones, problemas, bitacora, guia strings.Builder
	col := t.Estado
	if c, ok := tab.Columna(t.Estado); ok {
		col = c.Nombre
	}
	fmt.Fprintf(&cab, "# Tarjeta %s: %s\n", t.ID, t.Titulo)
	fmt.Fprintf(&cab, "Tablero %s · columna %s", tab.Nombre, col)
	if t.Responsable != "" {
		fmt.Fprintf(&cab, " · responsable %s", t.Responsable)
	}
	if t.Bloqueada {
		fmt.Fprintf(&cab, " · BLOQUEADA (espera a %s)", strings.Join(t.EsperaA, ", "))
	}
	cab.WriteString("\n")
	if t.Padre != "" {
		fmt.Fprintf(&cab, "Subtarea de %s; integrarla en la madre lo hace una persona.\n", t.Padre)
	}
	for _, r := range t.Repos {
		fmt.Fprintf(&cab, "Repo %s · rama %s · base %s\n", r.Repo, r.Rama, r.Base)
	}

	if s, ok := t.SpecVigente(); ok {
		fmt.Fprintf(&cab, "\n## Qué (spec v%d)\n%s\n", s.Version, s.Que)
		if len(s.HechoCuando) > 0 {
			cab.WriteString("\n## Hecho cuando\n")
			for i, c := range s.HechoCuando {
				marca := " "
				if c.Marcada {
					marca = "x"
				}
				fmt.Fprintf(&cab, "%d. [%s] %s\n", i+1, marca, c.Texto)
			}
		}
		if s.Version > 1 {
			motivo := s.Motivo
			if motivo == "" {
				motivo = "sin motivo todavía: pregúntalo a la persona y guárdalo"
			}
			fmt.Fprintf(&cab, "\nLa spec cambió a v%d. Motivo: %s\n", s.Version, motivo)
		}
	}

	if len(t.Decisiones) > 0 {
		decisiones.WriteString("\n## Decisiones tomadas\n")
		for _, d := range ultimas(t.Decisiones, 8) {
			fmt.Fprintf(&decisiones, "- %s\n", domain.ConPorque(d.Que, d.PorQue))
		}
	}
	if len(t.Problemas) > 0 {
		problemas.WriteString("\n## Problemas encontrados\n")
		for _, p := range ultimas(t.Problemas, 6) {
			fmt.Fprintf(&problemas, "- %s (%s)\n", p.Texto, fecha(p.Ts))
		}
	}
	if len(t.Bitacora) > 0 {
		bitacora.WriteString("\n## Bitácora reciente\n")
		for _, e := range ultimas(t.Bitacora, 10) {
			fmt.Fprintf(&bitacora, "- %s %s: %s\n", fecha(e.Ts), autor(e.Autor), e.Texto)
		}
	}

	guia.WriteString("\n## Cómo trabajar con esta tarjeta\n")
	guia.WriteString("La tarjeta es la memoria de esta tarea; quien la retome en meses solo tendrá lo que quede escrito aquí. Usa las herramientas de amnesia mientras trabajas, no solo al final:\n")
	guia.WriteString("- card_decide cuando tomes una decisión no obvia (qué, por qué y qué alternativas descartaste).\n")
	guia.WriteString("- card_problem cuando encuentres un problema, riesgo o algo pendiente.\n")
	guia.WriteString("- card_note para hitos (\"migración escrita\", \"tests verdes\").\n")
	guia.WriteString("- card_check con el número de casilla cuando un criterio de \"Hecho cuando\" quede cumplido de verdad.\n")
	guia.WriteString("- spec_reason si la persona te explica por qué cambió la spec.\n")
	guia.WriteString("- subtask_create para repartir un trozo del trabajo en una tarjeta hija (con su propio worktree y rama); la lanza una persona con «Trabajar».\n")
	guia.WriteString("- card_status solo para pasar a revisión cuando todo esté hecho; a hecho la lleva una persona.\n")
	guia.WriteString(GuiaOtraTerminal)

	// De más a menos importante; al faltar espacio se quita desde el final.
	bloques := []*strings.Builder{&cab, &decisiones, &problemas, &bitacora, &guia}
	quitar := []int{3, 2, 1, 4} // bitácora, problemas, decisiones y por último la guía
	juntar := func() string {
		var b strings.Builder
		for _, x := range bloques {
			b.WriteString(x.String())
		}
		return b.String()
	}
	out := juntar()
	for _, i := range quitar {
		if limite <= 0 || utf8.RuneCountInString(out) <= limite {
			break
		}
		bloques[i] = &strings.Builder{}
		out = juntar()
	}
	if limite > 0 && utf8.RuneCountInString(out) > limite {
		const aviso = "\n…(recortado; la tarjeta completa está disponible por las herramientas de amnesia)\n"
		n := max(limite-utf8.RuneCountInString(aviso), 0)
		out = string([]rune(out)[:n]) + aviso
		if utf8.RuneCountInString(out) > limite { // tope tan chico que ni el aviso cabe
			out = string([]rune(out)[:limite])
		}
	}
	return out
}

// AvisoSpec devuelve el aviso para el siguiente prompt si la spec cambió desde
// la versión que la sesión ya vio. Vacío si no hay nada que avisar.
func AvisoSpec(t domain.Tarjeta, versionVista int) string {
	s, ok := t.SpecVigente()
	if !ok || s.Version <= versionVista {
		return ""
	}
	prev := domain.SpecVersion{}
	if versionVista >= 1 && versionVista <= len(t.Spec) {
		prev = t.Spec[versionVista-1]
	}
	añ, qu := DiffLineas(textoSpec(prev), textoSpec(s))
	var b strings.Builder
	fmt.Fprintf(&b, "La spec de %s cambió de v%d a v%d (+%d −%d líneas).\n", t.ID, versionVista, s.Version, añ, qu)
	if s.Motivo == "" {
		b.WriteString("No consta el motivo del cambio: pregúntalo antes de seguir y guárdalo en la tarjeta. Si nadie lo sabe, guarda \"motivo desconocido\".\n")
	} else {
		fmt.Fprintf(&b, "Motivo: %s\n", s.Motivo)
	}
	b.WriteString("\nSpec vigente:\n")
	b.WriteString(textoSpec(s))
	return b.String()
}

func ultimas[T any](xs []T, n int) []T {
	if len(xs) <= n {
		return xs
	}
	return xs[len(xs)-n:]
}

func fecha(t time.Time) string { return t.Local().Format("2006-01-02 15:04") }

func autor(a domain.Autor) string {
	switch a.Tipo {
	case domain.AutorAgente:
		return "agente"
	case domain.AutorCommit:
		if len(a.ID) > 7 {
			return "commit " + a.ID[:7]
		}
		return "commit " + a.ID
	}
	return a.ID
}
