package main

import (
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

// Los nombres antiguos (español) de comandos y banderas siguen valiendo una
// versión más como alias ocultos.
func TestAliasAntiguosResuelvenAlMismoComando(t *testing.T) {
	casos := [][2][]string{
		{{"hilo", "ls"}, {"thread", "ls"}},
		{{"hilo", "archivar-importados"}, {"thread", "archive-imported"}},
		{{"hilo", "borrar-importados"}, {"thread", "delete-imported"}},
		{{"subtarea", "crear"}, {"subtask", "new"}},
		{{"relevo"}, {"handoff"}},
		{{"mesa"}, {"desk"}},
		{{"despertar"}, {"wake"}},
		{{"env", "limpiar"}, {"env", "clean"}},
		{{"env", "huerfanos"}, {"env", "orphans"}},
		{{"env", "huerfanos", "borrar"}, {"env", "orphans", "rm"}},
		{{"env", "accion"}, {"env", "action"}},
		{{"mem", "contexto-uso"}, {"mem", "context-usage"}},
		{{"hook", "salida"}, {"hook", "output"}},
		{{"hook", "permiso"}, {"hook", "permission"}},
		{{"hook", "canal"}, {"hook", "channel"}},
		{{"hook", "avisos"}, {"hook", "notices"}},
		{{"card", "motivo"}, {"card", "reason"}},
	}
	for _, c := range casos {
		r := raiz()
		viejo, _, err := r.Find(c[0])
		if err != nil {
			t.Fatalf("%v: %v", c[0], err)
		}
		nuevo, _, err := r.Find(c[1])
		if err != nil {
			t.Fatalf("%v: %v", c[1], err)
		}
		if viejo != nuevo || nuevo.Name() != c[1][len(c[1])-1] {
			t.Errorf("%v resuelve a %q, %v a %q", c[0], viejo.CommandPath(), c[1], nuevo.CommandPath())
		}
	}
	// Los alias no salen en la ayuda: solo aparecen en Aliases, nunca como Use.
	var recorrer func(*cobra.Command)
	recorrer = func(c *cobra.Command) {
		for _, h := range c.Commands() {
			for _, a := range h.Aliases {
				if a == h.Name() {
					t.Errorf("%s: alias %q igual que el nombre", h.CommandPath(), a)
				}
			}
			recorrer(h)
		}
	}
	recorrer(raiz())
}

func TestBanderasAntiguasNormalizan(t *testing.T) {
	r := raiz()
	cmd, _, err := r.Find([]string{"session", "new"})
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.ParseFlags([]string{"--hilo", "checkout", "--modelo", "sonnet"}); err != nil {
		t.Fatalf("banderas antiguas: %v", err)
	}
	for viejo, nuevo := range map[string]string{"hilo": "thread", "modelo": "model"} {
		f := cmd.Flags().Lookup(viejo)
		if f == nil || f.Name != nuevo {
			t.Fatalf("--%s no resuelve a --%s", viejo, nuevo)
		}
	}
	if v, _ := cmd.Flags().GetString("thread"); v != "checkout" {
		t.Fatalf("--hilo no alimentó --thread: %q", v)
	}
	// Persistentes de la raíz: --persona/--autor → --person/--author.
	if err := r.PersistentFlags().Parse([]string{"--persona", "ana", "--autor", "persona:ana"}); err != nil {
		t.Fatal(err)
	}
	if v, _ := r.PersistentFlags().GetString("person"); v != "ana" {
		t.Fatalf("--persona no alimentó --person: %q", v)
	}
	// Las antiguas no salen en la ayuda.
	if h := cmd.Flags().FlagUsages(); !strings.Contains(h, "--thread") || strings.Contains(h, "--hilo") {
		t.Fatalf("ayuda inesperada:\n%s", h)
	}
}
