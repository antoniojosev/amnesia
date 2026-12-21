package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/antoniojosev/amnesia/internal/entornovar"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/spf13/cobra"

	"github.com/antoniojosev/amnesia/internal/agente"
	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/config"
	"github.com/antoniojosev/amnesia/internal/pty"
	"github.com/antoniojosev/amnesia/internal/puente"
	"github.com/antoniojosev/amnesia/internal/transport/mcpcanal"
)

// teclaSoltar (Ctrl+]) suelta la terminal sin cerrarla, como en telnet.
const teclaSoltar = 0x1d

func comandosTrabajo(home, persona *string) []*cobra.Command {
	base := func() (string, error) {
		cfg, err := config.Cargar(*home)
		if err != nil {
			return "", err
		}
		return urlDaemon(cfg), nil
	}

	// ---- work ----
	var repo, rama, modelo string
	var engancharTras bool
	work := &cobra.Command{
		Use:   "work <tablero> <tarjeta>",
		Short: "Trabaja una tarjeta: worktree + terminal anclada + claude con la tarjeta",
		Long: "Crea (o reutiliza) la rama y el worktree de la tarjeta según su workspace, reserva un puerto,\n" +
			"corre el bootstrap del workspace y abre la terminal de la tarjeta con claude dentro.\n" +
			"Si la tarjeta ya tiene una sesión de claude con conversación guardada, la retoma.\n" +
			"Si la terminal ya está viva, la devuelve tal cual. Con --attach se engancha al terminar.",
		Args: cobra.ExactArgs(2),
		RunE: func(c *cobra.Command, args []string) error {
			u, err := base()
			if err != nil {
				return err
			}
			cuerpo, _ := json.Marshal(map[string]string{"repo": repo, "base": rama, "modelo": modelo})
			var res app.ResultadoTrabajo
			if err := pedir(c.Context(), http.MethodPost, u+"/api/tableros/"+url.PathEscape(args[0])+"/tarjetas/"+url.PathEscape(args[1])+"/trabajar", cuerpo, &res, *persona); err != nil {
				return err
			}
			out := c.OutOrStdout()
			switch {
			case res.Existia:
				fmt.Fprintf(out, "La terminal de %s ya estaba abierta: %s\n", args[1], res.Terminal)
			default:
				que := fmt.Sprintf("Sesión nueva %s para %s", res.Sesion.ID, args[1])
				if res.Retomada {
					que = fmt.Sprintf("Retomada la sesión %s de %s", res.Sesion.ID, args[1])
				}
				rama := "rama " + res.Rama
				if res.Rama == "" {
					rama = "sin worktree"
				}
				fmt.Fprintf(out, "%s en %s (%s, puerto %d)\n", que, res.Worktree, rama, res.Puerto)
				if res.Aviso != "" {
					fmt.Fprintf(out, "Aviso: %s\n", res.Aviso)
				}
			}
			if engancharTras {
				return enganchar(c.Context(), u, res.Terminal, out)
			}
			fmt.Fprintf(out, "Engánchate con: amnesia term attach %s\n", res.Terminal)
			return nil
		},
	}
	work.Flags().StringVar(&repo, "repo", "", "repo gestionado del workspace (por defecto el de la tarjeta o el único)")
	work.Flags().StringVar(&rama, "base", "", "rama base (por defecto la del workspace)")
	work.Flags().StringVar(&modelo, "model", "", "modelo de claude (por defecto el del workspace: opusplan si no fija otro)")
	work.Flags().BoolVarP(&engancharTras, "attach", "a", false, "engancharse a la terminal al terminar")

	// ---- term ----
	term := &cobra.Command{Use: "term", Short: "Terminales de las tarjetas"}
	term.AddCommand(&cobra.Command{
		Use:   "ls",
		Short: "Lista las terminales del host",
		RunE: func(c *cobra.Command, _ []string) error {
			u, err := base()
			if err != nil {
				return err
			}
			var ts []pty.Info
			if err := pedir(c.Context(), http.MethodGet, u+"/api/terminales", nil, &ts, ""); err != nil {
				return err
			}
			// vivas=1: solo el registro vivo, sin el historial de la memoria (un daemon
			// viejo lo ignora y devuelve el registro, que es lo mismo).
			var ss []agente.Sesion
			_ = pedir(c.Context(), http.MethodGet, u+"/api/sesiones?vivas=1", nil, &ss, "")
			estado := map[string]agente.Sesion{}
			for _, s := range ss {
				// Una terminal se reutiliza entre sesiones: manda la que sigue en
				// marcha, y entre las demás la primera (la más reciente).
				if previa, hay := estado[s.Terminal]; hay && !(enMarcha(s) && !enMarcha(previa)) {
					continue
				}
				estado[s.Terminal] = s
			}
			out := c.OutOrStdout()
			if len(ts) == 0 {
				fmt.Fprintln(out, "No hay terminales.")
			}
			for _, t := range ts {
				viva := "viva"
				if !t.Viva {
					viva = fmt.Sprintf("cerrada (%d)", t.Codigo)
				}
				agenteTxt := "-"
				if s, ok := estado[t.ID]; ok {
					agenteTxt = string(s.Estado)
					if s.Motivo != "" {
						agenteTxt += ": " + s.Motivo
					}
				}
				fmt.Fprintf(out, "%-28s %-10s %-12s clientes %d  agente %s\n", t.ID, t.Tarjeta, viva, t.Clientes, agenteTxt)
			}
			return nil
		},
	})
	term.AddCommand(&cobra.Command{
		Use:   "attach <terminal>",
		Short: "Engancha la terminal en esta consola (Ctrl+] para soltarla sin cerrarla)",
		Args:  cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			u, err := base()
			if err != nil {
				return err
			}
			return enganchar(c.Context(), u, args[0], c.OutOrStdout())
		},
	})

	// ---- hook (lo invoca Claude Code; nunca debe romper la sesión) ----
	hook := &cobra.Command{Use: "hook", Short: "Puentes de hooks de Claude Code (uso interno)", Hidden: true}
	var hURL, hSesion string
	var hCodigo int
	ss := &cobra.Command{
		Use:   "session-start",
		Short: "Hook SessionStart: imprime el contexto de la tarjeta",
		RunE: func(c *cobra.Command, _ []string) error {
			_, _ = io.Copy(io.Discard, io.LimitReader(os.Stdin, 1<<20)) // el JSON del hook no hace falta
			ctx, cancel := context.WithTimeout(c.Context(), 5*time.Second)
			defer cancel()
			var raw json.RawMessage
			if err := pedir(ctx, http.MethodGet, hURL+"/hooks/session-start?sesion="+url.QueryEscape(hSesion), nil, &raw, ""); err != nil || len(raw) == 0 {
				fmt.Fprintln(c.OutOrStdout(), "{}")
				return nil
			}
			fmt.Fprintln(c.OutOrStdout(), string(raw))
			return nil
		},
	}
	sal := &cobra.Command{
		Use:     "output",
		Aliases: []string{"salida"},
		Short:   "Avisa al daemon del código de salida del agente",
		RunE: func(c *cobra.Command, _ []string) error {
			ctx, cancel := context.WithTimeout(c.Context(), 3*time.Second)
			defer cancel()
			_ = pedir(ctx, http.MethodPost, hURL+"/hooks/salida?sesion="+url.QueryEscape(hSesion)+"&codigo="+strconv.Itoa(hCodigo), nil, nil, "")
			return nil
		},
	}
	var hWorktree, hURLCommit string
	pc := &cobra.Command{
		Use:   "post-commit",
		Short: "Avisa al daemon de un commit (lo invoca el gancho post-commit del modo visible)",
		RunE: func(c *cobra.Command, _ []string) error {
			// Nunca falla: un commit no se estorba porque el daemon esté apagado.
			u := hURLCommit
			if u == "" {
				var err error
				if u, err = base(); err != nil {
					return nil
				}
			}
			ctx, cancel := context.WithTimeout(c.Context(), 3*time.Second)
			defer cancel()
			_ = pedir(ctx, http.MethodPost, strings.TrimRight(u, "/")+"/hooks/post-commit?worktree="+url.QueryEscape(hWorktree), nil, nil, "")
			return nil
		},
	}
	// Su propia variable: compartir hURL con ss y sal le daría el valor por
	// defecto de AMNESIA_URL en vez de la URL de la configuración (--home).
	pc.Flags().StringVar(&hURLCommit, "url", "", "URL del daemon (por defecto la de la configuración del --home)")
	pc.Flags().StringVar(&hWorktree, "worktree", "", "carpeta del worktree donde se hizo el commit")
	sal.Flags().IntVar(&hCodigo, "code", 0, "código de salida del agente")
	tm := &cobra.Command{
		Use:   "terminal",
		Short: "Hook SessionStart del plugin de amnesia: contexto de un agente abierto a mano en una terminal",
		RunE: func(c *cobra.Command, _ []string) error {
			// Nunca falla ni escribe nada que no sea JSON: fuera de una terminal de
			// amnesia, o en la sesión que lanzó amnesia (trae su propio contexto), calla.
			var in struct {
				Cwd    string `json:"cwd"`
				Source string `json:"source"`
			}
			_ = json.NewDecoder(io.LimitReader(os.Stdin, 1<<20)).Decode(&in)
			u, terminal := os.Getenv("AMNESIA_URL"), os.Getenv("AMNESIA_TERMINAL")
			if u == "" {
				// Sin AMNESIA_URL no hay a quién pedirle el contexto por HTTP: es un agente que
				// corre al otro lado de un ssh o un contenedor. Se le pregunta a la terminal.
				contextoPorPregunta(c.OutOrStdout(), abrirTTY, topePregunta)
				return nil
			}
			if terminal == "" || puente.Gestionada(os.Getenv) {
				fmt.Fprintln(c.OutOrStdout(), "{}")
				return nil
			}
			if in.Cwd == "" {
				in.Cwd, _ = os.Getwd()
			}
			cuerpo, _ := json.Marshal(app.PeticionContextoTerminal{Terminal: terminal, Cwd: in.Cwd, Agente: "claude", Fuente: in.Source})
			ctx, cancel := context.WithTimeout(c.Context(), 5*time.Second)
			defer cancel()
			var raw json.RawMessage
			if err := pedir(ctx, http.MethodPost, strings.TrimRight(u, "/")+"/hooks/terminal/contexto", cuerpo, &raw, ""); err != nil || len(raw) == 0 {
				fmt.Fprintln(c.OutOrStdout(), "{}")
				return nil
			}
			fmt.Fprintln(c.OutOrStdout(), string(raw))
			return nil
		},
	}
	av := &cobra.Command{
		Use:     "notices",
		Aliases: []string{"avisos"},
		Short:   "Hook UserPromptSubmit del plugin de amnesia: avisos pendientes de un agente abierto a mano en una terminal",
		RunE: func(c *cobra.Command, _ []string) error {
			avisosDeTerminal(c.Context(), os.Stdin, c.OutOrStdout(), os.Getenv)
			return nil
		},
	}
	var pSesion, pURL string
	hp := &cobra.Command{
		Use:     "permission",
		Aliases: []string{"permiso"},
		Short:   "Hook PermissionRequest: espera la decisión de la persona desde la interfaz de amnesia",
		Long: "Hook PermissionRequest de Claude Code. En una sesión que lanzó amnesia lleva --session; en el plugin del puente se\n" +
			"identifica por su terminal (AMNESIA_TERMINAL). Imprime allow o deny si la persona decidió desde la interfaz y «{}» si\n" +
			"no (sin interfaz abierta, plazo vencido o cualquier fallo): entonces Claude pregunta en la terminal.",
		RunE: func(c *cobra.Command, _ []string) error {
			permisoDeAgente(c.Context(), os.Stdin, c.OutOrStdout(), os.Getenv, pURL, pSesion)
			return nil
		},
	}
	hp.Flags().StringVar(&pURL, "url", "", "URL del daemon (por defecto AMNESIA_URL)")
	hp.Flags().StringVar(&pSesion, "session", "", "id de la sesión que lanzó amnesia (vacío en un agente abierto a mano)")
	cn := &cobra.Command{
		Use:     "channel",
		Aliases: []string{"canal"},
		Short:   "Servidor de canal (channels) de Claude Code: empuja al momento los avisos urgentes de la sesión",
		Long: "Servidor MCP por stdio que Claude Code lanza cuando la sesión se abrió con canal.channels: true. " +
			"Por stdout solo sale JSON-RPC.",
		RunE: func(c *cobra.Command, _ []string) error {
			srv := &mcpcanal.Servidor{URL: hURL, Sesion: hSesion, Token: tokenPara(hURL), Log: slog.New(slog.NewTextHandler(os.Stderr, nil))}
			return srv.Servir(c.Context(), os.Stdin, os.Stdout)
		},
	}
	for _, x := range []*cobra.Command{ss, sal, cn} {
		x.Flags().StringVar(&hURL, "url", os.Getenv("AMNESIA_URL"), "URL del daemon")
		x.Flags().StringVar(&hSesion, "session", entornovar.Leer("AMNESIA_SESSION", "AMNESIA_SESION"), "id de sesión")
	}
	hook.AddCommand(ss, sal, pc, tm, av, cn, hp)

	return []*cobra.Command{work, term, hook}
}

