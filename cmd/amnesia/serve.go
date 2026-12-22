package main

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/antoniojosev/amnesia/internal/acceso"
	"github.com/antoniojosev/amnesia/internal/actualizacion"
	"github.com/antoniojosev/amnesia/internal/aislamiento"
	"github.com/antoniojosev/amnesia/internal/diagnostico"
	"github.com/antoniojosev/amnesia/internal/entornovar"
	"github.com/antoniojosev/amnesia/internal/transport/codigoapi"
	"github.com/antoniojosev/amnesia/internal/transport/general"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"sync"
	"time"

	"github.com/antoniojosev/amnesia/internal/adapters/docker"
	"github.com/antoniojosev/amnesia/internal/adapters/gh"
	"github.com/antoniojosev/amnesia/internal/adapters/git"
	"github.com/antoniojosev/amnesia/internal/adapters/hubstore"
	"github.com/antoniojosev/amnesia/internal/adapters/memstore"
	"github.com/antoniojosev/amnesia/internal/adapters/puertos"
	"github.com/antoniojosev/amnesia/internal/agente"
	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/canal"
	"github.com/antoniojosev/amnesia/internal/cierre"
	"github.com/antoniojosev/amnesia/internal/commits"
	"github.com/antoniojosev/amnesia/internal/config"
	"github.com/antoniojosev/amnesia/internal/daemon"
	"github.com/antoniojosev/amnesia/internal/dialogo"
	"github.com/antoniojosev/amnesia/internal/diffstat"
	"github.com/antoniojosev/amnesia/internal/distros"
	"github.com/antoniojosev/amnesia/internal/entorno/datos"
	"github.com/antoniojosev/amnesia/internal/entorno/inspector"
	"github.com/antoniojosev/amnesia/internal/entorno/manifiesto"
	puertosentorno "github.com/antoniojosev/amnesia/internal/entorno/puertos"
	"github.com/antoniojosev/amnesia/internal/entorno/snapshots"
	"github.com/antoniojosev/amnesia/internal/gitvista"
	"github.com/antoniojosev/amnesia/internal/hub"
	"github.com/antoniojosev/amnesia/internal/integraciones"
	"github.com/antoniojosev/amnesia/internal/orquestador"
	"github.com/antoniojosev/amnesia/internal/peers"
	"github.com/antoniojosev/amnesia/internal/pty"
	"github.com/antoniojosev/amnesia/internal/puente"
	"github.com/antoniojosev/amnesia/internal/ramas"
	"github.com/antoniojosev/amnesia/internal/sensor"
	"github.com/antoniojosev/amnesia/internal/shellenv"
	"github.com/antoniojosev/amnesia/internal/transport/adjuntosapi"
	"github.com/antoniojosev/amnesia/internal/transport/archivosapi"
	"github.com/antoniojosev/amnesia/internal/transport/canalapi"
	"github.com/antoniojosev/amnesia/internal/transport/configapi"
	"github.com/antoniojosev/amnesia/internal/transport/distrosapi"
	"github.com/antoniojosev/amnesia/internal/transport/entornoapi"
	"github.com/antoniojosev/amnesia/internal/transport/gitapi"
	"github.com/antoniojosev/amnesia/internal/transport/httpapi"
	"github.com/antoniojosev/amnesia/internal/transport/integracionesapi"
	"github.com/antoniojosev/amnesia/internal/transport/mcpadmin"
	"github.com/antoniojosev/amnesia/internal/transport/mcpcard"
	"github.com/antoniojosev/amnesia/internal/transport/mcpenv"
	"github.com/antoniojosev/amnesia/internal/transport/memoriaapi"
	"github.com/antoniojosev/amnesia/internal/transport/orqapi"
	"github.com/antoniojosev/amnesia/internal/transport/permisosapi"
	"github.com/antoniojosev/amnesia/internal/transport/prapi"
	"github.com/antoniojosev/amnesia/internal/transport/terminalesapi"
	"github.com/antoniojosev/amnesia/internal/transport/termws"
	"github.com/antoniojosev/amnesia/internal/transport/trabajoapi"
	"github.com/antoniojosev/amnesia/internal/transport/ui"
	"github.com/antoniojosev/amnesia/internal/version"
	"github.com/antoniojosev/amnesia/internal/workspace"
	"github.com/antoniojosev/amnesia/web"
)

// El worker de cierre registra los commits de la sesión solo si su Fuente
// implementa cierre.RegistradorCommits, y lo comprueba en tiempo de ejecución
// (app no puede importar cierre: formaría un ciclo). Este chequeo en compilación
// evita que un cambio de firma en Trabajo.RegistrarCommits lo apague sin avisar.
var _ cierre.RegistradorCommits = (*app.Trabajo)(nil)

// Lo mismo con el relevo: sin este método el worker no dejaría armado el relevo
// de las sesiones que terminan, y nada lo avisaría.
var _ cierre.ArmadorRelevo = (*app.Trabajo)(nil)

// usarEntornoShell hace que las terminales y los agentes reciban el entorno de la
// shell de login de la persona (según entorno.shell de cada workspace) y registra
// sus valores secretos para tacharlos de lo que amnesia guarda o comparte. Lo
// lee ya, en segundo plano, para que la primera terminal no espere a la shell.
func usarEntornoShell(binario string) {
	if runtime.GOOS == "windows" {
		return
	}
	r := shellenv.Nuevo(shellenv.Opciones{Binario: binario, Base: workspace.EntornoMinimo(nil)})
	if r == nil {
		slog.Default().Info("entorno de la shell: sin $SHELL utilizable; las terminales usan el entorno mínimo")
		return
	}
	r.AlLeer = sensor.RegistrarSecretos
	workspace.UsarShell(r)
	go func() {
		if env, err := r.Entorno(); err != nil {
			slog.Default().Warn("entorno de la shell: no se pudo leer; las terminales usan el entorno mínimo", "shell", r.Estado().Shell, "err", err)
		} else {
			slog.Default().Info("entorno de la shell leído", "shell", r.Estado().Shell, "variables", len(env))
		}
	}()
}

