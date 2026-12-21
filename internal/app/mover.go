package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"time"

	"github.com/antoniojosev/amnesia/internal/agente"
	"github.com/antoniojosev/amnesia/internal/domain"
	"github.com/antoniojosev/amnesia/internal/memoria"
	"github.com/antoniojosev/amnesia/internal/workspace"
)

// «Mover una tarjeta de repo» es mudar el trabajo entero: la tarjeta deja de
// trabajar en el repo A y pasa a un worktree del repo B, y su agente sigue allí
// con lo que se habló, pero dentro de la carpeta nueva. No se arrastra el
// proceso viejo (su cwd, sus hooks y su git apuntan a A): se cierra y arranca una
// sesión nueva en B con un traspaso como contexto de inicio:
//
//   - la hoja de relevo de lo hecho en A (bitácora, decisiones, diff, tests), y
//   - un resumen de la conversación redactado por un modelo (ResumidorTraspaso),
//     si lo hay y la sesión tenía turnos.
//
// El worktree de A se queda en disco: borrarlo lo decide la persona. Si tiene
// cambios sin commit, mover pide confirmación (ErrCambiosSinCommit).

// ErrCambiosSinCommit: el worktree que se deja tiene cambios sin commit y no se
// confirmó mover igual.
var ErrCambiosSinCommit = errors.New("el worktree que se deja tiene cambios sin commit")

// CambiosSinCommit es el detalle de ErrCambiosSinCommit: qué worktree y qué archivos.
type CambiosSinCommit struct {
	Worktree string
	Archivos []string
}

func (e *CambiosSinCommit) Error() string {
	return fmt.Sprintf("%s: %s (%d archivos); confirma para mover igual: se quedan ahí", ErrCambiosSinCommit, e.Worktree, len(e.Archivos))
}

func (e *CambiosSinCommit) Unwrap() error { return ErrCambiosSinCommit }

// EntradaTraspaso es lo que se le da al modelo para resumir una conversación
// que sigue en otra carpeta.
type EntradaTraspaso struct {
	Tarjeta      string // título y spec de la tarjeta, en texto
	RepoAnterior string
	RepoNuevo    string
	Conversacion string // memoria.ResumirTurnos de la última sesión
	Modelo       string
	Env          []string // entorno del workspace (CLAUDE_CONFIG_DIR, etc.)
}

// ResumidorTraspaso redacta con un modelo lo que el agente que sigue necesita
// saber de la conversación anterior. Lo implementa cierre.Traspaso.
type ResumidorTraspaso interface {
	ResumirTraspaso(ctx context.Context, e EntradaTraspaso) (string, error)
}

// MaxConversacionTraspaso es el tope, en bytes, de la conversación que se le
// pasa al modelo del traspaso.
const MaxConversacionTraspaso = 40 << 10

// MaxResumenTraspaso es el tope del resumen que entra en el contexto de inicio.
const MaxResumenTraspaso = 6 << 10

// PeticionMover pide mover una tarjeta a otro repo del workspace.
type PeticionMover struct {
	Tablero string
	Tarjeta string
	Repo    string // repo destino (nombre declarado en el workspace)
	Rama    string // opcional: rama exacta en el destino; vacía = la plantilla o la que ya tenga
	Base    string // opcional: rama base en el destino
	// Confirmar mueve aunque el worktree que se deja tenga cambios sin commit.
	Confirmar bool
	// SinSesion solo prepara el worktree y apunta el repo: no lanza agente.
	SinSesion bool
	Modelo    string
	Autor     domain.Autor
}

// ResultadoMover cuenta qué quedó tras mover.
type ResultadoMover struct {
	Repo             string `json:"repo"`
	RepoAnterior     string `json:"repo_anterior"`
	Worktree         string `json:"worktree"`
	WorktreeAnterior string `json:"worktree_anterior,omitempty"`
	Rama             string `json:"rama"`
	Puerto           int    `json:"puerto,omitempty"`
	Terminal         string `json:"terminal,omitempty"`
	Sesion           string `json:"sesion,omitempty"`
	// Traspaso es el texto con el que arrancó la sesión nueva.
	Traspaso string   `json:"traspaso,omitempty"`
	Avisos   []string `json:"avisos,omitempty"`
}

