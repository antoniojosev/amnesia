// Package mdexport proyecta las tarjetas a ficheros markdown (uno por tarjeta)
// para versionarlos con git. La salida es determinista: el mismo input da los
// mismos bytes, así un commit solo recoge cambios reales.
package mdexport

import (
	"bytes"
	"fmt"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/antoniojosev/amnesia/internal/domain"
)

const formatoTs = time.RFC3339

// Renderizar devuelve la tarjeta como markdown con frontmatter YAML.
func Renderizar(t domain.Tarjeta, tab domain.Tablero) []byte {
	var b bytes.Buffer
	b.WriteString("---\n")
	b.Write(frontmatter(t, tab))
	b.WriteString("---\n\n")
	fmt.Fprintf(&b, "# %s %s\n\n", t.ID, linea(t.Titulo))

	b.WriteString("## Qué\n\n")
	if s, ok := t.SpecVigente(); ok {
		fmt.Fprintf(&b, "_spec v%d_\n\n", s.Version)
		if q := strings.TrimSpace(s.Que); q != "" {
			b.WriteString(q + "\n\n")
		}
	} else {
		b.WriteString("_Sin spec._\n\n")
	}

	b.WriteString("## Hecho cuando\n\n")
	if s, ok := t.SpecVigente(); ok && len(s.HechoCuando) > 0 {
		for _, c := range s.HechoCuando {
			marca := " "
			if c.Marcada {
				marca = "x"
			}
			fmt.Fprintf(&b, "- [%s] %s\n", marca, linea(c.Texto))
		}
		b.WriteString("\n")
	} else {
		b.WriteString("_Sin casillas._\n\n")
	}

	b.WriteString("## Historial de spec\n\n")
	if len(t.Spec) == 0 {
		b.WriteString("_Sin versiones._\n\n")
	}
	for _, s := range t.Spec {
		motivo := s.Motivo
		if motivo == "" {
			motivo = "(motivo pendiente)"
		}
		fmt.Fprintf(&b, "- v%d %s %s: %s\n", s.Version, ts(s.Ts), autor(s.Autor), linea(motivo))
	}
	if len(t.Spec) > 0 {
		b.WriteString("\n")
	}

	entradas(&b, "Bitácora", t.Bitacora)

	b.WriteString("## Decisiones\n\n")
	if len(t.Decisiones) == 0 {
		b.WriteString("_Sin decisiones._\n\n")
	}
	for _, d := range t.Decisiones {
		fmt.Fprintf(&b, "### %s\n\n", linea(d.Que))
		fmt.Fprintf(&b, "_%s %s_\n\n", ts(d.Ts), autor(d.Autor))
		fmt.Fprintf(&b, "**Por qué:** %s\n\n", strings.TrimSpace(d.PorQue))
		if len(d.Alternativas) > 0 {
			b.WriteString("**Alternativas:**\n\n")
			for _, a := range d.Alternativas {
				fmt.Fprintf(&b, "- %s\n", linea(a))
			}
			b.WriteString("\n")
		}
	}

	entradas(&b, "Problemas", t.Problemas)

	b.WriteString("## Sesiones\n\n")
	if len(t.Sesiones) == 0 {
		b.WriteString("_Sin sesiones._\n")
	}
	for _, s := range t.Sesiones {
		fin := "en curso"
		if !s.Fin.IsZero() {
			fin = ts(s.Fin)
		}
		res := ""
		if s.Resultado != "" {
			res = " · " + s.Resultado
		}
		host := ""
		if s.Host != "" {
			host = " @" + s.Host
		}
		fmt.Fprintf(&b, "- %s %s%s · %s → %s%s\n", s.Agente, s.ID, host, ts(s.Inicio), fin, res)
	}
	return append(bytes.TrimRight(b.Bytes(), "\n"), '\n')
}

func entradas(b *bytes.Buffer, titulo string, es []domain.Entrada) {
	fmt.Fprintf(b, "## %s\n\n", titulo)
	if len(es) == 0 {
		fmt.Fprintf(b, "_Sin entradas._\n\n")
		return
	}
	for _, e := range es {
		texto := strings.TrimSpace(e.Texto)
		texto = strings.ReplaceAll(texto, "\n", "\n  ")
		fmt.Fprintf(b, "- %s %s: %s\n", ts(e.Ts), autor(e.Autor), texto)
	}
	b.WriteString("\n")
}

func ts(t time.Time) string {
	if t.IsZero() {
		return "-"
	}
	return t.UTC().Format(formatoTs)
}

// linea colapsa saltos de línea para textos que deben caber en una línea.
func linea(s string) string { return strings.Join(strings.Fields(s), " ") }

func autor(a domain.Autor) string {
	switch a.Tipo {
	case domain.AutorAgente:
		return fmt.Sprintf("agente:%s(%s)", a.ID, a.Persona)
	case "":
		return "?"
	}
	if a.ID == "" {
		return string(a.Tipo)
	}
	return string(a.Tipo) + ":" + a.ID
}