// servir monta el daemon del host: hub local (SQLite), terminales, sesiones de
// agente, hooks y workspaces; bloquea hasta que ctx se cancela.
func servir(ctx context.Context, cfg config.Config, rutas config.RutasAmnesia, persona string, debug bool) error {
	if persona == "" {
		persona = cfg.Persona
	}
	personaPorDefecto := false
	if persona == "" {
		// Recién instalado y sin config: el usuario del sistema, para que crear tarjetas
		// funcione y las distros que instale este orquestador hereden la misma persona.
		// La interfaz ofrece elegir otra (onboarding) y reinicia el daemon.
		persona, personaPorDefecto = config.PersonaDelSistema(), true
		slog.Info("persona por defecto: el usuario del sistema (cámbiala con person en config.yaml)", "persona", persona)
	}
	store, err := hubstore.Abrir(filepath.Join(rutas.Hub, "hub.db"))
	if err != nil {
		return fmt.Errorf("abriendo el hub: %w", err)
	}
	defer store.Close()
	h, err := hub.Abrir(ctx, store, hub.ConHost(cfg.Host))
	if err != nil {
		return fmt.Errorf("reconstruyendo el hub: %w", err)
	}
	svc := app.NuevoServicio(h)

	reservas, err := puertos.Abrir(filepath.Join(rutas.Home, "puertos.db"))
	if err != nil {
		return fmt.Errorf("abriendo reservas de puertos: %w", err)
	}
	defer reservas.Cerrar()

	for _, d := range []string{rutas.Workspaces, rutas.Run, rutas.Logs} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return err
		}
	}
	wss, err := workspace.Cargar(rutas.Workspaces)
	if err != nil {
		return fmt.Errorf("cargando workspaces: %w", err)
	}
	for _, ws := range wss {
		if err := workspace.Validar(ws); err != nil {
			return fmt.Errorf("workspace %s: %w", ws.Nombre, err)
		}
	}

	binario, err := os.Executable()
	if err != nil {
		return err
	}
	binario, _ = filepath.EvalSymlinks(binario)
	usarEntornoShell(binario)

	// Acceso: toda la API pide credencial (token del daemon, cookie del navegador o
	// vínculo). Ver internal/acceso.
	token, err := acceso.CargarOCrear(rutas.Token)
	if err != nil {
		return fmt.Errorf("token del daemon: %w", err)
	}
	concedidos, err := acceso.AbrirConcedidos(rutas.Concedidos)
	if err != nil {
		return fmt.Errorf("vínculos concedidos: %w", err)
	}
	guardia := &acceso.Guardia{Token: token, Modo: cfg.Auth, Concedidos: concedidos, Exento: ui.EsDeLaInterfaz, Log: slog.Default()}
	if cfg.Auth == acceso.ModoPermisivo {
		slog.Default().Warn("auth: permissive: la API acepta peticiones sin credencial y las anota; pon auth: enforce cuando no aparezcan más")
	}

	diffs := &diffstat.Cache{}
	sesiones := agente.NuevoRegistro()
	tr := &app.Trabajo{
		Svc:         svc,
		Preparador:  workspace.Preparador{Git: git.Cliente{Timeout: 2 * time.Minute}, Puertos: reservas, Home: rutas.Home},
		Sesiones:    sesiones,
		Binario:     binario,
		URLDaemon:   "http://" + cfg.Escuchar,
		TokenDaemon: token,

		AccesoGeneralHost: accesoGeneralHost(rutas.Home, cfg.AccesoGeneral),
		DestructivosHost:  cfg.Permisos.Destructivos,
		DirRun:            rutas.Run,
		ConfigMCP:         configMCPSesion,
		DirRelevos:        rutas.Relevos,
		DirAdjuntos:       rutas.Adjuntos,
		Persona:           persona,

		ArchivarHilosDias: cfg.Hilos.ArchivarDias,
		DiffDe:            diffs.Consultar,
	}
	// Las alertas de la interfaz (permiso, pregunta) llevan la clave del hilo de la sesión.
	sesiones.ClaveHilo = tr.ClaveDeHilo
	// PRs: la detección de repos[].prs y la pestaña PR (con su refresco en segundo plano).
	detectorPRs := &app.DetectorPRs{Trabajo: tr, Consultor: gh.Cliente{}, Git: git.Cliente{Timeout: 10 * time.Second}}
	prsGitHub := &app.PRsGitHub{
		Trabajo: tr, GH: gh.Cliente{}, Git: git.Cliente{Timeout: 10 * time.Second}, Detector: detectorPRs,
		Intervalo: intervaloPRs(cfg.PRs.RefrescoS), MaxPorCiclo: cfg.PRs.MaxPorCiclo,
	}
	tr.PRDeHilo = prsGitHub.PRDeHilo
	go prsGitHub.Correr(ctx)
	// Aviso de versiones nuevas: la última release de GitHub, como mucho una vez al día.
	versionNueva := &actualizacion.Comprobador{
		Actual: version.Version, Activa: cfg.Actualizaciones.Activa(), Ruta: filepath.Join(rutas.Home, "actualizacion.json"),
	}
	go versionNueva.Correr(ctx)
	// Puente de agentes: un claude u opencode abierto a mano en cualquier terminal de
	// amnesia conoce amnesia y puede usar la interfaz, sin tocar su configuración.
	tr.Host = cfg.Host
	pte := puente.Puente{Dir: filepath.Join(rutas.Home, "agentes"), Binario: binario}
	if err := pte.Instalar(); err != nil {
		slog.Default().Warn("puente de agentes", "err", err)
	} else {
		tr.EnvAgentes = func() map[string]string { return pte.Entorno(tr.URLDaemon) }
	}
	// Servidores MCP y agentes de amnesia en el claude_config_dir de cada workspace
	// (nunca en el repo): al arrancar y antes de lanzar cada sesión.
	tr.Distribuir = distribuirWorkspace(slog.Default(), tr.URLDaemon)
	for _, ws := range wss {
		tr.Distribuir(ws)
	}
	// Integraciones opcionales (pm, Docker…): detección y configuración. El
	// Descubrir del entorno la usa para sumar la atribución de pm si está.
	integ := servicioIntegraciones(cfg, tr)
	tr.Descubrir = descubrirEntorno(integ)
	tr.PuertoDe = func(tarjeta string) int {
		ls, err := reservas.Listar(context.Background())
		if err != nil {
			return 0
		}
		for _, l := range ls {
			if l.Tarjeta == tarjeta {
				return l.Puerto
			}
		}
		return 0
	}
	// Puertos y proxy de los entornos: el daemon enruta <slug>.localhost y
	// /e/<slug>/ al puerto de loopback del entorno (ver entorno/puertos).
	arriendos := &arriendosTarjetas{listar: reservas.Listar}
	// Una tarjeta nunca recibe un puerto que un entorno ya reservó, ni al revés.
	propios := enlazarReservadores(reservas, puertosentorno.Config{
		Rangos:       tr.RangoPuertos,
		Arrendados:   arriendos.Puertos,
		Arrendatario: arriendos.Arrendatario,
		Pertenece:    arriendos.Pertenece,
	})
	// El Puertos de los entornos usa esa misma instancia: pm solo la decora.
	tr.Puertos = puertosEntorno(integ, propios)
	proxy := &puertosentorno.Proxy{
		Log:          slog.Default(),
		Destinos:     []puertosentorno.Destinos{propios, puertosentorno.DestinosFunc(arriendos.Destino)},
		HostsPropios: cfg.HostsPermitidos, // la interfaz sigue en esos nombres
	}
	// Inspector de peticiones: guarda lo que pasa por el proxy en los entornos que
	// lo activan y recibe webhooks. Si no se puede abrir, el proxy sigue sin él.
	inspectorEntorno := abrirInspector(rutas, tr, proxy)
	if inspectorEntorno != nil {
		defer inspectorEntorno.Inspector.Cerrar()
	}

	// Memoria: una base por workspace (<home>/workspaces/<ws>/memoria.db). Al
	// apagar, Apagar termina las terminales, espera a que cada una anote el fin
	// de su sesión y las compresiones de transcripts, y solo entonces la cierra.
	// Las sesiones que ya viven en las tarjetas se siembran en ella para que el
	// historial las incluya; es idempotente.
	tr.Memoria = &memstore.Almacenes{Dir: rutas.Workspaces}
	tr.Terminales = pty.NuevoGestor(tr.AlCerrarTerminal)
	tr.Terminales.Largo = time.Duration(cfg.Sensor.LargoS) * time.Second
	defer tr.Apagar(3 * time.Second)
	// Canal de avisos por sesión: lo que le pasa a lo que sigue cada sesión (su
	// tarjeta, su entorno, su hilo, las terminales de su workspace). Se cierra antes
	// que la memoria y las terminales (los defer corren al revés).
	avisos, err := app.NuevoCanal(tr, h, canal.Presupuesto{MaxPorHora: cfg.Canal.MaxPorHora, MaxTokens: cfg.Canal.MaxTokens})
	if err != nil {
		return err
	}
	defer avisos.Canal.Cerrar()
	tr.Canales = cfg.Canal.Channels // entrega inmediata de los avisos alta (opcional)
	// Permisos de los agentes decididos desde la interfaz: todo en memoria, nada
	// sobrevive al daemon.
	permisosAgentes := app.NuevoPermisos(tr, cfg.Permisos.Espera(), cfg.Permisos.Destructivos)
	// Los hosts remotos a los que la persona dijo «siempre» (dar contexto a un ssh o un
	// contenedor que pregunta por la terminal) sí se guardan; un archivo ilegible se
	// avisa y no se pisa.
	if err := permisosAgentes.UsarArchivoHosts(rutas.HostsContexto); err != nil {
		slog.Warn("contexto a hosts remotos: no se cargaron los hosts autorizados", "err", err)
	}
	// La pregunta de la terminal (OSC 7600): el daemon contesta según el proceso en primer plano.
	tr.Terminales.AlPreguntar = tr.ResponderPregunta
	tr.UsarWorkspaces(wss)

	// Entornos que amnesia lanza por tarjeta (up, down, destroy, acciones): el
	// manifiesto sale del workspace y lo que se lanza se supervisa aquí.
	manifiestos := &manifiesto.Servicio{Dir: rutas.Workspaces, Repo: tr.CarpetaRepo}
	tr.Entornos, err = montarEntornos(tr, integ, manifiestos, rutas)
	if err != nil {
		return fmt.Errorf("montando los entornos: %w", err)
	}
	defer tr.Entornos.Cerrar()
	// Herramienta de errores del entorno (trapline o un comando del workspace):
	// inyecta SENTRY_DSN al lanzar y responde GET …/entorno/errores.
	erroresEntorno := montarErrores(tr, integ, tr.Entornos.Ejecutar, rutas)
	tr.Entornos.Errores = erroresEntorno
	tr.ErroresDe = erroresEntorno.ErroresDe
	// Secretos del entorno: el .env del workspace (o su comando de cargar) llega al
	// proceso que se lanza; compartir e importar enlaces va por kip o por comando.
	secretosEntorno := montarSecretos(tr, integ, rutas)
	tr.Entornos.Secretos = secretosEntorno
	// Exponer la app de un entorno en la red local: solo con permitir_red, en un
	// listener aparte con token de un uso; se cierra con el entorno y con el daemon.
	redEntorno := montarRed(cfg, tr)
	defer redEntorno.Cerrar()
	// Atrapa-correos del entorno (Mailpit en Docker): SMTP_HOST y SMTP_PORT al
	// lanzar, bandeja por la API; se retira con el entorno.
	correoEntorno := montarCorreo(tr, integ)
	// Ciclo de vida: apaga el entorno de lo que pasó a hecho o descartada, lo
	// destruye a los N días y lista lo que sobra. Lo ajeno (las arenas anteriores)
	// solo se registra.
	limpieza := &app.Limpieza{Trabajo: tr, Entornos: tr.Entornos, Git: git.Cliente{Timeout: 30 * time.Second},
		AlBarrer: func() { redEntorno.BarrerHuerfanas(); correoEntorno.BarrerHuerfanos() }}
	go limpieza.Correr(ctx)
	// Logs unificados del entorno: archivos de lo que amnesia lanza, contenedores
	// de la tarjeta y un anillo en memoria con búsqueda y seguimiento en vivo.
	logsEntorno := &app.LogsEntorno{Trabajo: tr, Entornos: tr.Entornos}
	// Explorador de datos del entorno: conexiones a sus bases, en memoria. Con el
	// inspector, «antes y después» puede repetir una petición guardada.
	datosEntorno := &app.DatosEntorno{Trabajo: tr, Datos: &datos.Gestor{}}
	if inspectorEntorno != nil {
		datosEntorno.Repetidor = inspectorEntorno
	}
	defer datosEntorno.Datos.Cerrar()
	// Copias de datos del entorno (carpetas, archivos y volúmenes de Docker), con
	// los topes de config.yaml. Viven en la carpeta de estado del entorno.
	snapshotsEntorno := &app.SnapshotsEntorno{
		Trabajo: tr, Entornos: tr.Entornos, Datos: datosEntorno,
		Snapshots: &snapshots.Gestor{
			Docker: &docker.CLI{},
			Config: snapshots.Config{MaxPorEntorno: cfg.Snapshots.MaxPorEntorno, MaxBytes: int64(cfg.Snapshots.MaxMB) << 20},
		},
	}
	tr.Entornos.AlDestruir = func(tablero, tarjeta string) {
		logsEntorno.Olvidar(tablero, tarjeta)
		datosEntorno.Olvidar(tablero, tarjeta)
		snapshotsEntorno.Olvidar(tablero, tarjeta)
		erroresEntorno.Olvidar(tablero, tarjeta)
		correoEntorno.Olvidar(tablero, tarjeta)
		if inspectorEntorno != nil {
			inspectorEntorno.Olvidar(tablero, tarjeta)
		}
	}
	// Con el inspector, lo que amnesia lanza recibe la URL del receptor de webhooks.
	tr.Entornos.Webhooks = inspectorEntorno != nil
	defer logsEntorno.Cerrar()
	sembrarSesiones(ctx, svc, tr.Memoria, wss)

	cola, err := cierre.Abrir(rutas.DB)
	if err != nil {
		return fmt.Errorf("abriendo la cola de cierre: %w", err)
	}
	defer cola.Cerrar()
	conContextoUsuario := entornovar.Leer("AMNESIA_CLOSING_USER_CONTEXT", "AMNESIA_CIERRE_CONTEXTO_USUARIO") == "1"
	tr.Transcriptor = cierre.Transcripcion{ConContextoDeUsuario: conContextoUsuario}
	tr.Traspaso = cierre.Traspaso{ConContextoDeUsuario: conContextoUsuario}
	worker := &cierre.Worker{Cola: cola, Svc: svc, Memoria: tr.ServicioMemoria(), Sesiones: sesiones, Ejecutor: cierre.Claude{ConContextoDeUsuario: conContextoUsuario}, Fuente: tr, Log: slog.Default()}
	// Se para antes de cerrar la cola y la memoria (los defer corren al revés): un
	// cierre en curso termina o se interrumpe sin que su base se cierre debajo.
	pararWorker := worker.Lanzar(ctx)
	defer pararWorker(10 * time.Second)

	// Hilos sin actividad (14 días por defecto): se archivan al arrancar y cada hora.
	go tr.CorrerArchivadoDeHilos(ctx, time.Hour)

	vigilante := &commits.Vigilante{Cursor: commits.NuevoCursorArchivo(filepath.Join(rutas.Run, "commits.json"))}
	go vigilante.Vigilar(ctx, tr.Objetivos, 5*time.Second, func(o commits.Objetivo, cs []commits.Commit) {
		if err := svc.AplicarCommits(context.Background(), o.Tablero, cs, commits.MapeoPorDefecto()); err != nil {
			slog.Default().Warn("aplicar commits", "worktree", o.Worktree, "err", err)
		}
		// El primer commit en la rama de la tarjeta la pasa a en-curso, con o sin
		// marcas en el mensaje (modo invisible).
		if o.Tarjeta != "" {
			if _, err := svc.AvanzarPorRama(context.Background(), o.Tablero, o.Tarjeta, o.Worktree); err != nil {
				slog.Default().Warn("avanzar la tarjeta por su rama", "worktree", o.Worktree, "tarjeta", o.Tarjeta, "err", err)
			}
		}
	})

	receptor := &agente.Receptor{
		Registro: sesiones, Contextos: app.Contextos{Svc: svc, Trabajo: tr}, Log: slog.Default(), Conversacion: tr,
		AlSalirAgente: func(id string, codigo int) { tr.AlSalirAgente(context.Background(), id, codigo) },
		AlCommit:      vigilante.Forzar,
		Avisos:        avisos,
		Uso:           tr,
		Permisos:      permisosAgentes,
		AlParar: func(s agente.Sesion) {
			if s.Tarjeta != "" {
				vigilante.Forzar(s.Worktree) // los commits de la sesión, antes que el cierre
			}
			worker.AlParar(s) // con o sin tarjeta: la memoria guarda el cierre de toda sesión
		},
	}

	// Peers: anunciarse a las demás distros y, si es el orquestador, seguirlas.
	dirPeers := cfg.Peers.Dir
	switch dirPeers {
	case "-":
		dirPeers = ""
	case "":
		dirPeers = peers.DirPorDefecto(ctx)
	}
	slog.Default().Info("peers", "dir", dirPeers, "orquestador", cfg.Peers.Orquestador)
	propio := peers.Anuncio{
		Host: cfg.Host, URL: "http://" + cfg.Escuchar, Distro: os.Getenv("WSL_DISTRO_NAME"),
		Version: version.Version, PID: os.Getpid(), Orquestador: cfg.Peers.Orquestador,
	}
	var orq *orquestador.Orquestador
	var vinculos *acceso.Vinculos
	if cfg.Peers.Orquestador {
		if vinculos, err = acceso.AbrirVinculos(rutas.Vinculos); err != nil {
			return fmt.Errorf("vínculos: %w", err)
		}
		orq = &orquestador.Orquestador{Dir: dirPeers, Propio: propio, Log: slog.Default(), Token: token, Vinculos: vinculos}
	}

	// Lo que el entorno de una tarjeta registró como en marcha antes de reiniciar
	// ya nadie lo supervisa: se vuelve a vigilar o se registra como observado.
	go tr.Entornos.Reconciliar(ctx)

	anuncioHecho := make(chan struct{})
	defer func() {
		// Al parar, el anuncio se marca "apagado" (dormido, no inaccesible).
		select {
		case <-anuncioHecho:
		case <-time.After(2 * time.Second):
		}
	}()
	return daemon.Ejecutar(ctx, cfg, rutas, daemon.Opciones{
		Debug: debug,
		Proxy: proxy,
		// La guardia dice quién es; general aplica general_access a lo que hace el
		// asistente de la Terminal general en los workspaces de este daemon.
		Acceso: func(h http.Handler) http.Handler { return guardia.Envolver(general.Envolver(h, tr)) },
		Listo: func(string) {
			if dirPeers == "" {
				close(anuncioHecho)
			} else {
				go func() {
					defer close(anuncioHecho)
					peers.Anunciar(ctx, dirPeers, propio, peers.CadaLatido, nil, func(err error) {
						slog.Default().Warn("anuncio de peer", "dir", dirPeers, "err", err)
					})
				}()
			}
			if orq != nil {
				go orq.Correr(ctx)
			}
		},
		Registradores: []daemon.Registrador{func(mux *http.ServeMux) {
			wsApp := &app.Workspaces{Trabajo: tr, Dir: rutas.Workspaces, Home: homeUsuario(), Host: cfg.Host, Persona: persona, Git: git.Cliente{Timeout: 5 * time.Minute}}
			// Convertir en tarjeta el primer hilo de un workspace sin tablero le crea uno.
			tr.AsegurarTablero = wsApp.AsegurarTablero
			registrarRutas(mux, depsRutas{
				Svc: svc, Hub: h, Persona: persona, PersonaPorDefecto: personaPorDefecto, Reiniciar: reinicio.Pedir, Host: cfg.Host,
				Tableros: func() []string {
					ids, _ := store.Tableros(context.Background())
					return ids
				},
				Diff: diffs.Consultar,
				Puertos: func() map[string]int {
					ls, err := reservas.Listar(context.Background())
					if err != nil {
						return nil
					}
					m := make(map[string]int, len(ls))
					for _, l := range ls {
						m[l.Tarjeta] = l.Puerto
					}
					return m
				},
				Trabajo: tr, PRs: detectorPRs, PRsGitHub: prsGitHub,
				Canal: avisos.Canal, Avisos: avisos, Permisos: permisosAgentes, Limpieza: limpieza, Logs: logsEntorno, Inspector: inspectorEntorno, Datos: datosEntorno, Snapshots: snapshotsEntorno, Errores: erroresEntorno, Secretos: secretosEntorno, Red: redEntorno, Correo: correoEntorno, Integraciones: integ, Manifiestos: manifiestos, Workspaces: wsApp, Ajustes: &app.Ajustes{Home: rutas.Home, EnUso: cfg, Workspaces: wsApp},
				Receptor: receptor, Orq: orq, Sesiones: sesiones, Dist: web.Dist,
				Distros:  servicioDistros(persona, rutas, orq, vinculos, cfg.Host),
				Acceso:   &acceso.API{Guardia: guardia, Host: cfg.Host, URL: "http://" + cfg.Escuchar, Tipo: tipoEntorno()},
				Vinculos: vinculos,
				Aislamiento: func() []aislamiento.Hallazgo {
					return aislamiento.Revisar(aislamiento.Datos{AuthPermisivo: cfg.Auth == acceso.ModoPermisivo, PermiteRed: cfg.PermitirRed})
				},
				Token:         token,
				Ramas:         &ramas.Servicio{Clasificador: ramas.Claude{}},
				Actualizacion: versionNueva,
			})
		}},
	})
}

