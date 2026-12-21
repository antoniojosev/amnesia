package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/antoniojosev/amnesia/internal/adapters/memstore"
	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/config"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/memoria"
	"github.com/antoniojosev/amnesia/internal/transport/memoriaapi"
)

// comandosHilo: `amnesia thread new|ls|close|to-card|set|suggest|archive-imported|delete-imported`, los hilos de un
// workspace: grupos de sesiones de un mismo tema que no llegan a ser tarjeta.
// Quien abre una sesión en un hilo (amnesia session new --thread) arranca con lo
// que dejaron las sesiones anteriores de ese hilo.
func comandosHilo(home, persona *string) []*cobra.Command {
	base := func() (string, error) {
		cfg, err := config.Cargar(*home)
		if err != nil {
			return "", err
		}
		return urlDaemon(cfg), nil
	}
	ruta := func(u, ws string, resto ...string) string {
		r := u + "/api/workspaces/" + url.PathEscape(ws)
		for _, x := range resto {
			r += "/" + url.PathEscape(x)
		}
		return r
	}
	hilo := &cobra.Command{
		Use:     "thread",
		Aliases: []string{"hilo"},
		Short:   "Hilos de un workspace: sesiones de un mismo tema que no llegan a ser tarjeta",
		Long: "Un hilo agrupa las sesiones de un mismo tema (p. ej. «checkout del cliente»), trabajadas\n" +
			"en días distintos. La sesión que se abre en un hilo recibe lo que dejaron las anteriores:\n" +
			"sus resúmenes, decisiones y problemas. Un hilo se puede pasar a tarjeta cuando crece.",
	}

	// ---- new ----
	var repos []string
	nuevo := &cobra.Command{
		Use:   "new <workspace> <nombre>",
		Short: "Crea un hilo abierto",
		Args:  cobra.ExactArgs(2),
		RunE: func(c *cobra.Command, args []string) error {
			u, err := base()
			if err != nil {
				return err
			}
			cuerpo, _ := json.Marshal(memoriaapi.PeticionHilo{Nombre: args[1], Repos: repos})
			var h domain.Hilo
			if err := pedir(c.Context(), http.MethodPost, ruta(u, args[0], "hilos"), cuerpo, &h, *persona); err != nil {
				return err
			}
			fmt.Fprintf(c.OutOrStdout(), "Hilo %s creado: %s\nAbre una sesión en él con: amnesia session new %s --thread %s\n", h.ID, h.Nombre, args[0], h.ID)
			return nil
		},
	}
	nuevo.Flags().StringSliceVar(&repos, "repo", nil, "repo del workspace al que aplica (repetible); sin él sirve para cualquiera")

	// ---- ls ----
	var estado, fRepo string
	var soloAbiertos, soloCerrados, soloArchivados bool
	ls := &cobra.Command{
		Use:   "ls <workspace>",
		Short: "Lista los hilos del workspace",
		Args:  cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			u, err := base()
			if err != nil {
				return err
			}
			q := url.Values{}
			switch {
			case (soloAbiertos && soloCerrados) || (soloAbiertos && soloArchivados) || (soloCerrados && soloArchivados):
				return fmt.Errorf("--open, --archived y --closed no van juntos")
			case soloAbiertos:
				estado = domain.HiloAbierto
			case soloArchivados:
				estado = "archivado"
			case soloCerrados:
				estado = "cerrado" // el nombre viejo de «confirmado»: lo entienden los daemons de antes y los de ahora
			}
			if estado != "" {
				q.Set("estado", estado)
			}
			if fRepo != "" {
				q.Set("repo", fRepo)
			}
			var hs []app.HiloVista
			if err := pedir(c.Context(), http.MethodGet, ruta(u, args[0], "hilos")+"?"+q.Encode(), nil, &hs, ""); err != nil {
				return err
			}
			imprimirHilos(c.OutOrStdout(), hs)
			return nil
		},
	}
	ls.Flags().BoolVar(&soloAbiertos, "open", false, "solo los abiertos a la vista (sin los archivados)")
	ls.Flags().BoolVar(&soloArchivados, "archived", false, "solo los archivados por falta de actividad (vuelven al retomar una sesión suya)")
	ls.Flags().BoolVar(&soloCerrados, "closed", false, "solo los cerrados")
	ls.Flags().StringVar(&fRepo, "repo", "", "solo los que sirven para este repo")

	// ---- close ----
	cerrar := &cobra.Command{
		Use:   "close <workspace> <hilo>",
		Short: "Cierra un hilo (deja de ofrecerse y de sugerirse; lo guardado se conserva)",
		Args:  cobra.ExactArgs(2),
		RunE: func(c *cobra.Command, args []string) error {
			u, err := base()
			if err != nil {
				return err
			}
			var h domain.Hilo
			if err := pedir(c.Context(), http.MethodPost, ruta(u, args[0], "hilos", args[1], "cerrar"), nil, &h, *persona); err != nil {
				return err
			}
			fmt.Fprintf(c.OutOrStdout(), "Hilo %s cerrado: %s\n", h.ID, h.Nombre)
			return nil
		},
	}

	// ---- to-card ----
	var titulo string
	aTarjeta := &cobra.Command{
		Use:   "to-card <workspace> <hilo>",
		Short: "Convierte un hilo en tarjeta: le cuelga sus sesiones y sus observaciones",
		Long: "Crea una tarjeta en el tablero del workspace y le asigna, retroactivamente, las sesiones y\n" +
			"observaciones del hilo que aún no tienen tarjeta. Las notas, decisiones y problemas pasan a\n" +
			"su bitácora. Un hilo se convierte una sola vez y queda cerrado: ya no admite sesiones nuevas.",
		Args: cobra.ExactArgs(2),
		RunE: func(c *cobra.Command, args []string) error {
			u, err := base()
			if err != nil {
				return err
			}
			cuerpo, _ := json.Marshal(memoriaapi.PeticionConversion{Titulo: titulo})
			var res app.ResultadoConversion
			if err := pedir(c.Context(), http.MethodPost, ruta(u, args[0], "hilos", args[1], "tarjeta"), cuerpo, &res, *persona); err != nil {
				return err
			}
			contarConversion(c.OutOrStdout(), res)
			return nil
		},
	}
	aTarjeta.Flags().StringVar(&titulo, "title", "", "título de la tarjeta (por defecto el nombre del hilo)")

	// ---- set ----
	poner := &cobra.Command{
		Use:   "set <workspace> <sesion> <hilo>",
		Short: "Pone una sesión en un hilo (id o nombre); con «ninguno» la saca",
		Args:  cobra.ExactArgs(3),
		RunE: func(c *cobra.Command, args []string) error {
			u, err := base()
			if err != nil {
				return err
			}
			ref := args[2]
			if strings.EqualFold(strings.TrimSpace(ref), "ninguno") { // como hilo_set del MCP
				ref = ""
			}
			cuerpo, _ := json.Marshal(memoriaapi.PeticionAsignarHilo{Hilo: ref})
			var res memoriaapi.RespuestaAsignarHilo
			if err := pedir(c.Context(), http.MethodPut, ruta(u, args[0], "sesiones", args[1], "hilo"), cuerpo, &res, *persona); err != nil {
				return err
			}
			if res.Hilo == nil {
				fmt.Fprintf(c.OutOrStdout(), "La sesión %s ya no está en ningún hilo.\n", res.Sesion.ID)
			} else {
				fmt.Fprintf(c.OutOrStdout(), "La sesión %s está en el hilo %s (%s).\n", res.Sesion.ID, res.Hilo.ID, res.Hilo.Nombre)
			}
			return nil
		},
	}

	// ---- suggest ----
	sugerir := &cobra.Command{
		Use:   "suggest <workspace> <sesion>",
		Short: "Muestra qué hilo le toca a una sesión (el que dejó el cierre y los que se parecen)",
		Args:  cobra.ExactArgs(2),
		RunE: func(c *cobra.Command, args []string) error {
			u, err := base()
			if err != nil {
				return err
			}
			var s app.SugerenciaHilo
			if err := pedir(c.Context(), http.MethodGet, ruta(u, args[0], "hilos", "sugerencia")+"?"+url.Values{"sesion": {args[1]}}.Encode(), nil, &s, ""); err != nil {
				return err
			}
			imprimirSugerencia(c.OutOrStdout(), args[0], args[1], s)
			return nil
		},
	}

	hilo.AddCommand(nuevo, ls, cerrar, aTarjeta, poner, sugerir, comandoArchivarImportados(home), comandoBorrarImportados(home))
	return []*cobra.Command{hilo}
}

