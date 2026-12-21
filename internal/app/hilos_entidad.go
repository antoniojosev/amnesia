package app

import (
	"context"
	"errors"
	"fmt"
	"github.com/antoniojosev/amnesia/internal/acceso"
	"log/slog"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/antoniojosev/amnesia/internal/adapters/memstore"
	"github.com/antoniojosev/amnesia/internal/agente"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/hub"
	"github.com/antoniojosev/amnesia/internal/memoria"
	"github.com/antoniojosev/amnesia/internal/pty"
	"github.com/antoniojosev/amnesia/internal/workspace"
)

// El hilo como entidad de la interfaz: lo mismo que una tarjeta pero sin spec ni
// columna. Tiene clave legible (NUB-H12), repo y rama de su carpeta, diff, lo
// último que pasó y la terminal viva; se abre con un agente (o una shell) en la
// rama actual del repo o en una propia, el agente lo marca terminado y la
// persona lo confirma o lo reabre.

// Agentes con los que se abre un hilo.
const (
	AgenteShell = "shell"
)

// Topes de abrir un hilo.
const (
	// MaxMensajeHilo es lo más largo que puede ser el primer mensaje (en bytes).
	MaxMensajeHilo = 16 << 10
	// gitHiloTTL es cuánto vale lo que se leyó con git de la carpeta de un hilo.
	gitHiloTTL = 10 * time.Second
	// semanaHilos es la ventana de ?semana=1.
	semanaHilos = 7 * 24 * time.Hour
	// TextoTrabajando es lo que dice «ultima» mientras una sesión del hilo sigue viva.
	TextoTrabajando = "trabajando"
)

// RamaPropia es el valor de «rama» que pide una rama y un worktree propios.
const RamaPropia = "propia"

// ClaveHiloTerminal guarda (en meta) la terminal de la shell con la que se abrió
// un hilo: una shell no es una sesión de agente, y sin esto el hilo no sabría
// cuál es la suya.
func ClaveHiloTerminal(hilo string) string { return "hilo_terminal:" + hilo }

// UltimaHilo es lo último que pasó en un hilo.
type UltimaHilo struct {
	// Texto es el resumen de la última sesión cerrada, o «trabajando» si hay una viva.
	Texto  string    `json:"texto"`
	Agente string    `json:"agente,omitempty"`
	Cuando time.Time `json:"cuando,omitzero"`
}

// SesionHilo es una sesión en el detalle de un hilo.
type SesionHilo struct {
	ID      string    `json:"id"`
	Agente  string    `json:"agente"`
	Inicio  time.Time `json:"inicio"`
	Fin     time.Time `json:"fin,omitzero"`
	Resumen string    `json:"resumen,omitempty"`
	Viva    bool      `json:"viva"`
	// Terminal es la de la sesión si sigue abierta en este host (vacía si no).
	Terminal string `json:"terminal"`
}

// HiloDetalle es GET …/hilos/{id}: el hilo de la lista más sus sesiones.
type HiloDetalle struct {
	HiloVista
	SesionesLista []SesionHilo `json:"sesiones_lista"`
}

// FiltroHilos acota ListarHilosCon.
type FiltroHilos struct {
	Workspace string
	// Estado: vacío (todos), abierto, archivado, terminado o confirmado («cerrado» también).
	Estado string
	Repo   string
	// Semana: los abiertos y terminados, más los confirmados o archivados con
	// actividad en los últimos 7 días. No se combina con Estado.
	Semana bool
}

// ListarHilosCon es ListarHilos con el filtro de la semana.
func (t *Trabajo) ListarHilosCon(ctx context.Context, f FiltroHilos) ([]HiloVista, error) {
	if f.Semana && f.Estado != "" {
		return nil, peticionMemoria("semana=1 no se combina con estado=%s", f.Estado)
	}
	if !f.Semana {
		return t.ListarHilos(ctx, f.Workspace, f.Estado, f.Repo)
	}
	corte := t.ahora().Add(-semanaHilos)
	return t.listarHilos(ctx, f.Workspace, "", f.Repo, func(h domain.Hilo) bool {
		switch h.EstadoVisible() {
		case domain.HiloAbierto, domain.HiloTerminado:
			return true
		}
		return !h.Actualizado.Before(corte)
	})
}

// DetalleHilo devuelve el hilo (id, clave o nombre) con sus sesiones, la más
// reciente primero.
func (t *Trabajo) DetalleHilo(ctx context.Context, workspaceNombre, ref string) (HiloDetalle, error) {
	m, ws, err := t.memoriaDe(workspaceNombre)
	if err != nil {
		return HiloDetalle{}, err
	}
	h, err := m.Hilo(ctx, ws.Nombre, ref)
	if err != nil {
		return HiloDetalle{}, err
	}
	v, ses, err := t.vistaDeHilo(ctx, ws, h)
	if err != nil {
		return HiloDetalle{}, err
	}
	d := HiloDetalle{HiloVista: v, SesionesLista: make([]SesionHilo, 0, len(ses))}
	for _, se := range ses {
		viva := t.sesionViva(se)
		sh := SesionHilo{ID: se.ID, Agente: se.Herramienta, Inicio: se.Inicio, Fin: se.Fin, Resumen: se.Resumen, Viva: viva}
		if t.terminalViva(se.Terminal) {
			sh.Terminal = se.Terminal
		}
		d.SesionesLista = append(d.SesionesLista, sh)
	}
	return d, nil
}