// intervaloPRs traduce prs.refresco_s: 0 = el valor por defecto, -1 = apagado.
func intervaloPRs(s int) time.Duration {
	if s < 0 {
		return -1
	}
	return time.Duration(s) * time.Second
}

// abrirInspector abre el almacén del inspector de peticiones y lo conecta al
// proxy de los entornos (para registrar lo que pasa y para repetir por él). Si no
// se puede abrir se registra y los entornos siguen sin inspector (nil).
func abrirInspector(rutas config.RutasAmnesia, tr *app.Trabajo, proxy *puertosentorno.Proxy) *app.InspectorEntorno {
	insp, err := inspector.Abrir(inspector.Config{Ruta: rutas.Inspector, Log: slog.Default()})
	if err != nil {
		slog.Default().Warn("inspector de peticiones no disponible", "err", err.Error())
		return nil
	}
	insp.Proxy = proxy
	proxy.Inspeccion = insp
	return &app.InspectorEntorno{Trabajo: tr, Inspector: insp}
}

// sembrarSesiones lleva a la memoria de cada workspace con tablero las sesiones
// que sus tarjetas ya tienen. Un fallo se registra y no impide arrancar.
func sembrarSesiones(ctx context.Context, svc *app.Servicio, memorias *memstore.Almacenes, wss []workspace.Workspace) {
	for _, ws := range wss {
		if ws.Tablero.ID == "" {
			continue
		}
		mem, err := memorias.De(ws.Nombre)
		if err != nil {
			slog.Default().Warn("memoria del workspace", "workspace", ws.Nombre, "err", err)
			continue
		}
		if _, err := svc.SembrarSesionesDeTablero(ctx, ws.Tablero.ID, ws.Nombre, mem); err != nil {
			slog.Default().Debug("sembrar sesiones del tablero", "workspace", ws.Nombre, "tablero", ws.Tablero.ID, "err", err)
		}
	}
}

