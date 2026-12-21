package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/antoniojosev/amnesia/internal/adapters/engram"
	"github.com/antoniojosev/amnesia/internal/canal"
	"github.com/antoniojosev/amnesia/internal/config"
	"github.com/antoniojosev/amnesia/internal/memoria"
	"github.com/antoniojosev/amnesia/internal/transport/memoriaapi"
)

// comandosMem: `amnesia mem import engram`, el vuelco de una memoria de engram a
// la memoria de amnesia. Habla con el daemon por HTTP (hay que tenerlo en
// marcha en el host de los workspaces; con --host se elige otro).
func comandosMem(home, persona *string) []*cobra.Command {
	mem := &cobra.Command{Use: "mem", Short: "Memoria de los workspaces"}
	importar := &cobra.Command{Use: "import", Short: "Importa la memoria de otra herramienta"}

	var mapa []string
	var simular bool
	eng := &cobra.Command{
		Use:   "engram <archivo> --map proyecto=workspace[:repo],...",
		Short: "Importa un export de engram (observaciones, sesiones y prompts)",
		Long: "Importa el archivo que produce `engram export <archivo>` en la memoria de uno o más\n" +
			"workspaces de este host.\n\n" +
			"  --map dice a dónde va cada proyecto de engram: proyecto=workspace o\n" +
			"  proyecto=workspace:repo. Lo de un proyecto que el mapa no cubre no se importa y el\n" +
			"  informe lo lista. La clave vacía (--map =workspace) cubre lo que no tiene proyecto.\n\n" +
			"Qué entra:\n" +
			"  - observaciones, con autor «import», su fecha de creación y su tipo traducido\n" +
			"    (decision y architecture → decision; convention, pattern y preference → convencion;\n" +
			"    bugfix y bug_fix → hecho; session_summary → resumen-sesion; el resto → nota);\n" +
			"    las marcadas como borradas en engram no entran;\n" +
			"  - sesiones como «engram:<id>», ya terminadas, y sus prompts como turnos sin respuesta.\n\n" +
			"Es idempotente: repetirlo (o importar un export más nuevo) solo añade lo que falta. Con\n" +
			"--dry-run no escribe nada y muestra el informe.",
		Example: "  amnesia mem import engram engram.json --map mi-proyecto=personal:mi-proyecto,flutter=personal --dry-run\n" +
			"  amnesia mem import engram engram.json --map mi-proyecto=personal:mi-proyecto,flutter=personal",
		Args: cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			m, err := memoria.ParsearMapaEngram(mapa)
			if err != nil {
				return err
			}
			b, err := leerExportEngram(args[0])
			if err != nil {
				return err
			}
			cfg, err := config.Cargar(*home)
			if err != nil {
				return err
			}
			cuerpo, err := json.Marshal(memoriaapi.PeticionImportEngram{Mapa: m, Simular: simular, Exportacion: b})
			if err != nil {
				return err
			}
			var inf memoria.InformeEngram
			if err := pedir(c.Context(), http.MethodPost, urlDaemon(cfg)+"/api/memoria/importar/engram", cuerpo, &inf, *persona); err != nil {
				return err
			}
			imprimirInformeEngram(c.OutOrStdout(), inf)
			return nil
		},
	}
	eng.Flags().StringSliceVar(&mapa, "map", nil, "proyecto=workspace[:repo], separados por comas o repetido (obligatorio)")
	eng.Flags().BoolVar(&simular, "dry-run", false, "calcula el informe sin escribir nada")
	_ = eng.MarkFlagRequired("map")

	importar.AddCommand(eng)
	mem.AddCommand(importar)

	var desde string
	var enJSON bool
	uso := &cobra.Command{
		Use:     "context-usage <workspace> [--since 7d]",
		Aliases: []string{"contexto-uso"},
		Short:   "Cuenta qué contexto se entregó a las sesiones de un workspace y cuál usaron",
		Long: "Muestra, por bloque de contexto (entorno, terminales, relevo, memoria), cuántas veces se le\n" +
			"entregó a una sesión del workspace, cuántos tokens costó y cuántas veces el agente lo usó\n" +
			"después: llamando a la herramienta del detalle, abriendo su archivo o pidiendo el detalle de\n" +
			"un aviso. Sirve para ver qué contexto aporta y cuál solo gasta tokens.\n\n" +
			"  --since acepta una duración hacia atrás (24h, 7d), AAAA-MM-DD o RFC 3339; por omisión, 7 días.\n" +
			"  --json imprime los números sin formato.\n\n" +
			"El registro se guarda 30 días. Habla con el daemon del host de los workspaces.",
		Example: "  amnesia mem context-usage personal\n  amnesia mem context-usage personal --since 24h",
		Args:    cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			cfg, err := config.Cargar(*home)
			if err != nil {
				return err
			}
			ruta := urlDaemon(cfg) + "/api/workspaces/" + url.PathEscape(args[0]) + "/memoria/contexto-uso"
			if desde != "" {
				ruta += "?desde=" + url.QueryEscape(desde)
			}
			var u canal.ResumenUso
			if err := pedir(c.Context(), http.MethodGet, ruta, nil, &u, *persona); err != nil {
				return err
			}
			if enJSON {
				return json.NewEncoder(c.OutOrStdout()).Encode(u)
			}
			fmt.Fprint(c.OutOrStdout(), u.Texto())
			return nil
		},
	}
	uso.Flags().StringVar(&desde, "since", "", "desde cuándo contar: 24h, 7d, AAAA-MM-DD o RFC 3339 (por omisión 7d)")
	uso.Flags().BoolVar(&enJSON, "json", false, "imprime el resumen como JSON")
	mem.AddCommand(uso)
	return []*cobra.Command{mem}
}