// vistaDeHilo arma la vista de un hilo con todo lo calculado. Devuelve también
// sus sesiones (la más reciente primero).
func (t *Trabajo) vistaDeHilo(ctx context.Context, ws workspace.Workspace, h domain.Hilo) (HiloVista, []domain.Sesion, error) {
	m, _, err := t.memoriaDe(ws.Nombre)
	if err != nil {
		return HiloVista{}, nil, err
	}
	mem, err := t.Memoria.De(ws.Nombre)
	if err != nil {
		return HiloVista{}, nil, err
	}
	ses, err := mem.ListarSesiones(ctx, memstore.FiltroSesiones{Workspace: ws.Nombre, Hilo: h.ID, Limite: 1000})
	if err != nil {
		return HiloVista{}, nil, err
	}
	v := HiloVista{Hilo: h, Sesiones: len(ses)}
	for _, se := range ses {
		if se.Viva() {
			v.Vivas++
		}
	}
	if h.Activo() {
		if v.Auto, err = m.HiloEsAuto(ctx, ws.Nombre, h.ID); err != nil {
			return HiloVista{}, nil, err
		}
		if v.Auto && len(ses) == 1 {
			v.Sesion = ses[0].ID
			v.Propuesta = t.propuestaDeUnion(ctx, ws.Nombre, ses[0])
		}
	}
	if _, tj, ok, err := m.TarjetaDeHilo(ctx, ws.Nombre, h.ID); err != nil {
		return HiloVista{}, nil, err
	} else if ok {
		v.Tarjeta = tj
	}
	t.completarVista(ctx, ws, mem, &v, ses)
	return v, ses, nil
}

// completarVista llena lo que la interfaz v2 necesita del hilo: estado visible,
// clave, repo, rama, diff, lo último que pasó y la terminal viva.
func (t *Trabajo) completarVista(ctx context.Context, ws workspace.Workspace, mem *memstore.Store, v *HiloVista, ses []domain.Sesion) {
	h := v.Hilo
	defer func() { v.Hilo.Estado = h.EstadoVisible() }()
	v.Clave = domain.ClaveHilo(domain.PrefijoHilos(ws.Tablero.Prefijo, ws.Nombre), h.Numero)

	g := t.gitDeCarpeta(ctx, ws, carpetaDeHilo(h, ses))
	v.Repo, v.Rama = g.repo, g.rama
	if g.rama != "" && t.DiffDe != nil {
		if st, ok := t.DiffDe(g.carpeta, g.base); ok {
			v.Diff = &st
		}
	}
	// El PR de su rama: lo último que se sabe (sin esperar a GitHub).
	if t.PRDeHilo != nil && g.repo != "" && g.rama != "" && g.rama != g.base {
		v.PR, v.PREstado = t.PRDeHilo(ws, h.ID, h.Activo(), PRHiloGit{Carpeta: g.carpeta, Repo: g.repo, Rama: g.rama, Base: g.base})
	}

	// Lo último que pasó y la terminal viva.
	for _, se := range ses {
		if v.Terminal == "" && t.terminalViva(se.Terminal) {
			v.Terminal = se.Terminal
		}
		if v.Ultima != nil {
			continue
		}
		if t.sesionViva(se) {
			cuando := se.Inicio
			if s, ok := t.Sesiones.Obtener(se.ID); ok && !s.Desde.IsZero() {
				cuando = s.Desde
			}
			v.Ultima = &UltimaHilo{Texto: TextoTrabajando, Agente: se.Herramienta, Cuando: cuando}
			continue
		}
		if !se.Fin.IsZero() {
			texto := strings.TrimSpace(se.Resumen)
			if texto == "" {
				texto = strings.TrimSpace(h.Resumen)
			}
			v.Ultima = &UltimaHilo{Texto: texto, Agente: se.Herramienta, Cuando: se.Fin}
		}
	}
	if v.Terminal == "" && mem != nil {
		if id, ok, err := mem.Meta(ctx, ClaveHiloTerminal(h.ID)); err == nil && ok && t.terminalViva(id) {
			v.Terminal = id
		}
	}
}

// carpetaDeHilo es la carpeta propia del hilo o, sin ella, la de la sesión más
// reciente que la tenga (ses va de la más reciente a la más antigua).
func carpetaDeHilo(h domain.Hilo, ses []domain.Sesion) string {
	carpeta := h.Carpeta
	for _, se := range ses {
		if carpeta != "" {
			break
		}
		carpeta = domain.CarpetaDeSesion(se)
	}
	return carpeta
}

// PRHiloGit es la carpeta, el repo y las ramas de un hilo, para buscar su PR.
type PRHiloGit struct {
	Carpeta, Repo, Rama, Base string
}