// depsRutas son las dependencias del mux del daemon.
type depsRutas struct {
	Svc     *app.Servicio
	Hub     *hub.Hub
	Persona string
	// PersonaPorDefecto: la persona es el usuario del sistema, nadie la eligió.
	PersonaPorDefecto bool
	// Reiniciar para el daemon y lo vuelve a arrancar con la misma línea de órdenes
	// (nil: sin la ruta POST /api/daemon/reiniciar).
	Reiniciar func()
	Host      string
	Tableros  func() []string
	Diff      func(worktree, base string) (diffstat.Stat, bool)
	Puertos   func() map[string]int
	Trabajo   *app.Trabajo
	// PRs detecta los pull requests de las tarjetas con gh (nil: sin detección).
	PRs *app.DetectorPRs
	// PRsGitHub responde la pestaña PR de tarjetas e hilos (nil: sin esas rutas).
	PRsGitHub *app.PRsGitHub
	// Canal y Avisos responden los avisos por sesión y el hook de los agentes
	// abiertos a mano (nil: sin esas rutas ni la herramienta contexto_cambios).
	Canal  *canal.Canal
	Avisos *app.Avisos
	// Permisos responde los permisos de los agentes que decide la persona desde la
	// interfaz y el hook que los pide (nil: sin esas rutas).
	Permisos *app.Permisos
	// Limpieza responde las rutas de huérfanos y de barrido de los entornos (nil: sin esas rutas).
	Limpieza *app.Limpieza
	// Logs responde los logs unificados del entorno de una tarjeta (nil: sin esas rutas).
	Logs *app.LogsEntorno
	// Inspector responde el inspector de peticiones del entorno (nil: sin esas rutas).
	Inspector *app.InspectorEntorno
	// Datos responde el explorador de datos del entorno (nil: sin esas rutas).
	Datos *app.DatosEntorno
	// Snapshots responde las copias de datos del entorno (nil: sin esas rutas).
	Snapshots *app.SnapshotsEntorno
	// Errores responde la herramienta de errores del entorno (nil: sin esas rutas).
	Errores *app.ErroresEntorno
	// Secretos responde los secretos del entorno: variables por nombre, compartir
	// e importar enlaces (nil: sin esas rutas).
	Secretos *app.SecretosEntorno
	// Red expone la app del entorno en la red local (nil: sin esas rutas).
	Red *app.RedEntorno
	// Correo responde el atrapa-correos del entorno y su bandeja (nil: sin esas rutas).
	Correo *app.CorreoEntorno
	// Integraciones responde GET /api/integraciones (nil: sin esa ruta).
	Integraciones *integraciones.Servicio
	// Manifiestos responde GET y PUT /api/workspaces/{ws}/entornos/{repo}/manifiesto (nil: sin esas rutas).
	Manifiestos *manifiesto.Servicio
	// Workspaces crea workspaces desde la UI (nil: sin esas rutas).
	Workspaces *app.Workspaces
	Ajustes    *app.Ajustes
	Receptor   *agente.Receptor
	Orq        *orquestador.Orquestador // nil: este daemon no es el orquestador
	// Distros lista, despierta, instala, actualiza y reinicia las distros WSL (solo con
	// Orq). nil: el real, con wsl.exe, sin binario de Linux en carpetas extra.
	Distros  *distros.Servicio
	Sesiones *agente.Registro
	Dist     fs.FS
	// Ramas sugiere tipo y slug de rama (nil: sin esa ruta).
	Ramas trabajoapi.Sugeridor
	// Acceso responde el código del navegador, quién soy y los vínculos concedidos
	// (nil: sin esas rutas).
	Acceso *acceso.API
	// Token es el del propio daemon: lo usa el MCP del asistente para llamar a la API.
	Token string
	// Vinculos son los del orquestador (nil si este daemon no lo es).
	Vinculos *acceso.Vinculos
	// Aislamiento revisa lo que rompe la separación entre entornos en este sistema
	// (GET /api/aislamiento; nil = sin esa ruta).
	Aislamiento func() []aislamiento.Hallazgo
	// Actualizacion dice si hay una versión nueva (GET /api/actualizacion; nil = sin esa ruta).
	Actualizacion *actualizacion.Comprobador
}