// planMover es lo que ComprobarMover deja resuelto para MoverDeRepo.
type planMover struct {
	ws              workspace.Workspace
	tj              domain.Tarjeta
	origen, destino string
	dirAnterior     string
}

// ComprobarMover valida la mudanza sin tocar nada: workspace, tarjeta, repo
// destino y cambios sin commit en el worktree que se deja (salvo Confirmar). Lo
// usa quien no puede esperar a MoverDeRepo (la propia sesión de la tarjeta, que
// se cierra al mover) para contestar antes de lanzarla en segundo plano.
func (t *Trabajo) ComprobarMover(ctx context.Context, p PeticionMover) error {
	_, err := t.planearMover(ctx, p)
	return err
}

func (t *Trabajo) planearMover(ctx context.Context, p PeticionMover) (planMover, error) {
	ws, ok := t.Workspace(p.Tablero)
	if !ok {
		return planMover{}, fmt.Errorf("%w: %s", ErrSinWorkspace, p.Tablero)
	}
	if p.Modelo != "" && !workspace.ModeloValido(p.Modelo) {
		return planMover{}, fmt.Errorf("%w: modelo %q no válido", workspace.ErrInvalido, p.Modelo)
	}
	tj, err := t.Svc.Tarjeta(p.Tablero, p.Tarjeta)
	if err != nil {
		return planMover{}, err
	}
	destino := strings.TrimSpace(p.Repo)
	if !workspace.NombreRepoValido(destino) || !repoDeclarado(ws, destino) {
		return planMover{}, peticion("el repo %q no es del workspace %s", destino, ws.Nombre)
	}
	origen := ""
	if len(tj.Repos) > 0 {
		origen = tj.Repos[len(tj.Repos)-1].Repo
	}
	if origen == destino {
		return planMover{}, peticion("la tarjeta %s ya trabaja en %s", tj.ID, destino)
	}
	pl := planMover{ws: ws, tj: tj, origen: origen, destino: destino}
	if origen != "" {
		if r, ok := worktreeDeTarjeta(tj, ws, origen); ok {
			pl.dirAnterior = strings.TrimPrefix(r.Worktree, ws.Host+":")
		}
	}
	if pl.dirAnterior != "" && !p.Confirmar {
		if archivos := archivosSinCommit(ctx, pl.dirAnterior); len(archivos) > 0 {
			return planMover{}, &CambiosSinCommit{Worktree: pl.dirAnterior, Archivos: archivos}
		}
	}
	return pl, nil
}