// gitDeHilo resuelve el hilo (id, clave o nombre) y lo que se sabe con git de
// su carpeta.
func (t *Trabajo) gitDeHilo(ctx context.Context, workspaceNombre, ref string) (workspace.Workspace, domain.Hilo, PRHiloGit, error) {
	m, ws, err := t.memoriaDe(workspaceNombre)
	if err != nil {
		return ws, domain.Hilo{}, PRHiloGit{}, err
	}
	h, err := m.Hilo(ctx, ws.Nombre, ref)
	if err != nil {
		return ws, domain.Hilo{}, PRHiloGit{}, err
	}
	var ses []domain.Sesion
	if t.Memoria != nil {
		if mem, err := t.Memoria.De(ws.Nombre); err == nil {
			ses, _ = mem.ListarSesiones(ctx, memstore.FiltroSesiones{Workspace: ws.Nombre, Hilo: h.ID, Limite: 1000})
		}
	}
	g := t.gitDeCarpeta(ctx, ws, carpetaDeHilo(h, ses))
	return ws, h, PRHiloGit{Carpeta: g.carpeta, Repo: g.repo, Rama: g.rama, Base: g.base}, nil
}

// sesionViva dice si la sesión sigue en curso en este daemon: está en el registro
// vivo y no terminó ni falló. Una sesión que la memoria da por viva pero que este
// daemon no conoce (otro host, un daemon que se cayó) no cuenta.
func (t *Trabajo) sesionViva(se domain.Sesion) bool {
	if !se.Viva() || t.Sesiones == nil {
		return false
	}
	s, ok := t.Sesiones.Obtener(se.ID)
	return ok && s.Estado != agente.Terminada && s.Estado != agente.Fallo
}

// terminalViva dice si la terminal existe en este daemon y sigue abierta.
func (t *Trabajo) terminalViva(id string) bool {
	if id == "" || t.Terminales == nil {
		return false
	}
	term, err := t.Terminales.Obtener(id)
	return err == nil && term.Info().Viva
}

// gitCarpeta es lo que se sabe con git de la carpeta de un hilo.
type gitCarpeta struct {
	carpeta string // la carpeta, limpia
	repo    string // el repo del workspace al que pertenece ("" si ninguno)
	rama    string // la rama con checkout ("" si no es repo o HEAD está suelto)
	base    string // la rama base del repo (para el diff)
	leido   time.Time
}

// gitDeCarpeta lee (o toma de la caché, ver gitHiloTTL) el repo, la rama y la base
// de una carpeta. El repo solo se da si es uno de los que declara el workspace:
// la carpeta es su checkout o uno de sus worktrees (comparten el directorio git).
func (t *Trabajo) gitDeCarpeta(ctx context.Context, ws workspace.Workspace, carpeta string) gitCarpeta {
	carpeta = strings.TrimSpace(carpeta)
	if carpeta == "" {
		return gitCarpeta{}
	}
	carpeta = filepath.Clean(carpeta)
	clave := ws.Nombre + "\x00" + carpeta
	if x, ok := t.gitHilos.Load(clave); ok {
		if g := x.(gitCarpeta); t.ahora().Sub(g.leido) < gitHiloTTL {
			return g
		}
	}
	g := gitCarpeta{carpeta: carpeta, leido: t.ahora()}
	if dirExiste(carpeta) {
		g.rama = ramaDe(ctx, carpeta)
		if raiz := raizRepoDe(ctx, carpeta); raiz != "" {
			for _, l := range [][]string{ws.Repos.Gestionados, ws.Repos.Contexto} {
				for _, r := range l {
					if g.repo == "" && workspace.NombreRepoValido(r) && mismaRuta(filepath.Join(ws.Raiz, r), raiz) {
						g.repo = r
					}
				}
			}
			if g.rama != "" {
				g.base = strings.TrimSpace(ws.Worktrees.BasePorDefecto)
				if g.base == "" {
					g.base = ramaBaseDe(ctx, raiz)
				}
			}
		}
	}
	t.gitHilos.Store(clave, g)
	return g
}

// olvidarGitDe quita de la caché lo leído de una carpeta (cambió de rama o de carpeta).
func (t *Trabajo) olvidarGitDe(ws workspace.Workspace, carpeta string) {
	if carpeta != "" {
		t.gitHilos.Delete(ws.Nombre + "\x00" + filepath.Clean(carpeta))
	}
}

// raizRepoDe es la carpeta del checkout principal del repo de dir (la que
// contiene el directorio git común a todos sus worktrees), o "" si dir no es un repo.
func raizRepoDe(ctx context.Context, dir string) string {
	cx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	out, err := git(cx, dir, "rev-parse", "--git-common-dir")
	if err != nil {
		return ""
	}
	comun := strings.TrimSpace(out)
	if comun == "" {
		return ""
	}
	if !filepath.IsAbs(comun) {
		comun = filepath.Join(dir, comun)
	}
	comun = filepath.Clean(comun)
	if filepath.Base(comun) != ".git" { // repo bare o directorio git separado: no es un checkout del workspace
		return ""
	}
	return filepath.Dir(comun)
}