// ---- frontmatter ----

type mapa struct{ n *yaml.Node }

func nuevoMapa() *mapa { return &mapa{n: &yaml.Node{Kind: yaml.MappingNode}} }

func escalar(v any) *yaml.Node {
	n := &yaml.Node{}
	if err := n.Encode(v); err != nil {
		return &yaml.Node{Kind: yaml.ScalarNode, Value: fmt.Sprint(v)}
	}
	return n
}

func (m *mapa) poner(k string, v *yaml.Node) {
	m.n.Content = append(m.n.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: k}, v)
}

func (m *mapa) texto(k, v string) {
	if v != "" {
		m.poner(k, escalar(v))
	}
}

func lista(vs []string) *yaml.Node {
	n := &yaml.Node{Kind: yaml.SequenceNode, Style: yaml.FlowStyle}
	for _, v := range vs {
		n.Content = append(n.Content, escalar(v))
	}
	return n
}

func (m *mapa) lista(k string, vs []string) {
	if len(vs) > 0 {
		m.poner(k, lista(vs))
	}
}

func frontmatter(t domain.Tarjeta, tab domain.Tablero) []byte {
	m := nuevoMapa()
	m.poner("id", escalar(t.ID))
	m.poner("tablero", escalar(firstNonEmpty(t.Tablero, tab.ID)))
	m.poner("titulo", escalar(linea(t.Titulo)))
	tipo := string(t.Tipo)
	if tipo == "" {
		tipo = string(domain.TipoTrabajo)
	}
	m.poner("tipo", escalar(tipo))
	m.poner("estado", escalar(t.Estado))
	m.texto("responsable", t.Responsable)
	m.texto("prioridad", t.Prioridad)
	m.lista("etiquetas", t.Etiquetas)

	if t.Origen.Tipo != "" || t.Origen.URL != "" {
		o := nuevoMapa()
		o.texto("tipo", t.Origen.Tipo)
		o.texto("url", t.Origen.URL)
		m.poner("origen", o.n)
	}
	if len(t.Repos) > 0 {
		seq := &yaml.Node{Kind: yaml.SequenceNode}
		for _, r := range t.Repos {
			e := nuevoMapa()
			e.texto("repo", r.Repo)
			e.texto("rama", r.Rama)
			e.texto("base", r.Base)
			e.texto("worktree", r.Worktree)
			if r.PRs.QA != 0 {
				e.poner("pr_qa", escalar(r.PRs.QA))
			}
			if len(r.PRs.Main) > 0 {
				p := &yaml.Node{Kind: yaml.SequenceNode, Style: yaml.FlowStyle}
				for _, n := range r.PRs.Main {
					p.Content = append(p.Content, escalar(n))
				}
				e.poner("pr_main", p)
			}
			seq.Content = append(seq.Content, e.n)
		}
		m.poner("repos", seq)
	}
	// La exportación conserva solo los cuatro campos de siempre: lo demás del
	// entorno (miembros observados, puertos…) es estado vivo, no memoria.
	if en := t.Entorno; en.Tipo != "" || en.Slug != "" || en.URL != "" || en.Estado != "" {
		e := nuevoMapa()
		e.texto("tipo", t.Entorno.Tipo)
		e.texto("slug", t.Entorno.Slug)
		e.texto("url", t.Entorno.URL)
		e.texto("estado", t.Entorno.Estado)
		m.poner("entorno", e.n)
	}
	if t.Despliegue != (domain.Despliegue{}) {
		d := nuevoMapa()
		d.texto("qa", t.Despliegue.QA)
		d.texto("prod", t.Despliegue.Prod)
		m.poner("despliegue", d.n)
	}
	m.lista("depende_de", t.DependeDe)
	m.lista("bloquea", t.Bloquea)
	m.poner("bloqueada", escalar(t.Bloqueada))
	m.lista("espera_a", t.EsperaA)
	m.lista("decisiones_dec", t.DecisionesDEC)
	if len(t.Relacionadas) > 0 {
		seq := &yaml.Node{Kind: yaml.SequenceNode}
		for _, r := range t.Relacionadas {
			e := nuevoMapa()
			e.texto("tipo", r.Tipo)
			e.texto("tarjeta", r.Tarjeta)
			e.n.Style = yaml.FlowStyle
			seq.Content = append(seq.Content, e.n)
		}
		m.poner("relacionadas", seq)
	}
	m.lista("spec_refs", t.SpecRefs)
	m.poner("creada", escalar(ts(t.Creada)))
	m.poner("actualizada", escalar(ts(t.Actualizada)))

	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	_ = enc.Encode(m.n)
	_ = enc.Close()
	return buf.Bytes()
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