// MoverDeRepo muda la tarjeta a otro repo: confirma cambios sin commit, arma el
// traspaso, cierra la sesión viva, prepara el worktree del destino, apunta el
// repo y arranca allí una sesión nueva con el traspaso.
func (t *Trabajo) MoverDeRepo(ctx context.Context, p PeticionMover) (ResultadoMover, error) {
	pl, err := t.planearMover(ctx, p)
	if err != nil {
		return ResultadoMover{}, err
	}
	ws, tj, origen, destino, dirAnterior := pl.ws, pl.tj, pl.origen, pl.destino, pl.dirAnterior
	res := ResultadoMover{Repo: destino, RepoAnterior: origen, WorktreeAnterior: dirAnterior}

	// 2. El traspaso se arma ANTES de mover: la hoja lee el diff y la carpeta de A.
	traspaso, avisos := t.armarTraspaso(ctx, ws, tj, origen, destino)
	res.Avisos = append(res.Avisos, avisos...)

	// 3. La sesión viva de la tarjeta se cierra: su proceso sigue en la carpeta de A.
	idTerm := IDTerminal(p.Tablero, tj.ID)
	if term, err := t.Terminales.Obtener(idTerm); err == nil {
		cerrarShell(term)
		_ = t.Terminales.Olvidar(idTerm)
	}

	// 4. El worktree del destino: el que la tarjeta ya tuviera allí, o uno nuevo.
	var prep workspace.Resultado
	if previo, ok := worktreeDeTarjeta(tj, ws, destino); ok && p.Rama == "" {
		prep, err = t.Preparador.Retomar(ctx, ws, tj.ID, destino, strings.TrimPrefix(previo.Worktree, ws.Host+":"))
		if prep.Rama == "" {
			prep.Rama = previo.Rama
		}
		prep.Base = previo.Base
	} else {
		base := p.Base
		if base == "" {
			base = ws.Worktrees.BasePorDefecto
		}
		prep, err = t.Preparador.Preparar(ctx, ws, tj.ID, tj.Titulo, destino, base, p.Rama, "", "")
	}
	if err != nil && !errors.Is(err, workspace.ErrBootstrap) {
		return ResultadoMover{}, fmt.Errorf("preparar el worktree de %s: %w", destino, err)
	}
	if err != nil {
		res.Avisos = append(res.Avisos, "bootstrap falló: "+err.Error())
		_ = t.Svc.Nota(ctx, p.Tablero, tj.ID, sistema(), "bootstrap falló: "+err.Error())
	}
	res.Worktree, res.Rama, res.Puerto = prep.Worktree, prep.Rama, prep.Puerto

	// 5. El destino pasa a ser el repo de la tarjeta (el último de la lista). El
	// de origen se queda solo si tiene PRs: son historia de la tarjeta.
	if err := t.Svc.Campo(ctx, p.Tablero, tj.ID, sistema(), "repos", reposTrasMover(tj.Repos, origen, domain.RepoTrabajo{
		Repo: destino, Rama: prep.Rama, Base: prep.Base, Worktree: ws.Host + ":" + prep.Worktree,
	})); err != nil {
		return ResultadoMover{}, err
	}
	nota := fmt.Sprintf("movida de %s a %s", nombreRepo(origen), destino)
	if dirAnterior != "" {
		nota += "; el worktree anterior sigue en " + dirAnterior + " (no se borró)"
	}
	_ = t.Svc.Nota(ctx, p.Tablero, tj.ID, p.Autor, nota)

	if p.SinSesion {
		return res, nil
	}

	// 6. Sesión nueva en el destino, con el traspaso como contexto de inicio.
	mem, err := t.Memoria.De(ws.Nombre)
	if err != nil {
		return res, fmt.Errorf("el repo se movió, pero no se pudo abrir la memoria para la sesión nueva: %w", err)
	}
	se := domain.Sesion{
		ID: agente.NuevoID(), Workspace: ws.Nombre, Host: ws.Host, Repo: destino, Dir: prep.Worktree, Rama: prep.Rama,
		Herramienta: domain.HerramientaClaude, Origen: domain.OrigenAmnesia, Tablero: p.Tablero, Tarjeta: tj.ID,
		Terminal: idTerm, ConfigDir: ws.Identidad.ClaudeConfigDir, Inicio: t.ahora(),
	}
	if err := mem.GuardarSesion(ctx, se); err != nil {
		return res, fmt.Errorf("el repo se movió, pero la sesión nueva no se guardó: %w", err)
	}
	if err := (memoria.Commits{Memoria: t.memoriaConversacion()}).AnotarInicio(ctx, ws.Nombre, se.ID, se.Dir); err != nil {
		slog.Default().Warn("anotar el HEAD de inicio de la sesión", "sesion", se.ID, "err", err)
	}
	t.relevos.Store(se.ID, traspaso)
	if _, err := t.lanzarSesion(ctx, ws, se, ws.ModeloSesion(p.Modelo, modeloDeTarjeta(tj)), false, p.Autor); err != nil {
		t.relevos.Delete(se.ID)
		t.marcarFallo(ctx, mem, se)
		return res, fmt.Errorf("el repo se movió, pero la sesión nueva no arrancó (usa Trabajar): %w", err)
	}
	res.Terminal, res.Sesion, res.Traspaso = idTerm, se.ID, traspaso
	return res, nil
}

