package cliente

import (
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/transport/httpapi"
)

// ImprimirTableros escribe la tabla de tableros.
func ImprimirTableros(w io.Writer, ts []httpapi.TableroResumen) {
	if len(ts) == 0 {
		fmt.Fprintln(w, "No hay tableros. Crea uno con: amnesia board new <id> --prefijo XX --personas a,b")
		return
	}
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tPREFIJO\tNOMBRE\tCURSOR")
	for _, t := range ts {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%d\n", t.ID, t.Prefijo, t.Nombre, t.Cursor)
	}
	tw.Flush()
}

// ImprimirTarjetas escribe la tabla compacta de tarjetas.
func ImprimirTarjetas(w io.Writer, ts []httpapi.TarjetaResumen) {
	if len(ts) == 0 {
		fmt.Fprintln(w, "No hay tarjetas.")
		return
	}
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tCOLUMNA\t \tTÍTULO\tSPEC\tPEND.")
	for _, t := range ts {
		marca := " "
		if t.Bloqueada {
			marca = "●"
		}
		spec := "-"
		if t.SpecVersion > 0 {
			spec = fmt.Sprintf("v%d", t.SpecVersion)
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%d\n", t.ID, t.Estado, marca, t.Titulo, spec, t.CasillasPendientes)
	}
	tw.Flush()
}

func hora(t time.Time) string { return t.Local().Format("2006-01-02 15:04") }

// corto da los primeros 8 caracteres de un id de sesión.
func corto(id string) string {
	if r := []rune(id); len(r) > 8 {
		return string(r[:8])
	}
	return id
}

// quien da el autor en forma legible: persona, agente de <persona> (sesión x),
// cierre (sesión x), commit sha (persona) o amnesia.
func quien(a domain.Autor) string {
	switch a.Tipo {
	case domain.AutorAgente:
		if sesion, ok := strings.CutPrefix(a.ID, "cierre:"); ok {
			return fmt.Sprintf("cierre (sesión %s)", corto(sesion))
		}
		if a.Persona == "" {
			return fmt.Sprintf("agente (sesión %s)", corto(a.ID))
		}
		return fmt.Sprintf("agente de %s (sesión %s)", a.Persona, corto(a.ID))
	case domain.AutorCommit:
		if a.Persona == "" {
			return "commit " + corto(a.ID)
		}
		return fmt.Sprintf("commit %s (%s)", corto(a.ID), a.Persona)
	case domain.AutorSistema:
		if a.ID == "" {
			return "sistema"
		}
		return a.ID
	}
	return a.ID
}

// ImprimirTarjeta escribe la tarjeta en texto legible.
func ImprimirTarjeta(w io.Writer, t domain.Tarjeta) {
	fmt.Fprintf(w, "%s  %s\n", t.ID, t.Titulo)
	linea := fmt.Sprintf("columna: %s", t.Estado)
	if t.Responsable != "" {
		linea += "  responsable: " + t.Responsable
	}
	if t.Prioridad != "" {
		linea += "  prioridad: " + t.Prioridad
	}
	if t.Modelo != "" {
		linea += "  modelo: " + t.Modelo
	}
	if t.Bloqueada {
		linea += "  ● BLOQUEADA"
		if len(t.EsperaA) > 0 {
			linea += " (espera a " + strings.Join(t.EsperaA, ", ") + ")"
		}
	}
	fmt.Fprintln(w, linea)
	if t.Padre != "" {
		fmt.Fprintln(w, "subtarea de:", t.Padre)
	}
	if t.Origen.Tipo != "" {
		o := "origen: " + t.Origen.Tipo
		if t.Origen.URL != "" {
			o += " " + t.Origen.URL
		}
		fmt.Fprintln(w, o)
	}
	if len(t.Etiquetas) > 0 {
		fmt.Fprintln(w, "etiquetas:", strings.Join(t.Etiquetas, ", "))
	}

	if s, ok := t.SpecVigente(); ok {
		fmt.Fprintf(w, "\n== Spec vigente (v%d) ==\n%s\n", s.Version, strings.TrimSpace(s.Que))
		if len(s.HechoCuando) > 0 {
			fmt.Fprintln(w, "\nHecho cuando:")
			for i, c := range s.HechoCuando {
				caja := " "
				if c.Marcada {
					caja = "x"
				}
				fmt.Fprintf(w, "  %d. [%s] %s\n", i+1, caja, c.Texto)
			}
		}
		fmt.Fprintln(w, "\n== Versiones ==")
		for _, v := range t.Spec {
			motivo := v.Motivo
			switch {
			case v.Version == 1 && motivo == "":
				motivo = "(versión inicial)"
			case motivo == "":
				motivo = "(motivo pendiente)"
			}
			fmt.Fprintf(w, "  v%d  %s  %s  %s\n", v.Version, hora(v.Ts), quien(v.Autor), motivo)
		}
	} else {
		fmt.Fprintln(w, "\n(sin spec)")
	}
	if len(t.Decisiones) > 0 {
		fmt.Fprintln(w, "\n== Decisiones ==")
		for _, d := range t.Decisiones {
			fmt.Fprintf(w, "  - %s\n    porque: %s\n", d.Que, d.PorQue)
			if len(d.Alternativas) > 0 {
				fmt.Fprintf(w, "    alternativas: %s\n", strings.Join(d.Alternativas, "; "))
			}
		}
	}
	if len(t.Repos) > 0 {
		fmt.Fprintln(w, "\n== Repos ==")
		for _, r := range t.Repos {
			if r.Rama == "" { // se trabajó en la carpeta del repo (sin git o sin commits)
				fmt.Fprintf(w, "  %s  sin worktree  %s\n", r.Repo, r.Worktree)
				continue
			}
			fmt.Fprintf(w, "  %s  rama %s  base %s  %s\n", r.Repo, r.Rama, r.Base, r.Worktree)
		}
	}
	if len(t.Sesiones) > 0 {
		fmt.Fprintln(w, "\n== Sesiones ==")
		for _, se := range t.Sesiones {
			fin := "en curso"
			if !se.Fin.IsZero() {
				fin = se.Resultado + " " + hora(se.Fin)
			}
			fmt.Fprintf(w, "  %s  %s  %s  %s\n", se.Agente, se.ID, hora(se.Inicio), fin)
		}
	}
	if len(t.Problemas) > 0 {
		fmt.Fprintln(w, "\n== Problemas ==")
		for _, p := range t.Problemas {
			fmt.Fprintf(w, "  %s  %s: %s\n", hora(p.Ts), quien(p.Autor), p.Texto)
		}
	}
	if len(t.Bitacora) > 0 {
		fmt.Fprintln(w, "\n== Bitácora ==")
		for _, b := range t.Bitacora {
			fmt.Fprintf(w, "  %s  %s: %s\n", hora(b.Ts), quien(b.Autor), b.Texto)
		}
	}
}

// ResumenSpec da la línea de resultado de pegar una spec.
func ResumenSpec(r httpapi.Respuesta) string {
	if r.Spec == nil || !r.Spec.Cambio {
		return "sin cambios"
	}
	return fmt.Sprintf("spec v%d: +%d −%d", r.Spec.Version, r.Spec.Anadidas, r.Spec.Quitadas)
}

// ImprimirHijas escribe la tabla de las subtareas de una tarjeta: columna, qué
// hace su agente, qué dice el sensor de su terminal y cuántos archivos toca; debajo,
// los archivos que dos subtareas tocan a la vez.
func ImprimirHijas(w io.Writer, hs []app.Hija) {
	if len(hs) == 0 {
		fmt.Fprintln(w, "Sin subtareas.")
		return
	}
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tCOLUMNA\tAGENTE\tSENSOR\tARCHIVOS\tTÍTULO")
	for _, h := range hs {
		agente, sen := h.Agente, "-"
		if agente == "" {
			agente = "-"
		}
		if h.Sensor != nil {
			switch {
			case h.Sensor.Agente != "":
				sen = h.Sensor.Agente
			case h.Sensor.Comando != "":
				sen = h.Sensor.Comando
			}
		}
		marca := ""
		if len(h.Comparte) > 0 {
			marca = " ⚠"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%d%s\t%s\n", h.ID, h.Estado, agente, sen, len(h.Archivos), marca, h.Titulo)
	}
	tw.Flush()
	for _, h := range hs {
		for _, c := range h.Comparte {
			fmt.Fprintf(w, "⚠ %s toca %s, como %s\n", h.ID, c.Archivo, strings.Join(c.Con, ", "))
		}
	}
}
