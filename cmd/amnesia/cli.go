package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/antoniojosev/amnesia/internal/cliente"
	"github.com/antoniojosev/amnesia/internal/config"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/transport/httpapi"
)

// comandosCLI devuelve los comandos que hablan con el daemon (board, card, subtask).
func comandosCLI(home, persona, autor *string) []*cobra.Command {
	nuevo := func() (*cliente.Cliente, error) {
		cfg, err := config.Cargar(*home)
		if err != nil {
			return nil, err
		}
		a := *autor
		if a == "" && *persona != "" {
			a = "persona:" + *persona
		}
		return clienteDaemon(cfg, a), nil
	}
	// ejecutar envuelve RunE: crea el cliente y pasa contexto y salida.
	ejecutar := func(f func(ctx context.Context, c *cliente.Cliente, out io.Writer, args []string) error) func(*cobra.Command, []string) error {
		return func(cmd *cobra.Command, args []string) error {
			c, err := nuevo()
			if err != nil {
				return err
			}
			return f(cmd.Context(), c, cmd.OutOrStdout(), args)
		}
	}

	// ---- board ----
	board := &cobra.Command{Use: "board", Short: "Tableros"}
	var prefijo, nombre, personas string
	bnew := &cobra.Command{
		Use:   "new <id>",
		Short: "Crea un tablero con las columnas base",
		Args:  cobra.ExactArgs(1),
		RunE: ejecutar(func(ctx context.Context, c *cliente.Cliente, out io.Writer, args []string) error {
			t, err := c.NuevoTablero(ctx, httpapi.NuevoTableroReq{ID: args[0], Prefijo: prefijo, Nombre: nombre, Personas: dividir(personas)})
			if err != nil {
				return err
			}
			fmt.Fprintf(out, "Tablero %s creado (prefijo %s, personas %s)\n", t.ID, t.Prefijo, strings.Join(t.Personas, ","))
			return nil
		}),
	}
	bnew.Flags().StringVar(&prefijo, "prefix", "", "prefijo de las tarjetas, 2-8 mayúsculas/dígitos (obligatorio)")
	bnew.Flags().StringVar(&nombre, "name", "", "nombre legible (por defecto, el id)")
	bnew.Flags().StringVar(&personas, "people", "", "personas del tablero separadas por comas (obligatorio)")
	_ = bnew.MarkFlagRequired("prefix")
	_ = bnew.MarkFlagRequired("people")
	bnew.PreRun = func(_ *cobra.Command, args []string) {
		if nombre == "" {
			nombre = args[0]
		}
	}
	bls := &cobra.Command{
		Use:   "ls",
		Short: "Lista los tableros",
		Args:  cobra.NoArgs,
		RunE: ejecutar(func(ctx context.Context, c *cliente.Cliente, out io.Writer, _ []string) error {
			ts, err := c.Tableros(ctx)
			if err != nil {
				return err
			}
			cliente.ImprimirTableros(out, ts)
			return nil
		}),
	}
	board.AddCommand(bnew, bls)

	// ---- card ----
	card := &cobra.Command{Use: "card", Short: "Tarjetas"}

	var cn struct {
		specFile, spec, responsable, origen, url, motivo, tipo, prioridad, estado, etiquetas string
	}
	cnew := &cobra.Command{
		Use:   "new <tablero> <título>",
		Short: "Crea una tarjeta, opcionalmente pegando su spec",
		Long: `Crea una tarjeta. La spec se lee de --spec-file <f> o de stdin con --spec -.
Formato: texto del Qué, y tras "Hecho cuando" las casillas ("- [ ] algo").`,
		Args: cobra.ExactArgs(2),
		RunE: ejecutar(func(ctx context.Context, c *cliente.Cliente, out io.Writer, args []string) error {
			spec, err := leerTexto(cn.specFile, cn.spec == "-")
			if err != nil {
				return err
			}
			t, err := c.NuevaTarjeta(ctx, args[0], httpapi.NuevaTarjetaReq{
				Titulo: args[1], Tipo: domain.TipoTarjeta(cn.tipo), Estado: cn.estado, Responsable: cn.responsable,
				Prioridad: cn.prioridad, Etiquetas: dividir(cn.etiquetas),
				Origen: domain.Origen{Tipo: cn.origen, URL: cn.url}, Spec: spec, Motivo: cn.motivo,
			})
			if err != nil {
				return err
			}
			fmt.Fprintf(out, "%s creada en %s\n", t.ID, t.Estado)
			return nil
		}),
	}
	f := cnew.Flags()
	f.StringVar(&cn.specFile, "spec-file", "", "fichero con la spec")
	f.StringVar(&cn.spec, "spec", "", `usa "-" para leer la spec de stdin`)
	f.StringVar(&cn.responsable, "assignee", "", "persona responsable")
	f.StringVar(&cn.origen, "origin", "", "tipo de origen: manual (defecto) | notion | pm-ia | hub | import")
	f.StringVar(&cn.url, "url", "", "URL del origen")
	f.StringVar(&cn.motivo, "reason", "", "motivo de la primera versión de la spec")
	f.StringVar(&cn.tipo, "type", "", "trabajo | registro")
	f.StringVar(&cn.prioridad, "priority", "", "prioridad")
	f.StringVar(&cn.estado, "column", "", "columna inicial")
	f.StringVar(&cn.etiquetas, "labels", "", "etiquetas separadas por comas")

	cls := &cobra.Command{
		Use:   "ls <tablero>",
		Short: "Lista las tarjetas del tablero",
		Args:  cobra.ExactArgs(1),
		RunE: ejecutar(func(ctx context.Context, c *cliente.Cliente, out io.Writer, args []string) error {
			ts, err := c.Tarjetas(ctx, args[0])
			if err != nil {
				return err
			}
			cliente.ImprimirTarjetas(out, ts)
			return nil
		}),
	}
	cshow := &cobra.Command{
		Use:   "show <tablero> <id>",
		Short: "Muestra una tarjeta: spec vigente, versiones, decisiones, problemas y bitácora",
		Args:  cobra.ExactArgs(2),
		RunE: ejecutar(func(ctx context.Context, c *cliente.Cliente, out io.Writer, args []string) error {
			t, err := c.Tarjeta(ctx, args[0], args[1])
			if err != nil {
				return err
			}
			cliente.ImprimirTarjeta(out, t)
			return nil
		}),
	}

	var sp struct{ file, motivo, origen, url string }
	cspec := &cobra.Command{
		Use:   "spec <tablero> <id>",
		Short: "Pega una versión nueva de la spec (de --file o de stdin)",
		Long:  `Si el texto es igual a la versión vigente imprime "sin cambios"; si no, "spec vN: +A −Q".`,
		Args:  cobra.ExactArgs(2),
		RunE: ejecutar(func(ctx context.Context, c *cliente.Cliente, out io.Writer, args []string) error {
			texto, err := leerTexto(sp.file, sp.file == "")
			if err != nil {
				return err
			}
			r, err := c.Accion(ctx, args[0], args[1], "spec", httpapi.SpecReq{Texto: texto, Origen: domain.Origen{Tipo: sp.origen, URL: sp.url}, Motivo: sp.motivo})
			if err != nil {
				return err
			}
			fmt.Fprintln(out, cliente.ResumenSpec(r))
			return nil
		}),
	}
	cspec.Flags().StringVar(&sp.file, "file", "", "fichero con la spec (sin él, stdin)")
	cspec.Flags().StringVar(&sp.motivo, "reason", "", "por qué cambia la spec")
	cspec.Flags().StringVar(&sp.origen, "origin", "", "tipo de origen (por defecto el de la tarjeta)")
	cspec.Flags().StringVar(&sp.url, "url", "", "URL del origen")

	accion := func(use, short string, nargs int, cuerpo func(args []string) (any, error), nombreAccion, ok string) *cobra.Command {
		return &cobra.Command{
			Use: use, Short: short, Args: cobra.MinimumNArgs(nargs),
			RunE: ejecutar(func(ctx context.Context, c *cliente.Cliente, out io.Writer, args []string) error {
				b, err := cuerpo(args)
				if err != nil {
					return err
				}
				r, err := c.Accion(ctx, args[0], args[1], nombreAccion, b)
				if err != nil {
					return err
				}
				fmt.Fprintln(out, ok)
				for _, a := range r.Avisos {
					fmt.Fprintln(out, "aviso:", a)
				}
				return nil
			}),
		}
	}
	cmove := accion("move <tablero> <id> <columna>", "Mueve la tarjeta a otra columna (muestra avisos de regla)", 3,
		func(a []string) (any, error) { return httpapi.MoverReq{A: a[2]}, nil }, "mover", "movida")
	cmove.Args = cobra.ExactArgs(3)
	cnote := accion("note <tablero> <id> <texto...>", "Añade una línea a la bitácora", 3,
		func(a []string) (any, error) { return httpapi.TextoReq{Texto: strings.Join(a[2:], " ")}, nil }, "nota", "nota añadida")
	cprob := accion("problem <tablero> <id> <texto...>", "Registra un problema encontrado", 3,
		func(a []string) (any, error) { return httpapi.TextoReq{Texto: strings.Join(a[2:], " ")}, nil }, "problema", "problema registrado")

	var porque string
	var alternativas []string
	cdec := accion("decide <tablero> <id> <qué>", "Registra una decisión (--reason obligatorio, --alternative repetible)", 3,
		func(a []string) (any, error) {
			return httpapi.DecisionReq{Que: strings.Join(a[2:], " "), PorQue: porque, Alternativas: alternativas}, nil
		}, "decision", "decisión registrada")
	cdec.Flags().StringVar(&porque, "reason", "", "razón de la decisión (obligatorio)")
	cdec.Flags().StringArrayVar(&alternativas, "alternative", nil, "alternativa descartada (repetible)")
	_ = cdec.MarkFlagRequired("reason")

	var quitarCheck bool
	ccheck := accion("check <tablero> <id> <casilla>", "Marca la casilla N (desde 1, como en card show) de la spec vigente", 3,
		func(a []string) (any, error) {
			var n int
			if _, err := fmt.Sscanf(a[2], "%d", &n); err != nil || n < 1 {
				return nil, errors.New("la casilla debe ser un número >= 1 (como en card show)")
			}
			v := !quitarCheck
			return httpapi.CasillaReq{Indice: n - 1, Valor: &v}, nil
		}, "casilla", "casilla actualizada")
	ccheck.Args = cobra.ExactArgs(3)
	ccheck.Flags().BoolVar(&quitarCheck, "remove", false, "desmarca en vez de marcar")

	var espera string
	var desbloquear bool
	cblock := accion("block <tablero> <id>", "Marca la tarjeta como bloqueada (--wait a,b) o la desbloquea (--remove)", 2,
		func([]string) (any, error) {
			v := !desbloquear
			return httpapi.BloquearReq{Valor: &v, EsperaA: dividir(espera)}, nil
		}, "bloquear", "bloqueo actualizado")
	cblock.Args = cobra.ExactArgs(2)
	cblock.Flags().StringVar(&espera, "wait", "", "de quién se espera, separado por comas")
	cblock.Flags().BoolVar(&desbloquear, "remove", false, "quita el bloqueo")

	cmot := accion("reason <tablero> <id> <versión> <motivo...>", "Fija el motivo de una versión de la spec", 4,
		func(a []string) (any, error) {
			var n int
			if _, err := fmt.Sscanf(a[2], "%d", &n); err != nil {
				return nil, errors.New("la versión debe ser un número")
			}
			return httpapi.MotivoReq{Version: n, Motivo: strings.Join(a[3:], " ")}, nil
		}, "motivo", "motivo guardado")

	cmodel := accion("model <tablero> <id> <modelo>", `Fija el modelo de claude de las sesiones de la tarjeta (opusplan, sonnet, opus[1m]…); "-" lo quita y vuelve al del workspace`, 3,
		func(a []string) (any, error) {
			m := a[2]
			if m == "-" {
				m = ""
			}
			v, err := json.Marshal(m)
			if err != nil {
				return nil, err
			}
			return httpapi.CampoReq{Campo: "modelo", Valor: v}, nil
		}, "campo", "modelo actualizado")
	cmodel.Args = cobra.ExactArgs(3)

	cmot.Aliases = []string{"motivo"}
	card.AddCommand(cnew, cls, cshow, cspec, cmove, cnote, cprob, cdec, ccheck, cblock, cmot, cmodel)

	// ---- subtask ----
	subtarea := &cobra.Command{Use: "subtask", Aliases: []string{"subtarea"}, Short: "Subtareas: tarjetas hijas de una tarjeta"}
	var st struct{ specFile, spec string }
	snew := &cobra.Command{
		Use:     "new <tablero> <padre> <título>",
		Aliases: []string{"crear"},
		Short:   "Crea una tarjeta hija de <padre>",
		Long: `Crea una subtarea: una tarjeta hija de <padre>, en el mismo tablero. Cuando una
persona la lanza con «Trabajar», su rama parte de la de la madre (si la madre ya
tiene worktree) y hereda su repo. Integrarla en la madre lo hace una persona.
La spec se lee de --spec-file <f> o de stdin con --spec -.`,
		Args: cobra.ExactArgs(3),
		RunE: ejecutar(func(ctx context.Context, c *cliente.Cliente, out io.Writer, args []string) error {
			spec, err := leerTexto(st.specFile, st.spec == "-")
			if err != nil {
				return err
			}
			t, err := c.NuevaSubtarea(ctx, args[0], args[1], httpapi.SubtareaReq{Titulo: args[2], Spec: spec})
			if err != nil {
				return err
			}
			fmt.Fprintf(out, "%s creada como subtarea de %s\n", t.ID, args[1])
			return nil
		}),
	}
	snew.Flags().StringVar(&st.specFile, "spec-file", "", "fichero con la spec")
	snew.Flags().StringVar(&st.spec, "spec", "", `usa "-" para leer la spec de stdin`)
	sls := &cobra.Command{
		Use:   "ls <tablero> <padre>",
		Short: "Lista las subtareas de una tarjeta con su estado y los archivos que tocan",
		Args:  cobra.ExactArgs(2),
		RunE: ejecutar(func(ctx context.Context, c *cliente.Cliente, out io.Writer, args []string) error {
			hs, err := c.Hijas(ctx, args[0], args[1])
			if err != nil {
				return err
			}
			cliente.ImprimirHijas(out, hs)
			return nil
		}),
	}
	subtarea.AddCommand(snew, sls)
	return []*cobra.Command{board, card, subtarea}
}

func dividir(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// leerTexto lee de fichero (si se da) o de stdin (si stdin es true); si no, "".
func leerTexto(fichero string, stdin bool) (string, error) {
	switch {
	case fichero != "":
		b, err := os.ReadFile(fichero)
		return string(b), err
	case stdin:
		b, err := io.ReadAll(io.LimitReader(os.Stdin, 2<<20))
		return string(b), err
	}
	return "", nil
}