// registrarRutas monta todas las rutas del daemon. Está aparte de servir para
// que un test construya el mux completo: ServeMux entra en pánico si dos
// patrones chocan, y ese pánico no debe aparecer recién al arrancar.
func registrarRutas(mux *http.ServeMux, d depsRutas) {
	depsAPI := httpapi.Dependencias{
		Servicio: d.Svc, Hub: d.Hub, Persona: d.Persona, PersonaPorDefecto: d.PersonaPorDefecto, Tableros: d.Tableros,
		Host: d.Host, Diff: d.Diff, Puertos: d.Puertos, Hijas: d.Trabajo.HijasDe,
	}
	if d.PRs != nil {
		depsAPI.PRs = d.PRs
	}
	if d.PRsGitHub != nil {
		prapi.Registrar(mux, d.PRsGitHub)
		depsAPI.CrearPR = prapi.CrearEnTarjeta(d.PRsGitHub)
		depsAPI.EstadoPR = d.PRsGitHub.EstadoTarjeta
		depsAPI.AvisosPR = d.PRsGitHub.Suscribir
	}
	httpapi.Registrar(mux, depsAPI)
	termws.Registrar(mux, d.Trabajo.Terminales)
	trabajoapi.Registrar(mux, d.Trabajo, d.Persona)
	memoriaapi.Registrar(mux, d.Trabajo, d.Persona)
	if d.Ramas != nil {
		trabajoapi.RegistrarSugerencias(mux, d.Ramas, d.Trabajo)
	}
	terminalesapi.Registrar(mux, d.Trabajo)
	adjuntosapi.Registrar(mux, d.Trabajo)
	canalapi.Registrar(mux, d.Canal, d.Avisos)
	permisosapi.Registrar(mux, d.Permisos)
	entornoapi.Registrar(mux, d.Trabajo)
	if d.Trabajo.Entornos != nil {
		entornoapi.RegistrarCiclo(mux, d.Trabajo.Entornos)
	}
	if d.Logs != nil {
		entornoapi.RegistrarLogs(mux, d.Logs)
	}
	if d.Inspector != nil {
		entornoapi.RegistrarInspector(mux, d.Inspector)
	}
	if d.Datos != nil {
		entornoapi.RegistrarDatos(mux, d.Datos)
	}
	if d.Snapshots != nil {
		entornoapi.RegistrarSnapshots(mux, d.Snapshots)
	}
	if d.Errores != nil {
		entornoapi.RegistrarErrores(mux, d.Errores)
	}
	if d.Secretos != nil {
		entornoapi.RegistrarSecretos(mux, d.Secretos)
	}
	if d.Red != nil {
		entornoapi.RegistrarRed(mux, d.Red)
	}
	if d.Correo != nil {
		entornoapi.RegistrarCorreo(mux, d.Correo)
	}
	if d.Limpieza != nil {
		entornoapi.RegistrarLimpieza(mux, d.Limpieza)
	}
	if d.Manifiestos != nil {
		entornoapi.RegistrarManifiesto(mux, d.Manifiestos)
	}
	if d.Integraciones != nil {
		integracionesapi.Registrar(mux, d.Integraciones)
	}
	arch := app.NuevoArchivos(d.Trabajo)
	archivosapi.Registrar(mux, arch)
	gitapi.Registrar(mux, arch, vistaGit())
	if d.Workspaces != nil {
		trabajoapi.RegistrarWorkspaces(mux, d.Workspaces)
	}
	if d.Ajustes != nil {
		configapi.Registrar(mux, d.Ajustes)
	}
	if d.Reiniciar != nil {
		// Aplica lo que config.yaml solo lee al arrancar (la persona del onboarding, el
		// puerto…). Responde antes de parar; la interfaz espera a /healthz y recarga.
		mux.HandleFunc("POST /api/daemon/reiniciar", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(`{"ok":true}`))
			go func() { time.Sleep(300 * time.Millisecond); d.Reiniciar() }()
		})
	}
	d.Receptor.Registrar(mux)
	if d.Trabajo != nil {
		codigoapi.Registrar(mux, d.Trabajo)
	}
	if d.Acceso != nil {
		d.Acceso.Registrar(mux)
	}
	if d.Actualizacion != nil {
		mux.Handle("GET /api/actualizacion", d.Actualizacion.Manejador())
	}
	// Lo que amnesia doctor solo puede saber desde el daemon: qué herramientas ve en su PATH.
	mux.HandleFunc("GET /api/diagnostico", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(diagnostico.Herramientas(r.Context(), diagnostico.HerramientasDeAmnesia))
	})
	if d.Aislamiento != nil {
		mux.HandleFunc("GET /api/aislamiento", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			hs := d.Aislamiento()
			if hs == nil {
				hs = []aislamiento.Hallazgo{}
			}
			_ = json.NewEncoder(w).Encode(hs)
		})
	}
	if d.Orq != nil {
		dist := d.Distros
		if dist == nil {
			dist = &distros.Servicio{Runner: distros.WSL{}, Persona: d.Persona, Conocidos: conocidosDe(d.Orq), Dialogo: &dialogo.Servicio{Ejecutor: dialogo.Powershell{}}}
		}
		distrosapi.Registrar(mux, dist)
		if d.Vinculos != nil {
			(&orqapi.Vinculos{Registro: d.Vinculos, HostPropio: d.Host, URLPropia: d.Trabajo.URLDaemon, Revisar: d.Orq.Descubrir}).Registrar(mux)
		}
		orqapi.Registrar(mux, d.Orq, dist.Despertar, nil)
		orqapi.RegistrarFoto(mux, d.Orq, nil)
		ui := mcpadmin.NuevoEstadoUI()
		mcpadmin.RegistrarUI(mux, ui)
		mux.Handle(mcpadmin.Ruta, mcpadmin.Nuevo(mcpadmin.Deps{
			URL: d.Trabajo.URLDaemon, HostPropio: d.Host, Persona: d.Persona, UI: ui, Version: version.Version, Token: d.Token,
		}))
		d.Trabajo.ConfigMCPAdmin = mcpadmin.ConfigSesion
		d.Trabajo.PermitidasAsistente = mcpadmin.PermitidasClaude()
	} else {
		// Un daemon que no es el orquestador sirve el MCP de la interfaz para sus
		// propios workspaces: un agente abierto a mano en una de sus terminales lo
		// pide aquí (AMNESIA_URL). Antes se reenviaba al orquestador, pero eso
		// mandaría el token de este daemon a otro.
		mux.Handle(mcpadmin.Ruta, mcpadmin.Nuevo(mcpadmin.Deps{
			URL: d.Trabajo.URLDaemon, HostPropio: d.Host, Persona: d.Persona, UI: mcpadmin.NuevoEstadoUI(), Version: version.Version, Token: d.Token,
		}))
	}
	if err := ui.Registrar(mux, d.Dist); err != nil {
		slog.Default().Error("interfaz embebida", "err", err)
	}
	// MCP del entorno de la tarjeta (env_*): detrás de proteger como toda ruta; la
	// sesión sale de la cabecera, no de un parámetro.
	mux.Handle(mcpenv.Ruta, mcpenv.Nuevo(mcpenv.Deps{
		Trabajo: d.Trabajo, Logs: d.Logs, Datos: d.Datos, Snapshots: d.Snapshots, Errores: d.Errores,
		Sesiones: d.Sesiones, Version: version.Version, Log: slog.Default(),
	}))
	deps := mcpcard.Deps{
		Svc: d.Svc, Contextos: app.Contextos{Svc: d.Svc, Trabajo: d.Trabajo}, Sesiones: d.Sesiones, Persona: d.Persona, Version: version.Version,
		Memoria: d.Trabajo.ServicioMemoria(), Log: slog.Default(),
	}
	if d.Avisos != nil { // un *app.Avisos nil dentro de la interfaz no es «sin canal»
		deps.Avisos = d.Avisos
	}
	if d.Trabajo != nil {
		deps.Terminales = d.Trabajo
		deps.Mover = d.Trabajo
	}
	mux.Handle("/mcp", mcpcard.Nuevo(deps))
}