// leerExportEngram lee el archivo y comprueba que es JSON y no pasa del tope;
// el daemon vuelve a validar que sea un export de engram.
func leerExportEngram(ruta string) (json.RawMessage, error) {
	st, err := os.Stat(ruta)
	if err != nil {
		return nil, err
	}
	if st.IsDir() {
		return nil, fmt.Errorf("%s es una carpeta: indica el archivo de `engram export`", ruta)
	}
	if st.Size() > engram.MaxArchivo {
		return nil, fmt.Errorf("%s pasa de %d MB: no parece un export de engram", ruta, engram.MaxArchivo>>20)
	}
	b, err := os.ReadFile(ruta)
	if err != nil {
		return nil, err
	}
	if !json.Valid(b) {
		return nil, fmt.Errorf("%s no es JSON: indica el archivo de `engram export`", ruta)
	}
	return b, nil
}

func imprimirInformeEngram(w io.Writer, inf memoria.InformeEngram) {
	if inf.Simulacion {
		fmt.Fprintln(w, "Simulación: no se escribió nada. Esto es lo que haría el import.")
	} else {
		fmt.Fprintln(w, "Import de engram terminado.")
	}
	linea := func(nombre string, c memoria.ConteoEngram) {
		partes := []string{fmt.Sprintf("%d nuevas", c.Nuevas), fmt.Sprintf("%d ya importadas", c.Existentes)}
		if c.Borradas > 0 {
			partes = append(partes, fmt.Sprintf("%d borradas en engram (omitidas)", c.Borradas))
		}
		partes = append(partes, fmt.Sprintf("%d sin mapeo", c.SinMapeo))
		if c.Invalidas > 0 {
			partes = append(partes, fmt.Sprintf("%d con datos inválidos (omitidas)", c.Invalidas))
		}
		if c.Omitidas > 0 {
			partes = append(partes, fmt.Sprintf("%d omitidas (repetidas en el export o de una sesión que no es un import)", c.Omitidas))
		}
		fmt.Fprintf(w, "%-14s %d en el export: %s\n", nombre+":", c.Total, strings.Join(partes, ", "))
	}
	linea("Observaciones", inf.Observaciones)
	linea("Sesiones", inf.Sesiones)
	linea("Prompts", inf.Prompts)

	if len(inf.PorTipo) > 0 {
		fmt.Fprintln(w, "\nObservaciones por tipo (tipo de engram → tipo de amnesia):")
		for _, t := range inf.PorTipo {
			fmt.Fprintf(w, "  %-18s → %-15s %d\n", guionVacio(t.Engram), t.Tipo, t.N)
		}
	}
	if len(inf.SinMapeo) > 0 {
		fmt.Fprintln(w, "\nSin mapeo (no se importó; agrega --map proyecto=workspace[:repo] para incluirlos):")
		for _, p := range inf.SinMapeo {
			nombre := p.Proyecto
			if nombre == "" {
				nombre = "(sin proyecto; se mapea con --map =workspace)"
			}
			fmt.Fprintf(w, "  %s: %d observaciones, %d sesiones, %d prompts\n", nombre, p.Observaciones, p.Sesiones, p.Prompts)
		}
	}
	if len(inf.Avisos) > 0 {
		fmt.Fprintln(w, "\nAvisos:")
		for _, a := range inf.Avisos {
			fmt.Fprintf(w, "  %s\n", a)
		}
	}
}

func guionVacio(s string) string {
	if s == "" {
		return "(sin tipo)"
	}
	return s
}