// ramaBaseDe adivina la rama principal del repo: la de origin/HEAD, o main, o master.
func ramaBaseDe(ctx context.Context, repo string) string {
	cx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if out, err := git(cx, repo, "symbolic-ref", "-q", "--short", "refs/remotes/origin/HEAD"); err == nil {
		if r := strings.TrimPrefix(strings.TrimSpace(out), "origin/"); r != "" {
			return r
		}
	}
	for _, r := range []string{"main", "master"} {
		if _, err := git(cx, repo, "rev-parse", "--verify", "-q", "refs/heads/"+r); err == nil {
			return r
		}
	}
	return ""
}

// mismaRuta compara dos rutas ya resueltas sus enlaces simbólicos.
func mismaRuta(a, b string) bool {
	ra, err1 := filepath.EvalSymlinks(a)
	rb, err2 := filepath.EvalSymlinks(b)
	if err1 != nil || err2 != nil {
		return filepath.Clean(a) == filepath.Clean(b)
	}
	return ra == rb
}

// carpetaDeHilo valida la carpeta guardada en un hilo antes de lanzar algo ahí:
// debe ser un repo del workspace (su checkout o un worktree suyo), la raíz del
// workspace o su carpeta de contexto. Devuelve el repo y la carpeta.
func (t *Trabajo) carpetaDeHilo(ctx context.Context, ws workspace.Workspace, carpeta string) (string, string, error) {
	if !dirExiste(carpeta) {
		return "", "", fmt.Errorf("%w: la carpeta del hilo ya no existe", ErrDirInvalido)
	}
	if g := t.gitDeCarpeta(ctx, ws, carpeta); g.repo != "" {
		return g.repo, g.carpeta, nil
	}
	for _, c := range []string{ws.Raiz, ws.CarpetaContexto()} {
		if c != "" && mismaRuta(c, carpeta) {
			return "", filepath.Clean(carpeta), nil
		}
	}
	return "", "", fmt.Errorf("%w: la carpeta del hilo no es de ningún repo del workspace", ErrDirInvalido)
}

// ---- Abrir un hilo ----

// PeticionAbrirHilo es «Nuevo · Hilo»: un hilo con su primera terminal.
type PeticionAbrirHilo struct {
	Workspace string
	// Repo es uno de los del workspace; vacío = la raíz del workspace (o su
	// carpeta de contexto), como la sesión del workspace.
	Repo string
	// Agente: claude (por defecto), opencode o shell.
	Agente string
	// Rama: vacía = la actual del repo; RamaPropia = rama y worktree nuevos con la
	// plantilla de ramas del workspace (solo en un repo gestionado).
	Rama string
	// Nombre del hilo; vacío = lo pone el primer mensaje.
	Nombre string
	// Mensaje es el primer mensaje al agente (no con shell).
	Mensaje string
	Modelo  string
	Autor   domain.Autor
}

// ResultadoAbrirHilo es lo que devuelve AbrirHilo.
type ResultadoAbrirHilo struct {
	Hilo     HiloVista `json:"hilo"`
	Terminal string    `json:"terminal"`
	// Sesion es la sesión de agente que se abrió (vacía con shell).
	Sesion string `json:"sesion,omitempty"`
	// Avisos son lo que conviene saber (el bootstrap del worktree falló…).
	Avisos []string `json:"avisos,omitempty"`
}