func homeUsuario() string {
	h, _ := os.UserHomeDir()
	return h
}

// servicioDistros arma lo que lista e instala distros WSL desde el orquestador.
// Un daemon de Windows no tiene un binario de Linux que copiar: lo busca junto a
// amnesia.exe y en el home de amnesia (amnesia-linux-<arch>, ver distros.BuscarBinarioLinux).
// nil si este daemon no es el orquestador.
func servicioDistros(persona string, rutas config.RutasAmnesia, orq *orquestador.Orquestador, vinculos *acceso.Vinculos, host string) *distros.Servicio {
	if orq == nil {
		return nil
	}
	var dirs []string
	if exe, err := os.Executable(); err == nil {
		if r, err := filepath.EvalSymlinks(exe); err == nil {
			exe = r
		}
		dirs = append(dirs, filepath.Dir(exe))
	}
	dirs = append(dirs, rutas.Home)
	return &distros.Servicio{
		Runner: distros.WSL{}, Persona: persona, Conocidos: conocidosDe(orq),
		Propia: os.Getenv("WSL_DISTRO_NAME"), DirsBinario: dirs,
		Dialogo:  &dialogo.Servicio{Ejecutor: dialogo.Powershell{}},
		Vincular: vincularDistro(vinculos, host, orq), NombreOrq: host,
	}
}