// armarTraspaso junta la hoja de relevo del repo que se deja y el resumen de la
// conversación. Nunca falla: lo que no se pueda armar queda como aviso.
func (t *Trabajo) armarTraspaso(ctx context.Context, ws workspace.Workspace, tj domain.Tarjeta, origen, destino string) (string, []string) {
	var avisos []string
	var b strings.Builder
	fmt.Fprintf(&b, "## Traspaso de repo\n")
	fmt.Fprintf(&b, "Esta tarjeta se movió de %s a %s. Ahora trabajas en el worktree de %s (tu carpeta actual); "+
		"lo de %s es referencia: no edites allí ni corras git en esa carpeta.\n\n", nombreRepo(origen), destino, destino, nombreRepo(origen))

	if origen != "" {
		r, err := t.ArmarRelevo(ctx, PeticionRelevo{Tablero: tj.Tablero, Tarjeta: tj.ID, Repo: origen})
		if err != nil {
			avisos = append(avisos, "no se pudo armar la hoja de relevo: "+err.Error())
		} else {
			b.WriteString(r.Hoja)
			b.WriteString("\n")
			avisos = append(avisos, r.Avisos...)
		}
	}

	resumen, err := t.resumirConversacion(ctx, ws, tj, origen, destino)
	switch {
	case err != nil:
		avisos = append(avisos, "no se pudo resumir la conversación: "+err.Error())
	case resumen != "":
		b.WriteString("\n## Conversación anterior (resumen)\n")
		b.WriteString(recortarRunas(resumen, MaxResumenTraspaso))
		b.WriteString("\n")
	}
	return strings.TrimRight(b.String(), "\n") + "\n", avisos
}

// resumirConversacion resume los turnos de la última sesión de Claude de la
// tarjeta. Sin resumidor o sin turnos devuelve "" sin error.
func (t *Trabajo) resumirConversacion(ctx context.Context, ws workspace.Workspace, tj domain.Tarjeta, origen, destino string) (string, error) {
	if t.Traspaso == nil || t.Memoria == nil {
		return "", nil
	}
	sesion := ""
	for i := len(tj.Sesiones) - 1; i >= 0; i-- {
		if tj.Sesiones[i].Agente == domain.HerramientaClaude && tj.Sesiones[i].ID != "" {
			sesion = tj.Sesiones[i].ID
			break
		}
	}
	if sesion == "" {
		return "", nil
	}
	mem, err := t.Memoria.De(ws.Nombre)
	if err != nil {
		return "", err
	}
	ts, err := mem.Turnos(ctx, sesion)
	if err != nil || len(ts) == 0 {
		return "", err
	}
	modelo := ws.Cierre.Modelo
	if modelo == "" {
		modelo = "sonnet"
	}
	texto := tj.Titulo
	if sp, ok := tj.SpecVigente(); ok {
		texto += "\n\n" + sp.Que
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	r, err := t.Traspaso.ResumirTraspaso(ctx, EntradaTraspaso{
		Tarjeta: texto, RepoAnterior: nombreRepo(origen), RepoNuevo: destino,
		Conversacion: memoria.ResumirTurnos(ts, MaxConversacionTraspaso), Modelo: modelo,
		Env: workspace.EntornoProceso(ws, nil),
	})
	return strings.TrimSpace(tachado(r)), err
}

// reposTrasMover deja el destino como último repo de la tarjeta. El origen se
// conserva solo si tiene PRs; un destino que ya estaba conserva sus PRs.
func reposTrasMover(repos []domain.RepoTrabajo, origen string, destino domain.RepoTrabajo) []domain.RepoTrabajo {
	out := make([]domain.RepoTrabajo, 0, len(repos)+1)
	for _, r := range repos {
		switch {
		case r.Repo == destino.Repo:
			destino.PRs = r.PRs
		case r.Repo == origen && sinPRs(r.PRs):
		default:
			out = append(out, r)
		}
	}
	return append(out, destino)
}

// archivosSinCommit lista lo que git ve cambiado en la carpeta (vacío si no es
// un repo o no hay nada).
func archivosSinCommit(ctx context.Context, dir string) []string {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	out, err := git(ctx, dir, "status", "--porcelain", "--untracked-files=normal")
	if err != nil {
		return nil
	}
	var archivos []string
	for _, l := range strings.Split(strings.TrimRight(out, "\n"), "\n") {
		if len(l) > 3 {
			archivos = append(archivos, filepath.ToSlash(strings.TrimSpace(l[3:])))
		}
	}
	return archivos
}

func sinPRs(p domain.PRs) bool { return p.QA == 0 && len(p.Main) == 0 && len(p.Detalle) == 0 }

func nombreRepo(r string) string {
	if r == "" {
		return "ningún repo"
	}
	return r
}

func recortarRunas(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "…"
}