func imprimirHilos(w io.Writer, hs []app.HiloVista) {
	if len(hs) == 0 {
		fmt.Fprintln(w, "No hay hilos.")
		return
	}
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tESTADO\tNOMBRE\tREPOS\tSESIONES\tTARJETA\tCREADO\t")
	for _, h := range hs {
		repos := "-"
		if len(h.Repos) > 0 {
			repos = strings.Join(h.Repos, ",")
		}
		estado := h.Estado
		if h.EstaArchivado() {
			estado = "archivado"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%d\t%s\t%s\t\n", h.ID, estado, h.Nombre, repos, h.Sesiones, guion(h.Tarjeta), h.Creado.Local().Format(time.DateOnly))
	}
	_ = tw.Flush()
}

func imprimirSugerencia(w io.Writer, ws, sesion string, s app.SugerenciaHilo) {
	if s.Guardada == nil && len(s.Candidatas) == 0 {
		fmt.Fprintln(w, "Ningún hilo abierto se parece a lo trabajado en esta sesión (o ya tiene hilo o tarjeta).")
		return
	}
	if s.Guardada != nil {
		fmt.Fprintf(w, "El cierre sugirió el hilo %s (%s).\n", s.Guardada.ID, s.Guardada.Nombre)
	}
	for _, c := range s.Candidatas {
		fmt.Fprintf(w, "Se parece: %s (%s), puntaje %d\n", c.Hilo.ID, c.Hilo.Nombre, c.Puntaje())
	}
	fmt.Fprintf(w, "Para asignarla: amnesia thread set %s %s <hilo>\n", ws, sesion)
}

func contarConversion(w io.Writer, res app.ResultadoConversion) {
	fmt.Fprintf(w, "Tarjeta %s creada: %s\n", res.Tarjeta.ID, res.Tarjeta.Titulo)
	fmt.Fprintf(w, "Le colgué %d sesión(es) y %d observación(es).\n", res.Sesiones, res.Observaciones)
	for _, a := range res.Avisos {
		fmt.Fprintf(w, "Aviso: %s\n", a)
	}
}

// comandoArchivarImportados: `amnesia thread archive-imported`, limpieza de una
// sola vez de lo que dejó el escáner de sesiones externas (eliminado). No pasa por
// el daemon: abre la memoria de cada workspace directamente (SQLite en WAL admite
// que el daemon siga corriendo).
func comandoArchivarImportados(home *string) *cobra.Command {
	var ws string
	var seco bool
	c := &cobra.Command{
		Use:     "archive-imported",
		Aliases: []string{"archivar-importados"},
		Short:   "Archiva los hilos que creó solo el escáner de sesiones externas (ya eliminado)",
		Long: "El escáner de sesiones externas traía a la memoria las sesiones de claude abiertas a mano\n" +
			"fuera de amnesia y le creaba a cada una un hilo propio. Se eliminó; este comando archiva\n" +
			"esos hilos: los creados solos cuyas sesiones (al menos una) son todas de origen «externa»,\n" +
			"están terminadas y nunca se retomaron desde amnesia. Archivar no borra nada: el hilo vuelve\n" +
			"con la primera actividad. Con --dry-run solo lista lo que haría.",
		Example: "  amnesia thread archive-imported --dry-run\n  amnesia thread archive-imported --workspace personal",
		Args:    cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			rutas := config.Rutas(*home)
			alm := &memstore.Almacenes{Dir: rutas.Workspaces}
			defer alm.Cerrar()
			nombres, err := workspacesConMemoria(alm, rutas.Workspaces, ws)
			if err != nil {
				return err
			}
			return archivarImportados(c, &memoria.Servicio{Almacenes: alm}, nombres, seco)
		},
	}
	c.Flags().StringVar(&ws, "workspace", "", "solo este workspace (por defecto, todos los que tienen memoria)")
	c.Flags().BoolVar(&seco, "dry-run", false, "lista lo que archivaría sin escribir nada")
	return c
}