// vincularDistro guarda el código de vínculo que da el daemon de una distro recién
// instalada (la misma comprobación que «amnesia link add»).
func vincularDistro(vinculos *acceso.Vinculos, host string, orq *orquestador.Orquestador) func(context.Context, string) error {
	if vinculos == nil || orq == nil {
		return nil
	}
	v := &orqapi.Vinculos{Registro: vinculos, HostPropio: host, URLPropia: orq.Propio.URL, Revisar: orq.Descubrir}
	return func(ctx context.Context, codigo string) error {
		_, _, _, err := v.Agregar(ctx, codigo, "")
		return err
	}
}

// conocidosDe da los peers que el orquestador ve, con su puerto de loopback. El
// propio daemon va el primero aunque aún no esté en la foto: su puerto no puede
// repetirlo ninguna distro.
func conocidosDe(o *orquestador.Orquestador) func() []distros.Conocido {
	puerto := func(u string) int {
		p, _ := url.Parse(u)
		if p == nil {
			return 0
		}
		n, _ := strconv.Atoi(p.Port())
		return n
	}
	return func() []distros.Conocido {
		out := []distros.Conocido{{Host: o.Propio.Host, Distro: o.Propio.Distro, Puerto: puerto(o.Propio.URL)}}
		for _, h := range o.Hosts() {
			if h.Host == o.Propio.Host {
				continue
			}
			out = append(out, distros.Conocido{Host: h.Host, Distro: h.Distro, Puerto: puerto(h.URL)})
		}
		return out
	}
}