// AbrirHilo crea un hilo con número y abre su primera terminal: un agente (o una
// shell) en la carpeta del repo, en su rama actual, o en una rama y un worktree
// propios. No bloquea por otras sesiones vivas en esa carpeta: el aviso lo da la
// interfaz con la lista de hilos.
func (t *Trabajo) AbrirHilo(ctx context.Context, p PeticionAbrirHilo) (ResultadoAbrirHilo, error) {
	m, ws, err := t.memoriaDe(p.Workspace)
	if err != nil {
		return ResultadoAbrirHilo{}, err
	}
	mem, err := t.Memoria.De(ws.Nombre)
	if err != nil {
		return ResultadoAbrirHilo{}, err
	}
	agent := strings.TrimSpace(p.Agente)
	if agent == "" {
		agent = AgenteClaude
	}
	switch agent {
	case AgenteClaude, AgenteShell:
	case AgenteOpenCode:
		if _, err := exec.LookPath("opencode"); err != nil {
			return ResultadoAbrirHilo{}, fmt.Errorf("%w: opencode no está en el PATH de este host", ErrAgenteNoDisponible)
		}
		if t.DirRelevos == "" {
			return ResultadoAbrirHilo{}, ErrRelevoSinCarpeta
		}
	default:
		return ResultadoAbrirHilo{}, peticion("el agente %q no es válido (claude, opencode o shell)", p.Agente)
	}
	rama := strings.TrimSpace(p.Rama)
	if rama != "" && rama != RamaPropia {
		return ResultadoAbrirHilo{}, peticion("rama %q no válida: vacía (la actual) o «propia»", p.Rama)
	}
	if p.Modelo != "" && !workspace.ModeloValido(p.Modelo) {
		return ResultadoAbrirHilo{}, peticion("el modelo %q no es válido", p.Modelo)
	}
	mensaje := strings.TrimSpace(p.Mensaje)
	if agent == AgenteShell {
		mensaje = "" // una shell no recibe mensajes
	}
	if len(mensaje) > MaxMensajeHilo || !utf8.ValidString(mensaje) || strings.ContainsRune(mensaje, 0) {
		return ResultadoAbrirHilo{}, peticion("el mensaje no es válido (texto UTF-8 de hasta %d KB)", MaxMensajeHilo>>10)
	}
	repo := strings.TrimSpace(p.Repo)
	if repo != "" && (!workspace.NombreRepoValido(repo) || !repoDeclarado(ws, repo)) {
		return ResultadoAbrirHilo{}, peticion("el repo %q no está en el workspace %s", repo, ws.Nombre)
	}
	if rama == RamaPropia && (repo == "" || !contieneRepo(ws.Repos.Gestionados, repo)) {
		return ResultadoAbrirHilo{}, peticion("una rama propia necesita un repo gestionado del workspace")
	}
	repo, dir, err := ResolverDirSesion(ws, repo, "")
	if err != nil {
		return ResultadoAbrirHilo{}, err
	}
	if t.Terminales == nil {
		return ResultadoAbrirHilo{}, fmt.Errorf("%w: este daemon no abre terminales", ErrNoImplementado)
	}

	var repos []string
	if repo != "" {
		repos = []string{repo}
	}
	h, err := m.AbrirHilo(ctx, ws.Nombre, memoria.HiloNuevo{Nombre: p.Nombre, Repos: repos, Carpeta: dir, Repo: repo, Mensaje: mensaje})
	if err != nil {
		return ResultadoAbrirHilo{}, err
	}
	res := ResultadoAbrirHilo{}
	deshacer := func() { t.deshacerHilo(ctx, mem, h.ID) }

	if rama == RamaPropia {
		wt, aviso, err := t.ramaPropiaDeHilo(ctx, ws, h, repo)
		if err != nil {
			deshacer()
			return ResultadoAbrirHilo{}, err
		}
		if aviso != "" {
			res.Avisos = append(res.Avisos, aviso)
		}
		dir = wt
		if err := mem.FijarCarpetaHilo(ctx, h.ID, dir, t.ahora()); err != nil {
			deshacer()
			return ResultadoAbrirHilo{}, err
		}
		h.Carpeta = dir
	}

	switch agent {
	case AgenteShell:
		info, err := t.abrirShellDeHilo(ws, h, repo, dir)
		if err != nil {
			deshacer()
			return ResultadoAbrirHilo{}, err
		}
		res.Terminal = info.ID
		if err := mem.PonerMeta(ctx, ClaveHiloTerminal(h.ID), info.ID); err != nil {
			slog.Default().Warn("anotar la terminal del hilo", "hilo", h.ID, "err", err)
		}
	case AgenteClaude:
		se := t.sesionNuevaDeHilo(ctx, ws, h, repo, dir, domain.HerramientaClaude)
		if err := mem.GuardarSesion(ctx, se); err != nil {
			deshacer()
			return ResultadoAbrirHilo{}, err
		}
		t.anotarInicio(ctx, ws, se)
		r, err := t.lanzarSesion(ctx, ws, se, ws.ModeloSesion(p.Modelo, ""), false, p.Autor, mensaje)
		if err != nil {
			t.marcarFallo(ctx, mem, se)
			return ResultadoAbrirHilo{}, err
		}
		res.Terminal, res.Sesion = r.Terminal, se.ID
	case AgenteOpenCode:
		se := t.sesionNuevaDeHilo(ctx, ws, h, repo, dir, domain.HerramientaOpenCode)
		if err := t.abrirOpenCodeDeHilo(ctx, ws, mem, h, se, mensaje, p.Autor); err != nil {
			deshacer()
			return ResultadoAbrirHilo{}, err
		}
		res.Terminal, res.Sesion = se.Terminal, se.ID
	}

	if x, err := m.Hilo(ctx, ws.Nombre, h.ID); err == nil {
		h = x
	}
	v, _, err := t.vistaDeHilo(ctx, ws, h)
	if err != nil {
		return res, err
	}
	res.Hilo = v
	return res, nil
}

func contieneRepo(l []string, r string) bool {
	for _, x := range l {
		if x == r {
			return true
		}
	}
	return false
}

// deshacerHilo borra el hilo recién abierto si nada cuelga de él (lo que se lanzó
// falló) y sus marcas. Es de mejor esfuerzo.
func (t *Trabajo) deshacerHilo(ctx context.Context, mem *memstore.Store, hilo string) {
	borrado, err := mem.BorrarHiloVacio(ctx, hilo)
	if err != nil || !borrado {
		return
	}
	for _, k := range []string{memoria.ClaveHiloNombreProvisional(hilo), ClaveHiloTerminal(hilo)} {
		_ = mem.BorrarMeta(ctx, k)
	}
}

// sesionNuevaDeHilo arma la sesión que se abre en el hilo.
func (t *Trabajo) sesionNuevaDeHilo(ctx context.Context, ws workspace.Workspace, h domain.Hilo, repo, dir, herramienta string) domain.Sesion {
	id := agente.NuevoID()
	return domain.Sesion{
		ID: id, Workspace: ws.Nombre, Host: ws.Host, Repo: repo, Dir: dir, Rama: ramaDe(ctx, dir),
		Herramienta: herramienta, Origen: domain.OrigenAmnesia, Hilo: h.ID, Terminal: IDTerminalSesion(id),
		ConfigDir: ws.Identidad.ClaudeConfigDir, Inicio: t.ahora(),
	}
}