// comandoBorrarImportados: `amnesia thread delete-imported`, como
// archivar-importados pero borrando los hilos del escáner con sus sesiones y todo
// lo que cuelga de ellas. Tampoco pasa por el daemon.
func comandoBorrarImportados(home *string) *cobra.Command {
	var ws string
	var seco bool
	c := &cobra.Command{
		Use:     "delete-imported",
		Aliases: []string{"borrar-importados"},
		Short:   "Borra los hilos que creó solo el escáner de sesiones externas, con sus sesiones",
		Long: "Elige los mismos hilos que archivar-importados (también los que ya se archivaron) y los\n" +
			"borra con todo lo suyo, cada hilo en una transacción: sus sesiones y turnos, las\n" +
			"observaciones que vienen solo de ellas, avisos, bloques de contexto, recuperaciones,\n" +
			"enviadas y marcas en meta, y las copias de transcript guardadas en la carpeta del\n" +
			"workspace. Lo compartido (observaciones con tarjeta o de otro hilo) se conserva desligado.\n" +
			"No se puede deshacer: prueba antes con --dry-run.",
		Example: "  amnesia thread delete-imported --dry-run\n  amnesia thread delete-imported --workspace personal",
		Args:    cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			rutas := config.Rutas(*home)
			alm := &memstore.Almacenes{Dir: rutas.Workspaces}
			defer alm.Cerrar()
			nombres, err := workspacesConMemoria(alm, rutas.Workspaces, ws)
			if err != nil {
				return err
			}
			return borrarImportados(c, &memoria.Servicio{Almacenes: alm}, nombres, seco)
		},
	}
	c.Flags().StringVar(&ws, "workspace", "", "solo este workspace (por defecto, todos los que tienen memoria)")
	c.Flags().BoolVar(&seco, "dry-run", false, "lista lo que borraría sin escribir nada")
	return c
}