// vistaGit: con el propio binario como askpass, push/pull/fetch pueden pedir
// contraseña o passphrase a la interfaz.
func vistaGit() gitvista.Vista {
	v := gitvista.Vista{Preguntas: gitvista.NuevasPreguntas()}
	if bin, err := os.Executable(); err == nil {
		if bin, err = filepath.EvalSymlinks(bin); err == nil {
			v.Ayudante = bin
		}
	}
	return v
}

// tipoEntorno es el tipo de entorno de este daemon, tal como lo anuncia en los
// vínculos: wsl dentro de una distro WSL; si no, el sistema operativo.
func tipoEntorno() string {
	if os.Getenv("WSL_DISTRO_NAME") != "" {
		return "wsl"
	}
	return runtime.GOOS
}

// accesoGeneralHost lee general_access de config.yaml al momento (relee el
// archivo solo si cambió): cambiarlo no espera a reiniciar el daemon.
func accesoGeneralHost(home, inicial string) func() string {
	var (
		mu     sync.Mutex
		visto  time.Time
		actual = inicial
	)
	return func() string {
		mu.Lock()
		defer mu.Unlock()
		st, err := os.Stat(filepath.Join(home, "config.yaml"))
		if err != nil {
			return actual
		}
		if !st.ModTime().Equal(visto) {
			visto = st.ModTime()
			if c, err := config.Cargar(home); err == nil {
				actual = c.AccesoGeneral
			}
		}
		return actual
	}
}