func pedir(ctx context.Context, metodo, u string, cuerpo []byte, salida any, persona string) error {
	var body io.Reader
	if cuerpo != nil {
		body = bytes.NewReader(cuerpo)
	}
	req, err := http.NewRequestWithContext(ctx, metodo, u, body)
	if err != nil {
		return err
	}
	if cuerpo != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if persona != "" {
		req.Header.Set("X-Amnesia-Autor", "persona:"+persona)
	}
	autorizar(req)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("el daemon no responde en %s; arráncalo con amnesia serve", req.URL.Host)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(res.Body, 8<<20))
	if res.StatusCode >= 300 {
		var e struct{ Error string }
		if json.Unmarshal(b, &e) == nil && e.Error != "" {
			return errors.New(e.Error)
		}
		return fmt.Errorf("%s %s: %s", metodo, req.URL.Path, res.Status)
	}
	if salida != nil {
		if raw, ok := salida.(*json.RawMessage); ok {
			*raw = append((*raw)[:0], bytes.TrimSpace(b)...)
			return nil
		}
		return json.Unmarshal(b, salida)
	}
	return nil
}

// enganchar conecta la consola a la terminal por WebSocket en modo raw.
func enganchar(ctx context.Context, base, terminal string, out io.Writer) error {
	ws := "ws" + strings.TrimPrefix(base, "http") + "/api/terminales/" + url.PathEscape(terminal) + "/ws"
	conn, _, err := websocket.Dial(ctx, ws, &websocket.DialOptions{HTTPHeader: cabecerasDaemon(base)})
	if err != nil {
		return fmt.Errorf("no pude engancharme a %s: %w", terminal, err)
	}
	defer conn.CloseNow()
	conn.SetReadLimit(4 << 20)

	restaurar, err := modoRaw()
	if err != nil {
		return fmt.Errorf("esta consola no es una terminal: %w", err)
	}
	defer restaurar()

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	enviarTam := func() {
		if cols, rows, err := tamConsola(); err == nil {
			b, _ := json.Marshal(map[string]any{"tipo": "tam", "cols": cols, "rows": rows})
			_ = conn.Write(ctx, websocket.MessageText, b)
		}
	}
	enviarTam()
	winch := avisosDeTam(ctx)
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-winch:
				enviarTam()
			}
		}
	}()

	soltada := make(chan struct{})
	go func() {
		buf := make([]byte, 4096)
		for {
			n, err := os.Stdin.Read(buf)
			if err != nil {
				cancel()
				return
			}
			if i := bytes.IndexByte(buf[:n], teclaSoltar); i >= 0 {
				if i > 0 {
					_ = conn.Write(ctx, websocket.MessageBinary, buf[:i])
				}
				close(soltada)
				cancel()
				return
			}
			if conn.Write(ctx, websocket.MessageBinary, buf[:n]) != nil {
				return
			}
		}
	}()

	for {
		tipo, datos, err := conn.Read(ctx)
		if err != nil {
			select {
			case <-soltada:
				fmt.Fprint(out, "\r\n[amnesia] terminal soltada; sigue viva.\r\n")
			default:
			}
			return nil
		}
		if tipo == websocket.MessageBinary {
			_, _ = out.Write(datos)
			continue
		}
		var m struct {
			Tipo   string `json:"tipo"`
			Codigo int    `json:"codigo"`
		}
		if json.Unmarshal(datos, &m) == nil {
			switch m.Tipo {
			case "fin":
				fmt.Fprintf(out, "\r\n[amnesia] la terminal terminó (código %d).\r\n", m.Codigo)
				return nil
			case "lento":
				fmt.Fprint(out, "\r\n[amnesia] reenganchando…\r\n")
				restaurar()
				return enganchar(context.WithoutCancel(ctx), base, terminal, out)
			}
		}
	}
}

// enMarcha indica si el agente de la sesión sigue vivo (ni terminó ni falló).
func enMarcha(s agente.Sesion) bool {
	return s.Estado != agente.Terminada && s.Estado != agente.Fallo
}