// anotarInicio deja el HEAD con que empieza la sesión: al cerrarla se registra lo
// que se commiteó desde ahí.
func (t *Trabajo) anotarInicio(ctx context.Context, ws workspace.Workspace, se domain.Sesion) {
	if err := (memoria.Commits{Memoria: t.memoriaConversacion()}).AnotarInicio(ctx, ws.Nombre, se.ID, se.Dir); err != nil {
		slog.Default().Warn("anotar el HEAD de inicio de la sesión", "sesion", se.ID, "err", err)
	}
}

// abrirOpenCodeDeHilo lanza OpenCode en el hilo. OpenCode no recibe un primer
// mensaje por la línea de órdenes: el mensaje (si lo hay) le llega como
// instrucciones de la sesión, desde un archivo en <home>/relevos.
func (t *Trabajo) abrirOpenCodeDeHilo(ctx context.Context, ws workspace.Workspace, mem *memstore.Store, h domain.Hilo, se domain.Sesion, mensaje string, autor domain.Autor) error {
	s := &sujetoRelevo{tipo: "hilo", ws: ws, hilo: h, archivo: h.ID, repo: se.Repo, dir: se.Dir, titulo: "hilo «" + h.Nombre + "»"}
	if _, err := t.rutaAnexoSegura(ctx, s); err != nil {
		return err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# Hilo «%s»\n\nTrabajas en un hilo de amnesia (un tema de trabajo sin tarjeta).", h.Nombre)
	if mensaje != "" {
		b.WriteString(" Esto es lo primero que te pide la persona:\n\n" + mensaje + "\n")
	}
	ruta := filepath.Join(t.DirRelevos, carpetaSegura(se.ID)+".hoja.md")
	if err := escribirTextoPrivado(ruta, []byte(b.String())); err != nil {
		return err
	}
	if err := mem.GuardarSesion(ctx, se); err != nil {
		t.borrarHojaDeOpenCode(se.ID)
		return err
	}
	t.anotarInicio(ctx, ws, se)
	if err := t.lanzarOpenCode(ctx, s, se, ruta, b.String(), autor); err != nil {
		t.borrarHojaDeOpenCode(se.ID)
		t.marcarFallo(ctx, mem, se)
		return err
	}
	return nil
}

// abrirShellDeHilo abre una shell en la carpeta del hilo con el entorno del workspace.
func (t *Trabajo) abrirShellDeHilo(ws workspace.Workspace, h domain.Hilo, repo, dir string) (pty.Info, error) {
	if !dirExiste(dir) {
		return pty.Info{}, fmt.Errorf("%w: %s", ErrDirInvalido, dir)
	}
	t.muShell.Lock()
	defer t.muShell.Unlock()
	prefijo := "hilo"
	if h.Numero > 0 {
		prefijo = fmt.Sprintf("hilo%d", h.Numero)
	}
	id := t.idLibre(prefijo + "-sh")
	extra := map[string]string{
		"AMNESIA_URL": t.URLDaemon, acceso.EnvToken: t.TokenDaemon,
		"AMNESIA_WORKTREE": dir,
		"AMNESIA_TERMINAL": id,
		"AMNESIA_THREAD":   h.ID,
	}
	if repo != "" {
		extra["AMNESIA_REPO"] = filepath.Join(ws.Raiz, repo)
	}
	carpeta, _ := contextoDe(ws, false)
	term, err := t.Terminales.Crear(pty.Opciones{
		ID: id, Workspace: ws.Nombre, Persona: t.Persona, Dir: dir, Cmd: t.shell(),
		Env: workspace.EntornoProceso(ws, conContexto(t.conPuente(extra), carpeta)),
	})
	if err != nil {
		return pty.Info{}, err
	}
	return term.Info(), nil
}

// ramaPropiaDeHilo crea la rama y el worktree del hilo con la plantilla de ramas
// del workspace (como Trabajar con una tarjeta: la clave del hilo hace de id).
// Devuelve el worktree y, si el bootstrap falló, un aviso (el worktree queda).
func (t *Trabajo) ramaPropiaDeHilo(ctx context.Context, ws workspace.Workspace, h domain.Hilo, repo string) (string, string, error) {
	if t.Preparador == nil {
		return "", "", fmt.Errorf("%w: este daemon no prepara worktrees", ErrNoImplementado)
	}
	clave := domain.ClaveHilo(domain.PrefijoHilos(ws.Tablero.Prefijo, ws.Nombre), h.Numero)
	if clave == "" {
		clave = h.ID
	}
	prep, err := t.Preparador.Preparar(ctx, ws, clave, h.Nombre, repo, "", "", "", "")
	aviso := ""
	switch {
	case err != nil && errors.Is(err, workspace.ErrBootstrap):
		aviso = "el bootstrap del worktree falló: " + err.Error()
	case err != nil:
		return "", "", err
	}
	if prep.Aviso != "" {
		aviso = strings.TrimSpace(aviso + " " + prep.Aviso)
	}
	if prep.Worktree == "" || !dirExiste(prep.Worktree) {
		return "", "", fmt.Errorf("%w: no quedó el worktree del hilo", ErrDirInvalido)
	}
	return prep.Worktree, aviso, nil
}

// ErrNoImplementado: lo pedido no está disponible en este daemon.
var ErrNoImplementado = errors.New("no disponible en este daemon")

// ---- Estado: terminar, confirmar, reabrir ----

// ConfirmarHilo da el hilo por cerrado (de terminado, abierto o archivado).
func (t *Trabajo) ConfirmarHilo(ctx context.Context, workspaceNombre, ref string) (HiloVista, error) {
	return t.cambiarHilo(ctx, workspaceNombre, ref, (*memoria.Servicio).ConfirmarHilo)
}

// ReabrirHilo lo vuelve a abrir (de terminado, confirmado o archivado).
func (t *Trabajo) ReabrirHilo(ctx context.Context, workspaceNombre, ref string) (HiloVista, error) {
	return t.cambiarHilo(ctx, workspaceNombre, ref, (*memoria.Servicio).ReabrirHilo)
}

// TerminarHilo lo marca terminado (lo que hace el agente con thread_finish).
func (t *Trabajo) TerminarHilo(ctx context.Context, workspaceNombre, ref string) (HiloVista, error) {
	return t.cambiarHilo(ctx, workspaceNombre, ref, (*memoria.Servicio).TerminarHilo)
}

func (t *Trabajo) cambiarHilo(ctx context.Context, workspaceNombre, ref string, f func(*memoria.Servicio, context.Context, string, string) (domain.Hilo, error)) (HiloVista, error) {
	m, ws, err := t.memoriaDe(workspaceNombre)
	if err != nil {
		return HiloVista{}, err
	}
	h, err := f(m, ctx, ws.Nombre, ref)
	if err != nil {
		return HiloVista{}, err
	}
	v, _, err := t.vistaDeHilo(ctx, ws, h)
	return v, err
}

// RamaPropiaHilo da al hilo una rama y un worktree propios (con la plantilla de
// ramas) cuando se trabajaba en la rama actual del repo: su carpeta pasa a ser el
// worktree y las sesiones nuevas del hilo (seguir, o una sesión sin carpeta)
// van ahí. Las sesiones vivas siguen donde estaban. Devuelve el hilo y avisos.
func (t *Trabajo) RamaPropiaHilo(ctx context.Context, workspaceNombre, ref string) (HiloVista, []string, error) {
	m, ws, err := t.memoriaDe(workspaceNombre)
	if err != nil {
		return HiloVista{}, nil, err
	}
	h, err := m.Hilo(ctx, ws.Nombre, ref)
	if err != nil {
		return HiloVista{}, nil, err
	}
	if !h.AdmiteSesiones() {
		return HiloVista{}, nil, fmt.Errorf("%w: «%s» (%s)", memoria.ErrHiloCerrado, h.Nombre, h.ID)
	}
	mem, err := t.Memoria.De(ws.Nombre)
	if err != nil {
		return HiloVista{}, nil, err
	}
	carpeta := h.Carpeta
	if carpeta == "" {
		ses, err := mem.ListarSesiones(ctx, memstore.FiltroSesiones{Workspace: ws.Nombre, Hilo: h.ID, Limite: 50})
		if err != nil {
			return HiloVista{}, nil, err
		}
		for _, se := range ses {
			if carpeta = domain.CarpetaDeSesion(se); carpeta != "" {
				break
			}
		}
	}
	g := t.gitDeCarpeta(ctx, ws, carpeta)
	if g.repo == "" || !contieneRepo(ws.Repos.Gestionados, g.repo) {
		return HiloVista{}, nil, peticion("el hilo no se trabaja en un repo gestionado del workspace: no hay de dónde sacar una rama")
	}
	if !mismaRuta(g.carpeta, filepath.Join(ws.Raiz, g.repo)) {
		return HiloVista{}, nil, fmt.Errorf("%w: el hilo ya trabaja en su propio worktree (%s)", ErrHiloConRama, g.carpeta)
	}
	wt, aviso, err := t.ramaPropiaDeHilo(ctx, ws, h, g.repo)
	if err != nil {
		return HiloVista{}, nil, err
	}
	if err := mem.FijarCarpetaHilo(ctx, h.ID, wt, t.ahora()); err != nil {
		return HiloVista{}, nil, err
	}
	t.olvidarGitDe(ws, wt)
	if x, err := m.Hilo(ctx, ws.Nombre, h.ID); err == nil {
		h = x
	}
	v, _, err := t.vistaDeHilo(ctx, ws, h)
	var avisos []string
	if aviso != "" {
		avisos = append(avisos, aviso)
	}
	return v, avisos, err
}

// ErrHiloConRama: el hilo ya tiene rama y worktree propios.
var ErrHiloConRama = errors.New("el hilo ya tiene rama propia")

// ---- Clave del hilo de una sesión (alertas) ----

// ClaveDeHilo devuelve la clave («NUB-H12») del hilo de un workspace, o "" si no
// se puede saber. Es para el registro vivo de sesiones (agente.Sesion.HiloClave):
// el número de un hilo no cambia, así que se recuerda.
func (t *Trabajo) ClaveDeHilo(workspaceNombre, hilo string) string {
	if hilo == "" || workspaceNombre == "" || t.Memoria == nil {
		return ""
	}
	ws, ok := t.WorkspacePorNombre(workspaceNombre)
	if !ok || !t.Memoria.Existe(ws.Nombre) {
		return ""
	}
	mem, err := t.Memoria.De(ws.Nombre)
	if err != nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	h, err := mem.Hilo(ctx, hilo)
	if err != nil {
		return ""
	}
	return domain.ClaveHilo(domain.PrefijoHilos(ws.Tablero.Prefijo, ws.Nombre), h.Numero)
}

// ---- Convertir en tarjeta: tablero y rama ----

// tableroParaConvertir devuelve el workspace con un tablero en el que crear la
// tarjeta: si no tiene, lo crea (AsegurarTablero); si lo declara pero el hub no lo
// tiene, lo da de alta con las columnas de serie.
func (t *Trabajo) tableroParaConvertir(ctx context.Context, ws workspace.Workspace, autor domain.Autor) (workspace.Workspace, error) {
	if ws.Tablero.ID == "" {
		if t.AsegurarTablero == nil {
			return ws, peticionMemoria("el workspace %s no tiene tablero: no hay dónde crear la tarjeta", ws.Nombre)
		}
		nuevo, err := t.AsegurarTablero(ctx, ws.Nombre)
		if err != nil {
			return ws, err
		}
		return nuevo, nil
	}
	if _, err := t.Svc.Tablero(ws.Tablero.ID); err != nil {
		prefijo := ws.Tablero.Prefijo
		if prefijo == "" {
			prefijo = strings.ToUpper(ws.Tablero.ID)
		}
		if _, err := t.Svc.NuevoTablero(ctx, ws.Tablero.ID, prefijo, ws.Nombre, []string{t.Persona}, autor); err != nil && !esTableroExiste(err) {
			return ws, err
		}
	}
	return ws, nil
}

// ramaDeConversion deja la tarjeta recién convertida con el repo del hilo: en su
// misma carpeta y rama («seguir») o en una rama y un worktree nuevos («propia»).
// Devuelve avisos: lo que no se pudo hacer no deshace la conversión.
func (t *Trabajo) ramaDeConversion(ctx context.Context, ws workspace.Workspace, tj domain.Tarjeta, carpeta, modo string) []string {
	g := t.gitDeCarpeta(ctx, ws, carpeta)
	if g.repo == "" {
		return []string{"el hilo no se trabaja en un repo del workspace: la tarjeta queda sin rama"}
	}
	var registro domain.RepoTrabajo
	switch modo {
	case "seguir":
		if g.rama == "" {
			return []string{"la carpeta del hilo no está en ninguna rama: la tarjeta queda sin rama"}
		}
		registro = domain.RepoTrabajo{Repo: g.repo, Rama: g.rama, Base: g.base, Worktree: ws.Host + ":" + g.carpeta}
	case RamaPropia:
		if t.Preparador == nil || !contieneRepo(ws.Repos.Gestionados, g.repo) {
			return []string{"el repo del hilo no es gestionado: la tarjeta queda sin rama propia"}
		}
		prep, err := t.Preparador.Preparar(ctx, ws, tj.ID, tj.Titulo, g.repo, "", "", "", "")
		if err != nil && !errors.Is(err, workspace.ErrBootstrap) {
			return []string{"no se pudo crear la rama de la tarjeta: " + err.Error()}
		}
		var avisos []string
		if err != nil {
			avisos = append(avisos, "el bootstrap del worktree falló: "+err.Error())
		}
		registro = domain.RepoTrabajo{Repo: g.repo, Rama: prep.Rama, Base: prep.Base, Worktree: ws.Host + ":" + prep.Worktree}
		if err := t.registrarRepo(ctx, ws.Tablero.ID, tj, registro); err != nil {
			avisos = append(avisos, "la rama se creó pero no quedó en la tarjeta: "+err.Error())
		}
		return avisos
	default:
		return nil
	}
	if err := t.registrarRepo(ctx, ws.Tablero.ID, tj, registro); err != nil {
		return []string{"la rama no quedó en la tarjeta: " + err.Error()}
	}
	return nil
}

// carpetaDeHiloParaConvertir es la carpeta del hilo (o la de su sesión más
// reciente que la tenga).
func carpetaDeHiloParaConvertir(ctx context.Context, mem *memstore.Store, workspaceNombre string, h domain.Hilo) string {
	if h.Carpeta != "" {
		return h.Carpeta
	}
	ses, err := mem.ListarSesiones(ctx, memstore.FiltroSesiones{Workspace: workspaceNombre, Hilo: h.ID, Limite: 50})
	if err != nil {
		return ""
	}
	for _, se := range ses {
		if c := domain.CarpetaDeSesion(se); c != "" {
			return c
		}
	}
	return ""
}

func esTableroExiste(err error) bool { return errors.Is(err, hub.ErrTableroExiste) }