// workspacesConMemoria devuelve el workspace pedido (si tiene memoria) o todos los
// que tienen una en dir, ordenados.
func workspacesConMemoria(alm *memstore.Almacenes, dir, ws string) ([]string, error) {
	if ws != "" {
		if !alm.Existe(ws) {
			return nil, fmt.Errorf("el workspace %q no tiene memoria en %s", ws, dir)
		}
		return []string{ws}, nil
	}
	ents, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range ents {
		if e.IsDir() && alm.Existe(e.Name()) {
			out = append(out, e.Name())
		}
	}
	sort.Strings(out)
	return out, nil
}

func archivarImportados(c *cobra.Command, svc *memoria.Servicio, nombres []string, seco bool) error {
	w := c.OutOrStdout()
	verbo := "Archivados"
	if seco {
		verbo = "Se archivarían (--dry-run, sin cambios)"
	}
	total := 0
	for _, n := range nombres {
		hs, err := svc.ArchivarImportados(c.Context(), n, seco)
		if err != nil {
			return fmt.Errorf("%s: %w", n, err)
		}
		if len(hs) == 0 {
			continue
		}
		fmt.Fprintf(w, "%s en %s: %d\n", verbo, n, len(hs))
		tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
		for _, h := range hs {
			fmt.Fprintf(tw, "  %s\t%d sesión(es)\t%s\t\n", h.Hilo.ID, h.Sesiones, h.Hilo.Nombre)
		}
		_ = tw.Flush()
		total += len(hs)
	}
	if total == 0 {
		fmt.Fprintln(w, "No hay hilos importados por el escáner que archivar.")
	}
	return nil
}

func borrarImportados(c *cobra.Command, svc *memoria.Servicio, nombres []string, seco bool) error {
	w := c.OutOrStdout()
	verbo := "Borrados"
	if seco {
		verbo = "Se borrarían (--dry-run, sin cambios)"
	}
	var total memstore.Borrado
	hilos, archivos := 0, 0
	for _, n := range nombres {
		hs, err := svc.BorrarImportados(c.Context(), n, seco)
		if len(hs) > 0 {
			fmt.Fprintf(w, "%s en %s: %d hilo(s)\n", verbo, n, len(hs))
			tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
			for _, h := range hs {
				b := h.Borrado
				fmt.Fprintf(tw, "  %s\t%s\tsesiones: %s\t%d turno(s)\t%d observación(es)\t%d archivo(s)\t\n",
					h.Hilo.ID, h.Hilo.Nombre, strings.Join(h.Sesiones, ","), b.Turnos, b.Observaciones, len(h.Archivos))
				sumarBorrado(&total, b)
			}
			_ = tw.Flush()
			for _, h := range hs {
				for _, a := range h.Archivos {
					fmt.Fprintf(w, "  archivo de %s: %s\n", h.Hilo.ID, a)
				}
				archivos += len(h.Archivos)
			}
			hilos += len(hs)
		}
		if err != nil {
			return fmt.Errorf("%s: %w", n, err)
		}
	}
	if hilos == 0 {
		fmt.Fprintln(w, "No hay hilos importados por el escáner que borrar.")
		return nil
	}
	fmt.Fprintf(w, "Total: %d hilo(s), %d sesión(es), %d turno(s), %d observación(es) (%d desligada(s) que se conservan), "+
		"%d recuperación(es), %d enviada(s), %d aviso(s), %d bloque(s) de contexto, %d marca(s) en meta, %d archivo(s).\n",
		hilos, total.Sesiones, total.Turnos, total.Observaciones, total.Desligadas,
		total.Recuperaciones, total.Enviadas, total.Avisos, total.Bloques, total.Meta, archivos)
	return nil
}

func sumarBorrado(t *memstore.Borrado, b memstore.Borrado) {
	t.Sesiones += b.Sesiones
	t.Turnos += b.Turnos
	t.Observaciones += b.Observaciones
	t.Desligadas += b.Desligadas
	t.Recuperaciones += b.Recuperaciones
	t.Enviadas += b.Enviadas
	t.Avisos += b.Avisos
	t.Bloques += b.Bloques
	t.Meta += b.Meta
}
